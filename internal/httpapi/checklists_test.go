package httpapi_test

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"yardr-tg/internal/testutil"
)

func TestChecklistAPI(t *testing.T) {
	b := start(t)
	for _, tc := range []struct {
		path, field string
		body        map[string]any
	}{
		{"checklist", "title", map[string]any{}},
		{"checklist", "tasks", map[string]any{"title": "Build", "tasks": []any{}}},
		{"checklist", "tasks[1].id", map[string]any{"title": "Build", "tasks": []map[string]any{
			{"id": "a", "text": "First"}, {"id": "a", "text": "Second"}}}},
		{"checklist", "tasks[0].done", map[string]any{"title": "Build", "tasks": []map[string]any{
			{"id": "a", "text": "First", "done": "bad"}}}},
		{"checklist-edit", "message_id", map[string]any{"message_id": 99, "title": "Build"}},
		{"checklist-edit", "message_id", map[string]any{"message_id": -1, "title": "Build"}},
	} {
		code, ans := b.post(t, "/v1/"+tc.path, secret, tc.body)
		if reason, _ := ans["error"].(string); code != 400 || !strings.Contains(reason, tc.field) {
			t.Fatalf("%s %s: %d %v", tc.path, tc.field, code, ans)
		}
	}
	if len(b.called("sendMessage"))+len(b.called("editMessageText")) != 0 {
		t.Fatal("a refused checklist reached Telegram")
	}
	body := map[string]any{"title": "<Build & test>", "silent": true, "key": "list",
		"tasks": []map[string]any{{"id": "one", "text": "Go <fmt>", "done": true}, {"id": 2, "text": "Vet"}}}
	code, ans := b.post(t, "/v1/checklist", secret, body)
	if code != 200 || ans["message_id"] != "1" || ans["conversation"] != "1001" {
		t.Fatalf("send: %d %v", code, ans)
	}
	if d, ok, err := b.st.Delivery(t.Context(), "list"); err != nil || !ok || d.ConversationID != "1001" {
		t.Fatalf("checklist delivery conversation_id: %+v ok=%v err=%v", d, ok, err)
	}
	sent := b.called("sendMessage")[0].Body
	if sent["parse_mode"] != "HTML" || sent["text"] != "<b>&lt;Build &amp; test&gt;</b>\n☑ Go &lt;fmt&gt;\n☐ Vet" ||
		sent["disable_notification"] != true || sent["message_thread_id"] != nil || sent["reply_markup"] != nil {
		t.Fatalf("read-only send: %v", sent)
	}
	if code, ans := b.post(t, "/v1/checklist-edit", secret, map[string]any{"message_id": 1, "title": "Ready",
		"tasks": []map[string]any{{"id": "two", "text": "Vet", "done": true}}, "interactive": true}); code != 200 || ans["delivered"] != true {
		t.Fatalf("edit: %d %v", code, ans)
	}
	m := b.tg.Message(1)
	if m.Text != "<b>Ready</b>\n☑ Vet" || len(m.Keyboard) != 1 || m.Keyboard[0][0].Text != "☑ Vet" {
		t.Fatalf("interactive edit: %+v", m)
	}
	if code, ans := b.post(t, "/v1/checklist", secret, body); code != 200 || ans["message_id"] != "1" || len(b.called("sendMessage")) != 1 {
		t.Fatalf("idempotent send: %d %v", code, ans)
	}
	body["title"] = "Different"
	if _, ans := b.post(t, "/v1/checklist", secret, body); ans["reason"] != "idempotency_key_conflict" {
		t.Fatalf("changed request under saved key: %v", ans)
	}
	if code, ans := b.post(t, "/v1/checklist-edit", secret, map[string]any{"message_id": "1", "interactive": false}); code != 200 || ans["delivered"] != true {
		t.Fatalf("read-only edit: %d %v", code, ans)
	}
	if m := b.tg.Message(1); len(m.Keyboard) != 0 || m.Text != "<b>Ready</b>\n☑ Vet" {
		t.Fatalf("read-only edit: %+v", m)
	}
	b.tg.Updates <- tap(10, 1, m.Keyboard[0][0].CallbackData)
	b.drained(t, 10)
	if len(b.called("hook")) > 0 || len(b.called("editMessageText")) != 2 {
		t.Fatal("old button acted on a read-only checklist")
	}
	b.tg.Forget(1)
	if code, ans := b.post(t, "/v1/checklist-edit", secret, map[string]any{"message_id": 1, "title": "Gone"}); code != 400 {
		t.Fatalf("deleted checklist: %d %v", code, ans)
	}
}

