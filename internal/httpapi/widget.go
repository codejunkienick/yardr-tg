package httpapi

import (
	"context"
	"errors"
	"strconv"

	"yardr-tg/internal/tg"
)

// apiWidget is /v1/widget: a widget message to the paired chat, or one of
// its topics, straight to Bot API sendWidget; the html is size-checked first.
func (s *Server) apiWidget(ctx context.Context, req request, _ string) (any, error) {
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
	p.ReplyMarkup = req["reply_markup"]
	m, err := s.bot.SendWidget(ctx, p)
	if err != nil {
		return widgetErr(err)
	}
	return receipt{Delivered: true, MessageID: strconv.FormatInt(m.MessageID, 10)}, nil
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
		return widgetErr(err)
	}
	return receipt{Delivered: true, MessageID: strconv.FormatInt(mid, 10)}, nil
}

// widgetErr is a request the client refused before sending (400), or the
// receipt that tells the caller whether a retry is safe.
func widgetErr(err error) (any, error) {
	var ve *tg.ValidationError
	if errors.As(err, &ve) {
		return nil, refuse("%s", ve.Error())
	}
	return telegramReceipt(err), nil
}
