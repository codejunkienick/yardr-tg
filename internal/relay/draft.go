package relay

import (
	"context"
	"regexp"
	"strings"
	"time"

	"yardr-tg/internal/tg"
)

// Live drafts: while a topic has a message in flight, its crew session's
// last screen line streams into Telegram's draft bubble, with a stop button
// that interrupts the session. Awareness owns stream lifecycle and draft IDs.
const (
	draftEvery   = 4 * time.Second // inside Telegram's ~30s draft lifetime
	draftLineMax = 120
	maxDraftID   = 1<<31 - 1 // top of Telegram's positive 32-bit Integer range
)

var ansi = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)

const (
	draftSpinner = `(?:[\x{2800}-\x{28ff}✻✽✶✳✢·∴•◦*] ?)?`
	liveSpinner  = `[\x{2800}-\x{28ff}✻✽✶✳✢·∴◦*] ?`
	draftElapsed = `\d+(?:\.\d+)?[hms](?: \d+(?:\.\d+)?[hms])*`
)

var (
	working      = regexp.MustCompile(`^(?:` + draftSpinner + `(Working)$|` + liveSpinner + `(\p{Lu}\p{L}*ing\b.*(?:…|\.\.\.|esc to interrupt\)))$)`)
	agyCounter   = regexp.MustCompile(`^` + draftSpinner + `(Running [Cc]ommand(?::? *(?:\d+(?:\.\d+)?[hms]?)? *(?:…|\.\.\.)? *(?:\d+(?:\.\d+)?[hms]?)?)$)`)
	agyThought   = regexp.MustCompile(`^(?:[●○\x{2800}-\x{28ff}] )?((?:Thought for ` + draftElapsed + ` \(.+\)|(?:Thought|Thinking): .+))$`)
	agyStep      = regexp.MustCompile(`^● (?:Ran \(|Ran \d+ commands?\b|Explored \d+ files?\b)`)
	codexProse   = regexp.MustCompile(`^• (?:(?:Everything|Something|Nothing|Anything)\b|[A-Z][a-z]*ing (?:is|are|was|were)\b|[A-Z][a-z]*ing .*\w\.$|.*\w(?:\.\.\.|…) \S)`)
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
		return "", "", m[1] + m[2]
	}
	if m := working.FindStringSubmatch(row); m != nil {
		return "", "", draftNoise.ReplaceAllString(m[1]+m[2], "")
	}
	return "", "", ""
}

// streamDraft polls the crew's screen and pushes stoppable draft bubbles to
// Telegram until ctx is cancelled by Awareness.
func (r *Relay) streamDraft(ctx context.Context, thread, id int64, crew string, poke <-chan struct{}) {
	tick := time.NewTicker(r.aware.draftEvery)
	defer tick.Stop()
	for {
		text := ""
		if screen, err := r.aware.yard.SessionScreen(ctx, crew); err == nil {
			text = lastLine(screen)
		}
		unlock, err := r.LockThreadPost(ctx, thread)
		if err != nil {
			return
		}
		// Settlement can cancel this stream while it waits for the lock.
		if ctx.Err() != nil {
			unlock()
			return
		}
		// Once dispatched, let the request reach a verdict before a reply
		// posts. The Telegram client still bounds the request by its timeout.
		err = r.bot.SendMessageDraft(context.WithoutCancel(ctx), tg.SendMessageDraftParams{ChatID: r.cfg.Bot.ChatID, DraftID: id,
			MessageThreadID: thread, Text: text, CanStop: r.aware.CrewWorking(crew)})
		unlock()
		if err != nil && ctx.Err() == nil {
			r.log.Info("relay: draft not shown", "thread", thread, "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-poke:
		}
	}
}
