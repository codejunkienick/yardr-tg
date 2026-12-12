package cards

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"yardr-tg/internal/config"
	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// HandleReply takes a message that replies to a card message: an answer
// in words, a numbered choice, decline/later/take back, or the ask's
// number as a second step. handled is false with a nil error for a message
// that replies to no card message, which the caller routes as any other; a
// non-nil error with handled false is a pre-action lookup failure that must
// hold the update rather than fall through. A reply to a card from anyone
// but the paired operator is handled by dropping it; a non-nil error with
// handled true is a post-action notice failure only.
func (s *Service) HandleReply(ctx context.Context, m *tg.Message) (handled bool, err error) {
	if s == nil || m == nil || m.ReplyToMessage == nil {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok, err := s.st.CardByMessage(ctx, m.ReplyToMessage.MessageID)
	if err != nil {
		return false, fmt.Errorf("cards: lookup reply target: %w", err)
	}
	if !ok {
		return false, nil
	}
	chat, thread, ok := parseConversation(row.ConversationID)
	if !ok || chat != m.Chat.ID || m.ReplyToMessage.Chat.ID != chat || !s.operator(m.From, m.Chat.ID) {
		s.opts.Log.Warn("cards: reply refused: not the paired operator on the card's chat")
		return true, nil
	}
	key := replyKey(m)
	if _, seen, err := s.st.Delivery(ctx, key); err != nil {
		return false, fmt.Errorf("cards: lookup reply ledger: %w", err)
	} else if seen {
		if err := s.refresh(ctx, row.CardID, false); err != nil {
			s.opts.Log.Warn("cards: refresh after replayed reply", "card", row.CardID, "err", err)
		}
		return true, nil
	}
	notice := s.reply(ctx, row, m, key)
	if notice == "" || s.recorded(notice) {
		// The card redraws itself above as the receipt: nothing sent.
		return true, nil
	}
	_, err = s.bot.SendMessage(ctx, tg.SendMessageParams{ChatID: chat, MessageThreadID: thread, Text: s.notice(notice),
		ReplyParameters: &tg.ReplyParameters{MessageID: m.MessageID, AllowSendingWithoutReply: true}})
	return true, err
}

// recorded reports whether notice is act's for a write the yard took.
func (s *Service) recorded(notice string) bool {
	return notice == s.cat.T("decide.notice.recorded", nil) || notice == s.cat.T("decide.notice.already_handled", nil)
}

// notice is a plain bridge notice as the chat shows it, led by the
// configured prefix.
func (s *Service) notice(text string) string { return config.Notice(s.opts.SystemPrefix, text) }

func replyKey(m *tg.Message) string {
	return fmt.Sprintf("card-reply:%d:%d", m.Chat.ID, m.MessageID)
}

func (s *Service) reply(ctx context.Context, row store.Card, m *tg.Message, key string) string {
	t := s.cat.T
	if row.State != store.CardOpen {
		return t("cards.notice.closed", nil)
	}
	text := strings.TrimSpace(m.Text)
	if text == "" {
		return t("decide.reply.text_only", nil)
	}
	// The ask's number, exactly, is the second step armed on the card.
	if p := s.pending[row.MessageID]; p != nil && p.ask > 0 && text == strconv.FormatUint(p.ask, 10) {
		return s.confirm(ctx, row, p.token, key)
	}
	c, notice := s.fresh(ctx, row)
	if c == nil {
		return notice
	}
	if guardOf(c) != row.Guard {
		s.redrawQuiet(ctx, row, c)
		return t("decide.notice.ask_changed", nil)
	}
	if len(s.actions(c)) == 0 {
		return t("cards.local_only", nil)
	}
	verb, choice, words := s.parseReply(c, text)
	a, ok := s.findAction(c, verb, choice)
	if verb == "" || !ok || (words != "" && !takes(a.Action, "words") && !takes(a.Action, "note")) {
		return s.usage(c)
	}
	if needsWords(a, choice) && words == "" {
		return t("cards.notice.needs_words", nil)
	}
	return s.run(ctx, row, c, a, cardAction(c, a, choice, words), key)
}

// usage says how a reply answers c.
func (s *Service) usage(c *yard.Card) string {
	if ways := s.replyWays(s.actions(c)); len(ways) > 0 {
		return s.cat.T("cards.hint.reply", map[string]any{"ways": strings.Join(ways, " · ")})
	}
	return s.cat.T("cards.notice.use_buttons", nil)
}

// parseReply reads a reply to c: decline <reason>, take back <reason> and
// later in English or the catalog's language, <n> [words] for a card that
// offers numbered choices, else words for a card that takes them. verb is
// "" for none of these.
func (s *Service) parseReply(c *yard.Card, text string) (verb string, choice int, words string) {
	for _, kw := range []struct{ action, key, en string }{
		{"decline", "cards.word.decline", "decline"},
		{"take_back", "cards.word.take_back", "take back"},
	} {
		for _, word := range []string{kw.en, s.cat.T(kw.key, nil)} {
			if rest, ok := keyword(text, word); ok {
				return kw.action, 0, rest
			}
		}
	}
	for _, word := range []string{"later", s.cat.T("cards.word.later", nil)} {
		if strings.EqualFold(text, word) {
			return "defer", 0, ""
		}
	}
	if n, rest, ok := leadingNumber(text); ok {
		for _, a := range s.actions(c) {
			if len(a.Options) > 0 || len(a.Moves) > 0 {
				return a.Action, n, rest
			}
		}
	}
	for _, a := range s.actions(c) {
		if a.Action == "words" {
			return a.Action, 0, text
		}
	}
	return "", 0, ""
}

// keyword reports whether text starts with word, case aside, as a word of
// its own, and the rest after it. The match walks runes, so a fold that
// changes byte length and multi-byte whitespace both match safely.
func keyword(text, word string) (string, bool) {
	if word == "" {
		return "", false
	}
	rest := text
	for _, w := range word {
		if rest == "" {
			return "", false
		}
		r, n := utf8.DecodeRuneInString(rest)
		if !strings.EqualFold(string(r), string(w)) {
			return "", false
		}
		rest = rest[n:]
	}
	if rest != "" {
		if r, _ := utf8.DecodeRuneInString(rest); r != ':' && !unicode.IsSpace(r) {
			return "", false
		}
	}
	return strings.TrimSpace(strings.TrimPrefix(rest, ":")), true
}

// leadingNumber reads <n> [words]: one to three digits, then the end, a
// space, '.' or ')'.
func leadingNumber(text string) (int, string, bool) {
	i := 0
	for i < len(text) && i < 4 && text[i] >= '0' && text[i] <= '9' {
		i++
	}
	if i == 0 || i > 3 {
		return 0, "", false
	}
	rest := text[i:]
	if rest != "" && rest[0] != ' ' && rest[0] != '\n' && rest[0] != '.' && rest[0] != ')' {
		return 0, "", false
	}
	n, _ := strconv.Atoi(text[:i])
	rest = strings.TrimLeft(rest, ".)")
	return n, strings.TrimSpace(rest), n > 0
}
