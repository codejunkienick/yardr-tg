package relay

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/media"
	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// ExtractFileID pulls Telegram's reusable file_id from a sent or edited media message.
func ExtractFileID(m *tg.Message, kind string) string {
	if m == nil {
		return ""
	}
	switch kind {
	case tg.KindPhoto:
		if len(m.Photo) > 0 {
			return m.Photo[len(m.Photo)-1].FileID
		}
	case tg.KindVideo:
		if m.Video != nil {
			return m.Video.FileID
		}
	case tg.KindDocument:
		if m.Document != nil {
			return m.Document.FileID
		}
	}
	return ""
}

// CarouselKeyboard builds the inline navigation and pick/action rows for page.
func CarouselKeyboard(c store.Carousel, page int) *tg.InlineKeyboardMarkup {
	prefix := config.CarouselCallbackPrefix + c.ID + ":"
	rows := [][]tg.InlineKeyboardButton{{
		{Text: "◀️", CallbackData: prefix + "prev"},
		{Text: fmt.Sprintf("%d / %d", page+1, len(c.Pages)), CallbackData: prefix + "noop"},
		{Text: "▶️", CallbackData: prefix + "next"},
	}}
	if c.PickLabel != "" {
		rows = append(rows, []tg.InlineKeyboardButton{{
			Text: c.PickLabel, CallbackData: prefix + "pick",
		}})
	}
	if len(c.Actions) > 0 {
		actRow := make([]tg.InlineKeyboardButton, len(c.Actions))
		for i, a := range c.Actions {
			actRow[i] = tg.InlineKeyboardButton{
				Text:         a.Text,
				CallbackData: prefix + "act:" + strconv.Itoa(i),
			}
		}
		rows = append(rows, actRow)
	}
	return &tg.InlineKeyboardMarkup{InlineKeyboard: rows}
}

func (r *Relay) carouselTap(ctx context.Context, q *tg.CallbackQuery) error {
	rest, ok := strings.CutPrefix(q.Data, config.CarouselCallbackPrefix)
	id, action, split := strings.Cut(rest, ":")
	if !ok || !split || id == "" || action == "" || q.Message == nil {
		r.answer(ctx, q, "", false)
		return nil
	}
	if action == "noop" {
		r.answer(ctx, q, "", false)
		return nil
	}
	mid := q.Message.MessageID
	unlock := r.LockMessageEdit(mid)
	defer unlock()

	c, found, err := r.st.Carousel(ctx, id)
	if err != nil {
		return err
	}
	replacing, err := r.st.PendingReplacement(ctx, mid)
	if err != nil {
		return err
	}
	if !found || c.MessageID != mid || c.Closed || replacing != "" || len(c.Pages) == 0 {
		r.answer(ctx, q, "", false)
		return nil
	}
	switch {
	case action == "prev" || action == "next":
		return r.carouselFlip(ctx, q, c, action == "next")
	case action == "pick":
		if c.PickLabel == "" {
			r.answer(ctx, q, "", false)
			return nil
		}
		return r.carouselPick(ctx, q, c, c.PickLabel, "pick")
	case strings.HasPrefix(action, "act:"):
		idx, err := strconv.Atoi(strings.TrimPrefix(action, "act:"))
		if err != nil || idx < 0 || idx >= len(c.Actions) {
			r.answer(ctx, q, "", false)
			return nil
		}
		act := c.Actions[idx]
		return r.carouselPick(ctx, q, c, act.Text, act.Value)
	default:
		r.answer(ctx, q, "", false)
		return nil
	}
}

