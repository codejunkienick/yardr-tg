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
	last int64 // the last draft id handed out; 0 before the first
}

type draftRun struct {
	id     int64 // Telegram ignores a draft id it has stopped, so each stream gets its own
	crew   string
	cancel context.CancelFunc
}

// maxDraftID is the top of Telegram's positive 32-bit Integer range.
const maxDraftID = 1<<31 - 1

// nextID is a fresh draft id in 1..maxDraftID, wrapping to 1. The first is
// seeded from the clock so a restart avoids ids Telegram recently stopped.
// d.mu is held.
func (d *drafts) nextID() int64 {
	if d.last == 0 {
		d.last = time.Now().UnixMilli() % maxDraftID
	}
	d.last = d.last%maxDraftID + 1
	return d.last
}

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
	d.launch(thread, crew)
}

// launch streams thread under a fresh draft id. d.mu is held, d.ctx live.
func (d *drafts) launch(thread int64, crew string) {
	ctx, cancel := context.WithCancel(d.ctx)
	id := d.nextID()
	d.live[thread] = draftRun{id: id, crew: crew, cancel: cancel}
	go d.stream(ctx, thread, id, crew)
}

// rotate swaps a stopped run for a fresh stream, only while it is still
// the thread's and a message is still in flight: a reply settling the last
// one meanwhile wins, whichever order they land in.
func (d *drafts) rotate(thread int64, old draftRun) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.live[thread].id != old.id || d.ctx.Err() != nil {
		return
	}
	if _, queued := d.r.status.oldest(thread); queued {
		old.cancel()
		d.launch(thread, old.crew)
	}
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

func (d *drafts) stream(ctx context.Context, thread, id int64, crew string) {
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
		err := d.r.bot.SendMessageDraft(ctx, tg.SendMessageDraftParams{ChatID: d.r.cfg.Bot.ChatID, DraftID: id,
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
// a queued message gets a fresh stream.
func (d *drafts) stopped(ctx context.Context, g *tg.MessageGenerationStopped) {
	d.mu.Lock()
	run, ok := d.live[g.MessageThreadID]
	d.mu.Unlock()
	if !ok || g.DraftID == 0 || g.DraftID != run.id {
		return
	}
	first, _ := d.r.status.oldest(g.MessageThreadID) // the turn being stopped, before the RPC
	if err := d.r.status.yard.InterruptSession(ctx, run.crew); err != nil {
		d.r.log.Warn("relay: draft stop not delivered", "thread", g.MessageThreadID, "err", err)
		return
	}
	d.r.status.interrupted(first)
	// A queued turn outlives the stop but not its stopped draft id: rotate it.
	d.rotate(g.MessageThreadID, run)
}
