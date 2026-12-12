package yard

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"mime"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"yardr-tg/internal/store"
)

// CursorStore keeps the stream's high-water seq; *store.Store is one.
type CursorStore interface {
	Cursor(ctx context.Context, name string) (int64, bool, error)
	AdvanceCursor(ctx context.Context, name string, value int64, now time.Time) (int64, error)
}

// Handler takes one event. It returns once it is done with it: the seq it
// was handed is then persisted as taken, for it, unless ctx ended by then.
type Handler func(ctx context.Context, e Event)

// AckHandler takes one event and reports whether its seq may be acknowledged.
// Returning false holds the stream cursor before e.Seq and retries e with
// bounded backoff in this subscriber without stalling other subscribers (up to
// Queue); acknowledging clears the hold and resumes in seq order.
type AckHandler func(ctx context.Context, e Event) bool

// StreamOptions configure a Stream.
type StreamOptions struct {
	// Cursor keeps the seq under store.CursorYardEventSeq.
	Cursor CursorStore
	// Queue is each subscriber's buffer of events not yet handled
	// (default 64): a subscriber that falls that far behind holds the
	// stream back rather than lose an event.
	Queue int
	// MinBackoff and MaxBackoff bound the wait before opening the stream
	// again (defaults 100ms and 30s).
	MinBackoff, MaxBackoff time.Duration
	Log                    *slog.Logger
	Now                    func() time.Time
}

// Stream is the bridge's one GET /events, fanned out to every subscriber.
// The cursor it keeps is the lowest seq every subscriber has handled, so an
// event is handled at least once across a restart: a subscriber dedupes a
// replay (the delivery ledger) rather than lose one.
type Stream struct {
	c    *Client
	opts StreamOptions

	mu         sync.Mutex
	subs       []*Subscription
	dispatched uint64 // the last seq handed to every subscriber
	persisted  uint64
	hasHold    bool
	hold       uint64 // lowest unacknowledged floor held by a failed subscriber
	runCtx     context.Context
	running    sync.WaitGroup
	ran        bool
	stopped    bool
	commitMu   sync.Mutex
}

// Subscription is one subscriber of a Stream.
type Subscription struct {
	s       *Stream
	name    string
	fn      AckHandler
	q       chan Event
	stop    chan struct{}
	once    sync.Once
	gate    sync.Mutex // orders Close against a call about to start
	closed  bool
	onClose []func()
	done    atomic.Uint64 // the last seq fn acknowledged
	held    atomic.Bool   // true once fn refused acknowledgement
}

