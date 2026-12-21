package relay

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"yardr-tg/internal/cards"
	"yardr-tg/internal/config"
	"yardr-tg/internal/i18n"
	"yardr-tg/internal/store"
	"yardr-tg/internal/testutil"
	"yardr-tg/internal/yard"
)

type testRelay struct {
	r    *Relay
	st   *store.Store
	tg   *testutil.Telegram
	yard *testutil.Yard
	now  time.Time
}

func newTestRelay(t *testing.T, withYard bool) *testRelay {
	t.Helper()
	st := testutil.OpenStore(t)
	fake, bot := testutil.NewTelegram(t)
	tr := &testRelay{st: st, tg: fake, now: time.Now()}
	var yc *yard.Client
	if withYard {
		tr.yard = testutil.NewYard(t)
		yc = tr.yard.Client(t, "nick")
	}
	cat := i18n.MustFor("en")
	r := &Relay{cfg: &config.Config{Bot: config.Bot{ChatID: 5, UserID: 5}, Crew: "c"}, bot: bot, st: st, cat: cat,
		log: slog.New(slog.DiscardHandler), now: func() time.Time { return tr.now }}
	r.topics, r.reads = NewTopics(r.cfg, nil, st, nil), &ReadStates{r: r, yard: yc, cat: cat, offerEvery: time.Hour}
	r.aware, r.status = newAwareness(r, yc), newStatusPin(r, yc, cat)
	r.aware.draftEvery, r.aware.ctx, r.status.debounce = 10*time.Millisecond, t.Context(), 15*time.Millisecond
	tr.r = r
	return tr
}

func TestOnceRecordsSentAfterCancellation(t *testing.T) {
	tr := newTestRelay(t, false)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := tr.r.once(ctx, "command:1:0", "send", func() (string, error) { cancel(); return "42", nil }); err != nil {
		t.Fatal(err)
	}
	if d, ok, err := tr.st.Delivery(t.Context(), "command:1:0"); err != nil || !ok || d.Status != store.DeliverySent || d.Receipt != "42" {
		t.Fatalf("cancelled command delivery: %+v, %t, %v", d, ok, err)
	}
}

// A step that moved a message on after offer listed it stops the offer.
func TestSendOfferRereadsStateUnderLock(t *testing.T) {
	tr, ctx := newTestRelay(t, false), t.Context()
	listed := store.ReadState{MessageID: 60, ConversationID: "1", Crew: "c", State: store.ReadLanded}
	tr.st.Land(ctx, listed, tr.now)
	tr.st.AdvanceReadState(ctx, 60, store.ReadRead, tr.now)
	tr.r.reads.sendOffer(ctx, listed, tr.now)
	if _, ok, _ := tr.st.Delivery(ctx, "readstate:offer:60"); ok {
		t.Fatal("stale offer reserved")
	}
	cctx, cancel := context.WithCancel(ctx)
	tr.tg.Reply = func(_ http.ResponseWriter, _ testutil.Call) bool { cancel(); return false }
	_, _ = tr.r.reads.React(cctx, 60, "👍", "react:cancel")
	if d, ok, err := tr.st.Delivery(ctx, "react:cancel"); err != nil || !ok || d.Status == store.DeliveryPending {
		t.Fatalf("cancelled react ledger: %v %v %v", d, ok, err)
	}
}

// Line 1 stays within the topbar's 55 runes, shows no zero counters, and
// lines 2+ exist only with open asks.
func TestStatusPinRender(t *testing.T) {
	sp := &StatusPin{cat: i18n.MustFor("en")}
	many := []string{snippet("alpha beta gamma delta"), snippet("second one"), snippet("third message here"), snippet("fourth")}
	for _, c := range []struct {
		label       string
		snips, asks []string
		want        string
	}{
		{"neon-medium", nil, nil, "neon-medium"},
		{"neon · gpt", nil, []string{"A?", "B?", "C?", "D?"}, "neon · gpt · 4 ask\n• A?\n• B?\n• C?\n/decide"},
		{"neon", many[:1], nil, `On (1): "alpha beta gamma…"`},
		{"neon", many, []string{"A?"}, ""},
	} {
		got := sp.render(c.label, 0, 0, c.snips, c.asks)
		first, _, _ := strings.Cut(got, "\n")
		if n := len([]rune(first)); n > statusLineMax || (c.want != "" && got != c.want) || strings.Contains(got, "0 ask") {
			t.Fatalf("render %q (%d runes), want %q", got, n, c.want)
		}
	}
	if got := sp.render("neon", 0, 0, many, nil); !strings.Contains(got, "+") || !strings.HasPrefix(got, "On (4): ") {
		t.Fatalf("overflow %q", got)
	}
}

