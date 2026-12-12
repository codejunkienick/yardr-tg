package cards

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// decidePageSize is how many cards one /decide page lists.
const decidePageSize = 6

// ErrNotOperator is a command from anyone but the paired operator in the
// paired chat.
var ErrNotOperator = errors.New("cards: not the paired operator")

// HandleDecide answers /decide in m's chat and topic: the open cards, a
// page at a time, each with a button that opens its card here. Paging and
// opening read the yard again on every tap.
func (s *Service) HandleDecide(ctx context.Context, m *tg.Message) error {
	if m == nil || !s.operator(m.From, m.Chat.ID) {
		return ErrNotOperator
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	text, rows, err := s.decideList(ctx, 0)
	if err != nil {
		s.opts.Log.Warn("cards: /decide list", "err", err)
		text, rows = tg.EscapeHTML(s.notice(s.cat.T("cards.notice.unavailable", nil))), nil
	}
	kb, bs := markup(rows, m.Chat.ID, 0, "", "", nil)
	sent, err := s.bot.SendMessage(ctx, tg.SendMessageParams{ChatID: m.Chat.ID, MessageThreadID: m.MessageThreadID,
		Text: text, ParseMode: tg.ParseModeHTML, ReplyMarkup: kb})
	if err != nil {
		return err
	}
	bindTo(bs, sent.MessageID)
	return s.st.PutCardButtons(ctx, sent.MessageID, bs, s.opts.Now())
}

// decideList is page of the open cards: its text and its rows.
func (s *Service) decideList(ctx context.Context, page int) (string, [][]button, error) {
	t, esc := s.cat.T, tg.EscapeHTML
	open, err := s.yard.Cards(ctx, yard.CardsQuery{User: s.yard.Actor(), State: yard.CardOpen})
	if err != nil {
		return "", nil, err
	}
	open = slices.DeleteFunc(open, func(c yard.Card) bool { return !c.Matches(s.opts.Filter) })
	if len(open) == 0 {
		return esc(t("decide.list.empty", nil)), [][]button{{{text: t("decide.button.refresh", nil), verb: verbPage}}}, nil
	}
	pages := (len(open) + decidePageSize - 1) / decidePageSize
	page = min(max(page, 0), pages-1)
	heading := t("decide.list.many", map[string]any{"count": len(open)})
	if len(open) == 1 {
		heading = t("decide.list.one", nil)
	}
	if pages > 1 {
		heading = t("decide.list.page", map[string]any{"heading": heading, "page": page + 1, "pages": pages})
	}
	lines := []string{"<b>" + esc(heading) + "</b>", ""}
	var rows [][]button
	for i, c := range open[page*decidePageSize : min((page+1)*decidePageSize, len(open))] {
		n := strconv.Itoa(i + 1)
		title := LocalizeCard(s.cat, &c).Title
		entry := n + ". " + s.kindLabel(c.Kind) + ": " + clamp(title, 100)
		if c.Bead != "" {
			entry += " · " + c.Bead
		}
		lines = append(lines, esc(entry))
		rows = append(rows, []button{{text: clamp(n+". "+title, buttonUnits), verb: verbOpen, cardID: c.ID}})
	}
	var nav []button
	if page > 0 {
		nav = append(nav, button{text: t("decide.button.prev", nil), verb: verbPage, choice: page - 1})
	}
	nav = append(nav, button{text: t("decide.button.refresh", nil), verb: verbPage, choice: page})
	if page < pages-1 {
		nav = append(nav, button{text: t("decide.button.next", nil), verb: verbPage, choice: page + 1})
	}
	return strings.Join(lines, "\n"), append(rows, nav), nil
}

// decidePage redraws a /decide list message at page.
func (s *Service) decidePage(ctx context.Context, m *tg.Message, page int) string {
	text, rows, err := s.decideList(ctx, page)
	if err != nil {
		return s.failed(err)
	}
	kb, bs := markup(rows, m.Chat.ID, m.MessageID, "", "", nil)
	if _, err := s.bot.EditMessageText(ctx, tg.EditMessageTextParams{ChatID: m.Chat.ID, MessageID: m.MessageID,
		Text: text, ParseMode: tg.ParseModeHTML, ReplyMarkup: kb}); err != nil {
		return s.failed(err)
	}
	if err := s.st.PutCardButtons(ctx, m.MessageID, bs, s.opts.Now()); err != nil {
		return s.failed(err)
	}
	return ""
}

// decideOpen shows a fresh copy of a listed card in the list's topic.
func (s *Service) decideOpen(ctx context.Context, m *tg.Message, id string) string {
	t := s.cat.T
	_, err := s.publish(ctx, PublishRequest{CardID: id, ThreadID: m.MessageThreadID, resurface: true}, true)
	switch {
	case errors.Is(err, ErrNoCard), errors.Is(err, ErrNotOpen):
		return t("cards.notice.closed", nil)
	case errors.Is(err, ErrUnconfirmed):
		return t("cards.notice.unconfirmed", nil)
	case err != nil:
		return s.failed(err)
	}
	return t("decide.notice.card_sent", nil)
}
