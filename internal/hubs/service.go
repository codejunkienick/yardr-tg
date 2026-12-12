// Package hubs is the operator's native commands over yard.sock: /yard (a
// tabbed status hub with bead controls), /crew (model switches), /nudge and
// /quota. Every open and every tap reads the yard again; nothing drawn is
// trusted past the tap that names it, and a write is checked only against
// the live state of what it names.
//
// A button's callback_data is hb1:<token>: a random token kept in the
// store's card_buttons table, bound to the chat and message it was drawn on,
// with what a tap does (verb, subject, guard). A tap names nothing the hub
// did not draw.
package hubs

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/i18n"
	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// Bot is the Telegram the hubs are drawn in; *tg.Client is one.
type Bot interface {
	SendMessage(ctx context.Context, p tg.SendMessageParams) (*tg.Message, error)
	EditMessageText(ctx context.Context, p tg.EditMessageTextParams) (*tg.Edited, error)
	AnswerCallbackQuery(ctx context.Context, p tg.AnswerCallbackQueryParams) error
}

// Options configure a Service.
type Options struct {
	Config   *config.Config
	Yard     *yard.Client
	Bot      Bot
	BotToken string
	Store    *store.Store
	Log      *slog.Logger
	Now      func() time.Time
}

// Service answers the hub commands and taps. Hub work is serialised.
type Service struct {
	cfg   *config.Config
	yard  *yard.Client
	bot   Bot
	token string
	st    *store.Store
	cat   *i18n.Catalog
	log   *slog.Logger
	now   func() time.Time
	tz    *time.Location

	mu sync.Mutex
}

