package mini

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"time"

	"yardr-tg/internal/yard"
)

const (
	// crewLimit caps the roster rows one read carries.
	crewLimit = 64
	// lineNameMax bounds a crew name used as an exact selector.
	lineNameMax  = 64
	crewModelMax = 64
)

// crewResponse is the paired roster read. Partial means native rows were
// left out because their identity was unusable; Limited means rows past
// crewLimit were cut.
type crewResponse struct {
	Members []crewMember `json:"members"`
	Limited bool         `json:"limited"`
	Partial bool         `json:"partial"`
}

// crewMember is the allowlisted view of one roster row: never the native
// config, handle, directory, identities or conversation sessions.
type crewMember struct {
	NudgeStalled bool       `json:"nudge_stalled,omitempty"`
	LoginScreen  bool       `json:"login_screen,omitempty"`
	LoginLed     bool       `json:"login_led,omitempty"`
	Name         string     `json:"name"`
	Enabled      bool       `json:"enabled"`
	State        string     `json:"state"`
	Status       string     `json:"status,omitempty"`
	StartedAt    *time.Time `json:"started_at,omitempty"`
	Model        string     `json:"model,omitempty"`
	ModelSource  string     `json:"model_source,omitempty"`
	ContextPct   *int       `json:"context_pct,omitempty"`
	ContextAt    *time.Time `json:"context_at,omitempty"`
	LineKey      string     `json:"line_key,omitempty"`
}

// exactLineName reports whether name can select a line exactly: nonempty,
// bounded, not credential-bearing in its original or normalized form, and
// unchanged by normalization. A clipped, rewritten or withheld name never
// selects anything.
func exactLineName(name string, hasSecret func(string) bool) bool {
	if name == "" || len(name) > lineNameMax {
		return false
	}
	got, withheld := sanitizeInboxText(name, lineNameMax, false, hasSecret)
	return !withheld && got == name
}

func (s *Server) handleCrew(w http.ResponseWriter, r *http.Request) {
	if s.yard == nil {
		writeError(w, http.StatusServiceUnavailable, "yard unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), inboxReadTimeout)
	defer cancel()
	crew, err := s.yard.Crew(ctx)
	if err != nil {
		s.log.Warn("mini: crew read failed")
		writeError(w, http.StatusServiceUnavailable, "yard unavailable")
		return
	}
	writeJSON(w, http.StatusOK, s.projectCrew(crew))
}

// projectCrew keeps native order. Duplicate or unusable names are dropped
// and mark the answer partial.
func (s *Server) projectCrew(crew []yard.CrewMember) crewResponse {
	resp := crewResponse{Members: []crewMember{}}
	names := crewNameCounts(crew)
	seen := make(map[string]bool, len(crew))
	for _, m := range crew {
		if !exactLineName(m.Name, s.hasSecret) || seen[m.Name] {
			resp.Partial = true
			continue
		}
		seen[m.Name] = true
		if len(resp.Members) == crewLimit {
			resp.Limited = true
			continue
		}
		resp.Members = append(resp.Members, s.projectCrewMember(m, names[m.Name] == 1))
	}
	return resp
}

// projectCrewMember keys only a line handleCrewScreen would read: unique
// is whether the roster carries m's name once.
func (s *Server) projectCrewMember(m yard.CrewMember, unique bool) crewMember {
	out := crewMember{Name: m.Name, Enabled: m.Enabled, State: "unknown"}
	switch m.State {
	case "running", "stopped", "failed":
		out.State = m.State
	}
	model, source := m.Model, "configured"
	if out.State == "running" {
		out.NudgeStalled = m.Handle.NudgeStalled()
		out.LoginScreen, out.LoginLed = m.LoginScreen, m.LoginLed
		out.Status = "unknown"
		switch m.Status {
		case "working", "blocked", "idle":
			out.Status = m.Status
		}
		if m.StartedAt != nil && !m.StartedAt.IsZero() {
			out.StartedAt = m.StartedAt
		}
		if m.Launch != nil && m.Launch.Model != "" {
			model, source = m.Launch.Model, "live"
		}
		// A reading belongs to this start: one from before it is stale.
		if m.ContextAt != nil && !m.ContextAt.IsZero() && m.ContextPct >= 0 &&
			(out.StartedAt == nil || !m.ContextAt.Before(*out.StartedAt)) {
			pct := m.ContextPct
			out.ContextPct, out.ContextAt = &pct, m.ContextAt
		}
		if _, _, ok := lineTarget(m, s.hasSecret); ok && unique {
			out.LineKey = s.lineKey(m.Name, m.Generation)
		}
	}
	if clean, withheld := sanitizeInboxText(model, crewModelMax, false, s.hasSecret); clean != "" && !withheld {
		out.Model, out.ModelSource = clean, source
	}
	return out
}

// lineKey is an opaque per-start handle for one line session. It is keyed
// with a server-derived secret, so it reveals neither the generation nor
// anything a caller could replay outside an authorized request.
func (s *Server) lineKey(name, generation string) string {
	mac := hmac.New(sha256.New, s.key[:])
	mac.Write([]byte("mini-line\x00" + name + "\x00" + generation))
	return hex.EncodeToString(mac.Sum(nil)[:16])
}
