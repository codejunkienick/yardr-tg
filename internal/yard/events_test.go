package yard_test

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"yardr-tg/internal/store"
	"yardr-tg/internal/testutil"
	. "yardr-tg/internal/yard"
)

// ev is an event line as the yard sends it, with a field no yardr has today.
func ev(seq int) string {
	return fmt.Sprintf(`{"seq":%d,"id":"%d","kind":"mail","actor":"yardmaster","at":"2026-12-02T10:00:00Z","bead":"yd-1","data":{"to":"nick"},"zz_future":[1]}`, seq, seq)
}

// serve writes lines as an NDJSON stream; hold keeps it open after.
func serve(w http.ResponseWriter, r *http.Request, hold bool, lines ...string) {
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(http.StatusOK)
	for _, l := range lines {
		fmt.Fprintln(w, l)
		w.(http.Flusher).Flush()
	}
	if hold {
		<-r.Context().Done()
	}
}

func cursorOf(t *testing.T, st *store.Store) int64 {
	t.Helper()
	v, ok, err := st.Cursor(context.Background(), store.CursorYardEventSeq)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		return -1
	}
	return v
}

func setCursor(t *testing.T, st *store.Store, v int64) {
	t.Helper()
	if _, err := st.AdvanceCursor(context.Background(), store.CursorYardEventSeq, v, time.Now()); err != nil {
		t.Fatal(err)
	}
}

type recorder struct {
	mu   sync.Mutex
	seqs []uint64
	last Event
}

func (r *recorder) take(_ context.Context, e Event) {
	r.mu.Lock()
	r.seqs, r.last = append(r.seqs, e.Seq), e
	r.mu.Unlock()
}

func (r *recorder) got() []uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]uint64(nil), r.seqs...)
}

func seqs(from, to int) (out []uint64) {
	for i := from; i <= to; i++ {
		out = append(out, uint64(i))
	}
	return out
}

func runStream(t *testing.T, s *Stream) func() {
	t.Helper()
	cx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(cx) }()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("Run did not return")
			}
		})
	}
	t.Cleanup(stop)
	return stop
}

