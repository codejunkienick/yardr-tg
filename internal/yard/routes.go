package yard

import (
	"cmp"
	"context"
	"encoding/json"
	"strings"
	"time"
)

// RouteEvent describes the route at the time of the event. A later rename
// or a change of groups must not relabel an earlier visit.
type RouteEvent struct {
	At        time.Time `json:"-"`
	Stage     string    `json:"stage"`
	Session   string    `json:"session"`
	RouteName string    `json:"route_name"`
	Route     string    `json:"route"`
	Group     string    `json:"group"`
}

func (e RouteEvent) Label() string {
	return cmp.Or(e.RouteName, e.Group, e.Route)
}

func (e Event) RouteEvent() (RouteEvent, bool) {
	var data struct {
		RouteEvent
		ID   string `json:"id"`
		Name string `json:"name"`
		Is   *Route `json:"is"`
	}
	switch e.Kind {
	case "claimed", "group_wait", "quota_wait", "route_added", "route_removed", "route_set":
	default:
		return RouteEvent{}, false
	}
	if json.Unmarshal(e.Data, &data) != nil {
		return RouteEvent{}, false
	}
	if strings.HasPrefix(e.Kind, "route_") {
		if r := data.Is; r != nil {
			data.Stage, data.Group, data.Name, data.ID = r.Stage, r.Group, r.Name, r.ID
		}
		data.RouteName = cmp.Or(data.RouteName, data.Name)
		data.Route = cmp.Or(data.Route, data.ID)
	}
	data.At = e.At
	return data.RouteEvent, data.Stage != "" && data.Label() != ""
}

// BeadRoutes is optional enrichment. Events returns the last records oldest
// first. Keep only this bead's dispatch decisions, never raw event data.
func (c *Client) BeadRoutes(ctx context.Context, bead string) []RouteEvent {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var events []Event
	if err := c.Call(ctx, "Events", []any{bead, 100}, &events); err != nil {
		return nil
	}
	var routes []RouteEvent
	for _, e := range events {
		if e.Bead != bead {
			continue
		}
		if r, ok := e.RouteEvent(); ok {
			routes = append(routes, r)
		}
	}
	return routes
}
