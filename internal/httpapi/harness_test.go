package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"yardr-tg/internal/cards"
	"yardr-tg/internal/config"
	"yardr-tg/internal/httpapi"
	"yardr-tg/internal/hubs"
	"yardr-tg/internal/media"
	"yardr-tg/internal/relay"
	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

const (
	chatID = 1001
	botID  = 42
	secret = "s3cret-bearer"
)

// call is one request a fake received.
type call struct {
	Method string
	Body   map[string]any
}

// fakes are the Telegram Bot API, the yard's hook and yard.sock, each the
// least that answers what the bridge asks.
type fakes struct {
	t        *testing.T
	mu       sync.Mutex
	calls    []call
	nextID   int64
	updates  chan []map[string]any
	events   chan string
	conflict atomic.Bool       // getUpdates answers 409
	cut      atomic.Bool       // sendMessage drops the connection unanswered
	card     string            // GetCard's and Cards' card, JSON
	results  map[string]string // yard.sock results by method, JSON
}

// answer sets the yard's result for method.
func (f *fakes) answer(method, result string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.results == nil {
		f.results = map[string]string{}
	}
	f.results[method] = result
}

func (f *fakes) record(method string, body map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call{method, body})
}

// called is every call of method so far.
func (f *fakes) called(method string) []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []call
	for _, c := range f.calls {
		if c.Method == method {
			out = append(out, c)
		}
	}
	return out
}

// wait polls until fn holds or the test times out.
func wait(t *testing.T, what string, fn func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if fn() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakes) telegram(w http.ResponseWriter, r *http.Request) {
	method := r.URL.Path[strings.LastIndexByte(r.URL.Path, '/')+1:]
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.record(method, body)
	switch method {
	case "getUpdates":
		if f.conflict.Load() {
			w.WriteHeader(http.StatusConflict)
			reply(w, map[string]any{"ok": false, "error_code": 409, "description": "Conflict: terminated by other getUpdates"})
			return
		}
		select {
		case ups := <-f.updates:
			reply(w, map[string]any{"ok": true, "result": ups})
		case <-time.After(20 * time.Millisecond):
			reply(w, map[string]any{"ok": true, "result": []any{}})
		}
	case "sendMessage", "editMessageText":
		if f.cut.Load() {
			conn, _, _ := w.(http.Hijacker).Hijack()
			conn.Close()
			return
		}
		f.mu.Lock()
		f.nextID++
		id := f.nextID
		f.mu.Unlock()
		reply(w, map[string]any{"ok": true, "result": map[string]any{"message_id": id, "date": 1,
			"chat": map[string]any{"id": chatID, "type": "private"}}})
	case "createForumTopic":
		reply(w, map[string]any{"ok": true, "result": map[string]any{"message_thread_id": 77, "name": body["name"]}})
	default:
		reply(w, map[string]any{"ok": true, "result": true})
	}
}

func (f *fakes) hook(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get(yard.HookSecretHeader) != "hook-secret" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.record("hook", body)
	reply(w, map[string]any{"seq": 7})
}

func (f *fakes) yard(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/events" {
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.(http.Flusher).Flush()
		for {
			select {
			case <-r.Context().Done():
				return
			case line := <-f.events:
				fmt.Fprintln(w, line)
				w.(http.Flusher).Flush()
			}
		}
	}
	method := strings.TrimPrefix(r.URL.Path, "/call/")
	var raw any
	_ = json.NewDecoder(r.Body).Decode(&raw)
	body, ok := raw.(map[string]any)
	if !ok {
		body = map[string]any{"args": raw} // a positional call
	}
	f.record("yard."+method, body)
	result := "null"
	switch method {
	case "Head":
		result = "0"
	case "GetCard":
		result = f.card
	case "Cards":
		result = "[" + f.card + "]"
	case "ActCard":
		result = `{"id":"ask:yt-2:1","action":"pick","state":"answered","turn":2}`
	case "NudgeSession":
		result = `{"id":"n1","text":"","by":"nick","at":"2026-12-01T10:00:00Z","state":"queued"}`
	}
	f.mu.Lock()
	if r, ok := f.results[method]; ok {
		result = r
	}
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	io.WriteString(w, `{"result":`+result+`}`)
}

// event is one stream line.
func event(seq int, kind, data string) string {
	return fmt.Sprintf(`{"seq":%d,"kind":%q,"actor":"yard","at":"2026-12-01T10:00:00Z","data":%s}`, seq, kind, data)
}

// bridge is a relay and API wired to the fakes, as serve wires them.
type bridge struct {
	*fakes
	cfg   *config.Config
	st    *store.Store
	relay *relay.Relay
	api   *httptest.Server
	done  chan error
}

