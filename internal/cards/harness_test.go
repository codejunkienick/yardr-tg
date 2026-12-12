package cards

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"yardr-tg/internal/store"
	"yardr-tg/internal/testutil"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// The tests drive the real yard.Client over a fake yard.sock, the real
// tg.Client against a fake Bot API and the real store: only the two far
// ends are fakes.

const (
	opChat  = int64(42) // the paired private chat
	opUser  = int64(42) // the paired operator
	strange = int64(77) // anyone else
)

// fakeYard models cards for Cards, GetCard and ActCard over a
// testutil.Yard.
type fakeYard struct {
	*testutil.Yard
	t        *testing.T
	mu       sync.Mutex
	cards    map[string]*yard.Card
	order    []string
	keys     map[string]yard.CardActionResult
	conflict atomic.Int32 // the next ActCards answered 409
	hangUp   atomic.Bool  // the next ActCard runs, then hangs up
}

func newFakeYard(t *testing.T) *fakeYard {
	f := &fakeYard{Yard: testutil.NewYard(t), t: t, cards: map[string]*yard.Card{}, keys: map[string]yard.CardActionResult{}}
	for _, m := range []string{"Cards", "GetCard", "ActCard"} {
		f.Handle(m, func(w http.ResponseWriter, r *http.Request) { f.serveCall(w, m, r) })
	}
	return f
}

func (f *fakeYard) put(c yard.Card) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.cards[c.ID]; !ok {
		f.order = append(f.order, c.ID)
	}
	f.cards[c.ID] = &c
}

// edit changes a card as the yard would (decided elsewhere, say).
func (f *fakeYard) edit(id string, fn func(c *yard.Card)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f.cards[id])
}

func (f *fakeYard) remove(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.cards, id)
}

// acts are the ActCard requests taken.
func (f *fakeYard) acts() []yard.CardAction {
	var out []yard.CardAction
	for _, c := range f.Called("ActCard") {
		var a struct{ Req yard.CardAction }
		if err := json.Unmarshal([]byte(c.Raw), &a); err != nil {
			f.t.Fatalf("ActCard req: %v", err)
		}
		out = append(out, a.Req)
	}
	return out
}

