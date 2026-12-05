package httpapi_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"yardr-tg/internal/relay"
	"yardr-tg/internal/testutil"
)

// tap is a callback query update from the paired user on message mid.
func tap(update, mid int, data string) []map[string]any {
	return []map[string]any{{"update_id": update, "callback_query": map[string]any{"id": "q" + strconv.Itoa(update), "data": data,
		"from":    map[string]any{"id": chatID, "is_bot": false, "first_name": "Nick"},
		"message": map[string]any{"message_id": mid, "date": 1, "chat": map[string]any{"id": chatID, "type": "private"}}}}}
}

func lastText(b *bridge, method string) string {
	c := b.called(method)
	if len(c) == 0 {
		return ""
	}
	s, _ := c[len(c)-1].Body["text"].(string)
	return s
}

// An agent keyboard carries only this send's ask:/act: buttons or a
// [[command]]'s; the bridge's own prefixes are foreign, and a keyboard never
// rides an album, video, voice note or video note. An ask is answered once:
// one relay, one edit, then "Already answered".
func TestAgentKeyboards(t *testing.T) {
	b := startWith(t, "[[command]]\nname = \"deploy\"\ndescription = \"Deploy\"\nurl = \"http://127.0.0.1:9/x\"")
	kb := func(data string) string { return `[[{"text":"Yes","callback_data":"` + data + `"}]]` }
	id := relay.AskID("ka")
	for name, tc := range map[string]struct {
		req  map[string]any
		want string
	}{
		"album":       {map[string]any{"attachments": []any{"/tmp/a.png", "/tmp/b.png"}}, "invalid_keyboard"},
		"video":       {map[string]any{"attachment": "/tmp/a.mp4", "attachment_kind": "video"}, "invalid_keyboard"},
		"voice":       {map[string]any{"attachment": "/tmp/a.ogg", "attachment_kind": "voice"}, "invalid_keyboard"},
		"hub token":   {map[string]any{"keyboard": kb("hb1:x")}, "foreign_callback_data"},
		"card token":  {map[string]any{"keyboard": kb("cb1:x")}, "foreign_callback_data"},
		"checklist":   {map[string]any{"keyboard": kb("cl1:x:0")}, "foreign_callback_data"},
		"siding":      {map[string]any{"keyboard": kb("siding:x")}, "foreign_callback_data"},
		"other ask":   {map[string]any{"keyboard": kb("ask:0123456789abcdef:y")}, "invalid_keyboard"},
		"long data":   {map[string]any{"keyboard": kb("deploy:" + strings.Repeat("x", 60))}, "invalid_keyboard"},
		"label field": {map[string]any{"keyboard": `[[{"text":"a | b","callback_data":"ask:` + id + `:y"}]]`}, "invalid_keyboard"},
	} {
		tc.req["text"], tc.req["key"] = "Ship?", "ka"
		if tc.req["keyboard"] == nil {
			tc.req["keyboard"] = kb("ask:" + id + ":y")
		}
		if code, ans := b.post(t, "/v1/send", secret, tc.req); code != 200 || ans["reason"] != tc.want {
			t.Fatalf("%s: %d %v, want %s", name, code, ans, tc.want)
		}
	}
	if len(b.called("sendMessage")) != 0 {
		t.Fatal("a refused keyboard was sent")
	}

	code, ans := b.post(t, "/v1/send", secret, map[string]any{"text": "Ship?", "key": "ka",
		"keyboard": `[[{"text":"Yes","callback_data":"ask:` + id + `:y"},{"text":"No","callback_data":"ask:` + id + `:n"}],
			[{"text":"Deploy","callback_data":"deploy:go"}]]`})
	if code != 200 || ans["delivered"] != true || b.called("sendMessage")[0].Body["reply_markup"] == nil {
		t.Fatalf("keyboard send %d %v", code, ans)
	}
	mid, _ := strconv.Atoi(ans["message_id"].(string))
	b.tg.Updates <- tap(20, mid+1, "ask:"+id+":y") // another message: dropped
	b.tg.Updates <- tap(21, mid, "ask:"+id+":y")
	testutil.Wait(t, "ask relay and edit", func() bool { return len(b.called("editMessageText")) == 1 })
	hook := b.called("hook")
	if len(hook) != 1 || hook[0].Body["text"] != "[ask answer | choice: Yes | message: "+ans["message_id"].(string)+"]\nquestion: Ship?" ||
		lastText(b, "editMessageText") != "Ship?\n✓ Yes" {
		t.Fatalf("relay %v, edit %q", hook, lastText(b, "editMessageText"))
	}
	b.tg.Updates <- tap(22, mid, "ask:"+id+":n")
	testutil.Wait(t, "already answered", func() bool { return len(b.called("answerCallbackQuery")) == 3 })
	if b.called("answerCallbackQuery")[2].Body["text"] != "Already answered" || len(b.called("hook")) != 1 {
		t.Fatalf("second tap %v", b.called("answerCallbackQuery")[2].Body)
	}
}

