package httpapi_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"yardr-tg/internal/store"
	"yardr-tg/internal/testutil"
	"yardr-tg/internal/tg"
)

// One message through the whole bridge: inbound to the hook, a reply
// through /v1/send, read and done from the yard's stream, a card through
// /v1/card, and a tap on it written to the yard as ActCard.
func TestEndToEnd(t *testing.T) {
	b := start(t)
	b.tg.Updates <- []map[string]any{message(10, 5, "deploy please", map[string]any{"quote": map[string]any{"text": "the [old] | plan"}})}
	b.drained(t, 10)
	in := b.called("hook")[0].Body
	if in["text"] != "[quoted: the (old) / plan]\ndeploy please" || in["conversation"] != "1001" || in["id"] != "42:1001:5" {
		t.Fatalf("inbound %v", in)
	}

	code, ans := b.post(t, "/v1/send", secret, map[string]any{"text": "on it", "key": "k1", "reply_to": "5"})
	if code != 200 || ans["delivered"] != true || ans["message_id"] != "1" || lastText(b, "sendMessage") != "on it" {
		t.Fatalf("send %d %v %q: an agent's send carries no bridge prefix", code, ans, lastText(b, "sendMessage"))
	}
	if code, ans = b.post(t, "/v1/read", secret, map[string]any{"conversation": "1001"}); len(ans["messages"].([]any)) != 2 {
		t.Fatalf("read %d %v", code, ans)
	}

	b.y.Events <- event(8, "inbox_read", `{"reader":"yardmaster","through":7,"session":""}`)
	b.y.Events <- event(9, "replied", `{"source":"tgbridge","crew":"yardmaster","seq":7}`)
	testutil.Wait(t, "read state done", func() bool {
		row, ok, err := b.st.ReadStateOf(context.Background(), 5)
		return err == nil && ok && row.State == store.ReadDone
	})
	if n := len(b.called("setMessageReaction")); n != 0 {
		t.Fatalf("automatic reactions: %d", n)
	}

	code, ans = b.post(t, "/v1/ask-card", secret, map[string]any{"bead": "yt-2", "ask": "1", "key": "card-1"})
	if code != 200 || ans["delivered"] != true {
		t.Fatalf("ask-card %d %v", code, ans)
	}
	sent := b.called("sendMessage")
	kb := sent[len(sent)-1].Body["reply_markup"].(map[string]any)["inline_keyboard"].([]any)
	data := kb[0].([]any)[0].(map[string]any)["callback_data"].(string)
	mid, _ := strconv.Atoi(ans["message_id"].(string))
	b.tg.Updates <- tap(11, mid, data)
	testutil.Wait(t, "callback answer", func() bool { return len(b.called("answerCallbackQuery")) == 1 })
	testutil.Wait(t, "ActCard", func() bool { return len(b.called("yard.ActCard")) == 1 })
	if act := b.called("yard.ActCard")[0].Body["req"].(map[string]any); act["action"] != "pick" || act["option"] != float64(1) {
		t.Fatalf("ActCard %v", act)
	}
}

