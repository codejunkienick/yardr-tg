// Package testutil holds the far ends the package tests drive the real
// clients against: a Telegram Bot API and a yard.sock, each the least that
// answers what the bridge asks, recording every call.
package testutil

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// OpenStore opens a store in a fresh temp dir, closed with t.
func OpenStore(t testing.TB) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "bridge.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// ExecSQL runs one SQL statement against the SQLite database at path.
func ExecSQL(t testing.TB, path, query string) {
	t.Helper()
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(query); err != nil {
		t.Fatal(err)
	}
}

// JSON answers v with status.
func JSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// Wait polls until fn holds, failing t after five seconds.
func Wait(t testing.TB, what string, fn func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if fn() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// Params are the Bot API fields the tests read typed.
type Params struct {
	ChatID          int64                    `json:"chat_id"`
	MessageThreadID int64                    `json:"message_thread_id"`
	MessageID       int64                    `json:"message_id"`
	Text            string                   `json:"text"`
	ParseMode       string                   `json:"parse_mode"`
	ReplyMarkup     *tg.InlineKeyboardMarkup `json:"reply_markup"`
	ReplyParameters *tg.ReplyParameters      `json:"reply_parameters"`
}

// Call is one request a fake took: its body raw, as JSON (a positional
// yard call's under "args") and, for Telegram, typed.
type Call struct {
	Method string
	Raw    string
	Body   map[string]any
	Params Params
	Header http.Header
}

// Log is a fake's calls.
type Log struct {
	mu  sync.Mutex
	all []Call
}

// Record takes c.
func (l *Log) Record(c Call) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.all = append(l.all, c)
}

// Len is how many calls were taken.
func (l *Log) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.all)
}

// Called is every call of the methods so far, in order.
func (l *Log) Called(methods ...string) []Call {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []Call
	for _, c := range l.all {
		if slices.Contains(methods, c.Method) {
			out = append(out, c)
		}
	}
	return out
}

func decode(raw []byte) map[string]any {
	var v any
	_ = json.Unmarshal(raw, &v)
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{"args": v}
}

// Button is the callback data of the first button in kb whose text holds
// label; the test fails without one, or on data past Telegram's 64 bytes.
func Button(t testing.TB, kb [][]tg.InlineKeyboardButton, label string) string {
	t.Helper()
	found := ""
	for _, row := range kb {
		for _, b := range row {
			if len(b.CallbackData) > 64 {
				t.Fatalf("callback_data of %q is %d bytes", b.Text, len(b.CallbackData))
			}
			if found == "" && strings.Contains(b.Text, label) {
				found = b.CallbackData
			}
		}
	}
	if found == "" {
		t.Fatalf("no button %q in %q", label, Labels(kb))
	}
	return found
}

// Labels are kb's button texts, row by row.
func Labels(kb [][]tg.InlineKeyboardButton) []string {
	var out []string
	for _, row := range kb {
		for _, b := range row {
			out = append(out, b.Text)
		}
	}
	return out
}

// ---- yard.sock ----------------------------------------------------------

// Yard serves POST /call/{method} from per-method handlers (a method
// without one is refused) and streams GET /events from Events.
type Yard struct {
	Log
	Socket string
	Events chan string
	// EventsFunc, when set, serves GET /events itself (after is the
	// cursor asked for) instead of streaming Events.
	EventsFunc func(w http.ResponseWriter, r *http.Request, after string)
	mu         sync.Mutex
	on         map[string]http.HandlerFunc
	queued     map[string][]http.HandlerFunc
	opened     []string
}

