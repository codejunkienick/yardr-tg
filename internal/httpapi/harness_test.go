package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"yardr-tg/internal/cards"
	"yardr-tg/internal/config"
	"yardr-tg/internal/httpapi"
	"yardr-tg/internal/hubs"
	"yardr-tg/internal/media"
	"yardr-tg/internal/relay"
	"yardr-tg/internal/store"
	"yardr-tg/internal/testutil"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

const (
	chatID = 1001
	botID  = 42
	secret = "s3cret-bearer"
)

// fakes are the Telegram Bot API, the yard's hook and yard.sock.
type fakes struct {
	tg    *testutil.Telegram
	bot   *tg.Client
	y     *testutil.Yard
	hooks testutil.Log
	// noCards leaves native cards unowned: relay and API get nil Cards.
	noCards bool
	// status turns the always-on status pin on, as serve does.
	status       bool
	yardSettings string
	miniSettings string
	// log, when set, is the API server's logger (nil: discarded, as before).
	log      *slog.Logger
	stateDir string
	now      func() time.Time
	onStream func(*yard.Stream)
}

// called is every call of method so far: "hook", "yard.<method>", or a
// Telegram method.
func (f *fakes) called(method string) []testutil.Call {
	if m, ok := strings.CutPrefix(method, "yard."); ok {
		return f.y.Called(m)
	}
	if method == "hook" {
		return f.hooks.Called("hook")
	}
	return f.tg.Called(method)
}

func (f *fakes) hook(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get(yard.HookSecretHeader) != "hook-secret" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.hooks.Record(testutil.Call{Method: "hook", Body: body})
	testutil.JSON(w, 200, map[string]any{"seq": 7})
}

// event is one stream line.
func event(seq int, kind, data string) string {
	return eventAs(seq, kind, "yard", data)
}

// eventAs is one stream line from actor.
func eventAs(seq int, kind, actor, data string) string {
	return fmt.Sprintf(`{"seq":%d,"kind":%q,"actor":%q,"at":"2026-12-01T10:00:00Z","data":%s}`, seq, kind, actor, data)
}

// bridge is a relay and API wired to the fakes, as serve wires them.
type bridge struct {
	*fakes
	cfg   *config.Config
	st    *store.Store
	relay *relay.Relay
	api   *httptest.Server
	srv   *httpapi.Server
	done  chan error
	stop  func()
}

func start(t *testing.T) *bridge { return startWith(t, `read = "✍"`) }

// startBare is start without native cards: /v1/tell falls back to plain text.
func startBare(t *testing.T) *bridge {
	t.Helper()
	return startWith(t, `read = "✍"`, func(f *fakes) { f.noCards = true })
}

// startWith is start with its own [reactions] table body, and more
// top-level tables after it; setup changes the fakes before the bridge runs.
func startWith(t *testing.T, reactions string, setup ...func(*fakes)) *bridge {
	t.Helper()
	f := &fakes{y: testutil.NewYard(t)}
	f.tg, f.bot = testutil.NewTelegram(t)
	const card = `{"id":"ask:yt-2:1","kind":"stage_ask","state":"open","turn":1,"bead":"yt-2","ask":1,
		"since":"2026-12-01T09:00:00Z","title":"Ship it?","options":[{"label":"Yes"},{"label":"No"}],
		"actions":[{"action":"pick","label":"Pick","options":[{"number":1,"label":"Yes"},{"number":2,"label":"No"}]}]}`
	for m, v := range map[string]string{"Head": "0", "GetCard": card, "Cards": "[" + card + "]",
		"ActCard": `{"id":"ask:yt-2:1","action":"pick","state":"answered","turn":2}`,
		"Mail":    `{}`} {
		f.y.Result(m, v)
	}
	f.y.Result("*", "null")
	for _, fn := range setup {
		fn(f)
	}
	return startBridge(t, reactions, f)
}

func startBridge(t *testing.T, reactions string, f *fakes) *bridge {
	t.Helper()
	bot := f.bot
	hook := httptest.NewServer(http.HandlerFunc(f.hook))
	t.Cleanup(hook.Close)
	home := filepath.Dir(f.y.Socket)

	state := f.stateDir
	if state == "" {
		state = t.TempDir()
	}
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
%[7]s
[reactions]
%[6]s
[[topic]]
name = "Ops"
crew = "clerk"
%[8]s`, state, botID, chatID, hook.URL, home, reactions, f.yardSettings, f.miniSettings)
	cfg, err := config.Parse([]byte(raw), filepath.Join(state, "settings.toml"), state)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	st, err := store.Open(ctx, filepath.Join(state, "yardr-tg.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	h, _ := yard.NewHook(cfg.Yardr.HookURL, "hook-secret")
	yc, _ := yard.NewClient(yard.Options{Socket: cfg.Yardr.Socket, Source: "tgbridge", Actor: "nick"})
	stream, _ := yc.NewStream(yard.StreamOptions{Cursor: st})
	var svc *cards.Service
	if !f.noCards {
		svc, err = cards.New(yc, bot, st, cards.Options{ChatID: chatID, UserID: chatID, Lang: "en", Filter: cfg.Yardr.CardFilter})
		if err != nil {
			t.Fatal(err)
		}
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
		Yard: yc, Hubs: hub, Log: f.log, Now: f.now, SendRetryBackoff: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if f.status {
		rel.EnableStatusPin(api.PinTopic, api.SweepStatusPins)
	}
	mailSub, err := api.StartMail(ctx, stream)
	if err != nil {
		t.Fatal(err)
	}
	if f.onStream != nil {
		f.onStream(stream)
	}
	b := &bridge{fakes: f, cfg: cfg, st: st, relay: rel, srv: api, api: httptest.NewServer(api.Handler()), done: make(chan error, 1)}
	streamDone := make(chan struct{})
	go func() { defer close(streamDone); _ = stream.Run(ctx) }()
	go func() { b.done <- rel.Run(ctx) }()
	var once sync.Once
	b.stop = func() {
		once.Do(func() {
			cancel()
			<-b.done
			<-streamDone
			if mailSub != nil {
				mailSub.Close()
			}
			b.api.Close()
			st.Close()
		})
	}
	t.Cleanup(b.stop)
	return b
}

// drained waits until the relay has handled update and advanced the Telegram
// offset cursor past it (hook delivery, LogMessage and Landed all committed).
func (b *bridge) drained(t *testing.T, update int64) {
	t.Helper()
	testutil.Wait(t, "Telegram cursor", func() bool {
		offset, _, _ := b.st.Cursor(t.Context(), store.CursorTelegramOffset)
		return offset >= update+1
	})
}

// post calls the API with the bearer and returns status and answer.
func (b *bridge) post(t *testing.T, path, auth string, body any) (int, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, b.api.URL+path, strings.NewReader(string(raw)))
	return b.request(t, req, auth)
}

func (b *bridge) request(t *testing.T, req *http.Request, auth string) (int, map[string]any) {
	t.Helper()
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
