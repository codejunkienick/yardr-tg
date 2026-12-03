package relay

import (
	"context"
	"regexp"
	"strings"
	"sync"
	"time"

	"yardr-tg/internal/tg"
)

// Live drafts: while a topic has a message in flight, its crew session's
// last screen line streams into Telegram's draft bubble, with a stop button
// that interrupts the session. Reads and interrupts go through the yard.
const (
	draftEvery   = 4 * time.Second // inside Telegram's ~30s draft lifetime
	draftLineMax = 120
)

var ansi = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)

// drafts runs one streamer per topic with a message in flight.
type drafts struct {
	r     *Relay
	every time.Duration

	mu   sync.Mutex
	ctx  context.Context // the run's, nil before it
	live map[int64]draftRun
}

type draftRun struct {
	crew   string
	cancel context.CancelFunc
}

// draftID is a topic's stable draft id (never 0).
func draftID(thread int64) int64 { return thread + 1 }

// working matches an agent's active status row ("Working (3s • esc to
// interrupt)", "✻ Thinking…", "⣾ Generating..."), after an optional spinner
// glyph. Prompt (›, ❯, >) and answer (●) rows are not status.
var working = regexp.MustCompile(`^(?:[\x{2800}-\x{28ff}✻✽✶✳✢·•◦*] ?)?(\p{Lu}\p{L}*ing\b.*(?:…|\.\.\.|interrupt).*)`)

// lastLine is the screen's last status row, plain and compact; "" when it
// shows none (prompt, footer and answer text are not status).
func lastLine(screen string) string {
	lines := strings.Split(ansi.ReplaceAllString(screen, ""), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if m := working.FindStringSubmatch(strings.Join(strings.Fields(lines[i]), " ")); m != nil {
			l, _, _ := strings.Cut(m[1], " (")
			return cut(l, draftLineMax)
		}
	}
	return ""
}

// start streams for thread unless it already does.
func (d *drafts) start(thread int64, crew string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ctx == nil || d.ctx.Err() != nil || d.live[thread].cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(d.ctx)
	d.live[thread] = draftRun{crew: crew, cancel: cancel}
	go d.stream(ctx, thread, crew)
}

// stop ends thread's stream.
func (d *drafts) stop(thread int64) {
	d.mu.Lock()
	run := d.live[thread]
	delete(d.live, thread)
	d.mu.Unlock()
	if run.cancel != nil {
		run.cancel()
	}
}

func (d *drafts) stream(ctx context.Context, thread int64, crew string) {
	tick := time.NewTicker(d.every)
	defer tick.Stop()
	for {
		text := ""
		if screen, err := d.r.status.yard.SessionScreen(ctx, crew); err == nil {
			text = lastLine(screen)
		}
		if ctx.Err() != nil {
			return
		}
		err := d.r.bot.SendMessageDraft(ctx, tg.SendMessageDraftParams{ChatID: d.r.cfg.Bot.ChatID, DraftID: draftID(thread),
			MessageThreadID: thread, Text: text, CanStop: true})
		if err != nil && ctx.Err() == nil {
			d.r.log.Info("relay: draft not shown", "thread", thread, "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// stopped interrupts the crew session of a thread whose draft was stopped.
// The interrupted turn's message is then settled, as no reply will come;
// later messages keep their stream.
func (d *drafts) stopped(ctx context.Context, g *tg.MessageGenerationStopped) {
	d.mu.Lock()
	run, ok := d.live[g.MessageThreadID]
	d.mu.Unlock()
	if !ok || g.DraftID == 0 || g.DraftID != draftID(g.MessageThreadID) {
		return
	}
	first, _ := d.r.status.oldest(g.MessageThreadID) // the turn being stopped, before the RPC
	if err := d.r.status.yard.InterruptSession(ctx, run.crew); err != nil {
		d.r.log.Warn("relay: draft stop not delivered", "thread", g.MessageThreadID, "err", err)
		return
	}
	d.r.status.interrupted(first)
}
