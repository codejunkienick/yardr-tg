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

var ansi = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)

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

const (
	draftSpinner = `(?:[\x{2800}-\x{28ff}✻✽✶✳✢·∴•◦*] ?)?`
	draftElapsed = `\d+(?:\.\d+)?[hms](?: \d+(?:\.\d+)?[hms])*`
)

var (
	working      = regexp.MustCompile(`^` + draftSpinner + `(Working$|\p{Lu}\p{L}*ing\b.*(?:…|\.\.\.|interrupt).*)`)
	agyCounter   = regexp.MustCompile(`^` + draftSpinner + `(Running [Cc]ommand(?::? *(?:\d+(?:\.\d+)?[hms]?)? *(?:…|\.\.\.)? *(?:\d+(?:\.\d+)?[hms]?)?)$)`)
	agyThought   = regexp.MustCompile(`^(?:[●○\x{2800}-\x{28ff}] )?((?:Thought for ` + draftElapsed + ` \(.+\)|(?:Thought|Thinking): .+))$`)
	agyStep      = regexp.MustCompile(`^● (?:Ran|Explored)\b`)
	codexProse   = regexp.MustCompile(`^• (?:(?:Everything|Something|Nothing|Anything)\b|[A-Z][a-z]*ing (?:is|are|was|were)\b)`)
	draftThought = regexp.MustCompile(`^(?:[✻✽✶✳✢·∴] |┃ ◆ )(Thinking(?:….*|\.\.\..*|: .+))$`)
	museStatus   = regexp.MustCompile(`^[◆◇◈] (.+) \(` + draftElapsed + ` · esc to interrupt\)$`)
	museTool     = regexp.MustCompile(`^└ [◆◇◈] (.+) running ` + draftElapsed + `$`)
	grokSpinner  = regexp.MustCompile(`^[\x{2800}-\x{28ff}] (.+?) ` + draftElapsed + ` (?:⇣\S+ )?(?:\[↓\])?\[stop\]$`)

	draftActivity = regexp.MustCompile(`^(?:⏺ (?:[A-Z][A-Za-z0-9]*|mcp__[A-Za-z0-9_-]+)\(.+|` +
		`• (?:[A-Z][a-z]*ing|Explored) .+|` +
		`◆ Running .+|` +
		`(?:[●○\x{2800}-\x{28ff}] )?(?:Running \(.+\)|(?:Running [Cc]ommand|Tool): .+))$`)
	draftPrompt = regexp.MustCompile(`^(?:│ )?[›❯>](?: |$)`)
	draftEnd    = regexp.MustCompile(`^(?:[●⏺◆] |[✻✽✶✳✢·] .* · done\b|Worked for \d|■ Conversation interrupted|⎿ Interrupted ·)`)
	draftNoise  = regexp.MustCompile(` \((?:` + draftElapsed + `(?: [•·] [^()]*)?|esc to (?:interrupt|cancel)|ctrl\+o to expand)\)$`)
)

// lastLine prefers a recognizable action in the current turn to its spinner.
// A visible tool call or exploration summary can outlive the working indicator.
func lastLine(screen string) string {
	lines := strings.Split(ansi.ReplaceAllString(screen, ""), "\n")
	var activity, thought, command, fallback string
	var inputSeen, queued, busy bool
scan:
	for i := len(lines) - 1; i >= 0; i-- {
		row := strings.Join(strings.Fields(lines[i]), " ")
		switch {
		case strings.HasPrefix(row, "⎿ Queued ·"):
			queued = true
			continue
		case strings.HasPrefix(row, "◆ Queued input ·"):
			continue
		case draftPrompt.MatchString(row):
			if queued {
				queued = false
				continue
			}
			// The bottom input can be visible while the turn is running.
			if inputSeen || activity != "" || thought != "" || command != "" || fallback != "" {
				break scan
			}
			inputSeen = true
			continue
		case row == "esc to cancel" || strings.HasPrefix(row, "esc to cancel "),
			strings.HasPrefix(row, "⏵⏵ ") && strings.Contains(row, " · esc to interrupt"),
			strings.Contains(row, " │ Ctrl+c:cancel │ "):
			busy = true
			continue
		}

		clean := draftNoise.ReplaceAllString(row, "")
		if cmd, ok := strings.CutPrefix(clean, "⎿ $ "); ok && command == "" {
			command = "$ " + cmd
			continue
		}
		action, think, status := draftRowStatus(row, clean)
		if action != "" || think != "" || status != "" {
			if activity == "" {
				activity = action
			}
			if thought == "" {
				thought = think
			}
			if fallback == "" {
				fallback = status
			}
			continue
		}
		// A completed marker ends the turn, except agy lists the current
		// turn's finished steps above the running action and thought.
		if draftEnd.MatchString(row) {
			if (activity != "" || thought != "" || command != "" || fallback != "") && agyStep.MatchString(row) {
				continue
			}
			break
		}
	}
	if busy || fallback != "" {
		action := activity
		if action == "" {
			action = command
		}
		if thought != "" && thought != action {
			if action != "" {
				return cut(action, draftLineMax) + "\n" + cut(thought, draftLineMax)
			}
			return cut(thought, draftLineMax)
		}
		if action != "" {
			return cut(action, draftLineMax)
		}
	}
	return cut(fallback, draftLineMax)
}

// A row can describe an action, voice the turn's thought, show the turn is
// still running, or do several at once.
func draftRowStatus(row, clean string) (action, thought, status string) {
	if m := draftThought.FindStringSubmatch(clean); m != nil {
		return "", m[1], m[1]
	}
	if m := museStatus.FindStringSubmatch(row); m != nil {
		if m[1] == "Thinking" || m[1] == "Working" {
			return "", "", m[1]
		}
		return m[1], "", m[1]
	}
	if m := museTool.FindStringSubmatch(clean); m != nil {
		return m[1], "", ""
	}
	if m := agyCounter.FindStringSubmatch(clean); m != nil {
		return "", "", m[1]
	}
	if m := grokSpinner.FindStringSubmatch(row); m != nil {
		return "", "", m[1]
	}
	if m := agyThought.FindStringSubmatch(clean); m != nil {
		return "", m[1], ""
	}
	if draftActivity.MatchString(clean) && !codexProse.MatchString(clean) {
		action := strings.TrimLeftFunc(clean, func(r rune) bool {
			return strings.ContainsRune("⏺•●○◆ ", r) || r >= '⠀' && r <= '⣿'
		})
		if row != clean && strings.HasSuffix(row, "esc to interrupt)") {
			return action, "", action
		}
		return action, "", ""
	}
	if m := working.FindStringSubmatch(clean); m != nil {
		return "", "", m[1]
	}
	if m := working.FindStringSubmatch(row); m != nil {
		return "", "", draftNoise.ReplaceAllString(m[1], "")
	}
	return "", "", ""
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

// restart rotates thread's stream to a fresh draft id for its next queued
// turn: Telegram retires the active draft id when a reply lands, so the
// queued turn needs a new one. It starts one if none was live.
func (d *drafts) restart(thread int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ctx == nil || d.ctx.Err() != nil {
		return
	}
	if d.r == nil || d.r.status == nil || d.r.status.yard == nil {
		return
	}
	next, queued := d.r.status.oldest(thread)
	if !queued {
		return
	}
	if old, ok := d.live[thread]; ok && old.cancel != nil {
		old.cancel()
	}
	d.launch(thread, next.crew)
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
