package mini

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"yardr-tg/internal/cards"
)

type gateResurfacer struct {
	calls   atomic.Int32
	entered chan struct{}
	release chan struct{}
}

func (f *gateResurfacer) Resurface(context.Context, string) (cards.Published, error) {
	if f.calls.Add(1) == 1 {
		close(f.entered)
	}
	<-f.release
	return cards.Published{MessageID: 88}, nil
}
func TestMiniOpenAskCoalescesInflight(t *testing.T) {
	f := &gateResurfacer{entered: make(chan struct{}), release: make(chan struct{})}
	s := &Server{cards: f, now: time.Now}
	done := make(chan struct{}, 2)
	for range 2 {
		go func() {
			defer func() { done <- struct{}{} }()
			pub, err := s.resurfaceOpenAsk(t.Context(), "ask:yt-one:42")
			if err != nil || pub.MessageID != 88 {
				t.Errorf("tap pub=%+v err=%v", pub, err)
			}
		}()
	}
	<-f.entered
	time.Sleep(200 * time.Millisecond) // widen overlap; coalesced taps share one call
	close(f.release)
	<-done
	<-done
	if n := f.calls.Load(); n != 1 {
		t.Fatalf("Resurface called %d times, want 1", n)
	}
}
