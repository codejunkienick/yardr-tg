package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"yardr-tg/internal/tg"
)

// apiWidget is /v1/widget: a widget message to the paired chat, or one of
// its topics, straight to Bot API sendWidget; the html is size-checked first.
// With a message_id it updates that widget's data instead, as /v1/widget/data.
func (s *Server) apiWidget(ctx context.Context, req request, key string) (any, error) {
	mid, err := req.positive("message_id")
	if err != nil {
		return nil, err
	}
	if mid > 0 {
		return s.apiWidgetData(ctx, req, key)
	}
	html, err := req.str("html")
	if err != nil || html == "" {
		return nil, refuse("html is required")
	}
	p := tg.SendWidgetParams{ChatID: s.cfg.Bot.ChatID, HTML: html, PublicData: req["public_data"], ChatData: req["chat_data"]}
	if p.MessageThreadID, err = req.positive("message_thread_id"); err != nil {
		return nil, err
	}
	w, err := req.positive("width")
	if err != nil {
		return nil, err
	}
	h, err := req.positive("height")
	if err != nil {
		return nil, err
	}
	p.Width, p.Height = int(w), int(h)
	for name, dst := range map[string]*string{"caption": &p.Caption, "parse_mode": &p.ParseMode} {
		if *dst, err = req.str(name); err != nil {
			return nil, err
		}
	}
	for name, dst := range map[string]*bool{"allow_queries": &p.AllowQueries,
		"disable_notification": &p.DisableNotification, "protect_content": &p.ProtectContent} {
		if *dst, err = req.flag(name); err != nil {
			return nil, err
		}
	}
	if req["reply_markup"] != nil {
		rm, err := s.widgetReplyMarkup(key, req["reply_markup"])
		if err != nil {
			return nil, err
		}
		p.ReplyMarkup = rm
	}
	m, err := s.bot.SendWidget(ctx, p)
	if err != nil {
		return s.widgetErr(err)
	}
	return receipt{Delivered: true, MessageID: strconv.FormatInt(m.MessageID, 10)}, nil
}

// widgetReplyMarkup validates reply_markup on /v1/widget so callers cannot
// smuggle bridge-owned or foreign inline_keyboard callback prefixes while
// keeping non-inline markup (such as force_reply) working.
func (s *Server) widgetReplyMarkup(key string, v any) (any, error) {
	if text, ok := v.(string); ok {
		var parsed any
		if json.Unmarshal([]byte(text), &parsed) != nil {
			return nil, refuse("reply_markup must be a JSON object")
		}
		v = parsed
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, refuse("reply_markup must be a JSON object")
	}
	ik, hasIK := m["inline_keyboard"]
	if !hasIK || ik == nil {
		return m, nil
	}
	if rows, ok := ik.([]any); ok && len(rows) == 0 {
		return m, nil
	}
	o := outbound{key: key}
	reason := s.agentKeyboard(&o, ik)
	if reason == "" && len(o.asks) > 0 {
		reason = "invalid_keyboard"
	}
	if reason != "" {
		return nil, refuse("reply_markup: %s", reason)
	}
	out := make(map[string]any, len(m))
	for k, val := range m {
		out[k] = val
	}
	out["inline_keyboard"] = o.keyboard.InlineKeyboard
	return out, nil
}

// apiWidgetData is /v1/widget/data: new public_data and chat_data for a
// widget message.
func (s *Server) apiWidgetData(ctx context.Context, req request, _ string) (any, error) {
	mid, err := req.positive("message_id")
	if err != nil || mid == 0 {
		return nil, refuse("message_id is required")
	}
	if req["public_data"] == nil && req["chat_data"] == nil {
		return nil, refuse("one of public_data and chat_data is required")
	}
	err = s.bot.EditMessageWidgetData(ctx, tg.EditMessageWidgetDataParams{
		ChatID: s.cfg.Bot.ChatID, MessageID: mid, PublicData: req["public_data"], ChatData: req["chat_data"]})
	if err != nil {
		return s.widgetErr(err)
	}
	return receipt{Delivered: true, MessageID: strconv.FormatInt(mid, 10)}, nil
}

// widgetErr is a request the client refused before sending (400), or the
// receipt that tells the caller whether a retry is safe. A send Telegram
// itself refused is logged with its description, so a 400's cause survives
// beyond the receipt's bare code.
func (s *Server) widgetErr(err error) (any, error) {
	var ve *tg.ValidationError
	if errors.As(err, &ve) {
		return nil, refuse("%s", ve.Error())
	}
	if s.log != nil {
		var api *tg.APIError
		var rl *tg.RateLimitError
		var de *tg.DeliveryError
		switch {
		case errors.As(err, &api):
			s.log.Warn("httpapi: widget rejected by Telegram",
				"method", api.Method, "code", api.Code, "description", api.Description)
		case errors.As(err, &rl):
			s.log.Warn("httpapi: widget rate limited",
				"method", rl.Method, "code", http.StatusTooManyRequests, "description", rl.Description)
		case errors.As(err, &de) && de.Kind == tg.ErrUnconfirmed:
			if de.Code != 0 {
				s.log.Warn("httpapi: widget delivery unconfirmed",
					"method", de.Method, "code", de.Code, "description", de.Description)
			} else {
				s.log.Warn("httpapi: widget delivery unconfirmed", "method", de.Method, "err", err)
			}
		case errors.As(err, &de):
			if de.Code != 0 {
				s.log.Warn("httpapi: widget not sent",
					"method", de.Method, "code", de.Code, "description", de.Description)
			} else {
				s.log.Warn("httpapi: widget not sent", "method", de.Method, "err", err)
			}
		default:
			s.log.Warn("httpapi: widget not sent", "err", err)
		}
	}
	return telegramReceipt(err), nil
}
