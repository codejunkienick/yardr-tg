package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"yardr-tg/internal/config"
	"yardr-tg/internal/testutil"
	"yardr-tg/internal/yard"
)

func TestCheckYardHookListenerGate(t *testing.T) {
	pid := strconv.Itoa(os.Getpid())
	cases := []struct {
		name       string
		pidFile    string
		state      string
		hookURL    string
		wantPinned string
		wantErr    string
	}{
		{"healthy_matching_listener", pid, `{"addr":"127.0.0.1:8790","from":"hook_addr","pid":` + pid + `}`, "http://127.0.0.1:8790/hooks/tgbridge", "http://127.0.0.1:8790/hooks/tgbridge", ""},
		{"wildcard_port_matches_loopback", pid, `{"addr":":8790","from":"hook_addr","pid":` + pid + `}`, "http://127.0.0.1:8790/hooks/tgbridge", "http://127.0.0.1:8790/hooks/tgbridge", ""},
		{"localhost_pins_to_ipv4_listener", pid, `{"addr":"127.0.0.1:8790","from":"hook_addr","pid":` + pid + `}`, "http://localhost:8790/hooks/tgbridge", "http://127.0.0.1:8790/hooks/tgbridge", ""},
		{"localhost_pins_to_ipv6_listener", pid, `{"addr":"[::1]:8790","from":"hook_addr","pid":` + pid + `}`, "http://localhost:8790/hooks/tgbridge", "http://[::1]:8790/hooks/tgbridge", ""},
		{"family_mismatch_refused", pid, `{"addr":"127.0.0.1:8790","from":"hook_addr","pid":` + pid + `}`, "http://[::1]:8790/hooks/tgbridge", "", "does not match"},
		{"ambiguous_localhost_listener_refused", pid, `{"addr":"localhost:8790","from":"hook_addr","pid":` + pid + `}`, "http://localhost:8790/hooks/tgbridge", "", "ambiguous hostname localhost"},
		{"bind_error_refused", pid, `{"addr":"127.0.0.1:8790","from":"hook_addr","error":"bind: address already in use","pid":` + pid + `}`, "http://127.0.0.1:8790/hooks/tgbridge", "", "failed to bind"},
		{"disabled_listener_refused", pid, `{"pid":` + pid + `}`, "http://127.0.0.1:8790/hooks/tgbridge", "", "disabled"},
		{"wrong_port_refused", pid, `{"addr":"127.0.0.1:9999","from":"hook_addr","pid":` + pid + `}`, "http://127.0.0.1:8790/hooks/tgbridge", "", "does not match"},
		{"stale_pid_refused", pid, `{"addr":"127.0.0.1:8790","from":"hook_addr","pid":999999}`, "http://127.0.0.1:8790/hooks/tgbridge", "", "stale"},
		{"missing_server_pid_refused", "", `{"addr":"127.0.0.1:8790","from":"hook_addr","pid":` + pid + `}`, "http://127.0.0.1:8790/hooks/tgbridge", "", "server.pid"},
		{"malformed_hooks_state_refused_without_echo", pid, `{"addr": SECRET_RAW_JUNK`, "http://127.0.0.1:8790/hooks/tgbridge", "", "hooks.state"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			yh := t.TempDir()
			if tc.pidFile != "" {
				if err := os.WriteFile(filepath.Join(yh, "server.pid"), []byte(tc.pidFile+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.state != "" {
				if err := os.WriteFile(filepath.Join(yh, "hooks.state"), []byte(tc.state), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := resolveYardHookURL(yh, tc.hookURL)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if got != tc.wantPinned {
					t.Fatalf("pinned URL = %q, want %q", got, tc.wantPinned)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("got err=%v, want %q", err, tc.wantErr)
			}
			if strings.Contains(err.Error(), "SECRET_RAW_JUNK") || strings.Contains(err.Error(), "9999") {
				t.Fatalf("error echoed raw state or settings value: %v", err)
			}
		})
	}

	// Verify pinned delivery from a localhost hook_url hits the verified IPv4
	// listener and never a decoy listener on [::1] sharing the same port.
	ln4, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp4: %v", err)
	}
	_, port, _ := net.SplitHostPort(ln4.Addr().String())
	var ipv4Hits, ipv6Hits atomic.Int32
	srv4 := &httptest.Server{
		Listener: ln4,
		Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ipv4Hits.Add(1)
			testutil.JSON(w, 200, map[string]any{"seq": 1})
		})},
	}
	srv4.Start()
	t.Cleanup(srv4.Close)
	if ln6, err := net.Listen("tcp6", net.JoinHostPort("::1", port)); err == nil {
		srv6 := &httptest.Server{
			Listener: ln6,
			Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ipv6Hits.Add(1)
				w.WriteHeader(http.StatusOK)
			})},
		}
		srv6.Start()
		t.Cleanup(srv6.Close)
	}
	yhLive := t.TempDir()
	_ = os.WriteFile(filepath.Join(yhLive, "server.pid"), []byte(pid+"\n"), 0o600)
	_ = os.WriteFile(filepath.Join(yhLive, "hooks.state"), []byte(`{"addr":"127.0.0.1:`+port+`","from":"hook_addr","pid":`+pid+`}`), 0o600)
	pinned, err := resolveYardHookURL(yhLive, "http://localhost:"+port+"/hooks/tgbridge")
	if err != nil {
		t.Fatalf("resolveYardHookURL: %v", err)
	}
	if pinned != "http://127.0.0.1:"+port+"/hooks/tgbridge" {
		t.Fatalf("pinned = %q, want numeric IPv4 endpoint", pinned)
	}
	hook, err := yard.NewHook(pinned, "test-hook-secret")
	if err != nil {
		t.Fatalf("NewHook: %v", err)
	}
	if seq, err := hook.Deliver(context.Background(), yard.Inbound{ID: "1:555:1", Kind: yard.KindMessage, Text: "hi"}); err != nil || seq != 1 {
		t.Fatalf("Deliver: seq=%d err=%v", seq, err)
	}
	if ipv4Hits.Load() != 1 || ipv6Hits.Load() != 0 {
		t.Fatalf("hits ipv4=%d ipv6=%d, want 1 and 0", ipv4Hits.Load(), ipv6Hits.Load())
	}

	// Verify serve itself refuses to start when hooks.state records a bind error.
	yh := t.TempDir()
	_ = os.WriteFile(filepath.Join(yh, "server.pid"), []byte(pid+"\n"), 0o600)
	_ = os.WriteFile(filepath.Join(yh, "hooks.state"), []byte(`{"addr":"127.0.0.1:8790","error":"address already in use","pid":`+pid+`}`), 0o600)
	cfg := &config.Config{Yardr: config.Yardr{Home: yh, HookURL: "http://127.0.0.1:8790/hooks/tgbridge"}}
	if _, err := serve(cfg, nil); err == nil || !strings.Contains(err.Error(), "failed to bind") {
		t.Fatalf("serve must refuse failed hook listener, got err=%v", err)
	}
}

