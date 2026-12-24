package relay

import (
	"context"
	"slices"
	"strconv"
	"sync"
	"time"

	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

const (
	typingEvery   = 4 * time.Second  // Telegram shows typing for about 5 s
	typingMax     = 15 * time.Minute // a typing window or idle yard turn never outlasts this
	earlyReactCap = 1024
)

type turn struct {
	seq, mid            int64
	conv, crew, snippet string
	landedAt            time.Time
	delivered           bool // shown to the crew; no longer queued
}

// Inbox events can outrun the hook response. Keep both watermarks so a
// late turn can distinguish work still in progress from a finished turn.
type crewState struct {
	working        bool
	stoppedAt      int64
	ackedThrough   int64 // explicit inbox_read, never inbox_shown
	settledThrough int64 // acknowledged while idle or before the last idle
}

type threadState struct {
	conv, crew              string
	turns                   []turn
	typingOpen, typingUntil time.Time
	draftID                 int64
	draftCancel             context.CancelFunc
	draftPoke               chan struct{} // wakes the draft stream on a working/idle flip
}

// Awareness is the single runtime owner of live per-thread turns, typing
// windows, crew working status, early reactions, and live draft streams.
// mu is a strict leaf lock: it never acquires another lock or performs I/O.
type Awareness struct {
	r           *Relay
	yard        *yard.Client
	typingEvery time.Duration
	draftEvery  time.Duration
	wake        chan struct{}

	mu          sync.Mutex
	ctx         context.Context
	bg          *sync.WaitGroup
	restored    bool
	threads     map[int64]*threadState
	crews       map[string]crewState
	earlyReact  map[int64]struct{}
	lastDraftID int64
}

func newAwareness(r *Relay, y *yard.Client) *Awareness {
	return &Awareness{
		r: r, yard: y, typingEvery: typingEvery, draftEvery: draftEvery,
		wake: make(chan struct{}, 1), threads: map[int64]*threadState{},
		crews: map[string]crewState{}, earlyReact: map[int64]struct{}{},
	}
}

// Start binds the run context and WaitGroup, and restores persisted open turns once.
func (a *Awareness) Start(ctx context.Context, bg *sync.WaitGroup) {
	a.mu.Lock()
	a.ctx = ctx
	a.bg = bg
	a.mu.Unlock()
	a.Restore(ctx)
}

// Stop clears the run context so no new draft streams start during shutdown.
func (a *Awareness) Stop() {
	a.mu.Lock()
	a.ctx = nil
	a.bg = nil
	a.mu.Unlock()
}

// Restore loads persisted open read states into live turn state once,
// deduplicating against turns that already landed before Restore ran.
func (a *Awareness) Restore(ctx context.Context) {
	if a.r.st == nil {
		return
	}
	a.r.reads.mu.Lock()
	defer a.r.reads.mu.Unlock()
	a.mu.Lock()
	done := a.restored
	a.mu.Unlock()
	if done {
		return
	}
	rows, err := a.r.st.OpenReadStates(ctx)
	if err != nil {
		return
	}
	texts := map[string]map[string]string{}
	restored := map[int64][]turn{}
	for _, row := range rows {
		if _, ok := texts[row.ConversationID]; !ok {
			texts[row.ConversationID] = map[string]string{}
			if ms, err := a.r.st.ReadMessages(ctx, row.ConversationID, 200); err == nil {
				for _, m := range ms {
					texts[row.ConversationID][m.MessageID] = m.Text
				}
			}
		}
		snip := `"…"`
		if t, ok := texts[row.ConversationID][strconv.FormatInt(row.MessageID, 10)]; ok {
			snip = snippet(t)
		}
		restored[row.ThreadID] = append(restored[row.ThreadID], turn{
			seq: row.Seq, mid: row.MessageID, conv: row.ConversationID,
			crew: row.Crew, snippet: snip, landedAt: row.LandedAt,
			delivered: row.State != store.ReadLanded,
		})
	}
	a.mu.Lock()
	if a.restored {
		a.mu.Unlock()
		return
	}
	a.restored = true
	var settled []turn
	for th, turns := range restored {
		var add []turn
		ts := a.threads[th]
		for _, t := range turns {
			if _, early := a.earlyReact[t.mid]; early {
				delete(a.earlyReact, t.mid)
				continue
			}
			if t.seq < a.crews[t.crew].stoppedAt {
				continue
			}
			if t.seq > 0 && t.seq <= a.crews[t.crew].settledThrough {
				settled = append(settled, t)
				continue
			}
			if ts == nil || !slices.ContainsFunc(ts.turns, func(x turn) bool { return x.mid == t.mid }) {
				add = append(add, t)
			}
		}
		if len(add) > 0 {
			ts = a.threadLocked(th, add[0].conv, add[0].crew)
			ts.turns = append(add, ts.turns...)
		}
	}
	a.mu.Unlock()
	// reads.mu is still held: settle rows a startup replay already
	// acknowledged while the threads were empty.
	for _, t := range settled {
		a.r.reads.settleDoneLocked(t.conv, t.mid)
	}
}

// Landed persists an accepted inbound message and activates its turn, typing
// window, draft stream, and pin notification unless an early reaction settled
// it in the hook gap or its stored row is already ReadDone.
func (a *Awareness) Landed(ctx context.Context, rt Route, thread, mid int64, seq uint64, text string) {
	a.r.reads.mu.Lock()
	alreadyDone := a.r.reads.landLocked(ctx, store.ReadState{
		MessageID: mid, ConversationID: rt.Conversation, ThreadID: thread, Seq: int64(seq), Crew: rt.Crew,
	})
	now := a.r.now()
	var typing time.Duration
	if a.r.cfg.Typing != nil {
		typing = time.Duration(a.r.cfg.Typing.Seconds) * time.Second
	}
	settleAfter := false
	a.mu.Lock()
	// The stream can report a stop or a silent acknowledgement before the hook returns.
	crew := a.crews[rt.Crew]
	stale := int64(seq) < crew.stoppedAt
	if _, ok := a.earlyReact[mid]; ok || (seq > 0 && int64(seq) <= crew.settledThrough) {
		delete(a.earlyReact, mid)
		settleAfter = !alreadyDone
	} else if !alreadyDone && !stale {
		ts := a.threadLocked(thread, rt.Conversation, rt.Crew)
		if !slices.ContainsFunc(ts.turns, func(t turn) bool { return t.mid == mid }) {
			ts.turns = append(ts.turns, turn{
				seq: int64(seq), mid: mid, conv: rt.Conversation,
				crew: rt.Crew, snippet: snippet(text), landedAt: now,
				delivered: seq > 0 && int64(seq) <= crew.ackedThrough,
			})
		}
		if typing > 0 {
			if ts.typingOpen.IsZero() || ts.conv != rt.Conversation {
				ts.conv, ts.typingOpen = rt.Conversation, now
			}
			ts.crew, ts.typingUntil = rt.Crew, now.Add(typing)
		}
		a.syncDraftLocked(thread, false)
	}
	a.mu.Unlock()
	if settleAfter {
		a.r.reads.settleDoneLocked(rt.Conversation, mid)
	}
	a.r.reads.mu.Unlock()
	if alreadyDone || settleAfter || stale {
		return
	}
	if typing > 0 {
		a.kickTyping()
	}
	a.r.status.Notify(thread, true)
}

// OnSend settles turns answered by an outbound send on conv (either replyTo
// or all of conv when replyTo == 0) and clears typing on conv. It never
// writes earlyReact so a fallback reply_to cannot pre-settle a future turn.
// The caller holds the thread's post lock across the send and this call.
func (a *Awareness) OnSend(conv string, replyTo int64) {
	a.r.reads.mu.Lock()
	a.mu.Lock()
	if conv != "" {
		a.clearTypingLocked(conv)
	}
	touched := a.dropTurnsLocked(func(t turn) bool {
		if replyTo == 0 {
			return conv != "" && t.conv == conv
		}
		return t.mid == replyTo && (conv == "" || t.conv == conv)
	}, true)
	a.mu.Unlock()
	if replyTo > 0 {
		a.r.reads.settleDoneLocked(conv, replyTo)
	} else if replyTo == 0 && conv != "" {
		// A stopped crew can leave open rows outside the live turn queue.
		a.r.reads.settleConvDoneLocked(conv)
	}
	a.r.reads.mu.Unlock()
	a.notify(touched)
}

// OnReact settles mid after a confirmed non-empty /v1/react delivery, or
// remembers mid in earlyReact if it has not landed yet.
func (a *Awareness) OnReact(mid int64) {
	if mid <= 0 {
		return
	}
	match := func(t turn) bool { return t.mid == mid }
	a.r.reads.mu.Lock()
	settled := a.r.reads.settleDoneLocked("", mid)
	a.r.reads.mu.Unlock()
	touched := a.dropSerialized(match, true)
	// Rows created while the drop ran are done too, so a retried
	// inbound receipt cannot reinstall the turn.
	a.r.reads.mu.Lock()
	settled = a.r.reads.settleDoneLocked("", mid) || settled
	a.mu.Lock()
	present := false
	for _, ts := range a.threads {
		if slices.ContainsFunc(ts.turns, match) {
			present = true
			break
		}
	}
	if !present && len(touched) == 0 && !settled {
		for len(a.earlyReact) >= earlyReactCap {
			for m := range a.earlyReact {
				delete(a.earlyReact, m)
				break
			}
		}
		a.earlyReact[mid] = struct{}{}
	}
	a.mu.Unlock()
	a.r.reads.mu.Unlock()
	if present {
		touched = append(touched, a.dropSerialized(match, true)...)
	}
	a.notify(touched)
}

// OnOutboundPosted clears typing and replaces the draft retired by Telegram,
// keeping the turn queue intact. The caller holds the thread's post lock.
func (a *Awareness) OnOutboundPosted(thread int64, conv string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if conv != "" {
		a.clearTypingLocked(conv)
	}
	if ts := a.threads[thread]; ts != nil && ts.draftCancel != nil {
		a.syncDraftLocked(thread, true)
	}
}

// OnStreamEvent applies crew status, reply, and non-delivered hook events.
func (a *Awareness) OnStreamEvent(kind string, seq uint64, d event) {
	switch kind {
	case "crew_status", "crew_stopped":
		if d.Crew == "" || d.User != "" {
			return
		}
		working := kind == "crew_status" && d.Status == "working"
		stopped := kind == "crew_stopped"
		a.mu.Lock()
		crew := a.crews[d.Crew]
		flipped := crew.working != working
		crew.working = working
		if stopped && a.yard != nil {
			crew.stoppedAt = max(crew.stoppedAt, int64(seq))
		}
		a.crews[d.Crew] = crew
		if flipped {
			// Refresh CanStop on drafts that survive the status change.
			for _, ts := range a.threads {
				if ts.draftCancel != nil && len(ts.turns) > 0 && ts.turns[0].crew == d.Crew {
					if !working && ts.turns[0].seq > 0 && ts.turns[0].seq <= crew.ackedThrough {
						continue
					}
					select {
					case ts.draftPoke <- struct{}{}:
					default:
					}
				}
			}
		}
		a.mu.Unlock()
		var touched []int64
		if stopped && a.yard != nil {
			touched = a.dropSerialized(func(t turn) bool { return t.crew == d.Crew && t.seq < int64(seq) }, false)
		} else if !stopped && !working {
			touched = a.settleAcknowledged(d.Crew)
		}
		a.kickTyping()
		a.notify(touched)
	case "inbox_read", "inbox_shown":
		if d.Session != "" || d.Reader == "" || d.Through == nil {
			return
		}
		acked := kind == "inbox_read"
		touched := a.markDelivered(d.Reader, *d.Through, acked)
		if acked {
			touched = append(touched, a.settleAcknowledged(d.Reader)...)
		}
		a.notify(touched)
	case "replied":
		if d.Source == a.r.cfg.Yardr.Source && d.Seq != nil {
			a.dropTurns(func(t turn) bool { return t.seq == *d.Seq && t.crew == d.Crew }, true)
		}
	case "hook":
		if d.Source == a.r.cfg.Yardr.Source && d.Deliveries != nil {
			a.dropTurns(func(t turn) bool { return t.seq == int64(seq) && d.Deliveries[t.crew] == "" }, true)
		}
	}
}

// markDelivered flags crew's turns up to seq through as shown to the crew and
// returns the threads whose queued count changed.
func (a *Awareness) markDelivered(crew string, through int64, acked bool) []int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	if acked {
		c := a.crews[crew]
		c.ackedThrough = max(c.ackedThrough, through)
		a.crews[crew] = c
	}
	var touched []int64
	for th, ts := range a.threads {
		changed := false
		for i := range ts.turns {
			if t := &ts.turns[i]; t.crew == crew && !t.delivered && t.seq <= through {
				t.delivered, changed = true, true
			}
		}
		if changed {
			touched = append(touched, th)
		}
	}
	return touched
}

