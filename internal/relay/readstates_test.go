package relay

import (
	"context"
	"strings"
	"testing"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/i18n"
	"yardr-tg/internal/store"
	"yardr-tg/internal/testutil"
	"yardr-tg/internal/yard"
)

// A step that moved a message on after offer listed it stops the offer.
func TestSendOfferRereadsStateUnderLock(t *testing.T) {
	ctx, now := t.Context(), time.Now()
	st, _ := store.Open(ctx, t.TempDir()+"/s.db")
	defer st.Close()
	listed := store.ReadState{MessageID: 60, ConversationID: "1", Crew: "c", State: store.ReadLanded}
	st.Land(ctx, listed, now)
	st.AdvanceReadState(ctx, 60, store.ReadRead, now)
	(&ReadStates{r: &Relay{st: st}}).sendOffer(ctx, listed, now)
	if _, ok, _ := st.Delivery(ctx, "readstate:offer:60"); ok {
		t.Fatal("stale offer reserved")
	}
}

// Line 1 stays within the topbar's 55 runes, shows no zero counters, and
// lines 2+ exist only with open asks.
func TestStatusPinRender(t *testing.T) {
	cat, _ := i18n.For("en")
	sp := &StatusPin{cat: cat}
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
		got := sp.render(c.label, 0, c.snips, c.asks)
		first, _, _ := strings.Cut(got, "\n")
		if n := len([]rune(first)); n > statusLineMax || (c.want != "" && got != c.want) || strings.Contains(got, "0 ask") {
			t.Fatalf("render %q (%d runes), want %q", got, n, c.want)
		}
	}
	if got := sp.render("neon", 0, many, nil); !strings.Contains(got, "+") || !strings.HasPrefix(got, "On (4): ") {
		t.Fatalf("overflow %q", got)
	}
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

// Restore preserves the text and original arrival time of open flights.
func TestStatusPinRestore(t *testing.T) {
	ctx, old := t.Context(), time.Now().Add(-2*time.Hour)
	st, _ := store.Open(ctx, t.TempDir()+"/s.db")
	defer st.Close()
	st.LogMessage(ctx, store.Message{ConversationID: "1", Direction: store.DirectionIn, MessageID: "60", Text: "still working on it", At: old})
	st.Land(ctx, store.ReadState{MessageID: 60, ConversationID: "1", ThreadID: 7, Seq: 3, Crew: "c"}, old)
	st.Land(ctx, store.ReadState{MessageID: 61, ConversationID: "1", ThreadID: 7, Seq: 4, Crew: "c"}, old)
	st.AdvanceReadState(ctx, 61, store.ReadDone, old)
	sp := &StatusPin{r: &Relay{st: st}, flights: map[int64][]flight{}}
	sp.restore(ctx)
	if got := sp.live(7); len(got) != 1 || got[0] != `"still working on…"` {
		t.Fatalf("restored %q", got)
	}
	if f, _ := sp.oldest(7); f.landedAt.UnixMilli() != old.UnixMilli() {
		t.Fatalf("restored arrival %v, want %v", f.landedAt, old)
	}
}

// Without [reactions] tracking or an event stream the status pin still keeps its messages in
// the store, and a send replying to one settles it there: a restart brings
// back the unanswered message only.
func TestStatusPinRestartUntracked(t *testing.T) {
	ctx := t.Context()
	st, _ := store.Open(ctx, t.TempDir()+"/s.db")
	defer st.Close()
	r := &Relay{st: st, cfg: &config.Config{}, now: time.Now}
	r.status = &StatusPin{r: r, flights: map[int64][]flight{}, pin: func(context.Context, string, int64, string) error { return nil }}
	r.reads = &ReadStates{r: r} // hook-only: no event stream
	rt := Route{Conversation: "1", Crew: "c"}
	r.reads.accepted(ctx, 60, rt, 0, 3)
	r.reads.accepted(ctx, 61, rt, 0, 4)
	r.status.answered("1", 60)
	fresh := &StatusPin{r: r, flights: map[int64][]flight{}}
	fresh.restore(ctx)
	if fs := fresh.flights[0]; len(fs) != 1 || fs[0].mid != 61 {
		t.Fatalf("restored %+v", fs)
	}
}

