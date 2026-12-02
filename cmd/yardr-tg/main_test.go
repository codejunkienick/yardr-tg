package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"yardr-tg/internal/tg"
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