// settleAcknowledged completes silent turns once both the read and idle
// events have arrived, in either order. The match stays fixed while we
// wait for any in-flight draft posts.
func (a *Awareness) settleAcknowledged(crew string) []int64 {
	a.mu.Lock()
	c := a.crews[crew]
	if c.working || c.ackedThrough <= c.settledThrough {
		a.mu.Unlock()
		return nil
	}
	c.settledThrough = c.ackedThrough
	a.crews[crew] = c
	match := func(t turn) bool {
		return t.crew == crew && t.seq > 0 && t.seq <= c.settledThrough
	}
	var done []turn
	for _, ts := range a.threads {
		for _, t := range ts.turns {
			if match(t) {
				done = append(done, t)
			}
		}
	}
	a.mu.Unlock()

	// Persist before dropping so a retried hook cannot reinstall the turn.
	// Release reads.mu before waiting for post locks (OnSend holds them
	// in the opposite order).
	a.r.reads.mu.Lock()
	for _, t := range done {
		a.r.reads.settleDoneLocked(t.conv, t.mid)
	}
	a.r.reads.mu.Unlock()
	return a.dropSerialized(match, true)
}

// OnDraftStopped interrupts the crew session for a stopped draft and settles
// the oldest turn durably if the interrupt succeeds.
func (a *Awareness) OnDraftStopped(ctx context.Context, g *tg.MessageGenerationStopped) {
	if a.yard == nil || g == nil || g.DraftID == 0 {
		return
	}
	a.mu.Lock()
	ts := a.threads[g.MessageThreadID]
	if ts == nil || ts.draftID != g.DraftID || len(ts.turns) == 0 {
		a.mu.Unlock()
		return
	}
	first := ts.turns[0]
	a.mu.Unlock()
	if err := a.yard.InterruptSession(ctx, first.crew); err != nil {
		a.r.log.Warn("relay: draft stop not delivered", "thread", g.MessageThreadID, "err", err)
		return
	}
	a.r.reads.mu.Lock()
	a.mu.Lock()
	if ts := a.threads[g.MessageThreadID]; ts != nil {
		before := len(ts.turns)
		ts.turns = slices.DeleteFunc(ts.turns, func(t turn) bool { return t.mid == first.mid })
		removed := len(ts.turns) != before
		if len(ts.turns) == 0 {
			ts.typingOpen, ts.typingUntil = time.Time{}, time.Time{}
		}
		if removed || ts.draftID == g.DraftID {
			a.syncDraftLocked(g.MessageThreadID, true)
		} else {
			a.pruneThreadLocked(g.MessageThreadID)
		}
	}
	a.mu.Unlock()
	a.r.reads.settleDoneLocked(first.conv, first.mid)
	a.r.reads.mu.Unlock()
	a.r.status.Notify(g.MessageThreadID, true)
}