// Queued turns pin `pending (N)` after ctx during a draft, dropping once shown.
func TestStatusPinPendingCount(t *testing.T) {
	tr, ctx := newTestRelay(t, true), t.Context()
	tr.yard.Result("GetCrew", `{"model":"m","context_pct":24}`)
	var pinned string
	tr.r.EnableStatusPin(func(_ context.Context, _ string, _ int64, text string) error { pinned = text; return nil })
	check := func(want string) {
		t.Helper()
		tr.r.status.drainPending(ctx)
		if pinned != want {
			t.Fatalf("pin = %q, want %q", pinned, want)
		}
	}
	tr.r.aware.Landed(ctx, Route{Conversation: "1", Crew: "c"}, 0, 60, 10, "one")
	check("m · ctx 24% · pending (1)")
	tr.r.aware.Landed(ctx, Route{Conversation: "1", Crew: "c"}, 0, 61, 11, "two")
	check("m · ctx 24% · pending (2)")
	// Shown to the crew through seq 10: one queued turn left, draft still live.
	seq10 := int64(10)
	tr.r.aware.OnStreamEvent("inbox_shown", 12, event{Reader: "other", Through: &seq10})
	check("m · ctx 24% · pending (2)")
	tr.r.aware.OnStreamEvent("inbox_shown", 12, event{Reader: "c", Through: &seq10})
	check("m · ctx 24% · pending (1)")
	tr.r.aware.OnStreamEvent("inbox_read", 13, event{Reader: "c", Through: new(int64(11))})
	check("m · ctx 24%")
	tr.r.TurnSent("1", 0)
	check("m · ctx 24%")
}

// Effort is its own segment before ctx: from config, the launch, or the
// args flags, and never doubled when the model already ends with it.
func TestCrewLabelEffort(t *testing.T) {
	y := testutil.NewYard(t)
	sp := &StatusPin{yard: y.Client(t, "nick")}
	for _, c := range []struct{ crew, want string }{
		{`{"launch":{"model":"neon"},"config":{"effort":"high"},"context_pct":48}`, "neon · high"},
		{`{"launch":{"model":"neon","effort":"low"}}`, "neon · low"},
		{`{"launch":{"model":"neon"},"config":{"args":["--effort","high"]}}`, "neon · high"},
		{`{"launch":{"model":"neon"},"config":{"args":["--reasoning-effort=low"]}}`, "neon · low"},
		{`{"launch":{"model":"neon"},"config":{"args":["-c","model_reasoning_effort=\"medium\""]}}`, "neon · medium"},
		{`{"launch":{"model":"neon"},"config":{"effort":"high","args":["--effort","low"]}}`, "neon · high"},
		{`{"launch":{"model":"gemini-4-neon-medium"},"config":{"effort":"medium"}}`, "gemini-4-neon-medium"},
		{`{"launch":{"model":"neon"}}`, "neon"},
		{`{"config":{"effort":"high"}}`, "yardmaster · high"},
	} {
		y.Result("GetCrew", c.crew)
		if got, _ := sp.crewLabel(t.Context(), "yardmaster"); got != c.want {
			t.Fatalf("crewLabel %s = %q, want %q", c.crew, got, c.want)
		}
	}
}

