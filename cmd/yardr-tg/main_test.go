package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"yardr-tg/internal/cards"
	"yardr-tg/internal/config"
	"yardr-tg/internal/hubs"
	"yardr-tg/internal/store"
	"yardr-tg/internal/testutil"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

func TestSupervisorPropagatesSubsystemFailure(t *testing.T) {
	boom, poll := errors.New("boom"), errors.New("poll")
	for _, c := range []struct{ sub, poll, want error }{{boom, nil, boom}, {boom, poll, poll}, {nil, nil, nil}} {
		ctx, cancel := context.WithCancel(context.Background())
		g := &supervisor{ctx: ctx, cancel: cancel, log: slog.New(slog.DiscardHandler), failed: make(chan error, 1)}
		g.run("x", func() error { return c.sub })
		if err := g.wait(c.poll); !errors.Is(err, c.want) {
			t.Fatalf("got %v want %v", err, c.want)
		}
		cancel()
	}
}

func TestBuildTightensStateDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // getMe fails offline; the directory is tightened before it
	_, _ = build(ctx, &config.Config{StateDir: dir}, "t", "s", "h", "", slog.New(slog.DiscardHandler))
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("state_dir %v %v", fi, err)
	}
}

func TestExitCodes(t *testing.T) {
	conflict := fmt.Errorf("relay: %w", &tg.APIError{Method: "getUpdates", Code: 409})
	if exitFor(conflict) != 2 || exitFor(fmt.Errorf("other")) != 1 {
		t.Fatal("409 must exit 2 and anything else 1")
	}
}

// The CLI helpers call the daemon's loopback API with the bearer; a
// delivered-false answer exits 1.
func TestSendCallsDaemon(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/send" || r.Header.Get("Authorization") != "Bearer cb-secret" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		json.NewDecoder(r.Body).Decode(&got)
		fmt.Fprint(w, `{"delivered":`+fmt.Sprint(got["text"] == "hello there")+`}`)
	}))
	defer srv.Close()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "callback"), []byte("cb-secret\n"), 0o600)
	settings := filepath.Join(dir, "settings.toml")
	os.WriteFile(settings, []byte(fmt.Sprintf(`yard = "t"
state_dir = %[1]q
token_file = "%[1]s/token"
callback_secret_file = "%[1]s/callback"
[http]
listen = %[2]q
[bot]
bot_id = 1
user_id = 2
chat_id = 2
account_id = "b"
`, dir, strings.TrimPrefix(srv.URL, "http://"))), 0o600)
	var out, errs bytes.Buffer
	if code := run([]string{"send", "--settings", settings, "--topic", "Ops", "--spoiler", "--attachment", "/photo.png", "hello", "there"}, &out, &errs); code != 0 {
		t.Fatalf("send exited %d: %s %s", code, out.String(), errs.String())
	}
	if got["topic"] != "Ops" || got["spoiler"] != true || got["attachment"] != "/photo.png" || !strings.HasPrefix(got["key"].(string), "cli-") {
		t.Fatalf("daemon got %v", got)
	}
	if code := run([]string{"send", "--settings", settings, "bye"}, &out, &errs); code != 1 {
		t.Fatalf("undelivered send exited %d", code)
	}
}

func TestPostRefusesRedirectAndUnitQuoting(t *testing.T) {
	hits := 0
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer redir.Close()
	dir := t.TempDir()
	sec := filepath.Join(dir, "callback")
	os.WriteFile(sec, []byte("cb-secret\n"), 0o600)
	cfg := &config.Config{CallbackSecretFile: sec, HTTP: config.HTTP{Listen: strings.TrimPrefix(redir.URL, "http://")}}
	var out bytes.Buffer
	if _, err := post(cfg, "/v1/send", map[string]any{"text": "x"}, &out); err == nil || hits != 0 {
		t.Fatalf("redirect not refused: err=%v hits=%d", err, hits)
	}
	unit := filepath.Join(dir, "yardr-tg.service")
	if err := writeSystemdUnit(unit, "y", "/etc/s.toml", "/opt/my apps/yardr-tg"); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(unit)
	if !strings.Contains(string(raw), `ExecStart="/opt/my apps/yardr-tg" serve`) {
		t.Fatalf("ExecStart not quoted:\n%s", raw)
	}
	link := filepath.Join(dir, "link.plist")
	os.Symlink(unit, link)
	if err := writeLaunchdPlist(link, "lbl", "/etc/s.toml", dir, "/opt/my apps/yardr-tg"); err == nil {
		t.Fatal("writeLaunchdPlist followed symlink")
	}
}