// A /v1/send keyboard may carry tap-to-copy buttons: they ride to Telegram
// as copy_text with no callback and no ask row, and bad ones refuse as
// invalid_keyboard.
func TestSendCopyTextButtons(t *testing.T) {
	b := start(t)
	id := relay.AskID("kc")
	for name, kb := range map[string]string{
		"empty":          `[[{"text":"Copy","copy_text":""}]]`,
		"empty object":   `[[{"text":"Copy","copy_text":{"text":""}}]]`,
		"long":           `[[{"text":"Copy","copy_text":{"text":"` + strings.Repeat("x", 257) + `"}}]]`,
		"long shorthand": `[[{"text":"Copy","copy_text":"` + strings.Repeat("y", 257) + `"}]]`,
		"with callback":  `[[{"text":"Copy","copy_text":"x","callback_data":"ask:` + id + `:y"}]]`,
		"with url":       `[[{"text":"Copy","copy_text":"x","url":"https://example.com"}]]`,
	} {
		if code, ans := b.post(t, "/v1/send", secret, map[string]any{"text": "Run?", "key": "kc", "keyboard": kb}); code != 200 || ans["reason"] != "invalid_keyboard" {
			t.Fatalf("%s: %d %v", name, code, ans)
		}
	}
	if len(b.called("sendMessage")) != 0 {
		t.Fatal("a refused keyboard was sent")
	}
	code, ans := b.post(t, "/v1/send", secret, map[string]any{"text": "Run?", "key": "kc",
		"keyboard": `[[{"text":"Copy SHA","copy_text":{"text":"abc123"}},{"text":"Copy cmd","copy_text":"make test"}],` +
			`[{"text":"Yes","callback_data":"ask:` + id + `:y"}]]`})
	if code != 200 || ans["delivered"] != true {
		t.Fatalf("copy send %d %v", code, ans)
	}
	row := b.called("sendMessage")[0].Body["reply_markup"].(map[string]any)["inline_keyboard"].([]any)[0].([]any)
	if first := row[0].(map[string]any); first["copy_text"].(map[string]any)["text"] != "abc123" {
		t.Fatalf("copy button %v", first)
	}
	if _, ok := row[1].(map[string]any)["callback_data"]; ok {
		t.Fatalf("copy button carries callback_data: %v", row[1])
	}
	ask, ok, err := b.st.AgentAskByID(context.Background(), "ask:"+id)
	if err != nil || !ok || len(ask.Options) != 1 || ask.Options[0].Data != "ask:"+id+":y" {
		t.Fatalf("ask rows %v %v %v", ask, ok, err)
	}
}

// A [[command]] runs its handler, never the yard; the handler's environment
// holds none of the bridge's own.
func TestCommandHandler(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "deploy")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nread -r payload\nnames=$(env | cut -d= -f1 | sort | tr '\\n' ' ')\n"+
		`printf '{"actions":[{"type":"send","text":"%s","keyboard":[[{"text":"Again","callback_data":"deploy:again"}]]}]}' "$names"`+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("YTG_LEAK_CHECK", "token")
	b := startWith(t, "[[command]]\nname = \"deploy\"\ndescription = \"Deploy\"\nhandler = \""+script+"\"")
	b.tg.Updates <- []map[string]any{message(30, 9, "/deploy now", nil)}
	testutil.Wait(t, "handler answer", func() bool { return len(b.called("sendMessage")) == 1 })
	if text := lastText(b, "sendMessage"); strings.Contains(text, "YTG_LEAK_CHECK") || !strings.Contains(text, "TELEGRAM_BRIDGE_COMMAND") ||
		len(b.called("hook")) != 0 {
		t.Fatalf("handler env %q, hook %v", text, b.called("hook"))
	}
	b.tg.Updates <- tap(31, 1, "deploy:again")
	testutil.Wait(t, "callback run", func() bool { return len(b.called("sendMessage")) == 2 && len(b.called("answerCallbackQuery")) == 1 })
	// A failed handler gets the bridge's own notice, prefixed.
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 3\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	b.tg.Updates <- []map[string]any{message(32, 10, "/deploy", nil)}
	testutil.Wait(t, "failure notice", func() bool { return len(b.called("sendMessage")) == 3 })
	if text := lastText(b, "sendMessage"); text != "⚙️ Yard: command deploy failed" {
		t.Fatalf("failure notice %q", text)
	}
}

