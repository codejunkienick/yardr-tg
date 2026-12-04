package relay

import (
	"context"
	"strings"
	"testing"
	"time"
	"yardr-tg/internal/config"
	"yardr-tg/internal/i18n"

	"yardr-tg/internal/store"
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
