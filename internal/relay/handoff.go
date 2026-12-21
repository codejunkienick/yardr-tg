package relay

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"

	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// CrewHandoffKeyPrefix reserves the handoff ledger's keys from caller sends.
const CrewHandoffKeyPrefix = "crew-handoff:"

// event is one stream event's data, every field any handled kind reads.
type event struct {
	Source     string            `json:"source"`
	Deliveries map[string]string `json:"deliveries"`
	Reader     string            `json:"reader"`
	Through    *int64            `json:"through"`
	Session    string            `json:"session"`
	Crew       string            `json:"crew"`
	Seq        *int64            `json:"seq"`
	Status     string            `json:"status"`
	User       string            `json:"user"`
}

type crewEvent struct {
	Crew      string `json:"crew"`
	User      string `json:"user"`
	Member    string `json:"member"` // crew_usage names the crew this way
	Reason    string `json:"reason"`
	Mode      string `json:"mode"`
	Operation string `json:"operation"`
}

// handleEvent routes one yard stream event to Awareness, ReadStates,
// StatusPin, and crew notices. Malformed events are logged by kind
// and skipped.
func (r *Relay) handleEvent(ctx context.Context, e yard.Event) {
	switch e.Kind {
	case "session_unstalled", "nudge_hold_lifted":
		if err := r.settleNudges(ctx, e); err != nil && ctx.Err() == nil {
			r.log.Warn("relay: nudge lift not processed", "kind", e.Kind, "seq", e.Seq)
		}
		return
	case "nudge_held", "session_stalled":
		if err := r.nudgeHeld(ctx, e); err != nil && ctx.Err() == nil {
			r.log.Warn("relay: nudge_held notice not delivered", "seq", e.Seq)
		}
		return
	case "hook", "inbox_read", "inbox_shown", "replied", "crew_status", "crew_stopped":
	case "crew_usage", "crew_started", "crew_rotation_asked", "crew_context_asked", "crew_restart_requested", "crew_switch_requested", "handoff":
		r.handleCrew(ctx, e)
		return
	default:
		return
	}
	var d event
	if len(e.Data) > 0 {
		if err := json.Unmarshal(e.Data, &d); err != nil {
			r.log.Warn("relay: stream event refused", "kind", e.Kind, "seq", e.Seq)
			return
		}
	}
	if r.aware != nil {
		r.aware.OnStreamEvent(e.Kind, e.Seq, d)
	}
	if r.reads != nil {
		switch e.Kind {
		case "hook", "inbox_read", "inbox_shown", "replied":
			r.reads.handleEvent(ctx, e, d)
		}
	}
}

func (r *Relay) handleCrew(ctx context.Context, e yard.Event) {
	var d crewEvent
	if err := json.Unmarshal(e.Data, &d); err != nil {
		r.log.Warn("relay: stream event refused", "kind", e.Kind, "seq", e.Seq)
		return
	}
	if d.User != "" {
		return // topic routes name the standing crew session
	}
	if e.Kind == "crew_usage" {
		if d.Member != "" {
			r.status.crewUsage(ctx, d.Member)
		}
		return
	}
	crew := d.Crew
	if crew == "" && e.Kind == "handoff" {
		// A voluntary self-handoff names no crew in data: the actor is
		// the crew member handing off. crewRoutes below keeps served
		// crews only, so any other actor stays silent.
		crew = e.Actor
	}
	if crew != "" {
		d.Crew = crew
		if err := r.handoff(ctx, e, d); err != nil && ctx.Err() == nil {
			r.log.Warn("relay: crew handoff notice", "seq", e.Seq, "err", err)
		}
	}
}

// handoff uses the ordered stream's crew_started seq as the session boundary.
// Reading the current generation over RPC could bind a replay to its successor.
func (r *Relay) handoff(ctx context.Context, e yard.Event, d crewEvent) error {
	if e.Seq > math.MaxInt64 {
		return errors.New("crew event seq exceeds cursor range")
	}
	boundary := CrewHandoffKeyPrefix + d.Crew
	switch e.Kind {
	case "crew_started":
		_, err := r.st.AdvanceCursor(ctx, boundary, int64(e.Seq), r.now())
		return err
	case "crew_restart_requested":
		if d.Mode != "handoff" && d.Mode != "rotation" && d.Reason != "handoff" && d.Reason != "rotation" &&
			!strings.HasPrefix(d.Reason, "rotation (") {
			return nil
		}
	case "crew_switch_requested":
		// The socket event for a handoff admission has an operation and no mode.
		if d.Mode != "handoff" && (d.Mode != "" || d.Operation == "") {
			return nil
		}
	}
	started, _, err := r.st.Cursor(ctx, boundary)
	if err != nil || int64(e.Seq) <= started {
		return err
	}
	if !r.cfg.Yardr.SendHandoffNotices() {
		return nil // opted out: the next crew_started still moves the cursor
	}
	routes, err := r.topics.crewRoutes(ctx, d.Crew)
	if err != nil || len(routes) == 0 {
		return err
	}
	key := boundary + ":" + strconv.FormatInt(started, 10)
	return r.once(ctx, key, "handoff", func() (string, error) {
		m, err := r.bot.SendMessage(ctx, tg.SendMessageParams{
			ChatID: r.cfg.Bot.ChatID, MessageThreadID: routes[0].Thread, DisableNotification: true,
			Text: r.notice(r.cat.T("bridge.handoff_started", map[string]any{"crew": d.Crew})),
		})
		if err != nil {
			return "", err
		}
		return strconv.FormatInt(m.MessageID, 10), nil
	})
}