// NewStream is the stream of c's yard.
func (c *Client) NewStream(opts StreamOptions) (*Stream, error) {
	if opts.Cursor == nil {
		return nil, errors.New("yard stream: no cursor store")
	}
	if opts.Queue <= 0 {
		opts.Queue = 64
	}
	if opts.MinBackoff <= 0 {
		opts.MinBackoff = 100 * time.Millisecond
	}
	if opts.MaxBackoff < opts.MinBackoff {
		opts.MaxBackoff = max(30*time.Second, opts.MinBackoff)
	}
	if opts.Log == nil {
		opts.Log = slog.New(slog.DiscardHandler)
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Stream{c: c, opts: opts}, nil
}

// Subscribe adds a subscriber, named for the log, that takes every event
// from the next one on, in seq order, on a goroutine of its own.
func (s *Stream) Subscribe(name string, fn Handler) *Subscription {
	return s.SubscribeAck(name, func(ctx context.Context, e Event) bool {
		fn(ctx, e)
		return true
	})
}

// SubscribeAck is Subscribe whose handler decides whether each event's seq may
// be acknowledged in the persisted cursor.
func (s *Stream) SubscribeAck(name string, fn AckHandler) *Subscription {
	sub := &Subscription{s: s, name: name, fn: fn, q: make(chan Event, s.opts.Queue), stop: make(chan struct{})}
	s.mu.Lock()
	defer s.mu.Unlock()
	sub.done.Store(s.dispatched)
	s.subs = append(s.subs, sub)
	if s.runCtx != nil && !s.stopped && s.runCtx.Err() == nil {
		s.start(sub)
	}
	return sub
}

// OnClose registers a cleanup function run when sub closes (or immediately if
// already closed).
func (sub *Subscription) OnClose(fn func()) {
	sub.gate.Lock()
	if sub.closed {
		sub.gate.Unlock()
		fn()
		return
	}
	sub.onClose = append(sub.onClose, fn)
	sub.gate.Unlock()
}

// Close removes the subscriber; no handler call starts after it returns.
func (sub *Subscription) Close() {
	sub.once.Do(func() {
		s := sub.s
		sub.gate.Lock()
		sub.closed = true
		close(sub.stop)
		cbs := sub.onClose
		sub.onClose = nil
		sub.gate.Unlock()
		s.mu.Lock()
		for i, x := range s.subs {
			if x == sub {
				s.subs = append(s.subs[:i:i], s.subs[i+1:]...)
				break
			}
		}
		if sub.held.Load() {
			done := sub.done.Load()
			if !s.hasHold || done < s.hold {
				s.hasHold, s.hold = true, done
			}
		}
		stopped := s.stopped
		s.mu.Unlock()
		for _, fn := range cbs {
			fn()
		}
		if !stopped {
			s.commit()
		}
	})
}

func (s *Stream) holdClosed(sub *Subscription) {
	done := sub.done.Load()
	s.mu.Lock()
	if !s.hasHold || done < s.hold {
		s.hasHold, s.hold = true, done
	}
	s.mu.Unlock()
}

// deliver hands e to sub, retrying with bounded backoff when fn refuses ack.
// Returns false when ctx or sub.stop ends delivery.
func (s *Stream) deliver(ctx context.Context, sub *Subscription, e Event) bool {
	backoff := s.opts.MinBackoff
	for {
		// select picks at random among ready cases: a closed
		// subscription with events queued must take none of them.
		sub.gate.Lock()
		select {
		case <-sub.stop:
			sub.gate.Unlock()
			return false
		default:
		}
		sub.gate.Unlock()
		ack := sub.fn(ctx, e)
		if ctx.Err() != nil {
			return false // fn may have given up on e: a restart gives it again
		}
		if ack {
			if sub.held.Swap(false) {
				s.opts.Log.Info("yard stream: subscriber hold cleared", "subscriber", sub.name, "seq", e.Seq)
			}
			sub.done.Store(e.Seq)
			s.commit()
			return true
		}
		if !sub.held.Swap(true) {
			s.opts.Log.Warn("yard stream: holding cursor for subscriber", "subscriber", sub.name, "seq", e.Seq)
		}
		select {
		case <-sub.stop:
			s.holdClosed(sub)
			return false
		default:
		}
		t := time.NewTimer(backoff)
		backoff = min(backoff*2, s.opts.MaxBackoff)
		select {
		case <-ctx.Done():
			t.Stop()
			return false
		case <-sub.stop:
			t.Stop()
			s.holdClosed(sub)
			return false
		case <-t.C:
		}
	}
}

// start runs sub's goroutine; s.mu is held.
func (s *Stream) start(sub *Subscription) {
	ctx := s.runCtx
	s.running.Add(1)
	go func() {
		defer s.running.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case <-sub.stop:
				return
			case e := <-sub.q:
				if !s.deliver(ctx, sub, e) {
					return
				}
			}
		}
	}()
}

// Run follows the stream until ctx ends, opening it again after it ends
// for any reason, and returns once every subscriber's goroutine has. With
// no cursor stored it starts at the yard's Head: the bridge relays what
// happens from its first start on, not the yard's whole log.
func (s *Stream) Run(ctx context.Context) error {
	s.mu.Lock()
	if s.ran {
		s.mu.Unlock()
		return errors.New("yard stream: already run")
	}
	s.ran = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.stopped = true
		s.runCtx = nil
		s.mu.Unlock()
		s.running.Wait()
	}()

	backoff := s.opts.MinBackoff
	wait := func() bool {
		t := time.NewTimer(backoff)
		defer t.Stop()
		backoff = min(backoff*2, s.opts.MaxBackoff)
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
			return true
		}
	}
	var after uint64
	for {
		var err error
		if after, err = s.begin(ctx); err == nil {
			break
		}
		s.opts.Log.Warn("yard stream: no starting seq", "err", err)
		if !wait() {
			return nil
		}
	}
	s.mu.Lock()
	if ctx.Err() != nil {
		s.mu.Unlock()
		return nil
	}
	s.dispatched, s.persisted, s.runCtx = after, after, ctx
	for _, sub := range s.subs {
		sub.done.Store(after)
		s.start(sub)
	}
	s.mu.Unlock()

	for {
		got, err := s.follow(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if got {
			backoff = s.opts.MinBackoff
		}
		s.opts.Log.Info("yard stream: ended, opening again", "after", s.last(), "wait", backoff, "err", err)
		if !wait() {
			return nil
		}
	}
}

// begin is the seq to follow from: the stored cursor, or Head stored.
func (s *Stream) begin(ctx context.Context) (uint64, error) {
	v, ok, err := s.opts.Cursor.Cursor(ctx, store.CursorYardEventSeq)
	if err != nil {
		return 0, fmt.Errorf("yard stream: reading the cursor: %w", err)
	}
	if ok {
		if v < 0 {
			return 0, fmt.Errorf("yard stream: stored cursor is negative")
		}
		return uint64(v), nil
	}
	head, err := s.c.Head(ctx)
	if err != nil {
		return 0, err
	}
	if head > math.MaxInt64 {
		return 0, fmt.Errorf("yard stream: head seq out of range")
	}
	if _, err := s.opts.Cursor.AdvanceCursor(ctx, store.CursorYardEventSeq, int64(head), s.opts.Now()); err != nil {
		return 0, fmt.Errorf("yard stream: storing the cursor: %w", err)
	}
	return head, nil
}

