package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/i18n"
	"yardr-tg/internal/relay"
	"yardr-tg/internal/store"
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

// requestKey reads an optional idempotency key from req["key"] or keyHeader.
// An absent key returns ("", nil); a provided key must be non-blank, at most
// maxKey bytes, and outside the bridge's reserved key spaces.
func requestKey(req request, keyHeader string) (string, error) {
	key, err := req.str("key")
	if err != nil {
		return "", err
	}
	if key == "" {
		key = keyHeader
	}
	if key == "" {
		return "", nil
	}
	if strings.TrimSpace(key) == "" || len(key) > maxKey {
		return "", refuse("key must be non-blank and at most %d bytes", maxKey)
	}
	if err := reservedKey(key); err != nil {
		return "", err
	}
	return key, nil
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
	if errors.Is(err, relay.ErrUnresolved) || errors.Is(err, relay.ErrNoTopic) || errors.Is(err, relay.ErrConflict) {
		return rt, refuse("%s", err.Error())
	}
	return rt, err
}

// tellScope is the first 16 hex of a keyed tell's scope: the yard, its
// operator and the conversation, never the source name.
func (s *Server) tellScope(conv string) string {
	b, _ := json.Marshal(map[string]string{"conversation": conv, "yard": s.cfg.Yard, "yardr_operator": s.cfg.Yardr.Operator})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:16]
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
	// A blank key stays blank here: an ask-worded tell answers it with the
	// stable_idempotency_key_required receipt below, as before.
	given, err := req.str("key")
	if err != nil {
		return nil, err
	}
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
	given, err := requestKey(req, keyHeader)
	if err != nil {
		return nil, err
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
