package mini

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"yardr-tg/internal/yard"
)

var movedHistoryRE = regexp.MustCompile(`^moved from ([^\s(]+) to ([^\s(]+)(?: \(([^)]+)\))?$`)

type timelineStop struct {
	RouteName   string     `json:"route_name,omitempty"`
	Stage       string     `json:"stage"`
	Label       string     `json:"label"`
	Attempt     int        `json:"attempt"`
	Status      string     `json:"status"`
	Tone        string     `json:"tone"`
	Terminal    bool       `json:"terminal,omitempty"`
	Model       string     `json:"model,omitempty"`
	DurationSec int64      `json:"duration_sec,omitempty"`
	Outcome     string     `json:"outcome,omitempty"`
	Error       string     `json:"error,omitempty"`
	Notes       []stopNote `json:"notes,omitempty"`
}

type stopNote struct {
	Author string    `json:"author,omitempty"`
	Text   string    `json:"text"`
	At     time.Time `json:"at,omitempty"`
}

type stageMove struct {
	from, to string
	at       time.Time
	outcome  string
	note     string
}

type visit struct {
	routeName string
	stage     string
	enteredAt time.Time
	exitedAt  time.Time
	outcome   string
	moveNote  string
	sessions  []yard.Session
	notes     []stopNote
}