// NewYard listens on a socket in a short temp dir: a unix socket path
// must fit 108 bytes, and t.TempDir's often does not.
func NewYard(t testing.TB) *Yard {
	dir, err := os.MkdirTemp("", "yt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	y := &Yard{Socket: filepath.Join(dir, "yard.sock"), Events: make(chan string, 16), on: map[string]http.HandlerFunc{}, queued: map[string][]http.HandlerFunc{}}
	ln, err := net.Listen("unix", y.Socket)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /call/{method}", y.call)
	mux.HandleFunc("GET /events", y.events)
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return y
}

// Handle answers method with fn, which may read the call's body again;
// "*" answers every method without its own.
func (y *Yard) Handle(method string, fn http.HandlerFunc) {
	y.mu.Lock()
	defer y.mu.Unlock()
	y.on[method] = fn
}

// Queue answers method's next calls with fns in order, the last for good;
// once drained, Handle's answer applies again.
func (y *Yard) Queue(method string, fns ...http.HandlerFunc) {
	y.mu.Lock()
	defer y.mu.Unlock()
	y.queued[method] = append(y.queued[method], fns...)
}

// OpenedAfter is the cursor of each GET /events so far.
func (y *Yard) OpenedAfter() []string {
	y.mu.Lock()
	defer y.mu.Unlock()
	return slices.Clone(y.opened)
}

// Result answers method with v; a string is raw JSON.
func (y *Yard) Result(method string, v any) {
	if s, ok := v.(string); ok {
		v = json.RawMessage(s)
	}
	y.Handle(method, func(w http.ResponseWriter, _ *http.Request) { JSON(w, 200, map[string]any{"result": v}) })
}

// Refuse answers method with the yard's error code.
func (y *Yard) Refuse(method, code string) {
	y.Handle(method, func(w http.ResponseWriter, _ *http.Request) { JSON(w, 200, Refusal(code, "refused")) })
}

// Refusal is the yard's error answer.
func Refusal(code, msg string) map[string]any {
	return map[string]any{"error": map[string]string{"code": code, "message": msg}}
}

func (y *Yard) call(w http.ResponseWriter, r *http.Request) {
	m := r.PathValue("method")
	raw, _ := io.ReadAll(r.Body)
	raw = bytes.TrimSpace(raw)
	r.Body = io.NopCloser(bytes.NewReader(raw))
	y.Record(Call{Method: m, Raw: string(raw), Body: decode(raw), Header: r.Header.Clone()})
	y.mu.Lock()
	var fn http.HandlerFunc
	if q := y.queued[m]; len(q) > 0 {
		fn = q[0]
		if len(q) > 1 {
			y.queued[m] = q[1:]
		}
	} else if fn = y.on[m]; fn == nil {
		fn = y.on["*"]
	}
	y.mu.Unlock()
	if fn == nil {
		JSON(w, 200, Refusal("error", "no such method "+m))
		return
	}
	fn(w, r)
}

func (y *Yard) events(w http.ResponseWriter, r *http.Request) {
	after := r.URL.Query().Get("after")
	y.mu.Lock()
	y.opened = append(y.opened, after)
	y.mu.Unlock()
	if y.EventsFunc != nil {
		y.EventsFunc(w, r, after)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(200)
	w.(http.Flusher).Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case line := <-y.Events:
			io.WriteString(w, line+"\n")
			w.(http.Flusher).Flush()
		}
	}
}