func TestHookEnv(t *testing.T) {
	dir := t.TempDir()
	opsKey := sourceCredentialEnv("tg-ops")
	if opsKey != strings.ToUpper(opsKey) || !bridgeCredentialEnvRE.MatchString(opsKey) {
		t.Fatalf("hyphenated hook-name key not hook-env acceptable: %q", opsKey)
	}
	f1 := filepath.Join(dir, "tgbridge.env")
	f2 := filepath.Join(dir, "tgops.env")
	if err := os.WriteFile(f1, []byte("TGBRIDGE_SECRET=bearer_one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte(opsKey+"=bearer_two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errs bytes.Buffer
	if code := runHookEnv([]string{"--file", f1, "--file", f2}, &out, &errs); code != 0 {
		t.Fatalf("hook-env exit %d: %s", code, errs.String())
	}
	if got := out.String(); got != "TGBRIDGE_SECRET=bearer_one\n"+opsKey+"=bearer_two\n" {
		t.Fatalf("hook-env output = %q", got)
	}

	// Keys generated before the hex suffix was uppercased keep working.
	legacy := filepath.Join(dir, "legacy.env")
	_ = os.WriteFile(legacy, []byte("TGBRIDGE_TG_OPS_a3ef78_SECRET=bearer_legacy\n"), 0o600)
	out.Reset()
	errs.Reset()
	if code := runHookEnv([]string{"--file", legacy}, &out, &errs); code != 0 {
		t.Fatalf("legacy lowercase key refused: exit %d: %s", code, errs.String())
	}

	// Terminal (character-device) stdout is refused without leaking bearers.
	devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { devNull.Close() })
	errs.Reset()
	if code := runHookEnv([]string{"--file", f1}, devNull, &errs); code != exitFail || !strings.Contains(errs.String(), "terminal") {
		t.Fatalf("tty stdout: got code=%d err=%q", code, errs.String())
	}
	assertNoSecretLeak(t, errs.String(), "bearer_one")

	// Redirected file stdout still works.
	captured, err := os.Create(filepath.Join(dir, "captured.env"))
	if err != nil {
		t.Fatal(err)
	}
	errs.Reset()
	if code := runHookEnv([]string{"--file", f1}, captured, &errs); code != 0 {
		t.Fatalf("file stdout refused: exit %d: %s", code, errs.String())
	}
	_ = captured.Close()
	if got, _ := os.ReadFile(captured.Name()); string(got) != "TGBRIDGE_SECRET=bearer_one\n" {
		t.Fatalf("file stdout = %q", got)
	}

	badMode := filepath.Join(dir, "world.env")
	_ = os.WriteFile(badMode, []byte("TGBRIDGE_SECRET=LEAK_OPEN\n"), 0o644)
	badKey := filepath.Join(dir, "other.env")
	_ = os.WriteFile(badKey, []byte("LINEAR_API_KEY=LEAK_OTHER\n"), 0o600)
	sym := filepath.Join(dir, "link.env")
	_ = os.Symlink(f1, sym)

	for _, tc := range []struct {
		name     string
		args     []string
		wantCode int
		wantErr  string
	}{
		{"missing_file_flag", nil, exitUsage, "--file"},
		{"open_permissions_refused", []string{"--file", badMode}, exitFail, "chmod 600"},
		{"non_bridge_key_refused", []string{"--file", badKey}, exitFail, "line 1"},
		{"symlink_refused", []string{"--file", sym}, exitFail, "symlink"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out.Reset()
			errs.Reset()
			code := runHookEnv(tc.args, &out, &errs)
			if code != tc.wantCode || !strings.Contains(errs.String(), tc.wantErr) {
				t.Fatalf("got code=%d err=%q, want %d %q", code, errs.String(), tc.wantCode, tc.wantErr)
			}
			assertNoSecretLeak(t, out.String()+"\n"+errs.String(), "LEAK_OPEN", "LEAK_OTHER", "bearer_one")
		})
	}
}

