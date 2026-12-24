package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"yardr-tg/internal/commands"
	"yardr-tg/internal/media"
	"yardr-tg/internal/relay"
	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
)

var allowedTagRE = regexp.MustCompile(`</?(?:b|strong|i|em|u|s|code|pre|a|blockquote|tg-spoiler)[\s>/]`)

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
	key, err := requestKey(req, keyHeader)
	if err != nil {
		return nil, err
	}
	if key == "" {
		return nil, refuse("key is required, in the body or the Idempotency-Key header")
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
// When key is non-empty, an existing non-failed delivery preserves its receipt
// and fingerprint checks across message-log eviction.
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
	var saved store.Delivery
	var hasSaved bool
	if key != "" {
		saved, hasSaved, err = s.st.Delivery(ctx, key)
		if err != nil {
			return relay.Route{}, err
		}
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
// foreign_callback_data. Copy and Mini App buttons have no callback
// and no ask row. A keyboard goes on text, one photo or one document (plus
// one video on replace_message_id), never on an album, a voice note or a video note.
func (s *Server) agentKeyboard(o *outbound, v any) string {
	if text, ok := v.(string); ok && json.Unmarshal([]byte(text), &v) != nil {
		return "invalid_keyboard"
	}
	rows, reason := commands.Rows(s.cfg.Mini, v)
	if reason != "" {
		return reason
	}
	if !keyboardFits(*o) {
		return "invalid_keyboard"
	}
	seen, id := map[string]bool{}, relay.AskID(o.key)
	for _, row := range rows {
		for _, b := range row {
			if b.CopyText != nil || b.WebApp != nil {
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
			case commands.ForCallback(s.cfg, b.CallbackData) == nil:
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
