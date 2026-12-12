package cards

import (
	"context"
	"errors"
	"fmt"
	"time"

	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// markup is the keyboard of rows for a message of chat, each button with a
// fresh token bound to the message, the card and its guard; the Confirm
// button takes the armed step's token. messageID is 0 for a message not
// sent yet: bindTo sets it after.
func markup(rows [][]button, chat, messageID int64, cardID, guard string, p *pending) (*tg.InlineKeyboardMarkup, []store.CardButton) {
	if len(rows) == 0 {
		return nil, nil
	}
	kb := &tg.InlineKeyboardMarkup{}
	var bs []store.CardButton
	for _, row := range rows {
		var out []tg.InlineKeyboardButton
		for _, b := range row {
			token := newToken()
			if b.verb == verbConfirm && p != nil {
				token = p.token
			}
			id := cardID
			if b.cardID != "" {
				id = b.cardID
			}
			bs = append(bs, store.CardButton{Token: token, ChatID: chat, MessageID: messageID, CardID: id,
				Guard: guard, Verb: b.verb, Choice: b.choice})
			out = append(out, tg.InlineKeyboardButton{Text: b.text, CallbackData: callbackPrefix + token})
		}
		kb.InlineKeyboard = append(kb.InlineKeyboard, out)
	}
	return kb, bs
}

func bindTo(bs []store.CardButton, messageID int64) {
	for i := range bs {
		bs[i].MessageID = messageID
	}
}

// read is the card id as the yard has it now, with its preview.
func (s *Service) read(ctx context.Context, id string) (*yard.Card, error) {
	return s.yard.GetCard(ctx, id, true, s.opts.TZ)
}

// send draws and binds c in the chat's thread, optionally finishing delivery
// key and retiring older copies in the same bounded transaction.
func (s *Service) send(ctx context.Context, c *yard.Card, thread int64, silent bool, key string, retired ...int64) (int64, error) {
	d := s.draw(c, nil)
	guard := guardOf(c)
	kb, bs := markup(d.rows, s.opts.ChatID, 0, c.ID, guard, nil)
	m, err := s.bot.SendMessage(ctx, tg.SendMessageParams{
		ChatID: s.opts.ChatID, MessageThreadID: thread, Text: d.text, ParseMode: tg.ParseModeHTML,
		LinkPreviewOptions: &tg.LinkPreviewOptions{IsDisabled: true}, DisableNotification: silent, ReplyMarkup: kb,
	})
	if err == nil && (m == nil || m.MessageID <= 0) {
		err = &tg.DeliveryError{Kind: tg.ErrUnconfirmed, Method: "sendMessage", Err: errors.New("result has no message_id")}
	}
	if err != nil {
		return 0, err
	}
	bindTo(bs, m.MessageID)
	row := store.Card{MessageID: m.MessageID, CardID: c.ID, Kind: c.Kind, ConversationID: yard.Conversation(s.opts.ChatID, thread), Guard: guard}
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.st.BindCardDelivery(save, key, row, bs, s.opts.Now(), retired...); err != nil {
		return m.MessageID, fmt.Errorf("cards: bind sent card: %w", err)
	}
	for _, id := range retired {
		delete(s.pending, id)
		_, err := s.bot.EditMessageReplyMarkup(ctx, tg.EditMessageReplyMarkupParams{ChatID: s.opts.ChatID, MessageID: id})
		if err != nil && !refused(err) {
			s.opts.Log.Warn("cards: remove retired card keyboard", "err", err)
		}
	}
	return m.MessageID, nil
}

// pendingOn is the armed step of a message that still stands for c; an
// expired one, or one armed at another guard, is dropped.
func (s *Service) pendingOn(messageID int64, c *yard.Card) *pending {
	p := s.pending[messageID]
	if p == nil {
		return nil
	}
	if !s.opts.Now().Before(p.until) || p.guard != guardOf(c) || (!live(c) && !s.canReviseDefault(c)) {
		delete(s.pending, messageID)
		return nil
	}
	return p
}

// redraw edits the message of row to show c and binds it at c's guard; a
// card no longer live loses its buttons and its row is closed.
func (s *Service) redraw(ctx context.Context, row store.Card, c *yard.Card) error {
	chat, _, ok := parseConversation(row.ConversationID)
	if !ok {
		return errors.New("cards: a card row names no chat")
	}
	p := s.pendingOn(row.MessageID, c)
	guard := guardOf(c)
	keep := live(c) || (row.Guard == guard && s.canReviseDefault(c))
	d := s.draw(c, p)
	if !keep {
		d.rows = nil
	}
	kb, bs := markup(d.rows, chat, row.MessageID, c.ID, guard, p)
	_, err := s.bot.EditMessageText(ctx, tg.EditMessageTextParams{
		ChatID: chat, MessageID: row.MessageID, Text: d.text, ParseMode: tg.ParseModeHTML,
		LinkPreviewOptions: &tg.LinkPreviewOptions{IsDisabled: true}, ReplyMarkup: kb,
	})
	now := s.opts.Now()
	if !keep {
		// A refused edit (a message Telegram lost) closes the row as a
		// done one does; one that did not get through leaves it open, at
		// its old guard, for the next reconcile to draw again.
		delete(s.pending, row.MessageID)
		if err != nil && !refused(err) {
			return err
		}
		if _, cerr := s.st.CloseCardMessage(ctx, row.MessageID, nil, now); cerr != nil {
			return cerr
		}
		return err
	}
	if err != nil {
		return err
	}
	row.Guard = guard
	return s.st.BindCard(ctx, row, bs, now)
}

// refresh redraws every open message of card id from the yard; force
// redraws one already drawn at the card's guard too. A card the yard no
// longer has is closed with its buttons taken off.
func (s *Service) refresh(ctx context.Context, id string, force bool) error {
	rows, err := s.openRows(ctx, id)
	if err != nil || len(rows) == 0 {
		return err
	}
	c, err := s.read(ctx, id)
	if errors.Is(err, yard.ErrNotFound) {
		return s.closeGone(ctx, rows)
	}
	if err != nil {
		return err
	}
	var first error
	for _, row := range rows {
		if !force && row.Guard == guardOf(c) && !s.stepStale(ctx, row) {
			continue
		}
		if err := s.redraw(ctx, row, c); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// stepStale reports whether a message shows a second step that no longer
// stands (expired, or lost to a restart), or lacks one that does.
func (s *Service) stepStale(ctx context.Context, row store.Card) bool {
	p := s.pending[row.MessageID]
	if p != nil && !s.opts.Now().Before(p.until) {
		return true
	}
	bs, err := s.st.CardButtons(ctx, row.MessageID)
	if err != nil {
		return true
	}
	shown := false
	for _, b := range bs {
		shown = shown || b.Verb == verbConfirm
	}
	return shown != (p != nil)
}

// openRows are the open messages of card id.
func (s *Service) openRows(ctx context.Context, id string) ([]store.Card, error) {
	all, err := s.st.CardMessages(ctx, id)
	if err != nil {
		return nil, err
	}
	var out []store.Card
	for _, r := range all {
		if r.State == store.CardOpen {
			out = append(out, r)
		}
	}
	return out, nil
}

// closeGone takes the buttons off messages of a card the yard no longer
// has, and closes them; one whose edit did not get through stays open.
func (s *Service) closeGone(ctx context.Context, rows []store.Card) error {
	var first error
	for _, row := range rows {
		delete(s.pending, row.MessageID)
		if chat, _, ok := parseConversation(row.ConversationID); ok {
			_, err := s.bot.EditMessageText(ctx, tg.EditMessageTextParams{ChatID: chat, MessageID: row.MessageID,
				Text: tg.EscapeHTML(s.notice(s.cat.T("cards.notice.gone", nil))), ParseMode: tg.ParseModeHTML})
			if err != nil && first == nil {
				first = err
			}
			if err != nil && !refused(err) {
				continue // as redraw: open for the next reconcile to strip
			}
		}
		if _, err := s.st.CloseCardMessage(ctx, row.MessageID, nil, s.opts.Now()); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// refused reports whether Telegram itself turned a request down (a 4xx):
// sending it again would be turned down again.
func refused(err error) bool {
	var api *tg.APIError
	return errors.As(err, &api) && api.Code >= 400 && api.Code < 500
}