// The "/" menu is the hubs served, then [[menu]] and the [[command]]s
// shown; /quota stays the [[command]]'s.
func TestMenu(t *testing.T) {
	shown := false
	cfg := &config.Config{Language: "en", Bot: config.Bot{ChatID: 2, UserID: 2},
		Yardr:    config.Yardr{Home: "/y", Operator: "nick"},
		Menu:     []config.MenuEntry{{Command: "help", Description: "h"}},
		Commands: []config.Command{{Name: "quota", Description: "q", Menu: &shown}, {Name: "go", Description: "g", Menu: new(true)}}}
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "s.db"))
	must0(t, err)
	defer st.Close()
	yc, _ := yard.NewClient(yard.Options{Socket: "/y/yard.sock"})
	h, err := hubs.New(hubs.Options{Config: cfg, Yard: yc, Bot: tg.New("t"), Store: st})
	must0(t, err)
	var got []string
	for _, c := range (&daemon{cfg: cfg, hubs: h}).menu() {
		got = append(got, c.Command)
	}
	if strings.Join(got, " ") != "yard nudge help go" {
		t.Fatalf("menu %v", got)
	}
}

func TestSetMenuWithoutHubs(t *testing.T) {
	fake, bot := testutil.NewTelegram(t)
	d := &daemon{cfg: &config.Config{Language: "en"}, bot: bot}
	log := slog.New(slog.DiscardHandler)
	d.setMenu(t.Context(), log)
	if fake.Len() != 0 {
		t.Fatal("empty menu called Telegram")
	}

	d.cards = &cards.Service{}
	d.setMenu(t.Context(), log)
	calls := fake.Called("setMyCommands")
	if len(calls) != 1 {
		t.Fatalf("got %d setMyCommands calls, want 1", len(calls))
	}
	var params tg.SetMyCommandsParams
	must0(t, json.Unmarshal([]byte(calls[0].Raw), &params))
	if len(params.Commands) != 1 || params.Commands[0].Command != "decide" {
		t.Fatalf("registered commands %+v, want /decide", params.Commands)
	}
	if params.Scope != nil {
		t.Fatalf("default scope call carries scope %+v", params.Scope)
	}

	paired, pairedBot := testutil.NewTelegram(t)
	pd := &daemon{cfg: &config.Config{Language: "en", Bot: config.Bot{ChatID: 2, UserID: 2}}, bot: pairedBot}
	pd.cards = &cards.Service{}
	pd.setMenu(t.Context(), log)
	scoped := paired.Called("setMyCommands")
	if len(scoped) != 2 {
		t.Fatalf("got %d setMyCommands calls, want 2", len(scoped))
	}
	for i, c := range scoped {
		var p tg.SetMyCommandsParams
		must0(t, json.Unmarshal([]byte(c.Raw), &p))
		if len(p.Commands) != 1 || p.Commands[0].Command != "decide" {
			t.Fatalf("call %d commands %+v, want /decide", i, p.Commands)
		}
		switch i {
		case 0:
			if p.Scope != nil {
				t.Fatalf("first call carries scope %+v, want default", p.Scope)
			}
		case 1:
			if p.Scope == nil || p.Scope.Type != "chat" || p.Scope.ChatID != 2 {
				t.Fatalf("second call scope %+v, want chat 2", p.Scope)
			}
		}
	}
}

func must0(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