// [yardr.mail] sends the operator's unread mail whole, once, before a tell.
// A letter that cannot go again ends; it never holds later tells.
func TestWholeMailBeforeTell(t *testing.T) {
	b := startWith(t, "[yardr.mail]")
	at := time.Now().UTC().Format(time.RFC3339Nano) // came after the start, before the first tell
	b.y.Result("UserInbox", `{"mail":[{"seq":14,"at":"`+at+`","from":"yardmaster","to":"nick","text":"The shed <is> painted.","read":false,"new":1},
		{"seq":9,"at":"`+at+`","from":"jo","to":"nick","text":"old","read":true}],"unread":1,"last":14}`)
	for range 2 {
		if code, ans := b.post(t, "/v1/tell", secret, map[string]any{"title": "mail from yardmaster", "text": "The shed"}); code != 200 || ans["delivered"] != true {
			t.Fatalf("tell %d %v", code, ans)
		}
	}
	sent := b.called("sendMessage")
	if len(sent) != 2 || sent[0].Body["text"] != "mail from yardmaster\n<blockquote>The shed &lt;is&gt; painted.</blockquote>" ||
		sent[1].Body["text"] != "⚙️ Yard: mail from yardmaster\nThe shed" {
		t.Fatalf("sends %v", sent)
	}
	// Mirrored once already: a tell to another conversation is not held by it.
	if err := b.relay.Topics().EnsureConfigured(t.Context()); err != nil {
		t.Fatal(err)
	}
	if code, ans := b.post(t, "/v1/tell", secret, map[string]any{"text": "ops", "topic": "ops"}); code != 200 || ans["delivered"] != true ||
		len(b.called("sendMessage")) != 3 {
		t.Fatalf("tell to a topic %d %v", code, ans)
	}
}

// An ask tell while decision cards are pushed sends nothing: the card
// already shows it, and the delivered no-op keeps the yard's notify hook
// from retrying. Push is on by default with cards owned, so the harness
// proves that default; with push off or limited to runs, the tell goes
// with the Tap /decide line; without cards, or for a non-ask tell, the
// plain text goes as before. All forms carry the configured bridge prefix.
func TestAskTellSuppressedWithCards(t *testing.T) {
	push := start(t)
	native := "ask:0123456789abcdef0123456789abcdef"
	for name, tell := range map[string]map[string]any{
		"single": {"title": "yardmaster asks", "text": "Ship it?", "key": "t1"},
		"native": {"title": "Pick one, yardmaster asks", "text": "Which?", "key": native},
		"batch":  {"title": "2 new in yardr", "text": "Two wait.", "key": "t3"},
	} {
		code, ans := push.post(t, "/v1/tell", secret, tell)
		if code != 200 || ans["delivered"] != true || ans["message_id"] != nil || ans["conversation"] != "1001" {
			t.Fatalf("%s: %d %v", name, code, ans)
		}
	}
	if n := len(push.called("sendMessage")); n != 0 {
		t.Fatalf("suppressed tells sent %d messages", n)
	}
	push.cfg.Yardr.CardsPushKinds = []string{"run"}
	if code, ans := push.post(t, "/v1/tell", secret, map[string]any{"title": "yardmaster asks", "text": "Ship it?", "key": "t5"}); code != 200 ||
		ans["delivered"] != true || lastText(push, "sendMessage") != "⚙️ Yard: yardmaster asks\nShip it?\nTap /decide to answer." {
		t.Fatalf("run-only push ask tell %d %v", code, ans)
	}
	b := start(t)
	b.cfg.Yardr.CardsPush = false
	if code, ans := b.post(t, "/v1/tell", secret, map[string]any{"title": "yardmaster asks", "text": "Ship it?", "key": "t1"}); code != 200 ||
		ans["delivered"] != true || lastText(b, "sendMessage") != "⚙️ Yard: yardmaster asks\nShip it?\nTap /decide to answer." {
		t.Fatalf("push-off ask tell %d %v", code, ans)
	}
	if code, ans := b.post(t, "/v1/tell", secret, map[string]any{"title": "note", "text": "world", "key": "t4"}); code != 200 ||
		ans["delivered"] != true || lastText(b, "sendMessage") != "⚙️ Yard: note\nworld" {
		t.Fatalf("non-ask tell %d %v", code, ans)
	}
	bare := startBare(t)
	if code, ans := bare.post(t, "/v1/tell", secret, map[string]any{"title": "yardmaster asks", "text": "Ship it?", "key": "t1"}); code != 200 ||
		ans["delivered"] != true || lastText(bare, "sendMessage") != "⚙️ Yard: yardmaster asks\nShip it?" {
		t.Fatalf("ask tell without cards %d %v", code, ans)
	}
}

