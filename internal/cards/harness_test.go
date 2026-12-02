package cards

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"yardr-tg/internal/store"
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

// yardCall is one call the fake yard took.
type yardCall struct {
	Method string
	Args   map[string]json.RawMessage
}

// fakeYard serves Cards, GetCard and ActCard over a model of cards, and
// /events from a channel of lines.
type fakeYard struct {
	t      *testing.T
	socket string

	mu       sync.Mutex
	cards    map[string]*yard.Card
	order    []string
	calls    []yardCall
	keys     map[string]yard.CardActionResult
	conflict int  // the next ActCards answered 409
	hangUp   bool // the next ActCard runs, then hangs up
	events   chan string
}

func newFakeYard(t *testing.T) *fakeYard {
	dir, err := os.MkdirTemp("", "ct")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	f := &fakeYard{t: t, socket: filepath.Join(dir, "yard.sock"), cards: map[string]*yard.Card{},
		keys: map[string]yard.CardActionResult{}, events: make(chan string, 16)}
	ln, err := net.Listen("unix", f.socket)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /call/{method}", f.serveCall)
	mux.HandleFunc("GET /events", f.serveEvents)
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return f
}

func (f *fakeYard) put(c yard.Card) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.cards[c.ID]; !ok {
		f.order = append(f.order, c.ID)
	}
	cp := c
	f.cards[c.ID] = &cp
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

func (f *fakeYard) taken(method string) []yardCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []yardCall
	for _, c := range f.calls {
		if c.Method == method {
			out = append(out, c)
		}
	}
	return out
}

