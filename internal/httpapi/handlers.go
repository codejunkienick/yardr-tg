package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"yardr-tg/internal/cards"
	"yardr-tg/internal/commands"
	"yardr-tg/internal/config"
	"yardr-tg/internal/hubs"
	"yardr-tg/internal/i18n"
	"yardr-tg/internal/media"
	"yardr-tg/internal/relay"
	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// Request bounds, as the Python bridge's.
const (
	readDefault = 50
	readMax     = 200
	tellTitle   = 250
	tellText    = 3500
	tellLink    = 512
	maxKey      = 256
)

var (
	pinSlotRE   = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
	beadRE      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,199}$`)
	cardKeyRE   = regexp.MustCompile(`^[A-Za-z0-9._:@-]{1,200}$`)
	cardIDRE    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@/-]{0,255}$`)
	messageIDRE = regexp.MustCompile(`^[0-9]+$`)
	// The core's ask-tell titles and notify key (yardr dispatch pushes.go).
	askSingleRE = regexp.MustCompile(`^\S+ asks$`)
	askBatchRE  = regexp.MustCompile(`^[1-9][0-9]* new in yardr$`)
	askKeyedRE  = regexp.MustCompile(`(?s)^.+ asks$`)
	askNativeRE = regexp.MustCompile(`^ask:[0-9a-f]{32}$`)
	// The core's mail and timer tell titles, as whole mail's headers.
	mailTellRE = regexp.MustCompile(`^(?:mail|timer) from \S`)
)

// reservedKey refuses the bridge's own key spaces.
func reservedKey(key string) error {
	switch {
	case strings.HasPrefix(key, "yardmail:"):
		return refuse("keys starting yardmail: are the bridge's own (whole mail)")
	case strings.HasPrefix(key, "peermail:"):
		return refuse("keys starting peermail: are reserved for the peer mail mirror")
	case strings.HasPrefix(key, relay.CrewHandoffKeyPrefix):
		return refuse("keys starting crew-handoff: are reserved for bridge notices")
	case strings.HasPrefix(key, relay.NudgeHeldKeyPrefix):
		return refuse("keys starting nudge-held: are reserved for bridge notices")
	}
	return nil
}

func (s *Server) route(ctx context.Context, req request) (relay.Route, error) {
	topic, err := req.str("topic")
	if err != nil {
		return relay.Route{}, err
	}
	conv, err := req.str("conversation")
	if err != nil {
		return relay.Route{}, err
	}
	rt, err := s.relay.Topics().Resolve(ctx, topic, conv)
	if errors.Is(err, relay.ErrUnresolved) || errors.Is(err, relay.ErrNoTopic) {
		return rt, refuse("%s", err.Error())
	}
	return rt, err
}

// format reads format: auto (absent, null, "") picks html for text that
// holds valid Telegram HTML with a tag or entity, else plain.
func format(req request, text string) (string, string, error) {
	f, err := req.str("format")
	if err != nil {
		return "", "", err
	}
	fallback := ""
	if f == "" || f == "auto" {
		f = "plain"
		if strings.ContainsAny(text, "<&") {
			if tg.ValidateHTML(text) == nil {
				f = "html"
			} else if !allowedTagRE.MatchString(text) {
				fallback = "invalid_html"
			} else {
				f = "html" // a tag was meant: the HTML refusal is the answer
			}
		}
	}
	if f != "plain" && f != "html" && f != "markdown" {
		return "", "", refuse("format must be plain, html, markdown or auto")
	}
	return f, fallback, nil
}

var allowedTagRE = regexp.MustCompile(`</?(?:b|strong|i|em|u|s|code|pre|a|blockquote|tg-spoiler)[\s>/]`)