func TestHookNormalize(t *testing.T) {
	in := `{"headers":{"Content-Type":["application/json"]},"body":{"id":"1:555:10","kind":"message","chat":"555","conversation":"555:topic:9","topic":"ops","message_id":"10","reply_to":"9","from":{"id":"555","name":"Alice"},"text":"hello"}}`
	var out, errs bytes.Buffer
	if code := runHookNormalize(strings.NewReader(in), &out, &errs); code != 0 {
		t.Fatalf("exit %d: %s", code, errs.String())
	}
	var env map[string]any
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if _, hasBody := env["body"]; hasBody {
		t.Fatalf("envelope must emit text, not body: %v", env)
	}
	thread, _ := env["thread"].(map[string]any)
	actor, _ := env["actor"].(map[string]any)
	fields, _ := env["fields"].(map[string]any)
	if env["type"] != "message" || env["text"] != "hello" || env["message"] != "10" || env["parent"] != "9" ||
		thread["id"] != "555:topic:9" || thread["title"] != "ops" || actor["id"] != "555" || len(fields) < 4 {
		t.Fatalf("unexpected envelope JSON: %v", env)
	}
	out.Reset()
	errs.Reset()
	if code := runHookNormalize(strings.NewReader(`{"body":"SECRET_RAW_BAD"`), &out, &errs); code == 0 || strings.Contains(errs.String(), "SECRET_RAW_BAD") {
		t.Fatalf("expected failure without echoing raw text: code=%d err=%q", code, errs.String())
	}
}

