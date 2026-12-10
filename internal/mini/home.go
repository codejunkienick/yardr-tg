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
	Lines   []depotLine  `json:"lines"`
}

type lineSeats struct {
	Taken  int  `json:"taken"`
	Limit  int  `json:"limit"`
	Capped bool `json:"capped"`
}

type lineBead struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	State   string `json:"state"`
	Working bool   `json:"working,omitempty"`
	Held    bool   `json:"held,omitempty"`
	OpenAsk bool   `json:"open_ask,omitempty"`
}

type lineStage struct {
	Stage  string     `json:"stage"`
	Human  bool       `json:"human,omitempty"`
	Open   int        `json:"open"`
	Badges []string   `json:"badges,omitempty"`
	Beads  []lineBead `json:"beads"`
}

type lineBacklog struct {
	Count int        `json:"count"`
	Beads []lineBead `json:"beads"`
}

type lineLanding struct {
	Bead     string    `json:"bead"`
	Title    string    `json:"title"`
	LandedAt time.Time `json:"landed_at"`
}

type depotLine struct {
	Depot    string        `json:"depot"`
	Seats    lineSeats     `json:"seats"`
	Badges   []string      `json:"badges,omitempty"`
	Stages   []lineStage   `json:"stages,omitempty"`
	Backlog  lineBacklog   `json:"backlog"`
	Landings []lineLanding `json:"landings,omitempty"`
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
	Revision   string        `json:"revision,omitempty"`
	Moves      []yard.Move   `json:"moves,omitempty"`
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
	waiting, err := s.yard.Waiting(r.Context())
	if err != nil {
		s.log.Warn("mini: waiting read failed", "err", err)
	}
	arrivals, err := s.yard.Arrivals(r.Context())
	if err != nil {
		s.log.Warn("mini: arrivals read failed; keeping attention order", "err", err)
		arrivals = nil
	}
	writeJSON(w, http.StatusOK, buildHome(s.yardName, board, openCards, waiting, arrivals, s.cardFilter))
}

func buildHome(yardName string, board *yard.FlowsBoard, openCards []yard.Card, waiting []yard.WaitingBead, arrivals *yard.ArrivalBoard, filter config.CardFilter) homeResponse {
	asksByBead := map[string]yard.Card{}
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
			HeldBy:     b.HeldBy,
			OpenAsk:    blockingAsk,
			ParkedMove: parkedMove,
			Model:      shortModel(b.Model, b.Kind, b.Worker),
			Remark:     b.Remark,
			Expected:   cleanExpected(b.Expected),
			Since:      b.EnteredStageAt,
			StageDots:  dots,
			Filters:    parcelFilters{InTransit: inTransit, Moving: moving, YourTurn: yourTurn, Held: held},
		}
		if parkedMove {
			p.Moves, p.Revision = move.Actions, move.Revision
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
			p.AskCardID = askCard.ID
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
				title = c.Title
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
	return homeResponse{Yard: yardName, Counts: counts, Parcels: parcels, Lines: buildLines(board, asksByBead)}
}

// lineBadgeOrder keeps depot and stage badges stable: flow health first,
// then what waits on the operator.
var lineBadgeOrder = []string{"paused", "unrouted", "waits", "your_turn", "held"}