// New is a Service over o; nil without [yardr] home and operator.
func New(o Options) (*Service, error) {
	if o.Config == nil || !o.Config.Yardr.OperatorActs() {
		return nil, nil
	}
	if o.Yard == nil || o.Bot == nil || o.Store == nil {
		return nil, errors.New("hubs: yard, bot and store are required")
	}
	cat, err := i18n.For(o.Config.Language)
	if err != nil {
		return nil, fmt.Errorf("hubs: %w", err)
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	tz := o.Config.Timezone
	if tz == nil {
		tz = time.UTC
	}
	return &Service{cfg: o.Config, yard: o.Yard, bot: o.Bot, token: o.BotToken, st: o.Store, cat: cat, log: o.Log, now: o.Now, tz: tz}, nil
}

func (s *Service) botToken() string {
	if s.token != "" {
		return s.token
	}
	if c, ok := s.bot.(*tg.Client); ok {
		return c.Token
	}
	return ""
}

func (s *Service) t(key string, args map[string]any) string { return s.cat.T(key, args) }

// notice is a plain bridge notice, led by [telegram] system_prefix.
func (s *Service) notice(text string) string { return config.Notice(s.cfg.Telegram.SystemPrefix, text) }

// ---- commands -------------------------------------------------------------

// natives are the hub commands in menu order, with their menu text key.
var natives = []struct{ name, menu string }{
	{"yard", "yard.menu"}, {"crew", "crew.menu"}, {"nudge", "nudge.menu"}, {"quota", "quota.menu"},
}

// Serves reports whether the hub answers /name: /crew needs a switchable
// crew, and a [[command]] or [[menu]] of the user's own keeps its name.
func (s *Service) Serves(name string) bool {
	if s == nil {
		return false
	}
	if name == "crew" && len(s.crews()) == 0 {
		return false
	}
	for _, c := range s.cfg.Commands {
		if c.Name == name {
			return false
		}
	}
	for _, m := range s.cfg.Menu {
		if m.Command == name {
			return false
		}
	}
	for _, n := range natives {
		if n.name == name {
			return true
		}
	}
	return false
}

// MenuCommands are the served hub commands for the chat's "/" menu.
func (s *Service) MenuCommands() []tg.BotCommand {
	var out []tg.BotCommand
	for _, n := range natives {
		if s.Serves(n.name) {
			out = append(out, tg.BotCommand{Command: n.name, Description: s.t(n.menu, nil)})
		}
	}
	return out
}

// operator reports whether from, in chat, is the paired operator in the
// paired private chat.
func (s *Service) operator(from *tg.User, chat tg.Chat) bool {
	return from != nil && !from.IsBot && from.ID == s.cfg.Bot.UserID && chat.ID == s.cfg.Bot.ChatID && chat.Type == "private"
}

// HandleCommand answers /name in m's chat and topic; the args are the words
// after it.
func (s *Service) HandleCommand(ctx context.Context, m *tg.Message, name, args string) error {
	if m == nil || !s.operator(m.From, m.Chat) || !s.Serves(name) {
		return errors.New("hubs: not the paired operator, or no such hub")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var v view
	switch name {
	case "yard":
		v = s.yardTab(ctx, tabFor(args))
	case "crew":
		v = s.crewOpen(ctx, strings.TrimSpace(args))
	case "nudge":
		v = s.nudgePicker(ctx)
	case "quota":
		v = s.quotaView(ctx)
	}
	return s.send(ctx, m.Chat.ID, m.MessageThreadID, 0, v)
}

// ---- callbacks ------------------------------------------------------------

// Prefix marks a hub button's callback_data; the rest is the token.
const Prefix = "hb1:"

// legacy are the v1 bridge's hub prefixes: a tap on a message it drew
// answers that the button is out of date.
var legacy = map[string]string{
	"yard:": "yard.bead.toast.invalid", "quota:": "yard.bead.toast.invalid", "crew:": "crew.notice.out_of_date",
	"switch-model:": "switch.notice.use_crew", "nudge:": "nudge.notice.stale_button",
}

// IsCallback reports whether callback data is the hub's to answer.
func IsCallback(data string) bool {
	if strings.HasPrefix(data, Prefix) {
		return true
	}
	for p := range legacy {
		if strings.HasPrefix(data, p) {
			return true
		}
	}
	return false
}

// HandleCallback takes a tap on a hub button and always answers the query.
func (s *Service) HandleCallback(ctx context.Context, q *tg.CallbackQuery) error {
	notice, alert := s.callback(ctx, q)
	return s.bot.AnswerCallbackQuery(ctx, tg.AnswerCallbackQueryParams{CallbackQueryID: q.ID, Text: notice, ShowAlert: alert})
}

func (s *Service) callback(ctx context.Context, q *tg.CallbackQuery) (string, bool) {
	// Who tapped is checked before anything the tap names is read.
	if q.Message == nil || !s.operator(&q.From, q.Message.Chat) {
		s.log.Warn("hubs: tap refused: not the paired operator in the paired chat")
		return s.t("yard.notice.unauthorized", nil), true
	}
	token, ok := strings.CutPrefix(q.Data, Prefix)
	if !ok {
		for p, key := range legacy {
			if strings.HasPrefix(q.Data, p) {
				return s.t(key, nil), false
			}
		}
		return s.t("yard.bead.toast.invalid", nil), false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok, err := s.st.CardButtonByToken(ctx, token)
	if err != nil {
		s.log.Error("hubs: read button", "err", err)
		return s.t("yard.notice.unavailable", nil), false
	}
	h, known := s.verbs()[b.Verb]
	if !ok || !known || b.ChatID != q.Message.Chat.ID || b.MessageID != q.Message.MessageID {
		return s.t("yard.bead.toast.invalid", nil), false
	}
	return h(ctx, q.Message, b)
}

// handler takes one tap of a verb; it answers the toast and whether it is
// an alert.
type handler func(ctx context.Context, m *tg.Message, b store.CardButton) (string, bool)

func (s *Service) verbs() map[string]handler {
	return map[string]handler{
		verbYardTab: s.tapYardTab, verbYardBead: s.tapYardBead, verbYardAct: s.tapYardAct,
		verbYardConfirm: s.tapYardConfirm, verbYardNudge: s.tapYardNudge,
		verbCrewList: s.tapCrewList, verbCrewOpen: s.tapCrewOpen, verbCrewPick: s.tapCrewPick,
		verbNudgeList: s.tapNudgeList, verbNudgePick: s.tapNudgePick, verbNudgeSend: s.tapNudgeSend,
		verbNudgeWords: s.tapNudgeWords, verbNudgeCancel: s.tapNudgeCancel,
		verbQuota: s.tapQuota, verbSidingFold: s.tapSidingFold, verbSidingLeave: s.tapSidingLeave,
	}
}

// ---- drawing --------------------------------------------------------------

// button is one drawn button: what a tap on it does.
type button struct {
	text    string
	verb    string
	subject string
	guard   string
	choice  int
}

// view is one hub message: HTML lines, each balanced on its own, and rows.
type view struct {
	lines []string
	rows  [][]button
}

// buttonUnits bounds one button's text.
const buttonUnits = 40

// textUnits bounds a hub message's HTML: under Telegram's 4,096 visible
// units, so a message never needs splitting.
const textUnits = tg.MaxTextUnits - 96

// text joins v's lines, dropping whole lines from the end past textUnits
// of visible text, as Telegram counts it: tags weigh nothing, an entity
// weighs what it shows.
func (v view) text() string {
	out := strings.Join(v.lines, "\n")
	for n := len(v.lines); visibleLen(out) > textUnits && n > 1; n-- {
		out = strings.Join(v.lines[:n-1], "\n") + "\n…"
	}
	return out
}

// visibleLen is out as Telegram counts it. Unparsable markup falls back
// to the raw length, so a broken line truncates rather than sends.
func visibleLen(out string) int {
	if v, err := tg.VisibleText(out); err == nil {
		return tg.UTF16Len(v)
	}
	return tg.UTF16Len(out)
}

func newToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("hubs: no randomness: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// markup mints rows' buttons; a button bound exactly as one of was (same
// subject, guard, verb and choice) keeps its token, so an unchanged redraw
// is the same markup.
func (s *Service) markup(rows [][]button, chat, message int64, was []store.CardButton) (*tg.InlineKeyboardMarkup, []store.CardButton) {
	if len(rows) == 0 {
		return nil, nil
	}
	kb := &tg.InlineKeyboardMarkup{}
	var bs []store.CardButton
	for _, row := range rows {
		var out []tg.InlineKeyboardButton
		for _, b := range row {
			bound := store.CardButton{ChatID: chat, MessageID: message, CardID: b.subject, Guard: b.guard, Verb: b.verb, Choice: b.choice}
			token := newToken()
			if i := slices.IndexFunc(was, func(w store.CardButton) bool { w.Token, w.CreatedAt = "", time.Time{}; return w == bound }); i >= 0 {
				token = was[i].Token
				was = slices.Delete(was, i, i+1)
			}
			bound.Token = token
			bs = append(bs, bound)
			out = append(out, tg.InlineKeyboardButton{Text: clamp(b.text, buttonUnits), CallbackData: Prefix + token})
		}
		kb.InlineKeyboard = append(kb.InlineKeyboard, out)
	}
	return kb, bs
}

// send draws v as a new message, a reply to replyTo where it is set.
func (s *Service) send(ctx context.Context, chat, thread, replyTo int64, v view) error {
	_, err := s.sendView(ctx, chat, thread, replyTo, false, v)
	return err
}

// sendView is send, silent where asked, answering the message sent.
func (s *Service) sendView(ctx context.Context, chat, thread, replyTo int64, silent bool, v view) (*tg.Message, error) {
	kb, bs := s.markup(v.rows, chat, 0, nil)
	p := tg.SendMessageParams{ChatID: chat, MessageThreadID: thread, Text: v.text(), ParseMode: tg.ParseModeHTML,
		LinkPreviewOptions: &tg.LinkPreviewOptions{IsDisabled: true}, ReplyMarkup: kb, DisableNotification: silent}
	if replyTo > 0 {
		p.ReplyParameters = &tg.ReplyParameters{MessageID: replyTo, AllowSendingWithoutReply: true}
	}
	m, err := s.bot.SendMessage(ctx, p)
	if err != nil {
		return nil, err
	}
	for i := range bs {
		bs[i].MessageID = m.MessageID
	}
	return m, s.st.PutCardButtons(ctx, m.MessageID, bs, s.now())
}

// show redraws m as v in place. A message Telegram says shows v already
// keeps the buttons it carries.
func (s *Service) show(ctx context.Context, m *tg.Message, v view) (unchanged bool, err error) {
	was, err := s.st.CardButtons(ctx, m.MessageID)
	if err != nil {
		return false, err
	}
	kb, bs := s.markup(v.rows, m.Chat.ID, m.MessageID, was)
	ed, err := s.bot.EditMessageText(ctx, tg.EditMessageTextParams{ChatID: m.Chat.ID, MessageID: m.MessageID,
		Text: v.text(), ParseMode: tg.ParseModeHTML, LinkPreviewOptions: &tg.LinkPreviewOptions{IsDisabled: true}, ReplyMarkup: kb})
	if err != nil {
		return false, err
	}
	if ed.NotModified {
		return true, nil
	}
	return false, s.st.PutCardButtons(ctx, m.MessageID, bs, s.now())
}

// redraw shows v on m and answers toast, or the edit failure's notice.
func (s *Service) redraw(ctx context.Context, m *tg.Message, v view, toast string) (string, bool) {
	if _, err := s.show(ctx, m, v); err != nil {
		s.log.Warn("hubs: redraw", "err", err)
		return s.t("yard.toast.edit_failed", nil), false
	}
	return toast, false
}

// ---- text -----------------------------------------------------------------

var esc = tg.EscapeHTML

func bold(s string) string { return "<b>" + esc(s) + "</b>" }
func code(s string) string { return "<code>" + esc(s) + "</code>" }

// clamp cuts s to n UTF-16 units, ending it with … where it was cut.
func clamp(s string, n int) string {
	if tg.UTF16Len(s) <= n {
		return s
	}
	units := 0
	for i, r := range s {
		u := 1
		if r >= 0x10000 {
			u = 2
		}
		if units+u > n-1 {
			return s[:i] + "…"
		}
		units += u
	}
	return s
}

// unavailable is the reason a read failed, in words for the operator: never
// the yard's own sentence, which may quote what was asked.
func (s *Service) unavailable(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return s.t("quota.timed_out", nil)
	case errors.Is(err, yard.ErrUnavailable), errors.Is(err, yard.ErrReplacing):
		return s.t("yard.notice.unavailable", nil)
	}
	return s.t("yard.notice.cli_failed", nil)
}

// span is d as <1m, 5m, 2h05m or 3d4h; "–" for none left.
func span(d time.Duration) string {
	switch {
	case d < 0:
		return "–"
	case d < time.Minute:
		return "<1m"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d/time.Hour), int(d%time.Hour/time.Minute))
	}
	return fmt.Sprintf("%dd%dh", int(d/(24*time.Hour)), int(d%(24*time.Hour)/time.Hour))
}

var weekdays = [...]string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

// stamp is t as "Thu 14:30" in the configured timezone; "14:30" when it is
// today there.
func (s *Service) stamp(t time.Time) string {
	t = t.In(s.tz)
	if y, m, d := s.now().In(s.tz).Date(); t.Year() == y && t.Month() == m && t.Day() == d {
		return t.Format("15:04")
	}
	return s.t("quota.weekday."+weekdays[t.Weekday()], nil) + " " + t.Format("15:04")
}

// timeout bounds ctx by secs seconds where they are set.
func timeout(ctx context.Context, secs int) (context.Context, context.CancelFunc) {
	if secs <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, time.Duration(secs)*time.Second)
}