func start(t *testing.T) *bridge { return startWith(t, `read = "✍"`) }

// startWith is start with its own [reactions] table body, and more
// top-level tables after it.
func startWith(t *testing.T, reactions string) *bridge {
	t.Helper()
	f := &fakes{t: t, updates: make(chan []map[string]any, 8), events: make(chan string, 8),
		card: `{"id":"ask:yt-2:1","kind":"stage_ask","state":"open","turn":1,"bead":"yt-2","ask":1,
			"since":"2026-12-01T09:00:00Z","title":"Ship it?","options":[{"label":"Yes"},{"label":"No"}],
			"actions":[{"action":"pick","label":"Pick","options":[{"number":1,"label":"Yes"},{"number":2,"label":"No"}]}]}`}
	tgs := httptest.NewServer(http.HandlerFunc(f.telegram))
	t.Cleanup(tgs.Close)
	hook := httptest.NewServer(http.HandlerFunc(f.hook))
	t.Cleanup(hook.Close)
	home, err := os.MkdirTemp("", "ytg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	ln, err := net.Listen("unix", filepath.Join(home, "yard.sock"))
	if err != nil {
		t.Fatal(err)
	}
	ys := &httptest.Server{Listener: ln, Config: &http.Server{Handler: http.HandlerFunc(f.yard)}}
	ys.Start()
	t.Cleanup(ys.Close)

	state := t.TempDir()
	raw := fmt.Sprintf(`yard = "test"
state_dir = %[1]q
token_file = "%[1]s/bot-token"
callback_secret_file = "%[1]s/callback"
[http]
listen = "127.0.0.1:8941"
[bot]
bot_id = %[2]d
user_id = %[3]d
chat_id = %[3]d
account_id = "testbot"
[yardr]
hook_url = "%[4]s/hooks/tg"
hook_secret_file = "%[1]s/hook"
home = %[5]q
operator = "nick"
cards = true
[reactions]
%[6]s
[[topic]]
name = "Ops"
`, state, botID, chatID, hook.URL, home, reactions)
	cfg, err := config.Parse([]byte(raw), filepath.Join(state, "settings.toml"), state)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	st, err := store.Open(ctx, filepath.Join(state, "yardr-tg.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	bot := &tg.Client{BaseURL: tgs.URL, Token: "42:tok", HTTP: tgs.Client(), RequestTimeout: 5 * time.Second}
	h, _ := yard.NewHook(cfg.Yardr.HookURL, "hook-secret")
	yc, _ := yard.NewClient(yard.Options{Socket: cfg.Yardr.Socket, Source: "tgbridge", Actor: "nick"})
	stream, _ := yc.NewStream(yard.StreamOptions{Cursor: st})
	svc, err := cards.New(yc, bot, st, cards.Options{ChatID: chatID, UserID: chatID, Lang: "en"})
	if err != nil {
		t.Fatal(err)
	}
	hub, err := hubs.New(hubs.Options{Config: cfg, Yard: yc, Bot: bot, Store: st})
	if err != nil {
		t.Fatal(err)
	}
	zero := 0
	rel, err := relay.New(relay.Options{Config: cfg, Bot: bot, Store: st, Hook: h, Yard: yc, Stream: stream, Cards: svc, Hubs: hub,
		Media: media.New(media.Options{StateDir: state, Telegram: bot}), PollTimeout: &zero, Backoff: time.Millisecond,
		Tick: 50 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	api, err := httpapi.New(httpapi.Options{Config: cfg, Secret: secret, Bot: bot, Store: st, Relay: rel, Cards: svc,
		Yard: yc, Hubs: hub})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := api.StartPeerMail(ctx, stream); err != nil {
		t.Fatal(err)
	}
	b := &bridge{fakes: f, cfg: cfg, st: st, relay: rel, api: httptest.NewServer(api.Handler()), done: make(chan error, 1)}
	go func() { _ = stream.Run(ctx) }()
	go func() { b.done <- rel.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-b.done; b.api.Close(); st.Close() })
	return b
}

// post calls the API with the bearer and returns status and answer.
func (b *bridge) post(t *testing.T, path, auth string, body any) (int, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, b.api.URL+path, strings.NewReader(string(raw)))
	if auth != "" {
		req.Header.Set("Authorization", "Bearer "+auth)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// message is a Telegram message update from the paired user.
func message(update, mid int, text string, extra map[string]any) map[string]any {
	m := map[string]any{"message_id": mid, "date": 1, "text": text,
		"chat": map[string]any{"id": chatID, "type": "private"},
		"from": map[string]any{"id": chatID, "is_bot": false, "first_name": "Nick"}}
	for k, v := range extra {
		m[k] = v
	}
	return map[string]any{"update_id": update, "message": m}
}