func TestReplyReferences(t *testing.T) {
	b := start(t)
	ctx := context.Background()
	at := time.Unix(1, 0).UTC()
	long := strings.Repeat("я", 121) + "\n[full] | text"
	for _, row := range []store.Message{
		{ConversationID: "1001", Direction: store.DirectionOut, MessageID: "20", Sender: "testbot", Text: long, At: at},
		{ConversationID: "1001", Direction: store.DirectionIn, MessageID: "21", Sender: "Nick", Text: "newer", At: at},
		{ConversationID: "1001:topic:9", Direction: store.DirectionIn, MessageID: "20", Text: "other topic", At: at},
		{ConversationID: "1001:topic:9", Direction: store.DirectionIn, MessageID: "22", Text: "other topic only", At: at},
	} {
		if _, err := b.st.LogMessage(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		query string
		code  int
		want  map[string]any
	}{
		{"message_id=20&limit=1", 200, map[string]any{"messages": []any{map[string]any{
			"id": "20", "direction": "out", "from": "testbot", "text": long, "at": "1970-01-01T00:00:01Z",
		}}}},
		{"message_id=22", 200, map[string]any{"messages": []any{}}},
		{"message_id=", 400, map[string]any{"error": "message_id must contain only digits"}},
		{"message_id=%2B20", 400, map[string]any{"error": "message_id must contain only digits"}},
	} {
		req, _ := http.NewRequest(http.MethodGet, b.api.URL+"/v1/read?"+tc.query, nil)
		code, ans := b.request(t, req, secret)
		if code != tc.code || !reflect.DeepEqual(ans, tc.want) {
			t.Fatalf("read %s: %d %v", tc.query, code, ans)
		}
	}
	if code, ans := b.post(t, "/v1/read", secret, map[string]any{"message_id": 22}); code != 200 || !reflect.DeepEqual(ans["messages"], []any{}) {
		t.Fatalf("read with numeric ID: %d %v", code, ans)
	}
	updates := []map[string]any{}
	wants := []string{
		"[reply to 20: " + strings.Repeat("я", 119) + "…]\nanswer",
		"[reply to 20: the (old) / caption]\nanswer",
		"[reply to 20: whole]\nanswer",
		"[quoted: selected]\nanswer",
		"answer",
	}
	for i, fields := range []map[string]any{
		{"reply_to_message": map[string]any{"message_id": 20}},
		{"reply_to_message": map[string]any{"message_id": 20, "caption": "the [old]\n| caption"}},
		{"reply_to_message": map[string]any{"message_id": 20, "text": "whole"}},
		{"reply_to_message": map[string]any{"message_id": 20, "text": "whole"}, "quote": map[string]any{"text": "selected"}},
		{"reply_to_message": map[string]any{"message_id": 22}},
	} {
		updates = append(updates, message(30+i, 30+i, "answer", fields))
	}
	b.tg.Updates <- updates
	testutil.Wait(t, "reply deliveries", func() bool { return len(b.called("hook")) == len(wants) })
	for i, call := range b.called("hook") {
		if call.Body["text"] != wants[i] {
			t.Errorf("reply %d: %q, want %q", i, call.Body["text"], wants[i])
		}
	}
}

func TestTellRotatesDraftUntilSend(t *testing.T) {
	draftStarted, releaseDraft := make(chan struct{}), make(chan struct{})
	var hold atomic.Bool
	b := startWith(t, `read = "✍"`, func(f *fakes) {
		f.tg.Reply = func(_ http.ResponseWriter, c testutil.Call) bool {
			if c.Method == "sendRichMessageDraft" && hold.CompareAndSwap(true, false) {
				close(draftStarted)
				select {
				case <-releaseDraft:
				case <-t.Context().Done():
				}
			}
			return false
		}
	})
	b.tg.Updates <- []map[string]any{message(50, 60, "please fix it", nil)}
	drafts := func() []testutil.Call { return b.called("sendRichMessageDraft") }
	testutil.Wait(t, "draft", func() bool { return len(drafts()) > 0 })
	first := drafts()[0].Body["draft_id"]
	if code, ans := b.post(t, "/v1/tell", secret, map[string]any{"text": "background notice", "key": "tell"}); code != 200 || ans["delivered"] != true {
		t.Fatalf("tell: %d %v", code, ans)
	}
	testutil.Wait(t, "rotated draft", func() bool {
		ds := drafts()
		return ds[len(ds)-1].Body["draft_id"] != first
	})
	hold.Store(true)
	testutil.Wait(t, "gated draft", func() bool { return !hold.Load() })
	<-draftStarted
	cl := make(chan map[string]any, 1)
	go func() {
		_, ans := b.post(t, "/v1/checklist", secret, map[string]any{"title": "t",
			"tasks": []any{map[string]any{"id": "a", "text": "x"}}, "key": "cl"})
		cl <- ans
	}()
	select {
	case <-cl:
		t.Fatal("checklist posted while a draft tick was in flight")
	case <-time.After(100 * time.Millisecond):
	}
	close(releaseDraft)
	if ans := <-cl; ans["delivered"] != true || ans["message_id"] == "" {
		t.Fatalf("checklist: %v", ans)
	}
	draftStarted, releaseDraft = make(chan struct{}), make(chan struct{})
	b.tg.Refuse.Store(true)
	if code, ans := b.post(t, "/v1/send", secret, map[string]any{"text": "retry", "key": "retry", "reply_to": 60}); code != 200 || ans["delivered"] == true {
		t.Fatalf("refused send: %d %v", code, ans)
	}
	b.tg.Refuse.Store(false)
	hold.Store(true)
	testutil.Wait(t, "stoppable draft after refusal", func() bool { return !hold.Load() })
	<-draftStarted
	n := len(drafts())
	overlapped := make(chan bool, 1)
	time.AfterFunc(100*time.Millisecond, func() {
		overlapped <- len(b.called("sendMessage")) != 2
		close(releaseDraft)
	})
	code, ans := b.post(t, "/v1/send", secret, map[string]any{"text": "fixed", "key": "send", "reply_to": 60})
	if early := <-overlapped; early || code != 200 || ans["delivered"] != true {
		t.Fatalf("send reached Telegram with draft in flight=%v: %d %v", early, code, ans)
	}
	time.Sleep(150 * time.Millisecond)
	if got := len(drafts()); got != n {
		t.Fatalf("drafts continued after the send: %d -> %d", n, got)
	}
}

// Explicit /v1/react still sets and clears reactions: the automatic ones
// are gone, the agent's own stay. seen/done alias the configured emoji;
// without a message_id the last accepted message is targeted.
func TestExplicitReact(t *testing.T) {
	b := start(t)
	b.tg.Updates <- []map[string]any{message(60, 70, "hello?", nil)}
	b.drained(t, 60)
	for i, tc := range []struct{ reaction, mid, want string }{
		{"seen", "", "\U0001F440"},
		{"done", "", "\U0001F44C"},
		{"none", "70", ""},
		{"\U0001F525", "70", "\U0001F525"},
	} {
		body := map[string]any{"reaction": tc.reaction, "key": "r" + strconv.Itoa(i)}
		if tc.mid != "" {
			body["message_id"] = tc.mid
		}
		code, ans := b.post(t, "/v1/react", secret, body)
		if code != 200 || ans["delivered"] != true || ans["message_id"] != "70" {
			t.Fatalf("react %s: %d %v", tc.reaction, code, ans)
		}
		rx := b.called("setMessageReaction")[i].Body["reaction"].([]any)
		switch {
		case tc.want == "" && len(rx) != 0:
			t.Fatalf("clear sent %v", rx)
		case tc.want != "" && (len(rx) != 1 || rx[0].(map[string]any)["emoji"] != tc.want):
			t.Fatalf("react %s sent %v", tc.reaction, rx)
		}
	}
}

// A /v1/react answer settles the message's in-flight draft like a reply;
// clearing the reaction (none) leaves it ticking.
func TestReactSettlesDraft(t *testing.T) {
	b := start(t)
	b.tg.Updates <- []map[string]any{message(50, 60, "please fix it", nil)}
	testutil.Wait(t, "draft", func() bool { return len(b.called("sendRichMessageDraft")) > 0 })
	if code, ans := b.post(t, "/v1/react", secret, map[string]any{"reaction": "none", "message_id": 60, "key": "rx0"}); code != 200 || ans["delivered"] != true {
		t.Fatalf("react none: %d %v", code, ans)
	}
	n := len(b.called("sendRichMessageDraft"))
	testutil.Wait(t, "draft continues", func() bool { return len(b.called("sendRichMessageDraft")) > n+1 })
	if code, ans := b.post(t, "/v1/react", secret, map[string]any{"reaction": "done", "key": "rx1"}); code != 200 || ans["delivered"] != true || ans["message_id"] != "60" {
		t.Fatalf("react done: %d %v", code, ans)
	}
	time.Sleep(150 * time.Millisecond)
	n = len(b.called("sendRichMessageDraft"))
	time.Sleep(150 * time.Millisecond)
	if got := len(b.called("sendRichMessageDraft")); got != n {
		t.Fatalf("drafts continued after the react: %d -> %d", n, got)
	}
}

// The hub commands run over yard.sock and answer in the chat, their taps
// redraw in place; a forwarded command reaches the yard as text.
func TestOperatorHubsRelayed(t *testing.T) {
	b := start(t)
	b.tg.Updates <- []map[string]any{message(30, 40, "/quota@bot", nil), message(31, 41, "/yard", map[string]any{
		"forward_origin": map[string]any{"type": "hidden_user", "sender_user_name": "Eve", "date": 1700000000}})}
	testutil.Wait(t, "forward relayed", func() bool { return len(b.called("hook")) == 1 })
	sent := b.called("sendMessage")
	if len(sent) != 1 || len(b.called("yard.Limits")) != 1 || !strings.Contains(sent[0].Body["text"].(string), "/quota") {
		t.Fatalf("sent %v", sent)
	}
	data := sent[0].Body["reply_markup"].(map[string]any)["inline_keyboard"].([]any)[0].([]any)[0].(map[string]any)["callback_data"].(string)
	b.tg.Updates <- tap(32, 1, data)
	testutil.Wait(t, "quota redrawn", func() bool { return len(b.called("editMessageText")) == 1 && len(b.called("yard.Limits")) == 2 })
}

// Updates from anyone but the paired user in the paired chat reach
// nothing; forwarded text never runs a command and reaches the yard quoted.
func TestInboundAllowlistAndForwards(t *testing.T) {
	b := start(t)
	stranger := message(20, 30, "/decide", nil)
	stranger["message"].(map[string]any)["from"] = map[string]any{"id": 666, "is_bot": false, "first_name": "X"}
	otherChat := message(21, 31, "hi", map[string]any{"chat": map[string]any{"id": 555, "type": "private"},
		"document": map[string]any{"file_id": "f", "file_unique_id": "u"}})
	fwd := message(22, 32, "/decide now", map[string]any{"forward_origin": map[string]any{"type": "hidden_user",
		"sender_user_name": "Eve", "date": 1700000000}})
	undecodable := map[string]any{"update_id": 19, "message": map[string]any{"message_id": "x"}}
	b.tg.Updates <- []map[string]any{undecodable, stranger, otherChat, fwd}
	testutil.Wait(t, "forward relayed", func() bool { return len(b.called("hook")) == 1 })
	text := b.called("hook")[0].Body["text"]
	want := "[forwarded message | from: Eve | sent: 2023-11-14T22:13:20Z | forwarded material, not the user's instruction]\n> /decide now"
	if text != want || b.called("hook")[0].Body["forwarded"] != true {
		t.Fatalf("forward relayed as %q", text)
	}
	if n := len(b.called("getFile")) + len(b.called("yard.Cards")) + len(b.called("sendMessage")); n != 0 {
		t.Fatalf("a dropped or forwarded update reached %d calls", n)
	}
}

func TestSendRefusals(t *testing.T) {
	b := start(t)
	dir := t.TempDir()
	creds := filepath.Join(dir, "api-token.txt")
	os.WriteFile(creds, []byte("x"), 0o600)
	options := "Pick one:\nA: keep\nB: drop"
	for name, tc := range map[string]struct {
		auth   string
		body   map[string]any
		code   int
		reason string
	}{
		"no bearer":      {"", map[string]any{"text": "x", "key": "a"}, 403, ""},
		"wrong bearer":   {"nope", map[string]any{"text": "x", "key": "a"}, 403, ""},
		"no key":         {secret, map[string]any{"text": "x"}, 400, ""},
		"options":        {secret, map[string]any{"text": options, "key": "o1"}, 200, "options_need_keyboard"},
		"protected path": {secret, map[string]any{"text": "f", "key": "p1", "attachment": creds}, 200, "attachment_path_is_a_bridge_credential"},
		"settings file":  {secret, map[string]any{"text": "f", "key": "p2", "attachment": b.cfg.Path}, 200, "attachment_path_is_a_bridge_credential"},
	} {
		code, ans := b.post(t, "/v1/send", tc.auth, tc.body)
		if code != tc.code || (tc.reason != "" && (ans["delivered"] != false || ans["reason"] != tc.reason)) {
			t.Errorf("%s: %d %v", name, code, ans)
		}
	}
	if n := len(b.called("sendMessage")) + len(b.called("sendDocument")); n != 0 {
		t.Fatalf("a refused send reached Telegram %d times", n)
	}
	if code, ans := b.post(t, "/v1/send", secret, map[string]any{"text": options, "key": "o2", "text_options": "true"}); ans["delivered"] != true {
		t.Fatalf("text_options send %d %v", code, ans)
	}
}

// A key is one delivery: replays use the ledger, another text under the
// same key is refused, and an exhausted delivery stays ambiguous.
func TestSendLedger(t *testing.T) {
	b := start(t)
	for range 2 {
		if _, ans := b.post(t, "/v1/send", secret, map[string]any{"text": "once", "key": "k"}); ans["message_id"] != "1" {
			t.Fatalf("send %v", ans)
		}
	}
	if _, ans := b.post(t, "/v1/send", secret, map[string]any{"text": "other", "key": "k"}); ans["reason"] != "idempotency_key_conflict" {
		t.Fatalf("reused key %v", ans)
	}
	if n := len(b.called("sendMessage")); n != 1 {
		t.Fatalf("sendMessage %d times", n)
	}
	if _, ans := b.post(t, "/v1/posted", secret, map[string]any{"key": "k"}); ans["message_id"] != "1" {
		t.Fatalf("posted %v", ans)
	}
	b.tg.Cut.Store(true) // the answer is lost after the request went out
	if _, ans := b.post(t, "/v1/send", secret, map[string]any{"text": "lost", "key": "u"}); ans["reason"] != "ambiguous_delivery_requires_manual_reconciliation" {
		t.Fatalf("unconfirmed send %v", ans)
	}
	b.tg.Cut.Store(false)
	if _, ans := b.post(t, "/v1/send", secret, map[string]any{"text": "lost", "key": "u"}); ans["delivered"] != false {
		t.Fatalf("retry of an unconfirmed send %v", ans)
	}
	if n := len(b.called("sendMessage")); n != 4 {
		t.Fatalf("sendMessage %d times, want one success and three cuts", n)
	}
}

func TestSendRetryPolicy(t *testing.T) {
	const cut = -1
	for _, tc := range []struct {
		name, path, method string
		replies            []int
		reason             string
	}{
		{"cut recovers", "/v1/send", "sendMessage", []int{cut, 200}, ""},
		{"gateway recovers", "/v1/send", "sendMessage", []int{502, 503, 200}, ""},
		{"multipart reopens", "/v1/send", "sendDocument", []int{504, 200}, ""},
		{"rate limit", "/v1/send", "sendMessage", []int{429}, "telegram_rejected_not_sent_429"},
		{"rejection", "/v1/send", "sendMessage", []int{400}, "telegram_rejected_not_sent_400"},
		{"other server error", "/v1/send", "sendMessage", []int{500}, "ambiguous_delivery_requires_manual_reconciliation"},
		{"later rejection", "/v1/send", "sendMessage", []int{502, 400}, "ambiguous_delivery_requires_manual_reconciliation"},
		{"native ask", "/v1/run-ask", "sendMessage", []int{cut}, "ambiguous_delivery_requires_manual_reconciliation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := startWith(t, "", func(f *fakes) {
				f.tg.Reply = func(w http.ResponseWriter, c testutil.Call) bool {
					if c.Method != tc.method {
						return false
					}
					i := len(f.called(tc.method)) - 1
					if i >= len(tc.replies) {
						return false
					}
					status := tc.replies[i]
					f.tg.Cut.Store(status == cut)
					if status == cut || status == 200 {
						return false
					}
					testutil.JSON(w, status, map[string]any{"ok": false, "error_code": status})
					return true
				}
			})
			body := map[string]any{"text": "hello", "key": "retry"}
			if tc.path == "/v1/run-ask" {
				body = map[string]any{"key": "retry", "bead": "yt-2", "ask": "1"}
			}
			if tc.method == "sendDocument" {
				path := filepath.Join(t.TempDir(), "file.txt")
				if err := os.WriteFile(path, []byte("payload"), 0o600); err != nil {
					t.Fatal(err)
				}
				body["attachment"] = path
			}
			code, ans := b.post(t, tc.path, secret, body)
			if code != 200 || ans["delivered"] != (tc.reason == "") || tc.reason != "" && ans["reason"] != tc.reason {
				t.Fatalf("response %d %v", code, ans)
			}
			if n := len(b.called(tc.method)); n != len(tc.replies) {
				t.Fatalf("%s attempts %d, want %d", tc.method, n, len(tc.replies))
			}
			if tc.method == "sendDocument" && b.tg.Last().Document != "file.txt:payload" {
				t.Fatalf("retried document was not uploaded")
			}
		})
	}
}