// CrewWorking reports whether crew's last status event was working.
func (a *Awareness) CrewWorking(crew string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.crews[crew].working
}

// Expire drops stale turns: past typingMax for idle crews with a yard stream,
// or past store.ReadStateTTL in hook-only mode (matching read_states GC).
func (a *Awareness) Expire(now time.Time) {
	if a.yard == nil {
		a.dropTurns(func(t turn) bool { return !now.Before(t.landedAt.Add(store.ReadStateTTL)) }, true)
		return
	}
	a.dropTurns(func(t turn) bool { return !a.crews[t.crew].working && !now.Before(t.landedAt.Add(typingMax)) }, true)
}

// ThreadState reports whether thread is busy behind a live draft (yard != nil)
// or returns its in-flight snippets (yard == nil).
func (a *Awareness) ThreadState(thread int64) (bool, []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	ts := a.threads[thread]
	if ts == nil || len(ts.turns) == 0 {
		return false, nil
	}
	if a.yard != nil {
		return true, nil
	}
	out := make([]string, len(ts.turns))
	for i, t := range ts.turns {
		out[i] = t.snippet
	}
	return false, out
}

// PendingCount is the live number of queued turns on thread, those not yet
// shown to the crew; the status pin shows it while a draft is streaming.
func (a *Awareness) PendingCount(thread int64) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	if ts := a.threads[thread]; ts != nil {
		return len(ts.turns) - countDelivered(ts.turns)
	}
	return 0
}