// acts are the ActCard requests taken.
func (f *fakeYard) acts() []yard.CardAction {
	var out []yard.CardAction
	for _, c := range f.taken("ActCard") {
		var a yard.CardAction
		if err := json.Unmarshal(c.Args["req"], &a); err != nil {
			f.t.Fatalf("ActCard req: %v", err)
		}
		out = append(out, a)
	}
	return out
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func refusal(code, msg string) map[string]any {
	return map[string]any{"error": map[string]string{"code": code, "message": msg}}
}

func (f *fakeYard) serveCall(w http.ResponseWriter, r *http.Request) {
	m := r.PathValue("method")
	var args map[string]json.RawMessage
	body, _ := io.ReadAll(r.Body)
	if err := json.Unmarshal(body, &args); err != nil {
		f.t.Errorf("%s args: %v", m, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, yardCall{m, args})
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
		writeJSON(w, 200, map[string]any{"result": out})
	case "GetCard":
		var id string
		var preview bool
		json.Unmarshal(args["id"], &id)
		json.Unmarshal(args["include_preview"], &preview)
		c := f.cards[id]
		if c == nil {
			writeJSON(w, 200, refusal("not-found", "no card "+id))
			return
		}
		cp := *c
		if !preview {
			cp.Preview = nil
		}
		writeJSON(w, 200, map[string]any{"result": cp})
	case "ActCard":
		var a yard.CardAction
		if err := json.Unmarshal(args["req"], &a); err != nil {
			writeJSON(w, 200, refusal("error", "card action"))
			return
		}
		status, res := f.act(a)
		if f.hangUp {
			f.hangUp = false
			conn, _, _ := w.(http.Hijacker).Hijack()
			conn.Close()
			return
		}
		writeJSON(w, status, res)
	default:
		writeJSON(w, 200, refusal("error", "no such method "+m))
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
		return 200, refusal("not-found", "no card")
	}
	if f.conflict > 0 {
		f.conflict--
		return 409, refusal("conflict", "the card moved")
	}
	if a.Turn != nil && *a.Turn != c.Turn || a.Held != nil && (c.Held == nil || *a.Held != *c.Held) || a.Revision != c.Revision {
		return 409, refusal("conflict", "the card moved")
	}
	i := slices.IndexFunc(c.Actions, func(s yard.CardActionSpec) bool { return s.Action == a.Action })
	if i < 0 {
		return 200, refusal("error", "not offered")
	}
	spec := c.Actions[i]
	if spec.RequiresWeighed && !a.Weighed {
		return 200, refusal("error", "weighty: weighed")
	}
	if spec.RequiresWords && a.Words == "" {
		return 200, refusal("error", "words")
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

// serveEvents streams whatever lines arrive until the request ends.
func (f *fakeYard) serveEvents(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(200)
	w.(http.Flusher).Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case line := <-f.events:
			io.WriteString(w, line+"\n")
			w.(http.Flusher).Flush()
		}
	}
}

func (f *fakeYard) client(t *testing.T) *yard.Client {
	c, err := yard.NewClient(yard.Options{Socket: f.socket, Source: "tgbridge", Actor: "operator",
		Timeout: 2 * time.Second, RetryFor: 200 * time.Millisecond, RetryEvery: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// ---- Telegram -----------------------------------------------------------

// tgMessage is one message the fake Telegram holds.
type tgMessage struct {
	ID, Chat, Thread, ReplyTo int64
	Text                      string
	Keyboard                  [][]tg.InlineKeyboardButton
	Document                  string // name:content of a sent document
}

type tgCall struct {
	Method string
	Params tgParams
}

type tgParams struct {
	ChatID          int64                    `json:"chat_id"`
	MessageThreadID int64                    `json:"message_thread_id"`
	MessageID       int64                    `json:"message_id"`
	Text            string                   `json:"text"`
	ReplyMarkup     *tg.InlineKeyboardMarkup `json:"reply_markup"`
	ReplyParameters *tg.ReplyParameters      `json:"reply_parameters"`
	CallbackQueryID string                   `json:"callback_query_id"`
}

type fakeTG struct {
	t    *testing.T
	mu   sync.Mutex
	next int64
	msgs map[int64]*tgMessage
	all  []tgCall
	// down makes every request fail with a 502 (behind a proxy: maybe
	// carried out); refuse with a 400 (Telegram's own no).
	down, refuse bool
}

func newFakeTG(t *testing.T) (*fakeTG, *tg.Client) {
	f := &fakeTG{t: t, next: 100, msgs: map[int64]*tgMessage{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c := tg.New("123:secret")
	c.BaseURL, c.HTTP, c.RequestTimeout = srv.URL, srv.Client(), 5*time.Second
	return f, c
}

func (f *fakeTG) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	method := r.URL.Path[strings.LastIndexByte(r.URL.Path, '/')+1:]
	var p tgParams
	doc := ""
	ct, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if ct == "multipart/form-data" {
		mr := multipart.NewReader(r.Body, params["boundary"])
		for {
			part, err := mr.NextPart()
			if err != nil {
				break
			}
			b, _ := io.ReadAll(part)
			switch {
			case part.FileName() != "":
				doc = part.FileName() + ":" + string(b)
			case part.FormName() == "chat_id":
				fmt.Sscan(string(b), &p.ChatID)
			case part.FormName() == "reply_parameters":
				json.Unmarshal(b, &p.ReplyParameters)
			}
		}
	} else if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		f.t.Errorf("%s body: %v", method, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		writeJSON(w, 502, map[string]any{"ok": false, "error_code": 502, "description": "Bad Gateway"})
		return
	}
	if f.refuse {
		writeJSON(w, 400, map[string]any{"ok": false, "error_code": 400, "description": "Bad Request: chat not found"})
		return
	}
	f.all = append(f.all, tgCall{method, p})
	var kb [][]tg.InlineKeyboardButton
	if p.ReplyMarkup != nil {
		kb = p.ReplyMarkup.InlineKeyboard
	}
	switch method {
	case "sendMessage", "sendDocument":
		f.next++
		m := &tgMessage{ID: f.next, Chat: p.ChatID, Thread: p.MessageThreadID, Text: p.Text, Keyboard: kb, Document: doc}
		if p.ReplyParameters != nil {
			m.ReplyTo = p.ReplyParameters.MessageID
		}
		f.msgs[m.ID] = m
		writeJSON(w, 200, map[string]any{"ok": true, "result": map[string]any{
			"message_id": m.ID, "chat": map[string]any{"id": p.ChatID, "type": "private"}, "date": 1}})
	case "editMessageText":
		m := f.msgs[p.MessageID]
		if m == nil {
			writeJSON(w, 400, map[string]any{"ok": false, "error_code": 400, "description": "Bad Request: message to edit not found"})
			return
		}
		m.Text, m.Keyboard = p.Text, kb
		writeJSON(w, 200, map[string]any{"ok": true, "result": map[string]any{
			"message_id": m.ID, "chat": map[string]any{"id": p.ChatID, "type": "private"}, "date": 1}})
	case "answerCallbackQuery":
		writeJSON(w, 200, map[string]any{"ok": true, "result": true})
	default:
		f.t.Errorf("unexpected Telegram method %s", method)
		writeJSON(w, 400, map[string]any{"ok": false, "error_code": 400, "description": "Bad Request"})
	}
}

func (f *fakeTG) message(id int64) tgMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := f.msgs[id]
	if m == nil {
		f.t.Fatalf("no message %d", id)
	}
	return *m
}

func (f *fakeTG) calls(method string) []tgCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []tgCall
	for _, c := range f.all {
		if c.Method == method {
			out = append(out, c)
		}
	}
	return out
}

// lastSent is the newest message sent.
func (f *fakeTG) lastSent() tgMessage {
	f.mu.Lock()
	id := f.next
	f.mu.Unlock()
	return f.message(id)
}

// answers are the callback answers' texts, in order.
func (f *fakeTG) answers() []string {
	var out []string
	for _, c := range f.calls("answerCallbackQuery") {
		out = append(out, c.Params.Text)
	}
	return out
}

// ---- harness ------------------------------------------------------------

type harness struct {
	t    *testing.T
	y    *fakeYard
	tgf  *fakeTG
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
	h.tgf, bot = newFakeTG(t)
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
	if h.s, err = New(h.y.client(t), bot, st, opts); err != nil {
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
	m := h.tgf.message(msg)
	for _, row := range m.Keyboard {
		for _, b := range row {
			if strings.Contains(b.Text, label) {
				return b.CallbackData
			}
		}
	}
	h.t.Fatalf("message %d has no button %q in %v", msg, label, labels(m.Keyboard))
	return ""
}

func labels(kb [][]tg.InlineKeyboardButton) []string {
	var out []string
	for _, row := range kb {
		for _, b := range row {
			out = append(out, b.Text)
		}
	}
	return out
}

// tapAs taps data on message msg of chat as user from, and answers the
// notice the tap was answered with.
func (h *harness) tapAs(from, chat, msg int64, data string) string {
	h.t.Helper()
	n := len(h.tgf.answers())
	q := callbackQuery(from, chat, msg, data)
	h.tgf.mu.Lock()
	if m := h.tgf.msgs[msg]; m != nil {
		q.Message.MessageThreadID = m.Thread
	}
	h.tgf.mu.Unlock()
	if err := h.s.HandleCallback(h.ctx(), q); err != nil {
		h.t.Fatalf("callback: %v", err)
	}
	got := h.tgf.answers()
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
func (h *harness) replyAs(from, chat, msg int64, text string) (bool, string) {
	h.t.Helper()
	h.mu.Lock()
	h.seq++
	id := h.seq
	h.mu.Unlock()
	before := len(h.tgf.calls("sendMessage"))
	m := &tg.Message{MessageID: id, From: &tg.User{ID: from}, Chat: tg.Chat{ID: chat, Type: "private"}, Text: text,
		ReplyToMessage: &tg.Message{MessageID: msg, Chat: tg.Chat{ID: chat, Type: "private"}}}
	handled, err := h.s.HandleReply(h.ctx(), m)
	if err != nil {
		h.t.Fatalf("reply: %v", err)
	}
	sent := h.tgf.calls("sendMessage")
	if len(sent) > before {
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

// dumpStore is every row of the bridge's tables, as text.
func dumpStore(t *testing.T, h *harness) string {
	t.Helper()
	db, err := sql.Open("sqlite", h.db)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var b strings.Builder
	for _, table := range []string{"cards", "card_buttons", "deliveries", "cursor", "messages"} {
		rows, err := db.Query("SELECT * FROM " + table)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			rows.Scan(ptrs...)
			fmt.Fprintln(&b, table, vals)
		}
		rows.Close()
	}
	return b.String()
}
