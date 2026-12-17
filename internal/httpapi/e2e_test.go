package httpapi_test

import (
	"context"
	"errors"
	"io"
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

	"yardr-tg/internal/httpapi"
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
	var hold, refuseSend atomic.Bool
	b := startWith(t, `read = "✍"`, func(f *fakes) {
		f.tg.Reply = func(w http.ResponseWriter, c testutil.Call) bool {
			if c.Method == "sendMessage" && refuseSend.Load() {
				testutil.JSON(w, 400, map[string]any{"ok": false, "error_code": 400, "description": "Bad Request: chat not found"})
				return true
			}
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
	refuseSend.Store(true)
	if code, ans := b.post(t, "/v1/send", secret, map[string]any{"text": "retry", "key": "retry", "reply_to": 60}); code != 200 || ans["delivered"] == true {
		t.Fatalf("refused send: %d %v", code, ans)
	}
	refuseSend.Store(false)
	hold.Store(true)
	testutil.Wait(t, "stoppable draft after refusal", func() bool { return !hold.Load() })
	<-draftStarted
	n, sentBefore := len(drafts()), len(b.called("sendMessage"))
	overlapped := make(chan bool, 1)
	time.AfterFunc(100*time.Millisecond, func() {
		overlapped <- len(b.called("sendMessage")) != sentBefore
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
	// Non-string keys must be refused (400) rather than silently dropped.
	for path, body := range map[string]map[string]any{
		"/v1/send":        {"text": "x", "key": 123},
		"/v1/tell":        {"text": "x", "key": 123},
		"/v1/react":       {"reaction": "seen", "message_id": 1, "key": 123},
		"/v1/card":        {"card": "ask:1", "key": 123},
		"/v1/siding-card": {"depot": "yardr-tg", "key": 123},
	} {
		if code, ans := b.post(t, path, secret, body); code != 400 || ans["error"] != "key must be a string" {
			t.Errorf("%s non-string key: %d %v", path, code, ans)
		}
	}
}

// A key is one delivery: replays use the ledger, another text under the
// same key is refused, and a cut-after-accept stays ambiguous without retrying.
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
	if _, ans := b.post(t, "/v1/send", secret, map[string]any{"text": "lost", "key": "u"}); ans["delivered"] != false || ans["reason"] != "ambiguous_delivery_requires_manual_reconciliation" {
		t.Fatalf("replay of an unconfirmed send %v", ans)
	}
	if n := len(b.called("sendMessage")); n != 2 {
		t.Fatalf("sendMessage %d times, want one success and one cut", n)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestSendRetryPolicy(t *testing.T) {
	const (
		cut           = -1
		preWriteErr   = -2
		preWrite503   = -3
		zeroID        = -4
		shortAlbum    = -5
		zeroAlbumID   = -6
		rateLimitLong = -7
		ambiguous     = "ambiguous_delivery_requires_manual_reconciliation"
	)
	for _, tc := range []struct {
		name, path, method string
		replies            []int
		reason             string
		replayRecovers     bool
	}{
		{"pre-write transport recovers", "/v1/send", "sendMessage", []int{preWriteErr, 200}, "", false},
		{"pre-write 503 recovers", "/v1/send", "sendMessage", []int{preWrite503, 200}, "", false},
		{"multipart reopens", "/v1/send", "sendDocument", []int{preWriteErr, 200}, "", false},
		{"rate limit recovers", "/v1/send", "sendMessage", []int{429, 200}, "", false},
		{"rate limit over cap", "/v1/send", "sendMessage", []int{rateLimitLong}, "telegram_rejected_not_sent_429", true},
		{"cut stays ambiguous", "/v1/send", "sendMessage", []int{cut}, ambiguous, false},
		{"gateway 502 ambiguous", "/v1/send", "sendMessage", []int{502}, ambiguous, false},
		{"gateway 504 ambiguous", "/v1/send", "sendMessage", []int{504}, ambiguous, false},
		{"server 500 ambiguous", "/v1/send", "sendMessage", []int{500}, ambiguous, false},
		{"rejection", "/v1/send", "sendMessage", []int{400}, "telegram_rejected_not_sent_400", false},
		{"native ask cut", "/v1/run-ask", "sendMessage", []int{cut}, ambiguous, false},
		{"zero message id", "/v1/send", "sendMessage", []int{zeroID}, ambiguous, false},
		{"short album receipt", "/v1/send", "sendMediaGroup", []int{shortAlbum}, ambiguous, false},
		{"album zero message id", "/v1/send", "sendMediaGroup", []int{zeroAlbumID}, ambiguous, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var attempts atomic.Int32
			b := startWith(t, "", func(f *fakes) {
				base := f.bot.HTTP.Transport
				f.bot.HTTP.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
					if strings.HasSuffix(r.URL.Path, "/"+tc.method) {
						i := int(attempts.Add(1) - 1)
						if i < len(tc.replies) {
							switch tc.replies[i] {
							case preWriteErr:
								return nil, errors.New("dial tcp: connection refused")
							case preWrite503:
								return &http.Response{StatusCode: 503, Header: http.Header{},
									Body: io.NopCloser(strings.NewReader(`{"ok":false,"error_code":503,"description":"Service Unavailable"}`))}, nil
							}
						}
					}
					return base.RoundTrip(r)
				})
				f.tg.Reply = func(w http.ResponseWriter, c testutil.Call) bool {
					if c.Method != tc.method {
						return false
					}
					i := int(attempts.Load() - 1)
					if i >= len(tc.replies) {
						return false
					}
					status := tc.replies[i]
					f.tg.Cut.Store(status == cut)
					switch status {
					case cut, 200:
						return false
					case rateLimitLong:
						testutil.JSON(w, 429, map[string]any{"ok": false, "error_code": 429, "parameters": map[string]any{"retry_after": 30}})
					case zeroID:
						testutil.JSON(w, 200, map[string]any{"ok": true, "result": map[string]any{"message_id": 0}})
					case shortAlbum:
						testutil.JSON(w, 200, map[string]any{"ok": true, "result": []map[string]any{{"message_id": 10}}})
					case zeroAlbumID:
						testutil.JSON(w, 200, map[string]any{"ok": true, "result": []map[string]any{{"message_id": 10}, {"message_id": 0}}})
					default:
						testutil.JSON(w, status, map[string]any{"ok": false, "error_code": status})
					}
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
			if tc.method == "sendMediaGroup" {
				dir := t.TempDir()
				var paths []string
				for _, name := range []string{"a.txt", "b.txt"} {
					p := filepath.Join(dir, name)
					if err := os.WriteFile(p, []byte(name), 0o600); err != nil {
						t.Fatal(err)
					}
					paths = append(paths, p)
				}
				body["attachments"] = paths
			}
			code, ans := b.post(t, tc.path, secret, body)
			if code != 200 || ans["delivered"] != (tc.reason == "") || tc.reason != "" && ans["reason"] != tc.reason {
				t.Fatalf("response %d %v", code, ans)
			}
			if n := int(attempts.Load()); n != len(tc.replies) {
				t.Fatalf("%s attempts %d, want %d", tc.method, n, len(tc.replies))
			}
			if tc.method == "sendDocument" && b.tg.Last().Document != "file.txt:payload" {
				t.Fatalf("retried document was not uploaded")
			}
			// Same-key replay: delivered and ambiguous stay idempotent; proven non-delivery can retry.
			if tc.reason == "" || tc.reason == ambiguous {
				_, replay := b.post(t, tc.path, secret, body)
				if replay["delivered"] != (tc.reason == "") || replay["message_id"] != ans["message_id"] || int(attempts.Load()) != len(tc.replies) {
					t.Fatalf("replay %v (attempts %d)", replay, attempts.Load())
				}
			} else if tc.replayRecovers {
				_, replay := b.post(t, tc.path, secret, body)
				if replay["delivered"] != true || int(attempts.Load()) != len(tc.replies)+1 {
					t.Fatalf("failed-key replay %v (attempts %d)", replay, attempts.Load())
				}
			}
		})
	}
}

func TestCancelledSendRecordsAmbiguity(t *testing.T) {
	for _, tc := range []struct{ path, body, key string }{
		{"/v1/send", `{"text":"hello","key":"cancelled"}`, "cancelled"},
		{"/v1/pin", `{"slot":"cancelled","text":"hello"}`, "pin:cancelled:g1:message"},
	} {
		ctx, cancel := context.WithCancel(context.Background())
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
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+secret)
		b.api.Config.Handler.ServeHTTP(httptest.NewRecorder(), req)
		d, ok, err := b.st.Delivery(context.Background(), tc.key)
		if err != nil || !ok || d.Status != store.DeliveryAmbiguous || len(b.called("sendMessage")) != 1 {
			t.Fatalf("%s cancelled ledger: %v, %v, %v", tc.path, d, ok, err)
		}
	}
	// Finalization failure propagates as reconciliation with message_id and prevents resend.
	bf := start(t)
	testutil.ExecSQL(t, filepath.Join(bf.cfg.StateDir, "yardr-tg.sqlite3"),
		`CREATE TRIGGER fail_sent BEFORE UPDATE OF status ON deliveries WHEN NEW.status = 'sent' BEGIN SELECT RAISE(ABORT, 'fail'); END`)
	const amb = "ambiguous_delivery_requires_manual_reconciliation"
	for _, tc := range []struct {
		path, method, key string
		body              map[string]any
	}{
		{"/v1/send", "sendMessage", "fin-s", map[string]any{"text": "hi", "key": "fin-s"}},
		{"/v1/poll", "sendPoll", "fin-p", map[string]any{"question": "Q?", "options": []string{"A", "B"}, "key": "fin-p"}},
		{"/v1/rich", "sendRichMessage", "fin-r", map[string]any{"rich_message": map[string]any{"blocks": []any{map[string]any{"type": "paragraph"}}}, "key": "fin-r"}},
		{"/v1/carousel", "sendMessage", "fin-c", map[string]any{"pages": []map[string]any{{"text": "A"}, {"text": "B"}}, "key": "fin-c"}},
		{"/v1/checklist", "sendMessage", "fin-l", map[string]any{"title": "T", "tasks": []map[string]any{{"id": "a", "text": "A"}}, "key": "fin-l"}},
	} {
		before := len(bf.called(tc.method))
		code, ans := bf.post(t, tc.path, secret, tc.body)
		_, rep := bf.post(t, tc.path, secret, tc.body)
		d, _, _ := bf.st.Delivery(t.Context(), tc.key)
		if code != 200 || ans["delivered"] != false || ans["message_id"] == "" || ans["reason"] != amb || ans["failure_kind"] != "permanent" ||
			rep["delivered"] != false || rep["reason"] != amb || d.Status != store.DeliveryPending || len(bf.called(tc.method))-before != 1 {
			t.Fatalf("%s finalization: code=%d ans=%v rep=%v d=%+v calls=%d", tc.path, code, ans, rep, d, len(bf.called(tc.method))-before)
		}
	}
	// Shutdown cancels a blocked send after grace and joins its finalizer before return.
	inSend, release := make(chan struct{}), make(chan struct{})
	bs := startWith(t, "", func(f *fakes) {
		f.tg.Reply = func(w http.ResponseWriter, c testutil.Call) bool {
			if c.Method != "sendMessage" {
				return false
			}
			close(inSend)
			<-release
			testutil.JSON(w, 200, map[string]any{"ok": true, "result": map[string]any{"message_id": 99}})
			return true
		}
	})
	srv, _ := httpapi.New(httpapi.Options{Config: bs.cfg, Secret: secret, Bot: bs.bot, Store: bs.st, Relay: bs.relay, ShutdownGrace: 30 * time.Millisecond})
	ln, _ := httpapi.Listen("127.0.0.1:0", false)
	sctx, scancel := context.WithCancel(context.Background())
	serveDone, reqDone := make(chan error, 1), make(chan struct{})
	go func() { serveDone <- srv.Serve(sctx, ln) }()
	go func() {
		defer close(reqDone)
		req, _ := http.NewRequest(http.MethodPost, "http://"+ln.Addr().String()+"/v1/send", strings.NewReader(`{"text":"slow","key":"shut-k"}`))
		req.Header.Set("Authorization", "Bearer "+secret)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}()
	<-inSend
	scancel()
	if err := <-serveDone; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Serve after grace: %v", err)
	}
	if d, ok, err := bs.st.Delivery(t.Context(), "shut-k"); err != nil || !ok || d.Status != store.DeliveryAmbiguous {
		t.Fatalf("after Serve return: %+v ok=%v err=%v", d, ok, err)
	}
	close(release)
	<-reqDone
	if d, _, _ := bs.st.Delivery(t.Context(), "shut-k"); d.Status != store.DeliveryAmbiguous {
		t.Fatalf("write happened after Serve return: %+v", d)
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
