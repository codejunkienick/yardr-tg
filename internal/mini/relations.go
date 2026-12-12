package mini

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"yardr-tg/internal/yard"
)

const maxRelatedChildren = 50

type relatedBead struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Stage  string `json:"stage"`
	Status string `json:"status"`
	State  string `json:"state"`
}

type childSummary struct {
	DoneCount  int `json:"done_count"`
	TotalCount int `json:"total_count"`
}

func (s *Server) fetchBeadChildren(ctx context.Context, id string) ([]relatedBead, *childSummary) {
	if s.yard == nil || id == "" {
		return nil, nil
	}
	beads, err := s.yard.ListBeads(ctx, yard.BeadFilter{
		All:            true,
		DiscoveredFrom: id,
		Limit:          maxRelatedChildren,
	})
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("mini: list child beads failed", "bead", id, "err", err)
		}
		return nil, nil
	}
	return projectChildren(id, beads)
}

func projectChildren(parentID string, beads []yard.Bead) ([]relatedBead, *childSummary) {
	if len(beads) == 0 {
		return nil, nil
	}
	items := make([]relatedBead, 0, min(len(beads), maxRelatedChildren))
	done := 0
	for _, b := range beads {
		if b.ID == "" || b.ID == parentID {
			continue
		}
		if len(items) >= maxRelatedChildren {
			break
		}
		state := relatedBeadState(b)
		if b.Status == "closed" {
			done++
		}
		items = append(items, relatedBead{
			ID:     b.ID,
			Title:  b.Title,
			Stage:  b.Stage,
			Status: b.Status,
			State:  state,
		})
	}
	if len(items) == 0 {
		return nil, nil
	}
	slices.SortFunc(items, func(a, b relatedBead) int {
		if c := cmp.Compare(relatedStateRank(a), relatedStateRank(b)); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return items, &childSummary{
		DoneCount:  done,
		TotalCount: len(items),
	}
}

func relatedBeadState(b yard.Bead) string {
	switch {
	case b.Status == "closed":
		return "closed"
	case b.Hold:
		return "fault"
	case b.Session != nil && strings.TrimSpace(*b.Session) != "":
		return "run"
	default:
		return "idle"
	}
}

func relatedStateRank(b relatedBead) int {
	if b.Status == "closed" {
		return 3
	}
	switch b.State {
	case "fault":
		return 0
	case "run":
		return 1
	default:
		return 2
	}
}
