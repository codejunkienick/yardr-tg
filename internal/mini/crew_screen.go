package mini

import (
	"context"
	"crypto/hmac"
	"errors"
	"net/http"
	"regexp"
	"time"

	"yardr-tg/internal/yard"
)

// crewScreenTimeout bounds every yard call of one line screen read.
const crewScreenTimeout = 3 * time.Second

// lineKeyRE is the one shape lineKey emits; anything else selects nothing.
var lineKeyRE = regexp.MustCompile(`^[0-9a-f]{32}$`)

// handleRefRE is the shape of a herdr agent name or pane id this read
// accepts off a line's handle; any other identity is unsupported.
var handleRefRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@/+-]{0,127}$`)

// crewScreenResponse is a line's terminal tail. Hidden says the screen was
// withheld for credential-like text, apart from a blank screen.
type crewScreenResponse struct {
	LineKey string `json:"line_key"`
	Lines   string `json:"lines"`
	Hidden  bool   `json:"hidden"`
}

// lineTarget is the herdr agent and pane of m's line session when m is a
// line the Mini may read: an exact name, enabled, running under a recorded
// generation, its handle naming both. Conversation sessions never count.
func lineTarget(m yard.CrewMember, hasSecret func(string) bool) (agent, pane string, ok bool) {
	if !m.Enabled || m.State != "running" || m.Generation == "" || !exactLineName(m.Name, hasSecret) {
		return "", "", false
	}
	agent, _ = m.Handle["agent"].(string)
	pane, _ = m.Handle["pane"].(string)
	if !handleRefRE.MatchString(agent) || !handleRefRE.MatchString(pane) {
		return "", "", false
	}
	return agent, pane, true
}

// sameLine reports whether now is still the line session was: the same
// enabled member running the same generation in the same agent and pane.
func sameLine(was, now yard.CrewMember, hasSecret func(string) bool) bool {
	a1, p1, ok1 := lineTarget(was, hasSecret)
	a2, p2, ok2 := lineTarget(now, hasSecret)
	return ok1 && ok2 && was.Name == now.Name && was.Generation == now.Generation && a1 == a2 && p1 == p2
}

// findLine is the one roster member whose eligible line session key names.
// A name the roster carries twice selects nothing.
func (s *Server) findLine(crew []yard.CrewMember, key string) (yard.CrewMember, bool) {
	names := crewNameCounts(crew)
	var found []yard.CrewMember
	for _, m := range crew {
		if _, _, ok := lineTarget(m, s.hasSecret); ok && names[m.Name] == 1 &&
			hmac.Equal([]byte(s.lineKey(m.Name, m.Generation)), []byte(key)) {
			found = append(found, m)
		}
	}
	if len(found) != 1 {
		return yard.CrewMember{}, false
	}
	return found[0], true
}

func crewNameCounts(crew []yard.CrewMember) map[string]int {
	n := make(map[string]int, len(crew))
	for _, m := range crew {
		n[m.Name]++
	}
	return n
}

// handleCrewScreen reads the screen of the one line session key names, by
// its recorded herdr agent, which the yard resolves to exactly one live
// session or refuses. The agent must name no session id, before and after
// the read, and the line must be unchanged after it; anything else is
// discarded. Names, agents and upstream errors are never logged or echoed.
func (s *Server) handleCrewScreen(w http.ResponseWriter, r *http.Request, key string) {
	unavailable := func() {
		s.log.Warn("mini: crew screen read failed")
		writeError(w, http.StatusServiceUnavailable, "yard unavailable")
	}
	if s.yard == nil {
		unavailable()
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), crewScreenTimeout)
	defer cancel()
	crew, err := s.yard.Crew(ctx)
	if err != nil {
		unavailable()
		return
	}
	line, ok := s.findLine(crew, key)
	if !ok {
		writeError(w, http.StatusNotFound, "no live line")
		return
	}
	agent, _, _ := lineTarget(line, s.hasSecret)
	if !s.agentNamesNoSession(ctx, agent) {
		unavailable()
		return
	}
	screen, err := s.yard.SessionScreen(ctx, agent)
	if errors.Is(err, yard.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no live line")
		return
	}
	if err != nil {
		unavailable()
		return
	}
	now, err := s.yard.GetCrew(ctx, line.Name)
	if errors.Is(err, yard.ErrNotFound) || (err == nil && !sameLine(line, *now, s.hasSecret)) {
		writeError(w, http.StatusNotFound, "no live line")
		return
	}
	if err != nil || !s.agentNamesNoSession(ctx, agent) {
		unavailable()
		return
	}
	lines, hidden := crewScreenTail(screen, s.hasSecret)
	writeJSON(w, http.StatusOK, crewScreenResponse{LineKey: key, Lines: lines, Hidden: hidden})
}

// agentNamesNoSession reports whether the yard positively has no session
// with id agent: SessionScreen resolves an id before an agent name.
func (s *Server) agentNamesNoSession(ctx context.Context, agent string) bool {
	_, err := s.yard.GetSession(ctx, agent)
	return errors.Is(err, yard.ErrNotFound)
}
