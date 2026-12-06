package relay

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"yardr-tg/internal/i18n"
	"yardr-tg/internal/yard"
)

// The status pin: one compact pinned message per topic, edited in place.
// Line 1 (what the Telegram topbar shows) says what the crew is on, or,
// idle, which crew/model/effort is bound; open asks add a count and, below
// line 1, their titles. It costs no LLM tokens: it follows the relay's own
// in-flight messages, the yard's cards and the crew definition.
const (
	statusSlot     = "~status"               // outside the public slot names, which never contain ~
	statusDebounce = 1500 * time.Millisecond // one edit per topic per window
	statusEvery    = 30 * time.Second        // asks and crew change without a message
	statusLineMax  = 55
	statusSnipMax  = 16
	statusSnipWord = 3
	statusTitles   = 3
	statusTitleMax = 60
	statusAskLimit = 100
)

// PinFunc shows text in slot's pinned message of a topic's thread (0: the
// chat root).
type PinFunc func(ctx context.Context, slot string, thread int64, text string) error

type flight struct {
	seq      int64
	mid      int64 // the Telegram message
	conv     string
	crew     string
	snippet  string
	landedAt time.Time
}

// StatusPin keeps every topic's status pin; inactive until EnableStatusPin.
type StatusPin struct {
	r    *Relay
	yard *yard.Client
	cat  *i18n.Catalog
	pin  PinFunc

	debounce time.Duration

	mu      sync.Mutex
	ctx     context.Context // the run's, nil before it
	flights map[int64][]flight
	early   map[int64]struct{} // mids answered before their flight landed
	pending map[int64]bool     // pending refreshes, true if allowed during a draft
	last    map[int64]string   // the text each thread's pin shows
}

// earlyCap is how many answers to messages with no flight yet are
// remembered; beyond it old ones give way. Telegram message ids never
// recur, so a forgotten answer only costs a second tap.
const earlyCap = 1024

// EnableStatusPin turns the status pin on, pinning through pin. Call it
// before Run.
func (r *Relay) EnableStatusPin(pin PinFunc) { r.status.pin = pin }

// tracking is whether in-flight messages are kept: for the pin, or for the
// live drafts, which need the yard.
func (sp *StatusPin) tracking() bool { return sp.pin != nil || sp.yard != nil }

// landed records a user message of thread the yard accepted as seq. One
// answered before it landed (a reaction in the hook gap) settles the read
// row accepted just wrote instead: no flight, and no draft starts.
func (sp *StatusPin) landed(rt Route, thread, mid int64, seq uint64, text string) {
	if !sp.tracking() {
		return
	}
	sp.mu.Lock()
	if _, ok := sp.early[mid]; ok {
		delete(sp.early, mid)
		sp.mu.Unlock()
		sp.r.reads.settleSent(rt.Conversation, mid)
		return
	}
	sp.flights[thread] = append(sp.flights[thread], flight{seq: int64(seq), mid: mid, conv: rt.Conversation, crew: rt.Crew,
		snippet: snippet(text), landedAt: sp.r.now()})
	sp.mu.Unlock()
	sp.schedule(thread, false)
	if sp.yard != nil {
		sp.r.drafts.start(thread, rt.Crew)
	}
}

// restore brings back the messages the store still has open (tracked
// reads), so a restart does not show idle over unanswered work.
func (sp *StatusPin) restore(ctx context.Context) {
	rows, err := sp.r.st.OpenReadStates(ctx)
	if err != nil {
		return
	}
	texts := map[string]map[string]string{}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	for _, row := range rows {
		if _, ok := texts[row.ConversationID]; !ok {
			texts[row.ConversationID] = map[string]string{}
			if ms, err := sp.r.st.ReadMessages(ctx, row.ConversationID, 200); err == nil {
				for _, m := range ms {
					texts[row.ConversationID][m.MessageID] = m.Text
				}
			}
		}
		snip := `"…"`
		if t, ok := texts[row.ConversationID][strconv.FormatInt(row.MessageID, 10)]; ok {
			snip = snippet(t)
		}
		sp.flights[row.ThreadID] = append(sp.flights[row.ThreadID], flight{seq: row.Seq, mid: row.MessageID,
			conv: row.ConversationID, crew: row.Crew, snippet: snip, landedAt: row.LandedAt})
	}
}