// Restore preserves snippets and arrival times, deduplicates turns already
// landed live, and skips turns settled before restart.
func TestAwarenessRestoreAndDedup(t *testing.T) {
	tr, ctx := newTestRelay(t, false), t.Context()
	old := tr.now.Add(-2 * time.Hour)
	tr.r.EnableStatusPin(func(context.Context, string, int64, string) error { return nil })
	tr.st.LogMessage(ctx, store.Message{ConversationID: "1", Direction: store.DirectionIn, MessageID: "60", Text: "still working on it", At: old})
	tr.st.Land(ctx, store.ReadState{MessageID: 60, ConversationID: "1", ThreadID: 7, Seq: 3, Crew: "c"}, old)
	tr.st.Land(ctx, store.ReadState{MessageID: 61, ConversationID: "1", ThreadID: 7, Seq: 4, Crew: "c"}, old)
	tr.st.AdvanceReadState(ctx, 61, store.ReadDone, old)
	tr.r.aware.Landed(ctx, Route{Conversation: "1", Crew: "c"}, 7, 62, 5, "live turn")
	tr.r.aware.Restore(ctx)
	tr.r.aware.Restore(ctx)
	if busy, snips := tr.r.aware.ThreadState(7); busy || len(snips) != 2 || snips[0] != `"still working on…"` || snips[1] != `"live turn"` {
		t.Fatalf("restored state busy=%v snips=%q", busy, snips)
	}
	if got := tr.r.aware.threads[7].turns[0].landedAt.UnixMilli(); got != old.UnixMilli() {
		t.Fatalf("restored arrival %d, want %d", got, old.UnixMilli())
	}
	tr.r.TurnSent("1", 60)
	fresh := newAwareness(tr.r, nil)
	fresh.Restore(ctx)
	if ts := fresh.threads[7]; ts == nil || len(ts.turns) != 1 || ts.turns[0].mid != 62 {
		t.Fatalf("fresh restore = %+v", ts)
	}
	// TurnSent without reply_to persists completion for that conversation only; hook-only turns expire past ReadStateTTL.
	tr.st.LogMessage(ctx, store.Message{ConversationID: "2", Direction: store.DirectionIn, MessageID: "64", Text: "other conv", At: tr.now})
	tr.r.aware.Landed(ctx, Route{Conversation: "1", Crew: "c"}, 7, 63, 6, "second")
	tr.r.aware.Landed(ctx, Route{Conversation: "2", Crew: "c"}, 8, 64, 7, "other conv")
	tr.r.TurnSent("1", 0)
	fresh2 := newAwareness(tr.r, nil)
	fresh2.Restore(ctx)
	_, s1 := fresh2.ThreadState(7)
	_, s2 := fresh2.ThreadState(8)
	if len(s1) != 0 || len(s2) != 1 || s2[0] != `"other conv"` {
		t.Fatalf("after TurnSent(0): conv1=%q conv2=%q", s1, s2)
	}
	tr.now = tr.now.Add(store.ReadStateTTL)
	fresh2.Expire(tr.now)
	if _, s2 = fresh2.ThreadState(8); len(s2) != 0 {
		t.Fatalf("hook-only turn survived past ReadStateTTL: %q", s2)
	}
}

func TestStatusPinResumesRefresh(t *testing.T) {
	for _, reason := range []string{"expiry", "crew stopped"} {
		t.Run(reason, func(t *testing.T) {
			tr, ctx := newTestRelay(t, true), t.Context()
			tr.yard.Result("GetCrew", `{"model":"test-model"}`)
			tr.r.aware.Restore(ctx)
			tr.r.aware.Landed(ctx, Route{Conversation: "1", Crew: "c"}, 0, 60, 10, "pending")
			tr.r.aware.Landed(ctx, Route{Conversation: "1", Crew: "other"}, 0, 61, 11, "pending")
			tr.r.aware.Landed(ctx, Route{Conversation: "1", Crew: "c"}, 0, 62, 13, "pending")
			if reason == "expiry" {
				tr.now = tr.now.Add(typingMax)
			}
			tr.r.aware.Landed(ctx, Route{Conversation: "1", Crew: "other"}, 0, 63, 14, "fresh")
			var pinned string
			tr.r.EnableStatusPin(func(_ context.Context, _ string, _ int64, text string) error { pinned = text; return nil })
			if reason == "crew stopped" {
				tr.r.handleEvent(ctx, yard.Event{Seq: 12, Kind: "crew_stopped", Data: []byte(`{"crew":"c"}`)})
				if got := tr.r.aware.threads[0].turns[0].mid; got != 61 {
					t.Fatalf("oldest after idle = %d, want 61", got)
				}
				tr.r.TurnSent("", 61)
				if got := tr.r.aware.threads[0].turns[0].mid; got != 62 {
					t.Fatalf("oldest after answer = %d, want 62", got)
				}
				tr.r.handleEvent(ctx, yard.Event{Seq: 16, Kind: "crew_stopped", Data: []byte(`{"crew":"c"}`)})
				tr.r.aware.Landed(ctx, Route{Conversation: "1", Crew: "c"}, 0, 64, 15, "late hook receipt")
			}
			tr.r.status.refreshAll(ctx)
			if ts := tr.r.aware.threads[0]; ts == nil || len(ts.turns) != 1 || ts.turns[0].mid != 63 || pinned != "test-model · pending (1)" {
				t.Fatalf("turns=%+v pin=%q, want only 63 with reconciled pending", ts, pinned)
			}
			tr.r.TurnSent("1", 0)
			fresh := newAwareness(tr.r, nil)
			fresh.Restore(ctx)
			if active := fresh.ActiveThreads(); len(active) != 0 {
				t.Fatalf("answered turns restored on threads %v", active)
			}
			tr.r.status.refreshAll(ctx)
			if pinned != "test-model" {
				t.Fatalf("pin = %q, want test-model", pinned)
			}
		})
	}
}