// Client is a yard client of the socket acting as actor, quick to give up.
func (y *Yard) Client(t testing.TB, actor string) *yard.Client {
	c, err := yard.NewClient(yard.Options{Socket: y.Socket, Source: "tgbridge", Actor: actor,
		Timeout: 2 * time.Second, RetryFor: 200 * time.Millisecond, RetryEvery: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// ---- Telegram -----------------------------------------------------------

// Message is one message the fake Telegram holds.
type Message struct {
	ID, Chat, Thread, ReplyTo int64
	Text                      string
	Keyboard                  [][]tg.InlineKeyboardButton
	Document                  string // name:content of a sent document
}

// Telegram is the Bot API: messages sent and edited (an edit to what a
// message shows already is "not modified"), getUpdates from Updates.
type Telegram struct {
	Log
	t       testing.TB
	mu      sync.Mutex
	next    int64
	msgs    map[int64]*Message
	Updates chan []map[string]any
	// Down answers 502 and Refuse 400 before the call is taken; Cut takes
	// a send or edit and hangs up; Conflict answers getUpdates 409.
	Down, Refuse, Cut, Conflict atomic.Bool
	// Reply optionally handles a recorded call before the default reply.
	Reply func(http.ResponseWriter, Call) bool
	// Strict fails the test on a method the fake does not model.
	Strict bool
	// Files are file contents by file_id for getFile and /file/bot...;
	// FileSizes the file_size getFile reports (absent: none); FailGetFile
	// refuses getFile; NoContentLength streams downloads unsized.
	Files           map[string][]byte
	FileSizes       map[string]int64
	FailGetFile     atomic.Bool
	NoContentLength atomic.Bool
	getFiles        atomic.Int64
	downloads       atomic.Int64
}

// GetFiles and Downloads count getFile calls and file downloads served.
func (f *Telegram) GetFiles() int  { return int(f.getFiles.Load()) }
func (f *Telegram) Downloads() int { return int(f.downloads.Load()) }

// serveFile answers a getFile call or a /file/bot... download.
func (f *Telegram) serveFile(w http.ResponseWriter, r *http.Request, method string, id string) {
	f.mu.Lock()
	body, ok := f.Files[id]
	size := f.FileSizes[id]
	f.mu.Unlock()
	if method == "getFile" {
		f.getFiles.Add(1)
		if !ok || f.FailGetFile.Load() {
			JSON(w, 400, failure(400, "Bad Request: invalid file_id"))
			return
		}
		res := map[string]any{"file_id": id, "file_unique_id": "u", "file_path": "voice/" + id + ".oga"}
		if size != 0 {
			res["file_size"] = size
		}
		JSON(w, 200, map[string]any{"ok": true, "result": res})
		return
	}
	f.downloads.Add(1)
	if f.NoContentLength.Load() {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(200)
		for i := 0; i < len(body); i += 1 << 20 {
			_, _ = w.Write(body[i:min(i+1<<20, len(body))])
			w.(http.Flusher).Flush()
		}
		return
	}
	w.Header().Set("Content-Length", fmt.Sprint(len(body)))
	_, _ = w.Write(body)
}

// NewTelegram is the fake and a client of it.
func NewTelegram(t testing.TB) (*Telegram, *tg.Client) {
	f := &Telegram{t: t, Files: map[string][]byte{}, FileSizes: map[string]int64{}, msgs: map[int64]*Message{}, Updates: make(chan []map[string]any, 8)}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c := tg.New("123:secret")
	c.BaseURL, c.HTTP, c.RequestTimeout = srv.URL, srv.Client(), 5*time.Second
	return f, c
}

func failure(code int, desc string) map[string]any {
	return map[string]any{"ok": false, "error_code": code, "description": desc}
}

func isCanceledRead(ctx context.Context, err error) bool {
	return ctx.Err() != nil ||
		errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, net.ErrClosed) ||
		errors.Is(err, http.ErrBodyReadAfterClose) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE)
}

func (f *Telegram) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Context().Err() != nil {
		return
	}
	method := r.URL.Path[strings.LastIndexByte(r.URL.Path, '/')+1:]
	if strings.Contains(r.URL.Path, "/file/bot") {
		f.serveFile(w, r, "download", strings.TrimSuffix(method, ".oga"))
		return
	}
	c := Call{Method: method, Body: map[string]any{}}
	doc := ""
	if ct, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); ct == "multipart/form-data" {
		mr := multipart.NewReader(r.Body, params["boundary"])
		for {
			part, err := mr.NextPart()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				if isCanceledRead(r.Context(), err) {
					return
				}
				f.t.Errorf("%s multipart: %v", method, err)
				return
			}
			b, err := io.ReadAll(part)
			if err != nil {
				if isCanceledRead(r.Context(), err) {
					return
				}
				f.t.Errorf("%s multipart part: %v", method, err)
				return
			}
			switch {
			case part.FileName() != "":
				doc = part.FileName() + ":" + string(b)
			case part.FormName() == "chat_id":
				fmt.Sscan(string(b), &c.Params.ChatID)
			case part.FormName() == "message_id":
				fmt.Sscan(string(b), &c.Params.MessageID)
			case part.FormName() == "reply_markup":
				json.Unmarshal(b, &c.Params.ReplyMarkup)
			case part.FormName() == "reply_parameters":
				json.Unmarshal(b, &c.Params.ReplyParameters)
			}
			c.Body[part.FormName()] = string(b)
		}
	} else {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			if isCanceledRead(r.Context(), err) {
				return
			}
			f.t.Errorf("%s body read: %v", method, err)
			JSON(w, 400, failure(400, "Bad Request"))
			return
		}
		c.Raw, c.Body = string(raw), decode(raw)
		if err := json.Unmarshal(raw, &c.Params); err != nil {
			f.t.Errorf("%s body: %v", method, err)
		}
	}
	switch {
	case f.Down.Load():
		JSON(w, 502, failure(502, "Bad Gateway"))
		return
	case f.Refuse.Load():
		JSON(w, 400, failure(400, "Bad Request: chat not found"))
		return
	}
	f.Record(c)
	if f.Reply != nil && f.Reply(w, c) {
		return
	}
	if method == "getFile" {
		f.serveFile(w, r, method, fmt.Sprint(c.Body["file_id"]))
		return
	}
	if f.Cut.Load() && (method == "sendMessage" || method == "editMessageText") {
		conn, _, _ := w.(http.Hijacker).Hijack()
		conn.Close()
		return
	}
	p := c.Params
	var kb [][]tg.InlineKeyboardButton
	if p.ReplyMarkup != nil {
		kb = p.ReplyMarkup.InlineKeyboard
	}
	sent := func(id int64, extra ...map[string]any) map[string]any {
		res := map[string]any{"message_id": id, "date": 1, "chat": map[string]any{"id": p.ChatID, "type": "private"}}
		for _, kv := range extra {
			for k, v := range kv {
				res[k] = v
			}
		}
		return map[string]any{"ok": true, "result": res}
	}
	mediaExtra := func(kind, tag string) map[string]any {
		fid := "fid-" + kind + "-" + tag
		switch kind {
		case "photo":
			return map[string]any{"photo": []map[string]any{{"file_id": fid, "file_unique_id": "u-" + fid, "width": 10, "height": 10}}}
		case "video":
			return map[string]any{"video": map[string]any{"file_id": fid, "file_unique_id": "u-" + fid}}
		case "document":
			return map[string]any{"document": map[string]any{"file_id": fid, "file_unique_id": "u-" + fid}}
		}
		return nil
	}
	if method == "getUpdates" {
		if f.Conflict.Load() {
			JSON(w, 409, failure(409, "Conflict: terminated by other getUpdates"))
			return
		}
		select {
		case ups := <-f.Updates:
			JSON(w, 200, map[string]any{"ok": true, "result": ups})
		case <-r.Context().Done():
			return
		case <-time.After(20 * time.Millisecond):
			JSON(w, 200, map[string]any{"ok": true, "result": []any{}})
		}
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch method {
	case "sendMessage", "sendPhoto", "sendVideo", "sendDocument", "sendWidget", "sendRichMessage", "sendPoll":
		f.next++
		text := p.Text
		if capStr, ok := c.Body["caption"].(string); ok && text == "" {
			text = capStr
		}
		m := &Message{ID: f.next, Chat: p.ChatID, Thread: p.MessageThreadID, Text: text, Keyboard: kb, Document: doc}
		if p.ReplyParameters != nil {
			m.ReplyTo = p.ReplyParameters.MessageID
		}
		f.msgs[m.ID] = m
		var extra map[string]any
		switch method {
		case "sendPhoto":
			extra = mediaExtra("photo", fmt.Sprintf("%d", m.ID))
		case "sendVideo":
			extra = mediaExtra("video", fmt.Sprintf("%d", m.ID))
		case "sendDocument":
			extra = mediaExtra("document", fmt.Sprintf("%d", m.ID))
		}
		JSON(w, 200, sent(m.ID, extra))
	case "editMessageMedia":
		m := f.msgs[p.MessageID]
		if m == nil {
			JSON(w, 400, failure(400, "Bad Request: message to edit not found"))
			break
		}
		var mediaObj struct {
			Type    string `json:"type"`
			Media   string `json:"media"`
			Caption string `json:"caption"`
		}
		if s, ok := c.Body["media"].(string); ok {
			_ = json.Unmarshal([]byte(s), &mediaObj)
		} else if raw, err := json.Marshal(c.Body["media"]); err == nil {
			_ = json.Unmarshal(raw, &mediaObj)
		}
		m.Text, m.Keyboard = mediaObj.Caption, kb
		if doc != "" {
			m.Document = doc
		}
		tag := doc
		if tag == "" {
			tag = mediaObj.Media
		}
		JSON(w, 200, sent(m.ID, mediaExtra(mediaObj.Type, tag)))
	case "editMessageCaption":
		m := f.msgs[p.MessageID]
		if m == nil {
			JSON(w, 400, failure(400, "Bad Request: message to edit not found"))
			break
		}
		capStr, _ := c.Body["caption"].(string)
		m.Text, m.Keyboard = capStr, kb
		JSON(w, 200, sent(m.ID))
	case "editMessageText", "editMessageReplyMarkup":
		m := f.msgs[p.MessageID]
		if rich, ok := c.Body["rich_message"]; ok {
			p.Text = fmt.Sprint(rich)
		}
		if m != nil && method == "editMessageReplyMarkup" {
			p.Text = m.Text
		}
		switch {
		case m == nil:
			JSON(w, 400, failure(400, "Bad Request: message to edit not found"))
		case m.Text == p.Text && reflect.DeepEqual(m.Keyboard, kb):
			JSON(w, 400, failure(400, "Bad Request: message is not modified: specified new message content and reply markup are exactly the same"))
		default:
			m.Text, m.Keyboard = p.Text, kb
			JSON(w, 200, sent(m.ID))
		}
	case "getForumTopicIconStickers":
		JSON(w, 200, map[string]any{"ok": true, "result": []map[string]any{{"emoji": "🔥", "custom_emoji_id": "5312"}}})
	case "setMessageReaction", "deleteForumTopic", "closeForumTopic", "reopenForumTopic":
		JSON(w, 200, map[string]any{"ok": true, "result": true})
	case "createForumTopic":
		JSON(w, 200, map[string]any{"ok": true, "result": map[string]any{"message_thread_id": 77, "name": c.Body["name"]}})
	default:
		if f.Strict && method != "answerCallbackQuery" {
			f.t.Errorf("unexpected Telegram method %s", method)
			JSON(w, 400, failure(400, "Bad Request"))
			return
		}
		JSON(w, 200, map[string]any{"ok": true, "result": true})
	}
}

// Forget simulates a message deleted in Telegram.
func (f *Telegram) Forget(id int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.msgs, id)
}

// Find is message id as it stands, if it was sent.
func (f *Telegram) Find(id int64) (Message, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if m := f.msgs[id]; m != nil {
		return *m, true
	}
	return Message{}, false
}

// Message is message id as it stands; the test fails if none was sent.
func (f *Telegram) Message(id int64) Message {
	m, ok := f.Find(id)
	if !ok {
		f.t.Fatalf("no message %d", id)
	}
	return m
}

// Last is the newest message sent.
func (f *Telegram) Last() Message {
	f.mu.Lock()
	id := f.next
	f.mu.Unlock()
	return f.Message(id)
}

// Answers are the callback answers' texts, in order.
func (f *Telegram) Answers() []string {
	var out []string
	for _, c := range f.Called("answerCallbackQuery") {
		out = append(out, c.Params.Text)
	}
	return out
}