func TestTellPrefixKeepsDeliveryIdentity(t *testing.T) {
	b := startWith(t, "[telegram]\nsystem_prefix = ''")
	for _, path := range []string{"/v1/tell", "/v1/send", "/v1/tell"} {
		code, ans := b.post(t, path, secret, map[string]any{"text": "plain", "key": "plain"})
		if code != 200 || ans["delivered"] != true || ans["message_id"] != "1" {
			t.Fatalf("%s with the same plain delivery identity: %d %v", path, code, ans)
		}
	}
	if sent := b.called("sendMessage"); len(sent) != 1 || sent[0].Body["text"] != "plain" {
		t.Fatalf("unprefixed delivery %v", sent)
	}
	b = startWith(t, "[telegram]\nsystem_prefix = 'Bridge'")
	for _, path := range []string{"/v1/send", "/v1/tell"} {
		if code, _ := b.post(t, path, secret, map[string]any{"text": "plain", "key": "crew-handoff:clerk:0"}); code != 400 {
			t.Fatalf("%s accepted a handoff ledger key: %d", path, code)
		}
	}
	b.post(t, "/v1/send", secret, map[string]any{"text": "agent text", "key": "agent"})
	// A plain send seeds the same fingerprint a tell before prefixes used.
	if code, ans := b.post(t, "/v1/tell", secret, map[string]any{"text": "agent text", "key": "agent"}); code != 200 || ans["message_id"] != "1" {
		t.Fatalf("tell replay of pre-prefix receipt: %d %v", code, ans)
	}
	b.post(t, "/v1/tell", secret, map[string]any{"text": "notice text", "key": "tell"})
	if sent := b.called("sendMessage"); len(sent) != 2 || sent[0].Body["text"] != "agent text" || sent[1].Body["text"] != "Bridge notice text" {
		t.Fatalf("agent and notice messages %v", sent)
	}
}

// [yardr.peer_mail] mirrors a listed crew member's linked-yard mail: in when
// the yard accepts it, out once the link confirms it, nothing else.
// The yard not answering at boot sets the floor at the crew's first event;
// a refused letter holds nothing up; a letter not read back stays for the
// confirmation's replay.
func TestPeerMailMirror(t *testing.T) {
	b := startWith(t, "[yardr.peer_mail]\ncrew = [\"yardmaster\"]", func(f *fakes) { flaky(f.y, "Head", "18") })
	line := func(seq int, kind, actor, data string) string {
		return `{"seq":` + strconv.Itoa(seq) + `,"kind":"` + kind + `","actor":"` + actor + `","at":"2026-12-01T10:00:00Z","data":` + data + `}`
	}
	out := line(21, "mail", "yardmaster", `{"to":"clerk","to_peer":"north","id":"w2","text":"Closed?"}`)
	flaky(b.y, "EventsSince", "["+out+"]")
	b.tg.Cut.Store(true)
	b.y.Events <- line(19, "mail", "clerk@north", `{"to":"yardmaster","from":"clerk","from_peer":"north","id":"w0","text":"lost"}`)
	testutil.Wait(t, "cut send", func() bool { return len(b.called("sendMessage")) == 1 })
	b.tg.Cut.Store(false)
	b.y.Events <- line(20, "mail", "clerk@north", `{"to":"yardmaster","from":"clerk","from_peer":"north","id":"w1","text":"Ledger closed.","later":true}`)
	b.y.Events <- line(20, "mail", "clerk@north", `{"to":"yardmaster","from":"clerk","from_peer":"north","id":"w1","text":"Ledger closed."}`)
	b.y.Events <- out
	b.y.Events <- line(22, "mail", "clerk@north", `{"to":"jo","from":"clerk","from_peer":"north","id":"w3","text":"not listed"}`)
	b.y.Events <- line(23, "peer_message_sent", "yard", `{"peer":"north","kind":"mail","id":"w2","way":"push"}`)
	b.y.Events <- line(24, "peer_message_sent", "yard", `{"peer":"north","kind":"mail","id":"w2","way":"push"}`)
	testutil.Wait(t, "outgoing mirror", func() bool { return len(b.called("sendMessage")) == 3 })
	sent := b.called("sendMessage")[1:]
	if sent[0].Body["text"] != "Incoming · clerk@north → yardmaster\n<blockquote>Ledger closed.</blockquote>" ||
		sent[1].Body["text"] != "Outgoing · yardmaster → clerk@north\n<blockquote>Closed?</blockquote>" {
		t.Fatalf("mirror %v", sent)
	}
}