func countDelivered(turns []turn) int {
	n := 0
	for _, t := range turns {
		if t.delivered {
			n++
		}
	}
	return n
}

// ActiveThreads returns every thread that currently holds an active turn.
func (a *Awareness) ActiveThreads() []int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []int64
	for th, ts := range a.threads {
		if len(ts.turns) > 0 {
			out = append(out, th)
		}
	}
	return out
}

func (a *Awareness) runTyping(ctx context.Context) {
	typing := time.NewTicker(a.typingEvery)
	defer typing.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.wake:
			a.typeNow(ctx)
		case <-typing.C:
			a.typeNow(ctx)
		}
	}
}

func (a *Awareness) typeNow(ctx context.Context) {
	now := a.r.now()
	var threads []int64
	a.mu.Lock()
	for th, ts := range a.threads {
		if ts.typingUntil.IsZero() {
			continue
		}
		if now.Sub(ts.typingOpen) > typingMax || (!now.Before(ts.typingUntil) && !a.crews[ts.crew].working) {
			ts.typingOpen, ts.typingUntil = time.Time{}, time.Time{}
			a.pruneThreadLocked(th)
			continue
		}
		threads = append(threads, th)
	}
	a.mu.Unlock()
	for _, th := range threads {
		if err := a.r.bot.SendChatAction(ctx, a.r.cfg.Bot.ChatID, th, "typing"); err != nil && ctx.Err() == nil {
			a.r.log.Info("relay: typing not shown", "thread", th, "err", err)
		}
	}
}