// apiSend is POST /v1/send: one message, file or album through the ledger.
func (s *Server) apiSend(ctx context.Context, req request, keyHeader string) (any, error) {
	if rm := req["rich_message"]; rm != nil && rm != "" {
		return s.apiRich(ctx, req, keyHeader)
	}
	for _, opt := range []string{"message_thread_id", "protect_content"} {
		if req[opt] != nil {
			return nil, refuse("%s needs rich_message", opt)
		}
	}
	if req["text"] == nil && req["format"] == "markdown" {
		return nil, refuse("markdown text must be a string")
	}
	text, err := req.str("text")
	if err != nil {
		return nil, err
	}
	key, _ := req.str("key")
	if key == "" {
		key = keyHeader
	}
	if strings.TrimSpace(key) == "" || len(key) > maxKey {
		return nil, refuse("key is required, in the body or the Idempotency-Key header")
	}
	if err := reservedKey(key); err != nil {
		return nil, err
	}
	var replaceID int64
	if _, ok := req["replace_message_id"]; ok {
		if replaceID, err = req.positive("replace_message_id"); err != nil || replaceID <= 0 {
			return nil, refuse("replace_message_id must be a positive integer")
		}
	}
	o := outbound{key: key, text: text, replaceMessageID: replaceID}
	if o.format, o.fallback, err = format(req, text); err != nil {
		return nil, err
	}
	if o.silent, err = req.flag("silent"); err != nil {
		return nil, err
	}
	if o.spoiler, err = req.flag("spoiler"); err != nil {
		return nil, err
	}
	if o.textOptions, err = req.flag("text_options"); err != nil {
		return nil, err
	}
	if o.replyTo, err = req.positive("reply_to"); err != nil {
		return nil, err
	}
	if o.files, err = attachments(req); err != nil {
		return nil, err
	}
	if o.effect, err = resolveEffect(req); err != nil {
		return nil, err
	}
	if o.effect != "" && len(o.files) > 0 {
		return nil, refuse("effect needs a text message")
	}
	if o.replaceMessageID > 0 {
		// "" is an extensionless path PrepareOutbound resolves to photo,
		// video or document only, so it always passes this gate.
		switch {
		case o.replyTo > 0:
			return nil, refuse("replace_message_id cannot be used with reply_to")
		case o.effect != "":
			return nil, refuse("replace_message_id cannot be used with effect")
		case o.spoiler:
			return nil, refuse("replace_message_id cannot be used with spoiler")
		case len(o.files) > 1:
			return nil, refuse("replace_message_id cannot be used with multiple attachments")
		case len(o.files) == 1 && o.files[0].Kind != "" && o.files[0].Kind != tg.KindPhoto && o.files[0].Kind != tg.KindVideo && o.files[0].Kind != tg.KindDocument:
			return nil, refuse("replace_message_id supports only photo, video or document attachments")
		}
	}
	if replaceID > 0 {
		o.route, err = s.replaceRoute(ctx, req, key, replaceID)
	} else {
		o.route, err = s.route(ctx, req)
	}
	if err != nil {
		return nil, err
	}
	if keyboard(req["keyboard"]) {
		if reason := s.agentKeyboard(&o, req["keyboard"]); reason != "" {
			return receipt{Conversation: o.route.Conversation, Reason: reason, FailureKind: permanent}, nil
		}
	}
	return s.send(ctx, o), nil
}

// replaceRoute establishes the target conversation for a replace_message_id
// edit and refuses a conflicting or unverifiable route before dispatch.
// An existing non-failed delivery preserves its receipt and fingerprint checks
// across message-log eviction.
func (s *Server) replaceRoute(ctx context.Context, req request, key string, replaceID int64) (relay.Route, error) {
	topic, err := req.str("topic")
	if err != nil {
		return relay.Route{}, err
	}
	conv, err := req.str("conversation")
	if err != nil {
		return relay.Route{}, err
	}
	storedConv, known, err := s.st.OutboundConversation(ctx, strconv.FormatInt(replaceID, 10))
	if err != nil {
		return relay.Route{}, err
	}
	saved, hasSaved, err := s.st.Delivery(ctx, key)
	if err != nil {
		return relay.Route{}, err
	}
	liveSaved := hasSaved && saved.Status != store.DeliveryFailed
	if topic == "" && conv == "" {
		if !known && liveSaved && saved.ConversationID != "" {
			storedConv, known = saved.ConversationID, true
		}
		if known {
			rt, err := s.relay.Topics().Resolve(ctx, "", storedConv)
			if errors.Is(err, relay.ErrUnresolved) || errors.Is(err, relay.ErrNoTopic) {
				if liveSaved {
					return relay.Route{Conversation: storedConv}, nil
				}
				return rt, refuse("%s", err.Error())
			}
			return rt, err
		}
		served, err := s.relay.Topics().Served(ctx)
		if err != nil {
			return relay.Route{}, err
		}
		if len(served) > 0 {
			return relay.Route{}, refuse("replace_message_id conversation is unknown")
		}
		return s.route(ctx, req)
	}
	rt, err := s.route(ctx, req)
	if err != nil {
		return relay.Route{}, err
	}
	if conv != "" && rt.Conversation != conv {
		return relay.Route{}, refuse("topic and conversation do not match")
	}
	if liveSaved {
		return rt, nil
	}
	if known {
		if rt.Conversation != storedConv {
			return relay.Route{}, refuse("replace_message_id belongs to another conversation")
		}
		return rt, nil
	}
	served, err := s.relay.Topics().Served(ctx)
	if err != nil {
		return relay.Route{}, err
	}
	if len(served) > 0 {
		return relay.Route{}, refuse("replace_message_id conversation is unknown")
	}
	return rt, nil
}

