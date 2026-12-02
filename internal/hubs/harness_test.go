package hubs

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// answer is a stub method's reply: a result, or an error code.
type answer struct {
	result any
	code   string
}

// stubYard serves POST /call/<method> on a unix socket from a map of
// answers, and records each call's body.
type stubYard struct {
	mu     sync.Mutex
	socket string
	on     map[string]func(body string) answer
	calls  []string // "<method> <body>"
}

func (y *stubYard) set(method string, fn func(body string) answer) {
	y.mu.Lock()
	defer y.mu.Unlock()
	y.on[method] = fn
}

func (y *stubYard) result(method string, v any) {
	y.set(method, func(string) answer { return answer{result: v} })
}

// called is the bodies of every call of method, in order.
func (y *stubYard) called(method string) []string {
	y.mu.Lock()
	defer y.mu.Unlock()
	var out []string
	for _, c := range y.calls {
		if m, body, _ := strings.Cut(c, " "); m == method {
			out = append(out, body)
		}
	}
	return out
}

func (y *stubYard) serve(w http.ResponseWriter, r *http.Request) {
	var body json.RawMessage
	_ = json.NewDecoder(r.Body).Decode(&body)
	method := r.PathValue("method")
	y.mu.Lock()
	y.calls = append(y.calls, method+" "+string(body))
	fn := y.on[method]
	y.mu.Unlock()
	a := answer{code: "error"}
	if fn != nil {
		a = fn(string(body))
	}
	if a.code != "" {
		json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": a.code, "message": "x"}})
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"result": a.result})
}

// fakeBot records what is drawn and numbers the messages it sends.
type fakeBot struct {
	mu          sync.Mutex
	next        int64
	sent        []tg.SendMessageParams
	edits       []tg.EditMessageTextParams
	notModified bool
	last        *tg.InlineKeyboardMarkup
	lastText    string
}

func (b *fakeBot) SendMessage(_ context.Context, p tg.SendMessageParams) (*tg.Message, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.next++
	b.sent = append(b.sent, p)
	if p.ReplyMarkup != nil || p.ParseMode != "" {
		b.last, b.lastText = p.ReplyMarkup, p.Text
	}
	return &tg.Message{MessageID: b.next, Chat: tg.Chat{ID: p.ChatID, Type: "private"}}, nil
}

func (b *fakeBot) EditMessageText(_ context.Context, p tg.EditMessageTextParams) (*tg.Edited, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.notModified {
		return &tg.Edited{NotModified: true}, nil
	}
	b.edits = append(b.edits, p)
	b.last, b.lastText = p.ReplyMarkup, p.Text
	return &tg.Edited{}, nil
}

func (b *fakeBot) AnswerCallbackQuery(context.Context, tg.AnswerCallbackQueryParams) error {
	return nil
}

const (
	chatID = 100
	userID = 7
)

type harness struct {
	t   *testing.T
	y   *stubYard
	bot *fakeBot
	s   *Service
	st  *store.Store
	now time.Time
}

// newHarness is a Service over a stub yard, with the switchable yardmaster
// and times in +05:00; edit changes the settings first.
func newHarness(t *testing.T, edit func(*config.Config)) *harness {
	dir, err := os.MkdirTemp("", "hb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	y := &stubYard{socket: filepath.Join(dir, "yard.sock"), on: map[string]func(string) answer{}}
	ln, err := net.Listen("unix", y.socket)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /call/{method}", y.serve)
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	st, err := store.Open(context.Background(), filepath.Join(dir, "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := &config.Config{Yard: "home", Language: "en", Timezone: time.FixedZone("+05", 5*3600),
		Bot: config.Bot{ChatID: chatID, UserID: userID},
		Yardr: config.Yardr{Home: dir, Operator: "nick", SwitchModel: &config.SwitchModel{Crew: "yardmaster", Timeout: 10,
			Picks: []config.SwitchPick{{ID: "opus", Label: "Opus", Kind: "claude", Model: "opus", Args: []string{}},
				{ID: "sonnet", Label: "Sonnet", Kind: "claude", Model: "sonnet", Args: []string{"--x"}}}}}}
	if edit != nil {
		edit(cfg)
	}
	client, err := yard.NewClient(yard.Options{Socket: y.socket, Actor: "nick", RetryFor: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, y: y, bot: &fakeBot{}, st: st, now: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)}
	if h.s, err = New(Options{Config: cfg, Yard: client, Bot: h.bot, Store: st, Now: func() time.Time { return h.now }}); err != nil {
		t.Fatal(err)
	}
	return h
}

func (h *harness) ctx() context.Context { return context.Background() }

// command sends /name args from the operator and is the message drawn.
func (h *harness) command(name, args string) int64 {
	h.t.Helper()
	m := &tg.Message{MessageID: 1, From: &tg.User{ID: userID}, Chat: tg.Chat{ID: chatID, Type: "private"}, Text: "/" + name}
	if err := h.s.HandleCommand(h.ctx(), m, name, args); err != nil {
		h.t.Fatal(err)
	}
	return h.bot.next
}

// button is the callback data of the last drawn button whose text holds
// label; every drawn button's data must fit Telegram's 64 bytes.
func (h *harness) button(label string) string {
	h.t.Helper()
	h.bot.mu.Lock()
	defer h.bot.mu.Unlock()
	found := ""
	if h.bot.last != nil {
		for _, row := range h.bot.last.InlineKeyboard {
			for _, b := range row {
				if len(b.CallbackData) > 64 {
					h.t.Fatalf("callback_data of %q is %d bytes", b.Text, len(b.CallbackData))
				}
				if found == "" && strings.Contains(b.Text, label) {
					found = b.CallbackData
				}
			}
		}
	}
	if found == "" {
		h.t.Fatalf("no button %q in %s", label, h.bot.lastText)
	}
	return found
}

func (h *harness) text() string {
	h.bot.mu.Lock()
	defer h.bot.mu.Unlock()
	return h.bot.lastText
}

// tapAs taps data on message msg as user from; it is the toast.
func (h *harness) tapAs(from, msg int64, data string) string {
	notice, _ := h.s.callback(h.ctx(), &tg.CallbackQuery{ID: "q", From: tg.User{ID: from}, Data: data,
		Message: &tg.Message{MessageID: msg, Chat: tg.Chat{ID: chatID, Type: "private"}}})
	return notice
}

func (h *harness) tap(msg int64, label string) string { return h.tapAs(userID, msg, h.button(label)) }

func (h *harness) contains(text string, want ...string) {
	h.t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			h.t.Errorf("missing %q in:\n%s", w, text)
		}
	}
}
