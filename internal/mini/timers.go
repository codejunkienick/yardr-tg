package mini

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"yardr-tg/internal/yard"
)

const (
	// timersLimit caps the rows one read carries: the earliest, as the
	// yard orders them.
	timersLimit = 100
	// timerReasonMax keeps a native reason whole (yardr MaxTimerReason is
	// 1 KiB, so never more runes than that).
	timerReasonMax = 1 << 10
	timerEveryMax  = 32
)

// timersResponse is the paired timers read. Partial means native rows were
// left out because a field was unusable; Limited means rows past
// timersLimit were cut.
type timersResponse struct {
	Items   []timerItem `json:"items"`
	Limited bool        `json:"limited"`
	Partial bool        `json:"partial"`
}

// timerItem is the allowlisted view of one live timer. Reason is the one
// safe text for both summary and disclosure; ReasonHidden says a reason
// was there and was withheld.
type timerItem struct {
	ID           string       `json:"id"`
	By           string       `json:"by"`
	To           string       `json:"to"`
	ToUser       bool         `json:"to_user"`
	Due          time.Time    `json:"due"`
	Every        string       `json:"every,omitempty"`
	Ends         *time.Time   `json:"ends,omitempty"`
	Unless       *timerUnless `json:"unless,omitempty"`
	Reason       string       `json:"reason,omitempty"`
	ReasonHidden bool         `json:"reason_hidden,omitempty"`
}

// timerUnless is what drops the timer before it fires: DropsWhen is
// "closed" (the bead closes) without a stage, "reached_or_closed" (the bead
// reaches or passes Stage, or closes) with one.
type timerUnless struct {
	Bead      string `json:"bead"`
	Stage     string `json:"stage,omitempty"`
	DropsWhen string `json:"drops_when"`
}

func (s *Server) handleTimers(w http.ResponseWriter, r *http.Request) {
	if s.yard == nil {
		writeError(w, http.StatusServiceUnavailable, "yard unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), inboxReadTimeout)
	defer cancel()
	timers, err := s.yard.Timers(ctx, "")
	if err != nil {
		s.log.Warn("mini: timers read failed")
		writeError(w, http.StatusServiceUnavailable, "yard unavailable")
		return
	}
	writeJSON(w, http.StatusOK, s.projectTimers(timers))
}

// projectTimers keeps the yard's order. A row with an unusable field or a
// repeated id is dropped and marks the answer partial: never shown with
// the field blanked, so an unreadable condition cannot read as none.
func (s *Server) projectTimers(timers []yard.Timer) timersResponse {
	resp := timersResponse{Items: []timerItem{}}
	seen := make(map[string]bool, len(timers))
	for _, t := range timers {
		item, ok := s.projectTimer(t)
		if !ok || seen[t.ID] {
			resp.Partial = true
			continue
		}
		seen[t.ID] = true
		if len(resp.Items) == timersLimit {
			resp.Limited = true
			continue
		}
		resp.Items = append(resp.Items, item)
	}
	return resp
}

func (s *Server) projectTimer(t yard.Timer) (timerItem, bool) {
	for _, name := range []string{t.ID, t.By, t.To} {
		if !exactLineName(name, s.hasSecret) {
			return timerItem{}, false
		}
	}
	if t.Due.IsZero() || (t.Every != "" && !nativeSpan(t.Every)) || (t.Ends != nil && t.Ends.IsZero()) {
		return timerItem{}, false
	}
	item := timerItem{ID: t.ID, By: t.By, To: t.To, ToUser: t.ToUser, Due: t.Due, Every: t.Every, Ends: t.Ends}
	if u := t.Unless; u != nil {
		if !exactLineName(u.Bead, s.hasSecret) || (u.Stage != "" && !exactLineName(u.Stage, s.hasSecret)) {
			return timerItem{}, false
		}
		item.Unless = &timerUnless{Bead: u.Bead, Stage: u.Stage, DropsWhen: "closed"}
		if u.Stage != "" {
			item.Unless.DropsWhen = "reached_or_closed"
		}
	}
	item.Reason, item.ReasonHidden = sanitizeInboxText(t.Reason, timerReasonMax, false, s.hasSecret)
	return item, true
}

// nativeSpan reports whether every is a period as yardr spells one: whole
// days ("7d") or a positive Go duration ("1h30m").
func nativeSpan(every string) bool {
	if len(every) > timerEveryMax || every[0] < '0' || every[0] > '9' {
		return false
	}
	if days, ok := strings.CutSuffix(every, "d"); ok {
		n, err := strconv.Atoi(days)
		return err == nil && n >= 1
	}
	d, err := time.ParseDuration(every)
	return err == nil && d > 0
}
