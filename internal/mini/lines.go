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

type lineRoute struct {
	RouteName   string `json:"route_name,omitempty"`
	RouteAvoid  string `json:"route_avoid,omitempty"`
	RoutePrefer int    `json:"route_prefer,omitempty"`
	ModelFamily string `json:"model_family,omitempty"`
	RouteModel  string `json:"route_model,omitempty"`
}

type lineStage struct {
	lineRoute
	Stage  string     `json:"stage"`
	Flow   string     `json:"flow,omitempty"`
	Group  string     `json:"group,omitempty"`
	Limit  *int       `json:"limit,omitempty"`
	Taken  *int       `json:"taken,omitempty"`
	Human  bool       `json:"human,omitempty"`
	Open   int        `json:"open"`
	Badges []string   `json:"badges,omitempty"`
	Beads  []lineBead `json:"beads"`
}

type stageRouteKey struct {
	lineRoute
	stage    string
	group    string
	human    bool
	hasLimit bool
	limit    int
	hasTaken bool
	taken    int
}

func makeStageRouteKey(st lineStage) stageRouteKey {
	k := stageRouteKey{lineRoute: st.lineRoute, stage: st.Stage, group: st.Group, human: st.Human}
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

type lineRouting struct {
	operator string
	routes   []yard.Route
	groups   map[string]yard.Group
}

// Flows reports the first group for an unlabelled, default-priority
// operator bead. Routes is ranked. Only use the first match if it agrees
// with the board, including any route name already supplied by Flows.
func (routing lineRouting) stage(depot, flowType string, st yard.FlowsStage) lineRoute {
	out := lineRoute{RouteName: st.RouteName}
	if st.Group == "" {
		return out
	}
	config := routing.groups[st.Group].Config
	out.ModelFamily, _ = config["model_family"].(string)
	out.RouteModel, _ = config["route_model"].(string)
	for _, r := range routing.routes {
		if r.Stage != st.Stage || r.Label != nil || len(r.AndLabels) != 0 ||
			r.Depot != nil && *r.Depot != depot ||
			r.Type != nil && *r.Type != cmp.Or(flowType, "task") ||
			r.BeadPriority != nil && *r.BeadPriority < 2 ||
			r.Originator != nil && *r.Originator != "any" && *r.Originator != routing.operator {
			continue
		}
		if strings.ReplaceAll(r.Group, "{depot}", depot) != st.Group || st.RouteName != "" && st.RouteName != r.Name {
			break
		}
		out.RouteName = r.Name
		if a := r.Avoid; a != nil && (a.By == "family" || a.By == "model") && len(a.Stages) > 0 {
			out.RouteAvoid = a.By + ":" + strings.Join(a.Stages, ",")
		}
		out.RoutePrefer = len(r.Prefer)
		break
	}
	return out
}

// buildLines projects the Lines tab from the same Flows snapshot the parcels
// use: per-depot seat sums over distinct routed groups (Taken is yard-wide
// per group on FlowsStage, so each group counts once), bottleneck badges,
// a folded backlog and the depot's 24h landings newest first.
func buildLines(board *yard.FlowsBoard, asksByBead map[string]yard.Card, routing lineRouting) []depotLine {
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
				stage := lineStage{lineRoute: routing.stage(d.Name, f.Type, st), Stage: st.Stage, Group: st.Group, Limit: st.Limit, Taken: st.Taken, Human: st.Human}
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
				routeKey := makeStageRouteKey(stage)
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
