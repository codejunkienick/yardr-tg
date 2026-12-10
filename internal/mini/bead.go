package mini

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"yardr-tg/internal/cards"
	"yardr-tg/internal/yard"
)

var (
	beadIDRE           = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	movedHistoryRE     = regexp.MustCompile(`^moved from ([^\s(]+) to ([^\s(]+)(?: \(([^)]+)\))?$`)
	errRedirectRefused = errors.New("mini: redirects refused")
)

const (
	maxLocalReadBytes = 4 << 20
	maxActionBody     = 4 << 10
)

type localBeadPage struct {
	Bead     *yard.Bead      `json:"bead"`
	Working  bool            `json:"working"`
	ETA      *localLine      `json:"eta,omitempty"`
	Late     *localLine      `json:"late,omitempty"`
	Route    []string        `json:"route,omitempty"`
	Terminal []string        `json:"terminal,omitempty"`
	Notes    []yard.BeadNote `json:"notes"`
	Sessions []yard.Session  `json:"sessions"`
	History  []localHistory  `json:"history"`
}

type localLine struct {
	Line string `json:"line"`
}

type localHistory struct {
	Seq   uint64    `json:"seq"`
	At    time.Time `json:"at"`
	Kind  string    `json:"kind"`
	Actor string    `json:"actor"`
	Text  string    `json:"text"`
	Note  string    `json:"note,omitempty"`
	Tone  string    `json:"tone,omitempty"`
}

type beadDetailResponse struct {
	beadActions
	beadChanges
	ID       string         `json:"id"`
	Title    string         `json:"title"`
	Depot    string         `json:"depot,omitempty"`
	Stage    string         `json:"stage"`
	Status   string         `json:"status"`
	Revision string         `json:"revision,omitempty"`
	Hold     bool           `json:"hold,omitempty"`
	HeldBy   string         `json:"held_by,omitempty"`
	Working  bool           `json:"working,omitempty"`
	State    string         `json:"state"`
	ETA      string         `json:"eta,omitempty"`
	Late     string         `json:"late,omitempty"`
	Fallback bool           `json:"fallback,omitempty"`
	Asks     []beadAskItem  `json:"asks"`
	Stops    []timelineStop `json:"stops"`
	Media    []mediaItem    `json:"media"`
}

type beadAskItem struct {
	DefaultAt  *time.Time `json:"default_at,omitempty"`
	AnsweredAt *time.Time `json:"answered_at,omitempty"`
	CardID     string     `json:"card_id"`
	Ask        uint64     `json:"ask"`
	Asker      string     `json:"asker,omitempty"`
	Question   string     `json:"question,omitempty"`
	Since      time.Time  `json:"since"`
}

type timelineStop struct {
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

func (s *Server) handleBead(w http.ResponseWriter, r *http.Request, id string) {
	if !beadIDRE.MatchString(id) {
		writeError(w, http.StatusBadRequest, "invalid bead id")
		return
	}
	if s.yard == nil {
		writeError(w, http.StatusServiceUnavailable, "yard unavailable")
		return
	}
	ctx := r.Context()
	view, viewErr := s.yard.Bead(ctx, id)
	if errors.Is(viewErr, yard.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}

	local, localNotFound := s.fetchLocalBead(ctx, id)
	if localNotFound && viewErr != nil {
		writeError(w, http.StatusNotFound, "not found")
		return
	}

	var (
		bead     *yard.Bead
		sessions []yard.Session
		route    []string
		terminal []string
		notes    []yard.BeadNote
		history  []localHistory
		working  bool
		etaLine  string
		lateLine string
		fallback bool
	)

	if local != nil && local.Bead != nil {
		bead = local.Bead
		sessions = local.Sessions
		route = local.Route
		terminal = local.Terminal
		notes = local.Notes
		history = local.History
		working = local.Working
		if local.ETA != nil {
			etaLine = local.ETA.Line
		}
		if local.Late != nil {
			lateLine = local.Late.Line
		}
	} else {
		fallback = true
		var err error
		bead, err = s.yard.GetBead(ctx, id)
		if errors.Is(err, yard.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not found")
			return
		}
		if err != nil {
			s.log.Warn("mini: fallback GetBead failed", "bead", id, "err", err)
			writeError(w, http.StatusServiceUnavailable, "yard unavailable")
			return
		}
		if ss, err := s.yard.ListSessions(ctx, yard.SessionFilter{All: true, Bead: id}); err == nil {
			sessions = ss
		}
		if ns, err := s.yard.NextStages(ctx, id); err == nil && ns != nil {
			route = append([]string{bead.Stage}, ns.Stages...)
		}
		working = hasActiveSession(sessions)
	}

	now := s.now()
	asks := s.beadAsks(id, view, bead.Status == "open", now)
	blocking := slices.ContainsFunc(asks, func(a beadAskItem) bool {
		return a.DefaultAt == nil && a.AnsweredAt == nil
	})
	var moves []yard.BeadMove
	var attachments []yard.BeadNote
	if view != nil {
		moves = view.Moves
		if viewErr == nil && view.ID == id {
			attachments = view.Notes
		}
		if view.Notes != nil {
			notes = view.Notes
		}
		if !working && view.Now != nil && view.Now.Session != nil && view.Now.Session.State == "running" {
			working = true
		}
	}

	depot := ""
	if bead.Depot != nil {
		depot = *bead.Depot
	}
	stops := buildTimeline(bead, route, terminal, moves, sessions, notes, history, blocking, working, now)
	state := currentBeadState(bead, blocking, working, stops)
	var actions beadActions
	var changes beadChanges
	revision := bead.Revision
	if viewErr == nil && view != nil && view.ID == id && bead.ID == id {
		actions, revision = s.beadActions(ctx, bead)
		changes = s.beadChanges(ctx, id, depot)
	}
	writeJSON(w, http.StatusOK, beadDetailResponse{
		beadActions: actions,
		beadChanges: changes,
		ID:          bead.ID,
		Title:       bead.Title,
		Depot:       depot,
		Stage:       bead.Stage,
		Status:      bead.Status,
		Revision:    revision,
		Hold:        bead.Hold,
		HeldBy:      bead.HeldBy,
		Working:     working,
		State:       state,
		ETA:         etaLine,
		Late:        lateLine,
		Fallback:    fallback,
		Asks:        asks,
		Stops:       stops,
		Media:       beadMedia(attachments),
	})
}

func (s *Server) fetchLocalBead(ctx context.Context, id string) (*localBeadPage, bool) {
	if s.localReadURL == "" || s.localClient == nil {
		return nil, false
	}
	target := strings.TrimRight(s.localReadURL, "/") + "/beads/" + url.PathEscape(id)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, false
	}
	req.Header.Set("Accept", "application/json")
	resp, err := s.localClient.Do(req)
	if err != nil {
		s.log.Warn("mini: local_read_url fetch failed; using yard.sock fallback", "bead", id, "reason", localReadFailureKind(err))
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, true
	}
	if resp.StatusCode != http.StatusOK {
		s.log.Warn("mini: local_read_url non-200; using yard.sock fallback", "bead", id, "status", resp.StatusCode)
		return nil, false
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxLocalReadBytes))
	if err != nil {
		return nil, false
	}
	var page localBeadPage
	if err := json.Unmarshal(raw, &page); err != nil || page.Bead == nil {
		s.log.Warn("mini: local_read_url decode failed; using yard.sock fallback", "bead", id)
		return nil, false
	}
	return &page, false
}