func TestChecklistDebounce(t *testing.T) {
	b := startWith(t, "[telegram]\nchecklist_debounce_seconds = 1")
	if err := b.relay.Topics().EnsureConfigured(t.Context()); err != nil {
		t.Fatal(err)
	}
	code, ans := b.post(t, "/v1/checklist", secret, map[string]any{"title": "Release", "topic": "ops", "interactive": true,
		"tasks": []map[string]any{{"id": "build", "text": "Build"}, {"id": "vet", "text": "Vet", "done": true}, {"id": 3, "text": "Ship"}}})
	if code != 200 || ans["delivered"] != true || ans["conversation"] != "1001:topic:77" {
		t.Fatalf("topic send: %d %v", code, ans)
	}
	mid, _ := strconv.Atoi(ans["message_id"].(string))
	m := b.tg.Message(int64(mid))
	if m.Thread != 77 || len(m.Keyboard) != 3 || !strings.HasPrefix(m.Keyboard[0][0].CallbackData, "cl1:") {
		t.Fatalf("topic buttons: %+v", m)
	}
	topicTap := func(update, task, user int) map[string]any {
		u := tap(update, mid, m.Keyboard[task][0].CallbackData)[0]
		q := u["callback_query"].(map[string]any)
		q["from"].(map[string]any)["id"] = user
		msg := q["message"].(map[string]any)
		msg["is_topic_message"], msg["message_thread_id"] = true, 77
		return u
	}
	b.tg.Updates <- []map[string]any{topicTap(30, 0, chatID), topicTap(31, 2, chatID+1)}
	b.drained(t, 31)
	first, ok, err := b.st.NextChecklistBatch(t.Context())
	if err != nil || !ok || len(b.called("hook")) > 0 || len(b.called("editMessageText")) != 1 ||
		b.tg.Message(int64(mid)).Text != "<b>Release</b>\n☑ Build\n☑ Vet\n☐ Ship" {
		t.Fatalf("first tap: %+v, pending=%v, err=%v", b.tg.Message(int64(mid)), ok, err)
	}
	// The final two taps cancel. The first two survive in opposite directions.
	b.tg.Updates <- []map[string]any{topicTap(32, 1, chatID), topicTap(33, 2, chatID), topicTap(34, 2, chatID)}
	b.drained(t, 34)
	next, ok, err := b.st.NextChecklistBatch(t.Context())
	if err != nil || !ok || !next.Due.After(first.Due) || len(b.called("hook")) != 0 ||
		len(b.called("answerCallbackQuery")) != 5 || len(b.called("editMessageText")) != 4 ||
		b.tg.Message(int64(mid)).Text != "<b>Release</b>\n☑ Build\n☐ Vet\n☐ Ship" {
		t.Fatalf("quiet window not reset: due %v -> %v, pending=%v, err=%v", first.Due, next.Due, ok, err)
	}
	testutil.Wait(t, "one checklist hook", func() bool { return len(b.called("hook")) > 0 })
	testutil.Wait(t, "batch acknowledged", func() bool {
		_, ok, err := b.st.NextChecklistBatch(t.Context())
		return err == nil && !ok
	})
	hook := b.called("hook")
	if len(hook) != 1 || hook[0].Body["conversation"] != "1001:topic:77" || hook[0].Body["kind"] != "action" ||
		hook[0].Body["reply_to"] != ans["message_id"] || time.Now().Before(next.Due) ||
		hook[0].Body["text"] != "[topic: Ops]\nChecklist updated ("+strconv.Itoa(mid)+") — Release\nChecked \"build\" — Build\nUnchecked \"vet\" — Vet" {
		t.Fatalf("checklist hook: %+v", hook)
	}
	if code, ans := b.post(t, "/v1/checklist-edit", secret, map[string]any{"message_id": mid, "title": "Shipped"}); code != 200 ||
		ans["conversation"] != "1001:topic:77" || b.tg.Message(int64(mid)).Text != "<b>Shipped</b>\n☑ Build\n☐ Vet\n☐ Ship" {
		t.Fatalf("topic edit: %d %v", code, ans)
	}
	// Losing the message during debounce retires the UI without dropping the owed hook.
	b.tg.Updates <- []map[string]any{topicTap(35, 0, chatID)}
	b.drained(t, 35)
	b.tg.Forget(int64(mid))
	if code, _ := b.post(t, "/v1/checklist-edit", secret, map[string]any{"message_id": mid, "title": "Gone"}); code != 400 {
		t.Fatalf("missing message edit: %d", code)
	}
	testutil.Wait(t, "owed hook after missing message", func() bool { return len(b.called("hook")) == 2 })
}

func TestChecklistAndCarouselConcurrentRetry(t *testing.T) {
	type resp struct {
		code int
		ans  map[string]any
	}
	for _, tc := range []struct {
		name, path string
		body       map[string]any
		carousel   bool
	}{
		{"checklist", "/v1/checklist", map[string]any{"title": "Build", "key": "cl-race", "tasks": []map[string]any{{"id": "a", "text": "Vet"}}}, false},
		{"carousel", "/v1/carousel", map[string]any{"pages": []map[string]any{{"text": "Slide 1"}, {"text": "Slide 2"}}, "key": "car-race"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			b := startWith(t, "", func(f *fakes) {
				f.tg.Reply = func(_ http.ResponseWriter, c testutil.Call) bool {
					if c.Method == "sendMessage" {
						once.Do(func() { close(entered) })
						<-release
					}
					return false
				}
			})
			ch1, ch2 := make(chan resp, 1), make(chan resp, 1)
			go func() { c, a := b.post(t, tc.path, secret, tc.body); ch1 <- resp{c, a} }()
			<-entered
			go func() { c, a := b.post(t, tc.path, secret, tc.body); ch2 <- resp{c, a} }()
			select {
			case r := <-ch2:
				close(release)
				<-ch1
				t.Fatalf("overlapping retry did not wait for in-flight send: %d %v", r.code, r.ans)
			case <-time.After(25 * time.Millisecond):
			}
			close(release)
			r1, r2 := <-ch1, <-ch2
			if r1.code != 200 || r2.code != 200 || r1.ans["delivered"] != true || r2.ans["delivered"] != true ||
				r1.ans["message_id"] == "" || r1.ans["message_id"] != r2.ans["message_id"] || len(b.called("sendMessage")) != 1 ||
				tc.carousel && (r1.ans["carousel_id"] == "" || r1.ans["carousel_id"] != r2.ans["carousel_id"]) {
				t.Fatalf("first=%d %v second=%d %v sends=%d", r1.code, r1.ans, r2.code, r2.ans, len(b.called("sendMessage")))
			}
		})
	}
}