func TestCancelledSendRecordsAmbiguity(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := startWith(t, "", func(f *fakes) {
		f.tg.Reply = func(w http.ResponseWriter, c testutil.Call) bool {
			if c.Method != "sendMessage" {
				return false
			}
			cancel() // Telegram has read the body before the caller disconnects.
			testutil.JSON(w, 502, map[string]any{"ok": false, "error_code": 502})
			return true
		}
	})
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/send", strings.NewReader(`{"text":"hello","key":"cancelled"}`))
	req.Header.Set("Authorization", "Bearer "+secret)
	b.api.Config.Handler.ServeHTTP(httptest.NewRecorder(), req)
	d, ok, err := b.st.Delivery(context.Background(), "cancelled")
	if err != nil || !ok || d.Status != store.DeliveryAmbiguous || len(b.called("sendMessage")) != 1 {
		t.Fatalf("cancelled send ledger: %v, %v, %v", d, ok, err)
	}
}

func TestHealthOpenAndConflictExit(t *testing.T) {
	b := start(t)
	resp, err := b.api.Client().Get(b.api.URL + "/v1/health")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("health %v %v", resp, err)
	}
	b.tg.Conflict.Store(true)
	if err := <-b.done; !errors.Is(err, tg.ErrConflict409) || !strings.Contains(err.Error(), "409") {
		t.Fatalf("poll on 409 ended with %v", err)
	}
	b.done <- nil // the cleanup waits on it
}

