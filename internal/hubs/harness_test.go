package hubs

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/store"
	"yardr-tg/internal/testutil"
	"yardr-tg/internal/tg"
)

const (
	chatID = 100
	userID = 7
)

type harness struct {
	t   *testing.T
	y   *testutil.Yard
	tg  *testutil.Telegram
	s   *Service
	st  *store.Store
	now time.Time
}

// newHarness is a Service over a fake yard and Telegram, with the
// switchable yardmaster and times in +05:00; edit changes the settings first.
func newHarness(t *testing.T, edit func(*config.Config)) *harness {
	h := &harness{t: t, y: testutil.NewYard(t), now: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)}
	dir := filepath.Dir(h.y.Socket)
	st, err := store.Open(context.Background(), filepath.Join(dir, "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := &config.Config{Yard: "home", Language: "en", Timezone: time.FixedZone("+05", 5*3600),
		Bot: config.Bot{ChatID: chatID, UserID: userID}, Telegram: config.Telegram{SystemPrefix: config.DefaultSystemPrefix},
		Yardr: config.Yardr{Home: dir, Operator: "nick", SwitchModel: &config.SwitchModel{Crew: "yardmaster", Timeout: 10,
			Picks: []config.SwitchPick{{ID: "opus", Label: "Opus", Kind: "claude", Model: "opus", Args: []string{}},
				{ID: "sonnet", Label: "Sonnet", Kind: "claude", Model: "sonnet", Args: []string{"--x"}}}}}}
	if edit != nil {
		edit(cfg)
	}
	var bot *tg.Client
	h.tg, bot = testutil.NewTelegram(t)
	h.st = st
	if h.s, err = New(Options{Config: cfg, Yard: h.y.Client(t, "nick"), Bot: bot, Store: st, Now: func() time.Time { return h.now }}); err != nil {
		t.Fatal(err)
	}
	return h
}

// called is the bodies of every yard call of method, in order.
func (h *harness) called(method string) []string {
	var out []string
	for _, c := range h.y.Called(method) {
		out = append(out, c.Raw)
	}
	return out
}

// drawn is the last hub drawn: sent or edited as HTML or with buttons.
func (h *harness) drawn() testutil.Params {
	var p testutil.Params
	for _, c := range h.tg.Called("sendMessage", "editMessageText") {
		if c.Params.ReplyMarkup != nil || c.Params.ParseMode != "" {
			p = c.Params
		}
	}
	return p
}

func (h *harness) ctx() context.Context { return context.Background() }

// command sends /name args from the operator and is the message drawn.
func (h *harness) command(name, args string) int64 {
	h.t.Helper()
	m := &tg.Message{MessageID: 1, From: &tg.User{ID: userID}, Chat: tg.Chat{ID: chatID, Type: "private"}, Text: "/" + name}
	if err := h.s.HandleCommand(h.ctx(), m, name, args); err != nil {
		h.t.Fatal(err)
	}
	return h.tg.Last().ID
}

// button is the callback data of the last drawn button whose text holds
// label.
func (h *harness) button(label string) string {
	h.t.Helper()
	var kb [][]tg.InlineKeyboardButton
	if d := h.drawn(); d.ReplyMarkup != nil {
		kb = d.ReplyMarkup.InlineKeyboard
	}
	return testutil.Button(h.t, kb, label)
}

func (h *harness) text() string { return h.drawn().Text }

// tapAs taps data on message msg as user from; it is the toast.
func (h *harness) tapAs(from, msg int64, data string) string {
	notice, _ := h.s.callback(h.ctx(), &tg.CallbackQuery{ID: "q", From: tg.User{ID: from}, Data: data,
		Message: &tg.Message{MessageID: msg, Chat: tg.Chat{ID: chatID, Type: "private"}}})
	return notice
}

func (h *harness) tap(msg int64, label string) string { return h.tapAs(userID, msg, h.button(label)) }

func (h *harness) reply(to int64, text string) (bool, string) {
	h.t.Helper()
	handled, err := h.s.HandleReply(h.ctx(), &tg.Message{MessageID: 50, From: &tg.User{ID: userID},
		Chat: tg.Chat{ID: chatID, Type: "private"}, Text: text, ReplyToMessage: &tg.Message{MessageID: to}})
	if err != nil {
		h.t.Fatal(err)
	}
	sent := h.tg.Called("sendMessage")
	return handled, sent[len(sent)-1].Params.Text
}

func (h *harness) contains(text string, want ...string) {
	h.t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			h.t.Errorf("missing %q in:\n%s", w, text)
		}
	}
}
