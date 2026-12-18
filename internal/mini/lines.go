package mini

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"yardr-tg/internal/yard"
)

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
	RouteName string     `json:"route_name,omitempty"`
	Stage     string     `json:"stage"`
	Flow      string     `json:"flow,omitempty"`
	Group     string     `json:"group,omitempty"`
	Limit     *int       `json:"limit,omitempty"`
	Taken     *int       `json:"taken,omitempty"`
	Human     bool       `json:"human,omitempty"`
	Open      int        `json:"open"`
	Badges    []string   `json:"badges,omitempty"`
	Beads     []lineBead `json:"beads"`
}

type stageRouteKey struct {
	routeName string
	stage     string
	group     string
	human     bool
	hasLimit  bool
	limit     int
	hasTaken  bool
	taken     int
}

func makeStageRouteKey(st yard.FlowsStage) stageRouteKey {
	k := stageRouteKey{routeName: st.RouteName, stage: st.Stage, group: st.Group, human: st.Human}
	if st.Limit != nil {
		k.hasLimit, k.limit = true, *st.Limit
	}
	if st.Taken != nil {
		k.hasTaken, k.taken = true, *st.Taken
	}
	return k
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

// lineBadgeOrder keeps depot and stage badges stable: flow health first,
// then what waits on the operator.
var lineBadgeOrder = []string{"paused", "unrouted", "waits", "your_turn", "held"}

// Flows reports the first group for an unlabelled, default-priority
// operator bead. Routes is ranked. Only add a name when the same probe
// agrees with the group the board actually returned.
func nameStages(board *yard.FlowsBoard, routes []yard.Route, operator string) {
	for _, d := range board.Depots {
		for _, f := range d.Flows {
			for i, st := range f.Stages {
				if st.Group == "" || st.RouteName != "" {
					continue
				}
				for _, r := range routes {
					if r.Stage != st.Stage || r.Label != nil || len(r.AndLabels) != 0 ||
						r.Depot != nil && *r.Depot != d.Name ||
						r.Type != nil && *r.Type != cmp.Or(f.Type, "task") ||
						r.BeadPriority != nil && *r.BeadPriority < 2 ||
						r.Originator != nil && *r.Originator != "any" && *r.Originator != operator {
						continue
					}
					if strings.ReplaceAll(r.Group, "{depot}", d.Name) == st.Group {
						f.Stages[i].RouteName = r.Name
					}
					break
				}
			}
		}
	}
}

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
		stageByRoute := map[stageRouteKey]int{}
		stageSets := map[stageRouteKey]map[string]bool{}
		stageFlows := [][]string{}
		stageNameCount := map[string]int{}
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
				stage := lineStage{RouteName: st.RouteName, Stage: st.Stage, Group: st.Group, Limit: st.Limit, Taken: st.Taken, Human: st.Human}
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
				routeKey := makeStageRouteKey(st)
				if idx, dup := stageByRoute[routeKey]; dup {
					cur := &line.Stages[idx]
					cur.Beads = append(cur.Beads, stage.Beads...)
					cur.Open = len(cur.Beads)
					if !slices.Contains(stageFlows[idx], f.Name) {
						stageFlows[idx] = append(stageFlows[idx], f.Name)
					}
					for badge := range set {
						stageSets[routeKey][badge] = true
						badgeSet[badge] = true
					}
					cur.Badges = orderedBadges(stageSets[routeKey])
					continue
				}
				stage.Badges = orderedBadges(set)
				stageByRoute[routeKey] = len(line.Stages)
				stageSets[routeKey] = set
				stageFlows = append(stageFlows, []string{f.Name})
				stageNameCount[st.Stage]++
				for _, badge := range stage.Badges {
					badgeSet[badge] = true
				}
				line.Stages = append(line.Stages, stage)
			}
		}
		for i := range line.Stages {
			if stageNameCount[line.Stages[i].Stage] > 1 {
				line.Stages[i].Flow = strings.Join(stageFlows[i], ", ")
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
