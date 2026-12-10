package mini

import (
	"cmp"
	"net/http"
	"slices"
	"strings"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/yard"
)

type homeResponse struct {
	Yard    string       `json:"yard"`
	Counts  homeCounts   `json:"counts"`
	Parcels []parcelItem `json:"parcels"`
}

type homeCounts struct {
	InTransit    int `json:"in_transit"`
	Moving       int `json:"moving"`
	YourTurn     int `json:"your_turn"`
	BlockingAsks int `json:"blocking_asks"`
	Held         int `json:"held"`
}

type stageDots struct {
	Total   int `json:"total"`
	Current int `json:"current"`
}

type parcelFilters struct {
	InTransit bool `json:"in_transit"`
	Moving    bool `json:"moving"`
	YourTurn  bool `json:"your_turn"`
	Held      bool `json:"held"`
}

type parcelItem struct {
	ID         string        `json:"id"`
	Title      string        `json:"title"`
	Depot      string        `json:"depot,omitempty"`
	Stage      string        `json:"stage"`
	State      string        `json:"state"`
	Working    bool          `json:"working,omitempty"`
	Held       bool          `json:"held,omitempty"`
	HeldBy     string        `json:"held_by,omitempty"`
	OpenAsk    bool          `json:"open_ask,omitempty"`
	AskCardID  string        `json:"ask_card_id,omitempty"`
	AskNumber  uint64        `json:"ask_number,omitempty"`
	ParkedMove bool          `json:"parked_move,omitempty"`
	Model      string        `json:"model,omitempty"`
	Remark     string        `json:"remark,omitempty"`
	Expected   string        `json:"expected,omitempty"`
	Since      *time.Time    `json:"since,omitempty"`
	StageDots  stageDots     `json:"stage_dots"`
	Filters    parcelFilters `json:"filters"`

	rank int
}

func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) {
	if s.yard == nil {
		writeError(w, http.StatusServiceUnavailable, "yard unavailable")
		return
	}
	board, err := s.yard.Flows(r.Context())
	if err != nil {
		s.log.Warn("mini: flows read failed", "err", err)
		writeError(w, http.StatusServiceUnavailable, "yard unavailable")
		return
	}
	openCards, err := s.yard.Cards(r.Context(), yard.CardsQuery{User: s.yard.Actor(), State: yard.CardOpen})
	if err != nil {
		s.log.Warn("mini: open cards read failed", "err", err)
		writeError(w, http.StatusServiceUnavailable, "yard unavailable")
		return
	}
	writeJSON(w, http.StatusOK, buildHome(s.yardName, board, openCards, s.cardFilter))
}

