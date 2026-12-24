package mini

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"yardr-tg/internal/cards"
	"yardr-tg/internal/config"
	"yardr-tg/internal/i18n"
	"yardr-tg/internal/yard"
)

const defaultLimitsTimeout = 2 * time.Second

type homeResponse struct {
	Compute          *yard.ComputeStatus `json:"compute,omitempty"`
	Yard             string              `json:"yard"`
	Counts           homeCounts          `json:"counts"`
	Parcels          []parcelItem        `json:"parcels"`
	Lines            []depotLine         `json:"lines"`
	Quota            []quotaSummary      `json:"quota,omitempty"`
	MovesUnavailable bool                `json:"moves_unavailable,omitempty"`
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
	OpenAsk    bool          `json:"open_ask,omitempty"`
	AskNumber  uint64        `json:"ask_number,omitempty"`
	AskCount   int           `json:"ask_count,omitempty"`
	DefaultAt  *time.Time    `json:"default_at,omitempty"`
	ParkedMove bool          `json:"parked_move,omitempty"`
	Model      string        `json:"model,omitempty"`
	Remark     string        `json:"remark,omitempty"`
	Expected   string        `json:"expected,omitempty"`
	ETARank    *int          `json:"eta_rank,omitempty"`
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
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	var (
		board       *yard.FlowsBoard
		routing     lineRouting
		flowsErr    error
		openCards   []yard.Card
		cardsErr    error
		waiting     []yard.WaitingBead
		waitingErr  error
		arrivals    *yard.ArrivalBoard
		arrivalsErr error
		limits      *yard.Limits
		limitsErr   error
		wg          sync.WaitGroup
	)
	routing.operator = s.yard.Actor()
	wg.Add(7)
	go func() {
		defer wg.Done()
		gctx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		if groups, err := s.yard.Groups(gctx); err == nil {
			routing.groups = make(map[string]yard.Group, len(groups))
			for _, g := range groups {
				routing.groups[g.Name] = g
			}
		}
	}()
	go func() {
		defer wg.Done()
		rctx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		if rows, err := s.yard.Routes(rctx); err == nil {
			routing.routes = rows
		}
	}()
	go func() {
		defer wg.Done()
		board, flowsErr = s.yard.Flows(ctx)
		if flowsErr != nil {
			cancel()
		}
	}()
	go func() {
		defer wg.Done()
		openCards, cardsErr = s.yard.Cards(ctx, yard.CardsQuery{User: s.yard.Actor(), State: yard.CardOpen})
		if cardsErr != nil {
			cancel()
		}
	}()
	go func() {
		defer wg.Done()
		waiting, waitingErr = s.yard.Waiting(ctx)
	}()
	go func() {
		defer wg.Done()
		arrivals, arrivalsErr = s.yard.Arrivals(ctx)
	}()
	limitsTimeout := s.limitsTimeout
	if limitsTimeout <= 0 {
		limitsTimeout = defaultLimitsTimeout
	}
	go func() {
		defer wg.Done()
		lctx, lcancel := context.WithTimeout(ctx, limitsTimeout)
		defer lcancel()
		limits, limitsErr = s.yard.Limits(lctx, "", "")
	}()
	wg.Wait()

	if flowsErr != nil {
		s.log.Warn("mini: flows read failed", "err", flowsErr)
		writeError(w, http.StatusServiceUnavailable, "yard unavailable")
		return
	}
	if cardsErr != nil {
		s.log.Warn("mini: open cards read failed", "err", cardsErr)
		writeError(w, http.StatusServiceUnavailable, "yard unavailable")
		return
	}
	if waitingErr != nil {
		s.log.Warn("mini: waiting read failed", "err", waitingErr)
		waiting = nil
	}
	if arrivalsErr != nil {
		s.log.Warn("mini: arrivals read failed; keeping attention order", "err", arrivalsErr)
		arrivals = nil
	}
	if limitsErr != nil {
		s.log.Warn("mini: limits read failed", "err", limitsErr)
		limits = nil
	}
	resp := buildHome(s.yardName, board, routing, openCards, waiting, arrivals, s.cardFilter, s.cat)
	resp.Compute = yard.Compute(ctx)
	resp.Quota = buildQuota(limits)
	resp.MovesUnavailable = waitingErr != nil
	writeJSONWithETag(w, r, resp)
}