func (s *Server) beadAsks(beadID string, view *yard.BeadView, open bool, now time.Time) []beadAskItem {
	if view == nil || view.ID != beadID || s.yard == nil {
		return []beadAskItem{}
	}
	actor := s.yard.Actor()
	if actor == "" {
		return []beadAskItem{}
	}
	asks := make([]beadAskItem, 0, len(view.Asks))
	for _, a := range view.Asks {
		recent := open && a.State == "answered" && yard.RecentDefault(a.ByDefault, a.AnsweredAt, now)
		if (a.State != yard.CardOpen && !recent) || a.To != actor {
			continue
		}
		if !(yard.Card{Topic: view.Topic, Asker: a.Asker}).Matches(s.cardFilter) {
			continue
		}
		item := beadAskItem{
			CardID:   cards.AskCardID(beadID, a.Ask),
			Ask:      a.Ask,
			Asker:    a.Asker,
			Question: a.Question,
			Since:    a.Since,
		}
		switch {
		case recent:
			item.AnsweredAt = a.AnsweredAt
		case len(a.Default) > 0:
			item.DefaultAt = a.DefaultAt
		}
		asks = append(asks, item)
	}
	return asks
}

func localReadFailureKind(err error) string {
	switch {
	case errors.Is(err, errRedirectRefused):
		return "redirect_refused"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout"
	}
	return "request_failed"
}

func (s *Server) handleOpenAsk(w http.ResponseWriter, r *http.Request, id string) {
	if !beadIDRE.MatchString(id) {
		writeError(w, http.StatusBadRequest, "invalid bead id")
		return
	}
	if s.yard == nil || s.cards == nil {
		writeError(w, http.StatusServiceUnavailable, "cards unavailable")
		return
	}
	var reqBody struct {
		CardID string `json:"card_id"`
	}
	if !readAction(w, r, &reqBody, true) {
		return
	}
	view, err := s.yard.Bead(r.Context(), id)
	if errors.Is(err, yard.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil {
		s.log.Warn("mini: open-ask bead read failed", "bead", id, "err", err)
		writeError(w, http.StatusServiceUnavailable, "yard unavailable")
		return
	}
	var cardID string
	for _, a := range s.beadAsks(id, view, reqBody.CardID != "", s.now()) {
		if reqBody.CardID != "" && reqBody.CardID != a.CardID {
			continue
		}
		if a.AnsweredAt != nil {
			bead, err := s.yard.GetBead(r.Context(), id)
			if err != nil && !errors.Is(err, yard.ErrNotFound) {
				writeError(w, http.StatusServiceUnavailable, "yard unavailable")
				return
			}
			if bead == nil || bead.ID != id || bead.Status != "open" {
				break
			}
		}
		cardID = a.CardID
		break
	}
	if cardID == "" {
		writeError(w, http.StatusNotFound, "no open ask")
		return
	}
	pub, err := s.cards.Resurface(r.Context(), cardID)
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "card_id": cardID, "message_id": pub.MessageID})
	case errors.Is(err, cards.ErrNoCard), errors.Is(err, cards.ErrNotOpen):
		writeError(w, http.StatusNotFound, "no open ask")
	case errors.Is(err, cards.ErrUnconfirmed):
		writeError(w, http.StatusConflict, "card send unconfirmed")
	default:
		s.log.Warn("mini: resurface card failed", "bead", id, "card", cardID, "err", err)
		writeError(w, http.StatusBadGateway, "resurface failed")
	}
}

type stageMove struct {
	from, to string
	at       time.Time
	outcome  string
	note     string
}

type visit struct {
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