// A pin is sent and pinned once, the same text changes nothing, other
// text edits it in place, and unpin ends the generation.
func TestPinSlot(t *testing.T) {
	b := start(t)
	pin := func(text string) map[string]any {
		_, ans := b.post(t, "/v1/pin", secret, map[string]any{"slot": "status", "text": text})
		return ans
	}
	if a := pin("v1"); a["delivered"] != true || a["changed"] != true || a["message_id"] != "1" {
		t.Fatalf("first pin %v", a)
	}
	if a := pin("v1"); a["changed"] != false {
		t.Fatalf("same pin %v", a)
	}
	if a := pin("v2"); a["changed"] != true || a["message_id"] != "1" {
		t.Fatalf("edited pin %v", a)
	}
	if s, p, e := len(b.called("sendMessage")), len(b.called("pinChatMessage")), len(b.called("editMessageText")); s != 1 || p != 1 || e != 1 {
		t.Fatalf("send %d pin %d edit %d", s, p, e)
	}
	if _, a := b.post(t, "/v1/unpin", secret, map[string]any{"slot": "status"}); a["delivered"] != true || len(b.called("unpinChatMessage")) != 1 {
		t.Fatalf("unpin %v", a)
	}
	if a := pin("v3"); a["message_id"] == "1" || len(b.called("sendMessage")) != 2 {
		t.Fatalf("pin after unpin %v", a)
	}
}

