package httpapi_test

import "testing"

// The unified routes dispatch to the per-call handlers they fold in.
func TestFoldedRoutes(t *testing.T) {
	b := start(t)
	post := func(path string, req map[string]any) (int, map[string]any) { return b.post(t, path, secret, req) }

	if code, ans := post("/v1/send", map[string]any{"rich_message": `{"markdown":"hi"}`, "key": "f1"}); code != 200 || ans["delivered"] != true || len(b.called("sendRichMessage")) != 1 {
		t.Fatalf("send rich_message: %d %v", code, ans)
	}
	if code, ans := post("/v1/send", map[string]any{"rich_message": "", "key": "f2"}); code != 200 || ans["delivered"] == true {
		t.Fatalf("empty send: %d %v", code, ans)
	}

	for _, o := range []map[string]any{{"message_thread_id": 77}, {"protect_content": true}} {
		o["text"], o["key"] = "hi", "f3"
		if code, _ := post("/v1/send", o); code != 400 || len(b.called("sendMessage")) != 0 {
			t.Fatalf("plain send with rich-only option %v: %d", o, code)
		}
	}

	code, ans := post("/v1/topic", map[string]any{"action": "create", "name": "Dialog"})
	if code != 200 || ans["created"] != true {
		t.Fatalf("topic create: %d %v", code, ans)
	}
	for _, a := range [][2]string{{"edit", "edited"}, {"close", "closed"}, {"reopen", "reopened"}, {"delete", "deleted"}} {
		if code, ans := post("/v1/topic", map[string]any{"action": a[0], "conversation": ans["conversation"], "name": "Dialog 2"}); code != 200 || ans[a[1]] != true {
			t.Fatalf("topic %s: %d %v", a[0], code, ans)
		}
	}
	for _, action := range []any{nil, "", "nope"} {
		if code, _ := post("/v1/topic", map[string]any{"action": action, "name": "x"}); code != 400 {
			t.Fatalf("topic action %v: %d", action, code)
		}
	}

	if code, _ := post("/v1/widget", map[string]any{"html": "<b>x</b>"}); code != 200 || len(b.called("sendWidget")) != 1 {
		t.Fatalf("widget create: %d", code)
	}
	if code, _ := post("/v1/widget", map[string]any{"message_id": 5, "public_data": "d"}); code != 200 ||
		len(b.called("editMessageWidgetData")) != 1 || len(b.called("sendWidget")) != 1 {
		t.Fatalf("widget update: %d", code)
	}
	if code, _ := post("/v1/widget", map[string]any{"message_id": "x", "html": "<b>x</b>"}); code != 400 || len(b.called("sendWidget")) != 1 {
		t.Fatalf("widget bad message_id: %d", code)
	}
}