func (a *Awareness) kickTyping() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

func (a *Awareness) notify(threads []int64) {
	for _, th := range threads {
		a.r.status.Notify(th, true)
	}
}

func (a *Awareness) threadLocked(thread int64, conv, crew string) *threadState {
	ts := a.threads[thread]
	if ts == nil {
		ts = &threadState{conv: conv, crew: crew}
		a.threads[thread] = ts
	}
	return ts
}

func (a *Awareness) clearTypingLocked(conv string) {
	for th, ts := range a.threads {
		if ts.conv == conv {
			ts.typingOpen, ts.typingUntil = time.Time{}, time.Time{}
			a.pruneThreadLocked(th)
		}
	}
}

func (a *Awareness) dropTurns(match func(turn) bool, clearTyping bool) {
	a.notify(a.dropSerialized(match, clearTyping))
}

func (a *Awareness) dropTurnsLocked(match func(turn) bool, clearTyping bool) []int64 {
	var touched []int64
	for th := range a.threads {
		if a.dropThreadLocked(th, match, clearTyping) {
			touched = append(touched, th)
		}
	}
	return touched
}

// dropThreadLocked drops match's turns on one thread; a.mu is held.
func (a *Awareness) dropThreadLocked(thread int64, match func(turn) bool, clearTyping bool) bool {
	ts := a.threads[thread]
	if ts == nil {
		return false
	}
	kept := slices.DeleteFunc(ts.turns, match)
	if len(kept) == len(ts.turns) {
		return false
	}
	ts.turns = kept
	if len(kept) == 0 && clearTyping {
		ts.typingOpen, ts.typingUntil = time.Time{}, time.Time{}
	}
	a.syncDraftLocked(thread, true)
	return true
}

