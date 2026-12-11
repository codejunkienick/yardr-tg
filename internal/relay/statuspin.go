package relay

import (
	"context"
	"strings"
	"sync"
	"time"

	"yardr-tg/internal/i18n"
	"yardr-tg/internal/yard"
)

// The status pin: one compact pinned message per chat (the root, General),
// edited in place; Telegram stacks every topic's pin in the unified header,
// so topics share it. Line 1 (what the Telegram topbar shows) says what the
// crews are on, or, idle, which crew/model/effort is bound (one distinct
// crew across the served routes; with two or more the per-crew segments are
// omitted); open asks add a count and, below line 1, their titles. It
// consumes turn state from Awareness and runs all refreshes serially on a
// single worker loop.
const (
	statusSlot     = "~status"               // outside the public slot names, which never contain ~
	statusDebounce = 1500 * time.Millisecond // one edit per window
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

// SweepFunc unpins and forgets the legacy per-topic pins of slot.
type SweepFunc func(ctx context.Context, slot string) error

// StatusPin keeps the chat's status pin; inactive until EnableStatusPin.
type StatusPin struct {
	r     *Relay
	yard  *yard.Client
	cat   *i18n.Catalog
	pin   PinFunc
	sweep SweepFunc

	debounce time.Duration
	every    time.Duration

	mu          sync.Mutex
	pendingWake bool // a Notify is queued
	duringDraft bool // ... and at least one came from a draft
	wake        chan struct{}

	// Owned serially by run(ctx).
	swept       bool
	last        string
	lastPending int // pending count the pin last showed
	lastAsks    []string
}

func newStatusPin(r *Relay, y *yard.Client, cat *i18n.Catalog) *StatusPin {
	return &StatusPin{r: r, yard: y, cat: cat, debounce: statusDebounce, every: statusEvery,
		wake: make(chan struct{}, 1)}
}

// EnableStatusPin turns the status pin on, pinning through pin; sweep (may
// be nil) retires the legacy per-topic pins. Call it before Run.
func (r *Relay) EnableStatusPin(pin PinFunc, sweep ...SweepFunc) {
	r.status.pin = pin
	if len(sweep) > 0 {
		r.status.sweep = sweep[0]
	}
}

// Notify coalesces a debounced refresh of the chat's status pin onto the
// single worker loop. Calls inside the debounce window share one edit.
func (sp *StatusPin) Notify(_ int64, duringDraft bool) {
	if sp == nil || sp.pin == nil {
		return
	}
	sp.mu.Lock()
	sp.pendingWake = true
	sp.duringDraft = sp.duringDraft || duringDraft
	sp.mu.Unlock()
	select {
	case sp.wake <- struct{}{}:
	default:
	}
}

// crewUsage schedules a refresh when a served crew's usage changed.
func (sp *StatusPin) crewUsage(ctx context.Context, crew string) {
	if sp.pin == nil {
		return
	}
	if routes, err := sp.r.topics.crewRoutes(ctx, crew); err == nil && len(routes) > 0 {
		sp.Notify(0, true)
	}
}

// run serialises debounced refreshes and periodic ticks in one goroutine
// until ctx ends.
func (sp *StatusPin) run(ctx context.Context) {
	if sp.pin == nil {
		return
	}
	tick := time.NewTicker(sp.every)
	defer tick.Stop()
	var debounce *time.Timer
	var debounceC <-chan time.Time
	defer func() {
		if debounce != nil {
			debounce.Stop()
		}
	}()
	sp.refreshAll(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-sp.wake:
			if debounce == nil {
				debounce = time.NewTimer(sp.debounce)
				debounceC = debounce.C
			}
		case <-debounceC:
			debounce, debounceC = nil, nil
			sp.drainPending(ctx)
		case <-tick.C:
			sp.refreshAll(ctx)
		}
	}
}

func (sp *StatusPin) drainPending(ctx context.Context) {
	sp.mu.Lock()
	queued, duringDraft := sp.pendingWake, sp.duringDraft
	sp.pendingWake, sp.duringDraft = false, false
	sp.mu.Unlock()
	if queued {
		sp.refresh(ctx, sp.openAsks(ctx), duringDraft)
	}
}

// refreshAll retires legacy per-topic pins (until that succeeds), then
// reconciles the pin; busy state reconciles a missing or changed pending
// count here, refresh keeps suppressing the rest during drafts.
func (sp *StatusPin) refreshAll(ctx context.Context) {
	sp.r.aware.Expire(sp.r.now())
	if sp.sweep != nil && !sp.swept {
		if err := sp.sweep(ctx, statusSlot); err != nil {
			if ctx.Err() == nil {
				sp.r.log.Info("relay: legacy status pins not retired", "err", err)
			}
		} else {
			sp.swept = true
		}
	}
	sp.refresh(ctx, sp.openAsks(ctx), false)
}

// refresh pins the chat's aggregate text unless the pin already shows it.
func (sp *StatusPin) refresh(ctx context.Context, asks []string, duringDraft bool) {
	threads := map[int64]bool{0: true}
	crews := map[string]bool{}
	if c := sp.r.topics.main().Crew; c != "" {
		crews[c] = true
	}
	if rows, err := sp.r.topics.Served(ctx); err == nil {
		for _, rt := range rows {
			threads[rt.Thread] = true
			if rt.Crew != "" {
				crews[rt.Crew] = true
			}
		}
	}
	for _, th := range sp.r.aware.ActiveThreads() {
		threads[th] = true
	}
	busy, pending := false, 0
	var snips []string
	for th := range threads {
		b, s := sp.r.aware.ThreadState(th)
		if b {
			busy = true
			pending += sp.r.aware.PendingCount(th)
		}
		snips = append(snips, s...)
	}
	// Startup and periodic ticks reconcile a missing or changed count;
	// unrelated draft refreshes stay suppressed.
	if busy && !duringDraft && sp.lastPending == pending {
		return
	}
	var label string
	var contextPct int
	switch len(crews) {
	case 1:
		for c := range crews {
			label, contextPct = sp.crewLabel(ctx, c)
		}
	case 0:
		label, _ = sp.crewLabel(ctx, "")
	default: // per-crew model/effort/ctx would mislead
		label = sp.cat.T("statuspin.idle", nil)
		if busy {
			label = sp.cat.T("statuspin.working", nil)
		}
	}
	text := sp.render(label, contextPct, pending, snips, asks)
	if sp.last == text {
		return
	}
	if err := sp.pin(ctx, statusSlot, 0, text); err != nil {
		if ctx.Err() == nil {
			sp.r.log.Info("relay: status pin not shown", "err", err)
		}
		return
	}
	sp.last, sp.lastPending = text, pending // idle pins record 0, re-arming reconcile
}

// openAsks is the titles of the person's open asks that match the filter.
// Bots without cards enabled return nil; transient RPC errors preserve the
// last known ask list.
func (sp *StatusPin) openAsks(ctx context.Context) []string {
	if sp.r == nil || sp.r.cards == nil || sp.yard == nil {
		return nil
	}
	titles, err := sp.r.cards.OpenAskTitles(ctx, statusAskLimit)
	if err != nil {
		return sp.lastAsks
	}
	sp.lastAsks = titles
	return titles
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
func (sp *StatusPin) render(label string, contextPct, pending int, snips, asks []string) string {
	t := sp.cat.T
	suffix := ""
	if contextPct > 0 {
		suffix += " · " + t("statuspin.context", map[string]any{"pct": contextPct})
	}
	if pending > 0 {
		suffix += " · " + t("statuspin.pending", map[string]any{"n": pending})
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