// settle drops what a stream event answers: a reply to the message, or a
// hook that does not deliver it to its crew member.
func (sp *StatusPin) settle(kind string, e yard.Event, d event) {
	if !sp.tracking() || d.Source != sp.r.cfg.Yardr.Source {
		return
	}
	sp.drop(func(f flight) bool {
		switch kind {
		case "replied":
			return d.Seq != nil && f.seq == *d.Seq && f.crew == d.Crew
		case "hook":
			return f.seq == int64(e.Seq) && d.Deliveries != nil && d.Deliveries[f.crew] == ""
		}
		return false
	})
}

// crewIdle clears flights that predate this idle event. The stream can
// replay older events after a newer message has landed.
func (sp *StatusPin) crewIdle(crew string, seq uint64) {
	sp.drop(func(f flight) bool { return f.crew == crew && f.seq < int64(seq) })
}

// answered drops the one message a send of conv replies to; the others
// stay pending.
// A send with no reply_to answers all of conv, as it ends its typing. An
// unknown conv (a reaction by explicit id, past the message log's trim)
// settles mid wherever it flies. An answer with no matching flight is
// remembered for its landing, so one tap in the hook gap suffices.
func (sp *StatusPin) answered(conv string, mid int64) {
	if !sp.tracking() {
		return
	}
	if mid > 0 {
		sp.r.reads.settleSent(conv, mid)
	}
	sp.mu.Lock()
	touched := sp.dropLocked(func(f flight) bool {
		if mid == 0 {
			return conv != "" && f.conv == conv
		}
		return f.mid == mid && (conv == "" || f.conv == conv)
	})
	if len(touched) == 0 && mid > 0 {
		sp.rememberLocked(mid)
	}
	sp.mu.Unlock()
	sp.settled(touched)
}

// rememberLocked keeps an answer with no flight yet; sp.mu is held.
func (sp *StatusPin) rememberLocked(mid int64) {
	if sp.early == nil {
		sp.early = map[int64]struct{}{}
	}
	for len(sp.early) >= earlyCap {
		for m := range sp.early {
			delete(sp.early, m)
			break
		}
	}
	sp.early[mid] = struct{}{}
}

// oldest is thread's oldest message, the turn a stop cancels.
func (sp *StatusPin) oldest(thread int64) (f flight, ok bool) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if fs := sp.flights[thread]; len(fs) > 0 {
		return fs[0], true
	}
	return f, false
}

// interrupted settles the message a stop cancelled, whatever has settled since.
func (sp *StatusPin) interrupted(first flight) {
	sp.drop(func(f flight) bool { return f == first })
}

func (sp *StatusPin) drop(match func(flight) bool) {
	sp.mu.Lock()
	touched := sp.dropLocked(match)
	sp.mu.Unlock()
	sp.settled(touched)
}

// dropLocked removes the matching flights; sp.mu is held.
func (sp *StatusPin) dropLocked(match func(flight) bool) []int64 {
	var touched []int64
	for th, fs := range sp.flights {
		kept := slices.DeleteFunc(fs, match)
		if len(kept) != len(fs) {
			touched = append(touched, th)
			if len(kept) == 0 {
				delete(sp.flights, th)
			} else {
				sp.flights[th] = kept
			}
		}
	}
	return touched
}

func (sp *StatusPin) settled(touched []int64) {
	for _, th := range touched {
		sp.schedule(th, false)
		sp.mu.Lock()
		idle := len(sp.flights[th]) == 0
		sp.mu.Unlock()
		if sp.r == nil || sp.r.drafts == nil {
			continue
		}
		if idle {
			sp.r.drafts.stop(th)
			continue
		}
		if sp.yard != nil {
			sp.r.drafts.restart(th)
		}
	}
}

// schedule refreshes thread's pin once the debounce ends; calls inside
// the window share that one edit, even if a usage event joins a pending refresh.
func (sp *StatusPin) schedule(thread int64, duringDraft bool) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.pin == nil {
		return
	}
	queued, pending := sp.pending[thread]
	sp.pending[thread] = queued || duringDraft
	if pending {
		return
	}
	time.AfterFunc(sp.debounce, func() {
		sp.mu.Lock()
		duringDraft := sp.pending[thread]
		delete(sp.pending, thread)
		ctx := sp.ctx
		sp.mu.Unlock()
		if ctx != nil && ctx.Err() == nil {
			sp.refresh(ctx, thread, sp.openAsks(ctx), duringDraft)
		}
	})
}