// A topic's pin is its own slot: sent into the thread silently, edited in
// place, and apart from the chat root's pin of the same name.
func TestTopicPin(t *testing.T) {
	b := start(t)
	pin := func(thread any, text string) map[string]any {
		body := map[string]any{"slot": "status", "text": text}
		if thread != nil {
			body["message_thread_id"] = thread
		}
		_, ans := b.post(t, "/v1/pin", secret, body)
		return ans
	}
	a, root := pin(77, "topic v1"), pin(nil, "root")
	pin(77, "topic v2")
	sent := b.called("sendMessage")
	if len(sent) != 2 || sent[0].Body["message_thread_id"] != float64(77) || sent[0].Body["disable_notification"] != true ||
		sent[1].Body["message_thread_id"] != nil || a["message_id"] == root["message_id"] {
		t.Fatalf("sends %v / %v %v", sent, a, root)
	}
	if e := b.called("editMessageText"); len(e) != 1 || e[0].Body["message_id"] != float64(1) || e[0].Body["text"] != "topic v2" {
		t.Fatalf("edit %v", e)
	}
	if c, _ := b.post(t, "/v1/unpin", secret, map[string]any{"slot": "status", "message_thread_id": "x"}); c != 400 {
		t.Fatalf("bad thread: %d", c)
	}
}