func (r *Relay) carouselFlip(ctx context.Context, q *tg.CallbackQuery, c store.Carousel, forward bool) error {
	// Polling may replay the callback if advancing the cursor failed after the page commit.
	if c.LastCallbackID != "" && c.LastCallbackID == q.ID {
		r.answer(ctx, q, "", false)
		return nil
	}
	n := len(c.Pages)
	target := (c.CurrentPage - 1 + n) % n
	if forward {
		target = (c.CurrentPage + 1) % n
	}
	page := c.Pages[target]
	kb := CarouselKeyboard(c, target)
	parse := tg.ParseModeNone
	if c.Format == "html" {
		parse = tg.ParseModeHTML
	}
	var err error
	if page.Attachment != "" {
		var file tg.InputFile
		if page.FileID != "" {
			file = tg.InputFile{FileID: page.FileID}
		} else {
			ob, perr := media.PrepareOutbound(r.cfg, page.Kind, page.Attachment)
			if perr != nil {
				r.log.Warn("relay: carousel slide file unavailable", "carousel", c.ID, "page", target, "err", perr)
				r.answer(ctx, q, "", false)
				return nil
			}
			file = ob.File
		}
		im := tg.InputMedia{Type: page.Kind, File: file}
		if strings.TrimSpace(page.Text) != "" {
			im.Caption, im.ParseMode = page.Text, parse
		}
		var edited *tg.Edited
		edited, err = r.bot.EditMessageMedia(ctx, tg.EditMessageMediaParams{
			ChatID: r.cfg.Bot.ChatID, MessageID: c.MessageID, Media: im, PlainFallback: true, ReplyMarkup: kb,
		})
		if err == nil && page.FileID == "" && edited != nil && edited.Message != nil {
			if fid := ExtractFileID(edited.Message, page.Kind); fid != "" {
				c.Pages[target].FileID = fid
			}
		}
	} else {
		_, err = r.bot.EditMessageText(ctx, tg.EditMessageTextParams{
			ChatID: r.cfg.Bot.ChatID, MessageID: c.MessageID, Text: page.Text, ParseMode: parse,
			LinkPreviewOptions: &tg.LinkPreviewOptions{IsDisabled: true}, PlainFallback: true, ReplyMarkup: kb,
		})
	}
	if err != nil {
		r.log.Warn("relay: carousel flip failed", "carousel", c.ID, "page", target, "err", err)
		var apiErr *tg.APIError
		var valErr *tg.ValidationError
		if errors.As(err, &apiErr) || errors.As(err, &valErr) {
			r.answer(ctx, q, "", false)
			return nil
		}
		return err
	}
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if uerr := r.st.UpdateCarouselPage(save, c.ID, target, c.Pages, q.ID, r.now()); uerr != nil {
		r.log.Warn("relay: carousel page state not saved", "carousel", c.ID, "err", uerr)
		return uerr
	}
	r.answer(ctx, q, "", false)
	return nil
}

func (r *Relay) carouselPick(ctx context.Context, q *tg.CallbackQuery, c store.Carousel, label, value string) error {
	page := c.Pages[c.CurrentPage]
	slideText := page.Text
	if c.Format == "html" {
		if visible, err := tg.VisibleText(slideText); err == nil {
			slideText = visible
		}
	}
	midStr := strconv.FormatInt(c.MessageID, 10)
	hookText := fmt.Sprintf("[carousel pick | page: %d/%d | value: %s | message: %s]",
		c.CurrentPage+1, len(c.Pages), value, midStr)
	if strings.TrimSpace(slideText) != "" {
		hookText += " " + slideText
	}
	route, err := r.topics.route(ctx, c.ThreadID)
	if err != nil {
		return err
	}
	// A removed or unserved topic no longer has an agent destination for this carousel.
	if route.Conversation != c.ConversationID {
		r.log.Info("relay: carousel pick dropped; topic no longer served", "carousel", c.ID, "conversation", c.ConversationID)
		r.answer(ctx, q, "", false)
		return nil
	}
	if _, err := r.deliver(ctx, route, "carousel-"+c.ID, yard.KindAction, hookText, &midStr, false); err != nil && !errors.Is(err, yard.ErrDropped) {
		return err
	}
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, cerr := r.st.CloseCarousel(save, c.ID, value, r.now()); cerr != nil {
		r.log.Warn("relay: carousel close not saved", "carousel", c.ID, "err", cerr)
		return cerr
	}
	r.closeCarouselMessage(ctx, c, page, label)
	r.answer(ctx, q, "✓ "+label, false)
	return nil
}

func (r *Relay) closeCarouselMessage(ctx context.Context, c store.Carousel, page store.CarouselPage, label string) {
	chat := r.cfg.Bot.ChatID
	parse := tg.ParseModeNone
	stamp := "✓ " + label
	if c.Format == "html" {
		parse = tg.ParseModeHTML
		stamp = "✓ " + tg.EscapeHTML(label)
	}
	updated := stamp
	if page.Text != "" {
		updated = page.Text + "\n" + stamp
	}
	visible := updated
	if c.Format == "html" {
		if v, err := tg.VisibleText(updated); err == nil {
			visible = v
		}
	}
	var err error
	if page.Attachment != "" {
		if tg.UTF16Len(visible) <= tg.MaxCaptionUnits {
			_, err = r.bot.EditMessageCaption(ctx, tg.EditMessageCaptionParams{
				ChatID: chat, MessageID: c.MessageID, Caption: updated, ParseMode: parse,
			})
		} else {
			_, err = r.bot.EditMessageReplyMarkup(ctx, tg.EditMessageReplyMarkupParams{
				ChatID: chat, MessageID: c.MessageID,
			})
		}
	} else {
		if tg.UTF16Len(visible) <= tg.MaxTextUnits {
			_, err = r.bot.EditMessageText(ctx, tg.EditMessageTextParams{
				ChatID: chat, MessageID: c.MessageID, Text: updated, ParseMode: parse,
				LinkPreviewOptions: &tg.LinkPreviewOptions{IsDisabled: true}, PlainFallback: true,
			})
		} else {
			_, err = r.bot.EditMessageReplyMarkup(ctx, tg.EditMessageReplyMarkupParams{
				ChatID: chat, MessageID: c.MessageID,
			})
		}
	}
	if err != nil {
		r.log.Warn("relay: carousel close edit failed", "carousel", c.ID, "msg", c.MessageID, "err", err)
	}
}