// crewUsage schedules each pin bound to the crew whose usage changed.
func (sp *StatusPin) crewUsage(ctx context.Context, crew string) {
	if sp.pin == nil {
		return
	}
	routes, err := sp.r.topics.crewRoutes(ctx, crew)
	if err != nil {
		return // the periodic refresh will try again
	}
	for _, rt := range routes {
		sp.schedule(rt.Thread, true)
	}
}

// run pins every topic at start and again every tick, until ctx ends.
func (sp *StatusPin) run(ctx context.Context) {
	if sp.pin == nil {
		return
	}
	sp.mu.Lock()
	sp.ctx = ctx
	sp.mu.Unlock()
	sp.restore(ctx)
	tick := time.NewTicker(statusEvery)
	defer tick.Stop()
	for {
		sp.refreshAll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (sp *StatusPin) refreshAll(ctx context.Context) {
	threads := map[int64]bool{0: true}
	if rows, err := sp.r.topics.Served(ctx); err == nil {
		for _, rt := range rows {
			threads[rt.Thread] = true
		}
	}
	cutoff := sp.r.now().Add(-typingMax)
	sp.mu.Lock()
	for th := range sp.flights {
		threads[th] = true
	}
	expired := sp.dropLocked(func(f flight) bool { return !f.landedAt.After(cutoff) })
	sp.mu.Unlock()
	sp.settled(expired)
	asks := sp.openAsks(ctx)
	for th := range threads {
		sp.refresh(ctx, th, asks, false)
	}
}

// refresh pins thread's current text unless the pin already shows it.
func (sp *StatusPin) refresh(ctx context.Context, thread int64, asks []string, duringDraft bool) {
	sp.mu.Lock()
	busy := sp.yard != nil && len(sp.flights[thread]) > 0
	sp.mu.Unlock()
	if busy && !duringDraft {
		return
	}
	rt, err := sp.r.topics.route(ctx, thread)
	if err != nil {
		return
	}
	label, contextPct := sp.crewLabel(ctx, rt.Crew)
	text := sp.render(label, contextPct, sp.live(thread), asks)
	sp.mu.Lock()
	same := sp.last[thread] == text
	sp.mu.Unlock()
	if same {
		return
	}
	if err := sp.pin(ctx, statusSlot, thread, text); err != nil {
		if ctx.Err() == nil {
			sp.r.log.Info("relay: status pin not shown", "thread", thread, "err", err)
		}
		return
	}
	sp.mu.Lock()
	sp.last[thread] = text
	sp.mu.Unlock()
}

// live is thread's snippets of messages still in flight, oldest first;
// none while drafts show the turn, which leaves the pin idle.
func (sp *StatusPin) live(thread int64) []string {
	if sp.yard != nil {
		return nil
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	var out []string
	for _, f := range sp.flights[thread] {
		out = append(out, f.snippet)
	}
	return out
}

// openAsks is the titles of the person's open asks that match the filter.
func (sp *StatusPin) openAsks(ctx context.Context) []string {
	if sp.yard == nil {
		return nil
	}
	filter := sp.r.cfg.Yardr.CardFilter
	q := yard.CardsQuery{User: sp.yard.Actor(), State: yard.CardOpen,
		Kinds: []string{yard.CardKindAsk}, Limit: statusAskLimit}
	if filter.Active() {
		q.Limit = 0 // count matching asks up to the cap after filtering
	}
	cs, err := sp.yard.Cards(ctx, q)
	if err != nil {
		return nil
	}
	out := make([]string, 0, min(len(cs), statusAskLimit))
	for _, c := range cs {
		if c.Matches(filter) {
			out = append(out, c.Title)
			if len(out) == statusAskLimit {
				break
			}
		}
	}
	return out
}

// crewLabel is the bound model with effort as its own segment
// (<model> · <effort>), else the model, else the crew name with effort,
// else the crew name. The running session's model wins over the crew's
// configured one. Return its context reading too.
func (sp *StatusPin) crewLabel(ctx context.Context, crew string) (string, int) {
	if sp.yard == nil || crew == "" {
		return crew, 0
	}
	m, err := sp.yard.GetCrew(ctx, crew)
	if err != nil || m == nil {
		return crew, 0
	}
	model := ""
	if m.Launch != nil {
		model = m.Launch.Model
	}
	if v, _ := m.Config["model"].(string); model == "" {
		model = v
	}
	if model == "" {
		model = m.Model
	}
	if model == "" {
		model = crew
	}
	if e := crewEffort(m); e != "" && !strings.HasSuffix(model, "-"+e) {
		model += " · " + e
	}
	return model, m.ContextPct
}

// crewEffort is m's effort: Config["effort"], the launch's, then the
// effort flags in Config["args"].
func crewEffort(m *yard.CrewMember) string {
	if v, _ := m.Config["effort"].(string); v != "" {
		return v
	}
	if m.Launch != nil && m.Launch.Effort != "" {
		return m.Launch.Effort
	}
	return effortFromArgs(m.Config["args"])
}

// effortFromArgs reads --effort/--reasoning-effort (space or =) and
// model_reasoning_effort= from a crew config's args.
func effortFromArgs(v any) string {
	var args []string
	switch t := v.(type) {
	case []string:
		args = t
	case string:
		args = strings.Fields(t)
	case []any:
		for _, e := range t {
			if s, ok := e.(string); ok {
				args = append(args, s)
			}
		}
	default:
		return ""
	}
	for i, a := range args {
		switch {
		case a == "--effort" || a == "--reasoning-effort":
			if i+1 < len(args) && args[i+1] != "" && !strings.HasPrefix(args[i+1], "-") {
				return args[i+1]
			}
		case strings.HasPrefix(a, "--effort="):
			if v := strings.TrimSpace(strings.TrimPrefix(a, "--effort=")); v != "" {
				return v
			}
		case strings.HasPrefix(a, "--reasoning-effort="):
			if v := strings.TrimSpace(strings.TrimPrefix(a, "--reasoning-effort=")); v != "" {
				return v
			}
		case strings.HasPrefix(a, "model_reasoning_effort="):
			if v := strings.Trim(strings.TrimPrefix(a, "model_reasoning_effort="), `"' `); v != "" {
				return v
			}
		}
	}
	return ""
}

// render is the pin's text: line 1 within statusLineMax runes, then, with
// open asks, up to statusTitles titles and the /decide hint.
func (sp *StatusPin) render(label string, contextPct int, snips, asks []string) string {
	t := sp.cat.T
	suffix := ""
	if contextPct > 0 {
		suffix += " · " + t("statuspin.context", map[string]any{"pct": contextPct})
	}
	if len(asks) > 0 {
		suffix += " · " + t("statuspin.asks", map[string]any{"n": len(asks)})
	}
	line := cut(label, statusLineMax-len([]rune(suffix))) + suffix
	for k := len(snips); k > 0; k-- {
		list := strings.Join(snips[:k], ", ")
		if k < len(snips) {
			list += " " + t("statuspin.more", map[string]any{"m": len(snips) - k})
		}
		line = t("statuspin.on", map[string]any{"n": len(snips), "list": list}) + suffix
		if len([]rune(line)) <= statusLineMax || k == 1 {
			line = cut(line, statusLineMax)
			break
		}
	}
	if len(asks) == 0 {
		return line
	}
	for _, a := range asks[:min(len(asks), statusTitles)] {
		line += "\n• " + cut(strings.Join(strings.Fields(a), " "), statusTitleMax)
	}
	return line + "\n" + t("statuspin.decide", nil)
}

// snippet is the first words of text as a quoted, ellipsised handful.
func snippet(text string) string {
	words := strings.Fields(text)
	cutOff := len(words) > statusSnipWord
	s := strings.Join(words[:min(len(words), statusSnipWord)], " ")
	if r := []rune(s); len(r) > statusSnipMax {
		s, cutOff = string(r[:statusSnipMax]), true
	}
	if cutOff {
		s += "…"
	}
	return `"` + s + `"`
}

// cut is s within n runes, ending in … when shortened.
func cut(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:max(n-1, 0)]) + "…"
}