// agentKeyboard reads an agent's keyboard into o: its buttons are ask: or
// act: buttons of this very send (relay.AskID of its key) or a [[command]]'s
// callback prefix; any other data, the bridge's own prefixes among it, is
// foreign_callback_data. Tap-to-copy buttons ride along with no callback
// and no ask row. A keyboard goes on text, one photo or one document (plus
// one video on replace_message_id), never on an album, a voice note or a video note.
func (s *Server) agentKeyboard(o *outbound, v any) string {
	if text, ok := v.(string); ok && json.Unmarshal([]byte(text), &v) != nil {
		return "invalid_keyboard"
	}
	rows, reason := commands.Rows(v)
	if reason != "" {
		return reason
	}
	if !keyboardFits(*o) {
		return "invalid_keyboard"
	}
	seen, id := map[string]bool{}, relay.AskID(o.key)
	for _, row := range rows {
		for _, b := range row {
			if b.CopyText != nil {
				continue
			}
			if seen[b.CallbackData] {
				return "invalid_keyboard"
			}
			seen[b.CallbackData] = true
			prefix, bid, choice, ok := relay.SplitChoice(b.CallbackData)
			switch {
			case strings.HasPrefix(b.CallbackData, relay.AskPrefix) || strings.HasPrefix(b.CallbackData, relay.ActPrefix):
				// The label (and an action's choice) is a field of the line the
				// yard is told: it may not break or fake one.
				if !ok || bid != id || breaksLine(b.Text) || prefix == relay.ActPrefix && breaksLine(choice) {
					return "invalid_keyboard"
				}
				o.asks = appendOption(o.asks, prefix+bid, b)
			case strings.HasPrefix(b.CallbackData, config.ChecklistCallbackPrefix),
				strings.HasPrefix(b.CallbackData, config.CarouselCallbackPrefix),
				strings.HasPrefix(b.CallbackData, config.NudgeHeldCallbackPrefix),
				commands.ForCallback(s.cfg, b.CallbackData) == nil:
				return "foreign_callback_data"
			}
		}
	}
	o.keyboard = &tg.InlineKeyboardMarkup{InlineKeyboard: rows}
	return ""
}

// keyboardFits reports whether a keyboard may ride on o's attachments.
// "" is an extensionless path whose kind PrepareOutbound still has to
// sniff; send re-checks the placement once every kind is resolved.
func keyboardFits(o outbound) bool {
	if len(o.files) != 1 {
		return len(o.files) == 0
	}
	switch o.files[0].Kind {
	case "", tg.KindPhoto, tg.KindDocument:
		return true
	case tg.KindVideo:
		return o.replaceMessageID > 0
	}
	return false
}

func breaksLine(v string) bool {
	return strings.ContainsAny(v, "|]") || strings.ContainsFunc(v, func(r rune) bool {
		return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || r == '\u0085'
	})
}

func appendOption(asks []store.AgentAsk, id string, b tg.InlineKeyboardButton) []store.AgentAsk {
	for i := range asks {
		if asks[i].ID == id {
			asks[i].Options = append(asks[i].Options, store.AskOption{Text: b.Text, Data: b.CallbackData})
			return asks
		}
	}
	return append(asks, store.AgentAsk{ID: id, Options: []store.AskOption{{Text: b.Text, Data: b.CallbackData}}})
}