func (s *Stream) last() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dispatched
}

// follow reads one opening of the stream after the last seq dispatched,
// until it ends; got says whether it carried an event.
func (s *Stream) follow(ctx context.Context) (got bool, err error) {
	after := s.last()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://yard/events?after="+strconv.FormatUint(after, 10), nil)
	if err != nil {
		return false, err
	}
	s.c.header(req)
	resp, err := s.c.stream.Do(req)
	if err != nil {
		if errors.Is(err, ErrUnavailable) {
			return false, err
		}
		return false, fmt.Errorf("yard stream: %w", ErrAmbiguous)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusServiceUnavailable:
		return false, ErrReplacing
	case resp.StatusCode != http.StatusOK:
		return false, fmt.Errorf("yard stream: HTTP %d", resp.StatusCode)
	}
	if mt, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type")); err != nil || mt != "application/x-ndjson" {
		return false, errors.New("yard stream: reply is not application/x-ndjson")
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64<<10), MaxReply)
	for line := 1; sc.Scan(); line++ {
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}
		e, err := parseEvent(sc.Bytes())
		if err != nil {
			return got, fmt.Errorf("yard stream: line %d: %w", line, err)
		}
		if e.Seq <= after {
			continue // a replay of what was dispatched
		}
		if !s.dispatch(ctx, e) {
			return got, ctx.Err()
		}
		after, got = e.Seq, true
	}
	if err := sc.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			return got, fmt.Errorf("yard stream: an event line over %d bytes", MaxReply)
		}
		return got, fmt.Errorf("yard stream: %w", ErrAmbiguous)
	}
	return got, errors.New("yard stream: ended")
}

// dispatch hands e to every subscriber, waiting on one whose queue is
// full; false when ctx ended first.
func (s *Stream) dispatch(ctx context.Context, e Event) bool {
	s.mu.Lock()
	subs := append([]*Subscription(nil), s.subs...)
	s.mu.Unlock()
	for _, sub := range subs {
		select {
		case sub.q <- e:
		case <-sub.stop:
		case <-ctx.Done():
			return false
		}
	}
	s.mu.Lock()
	s.dispatched = e.Seq
	s.mu.Unlock()
	s.commit()
	return true
}

// commit stores the lowest seq every subscriber has handled, when it rose.
func (s *Stream) commit() {
	s.commitMu.Lock()
	defer s.commitMu.Unlock()
	s.mu.Lock()
	low := s.dispatched
	if s.hasHold {
		low = min(low, s.hold)
	}
	for _, sub := range s.subs {
		low = min(low, sub.done.Load())
	}
	if low <= s.persisted || low > math.MaxInt64 {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	// The write outlives a cancelled run: what was handled stays handled.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := s.opts.Cursor.AdvanceCursor(ctx, store.CursorYardEventSeq, int64(low), s.opts.Now()); err != nil {
		s.opts.Log.Warn("yard stream: storing the cursor", "seq", low, "err", err)
		return
	}
	s.mu.Lock()
	s.persisted = max(s.persisted, low)
	s.mu.Unlock()
}

// parseEvent reads one event line, naming the field it refuses.
func parseEvent(line []byte) (Event, error) {
	var w eventWire
	if err := json.Unmarshal(line, &w); err != nil {
		return Event{}, fmt.Errorf("event is no JSON object (%s)", jsonWhere(err))
	}
	switch {
	case w.Seq == nil || *w.Seq == 0:
		return Event{}, errors.New("event has no seq")
	case w.Kind == "":
		return Event{}, errors.New("event has no kind")
	case w.Actor == "":
		return Event{}, errors.New("event has no actor")
	}
	at, err := time.Parse(time.RFC3339Nano, w.At)
	if err != nil {
		return Event{}, errors.New("event at is no RFC 3339 time")
	}
	e := Event{Seq: *w.Seq, Kind: w.Kind, Actor: w.Actor, At: at}
	if w.Bead != nil {
		if *w.Bead == "" {
			return Event{}, errors.New("event bead is empty")
		}
		e.Bead = *w.Bead
	}
	if d := bytes.TrimSpace(w.Data); len(d) > 0 && !bytes.Equal(d, []byte("null")) {
		if d[0] != '{' {
			return Event{}, errors.New("event data is no object")
		}
		e.Data = d
	}
	return e, nil
}
