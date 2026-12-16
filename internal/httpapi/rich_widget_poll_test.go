package httpapi_test

import (
	"bytes"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"yardr-tg/internal/testutil"
)

// replace_message_id edits a rich message in place, treating an identical
// edit as a no-op success and refusing send-only options.
func TestRichReplace(t *testing.T) {
	b := start(t)
	rich := map[string]any{"markdown": "one"}
	_, sent := b.post(t, "/v1/rich", secret, map[string]any{"rich_message": rich, "key": "p1"})
	id, _ := strconv.Atoi(sent["message_id"].(string))
	edit := map[string]any{"rich_message": map[string]any{"markdown": "two"}, "replace_message_id": id}
	code, ans := b.post(t, "/v1/rich", secret, edit)
	if code != 200 || ans["delivered"] != true || ans["replaced"] != true || ans["changed"] != true || ans["message_id"] != sent["message_id"] {
		t.Fatalf("edit: %d %v", code, ans)
	}
	if code, ans = b.post(t, "/v1/rich", secret, edit); code != 200 || ans["delivered"] != true || ans["changed"] != false {
		t.Fatalf("not modified: %d %v", code, ans)
	}
	for name, extra := range map[string]map[string]any{"effect": {"effect": "fire"}, "silent": {"silent": true},
		"protect": {"protect_content": true}, "attachments": {"attachments": `{"a":"/x"}`}, "zero": {"replace_message_id": 0}, "bad": {"replace_message_id": "x"}} {
		req := map[string]any{"rich_message": rich, "replace_message_id": id}
		maps.Copy(req, extra)
		if code, _ := b.post(t, "/v1/rich", secret, req); code != 400 {
			t.Fatalf("%s: %d", name, code)
		}
	}
	// A keyed edit replays its receipt and never reverts a newer one.
	keyed := func(path, key, text string) map[string]any {
		_, ans := b.post(t, path, secret, map[string]any{"rich_message": map[string]any{"markdown": text}, "replace_message_id": id, "key": key})
		return ans
	}
	a, newer, retry, other := keyed("/v1/rich", "A", "a"), keyed("/v1/send", "B", "b"), keyed("/v1/send", "A", "a"), keyed("/v1/rich", "A", "c")
	if a["changed"] != true || newer["changed"] != true || retry["delivered"] != true || retry["replaced"] != true || retry["message_id"] != sent["message_id"] ||
		retry["changed"] != nil || other["reason"] != "idempotency_key_conflict" || len(b.called("editMessageText")) != 4 {
		t.Fatalf("keyed edits: %v / %v / %v / %v", a, newer, retry, other)
	}
	_ = b.relay.Topics().EnsureConfigured(t.Context())
	for key, want := range map[string]int{"": 400, "p1": 200} { // a saved key conflicts, as on /v1/send
		code, ans := b.post(t, "/v1/rich", secret, map[string]any{"rich_message": rich, "replace_message_id": id, "topic": "ops", "key": key})
		if code != want || ans["delivered"] == true {
			t.Fatalf("cross-conv replace (key=%q): %d %v", key, code, ans)
		}
	}
	if n := len(b.called("editMessageText")); n != 4 {
		t.Fatalf("editMessageText calls = %d", n)
	}
}