func (f *fakeYard) serveCall(w http.ResponseWriter, m string, r *http.Request) {
	var args struct {
		ID      string          `json:"id"`
		Preview bool            `json:"include_preview"`
		Req     yard.CardAction `json:"req"`
	}
	if err := json.NewDecoder(r.Body).Decode(&args); err != nil {
		testutil.JSON(w, 200, testutil.Refusal("error", m+" args"))
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch m {
	case "Cards":
		out := []yard.Card{}
		for _, id := range f.order {
			if c := f.cards[id]; c != nil && c.State == yard.CardOpen {
				cp := *c
				cp.Preview = nil
				out = append(out, cp)
			}
		}
		testutil.JSON(w, 200, map[string]any{"result": out})
	case "GetCard":
		c := f.cards[args.ID]
		if c == nil {
			testutil.JSON(w, 200, testutil.Refusal("not-found", "no card "+args.ID))
			return
		}
		cp := *c
		if !args.Preview {
			cp.Preview = nil
		}
		testutil.JSON(w, 200, map[string]any{"result": cp})
	case "ActCard":
		status, res := f.act(args.Req)
		if f.hangUp.CompareAndSwap(true, false) {
			conn, _, _ := w.(http.Hijacker).Hijack()
			conn.Close()
			return
		}
		testutil.JSON(w, status, res)
	}
}

// act applies one action as yardr's ActCard does, in outline: the guard
// first, then the weighed gate, then the write.
func (f *fakeYard) act(a yard.CardAction) (int, any) {
	if res, ok := f.keys[a.IdempotencyKey]; ok && a.IdempotencyKey != "" {
		res.Replayed = true
		return 200, map[string]any{"result": res}
	}
	c := f.cards[a.ID]
	if c == nil {
		return 200, testutil.Refusal("not-found", "no card")
	}
	if f.conflict.Load() > 0 {
		f.conflict.Add(-1)
		return 409, testutil.Refusal("conflict", "the card moved")
	}
	if a.Turn != nil && *a.Turn != c.Turn || a.Held != nil && (c.Held == nil || *a.Held != *c.Held) || a.Revision != c.Revision {
		return 409, testutil.Refusal("conflict", "the card moved")
	}
	i := slices.IndexFunc(c.Actions, func(s yard.CardActionSpec) bool { return s.Action == a.Action })
	if i < 0 {
		return 200, testutil.Refusal("error", "not offered")
	}
	spec := c.Actions[i]
	if spec.RequiresWeighed && !a.Weighed {
		return 200, testutil.Refusal("error", "weighty: weighed")
	}
	if spec.RequiresWords && a.Words == "" {
		return 200, testutil.Refusal("error", "words")
	}
	d := &yard.CardDecision{By: "operator", Option: a.Option}
	switch a.Action {
	case "defer":
		c.State = "put aside"
		c.Actions = slices.DeleteFunc(c.Actions, func(s yard.CardActionSpec) bool { return s.Action == "defer" })
	case "decline":
		c.State, d.Words, c.Actions = "declined", a.Words, nil
	case "take_back":
		c.State, d.Words, c.Actions = "taken back", a.Words, nil
	case "move":
		delete(f.cards, c.ID)
		res := yard.CardActionResult{ID: a.ID, Action: a.Action}
		f.keys[a.IdempotencyKey] = res
		return 200, map[string]any{"result": res}
	default:
		c.State, d.Words, c.Actions = "answered", a.Words, nil
		if a.Option >= 1 && a.Option <= len(c.Options) {
			d.OptionLabel = c.Options[a.Option-1].Label
		}
	}
	c.Turn++
	c.Decision = d
	res := yard.CardActionResult{ID: a.ID, Action: a.Action, State: c.State, Turn: c.Turn}
	f.keys[a.IdempotencyKey] = res
	return 200, map[string]any{"result": res}
}

// ---- harness ------------------------------------------------------------

type harness struct {
	t    *testing.T
	y    *fakeYard
	tgf  *testutil.Telegram
	st   *store.Store
	s    *Service
	logs *bytes.Buffer
	db   string

	mu  sync.Mutex
	now time.Time
	seq int64
}

var t0 = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

func newHarness(t *testing.T, with ...func(*Options)) *harness {
	t.Helper()
	h := &harness{t: t, now: t0, logs: &bytes.Buffer{}, seq: 1000}
	h.y = newFakeYard(t)
	var bot *tg.Client
	h.tgf, bot = testutil.NewTelegram(t)
	h.tgf.Strict = true
	h.db = filepath.Join(t.TempDir(), "state.db")
	st, err := store.Open(context.Background(), h.db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h.st = st
	opts := Options{ChatID: opChat, UserID: opUser, Lang: "en", Now: h.clock,
		Log: slog.New(slog.NewTextHandler(lockedWriter{h}, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	for _, w := range with {
		w(&opts)
	}
	if h.s, err = New(h.y.Client(t, "operator"), bot, st, opts); err != nil {
		t.Fatal(err)
	}
	return h
}

type lockedWriter struct{ h *harness }

func (w lockedWriter) Write(p []byte) (int, error) {
	w.h.mu.Lock()
	defer w.h.mu.Unlock()
	return w.h.logs.Write(p)
}

func (h *harness) clock() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.now
}

func (h *harness) advance(d time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.now = h.now.Add(d)
}

func (h *harness) ctx() context.Context {
	c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	h.t.Cleanup(cancel)
	return c
}

// publish shows card id in the chat and answers its message.
func (h *harness) publish(id string) int64 {
	h.t.Helper()
	pub, err := h.s.Publish(h.ctx(), PublishRequest{CardID: id})
	if err != nil {
		h.t.Fatalf("publish %s: %v", id, err)
	}
	return pub.MessageID
}

// button is the callback data of the button of message msg whose text
// holds label.
func (h *harness) button(msg int64, label string) string {
	h.t.Helper()
	return testutil.Button(h.t, h.tgf.Message(msg).Keyboard, label)
}

// tapAs taps data on message msg of chat as user from, and answers the
// notice the tap was answered with.
func (h *harness) tapAs(from, chat, msg int64, data string) string {
	h.t.Helper()
	n := len(h.tgf.Answers())
	q := callbackQuery(from, chat, msg, data)
	if m, ok := h.tgf.Find(msg); ok {
		q.Message.MessageThreadID = m.Thread
	}
	if err := h.s.HandleCallback(h.ctx(), q); err != nil {
		h.t.Fatalf("callback: %v", err)
	}
	got := h.tgf.Answers()
	if len(got) != n+1 {
		h.t.Fatalf("callback answered %d times", len(got)-n)
	}
	return got[n]
}

// tap is the operator tapping the button labelled on message msg.
func (h *harness) tap(msg int64, label string) string {
	h.t.Helper()
	return h.tapAs(opUser, opChat, msg, h.button(msg, label))
}

// replyAs replies text to message msg as user from in chat; it answers
// whether the reply was the card's and the bot's reply text, if any.
// Any reaction on the reply fails the test: absorbed replies stay silent.
func (h *harness) replyAs(from, chat, msg int64, text string) (bool, string) {
	h.t.Helper()
	h.mu.Lock()
	h.seq++
	id := h.seq
	h.mu.Unlock()
	before, reacted := len(h.tgf.Called("sendMessage")), len(h.tgf.Called("setMessageReaction"))
	m := &tg.Message{MessageID: id, From: &tg.User{ID: from}, Chat: tg.Chat{ID: chat, Type: "private"}, Text: text,
		ReplyToMessage: &tg.Message{MessageID: msg, Chat: tg.Chat{ID: chat, Type: "private"}}}
	handled, err := h.s.HandleReply(h.ctx(), m)
	if err != nil {
		h.t.Fatalf("reply: %v", err)
	}
	if len(h.tgf.Called("setMessageReaction")) > reacted {
		h.t.Fatalf("automatic reaction on a card reply")
	}
	if sent := h.tgf.Called("sendMessage"); len(sent) > before {
		return handled, sent[len(sent)-1].Params.Text
	}
	return handled, ""
}

func (h *harness) reply(msg int64, text string) string {
	h.t.Helper()
	handled, notice := h.replyAs(opUser, opChat, msg, text)
	if !handled {
		h.t.Fatalf("reply to %d not handled", msg)
	}
	return notice
}

// row is the store's row of message msg.
func (h *harness) row(msg int64) store.Card {
	h.t.Helper()
	r, ok, err := h.st.CardByMessage(h.ctx(), msg)
	if err != nil || !ok {
		h.t.Fatalf("no card row for %d: %v", msg, err)
	}
	return r
}

func callbackQuery(from, chat, msg int64, data string) *tg.CallbackQuery {
	return &tg.CallbackQuery{ID: "q", From: tg.User{ID: from, FirstName: "x"},
		Message: &tg.Message{MessageID: msg, Chat: tg.Chat{ID: chat, Type: "private"}}, Data: data}
}

// labels are message msg's button texts, joined by "|".
func (h *harness) labels(msg int64) string {
	return strings.Join(testutil.Labels(h.tgf.Message(msg).Keyboard), "|")
}

// wantTap taps the labelled button and fails unless the notice is want.
func (h *harness) wantTap(msg int64, label, want string) {
	h.t.Helper()
	if got := h.tap(msg, label); got != want {
		h.t.Fatalf("tap %q answered %q, want %q", label, got, want)
	}
}

// wantTapData is wantTap for a token already in hand, as who.
func (h *harness) wantTapData(from, chat, msg int64, data, want string) {
	h.t.Helper()
	if got := h.tapAs(from, chat, msg, data); got != want {
		h.t.Fatalf("tap answered %q, want %q", got, want)
	}
}

// wantReply replies as the operator and fails unless the notice is want.
func (h *harness) wantReply(msg int64, text, want string) {
	h.t.Helper()
	if got := h.reply(msg, text); got != want {
		h.t.Fatalf("reply %q answered %q, want %q", text, got, want)
	}
}

// storeHolds says whether any row of the bridge's tables shows needle.
func storeHolds(t *testing.T, h *harness, needle string) bool {
	t.Helper()
	db, err := sql.Open("sqlite", h.db)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, table := range []string{"cards", "card_buttons", "deliveries", "cursor", "messages"} {
		rows, err := db.Query("SELECT * FROM " + table)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		vals, ptrs := make([]any, len(cols)), make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		for rows.Next() {
			rows.Scan(ptrs...)
			if strings.Contains(fmt.Sprint(vals), needle) {
				rows.Close()
				return true
			}
		}
		rows.Close()
	}
	return false
}