func buildTimeline(
	bead *yard.Bead,
	route, terminal []string,
	moves []yard.BeadMove,
	sessions []yard.Session,
	notes []yard.BeadNote,
	history []localHistory,
	routes []yard.RouteEvent,
	blockingAsk bool,
	working bool,
	now time.Time,
) []timelineStop {
	transitions := extractTransitions(moves, history)
	orderedSessions := slices.Clone(sessions)
	slices.SortFunc(orderedSessions, func(a, b yard.Session) int {
		return a.StartedAt.Compare(b.StartedAt)
	})

	var visits []visit
	if len(transitions) > 0 {
		visits = append(visits, visit{
			stage:     transitions[0].from,
			enteredAt: bead.CreatedAt,
			exitedAt:  transitions[0].at,
			outcome:   transitions[0].outcome,
			moveNote:  transitions[0].note,
		})
		for i, tr := range transitions {
			v := visit{stage: tr.to, enteredAt: tr.at}
			if i+1 < len(transitions) {
				v.exitedAt = transitions[i+1].at
				v.outcome = transitions[i+1].outcome
				v.moveNote = transitions[i+1].note
			}
			visits = append(visits, v)
		}
	} else {
		for _, sess := range orderedSessions {
			if sess.Stage == "" {
				continue
			}
			if n := len(visits); n > 0 && visits[n-1].stage == sess.Stage {
				if sess.EndedAt != nil {
					visits[n-1].exitedAt = *sess.EndedAt
				}
				continue
			}
			v := visit{stage: sess.Stage, enteredAt: sess.StartedAt}
			if sess.EndedAt != nil {
				v.exitedAt = *sess.EndedAt
			}
			visits = append(visits, v)
		}
	}

	if len(visits) == 0 {
		visits = append(visits, visit{stage: bead.Stage, enteredAt: bead.CreatedAt})
	} else if bead.Stage != "" && visits[len(visits)-1].stage != bead.Stage {
		if visits[len(visits)-1].exitedAt.IsZero() {
			visits[len(visits)-1].exitedAt = bead.UpdatedAt
		}
		visits = append(visits, visit{stage: bead.Stage, enteredAt: bead.UpdatedAt})
	}

	// Attach sessions to the matching visit window.
	for _, sess := range orderedSessions {
		idx := matchSessionVisit(visits, sess)
		if idx >= 0 {
			visits[idx].sessions = append(visits[idx].sessions, sess)
		}
	}

	// Drop leading backlog visit when the bead moved past backlog with no session there.
	if len(visits) > 1 && visits[0].stage == "backlog" && len(visits[0].sessions) == 0 {
		visits = visits[1:]
	}

	// A claim identifies a session. Waits have only the stage and time.
	// Use the last decision of each visit, including a later unnamed one.
	for _, r := range routes {
		idx := -1
		if r.Session != "" {
			idx = slices.IndexFunc(visits, func(v visit) bool {
				return slices.ContainsFunc(v.sessions, func(s yard.Session) bool { return s.ID == r.Session })
			})
		} else {
			// A wait just after a move belongs to the new stage.
			for i, v := range slices.Backward(visits) {
				if !r.At.Before(v.enteredAt) || r.At.IsZero() {
					idx = i
					break
				}
			}
		}
		if idx >= 0 && visits[idx].stage == r.Stage {
			visits[idx].routeName = r.Label()
		}
	}

	// Attach plain notes and hold reasons to their visit window, excluding
	// structured ask/answer records (which may carry run arguments or values).
	for _, n := range notes {
		if n.Kind == "ask" || n.Kind == "answer" {
			continue
		}
		text := strings.TrimSpace(n.Text)
		if text == "" {
			continue
		}
		idx := matchTimeVisit(visits, n.At)
		visits[idx].notes = append(visits[idx].notes, stopNote{Author: n.Author, Text: clampText(text, 1200), At: n.At})
	}
	for _, h := range history {
		if h.Kind != "held" || strings.TrimSpace(h.Note) == "" {
			continue
		}
		idx := matchTimeVisit(visits, h.At)
		if !hasNoteText(visits[idx].notes, h.Note) {
			visits[idx].notes = append(visits[idx].notes, stopNote{Author: h.Actor, Text: clampText(h.Note, 600), At: h.At})
		}
	}

	attempts := map[string]int{}
	stops := make([]timelineStop, 0, len(visits)+len(route))
	closed := bead.Status == "closed"
	for i, v := range visits {
		attempts[v.stage]++
		att := attempts[v.stage]
		label := v.stage
		if att > 1 {
			label = fmt.Sprintf("%s (attempt %d)", v.stage, att)
		}
		isCurrent := !closed && i == len(visits)-1
		model, durSec, sessErr := summarizeSessions(v.sessions, now)
		if durSec == 0 {
			end := v.exitedAt
			if end.IsZero() && isCurrent {
				end = now
			}
			if !v.enteredAt.IsZero() && !end.IsZero() && end.After(v.enteredAt) {
				durSec = int64(end.Sub(v.enteredAt).Seconds())
			}
		}
		stopNotes := slices.Clone(v.notes)
		if v.moveNote != "" && !hasNoteText(stopNotes, v.moveNote) {
			stopNotes = append(stopNotes, stopNote{Text: clampText(v.moveNote, 600), At: v.exitedAt})
		}
		status, tone := "completed", "done"
		if sessErr != "" {
			tone = "fault"
		}
		if isCurrent {
			status = "current"
			switch {
			case bead.Hold || sessErr != "":
				tone = "fault"
			case blockingAsk:
				tone = "wait"
			case working:
				tone = "run"
			default:
				tone = "idle"
			}
		}
		outcome := v.outcome
		if outcome == "" && closed && i == len(visits)-1 {
			outcome = "closed"
		}
		stops = append(stops, timelineStop{
			Stage:       v.stage,
			RouteName:   v.routeName,
			Label:       label,
			Attempt:     att,
			Status:      status,
			Tone:        tone,
			Model:       model,
			DurationSec: durSec,
			Outcome:     outcome,
			Error:       sessErr,
			Notes:       stopNotes,
		})
	}

	if !closed {
		if idx := slices.Index(route, bead.Stage); idx >= 0 {
			termSet := map[string]bool{}
			for _, t := range terminal {
				termSet[t] = true
			}
			if len(termSet) == 0 && len(route) > 1 {
				termSet[route[len(route)-1]] = true
			}
			for _, st := range route[idx+1:] {
				if attempts[st] > 0 && !termSet[st] {
					continue
				}
				stops = append(stops, timelineStop{
					Stage:    st,
					Label:    st,
					Attempt:  1,
					Status:   "upcoming",
					Tone:     "upcoming",
					Terminal: termSet[st],
				})
			}
		}
	}
	return stops
}