// buildLines projects the Lines tab from the same Flows snapshot the parcels
// use: per-depot seat sums over distinct routed groups (Taken is yard-wide
// per group on FlowsStage, so each group counts once), bottleneck badges,
// a folded backlog and the depot's 24h landings newest first.
func buildLines(board *yard.FlowsBoard, asksByBead map[string]yard.Card) []depotLine {
	lines := []depotLine{}
	if board == nil {
		return lines
	}
	for _, d := range board.Depots {
		line := depotLine{Backlog: lineBacklog{Beads: []lineBead{}}}
		line.Depot = d.Name
		seenGroup := map[string]bool{}
		seenBead := map[string]bool{}
		badgeSet := map[string]bool{}
		stageByName := map[string]int{}
		stageSets := map[string]map[string]bool{}
		landings := map[string]lineLanding{}
		take := func(b yard.FlowBead) (lineBead, bool) {
			if b.Bead == "" || seenBead[b.Bead] {
				return lineBead{}, false
			}
			seenBead[b.Bead] = true
			return toLineBead(b, asksByBead), true
		}
		for _, f := range d.Flows {
			for _, l := range f.Landings {
				if l.Bead == "" {
					continue
				}
				if prev, ok := landings[l.Bead]; !ok || l.LandedAt.After(prev.LandedAt) {
					landings[l.Bead] = lineLanding{Bead: l.Bead, Title: l.Title, LandedAt: l.LandedAt}
				}
			}
			for _, st := range f.Stages {
				if st.Group != "" && !seenGroup[st.Group] {
					seenGroup[st.Group] = true
					if st.Limit != nil {
						line.Seats.Capped = true
						line.Seats.Limit += *st.Limit
						if st.Taken != nil {
							line.Seats.Taken += *st.Taken
						}
					}
				}
				if len(st.Beads) == 0 {
					continue
				}
				if st.Stage == "backlog" {
					for _, b := range st.Beads {
						lb, ok := take(b)
						if !ok {
							continue
						}
						line.Backlog.Beads = append(line.Backlog.Beads, lb)
						if lb.OpenAsk {
							badgeSet["your_turn"] = true
						}
						if lb.Held {
							badgeSet["held"] = true
						}
					}
					continue
				}
				stage := lineStage{Stage: st.Stage, Human: st.Human}
				set := map[string]bool{}
				if st.Limit != nil && *st.Limit == 0 {
					set["paused"] = true
				}
				if st.Group == "" && st.Limit == nil && !st.Terminal {
					set["unrouted"] = true
				}
				full := st.Limit != nil && *st.Limit > 0 && st.Taken != nil && *st.Taken >= *st.Limit
				for _, b := range st.Beads {
					lb, ok := take(b)
					if !ok {
						continue
					}
					stage.Beads = append(stage.Beads, lb)
					if lb.OpenAsk {
						set["your_turn"] = true
					}
					if lb.Held {
						set["held"] = true
					}
					if full && !b.Working {
						set["waits"] = true
					}
				}
				if len(stage.Beads) == 0 {
					continue
				}
				stage.Open = len(stage.Beads)
				if idx, dup := stageByName[st.Stage]; dup {
					cur := &line.Stages[idx]
					cur.Human = cur.Human || stage.Human
					cur.Beads = append(cur.Beads, stage.Beads...)
					cur.Open = len(cur.Beads)
					for badge := range set {
						stageSets[st.Stage][badge] = true
						badgeSet[badge] = true
					}
					cur.Badges = orderedBadges(stageSets[st.Stage])
					continue
				}
				stage.Badges = orderedBadges(set)
				stageByName[st.Stage] = len(line.Stages)
				stageSets[st.Stage] = set
				for _, badge := range stage.Badges {
					badgeSet[badge] = true
				}
				line.Stages = append(line.Stages, stage)
			}
		}
		line.Backlog.Count = len(line.Backlog.Beads)
		for _, l := range landings {
			line.Landings = append(line.Landings, l)
		}
		slices.SortFunc(line.Landings, func(a, b lineLanding) int {
			if c := b.LandedAt.Compare(a.LandedAt); c != 0 {
				return c
			}
			return cmp.Compare(a.Bead, b.Bead)
		})
		if len(line.Stages) == 0 && line.Backlog.Count == 0 && len(line.Landings) == 0 {
			continue
		}
		line.Badges = orderedBadges(badgeSet)
		lines = append(lines, line)
	}
	return lines
}

func toLineBead(b yard.FlowBead, asksByBead map[string]yard.Card) lineBead {
	_, hasAsk := asksByBead[b.Bead]
	lb := lineBead{ID: b.Bead, Title: b.Title, Working: b.Working,
		Held: b.Hold || b.HeldBy != "" || b.Tone == "red", OpenAsk: hasAsk}
	switch {
	case hasAsk:
		lb.State = "wait"
	case lb.Held:
		lb.State = "fault"
	case b.Working:
		lb.State = "run"
	default:
		lb.State = "idle"
	}
	return lb
}

func orderedBadges(set map[string]bool) []string {
	var out []string
	for _, b := range lineBadgeOrder {
		if set[b] {
			out = append(out, b)
		}
	}
	return out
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
