package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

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
	key, err := requestKey(req, keyHeader)
	if err != nil {
		return nil, err
	}
	if key == "" {
		key = randomHex(16)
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
	r, _, _ := s.deliverThroughLedger(ctx, ledgerDelivery{
		key:    key,
		fp:     fp,
		route:  rt,
		method: "sendPoll",
		send: func(ctx context.Context) (string, error) {
			m, err := s.bot.SendPoll(ctx, p)
			if err == nil && m.MessageID == 0 {
				err = &tg.DeliveryError{Kind: tg.ErrUnconfirmed, Method: "sendPoll", Err: errors.New("no message in the answer")}
			}
			if err != nil {
				return "", err
			}
			return strconv.FormatInt(m.MessageID, 10), nil
		},
	})
	return r, nil
}