func extractTransitions(moves []yard.BeadMove, history []localHistory) []stageMove {
	var histMoves []stageMove
	for _, h := range history {
		if h.Kind != "advanced" {
			continue
		}
		m := movedHistoryRE.FindStringSubmatch(strings.TrimSpace(h.Text))
		if m == nil {
			continue
		}
		histMoves = append(histMoves, stageMove{from: m[1], to: m[2], at: h.At, outcome: m[3], note: strings.TrimSpace(h.Note)})
	}
	if len(moves) == 0 {
		return histMoves
	}
	out := make([]stageMove, 0, len(moves))
	used := make([]bool, len(histMoves))
	for _, mv := range moves {
		sm := stageMove{from: mv.From, to: mv.To, at: mv.At, outcome: mv.Outcome}
		for j, hm := range histMoves {
			if !used[j] && hm.from == mv.From && hm.to == mv.To {
				used[j] = true
				if sm.outcome == "" {
					sm.outcome = hm.outcome
				}
				sm.note = hm.note
				break
			}
		}
		out = append(out, sm)
	}
	return out
}

func matchSessionVisit(visits []visit, sess yard.Session) int {
	// Prefer a visit of the same stage whose window contains sess.StartedAt.
	for i, v := range visits {
		if v.stage != sess.Stage {
			continue
		}
		afterStart := v.enteredAt.IsZero() || !sess.StartedAt.Before(v.enteredAt.Add(-2*time.Second))
		beforeEnd := v.exitedAt.IsZero() || !sess.StartedAt.After(v.exitedAt.Add(2*time.Second))
		if afterStart && beforeEnd {
			return i
		}
	}
	// Fallback: first matching stage visit without a session yet, else last matching stage visit.
	last := -1
	for i, v := range visits {
		if v.stage != sess.Stage {
			continue
		}
		if len(v.sessions) == 0 {
			return i
		}
		last = i
	}
	return last
}

func matchTimeVisit(visits []visit, at time.Time) int {
	if len(visits) == 0 {
		return 0
	}
	if at.IsZero() {
		return len(visits) - 1
	}
	for i, v := range visits {
		beforeEnd := v.exitedAt.IsZero() || !at.After(v.exitedAt.Add(2*time.Second))
		if beforeEnd {
			return i
		}
	}
	return len(visits) - 1
}

func summarizeSessions(sessions []yard.Session, now time.Time) (string, int64, string) {
	var model, errText string
	var total time.Duration
	for _, s := range sessions {
		if m := shortModel(s.Model, s.Kind, s.Group); m != "" {
			model = m
		}
		if s.Error != nil && strings.TrimSpace(*s.Error) != "" {
			errText = strings.TrimSpace(*s.Error)
		}
		if !s.StartedAt.IsZero() {
			end := now
			if s.EndedAt != nil {
				end = *s.EndedAt
			}
			if end.After(s.StartedAt) {
				total += end.Sub(s.StartedAt)
			}
		}
	}
	return model, int64(total.Seconds()), errText
}

func hasActiveSession(sessions []yard.Session) bool {
	for _, s := range sessions {
		if !s.Stopped && s.EndedAt == nil && (s.State == "running" || s.State == "working" || s.State == "active" || s.State == "") {
			return true
		}
	}
	return false
}

func currentBeadState(bead *yard.Bead, blockingAsk bool, working bool, stops []timelineStop) string {
	if bead.Status == "closed" {
		return "closed"
	}
	for _, st := range stops {
		if st.Status == "current" {
			return st.Tone
		}
	}
	switch {
	case bead.Hold:
		return "fault"
	case blockingAsk:
		return "wait"
	case working:
		return "run"
	default:
		return "idle"
	}
}

func hasNoteText(notes []stopNote, text string) bool {
	want := strings.TrimSpace(text)
	for _, n := range notes {
		if strings.TrimSpace(n.Text) == want {
			return true
		}
	}
	return false
}

func clampText(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return strings.TrimSpace(string(runes[:maxLen])) + "…"
}