func TestStatusPinResumesRefresh(t *testing.T) {
	for _, reason := range []string{"expiry", "crew idle"} {
		t.Run(reason, func(t *testing.T) {
			ctx, now := t.Context(), time.Now()
			st, err := store.Open(ctx, t.TempDir()+"/s.db")
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			y := testutil.NewYard(t)
			y.Result("Cards", `[]`)
			y.Result("GetCrew", `{"model":"test-model"}`)
			r := &Relay{st: st, cfg: &config.Config{Crew: "c"}, now: func() time.Time { return now }}
			r.topics = NewTopics(r.cfg, nil, st, nil)
			r.drafts = &drafts{r: r}
			r.reads = &ReadStates{r: r, working: map[string]bool{}}
			sp := &StatusPin{r: r, yard: y.Client(t, "nick"), cat: i18n.MustFor("en"),
				flights: map[int64][]flight{}, last: map[int64]string{}, pending: map[int64]bool{}, debounce: time.Hour}
			r.status = sp
			sp.landed(Route{Crew: "c"}, 0, 60, 10, "pending")
			sp.landed(Route{Crew: "other"}, 0, 61, 11, "pending")
			sp.landed(Route{Crew: "c"}, 0, 62, 13, "pending")
			if reason == "expiry" {
				now = now.Add(typingMax)
			}
			sp.landed(Route{Crew: "other"}, 0, 63, 14, "fresh")
			var pinned string
			sp.pin = func(_ context.Context, _ string, _ int64, text string) error {
				pinned = text
				return nil
			}
			if reason == "crew idle" {
				r.reads.handle(ctx, yard.Event{Seq: 12, Kind: "crew_status", Data: []byte(`{"crew":"c","status":"idle"}`)})
				if f, ok := sp.oldest(0); !ok || f.mid != 61 {
					t.Fatalf("oldest flight after idle = %+v, want message 61", f)
				}
				sp.answered("", 61)
				if f, ok := sp.oldest(0); !ok || f.mid != 62 {
					t.Fatalf("oldest flight after answer = %+v, want message 62", f)
				}
				r.reads.handle(ctx, yard.Event{Seq: 15, Kind: "crew_status", Data: []byte(`{"crew":"c","status":"idle"}`)})
			}
			sp.refreshAll(ctx)
			if f, ok := sp.oldest(0); !ok || f.mid != 63 || pinned != "" {
				t.Fatalf("oldest flight = %+v, pin = %q, want only fresh message 63 blocking refresh", f, pinned)
			}
			sp.answered("", 63)
			sp.refreshAll(ctx)
			if pinned != "test-model" {
				t.Fatalf("pin = %q, want test-model", pinned)
			}
		})
	}
}

// An answer with no conversation (a reaction by explicit id, past the
// message log's trim) settles mid's flight only; the queued turn stays.
func TestAnsweredUnknownConvSettlesFlight(t *testing.T) {
	ctx := t.Context()
	st, _ := store.Open(ctx, t.TempDir()+"/s.db")
	defer st.Close()
	r := &Relay{st: st, cfg: &config.Config{}, now: time.Now}
	r.status = &StatusPin{r: r, flights: map[int64][]flight{}, pending: map[int64]bool{}, debounce: time.Hour,
		pin: func(context.Context, string, int64, string) error { return nil }}
	r.reads = &ReadStates{r: r}
	r.status.landed(Route{Conversation: "1", Crew: "c"}, 0, 60, 1, "old")
	r.status.landed(Route{Conversation: "1", Crew: "c"}, 0, 61, 2, "new")
	r.status.answered("", 60)
	if fs := r.status.flights[0]; len(fs) != 1 || fs[0].mid != 61 {
		t.Fatalf("flights %+v", fs)
	}
	r.status.answered("", 62) // unknown: the queued turn stays
	if fs := r.status.flights[0]; len(fs) != 1 || fs[0].mid != 61 {
		t.Fatalf("flights %+v", fs)
	}
}

// An answer arriving before its flight lands (a reaction in the hook gap)
// settles the landing: no flight starts, the read row ends done, and the
// spent answer lets later messages land normally.
func TestAnsweredBeforeLanded(t *testing.T) {
	ctx := t.Context()
	st, _ := store.Open(ctx, t.TempDir()+"/s.db")
	defer st.Close()
	r := &Relay{st: st, cfg: &config.Config{}, now: time.Now}
	r.status = &StatusPin{r: r, flights: map[int64][]flight{}, pending: map[int64]bool{}, debounce: time.Hour,
		pin: func(context.Context, string, int64, string) error { return nil }}
	r.reads = &ReadStates{r: r}
	rt := Route{Conversation: "1", Crew: "c"}
	r.status.answered("1", 60)
	r.reads.accepted(ctx, 60, rt, 0, 3)
	r.status.landed(rt, 0, 60, 3, "hi")
	if fs := r.status.flights[0]; len(fs) != 0 {
		t.Fatalf("answered flight landed: %+v", fs)
	}
	if row, ok, _ := st.ReadStateOf(ctx, 60); !ok || row.State != store.ReadDone {
		t.Fatalf("read row %+v %v", row, ok)
	}
	r.status.landed(rt, 0, 61, 4, "next")
	if fs := r.status.flights[0]; len(fs) != 1 || fs[0].mid != 61 {
		t.Fatalf("flights %+v", fs)
	}
}