// StatusPin refreshes run serially without stale overwrites; openAsks skips
// queries when cards are disabled and preserves lastAsks on transient RPC error.
func TestStatusPinSerializationAndAsks(t *testing.T) {
	tr := newTestRelay(t, true)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	tr.yard.Result("Cards", `[{"title":"Should ignore"}]`)
	if got := tr.r.status.openAsks(ctx); got != nil || len(tr.yard.Called("Cards")) != 0 {
		t.Fatalf("cards=nil openAsks=%v calls=%d", got, len(tr.yard.Called("Cards")))
	}
	svc, err := cards.New(tr.r.status.yard, tr.r.bot, tr.st, cards.Options{ChatID: 5, UserID: 5, Lang: "en"})
	if err != nil {
		t.Fatal(err)
	}
	tr.r.cards = svc
	tr.yard.Result("Cards", `[{"title":"Ship it?"}]`)
	got1 := tr.r.status.openAsks(ctx)
	tr.yard.Handle("Cards", func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "boom", 500) })
	got2 := tr.r.status.openAsks(ctx)
	tr.yard.Result("Cards", `[]`)
	got3 := tr.r.status.openAsks(ctx)
	if len(got1) != 1 || got1[0] != "Ship it?" || len(got2) != 1 || got2[0] != "Ship it?" || len(got3) != 0 {
		t.Fatalf("openAsks ok=%v err=%v empty=%v", got1, got2, got3)
	}

	tr.r.cards = nil
	tr.yard.Result("GetCrew", `{"model":"v1"}`)
	tr.r.status.debounce, tr.r.status.every = 5*time.Millisecond, 8*time.Millisecond
	var active, overlapped atomic.Int32
	var lastText atomic.Value
	tr.r.EnableStatusPin(func(_ context.Context, _ string, _ int64, text string) error {
		if active.Add(1) > 1 {
			overlapped.Add(1)
		}
		time.Sleep(10 * time.Millisecond)
		lastText.Store(text)
		active.Add(-1)
		return nil
	})
	done := make(chan struct{})
	go func() { defer close(done); tr.r.status.run(ctx) }()
	testutil.Wait(t, "v1", func() bool { return lastText.Load() == "v1" })
	tr.yard.Result("GetCrew", `{"model":"v2"}`)
	for range 5 {
		tr.r.status.Notify(0, true)
	}
	testutil.Wait(t, "v2", func() bool { return lastText.Load() == "v2" })
	cancel()
	<-done
	if overlapped.Load() != 0 {
		t.Fatalf("overlapped status pin edits: %d", overlapped.Load())
	}
}