// keyboard reports whether a request carries a keyboard: rows as a list
// or as JSON text; none, empty and [] are no keyboard.
func keyboard(v any) bool {
	switch kb := v.(type) {
	case nil:
		return false
	case string:
		kb = strings.TrimSpace(kb)
		return kb != "" && kb != "[]"
	case []any:
		return len(kb) > 0
	}
	return true
}

// attachments reads attachment (one path) or attachments (a JSON array, as
// a list or a string, or one path as the pre-album pack sent it).
func attachments(req request) ([]file, error) {
	single, err := req.str("attachment")
	if err != nil {
		return nil, refuse("attachment must be an absolute file path")
	}
	var paths []string
	switch v := req["attachments"].(type) {
	case nil:
	case string:
		if v == "" {
			break
		}
		if strings.HasPrefix(v, "/") {
			paths = []string{v}
			break
		}
		if json.Unmarshal([]byte(v), &paths) != nil || len(paths) < 2 || len(paths) > 10 {
			return nil, refuse("attachments must be a JSON array of 2 to 10 absolute file paths")
		}
	case []any:
		for _, p := range v {
			ps, ok := p.(string)
			if !ok || ps == "" {
				return nil, refuse("attachments must be a list of file paths")
			}
			paths = append(paths, ps)
		}
	default:
		return nil, refuse("attachments must be a list of file paths")
	}
	if single != "" && len(paths) > 0 {
		return nil, refuse("attachment and attachments cannot be used together")
	}
	if single != "" {
		if !strings.HasPrefix(single, "/") {
			return nil, refuse("attachment must be an absolute file path")
		}
		paths = []string{single}
	}
	kind, err := req.str("attachment_kind")
	if err != nil {
		return nil, err
	}
	switch kind {
	case "", tg.KindPhoto, tg.KindVideo, tg.KindDocument, tg.KindVoice, tg.KindVideoNote:
	default:
		return nil, refuse("attachment_kind must be one of document, photo, video, video_note, voice")
	}
	var out []file
	for _, p := range paths {
		if !strings.HasPrefix(p, "/") {
			return nil, refuse("attachments must be a JSON array of 2 to 10 absolute file paths")
		}
		k := kind
		// An extensionless path keeps "": PrepareOutbound sniffs its kind
		// from magic bytes; every gate below tolerates the unknown kind.
		if k == "" && filepath.Ext(p) != "" {
			k = media.InferKind(p)
		}
		out = append(out, file{Path: p, Kind: k})
	}
	return out, nil
}

// tellScope is the first 16 hex of a keyed tell's scope: the yard, its
// operator and the conversation, never the source name.
func (s *Server) tellScope(conv string) string {
	b, _ := json.Marshal(map[string]string{"conversation": conv, "yard": s.cfg.Yard, "yardr_operator": s.cfg.Yardr.Operator})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:16]
}

// cardsPushDecisions reports whether ask cards reach Telegram on their own:
// the bridge owns cards and pushes decision kinds (all kinds when
// cards_push_kinds is unset). Only then is an ask tell a duplicate.
func (s *Server) cardsPushDecisions() bool {
	if s.cards == nil || !s.cfg.Yardr.CardsPush {
		return false
	}
	for _, k := range s.cfg.Yardr.CardsPushKinds {
		if k == "decision" {
			return true
		}
	}
	return len(s.cfg.Yardr.CardsPushKinds) == 0
}