// /v1/siding-card reads the yard forward-compatibly, sends once under its
// key, and a Fold tap folds exactly the beads shown, unless they changed.
func TestSidingCard(t *testing.T) {
	b := start(t)
	b.y.Result("Flows", `{"travelling":2,"new_field":{},"depots":[{"name":"yard","kind":"git","flows":[{"name":"default","source":"store",
		"stages":[{"stage":"new","group":"builders","beads":[]},{"stage":"siding","group":"sid","fold":3,"lamp":"none",
		"beads":[{"bead":"y-a","title":"A","tone":"none"},{"bead":"y-b","title":"B"}]}]}]}]}`)
	b.y.Result("SidingBeads", `[{"bead":"y-a","points":1,"entered":"2026-12-01T10:00:00Z"},{"bead":"y-b","points":2,"extra":"x"}]`)
	b.y.Result("NextStages", `{"bead":"y-a","stage":"siding","stages":["new","backlog"],"flow":{"name":"default"}}`)
	b.y.Result("FoldBeads", `{"id":"y-c","stage":"new","title":"yard bundle"}`)
	fold := func(key string) (int, string) {
		code, ans := b.post(t, "/v1/siding-card", secret, map[string]any{"depot": "yard", "key": key})
		if code != 200 || ans["delivered"] != true {
			t.Fatalf("siding-card %d %v", code, ans)
		}
		sent := b.called("sendMessage")
		row := sent[len(sent)-1].Body["reply_markup"].(map[string]any)["inline_keyboard"].([]any)[0].([]any)
		mid, _ := strconv.Atoi(ans["message_id"].(string))
		return mid, row[0].(map[string]any)["callback_data"].(string)
	}
	mid, data := fold("s1")
	if _, ans := b.post(t, "/v1/siding-card", secret, map[string]any{"depot": "yard", "key": "s1"}); ans["already"] != true ||
		len(b.called("sendMessage")) != 1 {
		t.Fatalf("replay %v", ans)
	}
	if _, ans := b.post(t, "/v1/siding-card", secret, map[string]any{"depot": "other", "key": "s1"}); ans["reason"] != "idempotency_key_conflict" {
		t.Fatalf("key reuse %v", ans)
	}
	b.y.Result("SidingBeads", `[{"bead":"y-a","points":1},{"bead":"y-b","points":2,"stuck":"held"}]`)
	b.tg.Updates <- tap(40, mid, data)
	testutil.Wait(t, "stale tap", func() bool { return len(b.called("answerCallbackQuery")) == 1 })
	if len(b.called("yard.FoldBeads")) != 0 {
		t.Fatal("a changed siding folded")
	}
	b.y.Result("SidingBeads", `[{"bead":"y-a","points":1},{"bead":"y-b","points":2}]`)
	mid, data = fold("s2")
	b.tg.Updates <- tap(41, mid, data)
	testutil.Wait(t, "fold", func() bool { return len(b.called("answerCallbackQuery")) == 2 })
	got := b.called("yard.FoldBeads")
	if len(got) != 1 || fmt.Sprint(got[0].Body["args"]) != "[[y-a y-b] map[Title: To:new] nick]" || !strings.Contains(lastText(b, "editMessageText"), "Folded into y-c") {
		t.Fatalf("fold %v, card %q", got, lastText(b, "editMessageText"))
	}
}

// flaky answers method HTTP 500 once, then result.
func flaky(y *testutil.Yard, method, result string) {
	var failed atomic.Bool
	y.Handle(method, func(w http.ResponseWriter, _ *http.Request) {
		if failed.CompareAndSwap(false, true) {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		io.WriteString(w, `{"result":`+result+`}`)
	})
}
