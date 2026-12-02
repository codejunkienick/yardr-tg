package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"yardr-tg/internal/config"
	"yardr-tg/internal/hubs"
	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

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
	if code := run([]string{"send", "--settings", settings, "--topic", "Ops", "hello", "there"}, &out, &errs); code != 0 {
		t.Fatalf("send exited %d: %s %s", code, out.String(), errs.String())
	}
	if got["topic"] != "Ops" || !strings.HasPrefix(got["key"].(string), "cli-") {
		t.Fatalf("daemon got %v", got)
	}
	if code := run([]string{"send", "--settings", settings, "bye"}, &out, &errs); code != 1 {
		t.Fatalf("undelivered send exited %d", code)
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
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	yc, _ := yard.NewClient(yard.Options{Socket: "/y/yard.sock"})
	h, err := hubs.New(hubs.Options{Config: cfg, Yard: yc, Bot: tg.New("t"), Store: st})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range (&daemon{cfg: cfg, hubs: h}).menu() {
		got = append(got, c.Command)
	}
	if strings.Join(got, " ") != "yard nudge help go" {
		t.Fatalf("menu %v", got)
	}
}