func newStream(t *testing.T, y *testutil.Yard, st *store.Store, queue int) *Stream {
	t.Helper()
	s, err := y.Client(t, "nick").NewStream(StreamOptions{Cursor: st, Queue: queue, MinBackoff: 5 * time.Millisecond, MaxBackoff: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// With no cursor stored the stream starts at Head: the yard's history is
// not relayed again.
func TestStreamStartsAtHead(t *testing.T) {
	y, st := testutil.NewYard(t), testutil.OpenStore(t)
	y.Result("Head", "10")
	y.EventsFunc = func(w http.ResponseWriter, r *http.Request, after string) {
		serve(w, r, true, ev(9), ev(10), ev(11))
	}
	s := newStream(t, y, st, 0)
	var rec recorder
	s.Subscribe("relay", rec.take)
	runStream(t, s)
	testutil.Wait(t, "event 11", func() bool { return len(rec.got()) == 1 })
	if got := rec.got(); !slices.Equal(got, []uint64{11}) {
		t.Fatalf("took %v, want [11]", got)
	}
	if o := y.OpenedAfter(); o[0] != "10" {
		t.Fatalf("opened after %v", o)
	}
	testutil.Wait(t, "cursor 11", func() bool { return cursorOf(t, st) == 11 })
	rec.mu.Lock()
	e := rec.last
	rec.mu.Unlock()
	if e.Kind != "mail" || e.Actor != "yardmaster" || e.Bead != "yd-1" || string(e.Data) != `{"to":"nick"}` ||
		!e.At.Equal(time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("event %+v", e)
	}
}

// Every subscriber takes every event once, in order, across the stream
// ending; it is opened again after the last seq, and the cursor kept.
func TestStreamFanOutReconnectAndCursor(t *testing.T) {
	y, st := testutil.NewYard(t), testutil.OpenStore(t)
	setCursor(t, st, 0)
	var mu sync.Mutex
	opens := 0
	y.EventsFunc = func(w http.ResponseWriter, r *http.Request, after string) {
		mu.Lock()
		opens++
		n := opens
		mu.Unlock()
		switch n {
		case 1:
			serve(w, r, false, ev(1), ev(2), ev(3)) // the daemon restarts
		case 2:
			http.Error(w, `{"error":{"code":"replacing"}}`, http.StatusServiceUnavailable)
		default:
			a, _ := strconv.Atoi(after)
			var lines []string
			for i := 1; i <= 5; i++ { // the yard replays from after
				if i > a {
					lines = append(lines, ev(i))
				}
			}
			serve(w, r, true, lines...)
		}
	}
	s := newStream(t, y, st, 0)
	var a, b, c recorder
	s.Subscribe("relay", a.take)
	s.Subscribe("cards", b.take)
	s.Subscribe("hubs", c.take)
	stop := runStream(t, s)
	for _, r := range []*recorder{&a, &b, &c} {
		testutil.Wait(t, "five events", func() bool { return len(r.got()) == 5 })
		if !slices.Equal(r.got(), seqs(1, 5)) {
			t.Fatalf("took %v", r.got())
		}
	}
	if o := y.OpenedAfter(); len(o) < 3 || o[0] != "0" || o[1] != "3" || o[2] != "3" {
		t.Fatalf("opened after %v, want 0, 3, 3", o)
	}
	testutil.Wait(t, "cursor 5", func() bool { return cursorOf(t, st) == 5 })
	stop()

	// A new run, as after a restart of the bridge, follows from the cursor.
	s2 := newStream(t, y, st, 0)
	var d recorder
	s2.Subscribe("relay", d.take)
	runStream(t, s2)
	testutil.Wait(t, "reopen", func() bool { return len(y.OpenedAfter()) >= 4 })
	if o := y.OpenedAfter(); o[3] != "5" {
		t.Fatalf("restart opened after %v, want 5", o[3])
	}
}

// A subscriber stuck on an event does not hold another back, and the
// cursor stays below what it has not finished: a restart gives it again.
func TestStreamSlowSubscriberHoldsCursorNotOthers(t *testing.T) {
	y, st := testutil.NewYard(t), testutil.OpenStore(t)
	setCursor(t, st, 0)
	y.EventsFunc = func(w http.ResponseWriter, r *http.Request, after string) {
		serve(w, r, true, ev(1), ev(2), ev(3), ev(4))
	}
	s := newStream(t, y, st, 0)
	gate := make(chan struct{})
	var slow, fast recorder
	s.Subscribe("cards", func(cx context.Context, e Event) {
		if e.Seq == 2 {
			select {
			case <-gate:
			case <-cx.Done():
				return
			}
		}
		slow.take(cx, e)
	})
	s.Subscribe("relay", fast.take)
	runStream(t, s)
	testutil.Wait(t, "fast took four", func() bool { return len(fast.got()) == 4 })
	testutil.Wait(t, "cursor 1", func() bool { return cursorOf(t, st) == 1 })
	time.Sleep(30 * time.Millisecond)
	if v := cursorOf(t, st); v != 1 {
		t.Fatalf("cursor %d passed an event a subscriber has not finished", v)
	}
	close(gate)
	testutil.Wait(t, "cursor 4", func() bool { return cursorOf(t, st) == 4 })
	if !slices.Equal(slow.got(), seqs(1, 4)) {
		t.Fatalf("slow took %v", slow.got())
	}
}

// A handler that gives up on an event as the run is cancelled leaves the
// cursor before it: the next run gives it again.
func TestStreamCancelledHandlerKeepsEventForRestart(t *testing.T) {
	y, st := testutil.NewYard(t), testutil.OpenStore(t)
	setCursor(t, st, 0)
	y.EventsFunc = func(w http.ResponseWriter, r *http.Request, after string) {
		a, _ := strconv.Atoi(after)
		var lines []string
		for i := a + 1; i <= 2; i++ {
			lines = append(lines, ev(i))
		}
		serve(w, r, true, lines...)
	}
	s := newStream(t, y, st, 0)
	var rec recorder
	blocked := make(chan struct{})
	s.Subscribe("relay", func(cx context.Context, e Event) {
		if e.Seq == 2 {
			close(blocked)
			<-cx.Done() // shutdown: delivery abandoned
			return
		}
		rec.take(cx, e)
	})
	stop := runStream(t, s)
	<-blocked
	testutil.Wait(t, "cursor 1", func() bool { return cursorOf(t, st) == 1 })
	stop()
	if v := cursorOf(t, st); v != 1 {
		t.Fatalf("cursor %d passed the event a cancelled handler gave up on", v)
	}

	s2 := newStream(t, y, st, 0)
	var again recorder
	s2.Subscribe("relay", again.take)
	runStream(t, s2)
	testutil.Wait(t, "event 2 again", func() bool { return len(again.got()) == 1 })
	if got := again.got(); !slices.Equal(got, []uint64{2}) {
		t.Fatalf("restart took %v, want [2]", got)
	}
}

// A full queue holds the stream back: nothing is dropped.
func TestStreamFullQueueLosesNothing(t *testing.T) {
	y, st := testutil.NewYard(t), testutil.OpenStore(t)
	setCursor(t, st, 0)
	var lines []string
	for i := 1; i <= 40; i++ {
		lines = append(lines, ev(i))
	}
	y.EventsFunc = func(w http.ResponseWriter, r *http.Request, after string) { serve(w, r, true, lines...) }
	s := newStream(t, y, st, 1)
	var slow, fast recorder
	s.Subscribe("slow", func(cx context.Context, e Event) { time.Sleep(time.Millisecond); slow.take(cx, e) })
	s.Subscribe("fast", fast.take)
	runStream(t, s)
	testutil.Wait(t, "forty", func() bool { return len(slow.got()) == 40 && len(fast.got()) == 40 })
	if !slices.Equal(slow.got(), seqs(1, 40)) || !slices.Equal(fast.got(), seqs(1, 40)) {
		t.Fatalf("slow %v fast %v", slow.got(), fast.got())
	}
	testutil.Wait(t, "cursor 40", func() bool { return cursorOf(t, st) == 40 })
}

// A line the stream cannot read ends that opening; the next opens after
// the last good event, and no good event is lost.
func TestStreamBadLineReopensAfterLastGood(t *testing.T) {
	y, st := testutil.NewYard(t), testutil.OpenStore(t)
	setCursor(t, st, 0)
	y.EventsFunc = func(w http.ResponseWriter, r *http.Request, after string) {
		if after == "0" {
			serve(w, r, false, ev(1), `{"seq":2,"kind":"","actor":"x","at":"2026-12-02T10:00:00Z"}`, ev(3))
			return
		}
		serve(w, r, true, ev(2), ev(3))
	}
	s := newStream(t, y, st, 0)
	var rec recorder
	s.Subscribe("relay", rec.take)
	runStream(t, s)
	testutil.Wait(t, "three", func() bool { return len(rec.got()) == 3 })
	if !slices.Equal(rec.got(), seqs(1, 3)) {
		t.Fatalf("took %v", rec.got())
	}
	if o := y.OpenedAfter(); o[1] != "1" {
		t.Fatalf("reopened after %v, want 1", o)
	}
}

// A reply that is not NDJSON is not read as events.
func TestStreamRefusesOtherContentType(t *testing.T) {
	y, st := testutil.NewYard(t), testutil.OpenStore(t)
	setCursor(t, st, 0)
	var first sync.Once
	y.EventsFunc = func(w http.ResponseWriter, r *http.Request, after string) {
		sent := false
		first.Do(func() {
			sent = true
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprintln(w, ev(1))
		})
		if !sent {
			serve(w, r, true, ev(2))
		}
	}
	s := newStream(t, y, st, 0)
	var rec recorder
	s.Subscribe("relay", rec.take)
	runStream(t, s)
	testutil.Wait(t, "event 2", func() bool { return len(rec.got()) == 1 })
	if !slices.Equal(rec.got(), []uint64{2}) {
		t.Fatalf("took %v", rec.got())
	}
}

// A closed subscriber takes nothing more and holds the cursor no longer.
func TestStreamCloseSubscription(t *testing.T) {
	y, st := testutil.NewYard(t), testutil.OpenStore(t)
	setCursor(t, st, 0)
	feed := make(chan string, 10)
	y.EventsFunc = func(w http.ResponseWriter, r *http.Request, after string) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		for {
			select {
			case l := <-feed:
				fmt.Fprintln(w, l)
				w.(http.Flusher).Flush()
			case <-r.Context().Done():
				return
			}
		}
	}
	s := newStream(t, y, st, 0)
	var kept, gone recorder
	block := make(chan struct{})
	var subs []*Subscription
	for range 8 { // closed with an event queued, each had an even chance to take it
		subs = append(subs, s.Subscribe("gone", func(cx context.Context, e Event) {
			gone.take(cx, e)
			if e.Seq == 2 {
				select {
				case <-block:
				case <-cx.Done():
				}
			}
		}))
	}
	s.Subscribe("kept", kept.take) // last: events enqueue in subscription order
	runStream(t, s)
	feed <- ev(1)
	feed <- ev(2)
	testutil.Wait(t, "all took 2", func() bool { return len(kept.got()) == 2 && len(gone.got()) == 16 })
	if v := cursorOf(t, st); v != 1 {
		t.Fatalf("cursor %d while a subscriber is on 2", v)
	}
	feed <- ev(3)
	testutil.Wait(t, "3 reached every queue", func() bool { return len(kept.got()) == 3 })
	for _, sub := range subs {
		sub.Close()
	}
	testutil.Wait(t, "cursor 3", func() bool { return cursorOf(t, st) == 3 })
	close(block)
	time.Sleep(20 * time.Millisecond) // let the released handlers loop
	if len(gone.got()) != 16 {
		t.Fatalf("closed subscribers took %v", gone.got())
	}
}

func TestStreamLateSubscribeDuringShutdown(t *testing.T) {
	y, st := testutil.NewYard(t), testutil.OpenStore(t)
	setCursor(t, st, 0)
	y.EventsFunc = func(w http.ResponseWriter, r *http.Request, _ string) { serve(w, r, true, ev(1)) }
	s := newStream(t, y, st, 8)
	stop := runStream(t, s)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { s.Subscribe("late", func(context.Context, Event) {}) })
	}
	stop()
	wg.Wait()
	s.Subscribe("after", func(context.Context, Event) {})
}