func buildHome(yardName string, board *yard.FlowsBoard, routing lineRouting, openCards []yard.Card, waiting []yard.WaitingBead, arrivals *yard.ArrivalBoard, filter config.CardFilter, cat *i18n.Catalog) homeResponse {
	asksByBead := map[string]yard.Card{}
	askCounts := map[string]int{}
	defaultsByBead := map[string]yard.Card{}
	movesByBead := map[string]yard.WaitingBead{}
	for _, row := range waiting {
		if row.Bead != "" && row.Revision != "" && len(row.Actions) > 0 {
			movesByBead[row.Bead] = row
		}
	}
	for _, c := range openCards {
		if c.Bead == "" || c.State != yard.CardOpen || !c.Matches(filter) || c.Kind == yard.CardKindMove || c.Kind == yard.CardKindPreview {
			continue
		}
		group := asksByBead
		if len(c.Default) > 0 && c.DefaultAt != nil {
			group = defaultsByBead
		} else {
			askCounts[c.Bead]++
		}
		if prev, exists := group[c.Bead]; !exists || (!c.Since.IsZero() && (prev.Since.IsZero() || c.Since.Before(prev.Since))) {
			group[c.Bead] = c
		}
	}

	etaRank := map[string]int{}
	if arrivals != nil {
		for i, row := range arrivals.Rows {
			if row.Bead != "" {
				if _, dup := etaRank[row.Bead]; !dup {
					etaRank[row.Bead] = i
				}
			}
		}
	}

	seen := map[string]bool{}
	var parcels []parcelItem
	add := func(depot, stage string, dots stageDots, b yard.FlowBead) {
		if b.Bead == "" || seen[b.Bead] {
			return
		}
		seen[b.Bead] = true
		askCard, blockingAsk := asksByBead[b.Bead]
		defaultAsk, hasDefault := defaultsByBead[b.Bead]
		if !blockingAsk {
			askCard = defaultAsk
		}
		move, hasMove := movesByBead[b.Bead]
		hasAsk := blockingAsk || hasDefault
		inBacklog := stage == "backlog"
		held := b.Hold || b.HeldBy != "" || b.Tone == "red"
		parkedMove := hasMove && stage == move.Stage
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
			OpenAsk:    blockingAsk,
			ParkedMove: parkedMove,
			Model:      shortModel(b.Model, b.Kind, b.Worker),
			Remark:     b.Remark,
			Expected:   cleanExpected(b.Expected),
			Since:      b.EnteredStageAt,
			StageDots:  dots,
			Filters:    parcelFilters{InTransit: inTransit, Moving: moving, YourTurn: yourTurn, Held: held},
		}
		if blockingAsk && askCounts[b.Bead] > 1 {
			p.AskCount = askCounts[b.Bead]
		}
		if !blockingAsk && hasDefault {
			p.DefaultAt = defaultAsk.DefaultAt
		}
		if rank, ok := etaRank[b.Bead]; ok {
			eta := rank
			p.ETARank = &eta
			p.Expected = cleanExpected(arrivals.Rows[rank].Expected)
		}
		if hasAsk {
			p.AskNumber = askCard.Ask
			if !askCard.Since.IsZero() {
				since := askCard.Since
				p.Since = &since
			}
		}
		switch {
		case blockingAsk:
			p.State, p.rank = "wait", 0
		case held:
			p.State, p.rank = "fault", 1
		case moving:
			p.State, p.rank = "run", 2
		case parkedMove || hasDefault:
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
						add(d.Name, st.Stage, dots, b)
					}
				}
			}
			for _, b := range d.Elsewhere {
				add(d.Name, movesByBead[b.Bead].Stage, stageDots{Total: 1, Current: 0}, b)
			}
		}
		for _, b := range board.Unassigned {
			add("", movesByBead[b.Bead].Stage, stageDots{Total: 1, Current: 0}, b)
		}
	}

	// Waiting and Cards can describe beads outside the Flows board.
	for beadID, row := range movesByBead {
		add(row.Depot, row.Stage, stageDots{Total: 1}, yard.FlowBead{Bead: beadID, Title: row.Title, EnteredStageAt: &row.Since})
	}
	for _, group := range []map[string]yard.Card{asksByBead, defaultsByBead} {
		for beadID, c := range group {
			depot := c.Depot
			if depot == "" {
				depot = c.Topic
			}
			title := c.BeadTitle
			if title == "" {
				title = cards.LocalizeCard(cat, &c).Title
			}
			add(depot, c.Stage, stageDots{Total: 1}, yard.FlowBead{Bead: beadID, Title: title})
		}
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
	return homeResponse{Yard: yardName, Counts: counts, Parcels: parcels, Lines: buildLines(board, asksByBead, routing)}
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