func TestHookThread(t *testing.T) {
	const sec = "SUPER_SECRET_CALLBACK_VALUE"
	const sec2 = "SECOND_BRIDGE_SECRET_VALUE"
	var gotSend, gotReact map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+sec {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/v1/send":
			_ = json.NewDecoder(r.Body).Decode(&gotSend)
			testutil.JSON(w, 200, map[string]any{"delivered": true, "message_id": "77"})
		case "/v1/react":
			_ = json.NewDecoder(r.Body).Decode(&gotReact)
			testutil.JSON(w, 200, map[string]any{"delivered": true})
		case "/v1/posted":
			if r.URL.Query().Get("key") == "k1" {
				testutil.JSON(w, 200, map[string]any{"message_id": "77"})
			} else {
				testutil.JSON(w, 200, map[string]any{})
			}
		case "/v1/read":
			testutil.JSON(w, 200, map[string]any{"messages": []map[string]any{
				{"id": "10", "direction": "in", "from": "Alice", "text": "hello", "at": "2026-12-07T00:00:00Z"},
			}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+sec2 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		testutil.JSON(w, 200, map[string]any{"delivered": true, "message_id": "88"})
	}))
	t.Cleanup(srv2.Close)
	env := func(k string) string {
		switch k {
		case "YARDR_SOURCE_BASE":
			return srv.URL
		case "TGBRIDGE_SECRET":
			return sec
		case "TGBRIDGE_TGOPS_SECRET":
			return sec2
		}
		return ""
	}
	var out, errs bytes.Buffer
	if code := runHookThread([]string{"reply"}, strings.NewReader(`{"thread":"555:topic:9","parent":"10","body":"<b>hi</b>","key":"k1","format":"html"}`), &out, &errs, env); code != 0 {
		t.Fatalf("reply exit %d: %s", code, errs.String())
	}
	if strings.TrimSpace(out.String()) != `{"id":"77"}` || gotSend["conversation"] != "555:topic:9" || gotSend["reply_to"] != "10" ||
		gotSend["format"] != "html" || gotReact["reaction"] != "done" {
		t.Fatalf("reply mismatch: out=%s send=%v react=%v", out.String(), gotSend, gotReact)
	}
	out.Reset()
	errs.Reset()
	if code := runHookThread([]string{"reply"}, strings.NewReader(`{"thread":"555","body":"pic","key":"k2","files":["/tmp/a.png"]}`), &out, &errs, env); code == 0 || !strings.Contains(errs.String(), "file replies") {
		t.Fatalf("expected file reply refusal: code=%d err=%q", code, errs.String())
	}
	out.Reset()
	errs.Reset()
	env2 := func(k string) string {
		if k == "YARDR_SOURCE_BASE" {
			return srv2.URL
		}
		return env(k)
	}
	if code := runHookThread([]string{"reply", "--secret-env", "TGBRIDGE_TGOPS_SECRET"}, strings.NewReader(`{"thread":"555","body":"ops","key":"k3"}`), &out, &errs, env2); code != 0 || strings.TrimSpace(out.String()) != `{"id":"88"}` {
		t.Fatalf("second bridge reply failed: code=%d out=%s err=%s", code, out.String(), errs.String())
	}
	seen := map[string]string{}
	for _, name := range []string{"tgbridge", "tgops", "tg-ops", "tg_ops", "TgOps"} {
		v := sourceCredentialEnv(name)
		if !initEnvKeyRE.MatchString(v) {
			t.Fatalf("invalid env var %q for %q", v, name)
		}
		if prev, dup := seen[v]; dup {
			t.Fatalf("hook names %q and %q collided on %q", prev, name, v)
		}
		seen[v] = name
	}
	out.Reset()
	if code := runHookThread([]string{"posted"}, strings.NewReader(`{"thread":"555","key":"k1"}`), &out, &errs, env); code != 0 || strings.TrimSpace(out.String()) != `{"id":"77"}` {
		t.Fatalf("posted hit: code=%d out=%s err=%s", code, out.String(), errs.String())
	}
	out.Reset()
	if code := runHookThread([]string{"posted"}, strings.NewReader(`{"thread":"555","key":"miss"}`), &out, &errs, env); code != 0 || strings.TrimSpace(out.String()) != `{}` {
		t.Fatalf("posted miss: code=%d out=%s err=%s", code, out.String(), errs.String())
	}
	out.Reset()
	if code := runHookThread([]string{"read"}, strings.NewReader(`{"thread":"555:topic:9"}`), &out, &errs, env); code != 0 ||
		!strings.Contains(out.String(), `"body":"hello"`) || !strings.Contains(out.String(), `"name":"Alice"`) {
		t.Fatalf("read: code=%d out=%s err=%s", code, out.String(), errs.String())
	}
	out.Reset()
	errs.Reset()
	badEnv := func(k string) string {
		if k == "YARDR_SOURCE_BASE" {
			return "http://example.com:8765"
		}
		return env(k)
	}
	if code := runHookThread([]string{"read"}, strings.NewReader(`{}`), &out, &errs, badEnv); code == 0 {
		t.Fatal("non-loopback base must fail")
	}
	assertNoSecretLeak(t, out.String()+"\n"+errs.String(), sec, sec2)
}