func TestStreamHoldAckDoesNotStallSiblings(t *testing.T) {
	y, st := testutil.NewYard(t), testutil.OpenStore(t)
	setCursor(t, st, 0)
	y.EventsFunc = func(w http.ResponseWriter, r *http.Request, after string) {
		a, _ := strconv.Atoi(after)
		lines := make([]string, 0, 4-a)
		for i := a + 1; i <= 4; i++ {
			lines = append(lines, ev(i))
		}
		serve(w, r, true, lines...)
	}
	s := newStream(t, y, st, 0)
	var fast, held, replay recorder
	sub := s.SubscribeAck("hold", func(cx context.Context, e Event) bool { held.take(cx, e); return e.Seq != 2 })
	s.Subscribe("fast", fast.take)
	stop := runStream(t, s)
	testutil.Wait(t, "both saw 4", func() bool { return len(fast.got()) == 4 && len(held.got()) > 2 && held.got()[2] == 2 })
	testutil.Wait(t, "cursor 1", func() bool { return cursorOf(t, st) == 1 })
	sub.Close()
	stop()
	if v := cursorOf(t, st); v != 1 {
		t.Fatalf("cursor %d advanced past held seq 2", v)
	}
	s2 := newStream(t, y, st, 0)
	s2.Subscribe("replay", replay.take)
	runStream(t, s2)
	testutil.Wait(t, "replayed from 2", func() bool { return slices.Equal(replay.got(), []uint64{2, 3, 4}) })
	st2, fails, healed := testutil.OpenStore(t), atomic.Int32{}, recorder{}
	setCursor(t, st2, 0)
	s3 := newStream(t, y, st2, 0)
	s3.SubscribeAck("heal", func(cx context.Context, e Event) bool { healed.take(cx, e); return e.Seq != 2 || fails.Add(1) > 2 })
	runStream(t, s3)
	testutil.Wait(t, "healed", func() bool { return cursorOf(t, st2) == 4 && slices.Equal(healed.got(), []uint64{1, 2, 2, 2, 3, 4}) })
}