// apiTell is POST /v1/tell, the yard's notify: plain text, the title on its
// own first line, the link last.
func (s *Server) apiTell(ctx context.Context, req request, keyHeader string) (any, error) {
	var parts []string
	var title string
	for _, f := range []struct {
		name  string
		limit int
	}{{"title", tellTitle}, {"text", tellText}, {"link", tellLink}} {
		v, err := req.str(f.name)
		if err != nil {
			return nil, refuse("title, text and link must be strings")
		}
		if len([]rune(v)) > f.limit {
			return nil, refuse("title is at most %d characters, text %d, link %d", tellTitle, tellText, tellLink)
		}
		if f.name == "title" {
			title = strings.TrimSpace(v)
		}
		if v = strings.TrimSpace(v); v != "" {
			parts = append(parts, v)
		}
	}
	body := strings.Join(parts, "\n")
	if body == "" {
		return nil, refuse("title or text is required")
	}
	given, _ := req.str("key")
	if given == "" {
		given = keyHeader
	}
	if err := reservedKey(given); err != nil {
		return nil, err
	}
	rt, err := s.route(ctx, req)
	if err != nil {
		return nil, err
	}
	proceed, mailed := s.wholeMail(ctx, rt)
	if !proceed {
		return nil, &unavailable{}
	}
	native := askNativeRE.MatchString(given)
	askWorded := askSingleRE.MatchString(title) || askBatchRE.MatchString(title) || (native && askKeyedRE.MatchString(title))
	o := outbound{route: rt, text: body, format: "plain", notice: true}
	if askWorded && s.cardsPushDecisions() {
		// The ask's pushed card already shows it: the plain-text tell
		// would only duplicate it. A delivered no-op keeps the yard's
		// notify hook from retrying.
		return receipt{Delivered: true, Conversation: rt.Conversation}, nil
	}
	if mailed && mailTellRE.MatchString(title) {
		// Whole mail already mirrored the full letter above: the
		// truncated plain-text tell would only duplicate it.
		return receipt{Delivered: true, Conversation: rt.Conversation}, nil
	}
	if askWorded && s.cards != nil {
		cat, _ := i18n.For(s.cfg.Language)
		o.text += "\n" + cat.T("bridge.ask_tell_decide_line", nil)
		o.textOptions = true
	}
	askKeyed := askWorded && given != ""
	switch {
	case askKeyed:
		if strings.TrimSpace(given) == "" || len(given) > 200 {
			return receipt{Conversation: rt.Conversation, Reason: "stable_idempotency_key_required", FailureKind: permanent}, nil
		}
		o.key = "tell:" + s.tellScope(rt.Conversation) + ":" + given
	case given != "":
		o.key = given
	default:
		b, _ := json.Marshal([]any{rt.Conversation, o.text, s.now().Unix() / 60})
		sum := sha256.Sum256(b)
		o.key = "tell:" + hex.EncodeToString(sum[:])[:32]
	}
	r := s.send(ctx, o)
	if askKeyed && !r.Delivered && r.FailureKind == transient {
		return nil, &unavailable{retryAfter: r.retryAfter}
	}
	return r, nil
}

// apiPosted is /v1/posted: the message a confirmed send under key made.
func (s *Server) apiPosted(ctx context.Context, req request, keyHeader string) (any, error) {
	key, err := req.str("key")
	if err != nil {
		return nil, err
	}
	if key == "" {
		key = keyHeader
	}
	if strings.TrimSpace(key) == "" {
		return nil, refuse("key is required")
	}
	if strings.HasPrefix(key, "peermail:") {
		return nil, reservedKey(key)
	}
	d, ok, err := s.st.Delivery(ctx, key)
	if err != nil {
		return nil, err
	}
	if id, _, _ := strings.Cut(d.Receipt, ","); ok && d.Status == store.DeliverySent && id != "" {
		return map[string]string{"message_id": id}, nil
	}
	return map[string]string{}, nil
}

type logged struct {
	ID        string `json:"id"`
	Direction string `json:"direction"`
	From      string `json:"from"`
	Text      string `json:"text"`
	At        string `json:"at"`
}

// apiRead returns one exact message or the newest messages of a conversation.
func (s *Server) apiRead(ctx context.Context, req request, _ string) (any, error) {
	rt, err := s.route(ctx, req)
	if err != nil {
		return nil, err
	}
	var ms []store.Message
	if value := req["message_id"]; value != nil {
		id, _ := value.(string)
		if number, ok := value.(json.Number); ok {
			id = number.String()
		}
		if !messageIDRE.MatchString(id) {
			return nil, refuse("message_id must contain only digits")
		}
		m, ok, err := s.st.MessageByID(ctx, rt.Conversation, id)
		if err != nil {
			return nil, err
		}
		if ok {
			ms = append(ms, m)
		}
	} else {
		limit := int64(readDefault)
		if req["limit"] != nil && req["limit"] != "" {
			if limit, err = req.positive("limit"); err != nil || limit > readMax {
				return nil, refuse("limit must be 1 to %d", readMax)
			}
		}
		ms, err = s.st.ReadMessages(ctx, rt.Conversation, int(limit))
		if err != nil {
			return nil, err
		}
	}
	out := make([]logged, 0, len(ms))
	for _, m := range ms {
		out = append(out, logged{ID: m.MessageID, Direction: m.Direction, From: m.Sender, Text: m.Text,
			At: m.At.Format(time.RFC3339Nano)})
	}
	return map[string]any{"messages": out}, nil
}