func buildHome(yardName string, board *yard.FlowsBoard, openCards []yard.Card, filter config.CardFilter) homeResponse {
	asksByBead := map[string]yard.Card{}
	movesByBead := map[string]bool{}
	for _, c := range openCards {
		if c.Bead == "" || !c.Matches(filter) {
			continue
		}
		if c.Kind == yard.CardKindMove {
			movesByBead[c.Bead] = true
			continue
		}
		if c.Kind == yard.CardKindPreview {
			continue
		}
		if prev, exists := asksByBead[c.Bead]; !exists || (!c.Since.IsZero() && (prev.Since.IsZero() || c.Since.Before(prev.Since))) {
			asksByBead[c.Bead] = c
		}
	}

	seen := map[string]bool{}
	var parcels []parcelItem
	add := func(depot, stage string, human bool, dots stageDots, b yard.FlowBead) {
		if b.Bead == "" || seen[b.Bead] {
			return
		}
		seen[b.Bead] = true
		askCard, hasAsk := asksByBead[b.Bead]
		inBacklog := stage == "backlog"
		held := b.Hold || b.HeldBy != "" || b.Tone == "red"
		parkedMove := !inBacklog && (movesByBead[b.Bead] || (human && !b.Working))
		inTransit := !inBacklog || held || hasAsk
		moving := b.Working
		yourTurn := hasAsk || parkedMove
		if !inTransit && !moving && !yourTurn && !held {
			return
		}
		p := parcelItem{
			ID:         b.Bead,
			Title:      b.Title,
			Depot:      depot,
			Stage:      stage,
			Working:    moving,
			Held:       held,
			HeldBy:     b.HeldBy,
			OpenAsk:    hasAsk,
			ParkedMove: parkedMove,
			Model:      shortModel(b.Model, b.Kind, b.Worker),
			Remark:     b.Remark,
			Expected:   cleanExpected(b.Expected),
			Since:      b.EnteredStageAt,
			StageDots:  dots,
			Filters:    parcelFilters{InTransit: inTransit, Moving: moving, YourTurn: yourTurn, Held: held},
		}
		if hasAsk {
			p.AskCardID = askCard.ID
			p.AskNumber = askCard.Ask
			if !askCard.Since.IsZero() {
				since := askCard.Since
				p.Since = &since
			}
		}
		switch {
		case hasAsk:
			p.State, p.rank = "wait", 0
		case held:
			p.State, p.rank = "fault", 1
		case moving:
			p.State, p.rank = "run", 2
		case parkedMove:
			p.State, p.rank = "idle", 3
		default:
			p.State, p.rank = "idle", 4
		}
		parcels = append(parcels, p)
	}

	if board != nil {
		for _, d := range board.Depots {
			for _, f := range d.Flows {
				for si, st := range f.Stages {
					dots := flowStageDots(f.Stages, si)
					for _, b := range st.Beads {
						add(d.Name, st.Stage, st.Human, dots, b)
					}
				}
			}
			for _, b := range d.Elsewhere {
				add(d.Name, "", false, stageDots{Total: 1, Current: 0}, b)
			}
		}
		for _, b := range board.Unassigned {
			add("", "", false, stageDots{Total: 1, Current: 0}, b)
		}
	}

	// Include any open ask whose bead was not returned in FlowsBoard.
	for beadID, c := range asksByBead {
		if seen[beadID] {
			continue
		}
		depot := c.Depot
		if depot == "" {
			depot = c.Topic
		}
		title := c.BeadTitle
		if title == "" {
			title = c.Title
		}
		add(depot, c.Stage, false, stageDots{Total: 1, Current: 0}, yard.FlowBead{Bead: beadID, Title: title})
	}

	slices.SortFunc(parcels, func(a, b parcelItem) int {
		if c := cmp.Compare(a.rank, b.rank); c != 0 {
			return c
		}
		if a.Since != nil && b.Since != nil {
			if c := a.Since.Compare(*b.Since); c != 0 {
				return c
			}
		} else if a.Since != nil {
			return -1
		} else if b.Since != nil {
			return 1
		}
		return cmp.Compare(a.ID, b.ID)
	})

	var counts homeCounts
	for _, p := range parcels {
		if p.Filters.InTransit {
			counts.InTransit++
		}
		if p.Filters.Moving {
			counts.Moving++
		}
		if p.Filters.YourTurn {
			counts.YourTurn++
		}
		if p.OpenAsk {
			counts.BlockingAsks++
		}
		if p.Filters.Held {
			counts.Held++
		}
	}
	if parcels == nil {
		parcels = []parcelItem{}
	}
	return homeResponse{Yard: yardName, Counts: counts, Parcels: parcels}
}

func flowStageDots(stages []yard.FlowsStage, current int) stageDots {
	if len(stages) == 0 || current < 0 || current >= len(stages) {
		return stageDots{Total: 1, Current: 0}
	}
	curStage := stages[current].Stage
	var visible []int
	seenTerminal := false
	for i, st := range stages {
		if st.Stage == "backlog" && curStage != "backlog" {
			continue
		}
		if seenTerminal && i != current {
			continue
		}
		visible = append(visible, i)
		if st.Terminal {
			seenTerminal = true
		}
	}
	pos := slices.Index(visible, current)
	if pos < 0 {
		return stageDots{Total: 1, Current: 0}
	}
	return stageDots{Total: len(visible), Current: pos}
}

func shortModel(model, kind, worker string) string {
	s := strings.TrimSpace(model)
	if s == "" {
		s = strings.TrimSpace(kind)
	}
	if s == "" {
		s = strings.TrimSpace(worker)
	}
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 && idx+1 < len(s) {
		s = s[idx+1:]
	}
	return s
}

func cleanExpected(v string) string {
	v = strings.TrimSpace(v)
	if v == "" || v == "—" || v == "-" {
		return ""
	}
	return v
}