// While the crew works, typing shows; a message left unread past
// nudge_after gets an offer, and its Nudge tap nudges the crew member.
// /v1/widget sends through sendWidget and refuses oversize html before
// Telegram; a widget_query from the paired user is acked empty.
func TestWidgetRouteAndQueryAck(t *testing.T) {
	b := start(t)
	code, ans := b.post(t, "/v1/widget", secret, map[string]any{"html": "<b>x</b>", "width": 200, "allow_queries": true})
	if code != 200 || ans["message_id"] == nil || b.called("sendWidget")[0].Body["width"] != 200.0 {
		t.Fatalf("widget %d %v", code, ans)
	}
	if code, _ := b.post(t, "/v1/widget", secret, map[string]any{"html": "<b>x</b>", "reply_markup": map[string]any{"force_reply": true}}); code != 200 ||
		b.called("sendWidget")[1].Body["reply_markup"].(map[string]any)["force_reply"] != true {
		t.Fatalf("reply_markup not passed through: %v", b.called("sendWidget")[1].Body)
	}
	if code, _ := b.post(t, "/v1/widget", secret, map[string]any{"html": strings.Repeat("a", 40000)}); code != 400 || len(b.called("sendWidget")) != 2 {
		t.Fatalf("oversize widget: %d", code)
	}
	for _, data := range []string{"cb1:x", "hb1:x", "cl1:x:0", "car:x", "nh:c:1:clear", "rs1:x", "ask:0123456789abcdef:y", "act:0123456789abcdef:y"} {
		rm := map[string]any{"inline_keyboard": []any{[]any{map[string]any{"text": "x", "callback_data": data}}}}
		if code, _ := b.post(t, "/v1/widget", secret, map[string]any{"html": "<b>x</b>", "reply_markup": rm}); code != 400 {
			t.Fatalf("widget accepted %q: %d", data, code)
		}
	}
	if code, _ := b.post(t, "/v1/widget", secret, map[string]any{"html": "<b>x</b>", "reply_markup": `{"inline_keyboard":[[{"text":"x","callback_data":"hb1:s"}]]}`}); code != 400 {
		t.Fatalf("widget accepted json string reply_markup: %d", code)
	}
	if len(b.called("sendWidget")) != 2 {
		t.Fatalf("refused widget markup still sent: %d", len(b.called("sendWidget")))
	}
	if code, _ := b.post(t, "/v1/widget/data", secret, map[string]any{"message_id": 1, "public_data": "d"}); code != 200 || len(b.called("editMessageWidgetData")) != 1 {
		t.Fatalf("widget data: %d", code)
	}
	b.tg.Updates <- []map[string]any{{"update_id": 90, "widget_query": map[string]any{"id": "w1", "from": map[string]any{"id": chatID, "is_bot": false}}}}
	testutil.Wait(t, "widget answer", func() bool { return len(b.called("answerWidgetQuery")) == 1 })
}

// A widget Telegram refuses keeps its receipt and logs the API description.
func TestWidgetLogsTelegramRefusal(t *testing.T) {
	var buf bytes.Buffer
	var mode atomic.Int32 // 1: 429, 2: truncated 502
	b := startWith(t, `read = "✍"`, func(f *fakes) {
		f.log = slog.New(slog.NewTextHandler(&buf, nil))
		// Installed before the bridge runs: Reply must never be swapped mid-test.
		f.tg.Reply = func(w http.ResponseWriter, c testutil.Call) bool {
			switch {
			case c.Method != "sendWidget":
				return false
			case mode.Load() == 1:
				testutil.JSON(w, 429, map[string]any{"ok": false, "error_code": 429,
					"description": "Too Many Requests: retry after 1", "parameters": map[string]any{"retry_after": 1}})
			case mode.Load() == 2:
				conn, _, _ := w.(http.Hijacker).Hijack()
				conn.Write([]byte("HTTP/1.1 502 Bad Gateway\r\nContent-Length: 64\r\nConnection: close\r\n\r\n{\"ok\":false,"))
				conn.Close()
			default:
				return false
			}
			return true
		}
	})
	const ambiguous = "ambiguous_delivery_requires_manual_reconciliation"
	for _, c := range []struct {
		name, reason string
		set          func()
		log          []string
	}{
		{"refused", "telegram_rejected_not_sent_400", func() { b.tg.Refuse.Store(true) }, []string{"chat not found"}},
		{"gateway", ambiguous, func() { b.tg.Refuse.Store(false); b.tg.Down.Store(true) },
			[]string{"widget delivery unconfirmed", "method=sendWidget", "code=502", `description="Bad Gateway"`}},
		{"limited", "telegram_rejected_not_sent_429", func() { b.tg.Down.Store(false); mode.Store(1) },
			[]string{"widget rate limited", "method=sendWidget", "code=429", `description="Too Many Requests: retry after 1"`}},
		{"truncated", ambiguous, func() { mode.Store(2) },
			[]string{"widget delivery unconfirmed", "method=sendWidget", "code=502", `description="unreadable response body"`}},
	} {
		c.set()
		buf.Reset()
		code, ans := b.post(t, "/v1/widget", secret, map[string]any{"html": "<b>x</b>"})
		if code != 200 || ans["reason"] != c.reason {
			t.Fatalf("%s: %d %v", c.name, code, ans)
		}
		for _, want := range c.log {
			if !strings.Contains(buf.String(), want) {
				t.Fatalf("%s: log lacks %q: %s", c.name, want, buf.String())
			}
		}
	}
}

