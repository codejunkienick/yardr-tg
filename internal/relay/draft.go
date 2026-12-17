package relay

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/tg"
)

// Live drafts: while a topic has a message in flight, its crew session's
// last screen line streams into Telegram's draft bubble, with a stop button
// that interrupts the session. Awareness owns stream lifecycle and draft IDs.
const (
	draftEvery   = 4 * time.Second // inside Telegram's ~30s draft lifetime
	draftLineMax = 120
	draftTrailN  = 5         // breadcrumb lines kept in the thinking block
	maxDraftID   = 1<<31 - 1 // top of Telegram's positive 32-bit Integer range
)

var draftURL = regexp.MustCompile(`https?://[^\s)]+`)

const (
	draftSpinner = `(?:[\x{2800}-\x{28ff}✻✽✶✳✢·∴•◦*] ?)?`
	liveSpinner  = `[\x{2800}-\x{28ff}✻✽✶✳✢·∴◦*] ?`
	draftElapsed = `\d+(?:\.\d+)?[hms](?: \d+(?:\.\d+)?[hms])*`
)

var (
	working      = regexp.MustCompile(`^(?:` + draftSpinner + `(Working)$|` + liveSpinner + `(\p{Lu}\p{L}*ing\b.*(?:…|\.\.\.|esc to interrupt\)))$)`)
	agyCounter   = regexp.MustCompile(`^` + draftSpinner + `(Running [Cc]ommand(?::? *(?:` + draftElapsed + `|\d+(?:\.\d+)?)? *(?:…|\.\.\.)? *(?:` + draftElapsed + `|\d+(?:\.\d+)?)?)$)`)
	agyThought   = regexp.MustCompile(`^(?:[●○\x{2800}-\x{28ff}] )?((?:Thought for ` + draftElapsed + ` \(.+\)|(?:Thought|Thinking): .+))$`)
	agyThinking  = regexp.MustCompile(`^[\x{2800}-\x{28ff}] ?((?:\p{Lu}\p{L}*ing)\b.*(?:…|\.\.\.)(?: ` + draftElapsed + `)?)$`)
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
	lines := strings.Split(config.StripANSI(screen), "\n")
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
	// agy's live animated thinking line outranks its Running command
	// counter: as a thought it wins either way round, like other tools.
	if m := agyThinking.FindStringSubmatch(clean); m != nil {
		return "", m[1], m[1]
	}
	if m := working.FindStringSubmatch(clean); m != nil {
		return "", "", m[1] + m[2]
	}
	if m := working.FindStringSubmatch(row); m != nil {
		return "", "", draftNoise.ReplaceAllString(m[1]+m[2], "")
	}
	return "", "", ""
}

// addTrail appends lastLine's scrubbed rows to the breadcrumb trail, skipping
// repeats of the previous row, ignoring a batch the trail already ends with
// (an unchanged screen), and keeping the newest draftTrailN.
func addTrail(trail []string, line string) []string {
	var rows []string
	for _, l := range strings.Split(draftURL.ReplaceAllString(line, "…"), "\n") {
		if l != "" && (len(rows) == 0 || rows[len(rows)-1] != l) {
			rows = append(rows, l)
		}
	}
	if len(rows) == 0 || len(rows) <= len(trail) && slices.Equal(rows, trail[len(trail)-len(rows):]) {
		return trail
	}
	for _, l := range rows {
		if len(trail) == 0 || trail[len(trail)-1] != l {
			trail = append(trail, l)
		}
	}
	return trail[max(0, len(trail)-draftTrailN):]
}

// richDraft is the InputRichMessage carrying the trail as a thinking block.
func richDraft(trail []string, working bool) json.RawMessage {
	text := strings.Join(trail, "\n")
	if text == "" {
		text = "Working…"
	}
	type block struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		IsCompleted bool   `json:"is_completed"`
	}
	b, _ := json.Marshal(map[string]any{"blocks": []block{{"thinking", text, !working}}})
	return b
}

// permanent4xx reports a client error retrying cannot cure.
func permanent4xx(err error) bool {
	var api *tg.APIError
	return errors.As(err, &api) && api.Code >= 400 && api.Code < 500 && api.Code != 429
}

// draftLine extracts a live draft row after pre-clip secret filtering and
// URL scrubbing so neither rich drafts nor the plain-text fallback can leak
// credentials or raw URLs.
func draftLine(screen, tok string) string {
	// Scan the raw screen: stripping first can let an unterminated
	// escape swallow a credential's first bytes and blind detection.
	if config.HasSecret(screen, tok) {
		return ""
	}
	plain := config.StripANSI(screen)
	return draftURL.ReplaceAllString(lastLine(plain), "…")
}

// streamDraft polls the crew's screen and pushes stoppable draft bubbles to
// Telegram until ctx is cancelled by Awareness. The bubble is a rich thinking
// block of recent screen rows; a chat that refuses it gets plain text instead.
func (r *Relay) streamDraft(ctx context.Context, thread, id int64, crew string, poke <-chan struct{}) {
	tick := time.NewTicker(r.aware.draftEvery)
	defer tick.Stop()
	var trail []string
	plain := false
	for {
		line := ""
		if screen, err := r.aware.yard.SessionScreen(ctx, crew); err == nil {
			line = draftLine(screen, botToken(r.bot))
			trail = addTrail(trail, line)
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
		send, working := context.WithoutCancel(ctx), r.aware.CrewWorking(crew)
		if !plain {
			err = r.bot.SendRichMessageDraft(send, tg.SendRichMessageDraftParams{ChatID: r.cfg.Bot.ChatID, DraftID: id,
				MessageThreadID: thread, RichMessage: richDraft(trail, working), CanStop: working})
		}
		// Stay plain only once plain text got through where rich was refused.
		if plain || permanent4xx(err) {
			err = r.bot.SendMessageDraft(send, tg.SendMessageDraftParams{ChatID: r.cfg.Bot.ChatID, DraftID: id,
				MessageThreadID: thread, Text: line, CanStop: working})
			plain = err == nil
		}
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
