package commands_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"yardr-tg/internal/commands"
	"yardr-tg/internal/config"
)

func reason(err error) string {
	var f *commands.Failure
	if errors.As(err, &f) {
		return f.Reason
	}
	return ""
}

func handler(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "h")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

// A handler is bounded: killed at its timeout (with what it started) and
// past 64 KiB of output; a non-zero exit is a failure, never its output.
func TestHandlerBounds(t *testing.T) {
	cfg := &config.Config{Commands: []config.Command{{Name: "x", CallbackPrefix: "x:"}}}
	for name, tc := range map[string]struct{ body, want string }{
		"timeout":  {"sleep 30 & sleep 30", "timeout"},
		"too much": {"head -c 70000 /dev/zero", "output_too_large"},
		"exit":     {`echo '{"actions":[]}'; exit 3`, "exit_status"},
		"foreign":  {`echo '{"actions":[{"type":"send","text":"a","keyboard":[[{"text":"b","callback_data":"ask:1:2"}]]}]}'`, "foreign_callback_data"},
		"key":      {`echo '{"actions":[{"type":"send","text":"a","token":"t"}]}'`, "unknown_action_key"},
		"answer":   {`echo '{"actions":[{"type":"answer_callback"}]}'`, "invalid_answer"},
	} {
		cmd := &config.Command{Name: "x", Handler: handler(t, tc.body), Timeout: 1}
		start := time.Now()
		_, err := commands.Invoke(context.Background(), cfg, cmd, commands.Payload{Kind: "command"})
		if reason(err) != tc.want || time.Since(start) > 4*time.Second {
			t.Fatalf("%s: %v after %v, want %s", name, err, time.Since(start), tc.want)
		}
	}
	cfg.Mini = config.Mini{Enabled: true, PublicURL: "https://example.org/mini"}
	ok := &config.Command{Name: "x", Handler: handler(t, `echo '{"actions":[{"type":"send","text":"<b>hi</b>","format":"html",
		"keyboard":[[{"text":"b","callback_data":"x:1"},{"text":"Open","mini_bead":"b1"}]]}]}'`), Timeout: 5}
	if acts, err := commands.Invoke(context.Background(), cfg, ok, commands.Payload{Kind: "command"}); err != nil || len(acts) != 1 ||
		acts[0].ParseMode != "HTML" || acts[0].Keyboard == nil {
		t.Fatalf("good answer %v %v", acts, err)
	}
}

// A URL handler is asked once: no redirect is followed.
func TestURLHandlerNoRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://example.com/", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	cmd := &config.Command{Name: "x", URL: srv.URL + "/h", Timeout: 2}
	if _, err := commands.Invoke(context.Background(), &config.Config{}, cmd, commands.Payload{Kind: "command"}); reason(err) != "http_status" {
		t.Fatalf("redirect: %v", err)
	}
}
