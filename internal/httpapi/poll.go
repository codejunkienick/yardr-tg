package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// effectIDs resolves the friendly effect names /v1/send, /v1/rich and
// /v1/poll accept; anything else must be a raw numeric effect id.
var effectIDs = map[string]string{
	"fire": "5104841245755180586", "thumbs_up": "5107584321108051014", "like": "5107584321108051014",
	"thumbs_down": "5104858069142078462", "dislike": "5104858069142078462", "heart": "5159385139981059251",
	"party": "5046509860389126442", "confetti": "5046509860389126442", "poop": "5046589136895476101",
}

// resolveEffect is the effect field's id: a friendly name, a raw numeric id,
// or "" when absent. An unknown non-numeric name is refused by field, never
// echoed.
func resolveEffect(req request) (string, error) {
	name, err := req.str("effect")
	if err != nil {
		return "", err
	}
	if name == "" {
		return "", nil
	}
	if id, ok := effectIDs[name]; ok {
		return id, nil
	}
	for _, c := range name {
		if c < '0' || c > '9' {
			return "", refuse("effect is not a known name or effect id")
		}
	}
	return name, nil
}

// optInt is an optional integer field: its value and whether it was given.
func (r request) optInt(name string) (int, bool, error) {
	v, ok := r[name]
	if !ok || v == nil || v == "" {
		return 0, false, nil
	}
	var s string
	switch n := v.(type) {
	case json.Number:
		s = n.String()
	case string:
		s = n
	case float64:
		return int(n), true, nil
	default:
		return 0, false, refuse("%s must be an integer", name)
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, false, refuse("%s must be an integer", name)
	}
	return n, true, nil
}

// pollOptions is the options field: a list, or its JSON text.
func pollOptions(req request) ([]string, error) {
	v := req["options"]
	if text, ok := v.(string); ok {
		v = nil
		if json.Unmarshal([]byte(text), &v) != nil {
			return nil, refuse("options must be a JSON array of 2 to 12 non-empty strings")
		}
	}
	list, ok := v.([]any)
	if !ok || len(list) < 2 || len(list) > 12 {
		return nil, refuse("options must be a JSON array of 2 to 12 non-empty strings")
	}
	out := make([]string, len(list))
	for i, o := range list {
		text, ok := o.(string)
		if !ok || strings.TrimSpace(text) == "" {
			return nil, refuse("options must be a JSON array of 2 to 12 non-empty strings")
		}
		out[i] = text
	}
	return out, nil
}

// apiPoll is POST /v1/poll: a native Telegram poll to a topic, once under
// its key through the ledger.
func (s *Server) apiPoll(ctx context.Context, req request, keyHeader string) (any, error) {
	question, err := req.str("question")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(question) == "" {
		return nil, refuse("question is required")
	}
	options, err := pollOptions(req)
	if err != nil {
		return nil, err
	}
	p := tg.SendPollParams{ChatID: s.cfg.Bot.ChatID, Question: question}
	for i := range options {
		p.Options = append(p.Options, tg.InputPollOption{Text: options[i]})
	}
	var quiz, multiple bool
	if quiz, err = req.flag("quiz"); err != nil {
		return nil, err
	}
	if multiple, err = req.flag("multiple"); err != nil {
		return nil, err
	}
	if p.IsAnonymous, err = req.flag("anonymous"); err != nil {
		return nil, err
	}
	if p.DisableNotification, err = req.flag("silent"); err != nil {
		return nil, err
	}
	if p.Explanation, err = req.str("explanation"); err != nil {
		return nil, err
	}
	correct, hasCorrect, err := req.optInt("correct_option")
	if err != nil {
		return nil, err
	}
	open, hasOpen, err := req.optInt("open_period")
	if err != nil {
		return nil, err
	}
	if p.MessageEffectID, err = resolveEffect(req); err != nil {
		return nil, err
	}
	switch {
	case quiz && !hasCorrect:
		return nil, refuse("correct_option is required for a quiz")
	case quiz && (correct < 0 || correct >= len(options)):
		return nil, refuse("correct_option must index one of the options")
	case !quiz && hasCorrect:
		return nil, refuse("correct_option needs quiz")
	case !quiz && p.Explanation != "":
		return nil, refuse("explanation needs quiz")
	case quiz && multiple:
		return nil, refuse("multiple needs a regular poll")
	case hasOpen && (open < 5 || open > 600):
		return nil, refuse("open_period must be 5 to 600 seconds")
	}
	if quiz {
		p.Type, p.CorrectOptionID = tg.PollQuiz, &correct
	}
	p.AllowsMultipleAnswer = multiple && !quiz
	if hasOpen {
		p.OpenPeriod = open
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
	tid, err := req.positive("message_thread_id")
	if err != nil {
		return nil, err
	}
	if topic, _ := req.str("topic"); topic == "" && req["conversation"] == nil && tid > 0 {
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
	fp := fingerprint(map[string]any{"conversation": conv, "question": question, "options": options,
		"quiz": quiz, "correct": p.CorrectOptionID, "explanation": p.Explanation, "multiple": multiple,
		"anonymous": p.IsAnonymous, "open": p.OpenPeriod, "silent": p.DisableNotification, "effect": p.MessageEffectID})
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
		err = &tg.DeliveryError{Kind: tg.ErrNotSent, Method: "sendPoll", Err: err}
	} else {
		defer unlock()
		if m, err = s.bot.SendPoll(ctx, p); err == nil && m.MessageID == 0 {
			err = &tg.DeliveryError{Kind: tg.ErrUnconfirmed, Method: "sendPoll", Err: errors.New("no message in the answer")}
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
