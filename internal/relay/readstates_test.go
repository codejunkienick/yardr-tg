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

// Messages the store still has open stay in flight across a restart, with
// their text, however old; answered ones do not return.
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