// dropSerialized drops match's turns thread by thread, holding each
// thread's post lock across its draft cancel so a tick already
// dispatched completes before the drop instead of re-arming CanStop
// after it. One thread at a time: two post locks are never held.
func (a *Awareness) dropSerialized(match func(turn) bool, clearTyping bool) []int64 {
	a.mu.Lock()
	var threads []int64
	for th, ts := range a.threads {
		if slices.ContainsFunc(ts.turns, match) {
			threads = append(threads, th)
		}
	}
	a.mu.Unlock()
	var touched []int64
	for _, th := range threads {
		// Background: settlement must complete; the holder always
		// releases after its bounded Telegram call.
		unlock, _ := a.r.LockThreadPost(context.Background(), th)
		a.mu.Lock()
		dropped := a.dropThreadLocked(th, match, clearTyping)
		a.mu.Unlock()
		unlock()
		if dropped {
			touched = append(touched, th)
		}
	}
	return touched
}

func (a *Awareness) syncDraftLocked(thread int64, rotate bool) {
	ts := a.threads[thread]
	if ts == nil || len(ts.turns) == 0 {
		if ts != nil && ts.draftCancel != nil {
			ts.draftCancel()
			ts.draftCancel, ts.draftID = nil, 0
		}
		a.pruneThreadLocked(thread)
		return
	}
	if a.yard == nil || a.ctx == nil || a.ctx.Err() != nil {
		return
	}
	if ts.draftCancel != nil {
		if !rotate {
			return
		}
		ts.draftCancel()
		ts.draftCancel, ts.draftID = nil, 0
	}
	ctx, cancel := context.WithCancel(a.ctx)
	if a.lastDraftID == 0 {
		if ms := a.r.now().UnixMilli(); ms > 0 {
			a.lastDraftID = ms % maxDraftID
		}
	}
	a.lastDraftID = a.lastDraftID%maxDraftID + 1
	ts.draftID, ts.draftCancel, ts.draftPoke = a.lastDraftID, cancel, make(chan struct{}, 1)
	id, crew, poke, wg := ts.draftID, ts.turns[0].crew, ts.draftPoke, a.bg
	if wg != nil {
		wg.Add(1)
	}
	go func() {
		if wg != nil {
			defer wg.Done()
		}
		a.r.streamDraft(ctx, thread, id, crew, poke)
	}()
}

func (a *Awareness) pruneThreadLocked(thread int64) {
	if ts := a.threads[thread]; ts != nil && len(ts.turns) == 0 && ts.typingUntil.IsZero() && ts.draftCancel == nil {
		delete(a.threads, thread)
	}
}
