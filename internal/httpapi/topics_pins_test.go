package httpapi_test

import (
	"maps"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"yardr-tg/internal/store"
	"yardr-tg/internal/testutil"
)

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
	// Cut first send leaves slot ambiguous on blind retry; explicit unpin recovers it.
	b.tg.Cut.Store(true)
	_, cut := b.post(t, "/v1/pin", secret, map[string]any{"slot": "rec", "text": "a"})
	b.tg.Cut.Store(false)
	_, blind := b.post(t, "/v1/pin", secret, map[string]any{"slot": "rec", "text": "a"})
	if cut["reason"] != "ambiguous_delivery_requires_manual_reconciliation" || blind["reason"] != cut["reason"] || len(b.called("sendMessage")) != 3 {
		t.Fatalf("ambiguous pin: cut=%v blind=%v sends=%d", cut, blind, len(b.called("sendMessage")))
	}
	if _, u := b.post(t, "/v1/unpin", secret, map[string]any{"slot": "rec"}); u["delivered"] != true {
		t.Fatalf("recovery unpin: %v", u)
	}
	if _, ok := b.post(t, "/v1/pin", secret, map[string]any{"slot": "rec", "text": "b"}); ok["delivered"] != true || len(b.called("sendMessage")) != 4 {
		t.Fatalf("repin after recovery: %v sends=%d", ok, len(b.called("sendMessage")))
	}
}

// A topic's pin is its own slot: sent into the thread silently, edited in
// place, and apart from the chat root's pin of the same name. Named
// selectors resolve to the thread; conflicting ones are refused.
func TestTopicPin(t *testing.T) {
	b := start(t)
	if err := b.relay.Topics().EnsureConfigured(t.Context()); err != nil {
		t.Fatal(err)
	}
	pin := func(sel map[string]any, text string) map[string]any {
		body := map[string]any{"slot": "status", "text": text}
		maps.Copy(body, sel)
		_, ans := b.post(t, "/v1/pin", secret, body)
		return ans
	}
	a, root := pin(map[string]any{"topic": "ops"}, "topic v1"), pin(nil, "root")
	pin(map[string]any{"conversation": "1001:topic:77"}, "topic v2")
	sent := b.called("sendMessage")
	if len(sent) != 2 || sent[0].Body["message_thread_id"] != float64(77) || sent[0].Body["disable_notification"] != true ||
		sent[1].Body["message_thread_id"] != nil || a["message_id"] == root["message_id"] {
		t.Fatalf("sends %v / %v %v", sent, a, root)
	}
	if e := b.called("editMessageText"); len(e) != 1 || e[0].Body["message_id"] != float64(1) || e[0].Body["text"] != "topic v2" {
		t.Fatalf("edit %v", e)
	}
	// A named General shares the root slot; conflicts and bad selectors fail.
	if g := pin(map[string]any{"topic": "general"}, "root v2"); g["message_id"] != root["message_id"] || len(b.called("sendMessage")) != 2 {
		t.Fatalf("general pin %v", g)
	}
	for name, sel := range map[string]map[string]any{
		"thread vs topic": {"message_thread_id": 99, "topic": "ops"},
		"topic vs conv":   {"topic": "ops", "conversation": "1001"},
		"general vs conv": {"topic": "general", "conversation": "1001:topic:77"},
		"unknown topic":   {"topic": "nope"},
	} {
		sel["slot"], sel["text"] = "status", "x"
		if c, _ := b.post(t, "/v1/pin", secret, sel); c != 400 {
			t.Fatalf("%s: %d", name, c)
		}
	}
	if _, u := b.post(t, "/v1/unpin", secret, map[string]any{"slot": "status", "topic": "ops"}); u["delivered"] != true || u["message_id"] != a["message_id"] {
		t.Fatalf("unpin by topic %v", u)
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
			{"title":"Other bridge", "topic":"example", "asker":"yardmaster"},
			{"title":"By depot", "topic":"render"},
			{"title":"By asker", "topic":"example", "asker":"secretary"}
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
	if c, _ := b.post(t, "/v1/send", secret, map[string]any{"text": "x", "key": "t3", "topic": "general", "conversation": "1001:topic:77"}); c != 400 {
		t.Fatalf("send with general topic and topic conversation: %d", c)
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