// /v1/rich sends the InputRichMessage once per key, accepting the object or
// its JSON text, and refuses a malformed one or a foreign thread before Telegram.
func TestRichRoute(t *testing.T) {
	b := start(t)
	rich := map[string]any{"blocks": []any{map[string]any{"type": "paragraph"}}}
	code, ans := b.post(t, "/v1/rich", secret, map[string]any{"rich_message": rich, "key": "r1", "silent": true})
	body := b.called("sendRichMessage")
	if code != 200 || ans["delivered"] != true || ans["message_id"] == nil || len(body) != 1 ||
		body[0].Body["disable_notification"] != true || body[0].Body["rich_message"] == nil {
		t.Fatalf("rich %d %v %v", code, ans, body)
	}
	if code, ans = b.post(t, "/v1/rich", secret, map[string]any{"rich_message": rich, "key": "r1", "silent": true}); code != 200 ||
		ans["delivered"] != true || len(b.called("sendRichMessage")) != 1 {
		t.Fatalf("replayed key resent: %d %v", code, ans)
	}
	if _, ans = b.post(t, "/v1/rich", secret, map[string]any{"rich_message": rich, "key": "r1"}); ans["reason"] != "idempotency_key_conflict" {
		t.Fatalf("changed payload under one key: %v", ans)
	}
	if code, ans = b.post(t, "/v1/rich", secret, map[string]any{"rich_message": `{"blocks":[]}`, "key": "r2"}); code != 200 || ans["delivered"] != true {
		t.Fatalf("json text: %d %v", code, ans)
	}
	for name, req := range map[string]map[string]any{
		"missing":    {"key": "r3"},
		"array":      {"rich_message": "[1]", "key": "r3"},
		"empty":      {"rich_message": map[string]any{}, "key": "r3"},
		"bad key":    {"rich_message": rich, "key": 5},
		"bad thread": {"rich_message": rich, "key": "r3", "message_thread_id": 999},
		"mismatch":   {"rich_message": rich, "key": "r3", "topic": "ops", "message_thread_id": 78},
	} {
		if code, _ := b.post(t, "/v1/rich", secret, req); code != 400 {
			t.Fatalf("%s: %d", name, code)
		}
	}
	if len(b.called("sendRichMessage")) != 2 {
		t.Fatalf("refused request reached Telegram")
	}
	if err := b.relay.Topics().EnsureConfigured(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, ans = b.post(t, "/v1/rich", secret, map[string]any{"rich_message": rich, "message_thread_id": 77, "keyboard": []any{}}); ans["delivered"] != true ||
		ans["conversation"] != "1001:topic:77" || b.called("sendRichMessage")[2].Body["message_thread_id"] != 77.0 {
		t.Fatalf("unkeyed, thread-routed: %v", ans)
	}
	if _, ans = b.post(t, "/v1/rich", secret, map[string]any{"rich_message": rich, "conversation": "", "message_thread_id": 77}); ans["delivered"] != true ||
		ans["conversation"] != "1001:topic:77" {
		t.Fatalf("empty conversation, thread-routed: %v", ans)
	}
	if _, ans = b.post(t, "/v1/rich", secret, map[string]any{"rich_message": rich, "keyboard": []any{[]any{map[string]any{"text": "x", "callback_data": "zz:1"}}}}); ans["reason"] != "foreign_callback_data" {
		t.Fatalf("foreign keyboard: %v", ans)
	}
}

// /v1/rich uploads local files as attach:// parts through the /v1/send path
// policy, and the attachments are part of the key's fingerprint.
func TestRichAttachments(t *testing.T) {
	b := start(t)
	png := filepath.Join(t.TempDir(), "s.png")
	if err := os.WriteFile(png, []byte("PNG"), 0o600); err != nil {
		t.Fatal(err)
	}
	rich := map[string]any{"blocks": []any{map[string]any{"image": "attach://shot"}}}
	req := map[string]any{"rich_message": rich, "key": "a1", "attachments": map[string]any{"shot": png}}
	if code, ans := b.post(t, "/v1/rich", secret, req); code != 200 || ans["delivered"] != true {
		t.Fatalf("upload: %d %v", code, ans)
	}
	call := b.called("sendRichMessage")[0]
	if call.Body["shot"] != "PNG" || !strings.Contains(call.Body["rich_message"].(string), "attach://shot") {
		t.Fatalf("form %v", call.Body)
	}
	req["attachments"] = `{"shot":"` + png + `"}`
	if _, ans := b.post(t, "/v1/rich", secret, req); ans["delivered"] != true || len(b.called("sendRichMessage")) != 1 {
		t.Fatalf("replay: %v", ans)
	}
	req["attachments"] = map[string]any{"other": png}
	if _, ans := b.post(t, "/v1/rich", secret, req); ans["reason"] != "idempotency_key_conflict" {
		t.Fatalf("changed attachments under one key: %v", ans)
	}
	req["key"] = "a2"
	req["attachments"] = map[string]any{"shot": b.cfg.Path}
	if _, ans := b.post(t, "/v1/rich", secret, req); ans["reason"] != "attachment_path_is_a_bridge_credential" {
		t.Fatalf("protected path: %v", ans)
	}
	for name, v := range map[string]any{"list": []any{png}, "empty": map[string]any{}, "reserved": map[string]any{"chat_id": png},
		"bad name": map[string]any{"a/b": png}, "relative": map[string]any{"x": "s.png"}, "not a path": map[string]any{"x": 5},
		"eleven": map[string]any{"a": png, "b": png, "c": png, "d": png, "e": png, "f": png, "g": png, "h": png, "i": png, "j": png, "k": png}} {
		req["key"] = "a3"
		req["attachments"] = v
		code, ans := b.post(t, "/v1/rich", secret, req)
		if name == "relative" {
			if ans["reason"] != "attachment_path_must_be_absolute" {
				t.Fatalf("%s: %d %v", name, code, ans)
			}
		} else if code != 400 {
			t.Fatalf("%s: %d", name, code)
		}
	}
	if len(b.called("sendRichMessage")) != 1 {
		t.Fatal("refused request reached Telegram")
	}
}

// /v1/poll sends a native poll once per key; effect names resolve to ids on
// /v1/poll, /v1/send and /v1/rich, and unknown names are refused by field.
func TestPollRouteAndEffects(t *testing.T) {
	b := start(t)
	opts := []any{"Yes", "No"}
	code, ans := b.post(t, "/v1/poll", secret, map[string]any{"question": "Ship?", "options": opts, "key": "p1"})
	body := b.called("sendPoll")
	if code != 200 || ans["delivered"] != true || ans["message_id"] == nil || ans["conversation"] == nil || len(body) != 1 ||
		body[0].Body["question"] != "Ship?" || body[0].Body["is_anonymous"] != false || body[0].Body["type"] != nil {
		t.Fatalf("poll %d %v %v", code, ans, body)
	}
	if code, ans = b.post(t, "/v1/poll", secret, map[string]any{"question": "Ship?", "options": opts, "key": "p1"}); code != 200 ||
		ans["delivered"] != true || len(b.called("sendPoll")) != 1 {
		t.Fatalf("replayed key resent: %d %v", code, ans)
	}
	if _, ans = b.post(t, "/v1/poll", secret, map[string]any{"question": "Other?", "options": opts, "key": "p1"}); ans["reason"] != "idempotency_key_conflict" {
		t.Fatalf("changed payload under one key: %v", ans)
	}
	quiz := map[string]any{"question": "2+2?", "options": []any{"3", "4"}, "key": "p2", "quiz": true,
		"correct_option": 1, "explanation": "math", "effect": "fire", "open_period": 60, "silent": true}
	if code, ans = b.post(t, "/v1/poll", secret, quiz); code != 200 || ans["delivered"] != true {
		t.Fatalf("quiz: %d %v", code, ans)
	}
	q := b.called("sendPoll")[1].Body
	if q["type"] != "quiz" || q["correct_option_id"] != 1.0 || q["explanation"] != "math" ||
		q["message_effect_id"] != "5104841245755180586" || q["open_period"] != 60.0 || q["disable_notification"] != true {
		t.Fatalf("quiz body %v", q)
	}
	for name, req := range map[string]map[string]any{
		"no question":   {"options": opts, "key": "p3"},
		"one option":    {"question": "q", "options": []any{"a"}, "key": "p3"},
		"blank option":  {"question": "q", "options": []any{"a", " "}, "key": "p3"},
		"quiz no key":   {"question": "q", "options": opts, "key": "p3", "quiz": true},
		"bad correct":   {"question": "q", "options": opts, "key": "p3", "quiz": true, "correct_option": 2},
		"correct plain": {"question": "q", "options": opts, "key": "p3", "correct_option": 0},
		"quiz multi":    {"question": "q", "options": opts, "key": "p3", "quiz": true, "correct_option": 0, "multiple": true},
		"bad period":    {"question": "q", "options": opts, "key": "p3", "open_period": 4},
		"bad effect":    {"question": "q", "options": opts, "key": "p3", "effect": "sparkles"},
	} {
		if code, _ := b.post(t, "/v1/poll", secret, req); code != 400 {
			t.Fatalf("%s: %d", name, code)
		}
	}
	if len(b.called("sendPoll")) != 2 {
		t.Fatal("refused poll reached Telegram")
	}
	if code, _ := b.post(t, "/v1/send", secret, map[string]any{"text": "hi", "key": "e1", "effect": "like"}); code != 200 ||
		b.called("sendMessage")[0].Body["message_effect_id"] != "5107584321108051014" {
		t.Fatal("send effect not resolved")
	}
	for name, req := range map[string]map[string]any{
		"unknown": {"text": "hi", "key": "e2", "effect": "sparkles"},
		"media":   {"key": "e3", "effect": "fire", "attachment": "/nonexistent.png"},
		"replace": {"text": "hi", "key": "e5", "effect": "fire", "replace_message_id": 1},
	} {
		if code, ans := b.post(t, "/v1/send", secret, req); code != 400 {
			t.Fatalf("%s: %d %v", name, code, ans)
		} else if s, _ := ans["error"].(string); strings.Contains(s, "sparkles") {
			t.Fatalf("%s echoed the name: %v", name, ans)
		}
	}
	rich := map[string]any{"blocks": []any{map[string]any{"type": "paragraph"}}}
	if code, _ := b.post(t, "/v1/rich", secret, map[string]any{"rich_message": rich, "key": "e4", "effect": "heart"}); code != 200 ||
		b.called("sendRichMessage")[0].Body["message_effect_id"] != "5159385139981059251" {
		t.Fatal("rich effect not resolved")
	}
}