// /v1/send with a nonexistent reply_to never pre-settles a future message,
// whereas /v1/react in the hook gap settles it on landing and marks ReadDone.
func TestAwarenessSendVsReactHookGap(t *testing.T) {
	tr, ctx := newTestRelay(t, false), t.Context()
	tr.r.EnableStatusPin(func(context.Context, string, int64, string) error { return nil })
	rt := Route{Conversation: "1", Crew: "c"}

	tr.r.TurnSent("1", 60)
	tr.r.aware.Landed(ctx, rt, 0, 60, 3, "hi")
	if _, snips := tr.r.aware.ThreadState(0); len(snips) != 1 {
		t.Fatalf("OnSend pre-settled future turn: %q", snips)
	}
	if row, ok, _ := tr.st.ReadStateOf(ctx, 60); !ok || row.State != store.ReadLanded {
		t.Fatalf("OnSend before Landed row = %+v %v", row, ok)
	}
	tr.r.aware.Landed(ctx, rt, 0, 61, 4, "next")
	tr.r.TurnSent("", 60)
	tr.r.TurnSent("", 62)
	if d, err := tr.r.reads.React(ctx, 70, "👌", "rk-70"); err != nil || d.Status != store.DeliverySent {
		t.Fatalf("React = %+v %v", d, err)
	}
	tr.r.aware.Landed(ctx, rt, 0, 70, 5, "early")
	if ts := tr.r.aware.threads[0]; ts == nil || len(ts.turns) != 1 || ts.turns[0].mid != 61 {
		t.Fatalf("turns = %+v, want only 61", ts)
	}
	if row, ok, _ := tr.st.ReadStateOf(ctx, 70); !ok || row.State != store.ReadDone {
		t.Fatalf("hook-gap react row = %+v %v, want ReadDone", row, ok)
	}
}

// One pin on the chat root however many topics are active; model/effort/ctx
// show only while a single crew is served.
func TestStatusPinSingleAggregate(t *testing.T) {
	for _, c := range []struct{ name, otherCrew, want string }{
		{"one crew", "c", "m · high · ctx 24% · pending (2)"},
		{"two crews", "other", "Working · pending (2)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			tr, ctx := newTestRelay(t, true), t.Context()
			tr.yard.Result("GetCrew", `{"model":"m","config":{"effort":"high"},"context_pct":24}`)
			if err := tr.st.RecordOnDemandTopic(ctx, 7, "ops", c.otherCrew, tr.now); err != nil {
				t.Fatal(err)
			}
			type shown struct {
				thread int64
				text   string
			}
			var pins []shown
			tr.r.EnableStatusPin(func(_ context.Context, slot string, th int64, text string) error {
				pins = append(pins, shown{th, slot + text})
				return nil
			})
			tr.r.aware.Landed(ctx, Route{Conversation: "1", Crew: "c"}, 0, 60, 10, "one")
			tr.r.aware.Landed(ctx, Route{Conversation: "1:7", Crew: c.otherCrew, Thread: 7}, 7, 61, 11, "two")
			tr.r.status.refresh(ctx, nil, true)
			if want := (shown{0, statusSlot + c.want}); len(pins) != 1 || pins[0] != want {
				t.Fatalf("pins %v, want %v", pins, want)
			}
		})
	}
}

// refreshAll retires legacy per-topic pins once, retrying after a failure.
func TestStatusPinSweepsLegacyOnce(t *testing.T) {
	tr, ctx := newTestRelay(t, false), t.Context()
	calls, fail := 0, true
	tr.r.EnableStatusPin(func(context.Context, string, int64, string) error { return nil },
		func(_ context.Context, slot string) error {
			calls++
			if fail {
				return errors.New("down")
			}
			return nil
		})
	tr.r.status.refreshAll(ctx)
	fail = false
	tr.r.status.refreshAll(ctx)
	tr.r.status.refreshAll(ctx)
	if calls != 2 {
		t.Fatalf("sweep ran %d times", calls)
	}
}

func TestRelayRunDrainsBackground(t *testing.T) {
	tr := newTestRelay(t, true)
	tr.r.checklists.wake, tr.r.checklists.debounce = make(chan struct{}, 1), time.Second
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- tr.r.Run(ctx) }()
	testutil.Wait(t, "polling", func() bool { return len(tr.tg.Called("getUpdates")) > 0 })
	tr.r.aware.Landed(ctx, Route{Conversation: "5:topic:9", Thread: 9, Crew: "c"}, 9, 1, 1, "hi")
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run: %v", err)
	} else if err := tr.st.Close(); err != nil {
		t.Fatal(err)
	}
}
