package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"yardr-tg/internal/commands"
	"yardr-tg/internal/relay"
	"yardr-tg/internal/store"
	"yardr-tg/internal/testutil"
	"yardr-tg/internal/yard"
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
	b := startWith(t, "[[command]]\nname = \"deploy\"\ndescription = \"Deploy\"\nurl = \"http://127.0.0.1:9/x\"", func(f *fakes) {
		f.miniSettings = "[mini]\nenabled = true"
	})
	kb := func(data string) string { return `[[{"text":"Yes","callback_data":"` + data + `"}]]` }
	id := relay.AskID("ka")
	for name, tc := range map[string]struct {
		req  map[string]any
		want string
	}{
		"album":       {map[string]any{"attachments": []any{"/tmp/a.png", "/tmp/b.png"}}, "invalid_keyboard"},
		"video":       {map[string]any{"attachment": "/tmp/a.mp4", "attachment_kind": "video"}, "invalid_keyboard"},
		"voice":       {map[string]any{"attachment": "/tmp/a.ogg", "attachment_kind": "voice"}, "invalid_keyboard"},
		"mini unset":  {map[string]any{"keyboard": `[[{"text":"Open","mini_bead":"abc"}]]`}, "mini_public_url_not_configured"},
		"bad bead":    {map[string]any{"keyboard": `[[{"text":"Open","mini_bead":"../abc"}]]`}, "invalid_keyboard"},
		"mixed":       {map[string]any{"keyboard": `[[{"text":"Open","mini_bead":"abc","copy_text":"x"}]]`}, "invalid_keyboard"},
		"hub token":   {map[string]any{"keyboard": kb("hb1:x")}, "foreign_callback_data"},
		"card token":  {map[string]any{"keyboard": kb("cb1:x")}, "foreign_callback_data"},
		"checklist":   {map[string]any{"keyboard": kb("cl1:x:0")}, "foreign_callback_data"},
		"held nudge":  {map[string]any{"keyboard": kb("nh:clerk:1:clear")}, "foreign_callback_data"},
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

func TestMiniBeadButtons(t *testing.T) {
	b := startWith(t, "", func(f *fakes) {
		f.miniSettings = "[mini]\nenabled = true\npublic_url = 'https://example.org/mini?lang=en&bead=old'"
	})
	for route, tc := range map[string]struct {
		method string
		req    map[string]any
	}{
		"send": {"sendMessage", map[string]any{"text": "Ready"}},
		"rich": {"sendRichMessage", map[string]any{"rich_message": map[string]any{"markdown": "Ready"}}},
	} {
		tc.req["key"], tc.req["keyboard"] = route, `[[{"text":"Open","mini_bead":"yardr-6q6v"}]]`
		if code, ans := b.post(t, "/v1/"+route, secret, tc.req); code != 200 || ans["delivered"] != true {
			t.Fatalf("%s: %d %v", route, code, ans)
		}
		markup := b.called(tc.method)[0].Body["reply_markup"].(map[string]any)
		btn := markup["inline_keyboard"].([]any)[0].([]any)[0].(map[string]any)
		if len(btn) != 2 || btn["text"] != "Open" || btn["web_app"].(map[string]any)["url"] != "https://example.org/mini?bead=yardr-6q6v&lang=en" {
			t.Fatalf("%s: unexpected web_app button", route)
		}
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
// holds none of the bridge's own. Its callback takes precedence over the legacy hub.
func TestCommandHandler(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "quota")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nread -r payload\nnames=$(env | cut -d= -f1 | sort | tr '\\n' ' ')\n"+
		`printf '{"actions":[{"type":"send","text":"%s","keyboard":[[{"text":"Again","callback_data":"quota:again"}]]}]}' "$names"`+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("YTG_LEAK_CHECK", "token")
	b := startWith(t, "[[command]]\nname = \"quota\"\ndescription = \"Quota\"\nhandler = \""+script+"\"")
	b.tg.Updates <- []map[string]any{message(30, 9, "/quota now", nil)}
	testutil.Wait(t, "handler answer", func() bool { return len(b.called("sendMessage")) == 1 })
	if text := lastText(b, "sendMessage"); strings.Contains(text, "YTG_LEAK_CHECK") || !strings.Contains(text, "TELEGRAM_BRIDGE_COMMAND") ||
		len(b.called("hook")) != 0 {
		t.Fatalf("handler env %q, hook %v", text, b.called("hook"))
	}
	b.tg.Updates <- tap(31, 1, "quota:again")
	testutil.Wait(t, "callback run", func() bool { return len(b.called("sendMessage")) == 2 && len(b.called("answerCallbackQuery")) == 1 })
	// A failed handler gets the bridge's own notice, prefixed.
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 3\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	b.tg.Updates <- []map[string]any{message(32, 10, "/quota", nil)}
	testutil.Wait(t, "failure notice", func() bool { return len(b.called("sendMessage")) == 3 })
	if text := lastText(b, "sendMessage"); text != "⚙️ Yard: command quota failed" {
		t.Fatalf("failure notice %q", text)
	}
}

// [yardr.mail] sends the operator's unread mail whole, once, before a tell,
// and the mail's own tell is then redundant: mail and timer tells are
// delivered no-ops while the full letter is mirrored. A letter that cannot
// go again ends; it never holds later tells.
func TestWholeMailBeforeTell(t *testing.T) {
	b := startWith(t, "[yardr.mail]")
	at := time.Now().UTC().Format(time.RFC3339Nano) // came after the start, before the first tell
	b.y.Result("UserInbox", `{"mail":[{"seq":14,"at":"`+at+`","from":"yardmaster","to":"nick","text":"The shed <is> painted.","read":false,"new":1},
		{"seq":9,"at":"`+at+`","from":"jo","to":"nick","text":"old","read":true}],"unread":1,"last":14}`)
	for range 2 {
		for _, title := range []string{"mail from yardmaster", "timer from yardmaster"} {
			if code, ans := b.post(t, "/v1/tell", secret, map[string]any{"title": title, "text": "The shed"}); code != 200 || ans["delivered"] != true || ans["message_id"] != nil {
				t.Fatalf("tell %d %v", code, ans)
			}
		}
	}
	sent := b.called("sendMessage")
	if len(sent) != 1 || sent[0].Body["text"] != "📬 mail from yardmaster\n<blockquote>The shed &lt;is&gt; painted.</blockquote>" {
		t.Fatalf("sends %v", sent)
	}
	// Mirrored once already: a tell to another conversation is not held by it.
	if err := b.relay.Topics().EnsureConfigured(t.Context()); err != nil {
		t.Fatal(err)
	}
	if code, ans := b.post(t, "/v1/tell", secret, map[string]any{"text": "ops", "topic": "ops"}); code != 200 || ans["delivered"] != true ||
		len(b.called("sendMessage")) != 2 {
		t.Fatalf("tell to a topic %d %v", code, ans)
	}
}

// Whole mail is on by default with yard RPC: a mail tell is then a delivered
// no-op while its letter is mirrored. Only enabled = false or a refused
// inbox read sends the tell as plain text.
func TestWholeMailTellFallback(t *testing.T) {
	on := start(t)
	at := time.Now().UTC().Format(time.RFC3339Nano)
	on.y.Result("UserInbox", `{"mail":[{"seq":21,"at":"`+at+`","from":"yardmaster","to":"nick","text":"Default on.","read":false,"answered_preview":"Ship <b>now</b>?"}],"unread":1,"last":21}`)
	if code, ans := on.post(t, "/v1/tell", secret, map[string]any{"title": "mail from yardmaster", "text": "Default"}); code != 200 ||
		ans["delivered"] != true || ans["message_id"] != nil || len(on.called("sendMessage")) != 1 || !strings.Contains(lastText(on, "sendMessage"), "↩ Re: Ship &lt;b&gt;now&lt;/b&gt;?") {
		t.Fatalf("default on %d %v", code, ans)
	}
	off := startWith(t, "[yardr.mail]\nenabled = false")
	if code, ans := off.post(t, "/v1/tell", secret, map[string]any{"title": "mail from yardmaster", "text": "The shed"}); code != 200 ||
		ans["delivered"] != true || lastText(off, "sendMessage") != "⚙️ Yard: mail from yardmaster\nThe shed" {
		t.Fatalf("mail off %d %v", code, ans)
	}
	refused := startWith(t, "[yardr.mail]")
	refused.y.Refuse("UserInbox", "forbidden")
	if code, ans := refused.post(t, "/v1/tell", secret, map[string]any{"title": "timer from yardmaster", "text": "Tick"}); code != 200 ||
		ans["delivered"] != true || lastText(refused, "sendMessage") != "⚙️ Yard: timer from yardmaster\nTick" {
		t.Fatalf("refused read %d %v", code, ans)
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
	if code, ans := b.post(t, "/v1/tell", secret, map[string]any{"title": "Build asks", "text": "Which?", "key": "  "}); code != 200 ||
		ans["reason"] != "stable_idempotency_key_required" || ans["failure_kind"] != "permanent" {
		t.Fatalf("whitespace-key ask tell %d %v", code, ans)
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
		for _, key := range []string{"crew-handoff:clerk:0", "nudge-held:clerk:1"} {
			if code, _ := b.post(t, path, secret, map[string]any{"text": "plain", "key": key}); code != 400 {
				t.Fatalf("%s accepted bridge ledger key %s: %d", path, key, code)
			}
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
	_ = b.st.PutPeerMailPending(t.Context(), store.PeerMailPending{Seq: 17, Incoming: true, Peer: "north", Crew: "jo", Remote: "clerk", Text: "gone", Ready: true}, time.Now()) // recovered mail for removed crew jo
	out := eventAs(21, "mail", "yardmaster", `{"to":"clerk","to_peer":"north","id":"w2","text":"Closed?"}`)
	flaky(b.y, "EventsSince", "["+out+"]")
	b.tg.Cut.Store(true)
	b.y.Events <- eventAs(19, "mail", "clerk@north", `{"to":"yardmaster","from":"clerk","from_peer":"north","id":"w0","text":"lost"}`)
	testutil.Wait(t, "cut send", func() bool { return len(b.called("sendMessage")) == 1 })
	b.tg.Cut.Store(false)
	b.y.Events <- eventAs(20, "mail", "clerk@north", `{"to":"yardmaster","from":"clerk","from_peer":"north","id":"w1","text":"Ledger closed.","later":true}`)
	b.y.Events <- eventAs(20, "mail", "clerk@north", `{"to":"yardmaster","from":"clerk","from_peer":"north","id":"w1","text":"Ledger closed."}`)
	b.y.Events <- out
	b.y.Events <- eventAs(22, "mail", "clerk@north", `{"to":"jo","from":"clerk","from_peer":"north","id":"w3","text":"not listed"}`)
	b.y.Events <- eventAs(23, "peer_message_sent", "yard", `{"peer":"north","kind":"mail","id":"w2","way":"push"}`)
	b.y.Events <- eventAs(24, "peer_message_sent", "yard", `{"peer":"north","kind":"mail","id":"w2","way":"push"}`)
	testutil.Wait(t, "outgoing mirror", func() bool { return len(b.called("sendMessage")) == 3 })
	testutil.Wait(t, "pending drained", func() bool { _, ok, _ := b.st.NextPeerMailPending(t.Context()); return !ok })
	sent := b.called("sendMessage")[1:]
	if len(sent) != 2 || sent[0].Body["text"] != "Incoming · clerk@north → yardmaster\n<blockquote>Ledger closed.</blockquote>" ||
		sent[1].Body["text"] != "Outgoing · yardmaster → clerk@north\n<blockquote>Closed?</blockquote>" {
		t.Fatalf("mirror %v", sent)
	}
}

func TestPeerMailDurabilityReopen(t *testing.T) {
	state := t.TempDir()
	dbPath := filepath.Join(state, "yardr-tg.sqlite3")
	var clock atomic.Int64
	clock.Store(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC).UnixNano())
	now := func() time.Time { return time.Unix(0, clock.Load()).UTC() }
	outEv := eventAs(21, "mail", "yardmaster", `{"to":"clerk","to_peer":"north","id":"w2","text":"Closed?"}`)
	ev25, ev26 := eventAs(25, "mail", "clerk@north", `{"to":"yardmaster","from":"clerk","from_peer":"north","id":"w5","text":"held-mail"}`), eventAs(26, "note", "yard", `{"ok":true}`)
	var siblingMax atomic.Uint64
	b1 := startWith(t, "[yardr.peer_mail]\ncrew = [\"yardmaster\"]", func(f *fakes) {
		f.stateDir, f.now = state, now
		f.y.Result("Head", "18")
		f.y.Handle("EventsSince", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) })
		f.tg.Reply = func(w http.ResponseWriter, c testutil.Call) bool {
			txt, _ := c.Body["text"].(string)
			switch {
			case c.Method == "sendMessage" && strings.Contains(txt, "bbbb"):
				testutil.JSON(w, 429, map[string]any{"ok": false, "error_code": 429, "description": "rate", "parameters": map[string]any{"retry_after": 15}})
				return true
			case c.Method == "sendMessage" && strings.Contains(txt, "ambig"):
				conn, _, _ := w.(http.Hijacker).Hijack()
				conn.Close()
				return true
			}
			return false
		}
		f.onStream = func(s *yard.Stream) {
			s.Subscribe("sibling", func(_ context.Context, e yard.Event) { siblingMax.Store(e.Seq) })
		}
	})
	for _, ev := range []string{outEv, eventAs(22, "peer_message_sent", "yard", `{"peer":"north","kind":"mail","id":"w2"}`),
		eventAs(23, "mail", "clerk@north", fmt.Sprintf(`{"to":"yardmaster","from":"clerk","from_peer":"north","id":"w3","text":%q}`, strings.Repeat("a", 3900)+"\n"+strings.Repeat("b", 500))),
		eventAs(24, "mail", "clerk@north", `{"to":"yardmaster","from":"clerk","from_peer":"north","id":"w4","text":"ambig"}`)} {
		b1.y.Events <- ev
	}
	del := func(b *bridge, k string) store.Delivery { d, _, _ := b.st.Delivery(t.Context(), k); return d }
	cur := func(b *bridge) int64 { v, _, _ := b.st.Cursor(t.Context(), store.CursorYardEventSeq); return v }
	testutil.Wait(t, "run1 state", func() bool {
		p, ok, _ := b1.st.NextPeerMailPending(t.Context())
		return cur(b1) == 24 && del(b1, "peermail:23:0").Status == store.DeliverySent && del(b1, "peermail:23:1").Status == store.DeliveryFailed &&
			del(b1, "peermail:24:0").Status == store.DeliveryAmbiguous && ok && p.Attempts >= 1
	})
	p0 := del(b1, "peermail:23:0")
	testutil.ExecSQL(t, dbPath, `CREATE TRIGGER fail_pm25 BEFORE INSERT ON peer_mail_pending WHEN NEW.seq = 25 BEGIN SELECT RAISE(ABORT, 'disk'); END`)
	b1.y.Events <- ev25
	b1.y.Events <- ev26
	testutil.Wait(t, "sibling unblocked", func() bool { return siblingMax.Load() == 26 })
	if v := cur(b1); v != 24 {
		t.Fatalf("cursor advanced past unpersisted seq 25: %d", v)
	}
	_ = b1.st.PutPeerMailPending(t.Context(), store.PeerMailPending{Seq: 24, Incoming: true, Peer: "north", Crew: "yardmaster", Remote: "clerk", Text: "ambig", Ready: true, DueAt: now().Add(30 * time.Second)}, now())
	_ = b1.st.PutPeerMailPending(t.Context(), store.PeerMailPending{Seq: 28, Incoming: true, Peer: "north", Crew: "yardmaster", Remote: "clerk", Text: "conf", Ready: true, DueAt: now().Add(30 * time.Second)}, now())
	_, _, _ = b1.st.ReserveDeliveryIn(t.Context(), "peermail:28:0", "other", "1001", now())
	_ = b1.st.FinishDelivery(t.Context(), "peermail:28:0", store.DeliveryFailed, "", now())
	b1.stop()
	testutil.ExecSQL(t, dbPath, `DROP TRIGGER fail_pm25; UPDATE deliveries SET status='pending' WHERE key='peermail:24:0'; CREATE TRIGGER fail_res_ins BEFORE INSERT ON deliveries WHEN NEW.key='peermail:21:0' BEGIN SELECT RAISE(ABORT,'busy'); END; CREATE TRIGGER fail_res_upd BEFORE UPDATE ON deliveries WHEN NEW.key='peermail:23:1' BEGIN SELECT RAISE(ABORT,'busy'); END`)
	clock.Store(now().Add(time.Minute).UnixNano())
	b2 := startWith(t, "[yardr.peer_mail]\ncrew = [\"yardmaster\"]", func(f *fakes) {
		f.stateDir, f.now = state, now
		f.y.Result("EventsSince", "["+outEv+"]")
		f.y.EventsFunc = func(w http.ResponseWriter, r *http.Request, after string) {
			w.Header().Set("Content-Type", "application/x-ndjson")
			if after == "24" {
				fmt.Fprintf(w, "%s\n%s\n", ev25, ev26)
				w.(http.Flusher).Flush()
			}
			<-r.Context().Done()
		}
	})
	testutil.Wait(t, "pre-send errors rescheduled", func() bool {
		p, ok, _ := b2.st.NextPeerMailPending(t.Context())
		return ok && p.DueAt.After(now()) && cur(b2) == 26 && del(b2, "peermail:25:0").Status == store.DeliverySent
	})
	if del(b2, "peermail:21:0").Key != "" || del(b2, "peermail:23:1").Status != store.DeliveryFailed || len(b2.called("sendMessage")) != 1 {
		t.Fatalf("blocked reserve: d21=%+v d23=%+v sent=%d", del(b2, "peermail:21:0"), del(b2, "peermail:23:1"), len(b2.called("sendMessage")))
	}
	testutil.ExecSQL(t, dbPath, `DROP TRIGGER fail_res_ins; DROP TRIGGER fail_res_upd`)
	clock.Store(now().Add(time.Minute).UnixNano())
	testutil.Wait(t, "recovered after reopen", func() bool {
		_, hasPending, _ := b2.st.NextPeerMailPending(t.Context())
		return !hasPending && del(b2, "peermail:21:0").Status == store.DeliverySent && del(b2, "peermail:23:1").Status == store.DeliverySent
	})
	sent := b2.called("sendMessage")
	th, thOK, _ := b2.st.PeerThreadOf(t.Context(), "north", "23")
	if o := b2.y.OpenedAfter(); len(o) == 0 || o[0] != "24" || len(sent) != 3 || !thOK || strconv.FormatInt(th.MessageID, 10) != p0.Receipt ||
		del(b2, "peermail:24:0").Status != store.DeliveryPending || del(b2, "peermail:28:0").Status != store.DeliveryFailed {
		t.Fatalf("reopen after=%v sent=%d th=%+v d24=%+v d28=%+v", o, len(sent), th, del(b2, "peermail:24:0"), del(b2, "peermail:28:0"))
	}
	for _, c := range sent {
		if txt, _ := c.Body["text"].(string); strings.Contains(txt, "aaaa") || strings.Contains(txt, "ambig") || strings.Contains(txt, "conf") {
			t.Fatalf("resent sent/ambiguous/conflict mail: %q", txt)
		}
	}
}

// A peer-mail retry reuses the first rendering, not a fresh one.
func TestPeerMailRetryKeepsParts(t *testing.T) {
	state := t.TempDir()
	st, err := store.Open(t.Context(), filepath.Join(state, "yardr-tg.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	_ = st.PutPeerMailPending(t.Context(), store.PeerMailPending{Seq: 19, Incoming: true, Peer: "north", Crew: "yardmaster", Remote: "clerk", Text: "retry me", Ready: true}, time.Now())
	_ = st.SavePeerMailPendingParts(t.Context(), 19, []string{"cached retry parts"}, time.Now())
	st.Close()
	b := startWith(t, "[yardr.peer_mail]\ncrew = [\"yardmaster\"]", func(f *fakes) { f.stateDir = state })
	b.y.Events <- eventAs(20, "mail", "clerk@north", `{"to":"yardmaster","from":"clerk","from_peer":"north","id":"w2","text":"kick"}`)
	testutil.Wait(t, "both sent", func() bool { return len(b.called("sendMessage")) == 2 })
	if sent := b.called("sendMessage"); sent[0].Body["text"] != "cached retry parts" {
		t.Fatalf("retry %v", sent)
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

func TestSendReplaceMessageID(t *testing.T) {
	entered := make(chan struct{}, 1)
	release, resume := context.WithCancel(t.Context())
	defer resume()
	handler := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var p commands.Payload
		if json.NewDecoder(req.Body).Decode(&p) != nil || p.CallbackMessageID == nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		kind := "edit_caption"
		if p.UpdateID == 47 {
			kind = "edit"
			entered <- struct{}{}
			<-release.Done()
		}
		fmt.Fprintf(w, `{"actions":[{"type":%q,"message_id":%d,"text":"handler"}]}`, kind, *p.CallbackMessageID)
	}))
	t.Cleanup(handler.Close)
	type gate struct{ ent, rel chan struct{} }
	var armed atomic.Pointer[gate]
	armEdit := func() *gate { g := &gate{make(chan struct{}), make(chan struct{})}; armed.Store(g); return g }
	state := t.TempDir()
	dbPath := filepath.Join(state, "yardr-tg.sqlite3")
	b := startWith(t, fmt.Sprintf("read = \"✍\"\n[[command]]\nname = \"deploy\"\ndescription = \"Deploy\"\nurl = %q", handler.URL+"/run"), func(f *fakes) {
		f.stateDir = state
		f.tg.Reply = func(_ http.ResponseWriter, c testutil.Call) bool {
			if c.Method == "editMessageText" {
				if g := armed.Swap(nil); g != nil {
					close(g.ent)
					<-g.rel
				}
			}
			return false
		}
	})
	_ = b.st.RecordTopic(t.Context(), "Ops", 55, "clerk", time.Now())
	dir := t.TempDir()
	img, ogg, vid := filepath.Join(dir, "pic.png"), filepath.Join(dir, "note.ogg"), filepath.Join(dir, "clip.mp4")
	for p, data := range map[string]string{img: "PNG", ogg: "OGG", vid: "MP4"} {
		_ = os.WriteFile(p, []byte(data), 0o600)
	}
	send := func(req map[string]any) (int, map[string]any) { return b.post(t, "/v1/send", secret, req) }
	kb := func(data string) string {
		return fmt.Sprintf(`[[{"text":"Go","callback_data":%q},{"text":"Run","callback_data":"deploy:go"}]]`, data)
	}
	for name, req := range map[string]map[string]any{
		"empty":      {"text": "x", "key": "r0", "replace_message_id": ""},
		"null":       {"text": "x", "key": "r0", "replace_message_id": nil},
		"non-digit":  {"text": "x", "key": "r0", "replace_message_id": "abc"},
		"zero":       {"text": "x", "key": "r0", "replace_message_id": 0},
		"reply_to":   {"text": "x", "key": "r0", "replace_message_id": 1, "reply_to": 2},
		"album":      {"text": "x", "key": "r0", "replace_message_id": 1, "attachments": []string{img, img}},
		"voice":      {"text": "x", "key": "r0", "replace_message_id": 1, "attachment": ogg, "attachment_kind": "voice"},
		"video_note": {"key": "r0", "replace_message_id": 1, "attachment": img, "attachment_kind": "video_note"},
	} {
		if code, ans := send(req); code != 400 {
			t.Fatalf("%s: %d %v, want 400", name, code, ans)
		}
	}
	id1, id2, id3 := relay.AskID("init"), relay.AskID("rep-txt"), relay.AskID("rep-vid")
	code, ans := send(map[string]any{"text": "v1", "key": "init", "keyboard": kb("ask:" + id1 + ":a")})
	mid := ans["message_id"].(string)
	midN, _ := strconv.Atoi(mid)
	if won, err := b.st.AnswerAgentAsk(t.Context(), "ask:"+id1, "Go", time.Now()); code != 200 || err != nil || !won {
		t.Fatalf("init/answer: %d %v %v", code, won, err)
	}
	repReq := map[string]any{"text": "v2", "key": "rep-txt", "replace_message_id": mid, "keyboard": kb("ask:" + id2 + ":b")}
	// The sent receipt lands only after the old ask is superseded and the new one bound.
	testutil.ExecSQL(t, dbPath, fmt.Sprintf(`CREATE TRIGGER rep_cleanup_first BEFORE UPDATE ON deliveries WHEN NEW.key='rep-txt' AND NEW.status='sent'
	 AND (EXISTS(SELECT 1 FROM agent_asks WHERE id='ask:%s' AND message_id<>%d) OR EXISTS(SELECT 1 FROM agent_asks WHERE id='ask:%s' AND superseded=0))
	 BEGIN SELECT RAISE(ABORT,'cleanup after sent'); END`, id2, midN, id1))
	b.tg.Updates <- tap(47, midN, "deploy:go")
	testutil.Wait(t, "delayed command handler", func() bool { return len(entered) == 1 })
	code, ans = send(repReq)
	resume()
	b.drained(t, 47)
	if code != 200 || ans["delivered"] != true || ans["message_id"] != mid || ans["replaced"] != true || len(b.called("editMessageText")) != 1 {
		t.Fatalf("replace text during command: %d %v, edits=%d", code, ans, len(b.called("editMessageText")))
	}
	if d, _, _ := b.st.Delivery(t.Context(), "rep-txt"); d.Status != store.DeliverySent {
		t.Fatalf("replace delivery status %q, want sent", d.Status)
	}
	testutil.ExecSQL(t, dbPath, `DROP TRIGGER rep_cleanup_first`)
	b.tg.Updates <- tap(48, midN, "ask:"+id1+":a")
	b.drained(t, 48)
	if ask, ok, _ := b.st.AgentAskByID(t.Context(), "ask:"+id1); !ok || !ask.Superseded || !ask.Relayed || len(b.called("hook")) != 1 || len(b.called("editMessageText")) != 1 {
		t.Fatalf("superseded ask: %+v edits=%d", ask, len(b.called("editMessageText")))
	}
	cRep, aRep := send(repReq)
	cCon, aCon := send(map[string]any{"text": "v2", "key": "rep-txt", "replace_message_id": 999, "topic": "general"})
	if cRep != 200 || aRep["replaced"] != true || len(b.called("editMessageText")) != 1 || cCon != 200 || aCon["reason"] != "idempotency_key_conflict" {
		t.Fatalf("replay/conflict: %d %v / %d %v", cRep, aRep, cCon, aCon)
	}
	if code, ans = send(map[string]any{"text": "vid v3", "key": "rep-vid", "replace_message_id": mid, "attachment": vid, "attachment_kind": "video", "keyboard": kb("act:" + id3 + ":next")}); code != 200 || ans["delivered"] != true || ans["replaced"] != true || len(b.called("editMessageMedia")) != 1 {
		t.Fatalf("replace video: %d %v", code, ans)
	}
	_, openStill, _ := b.st.AgentAskByID(t.Context(), "ask:"+id2)
	if ask, ok, _ := b.st.AgentAskByID(t.Context(), "act:"+id3); openStill || !ok || ask.Media != "video" || b.tg.Message(int64(midN)).Document != "clip.mp4:MP4" {
		t.Fatalf("video ask/msg: open=%v %+v %+v", openStill, ask, b.tg.Message(int64(midN)))
	}
	b.tg.Updates <- tap(49, midN, "deploy:go")
	b.drained(t, 49)
	if _, found, err := b.st.AgentAskByID(t.Context(), "act:"+id3); err != nil || found || b.tg.Message(int64(midN)).Text != "handler" {
		t.Fatalf("command caption failed to replace and retire the action: found=%v err=%v", found, err)
	}
	// Topic edit after log eviction: refuses wrong/unknown routes, resolves Ops, preserves replay.
	code, ans = send(map[string]any{"text": "ops1", "key": "ops-init", "topic": "Ops"})
	opsMid, opsConv, opsAsk := ans["message_id"].(string), ans["conversation"].(string), relay.AskID("ops-rep")
	evict := func(base int, gone string) {
		for i := range store.MessageLogKeep + 1 {
			if _, err := b.st.LogMessage(t.Context(), store.Message{ConversationID: opsConv, Direction: store.DirectionOut, MessageID: strconv.Itoa(base + i), Sender: "bot", Text: "fill", At: time.Now()}); err != nil {
				t.Fatalf("evict log %d: %v", base+i, err)
			}
		}
		if _, ok, err := b.st.MessageByID(t.Context(), opsConv, gone); err != nil || ok {
			t.Fatalf("evict: message %s still logged: ok=%v err=%v", gone, ok, err)
		}
	}
	evict(1000, opsMid)
	cBad, _ := send(map[string]any{"text": "bad", "key": "ops-bad", "replace_message_id": opsMid, "topic": "general"})
	cUnk, _ := send(map[string]any{"text": "ghost", "key": "ops-ghost", "replace_message_id": 99999, "topic": "general"})
	opsRepReq := map[string]any{"text": "ops2", "key": "ops-rep", "replace_message_id": opsMid, "keyboard": kb("act:" + opsAsk + ":ok")}
	cOps, aOps := send(opsRepReq)
	ask, ok, _ := b.st.AgentAskByID(t.Context(), "act:"+opsAsk)
	if code, ans = b.post(t, "/v1/read", secret, map[string]any{"topic": "Ops", "message_id": opsMid}); cBad != 400 || cUnk != 400 || cOps != 200 || aOps["conversation"] != opsConv || code != 200 || !ok || ask.ConversationID != opsConv || ask.ThreadID != 55 || ans["messages"].([]any)[0].(map[string]any)["text"] != "ops2" {
		t.Fatalf("topic replace: bad=%d unk=%d ops=%d %v ask=%+v read=%d %v", cBad, cUnk, cOps, aOps, ask, code, ans)
	}
	evict(2000, opsMid)
	cEvictRep, aEvictRep := send(opsRepReq)
	cEvictCon, aEvictCon := send(map[string]any{"text": "ops3", "key": "ops-rep", "replace_message_id": opsMid})
	if cEvictRep != 200 || aEvictRep["replaced"] != true || aEvictRep["conversation"] != opsConv || cEvictCon != 200 || aEvictCon["reason"] != "idempotency_key_conflict" {
		t.Fatalf("post-eviction replay: rep=%d %v con=%d %v", cEvictRep, aEvictRep, cEvictCon, aEvictCon)
	}
	// In-flight callback redraw and concurrent HTTP replacements serialize per message.
	cbID, cbRepID := relay.AskID("cb-init"), relay.AskID("cb-rep")
	_, ans = send(map[string]any{"text": "cb-q", "key": "cb-init", "keyboard": kb("ask:" + cbID + ":a")})
	cbMid := ans["message_id"].(string)
	cbMidN, _ := strconv.Atoi(cbMid)
	g, done := armEdit(), make(chan int, 2)
	b.tg.Updates <- tap(51, cbMidN, "ask:"+cbID+":a")
	<-g.ent
	go func() {
		c, _ := send(map[string]any{"text": "cb-v2", "key": "cb-rep", "replace_message_id": cbMid, "keyboard": kb("act:" + cbRepID + ":b")})
		done <- c
	}()
	time.Sleep(20 * time.Millisecond)
	close(g.rel)
	b.drained(t, 51)
	if <-done != 200 || b.tg.Message(int64(cbMidN)).Text != "cb-v2" || len(b.tg.Message(int64(cbMidN)).Keyboard) != 1 {
		t.Fatalf("callback-vs-replace: msg=%+v", b.tg.Message(int64(cbMidN)))
	}
	g = armEdit()
	r1, r2 := relay.AskID("race-1"), relay.AskID("race-2")
	go func() {
		c, _ := send(map[string]any{"text": "race1", "key": "race-1", "replace_message_id": mid, "keyboard": kb("act:" + r1 + ":a")})
		done <- c
	}()
	<-g.ent
	go func() {
		c, _ := send(map[string]any{"text": "race2", "key": "race-2", "replace_message_id": mid, "keyboard": kb("act:" + r2 + ":b")})
		done <- c
	}()
	time.Sleep(20 * time.Millisecond)
	close(g.rel)
	c1, c2 := <-done, <-done
	_, ok1, _ := b.st.AgentAskByID(t.Context(), "act:"+r1)
	_, ok2, _ := b.st.AgentAskByID(t.Context(), "act:"+r2)
	if c1 != 200 || c2 != 200 || b.tg.Message(int64(midN)).Text != "race2" || ok1 || !ok2 {
		t.Fatalf("serialized state mismatch: c=%d/%d tg=%q ok1=%v ok2=%v", c1, c2, b.tg.Message(int64(midN)).Text, ok1, ok2)
	}
	// A replaced checklist ignores queued taps and edits but keeps its owed batch.
	_, ans = b.post(t, "/v1/checklist", secret, map[string]any{"title": "List", "interactive": true, "tasks": []map[string]any{{"id": "a", "text": "A"}}})
	list, _ := strconv.Atoi(ans["message_id"].(string))
	box := b.tg.Message(int64(list)).Keyboard[0][0].CallbackData
	b.tg.Updates <- tap(52, list, box)
	b.drained(t, 52)
	_, ans = send(map[string]any{"text": "done", "key": "list-rep", "replace_message_id": list})
	b.tg.Updates <- tap(53, list, box)
	b.drained(t, 53)
	cEdit, _ := b.post(t, "/v1/checklist-edit", secret, map[string]any{"message_id": list, "title": "Back"})
	if batch, owed, err := b.st.NextChecklistBatch(t.Context()); ans["replaced"] != true || cEdit != 400 || err != nil || !owed || batch.ID != "q52" || b.tg.Message(int64(list)).Text != "done" {
		t.Fatalf("replaced checklist: %v edit=%d batch=%+v %v msg=%+v", ans, cEdit, batch, err, b.tg.Message(int64(list)))
	}
	// A store failure after the edit is ambiguous, rolls back whole and fences the old ask off; the new one still answers.
	oldID, newID, owedID, unbID := relay.AskID("old"), relay.AskID("new"), relay.AskID("owed"), relay.AskID("unb")
	_, ans = send(map[string]any{"text": "old?", "key": "old", "keyboard": kb("ask:" + oldID + ":a")})
	q, _ := strconv.Atoi(ans["message_id"].(string))
	testutil.ExecSQL(t, dbPath, `CREATE TRIGGER keep_asks BEFORE DELETE ON agent_asks BEGIN SELECT RAISE(ABORT,'kept'); END`)
	hooks, newReq := len(b.called("hook")), map[string]any{"text": "new?", "key": "new", "replace_message_id": q, "keyboard": kb("ask:" + newID + ":b")}
	_, ans = send(newReq)
	edits := len(b.called("editMessageText"))
	_, again := send(newReq)
	b.tg.Updates <- tap(54, q, "ask:"+oldID+":a")
	b.drained(t, 54)
	ask, _, _ = b.st.AgentAskByID(t.Context(), "ask:"+newID)
	_, oldStill, _ := b.st.AgentAskByID(t.Context(), "ask:"+oldID)
	if d, _, _ := b.st.Delivery(t.Context(), "new"); ans["delivered"] == true || ans["reason"] != "ambiguous_delivery_requires_manual_reconciliation" || again["reason"] != ans["reason"] ||
		d.Status != store.DeliveryPending || !oldStill || ask.MessageID != int64(q) || len(b.called("hook")) != hooks || len(b.called("editMessageText")) != edits {
		t.Fatalf("failed finish: %v / %v %+v old=%v %+v hooks=%d", ans, again, d, oldStill, ask, len(b.called("hook"))-hooks)
	}
	b.tg.Updates <- tap(55, q, "ask:"+newID+":b")
	b.drained(t, 55)
	if len(b.called("hook")) != hooks+1 || b.tg.Message(int64(q)).Text != "new?\n✓ Go" {
		t.Fatalf("new ask after failed finish: %+v", b.tg.Message(int64(q)))
	}
	// Staged replacement asks (unanswered and answered-unrelayed) are retired by reconciliation B before late taps drain.
	_, ans = send(map[string]any{"text": "owed?", "key": "owed", "replace_message_id": q, "keyboard": kb("ask:" + owedID + ":o")})
	if won, err := b.st.AnswerAgentAsk(t.Context(), "ask:"+owedID, "Go", time.Now()); ans["reason"] != "ambiguous_delivery_requires_manual_reconciliation" || err != nil || !won {
		t.Fatalf("owed staged ask: %v won=%v err=%v", ans, won, err)
	}
	_, ans = send(map[string]any{"text": "unb?", "key": "unb", "replace_message_id": q, "keyboard": kb("ask:" + unbID + ":u")})
	if ans["reason"] != "ambiguous_delivery_requires_manual_reconciliation" {
		t.Fatalf("unb staged ask: %v", ans)
	}
	// The next replacement settles the unresolved ones: late tap on unb is dropped, owed still relays without redraw, next works.
	testutil.ExecSQL(t, dbPath, `DROP TRIGGER keep_asks`)
	_, ans = send(map[string]any{"text": "go", "key": "next", "replace_message_id": q, "keyboard": kb("act:" + relay.AskID("next") + ":c")})
	b.tg.Updates <- tap(56, q, "ask:"+unbID+":u")
	b.drained(t, 56)
	_, unbStill, _ := b.st.AgentAskByID(t.Context(), "ask:"+unbID)
	if ans["replaced"] != true || unbStill || len(b.called("hook")) != hooks+1 || b.tg.Message(int64(q)).Text != "go" {
		t.Fatalf("late staged tap: %v unbStill=%v hooks=%d msg=%+v", ans, unbStill, len(b.called("hook"))-hooks, b.tg.Message(int64(q)))
	}
	b.tg.Updates <- tap(57, q, "ask:"+owedID+":o")
	b.drained(t, 57)
	owedAsk, owedOK, _ := b.st.AgentAskByID(t.Context(), "ask:"+owedID)
	b.tg.Updates <- tap(58, q, "act:"+relay.AskID("next")+":c")
	b.drained(t, 58)
	if _, stale, _ := b.st.AgentAskByID(t.Context(), "ask:"+oldID); stale || !owedOK || !owedAsk.Superseded || !owedAsk.Relayed || b.tg.Message(int64(q)).Text != "go" || len(b.called("hook")) != hooks+3 {
		t.Fatalf("settled replacement: stale=%v owed=%v %+v msg=%+v hooks=%d", stale, owedOK, owedAsk, b.tg.Message(int64(q)), len(b.called("hook"))-hooks)
	}
}

// A tap queued in its batch behind a slow command still sees a replacement
// completing while it waits: its edit is fenced, not applied over it.
func TestCommandTapQueuedDuringReplacement(t *testing.T) {
	entered := make(chan struct{}, 1)
	release, resume := context.WithCancel(t.Context())
	defer resume()
	handler := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p commands.Payload
		if json.NewDecoder(r.Body).Decode(&p) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if p.UpdateID == 61 {
			entered <- struct{}{}
			<-release.Done()
			fmt.Fprint(w, `{"actions":[]}`)
			return
		}
		fmt.Fprintf(w, `{"actions":[{"type":"edit","message_id":%d,"text":"handler"}]}`, *p.CallbackMessageID)
	}))
	t.Cleanup(handler.Close)
	b := startWith(t, fmt.Sprintf("read = \"✍\"\n[[command]]\nname = \"deploy\"\ndescription = \"Deploy\"\nurl = %q", handler.URL+"/run"))
	_, ans := b.post(t, "/v1/send", secret, map[string]any{"text": "v1", "key": "q-init"})
	mid, _ := strconv.Atoi(ans["message_id"].(string))
	a, c := tap(61, mid, "deploy:go"), tap(62, mid, "deploy:go")
	b.tg.Updates <- append(a, c...)
	testutil.Wait(t, "slow command", func() bool { return len(entered) == 1 })
	if code, rep := b.post(t, "/v1/send", secret, map[string]any{"text": "v2", "key": "q-rep", "replace_message_id": mid}); code != 200 || rep["replaced"] != true {
		t.Fatalf("replace: %d %v", code, rep)
	}
	resume()
	b.drained(t, 62)
	if got := b.tg.Message(int64(mid)).Text; got != "v2" {
		t.Fatalf("queued command overwrote the replacement: %q", got)
	}
	if n := len(b.called("editMessageText")); n != 1 {
		t.Fatalf("edits=%d, want 1 (the replacement)", n)
	}
}