// apiReact is /v1/react: reaction on message_id, else on the last message
// accepted on the conversation named, else on the last accepted at all.
func (s *Server) apiReact(ctx context.Context, req request, keyHeader string) (any, error) {
	reaction, err := req.str("reaction")
	if err != nil {
		return nil, refuse("reaction must be seen, done, none or one emoji")
	}
	seen, done := "\U0001F440", "\U0001F44C"
	if re := s.cfg.Reactions; re != nil {
		seen, done = re.Seen, re.Done
	}
	emoji := reaction
	switch {
	case reaction == "seen":
		emoji = seen
	case reaction == "done":
		emoji = done
	case reaction == "none":
		emoji = ""
	case !config.ValidReaction(reaction):
		return nil, refuse("reaction must be seen, done, none or one emoji")
	}
	mid, err := req.positive("message_id")
	if err != nil {
		return nil, err
	}
	if mid == 0 {
		conv := ""
		if req["topic"] != nil && req["topic"] != "" || req["conversation"] != nil && req["conversation"] != "" {
			rt, err := s.route(ctx, req)
			if err != nil {
				return nil, err
			}
			conv = rt.Conversation
		}
		var ok bool
		if mid, ok, err = s.st.LastInbound(ctx, conv); err != nil {
			return nil, err
		} else if !ok {
			return nil, refuse("no accepted message to react to")
		}
	}
	given, _ := req.str("key")
	if given == "" {
		given = keyHeader
	}
	if given == "" {
		given = strconv.FormatInt(s.now().UnixNano(), 10) + "-" + randomHex(4)
	}
	key := "reaction:" + strconv.FormatInt(mid, 10) + ":yard-" + given
	d, err := s.relay.React(ctx, mid, emoji, key)
	if errors.Is(err, store.ErrFingerprintMismatch) {
		return receipt{Reason: "idempotency_key_conflict", FailureKind: permanent, MessageID: strconv.FormatInt(mid, 10)}, nil
	}
	r := ledgerReceipt(d, err)
	r.MessageID = strconv.FormatInt(mid, 10)
	return r, nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// pinThread is the forum thread a pin call names: an explicit
// message_thread_id, else the thread topic/conversation resolves to.
// Conflicting selectors are refused; none means General.
func (s *Server) pinThread(ctx context.Context, req request) (int64, error) {
	thread, err := req.positive("message_thread_id")
	if err != nil {
		return 0, err
	}
	topic, err := req.str("topic")
	if err != nil {
		return 0, err
	}
	conv, err := req.str("conversation")
	if err != nil {
		return 0, err
	}
	if topic == "" && conv == "" {
		return thread, nil
	}
	rt, err := s.route(ctx, req)
	if err != nil {
		return 0, err
	}
	if conv != "" && rt.Conversation != conv {
		return 0, refuse("topic and conversation do not match")
	}
	if thread > 0 && rt.Thread != thread {
		return 0, refuse("message_thread_id does not match topic or conversation")
	}
	return rt.Thread, nil
}

// apiPin is /v1/pin: keep slot pinned with text, or unpin it; the optional
// message_thread_id, topic or conversation gives the slot of a forum topic.
func (s *Server) apiPin(ctx context.Context, req request, _ string) (any, error) {
	slot, _ := req.str("slot")
	if !pinSlotRE.MatchString(slot) {
		return nil, refuse("slot must be 1-32 lowercase letters, digits, _ or -")
	}
	thread, err := s.pinThread(ctx, req)
	if err != nil {
		return nil, err
	}
	unpin, err := req.flag("unpin")
	if err != nil {
		return nil, err
	}
	if unpin {
		return s.unpin(ctx, slot, thread), nil
	}
	text, err := req.str("text")
	if err != nil || strings.TrimSpace(text) == "" {
		return nil, refuse("text is required to pin")
	}
	f, _, err := format(req, text)
	if err != nil {
		return nil, err
	}
	return s.pin(ctx, slot, thread, text, f), nil
}

// apiUnpin is /v1/unpin, the pin call's unpin as a route of its own.
func (s *Server) apiUnpin(ctx context.Context, req request, _ string) (any, error) {
	slot, _ := req.str("slot")
	if !pinSlotRE.MatchString(slot) {
		return nil, refuse("slot must be 1-32 lowercase letters, digits, _ or -")
	}
	thread, err := s.pinThread(ctx, req)
	if err != nil {
		return nil, err
	}
	return s.unpin(ctx, slot, thread), nil
}

// apiAskClose is /v1/ask-close: draw a decided card's outcome on its
// messages and take their buttons off, by message_id or ask_key (the
// card's id). The card's own outcome is drawn; decision is the caller's
// word for it and is required.
func (s *Server) apiAskClose(ctx context.Context, req request, _ string) (any, error) {
	decision, err := req.str("decision")
	if err != nil || strings.TrimSpace(decision) == "" {
		return nil, refuse("decision is required")
	}
	mid, err := req.positive("message_id")
	if err != nil {
		return nil, err
	}
	askKey, err := req.str("ask_key")
	if err != nil {
		return nil, refuse("ask_key must be a string")
	}
	if (mid == 0) == (askKey == "") {
		return nil, refuse("one of message_id and ask_key is required")
	}
	if s.cards == nil {
		return receipt{Reason: "cards_not_owned", FailureKind: permanent}, nil
	}
	if mid > 0 {
		err = s.cards.CloseMessage(ctx, mid)
	} else {
		err = s.cards.Close(ctx, askKey)
	}
	r := cardReceipt(err)
	if mid > 0 && r.Delivered {
		r.MessageID = strconv.FormatInt(mid, 10)
	}
	return r, nil
}

// apiCard is /v1/card: show one of the yard's cards, by its id.
func (s *Server) apiCard(ctx context.Context, req request, keyHeader string) (any, error) {
	if err := req.only("card", "card", "topic", "conversation", "silent", "key"); err != nil {
		return nil, err
	}
	id, _ := req.str("card")
	if !cardIDRE.MatchString(id) {
		return nil, refuse("card requires a card id")
	}
	return s.publish(ctx, req, keyHeader, "card", id)
}

// apiAskCard is /v1/run-ask and /v1/ask-card: a bead's ask as its card.
func (s *Server) apiAskCard(ctx context.Context, req request, keyHeader string) (any, error) {
	if err := req.only("ask-card", "bead", "ask", "topic", "conversation", "silent", "key"); err != nil {
		return nil, err
	}
	bead, _ := req.str("bead")
	if !beadRE.MatchString(bead) {
		return nil, refuse("ask-card requires a bead id")
	}
	n, err := req.positive("ask")
	if err != nil || n == 0 {
		return nil, refuse("ask-card requires a positive ask number")
	}
	return s.publish(ctx, req, keyHeader, "ask-card", cards.AskCardID(bead, uint64(n)))
}

// apiSidingCard is /v1/siding-card: a card of a depot's sidings, their
// waiting beads and a Fold button where a fold can run, once under key.
func (s *Server) apiSidingCard(ctx context.Context, req request, keyHeader string) (any, error) {
	if err := req.only("siding-card", "depot", "flow", "stage", "group", "topic", "conversation", "silent", "key"); err != nil {
		return nil, err
	}
	var sel [4]string
	for i, name := range []string{"depot", "flow", "stage", "group"} {
		v, err := req.str(name)
		if err != nil || (v != "" || i == 0) && !beadRE.MatchString(v) {
			return nil, refuse("siding-card requires a valid %s", name)
		}
		sel[i] = v
	}
	key, _ := req.str("key")
	if key == "" {
		key = keyHeader
	}
	if !cardKeyRE.MatchString(key) {
		return nil, refuse("siding-card requires an idempotency key")
	}
	if err := reservedKey(key); err != nil {
		return nil, err
	}
	rt, err := s.route(ctx, req)
	if err != nil {
		return nil, err
	}
	silent, err := req.flag("silent")
	if err != nil {
		return nil, err
	}
	if s.hubs == nil {
		return receipt{Conversation: rt.Conversation, Reason: "operator_not_configured", FailureKind: permanent}, nil
	}
	// The post holds the thread's draft gate through OutboundPosted below.
	unlock, err := s.relay.LockThreadPost(ctx, rt.Thread)
	if err != nil {
		return receipt{Conversation: rt.Conversation, Reason: reasonNotSent, FailureKind: transient}, nil
	}
	defer unlock()
	mid, already, err := s.hubs.SidingCard(ctx, hubs.SidingRequest{Depot: sel[0], Flow: sel[1], Stage: sel[2], Group: sel[3],
		Thread: rt.Thread, Silent: silent, Key: key})
	var ce *yard.CallError
	var r receipt
	switch {
	case err == nil:
		r = receipt{Delivered: true, MessageID: strconv.FormatInt(mid, 10), Already: already}
		if mid > 0 && !already {
			s.relay.OutboundPosted(rt.Thread, rt.Conversation)
		}
	case errors.Is(err, hubs.ErrAmbiguous):
		r = receipt{Reason: reasonAmbiguous, FailureKind: permanent}
	case errors.Is(err, store.ErrFingerprintMismatch):
		r = receipt{Reason: "idempotency_key_conflict", FailureKind: permanent}
	case errors.As(err, &ce):
		r = receipt{Reason: "yard_refused", FailureKind: permanent}
	default:
		r = cardReceipt(err)
	}
	r.Conversation = rt.Conversation
	return r, nil
}

func (s *Server) publish(ctx context.Context, req request, keyHeader, what, id string) (any, error) {
	key, _ := req.str("key")
	if key == "" {
		key = keyHeader
	}
	if !cardKeyRE.MatchString(key) {
		return nil, refuse("%s requires an idempotency key", what)
	}
	if err := reservedKey(key); err != nil {
		return nil, err
	}
	rt, err := s.route(ctx, req)
	if err != nil {
		return nil, err
	}
	silent, err := req.flag("silent")
	if err != nil {
		return nil, err
	}
	if s.cards == nil {
		return receipt{Conversation: rt.Conversation, Reason: "cards_not_owned", FailureKind: permanent}, nil
	}
	// The post holds the thread's draft gate through OutboundPosted below.
	unlock, err := s.relay.LockThreadPost(ctx, rt.Thread)
	if err != nil {
		return receipt{Conversation: rt.Conversation, Reason: reasonNotSent, FailureKind: transient}, nil
	}
	defer unlock()
	p, err := s.cards.Publish(ctx, cards.PublishRequest{CardID: id, ThreadID: rt.Thread, Silent: silent, Key: key})
	if p.MessageID > 0 && !p.Already {
		s.relay.OutboundPosted(rt.Thread, rt.Conversation)
	}
	r := cardReceipt(err)
	r.Conversation = rt.Conversation
	if err == nil {
		r.MessageID, r.Already = strconv.FormatInt(p.MessageID, 10), p.Already
	}
	return r, nil
}

// cardReceipt is a card call's answer.
func cardReceipt(err error) receipt {
	switch {
	case err == nil:
		return receipt{Delivered: true}
	case errors.Is(err, cards.ErrNoCard):
		return receipt{Reason: "card_not_found", FailureKind: permanent}
	case errors.Is(err, cards.ErrNotOpen):
		return receipt{Reason: "card_not_open", FailureKind: permanent}
	case errors.Is(err, cards.ErrStillOpen):
		return receipt{Reason: "card_still_open", FailureKind: permanent}
	case errors.Is(err, cards.ErrUnconfirmed):
		return receipt{Reason: reasonAmbiguous, FailureKind: permanent}
	case errors.Is(err, yard.ErrUnavailable), errors.Is(err, yard.ErrReplacing):
		return receipt{Reason: "yard_unavailable", FailureKind: transient}
	}
	return telegramReceipt(err)
}
