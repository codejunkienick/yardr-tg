package cards

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// operator reports whether from, in chat, is the paired operator in the
// paired chat: the only sender a card takes a tap or a reply from.
func (s *Service) operator(from *tg.User, chat int64) bool {
	return from != nil && !from.IsBot && from.ID == s.opts.UserID && chat == s.opts.ChatID
}

// HandleCallback takes a tap on a card button (IsCallback data) and always
// answers the query, with a notice where there is one.
func (s *Service) HandleCallback(ctx context.Context, q *tg.CallbackQuery) error {
	notice := s.callback(ctx, q)
	return s.bot.AnswerCallbackQuery(ctx, tg.AnswerCallbackQueryParams{CallbackQueryID: q.ID, Text: notice})
}

func (s *Service) callback(ctx context.Context, q *tg.CallbackQuery) string {
	t := s.cat.T
	// Who tapped is checked before anything the tap names is read.
	if q.Message == nil || !s.operator(&q.From, q.Message.Chat.ID) {
		s.opts.Log.Warn("cards: tap refused: not the paired operator in the paired chat")
		return t("decide.notice.card_unauthorized", nil)
	}
	token, ok := strings.CutPrefix(q.Data, callbackPrefix)
	if !ok {
		return t("run.hook.button_changed", nil)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok, err := s.st.CardButtonByToken(ctx, token)
	if err != nil {
		s.opts.Log.Error("cards: read button", "err", err)
		return t("decide.notice.uncertain", nil)
	}
	if !ok || b.ChatID != q.Message.Chat.ID || b.MessageID != q.Message.MessageID {
		return t("run.hook.button_changed", nil)
	}
	switch b.Verb {
	case verbPage:
		return s.decidePage(ctx, q.Message, b.Choice)
	case verbOpen:
		return s.decideOpen(ctx, q.Message, b.CardID)
	}
	row, ok, err := s.st.CardByMessage(ctx, b.MessageID)
	if err != nil || !ok || row.CardID != b.CardID {
		return t("run.hook.button_changed", nil)
	}
	if row.State != store.CardOpen {
		return t("cards.notice.closed", nil)
	}
	switch b.Verb {
	case verbRefresh:
		if err := s.refresh(ctx, row.CardID, true); err != nil {
			return s.failed(err)
		}
		return ""
	case verbReport:
		return s.report(ctx, row)
	case verbCancel:
		delete(s.pending, row.MessageID)
		if err := s.refresh(ctx, row.CardID, true); err != nil {
			return s.failed(err)
		}
		return t("cards.notice.cancelled", nil)
	case verbConfirm:
		return s.confirm(ctx, row, b.Token, "")
	}
	return s.tap(ctx, row, b)
}

// failed is the notice of a read or draw that did not go through.
func (s *Service) failed(err error) string {
	s.opts.Log.Warn("cards: card not redrawn", "err", err)
	return s.cat.T("decide.notice.uncertain", nil)
}

// fresh reads the card of row again; a card the yard no longer has is
// closed, and nil comes back with the notice to give.
func (s *Service) fresh(ctx context.Context, row store.Card) (*yard.Card, string) {
	c, err := s.read(ctx, row.CardID)
	if errors.Is(err, yard.ErrNotFound) {
		rows, _ := s.openRows(ctx, row.CardID)
		if err := s.closeGone(ctx, rows); err != nil {
			s.opts.Log.Warn("cards: close gone card", "err", err)
		}
		return nil, s.cat.T("cards.notice.closed", nil)
	}
	if err != nil {
		return nil, s.failed(err)
	}
	if c.State == stateAnswered && row.Guard == guardOf(c) {
		if !s.canReviseDefault(c) {
			s.redrawQuiet(ctx, row, c)
			return nil, s.cat.T("cards.notice.closed", nil)
		}
		b, err := s.yard.GetBead(ctx, c.Bead)
		if err != nil {
			return nil, s.failed(err)
		}
		if b.ID != c.Bead || b.Status != "open" {
			return nil, s.cat.T("cards.notice.closed", nil)
		}
	}
	return c, ""
}

// tap takes a tap on one of a card's actions.
func (s *Service) tap(ctx context.Context, row store.Card, b store.CardButton) string {
	t := s.cat.T
	c, notice := s.fresh(ctx, row)
	if c == nil {
		return notice
	}
	if guardOf(c) != b.Guard {
		s.redrawQuiet(ctx, row, c)
		return t("decide.notice.ask_changed", nil)
	}
	a, ok := s.findAction(c, b.Verb, b.Choice)
	if !ok {
		s.redrawQuiet(ctx, row, c)
		return t("run.hook.button_changed", nil)
	}
	if needsWords(a, b.Choice) {
		if b.Choice > 0 {
			return t("cards.notice.needs_words_n", map[string]any{"n": b.Choice})
		}
		return t("cards.notice.needs_words", nil)
	}
	return s.run(ctx, row, c, a, cardAction(c, a, b.Choice, ""), "")
}

// run makes the write act on c, or arms its second step where the card
// takes one.
func (s *Service) run(ctx context.Context, row store.Card, c *yard.Card, a yard.CardActionSpec, act yard.CardAction, replyKey string) string {
	if !needsConfirm(c, a) {
		return s.act(ctx, row, act, replyKey, guardOf(c))
	}
	// weighed rides only the confirmed write, and only where the yard
	// says the action takes it.
	act.Weighed = a.RequiresWeighed && takes(a.Action, "weighed")
	p := &pending{act: act, guard: guardOf(c), token: newToken(), ask: c.Ask, until: s.opts.Now().Add(s.opts.ConfirmFor)}
	s.pending[row.MessageID] = p
	if err := s.redraw(ctx, row, c); err != nil {
		delete(s.pending, row.MessageID)
		return s.failed(err)
	}
	return s.cat.T("cards.notice.confirm", map[string]any{"s": int(s.opts.ConfirmFor / time.Second)})
}

// confirm takes the second step armed on row's message, named by the
// Confirm button's token.
func (s *Service) confirm(ctx context.Context, row store.Card, token, replyKey string) string {
	t := s.cat.T
	p := s.pending[row.MessageID]
	switch {
	case p == nil:
		s.refreshQuiet(ctx, row.CardID)
		return t("cards.notice.nothing_to_confirm", nil)
	case p.token != token:
		return t("run.hook.button_changed", nil)
	case !s.opts.Now().Before(p.until):
		delete(s.pending, row.MessageID)
		s.refreshQuiet(ctx, row.CardID)
		return t("cards.notice.confirm_expired", nil)
	}
	delete(s.pending, row.MessageID)
	c, notice := s.fresh(ctx, row)
	if c == nil {
		return notice
	}
	if guardOf(c) != p.guard {
		s.redrawQuiet(ctx, row, c)
		return t("decide.notice.ask_changed", nil)
	}
	return s.act(ctx, row, p.act, replyKey, p.guard)
}

// act makes one write on a card and redraws every message of it from the
// yard's answer: a stale guard (409) redraws the card as it now stands.
func (s *Service) act(ctx context.Context, row store.Card, act yard.CardAction, replyKey, guard string) string {
	t := s.cat.T
	if replyKey != "" {
		_, reserved, err := s.st.ReserveDelivery(ctx, replyKey, row.CardID+"@"+guard, s.opts.Now())
		if errors.Is(err, store.ErrFingerprintMismatch) || (err == nil && !reserved) {
			return t("decide.notice.already_handled", nil)
		}
		if err != nil {
			s.opts.Log.Warn("cards: reserve reply", "card", row.CardID, "err", err)
			return t("decide.notice.uncertain", nil)
		}
	}
	res, err := s.yard.ActCard(ctx, act)
	var notice string
	var refused *yard.CallError
	status := store.DeliverySent
	switch {
	case err == nil && res.Replayed:
		notice = t("decide.notice.already_handled", nil)
	case err == nil:
		notice = t("decide.notice.recorded", nil)
	case errors.Is(err, yard.ErrConflict):
		notice = t("decide.notice.ask_changed", nil)
	case errors.Is(err, yard.ErrNotFound):
		notice = t("cards.notice.closed", nil)
	case errors.As(err, &refused) && !errors.Is(err, yard.ErrUnavailable):
		s.opts.Log.Warn("cards: action refused", "card", act.ID, "action", act.Action, "err", err)
		notice = t("decide.notice.action_refused", nil)
	default:
		// It may have run: the card is read again, never the write made
		// again; a retry is caught by the card's guard.
		s.opts.Log.Warn("cards: action uncertain", "card", act.ID, "action", act.Action, "err", err)
		notice = t("decide.notice.uncertain", nil)
		status = store.DeliveryAmbiguous
	}
	if replyKey != "" {
		save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if ferr := s.st.FinishDelivery(save, replyKey, status, "", s.opts.Now()); ferr != nil {
			s.opts.Log.Warn("cards: finish reply", "card", row.CardID, "err", ferr)
		}
	}
	if err := s.refresh(ctx, row.CardID, true); err != nil {
		s.opts.Log.Warn("cards: redraw after action", "card", row.CardID, "err", err)
	}
	return notice
}

func (s *Service) redrawQuiet(ctx context.Context, row store.Card, c *yard.Card) {
	if err := s.redraw(ctx, row, c); err != nil {
		s.opts.Log.Warn("cards: redraw", "card", row.CardID, "err", err)
	}
}

func (s *Service) refreshQuiet(ctx context.Context, id string) {
	if err := s.refresh(ctx, id, true); err != nil {
		s.opts.Log.Warn("cards: refresh", "card", id, "err", err)
	}
}

// report sends the card's Markdown preview as a document under its message.
func (s *Service) report(ctx context.Context, row store.Card) string {
	t := s.cat.T
	c, notice := s.fresh(ctx, row)
	if c == nil {
		return notice
	}
	if c.Preview == nil || c.Preview.Markdown == "" {
		return t("cards.notice.no_report", nil)
	}
	chat, thread, _ := parseConversation(row.ConversationID)
	name := filepath.Base(c.Preview.Filename)
	if name == "." || name == "/" || name == "" {
		name = "card.md"
	}
	_, err := s.bot.SendDocument(ctx, tg.SendMediaParams{
		ChatID: chat, MessageThreadID: thread, File: tg.FileBytes(name, []byte(c.Preview.Markdown)),
		ReplyParameters: &tg.ReplyParameters{MessageID: row.MessageID, AllowSendingWithoutReply: true},
	})
	if err != nil {
		s.opts.Log.Warn("cards: report not sent", "card", row.CardID, "err", err)
		return t("cards.notice.report_not_sent", nil)
	}
	return t("decide.notice.report_sent", nil)
}
