package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"yardr-tg/internal/media"
	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// apiRich is /v1/rich: a Bot API rich message (InputRichMessage, a JSON
// object or its JSON text) to a topic, once under its key through the ledger.
func (s *Server) apiRich(ctx context.Context, req request, keyHeader string) (any, error) {
	var raw json.RawMessage
	switch v := req["rich_message"].(type) {
	case string:
		raw = json.RawMessage(v)
	case map[string]any:
		raw, _ = json.Marshal(v)
	default:
		return nil, refuse("rich_message must be a JSON object or its JSON text")
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || len(obj) == 0 {
		return nil, refuse("rich_message must be a non-empty JSON object")
	}
	key, err := req.str("key")
	if err != nil {
		return nil, err
	}
	if key == "" {
		key = keyHeader
	}
	if key == "" {
		key = randomHex(16)
	}
	if strings.TrimSpace(key) == "" || len(key) > maxKey {
		return nil, refuse("key must be non-blank and at most %d bytes", maxKey)
	}
	if err := reservedKey(key); err != nil {
		return nil, err
	}
	atts, err := richAttachments(req)
	if err != nil {
		return nil, err
	}
	replaceID, err := req.positive("replace_message_id")
	if err != nil {
		return nil, err
	}
	if replaceID == 0 && req["replace_message_id"] != nil && req["replace_message_id"] != "" {
		return nil, refuse("replace_message_id must be a positive integer")
	}
	p := tg.SendRichMessageParams{ChatID: s.cfg.Bot.ChatID, RichMessage: raw}
	if p.DisableNotification, err = req.flag("silent"); err != nil {
		return nil, err
	}
	if p.ProtectContent, err = req.flag("protect_content"); err != nil {
		return nil, err
	}
	if p.MessageEffectID, err = resolveEffect(req); err != nil {
		return nil, err
	}
	if replaceID > 0 && (len(atts) > 0 || p.DisableNotification || p.ProtectContent || p.MessageEffectID != "") {
		return nil, refuse("replace_message_id cannot be combined with effect, silent, protect_content or attachments")
	}
	tid, err := req.positive("message_thread_id")
	if err != nil {
		return nil, err
	}
	if topic, _ := req.str("topic"); topic == "" && (req["conversation"] == nil || req["conversation"] == "") && tid > 0 {
		req["conversation"] = yard.Conversation(s.cfg.Bot.ChatID, tid)
	}
	rt, err := s.route(ctx, req)
	if err != nil {
		return nil, err
	}
	if tid != 0 && tid != rt.Thread {
		return nil, refuse("message_thread_id must name the routed topic")
	}
	p.MessageThreadID = rt.Thread
	conv := rt.Conversation
	if keyboard(req["keyboard"]) {
		o := outbound{key: key}
		reason := s.agentKeyboard(&o, req["keyboard"])
		if reason == "" && len(o.asks) > 0 {
			reason = "invalid_keyboard"
		}
		if reason != "" {
			return receipt{Conversation: conv, Reason: reason, FailureKind: permanent}, nil
		}
		p.ReplyMarkup = o.keyboard
	}
	if replaceID > 0 {
		e, err := s.bot.EditMessageRichMessage(ctx, tg.EditMessageRichMessageParams{
			ChatID: p.ChatID, MessageID: replaceID, RichMessage: raw, ReplyMarkup: p.ReplyMarkup})
		r := telegramReceipt(err)
		r.Conversation = conv
		if err == nil {
			changed := !e.NotModified
			r.MessageID, r.Replaced, r.Changed = strconv.FormatInt(replaceID, 10), true, &changed
		}
		return r, nil
	}
	what := map[string]any{"conversation": conv, "rich": obj, "silent": p.DisableNotification,
		"protect": p.ProtectContent, "keyboard": p.ReplyMarkup}
	if p.MessageEffectID != "" {
		what["effect"] = p.MessageEffectID
	}
	// Every path passes the /v1/send policy before the ledger is touched.
	if len(atts) > 0 {
		paths := map[string]string{}
		for _, a := range atts {
			ob, err := media.PrepareOutbound(s.cfg, "", a.path)
			var oe *media.OutboundError
			if errors.As(err, &oe) {
				return receipt{Conversation: conv, Reason: oe.Reason, FailureKind: permanent}, nil
			} else if err != nil {
				return receipt{Conversation: conv, Reason: "attachment_file_unreadable", FailureKind: permanent}, nil
			}
			p.Attachments = append(p.Attachments, tg.RichAttachment{Name: a.name, File: ob.File})
			paths[a.name] = a.path
		}
		what["attachments"] = paths
	}
	fp := fingerprint(what)
	d, reserved, err := s.st.ReserveDeliveryIn(ctx, key, fp, conv, s.now())
	if errors.Is(err, store.ErrFingerprintMismatch) {
		return receipt{Conversation: conv, Reason: "idempotency_key_conflict", FailureKind: permanent}, nil
	}
	if err != nil || !reserved {
		r := ledgerReceipt(d, err)
		r.Conversation = conv
		return r, nil
	}
	var m tg.Message
	unlock, err := s.relay.LockThreadPost(ctx, rt.Thread)
	if err != nil {
		err = &tg.DeliveryError{Kind: tg.ErrNotSent, Method: "sendRichMessage", Err: err}
	} else {
		defer unlock()
		if m, err = s.bot.SendRichMessage(ctx, p); err == nil && m.MessageID == 0 {
			err = &tg.DeliveryError{Kind: tg.ErrUnconfirmed, Method: "sendRichMessage", Err: errors.New("no message in the answer")}
		}
	}
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	id := ""
	if err == nil {
		id = strconv.FormatInt(m.MessageID, 10)
	}
	r := telegramReceipt(err)
	r.Conversation = conv
	if ferr := s.st.FinishDelivery(save, key, statusOf(err), id, s.now()); ferr != nil {
		s.log.Error("httpapi: delivery outcome not recorded", "err", ferr)
	}
	if err == nil {
		r.MessageID = id
		s.relay.OutboundPosted(rt.Thread, conv)
	}
	return r, nil
}

type richAttachment struct{ name, path string }

var (
	attachNameRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	richFormKeys = map[string]bool{"chat_id": true, "message_thread_id": true, "rich_message": true,
		"disable_notification": true, "protect_content": true, "message_effect_id": true, "reply_markup": true}
)

// richAttachments reads attachments: {"name": "/abs/path"} (an object or its
// JSON text, 1 to 10 entries) naming the attach://<name> uploads, sorted by name.
func richAttachments(req request) ([]richAttachment, error) {
	const usage = "attachments must be a JSON object of 1 to 10 names to absolute file paths"
	var m map[string]string
	switch v := req["attachments"].(type) {
	case nil:
		return nil, nil
	case string:
		if json.Unmarshal([]byte(v), &m) != nil {
			return nil, refuse(usage)
		}
	case map[string]any:
		m = map[string]string{}
		for k, p := range v {
			ps, ok := p.(string)
			if !ok {
				return nil, refuse(usage)
			}
			m[k] = ps
		}
	default:
		return nil, refuse(usage)
	}
	if len(m) == 0 || len(m) > 10 {
		return nil, refuse(usage)
	}
	out := make([]richAttachment, 0, len(m))
	for k, p := range m {
		if !attachNameRE.MatchString(k) || richFormKeys[k] {
			return nil, refuse("attachment names must match [A-Za-z0-9_-]{1,64} and not be a form field")
		}
		out = append(out, richAttachment{k, p})
	}
	slices.SortFunc(out, func(a, b richAttachment) int { return strings.Compare(a.name, b.name) })
	return out, nil
}