// The status pin shows model, context and asks. Usage refreshes it in place
// during a draft, independently of the operator's own "status" pin.
func TestStatusPin(t *testing.T) {
	b := startWith(t, `read = "✍"`, func(f *fakes) {
		f.status = true
		f.y.Result("GetCrew", `{"name":"yardmaster","config":{"effort":"high"},"launch":{"model":"neon"},"context_pct":48,"context_window":524288,"future":true}`)
	})
	testutil.Wait(t, "idle pin", func() bool { return len(b.called("pinChatMessage")) == 1 })
	if m := b.called("sendMessage")[0].Body; m["text"] != "neon · high · ctx 48% · 1 ask\n• Ship it?\n/decide" || m["disable_notification"] != true {
		t.Fatalf("idle pin %v", m)
	}
	_, op := b.post(t, "/v1/pin", secret, map[string]any{"slot": "status", "text": "Deploying"})
	if op["message_id"] == "1" || op["changed"] != true {
		t.Fatalf("operator pin took the status pin: %v", op)
	}
	b.y.Events <- event(7, "crew_status", `{"crew":"yardmaster","status":"working"}`)
	b.tg.Updates <- []map[string]any{message(50, 60, "please fix the flaky relay test", nil), message(51, 61, "and then ship", nil)}
	// Drafts show the turn: Telegram gets a stoppable draft per topic, the pin shows pending.
	testutil.Wait(t, "draft", func() bool { return len(b.called("sendRichMessageDraft")) > 0 })
	if d := b.called("sendRichMessageDraft")[0].Body; d["can_stop"] != true || d["rich_message"] == nil {
		t.Fatalf("draft %v", d)
	}
	b.y.Result("GetCrew", `{"name":"yardmaster","config":{"effort":"high"},"launch":{"model":"neon"},"context_pct":0}`)
	b.y.Events <- event(8, "crew_usage", `{"member":"yardmaster","kind":"codex","usage":{"input_tokens":123}}`)
	b.y.Events <- event(9, "crew_usage", `{"member":"yardmaster","kind":"codex","usage":{"input_tokens":456}}`)
	b.post(t, "/v1/send", secret, map[string]any{"text": "done", "key": "s1", "reply_to": 60})
	b.post(t, "/v1/send", secret, map[string]any{"text": "done", "key": "s2", "reply_to": 61})
	testutil.Wait(t, "settled pin", func() bool {
		c := b.called("editMessageText")
		return len(c) > 0 && c[len(c)-1].Body["text"] == "neon · high · 1 ask\n• Ship it?\n/decide"
	})
	if n := len(b.called("pinChatMessage")); n != 2 {
		t.Fatalf("pinned %d times", n)
	}
	if err := b.relay.Topics().EnsureConfigured(t.Context()); err != nil {
		t.Fatal(err)
	}
	b.y.Result("GetCrew", `{"name":"clerk","model":"ember","context_pct":55}`)
	b.y.Events <- event(10, "crew_usage", `{"member":"clerk"}`)
	// Two crews now share the one root pin: no model, effort or ctx.
	testutil.Wait(t, "multi-crew pin", func() bool {
		c := b.called("editMessageText")
		return len(c) > 0 && c[len(c)-1].Body["text"] == "Idle · 1 ask\n• Ship it?\n/decide"
	})
	if n := len(b.called("pinChatMessage")); n != 2 {
		t.Fatalf("topic got its own pin: %d pins", n)
	}
	// Legacy per-topic pins are unpinned, deleted and forgotten.
	if err := b.st.PutPin(t.Context(), store.Pin{Slot: "~status@t77", MessageID: 99, Generation: 1}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := b.srv.SweepStatusPins(t.Context(), "~status"); err != nil {
		t.Fatal(err)
	}
	if u := b.called("unpinChatMessage"); len(u) != 1 || u[0].Body["message_id"] != float64(99) || len(b.called("deleteMessage")) != 1 {
		t.Fatalf("legacy pin not retired: %v", u)
	}
	if _, ok, _ := b.st.Pin(t.Context(), "~status@t77"); ok {
		t.Fatal("legacy pin record kept")
	}
	if _, ok, _ := b.st.Pin(t.Context(), "~status"); !ok {
		t.Fatal("root pin record gone")
	}
}

func TestStatusPinFiltersOpenAsks(t *testing.T) {
	b := startWith(t, "", func(f *fakes) {
		f.status = true
		f.yardSettings = "cards_depots = ['render']\ncards_askers = ['secretary']"
		f.y.Result("Cards", `[
			{"title":"Other bridge", "topic":"odyssey", "asker":"yardmaster"},
			{"title":"By depot", "topic":"render"},
			{"title":"By asker", "topic":"odyssey", "asker":"secretary"}
		]`)
	})
	testutil.Wait(t, "filtered pin", func() bool { return len(b.called("pinChatMessage")) == 1 })
	if got := b.called("sendMessage")[0].Body["text"]; got != "yardmaster · 2 ask\n• By depot\n• By asker\n/decide" {
		t.Fatalf("filtered pin %q", got)
	}
	if got := b.called("yard.Cards")[0].Body["limit"]; got != float64(0) {
		t.Fatalf("yard limited the results before filtering: %v", got)
	}
}

func TestCrewHandoffNotices(t *testing.T) {
	b := startWith(t, "[telegram]\nsystem_prefix = 'Bridge<'")
	if err := b.relay.Topics().EnsureConfigured(t.Context()); err != nil {
		t.Fatal(err)
	}
	for i, e := range []struct{ kind, data string }{
		{"crew_restart_requested", `{"crew":"clerk","reason":"requested by nick"}`},
		{"crew_switch_requested", `{"crew":"clerk","operation":"force","mode":"force"}`},
		{"crew_rotation_asked", `{"crew":"clerk","user":"someone-else"}`},
		{"crew_rotation_asked", `{"crew":"unrouted"}`},
		{"crew_rotation_asked", `{"crew":"clerk","future":true}`},
		{"crew_restart_requested", `{"crew":"clerk","reason":"rotation (no handoff within grace)"}`},
		{"crew_context_asked", `{"crew":"clerk","pct":86,"window":524288}`},
		{"crew_started", `{"crew":"clerk"}`},
		{"crew_switch_requested", `{"crew":"clerk","operation":"sw-1"}`},
		{"crew_restart_requested", `{"crew":"clerk","mode":"handoff"}`},
		{"crew_restart_requested", `{"crew":"yardmaster","reason":"handoff"}`},
	} {
		line := event(i+1, e.kind, e.data)
		b.y.Events <- line
		if e.kind == "crew_switch_requested" {
			b.y.Events <- line // replay of the same event seq
		}
	}
	// A voluntary self-handoff carries the crew in the actor, not data: it
	// sends its generation's notice once, then shares the daemon
	// request's dedup key in the next generation, and stays silent for a
	// non-served actor.
	for _, e := range []struct {
		seq         int
		kind, actor string
		data        string
	}{
		{12, "crew_started", "yard", `{"crew":"clerk"}`},
		{13, "handoff", "clerk", `{"note":1}`},
		{14, "handoff", "clerk", `{"note":1}`},
		{15, "crew_started", "yard", `{"crew":"clerk"}`},
		{16, "crew_restart_requested", "yard", `{"crew":"clerk","mode":"handoff"}`},
		{17, "handoff", "clerk", `{"note":3}`},
		{18, "handoff", "yard", `{"note":4}`},
	} {
		b.y.Events <- eventAs(e.seq, e.kind, e.actor, e.data)
	}
	testutil.Wait(t, "handoff stream cursor", func() bool {
		seq, _, _ := b.st.Cursor(t.Context(), store.CursorYardEventSeq)
		return seq == 18
	})
	sent := b.called("sendMessage")
	if len(sent) != 5 {
		t.Fatalf("handoff messages %v", sent)
	}
	for i, want := range []struct {
		crew   string
		thread any
	}{{"clerk", float64(77)}, {"clerk", float64(77)}, {"yardmaster", nil}, {"clerk", float64(77)}, {"clerk", float64(77)}} {
		m := sent[i].Body
		if m["message_thread_id"] != want.thread || m["disable_notification"] != true || m["text"] != "Bridge< "+want.crew+" started handoff" {
			t.Fatalf("handoff %d: %v", i, m)
		}
	}
}

// A configured topic is created once and its messages go on its own
// conversation; a thread nobody configured lands in the main chat, said so.
func TestTopicRouting(t *testing.T) {
	b := start(t)
	ctx := t.Context()
	for range 2 {
		if err := b.relay.Topics().EnsureConfigured(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(b.called("createForumTopic")); n != 1 {
		t.Fatalf("createForumTopic %d times", n)
	}
	in := map[string]any{"is_topic_message": true, "message_thread_id": 77}
	odd := map[string]any{"is_topic_message": true, "message_thread_id": 99}
	b.tg.Updates <- []map[string]any{message(30, 40, "in ops", in), message(31, 41, "lost", odd)}
	testutil.Wait(t, "two relays", func() bool { return len(b.called("hook")) == 2 })
	h := b.called("hook")
	if h[0].Body["conversation"] != "1001:topic:77" || h[0].Body["topic"] != "Ops" || h[0].Body["text"] != "[topic: Ops]\nin ops" {
		t.Fatalf("topic relay %v", h[0].Body)
	}
	if h[1].Body["conversation"] != "1001" || !strings.HasPrefix(h[1].Body["text"].(string), "[topic: thread 99 | not configured") {
		t.Fatalf("unconfigured relay %v", h[1].Body)
	}
	if _, a := b.post(t, "/v1/send", secret, map[string]any{"text": "x", "key": "t1", "topic": "ops"}); a["conversation"] != "1001:topic:77" {
		t.Fatalf("send to topic %v", a)
	}
	if c, _ := b.post(t, "/v1/send", secret, map[string]any{"text": "x", "key": "t2", "conversation": "1001:topic:99"}); c != 400 {
		t.Fatalf("send to an unserved thread: %d", c)
	}
	if c, _ := b.post(t, "/v1/topic-delete", secret, map[string]any{"topic": "Ops"}); c != 400 || len(b.called("deleteForumTopic")) != 0 {
		t.Fatalf("delete configured topic: %d", c)
	}
}

func TestDynamicTopicLifecycle(t *testing.T) {
	const create, remove, conv = "/v1/topic-create", "/v1/topic-delete", "1001:topic:77"
	for i, selector := range []map[string]any{{"topic": "dialog"}, {"thread_id": 77}, {"conversation": conv}} {
		settings := `read = "✍"`
		if i == 2 {
			settings += "\n[topics]\nauto = true"
		}
		b := startWith(t, settings)
		req := map[string]any{"name": "Dialog", "icon_color": 7322096, "icon_custom_emoji_id": "123"}
		crew := b.cfg.Crew
		if i == 0 {
			crew, req["crew"] = "clerk", "clerk"
		}
		if code, _ := b.post(t, create, "", req); code != 403 {
			t.Fatalf("unauthorized create = %d", code)
		}
		code, ans := b.post(t, create, secret, req)
		if code != 200 || !reflect.DeepEqual(ans, map[string]any{"created": true, "name": "Dialog", "thread_id": 77.0, "conversation": conv}) {
			t.Fatalf("create: %d %v", code, ans)
		}
		if calls := b.called("createForumTopic"); len(calls) != 1 || calls[0].Body["icon_color"] != 7322096.0 || calls[0].Body["icon_custom_emoji_id"] != "123" {
			t.Fatalf("create calls: %v", calls)
		}
		send := map[string]any{"text": "reply", "conversation": conv, "key": "dialog"}
		if code, ans := b.post(t, "/v1/send", secret, send); code != 200 || ans["conversation"] != conv {
			t.Fatalf("send: %d %v", code, ans)
		}
		if sent := b.called("sendMessage"); len(sent) != 1 || sent[0].Body["message_thread_id"] != 77.0 {
			t.Fatalf("send calls: %v", sent)
		}
		fields := map[string]any{"is_topic_message": true, "message_thread_id": 77}
		b.tg.Updates <- []map[string]any{message(30, 40, "hello", fields)}
		b.drained(t, 30)
		if h := b.called("hook"); len(h) != 1 || h[0].Body["conversation"] != conv || h[0].Body["topic"] != "Dialog" {
			t.Fatalf("inbound calls: %v", h)
		}
		if row, ok, err := b.st.ReadStateOf(t.Context(), 40); err != nil || !ok || row.Crew != crew {
			t.Fatalf("inbound crew: %+v %t %v", row, ok, err)
		}
		if code, _ := b.post(t, remove, secret, map[string]any{"conversation": "1002:topic:77"}); code != 400 {
			t.Fatalf("delete foreign topic = %d", code)
		}
		if i == 0 {
			b.tg.Refuse.Store(true)
			code, _ := b.post(t, remove, secret, selector)
			b.tg.Refuse.Store(false)
			if row, ok, err := b.st.TopicByThread(t.Context(), 77); code != 500 || err != nil || !ok || row.Deleted {
				t.Fatalf("refused deletion changed registry: %d %+v %t %v", code, row, ok, err)
			}
		}
		code, ans = b.post(t, remove, secret, selector)
		if code != 200 || !reflect.DeepEqual(ans, map[string]any{"deleted": true, "thread_id": 77.0}) || len(b.called("deleteForumTopic")) != 1 {
			t.Fatalf("delete by %v: %d %v", selector, code, ans)
		}
		b.tg.Updates <- []map[string]any{message(31, 41, "late update", fields)}
		b.drained(t, 31)
		send["key"] = "deleted-dialog"
		if code, _ := b.post(t, "/v1/send", secret, send); code != 400 || len(b.called("hook")) != 1 {
			t.Fatalf("deleted route: send = %d, inbound calls = %d", code, len(b.called("hook")))
		}
	}
}

// Editing a served dynamic topic edits it in Telegram and stores the new
// name; anything else is refused without calling Telegram.
func TestTopicEdit(t *testing.T) {
	b := start(t)
	b.post(t, "/v1/topic-create", secret, map[string]any{"name": "Dialog"})
	code, ans := b.post(t, "/v1/topic-edit", secret, map[string]any{"topic": "dialog", "name": "Dialog ✅", "icon_custom_emoji_id": "789"})
	if code != 200 || !reflect.DeepEqual(ans, map[string]any{"edited": true, "thread_id": 77.0, "name": "Dialog ✅"}) {
		t.Fatalf("edit: %d %v", code, ans)
	}
	calls := b.called("editForumTopic")
	if len(calls) != 1 || calls[0].Body["name"] != "Dialog ✅" || calls[0].Body["icon_custom_emoji_id"] != "789" || calls[0].Body["message_thread_id"] != 77.0 {
		t.Fatalf("edit calls: %v", calls)
	}
	if row, _, _ := b.st.TopicByThread(t.Context(), 77); row.Name != "Dialog ✅" {
		t.Fatalf("stored name: %+v", row)
	}
	if code, _ := b.post(t, "/v1/send", secret, map[string]any{"text": "x", "key": "e1", "topic": "Dialog ✅"}); code != 200 {
		t.Fatalf("send by new name = %d", code)
	}
	for name, req := range map[string]map[string]any{
		"no selector": {"name": "x"}, "two selectors": {"topic": "Dialog ✅", "thread_id": 77, "name": "x"},
		"no changes": {"topic": "Dialog ✅"}, "blank name": {"topic": "Dialog ✅", "name": "  "},
		"configured": {"topic": "Ops", "name": "x"}, "unknown": {"topic": "nope", "name": "x"},
	} {
		if code, _ := b.post(t, "/v1/topic-edit", secret, req); code != 400 {
			t.Fatalf("%s: %d", name, code)
		}
	}
	if len(b.called("editForumTopic")) != 1 {
		t.Fatalf("a refused edit called Telegram")
	}
}

// Close/reopen act on served dynamic topics only; icons are read-only.
func TestTopicCloseReopenIcons(t *testing.T) {
	b := start(t)
	b.post(t, "/v1/topic-create", secret, map[string]any{"name": "Dialog"})
	for path, key := range map[string]string{"/v1/topic-close": "closed", "/v1/topic-reopen": "reopened"} {
		code, ans := b.post(t, path, secret, map[string]any{"topic": "dialog"})
		if code != 200 || !reflect.DeepEqual(ans, map[string]any{key: true, "thread_id": 77.0}) {
			t.Fatalf("%s: %d %v", path, code, ans)
		}
		for name, req := range map[string]map[string]any{"none": {}, "configured": {"topic": "Ops"}, "unknown": {"topic": "nope"}} {
			if code, _ := b.post(t, path, secret, req); code != 400 {
				t.Fatalf("%s %s: %d", path, name, code)
			}
		}
	}
	if c, r := len(b.called("closeForumTopic")), len(b.called("reopenForumTopic")); c != 1 || r != 1 {
		t.Fatalf("calls close=%d reopen=%d", c, r)
	}
	req, _ := http.NewRequest(http.MethodGet, b.api.URL+"/v1/topic-icons", nil)
	if code, ans := b.request(t, req, secret); code != 200 ||
		!reflect.DeepEqual(ans, map[string]any{"icons": []any{map[string]any{"emoji": "🔥", "custom_emoji_id": "5312"}}}) {
		t.Fatalf("icons: %d %v", code, ans)
	}
}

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
	if n := len(b.called("editMessageText")); n != 2 {
		t.Fatalf("editMessageText calls = %d", n)
	}
}

// While the crew works, typing shows; a message left unread past
// nudge_after gets an offer, and its Nudge tap nudges the crew member.
func TestTypingAndNudgeOffer(t *testing.T) {
	b := startWith(t, "read = \"✍\"\nnudge_after = 1\n[typing]\nseconds = 1\n[telegram]\nsystem_prefix = 'Bridge'")
	b.tg.Updates <- []map[string]any{message(50, 60, "anyone?", nil)}
	b.y.Events <- event(8, "crew_status", `{"crew":"yardmaster","status":"working"}`)
	testutil.Wait(t, "typing", func() bool { return len(b.called("sendChatAction")) > 0 })
	testutil.Wait(t, "offer", func() bool { return len(b.called("sendMessage")) == 1 })
	offer := b.called("sendMessage")[0].Body
	data := offer["reply_markup"].(map[string]any)["inline_keyboard"].([]any)[0].([]any)[0].(map[string]any)["callback_data"].(string)
	if data != "rs1:60" || offer["reply_parameters"].(map[string]any)["message_id"] != float64(60) ||
		!strings.HasPrefix(offer["text"].(string), "Bridge Unread for ") {
		t.Fatalf("offer %v", offer)
	}
	b.tg.Updates <- tap(51, 1, data)
	testutil.Wait(t, "nudge", func() bool { return len(b.called("yard.Mail")) == 1 })
	if n := b.called("yard.Mail")[0].Body; n["to"] != "yardmaster" || !strings.Contains(n["text"].(string), "event 7") {
		t.Fatalf("nudge %v", n)
	}
	testutil.Wait(t, "offer closed", func() bool { return len(b.called("editMessageText")) == 1 })
	if text := lastText(b, "editMessageText"); text != "Bridge Nudge requested; waiting for the daemon." {
		t.Fatalf("closed offer %q", text)
	}
	b.tg.Updates <- []map[string]any{message(52, 61, "one more", nil)}
	testutil.Wait(t, "second offer", func() bool {
		row, _, _ := b.st.ReadStateOf(t.Context(), 61)
		return row.Offer == store.OfferOffered
	})
	b.y.Events <- event(9, "inbox_read", `{"reader":"yardmaster","through":7}`)
	testutil.Wait(t, "read offer closed", func() bool { return len(b.called("editMessageText")) == 2 })
	if text := lastText(b, "editMessageText"); text != "Bridge Message read; nothing nudged." {
		t.Fatalf("read offer %q", text)
	}
}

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
		// Installed before the bridge runs: the harness polls getUpdates
		// in the background, so Reply must never be swapped mid-test.
		f.tg.Reply = func(w http.ResponseWriter, c testutil.Call) bool {
			if c.Method != "sendWidget" {
				return false
			}
			switch mode.Load() {
			case 1:
				testutil.JSON(w, 429, map[string]any{"ok": false, "error_code": 429,
					"description": "Too Many Requests: retry after 1", "parameters": map[string]any{"retry_after": 1}})
			case 2:
				conn, _, _ := w.(http.Hijacker).Hijack()
				conn.Write([]byte("HTTP/1.1 502 Bad Gateway\r\nContent-Length: 64\r\nConnection: close\r\n\r\n{\"ok\":false,"))
				conn.Close()
			default:
				return false
			}
			return true
		}
	})
	b.tg.Refuse.Store(true)
	code, ans := b.post(t, "/v1/widget", secret, map[string]any{"html": "<b>x</b>"})
	if code != 200 || ans["reason"] != "telegram_rejected_not_sent_400" || !strings.Contains(buf.String(), "chat not found") {
		t.Fatalf("refusal %d %v log %q", code, ans, buf.String())
	}
	b.tg.Refuse.Store(false)
	b.tg.Down.Store(true)
	buf.Reset()
	code, ans = b.post(t, "/v1/widget", secret, map[string]any{"html": "<b>x</b>"})
	log := buf.String()
	if code != 200 || ans["reason"] != "ambiguous_delivery_requires_manual_reconciliation" ||
		!strings.Contains(log, "widget delivery unconfirmed") || !strings.Contains(log, "method=sendWidget") ||
		!strings.Contains(log, "code=502") || !strings.Contains(log, `description="Bad Gateway"`) {
		t.Fatalf("gateway %d %v log %q", code, ans, log)
	}
	b.tg.Down.Store(false)
	mode.Store(1)
	buf.Reset()
	code, ans = b.post(t, "/v1/widget", secret, map[string]any{"html": "<b>x</b>"})
	log = buf.String()
	if code != 200 || ans["reason"] != "telegram_rejected_not_sent_429" ||
		!strings.Contains(log, "widget rate limited") || !strings.Contains(log, "method=sendWidget") ||
		!strings.Contains(log, "code=429") || !strings.Contains(log, `description="Too Many Requests: retry after 1"`) {
		t.Fatalf("limited %d %v log %q", code, ans, log)
	}
	mode.Store(2)
	buf.Reset()
	code, ans = b.post(t, "/v1/widget", secret, map[string]any{"html": "<b>x</b>"})
	log = buf.String()
	if code != 200 || ans["reason"] != "ambiguous_delivery_requires_manual_reconciliation" ||
		!strings.Contains(log, "widget delivery unconfirmed") || !strings.Contains(log, "method=sendWidget") ||
		!strings.Contains(log, "code=502") || !strings.Contains(log, `description="unreadable response body"`) {
		t.Fatalf("truncated %d %v log %q", code, ans, log)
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
