package yard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// The typed calls. Those docs/api.md names (rpc.Calls, rpc.OperatorCalls)
// go by name, as an object; the rest are yardr's own and go as an array in
// the method's order, which is the only form the yard takes for them.

type args = map[string]any

// Head is the seq of the newest event.
func (c *Client) Head(ctx context.Context) (uint64, error) {
	var head uint64
	return head, c.Call(ctx, "Head", args{}, &head)
}

// Settings retains only the fields used to inspect an existing yard.
// Unknown settings, including structured values, stay out of the model.
type Settings struct {
	Yardmaster string `json:"yardmaster"`
	HookAddr   string `json:"hook_addr"`
}

func (c *Client) Settings(ctx context.Context) (Settings, error) {
	var out Settings
	return out, c.Call(ctx, "Settings", []any{}, &out)
}

// SourceSummary is a declared source entry returned by Sources.
type SourceSummary struct {
	Name string `json:"name"`
}

// Sources lists the yard's declared sources.
func (c *Client) Sources(ctx context.Context) ([]SourceSummary, error) {
	var out []SourceSummary
	return out, c.Call(ctx, "Sources", []any{}, &out)
}

// Hooks lists the yard's registered hooks.
func (c *Client) Hooks(ctx context.Context) ([]HookSummary, error) {
	var out []HookSummary
	return out, c.Call(ctx, "Hooks", []any{}, &out)
}

// GetUser reads one user.
func (c *Client) GetUser(ctx context.Context, name string) (*User, error) {
	var u User
	if err := c.Call(ctx, "GetUser", args{"name": name}, &u); err != nil {
		return nil, err
	}
	return &u, nil
}

// CardsQuery selects Cards: State is open (the default), decided or all;
// Kinds keeps the families named (none keeps all); Limit 0 is no limit.
type CardsQuery struct {
	User  string
	State string
	Kinds []string
	Limit int
}

// Cards reads a person's cards, as the client's actor sees them.
func (c *Client) Cards(ctx context.Context, q CardsQuery) ([]Card, error) {
	var out []Card
	return out, c.Call(ctx, "Cards", args{
		"user": q.User, "state": q.State, "kinds": q.Kinds, "limit": q.Limit,
		"actor": c.opts.Actor, "viewer": c.opts.Actor,
	}, &out)
}

// GetCard reads one card by its id.
func (c *Client) GetCard(ctx context.Context, id string) (*Card, error) {
	var card Card
	if err := c.Call(ctx, "GetCard", args{
		"id": id, "actor": c.opts.Actor, "viewer": c.opts.Actor,
	}, &card); err != nil {
		return nil, err
	}
	return &card, nil
}

// ActCard makes one write on a card. A stale turn, held count or revision
// is ErrConflict: read the card again.
func (c *Client) ActCard(ctx context.Context, req CardAction) (*CardActionResult, error) {
	var res CardActionResult
	if err := c.Call(ctx, "ActCard", args{"req": req, "actor": c.opts.Actor}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// Limits reads the quota windows, of one kind or group when given.
func (c *Client) Limits(ctx context.Context, kind, group string) (*Limits, error) {
	var l Limits
	if err := c.Call(ctx, "Limits", args{"kind": kind, "group": group}, &l); err != nil {
		return nil, err
	}
	return &l, nil
}

// ListBeads lists the beads f selects.
func (c *Client) ListBeads(ctx context.Context, f BeadFilter) ([]Bead, error) {
	var out []Bead
	return out, c.Call(ctx, "ListBeads", []any{f}, &out)
}

// GetBead reads one bead, with the revision a guarded write names.
func (c *Client) GetBead(ctx context.Context, id string) (*Bead, error) {
	var b Bead
	if err := c.Call(ctx, "GetBead", []any{id}, &b); err != nil {
		return nil, err
	}
	return &b, nil
}

// Bead reads one bead as a decisions client shows it.
func (c *Client) Bead(ctx context.Context, id string) (*BeadView, error) {
	var b BeadView
	if err := c.Call(ctx, "Bead", args{"bead": id, "viewer": c.opts.Actor}, &b); err != nil {
		return nil, err
	}
	return &b, nil
}

// Waiting lists beads parked for the actor to move.
func (c *Client) Waiting(ctx context.Context) ([]WaitingBead, error) {
	actor := c.Actor()
	var rows []WaitingBead
	return rows, c.Call(ctx, "Waiting", args{"name": actor, "actor": actor, "viewer": actor}, &rows)
}

// BeadMoves reads the actor's offered moves and the revision that guards them.
func (c *Client) BeadMoves(ctx context.Context, bead string) (*WaitingBead, error) {
	actor := c.Actor()
	var row *WaitingBead
	return row, c.Call(ctx, "BeadMoves", args{"bead": bead, "name": actor, "actor": actor, "viewer": actor}, &row)
}

// MoveBead applies one offered move at the supplied revision.
func (c *Client) MoveBead(ctx context.Context, req MoveBeadRequest) (*Bead, error) {
	var res struct {
		Bead
		ReceiptID string `json:"bead"`
		Closed    bool   `json:"closed"`
	}
	err := c.Call(ctx, "MoveBead", args{"bead": req.Bead, "outcome": req.Outcome, "to": req.To,
		"note": req.Note, "revision": req.Revision, "actor": c.Actor()}, &res)
	if err != nil {
		return nil, err
	}
	// The yard's move receipt supplies only the bead, stage and closure.
	if res.ID == "" && res.ReceiptID != "" {
		res.ID, res.Status = res.ReceiptID, "open"
		if res.Closed {
			res.Status = "closed"
		}
	}
	return &res.Bead, nil
}

// GetDepot reads one depot's metadata.
func (c *Client) GetDepot(ctx context.Context, name string) (*Depot, error) {
	var depot *Depot
	return depot, c.Call(ctx, "GetDepot", []any{name}, &depot)
}

// Links lists a bead's external links.
func (c *Client) Links(ctx context.Context, bead string) ([]Link, error) {
	var links []Link
	return links, c.Call(ctx, "Links", []any{bead}, &links)
}

// HoldBead holds a bead at the revision read; UnholdBead lifts the hold.
func (c *Client) HoldBead(ctx context.Context, id, revision string) (*Bead, error) {
	return c.setHold(ctx, id, true, revision)
}

// UnholdBead lifts a bead's hold at the revision read.
func (c *Client) UnholdBead(ctx context.Context, id, revision string) (*Bead, error) {
	return c.setHold(ctx, id, false, revision)
}

func (c *Client) setHold(ctx context.Context, id string, hold bool, revision string) (*Bead, error) {
	var b Bead
	if err := c.Call(ctx, "SetHold", []any{id, hold, Expect{Revision: revision}, c.opts.Actor}, &b); err != nil {
		return nil, err
	}
	return &b, nil
}

// ReleaseBead hands a bead's work back to its stage at the revision read.
func (c *Client) ReleaseBead(ctx context.Context, id, revision, reason string) (*Bead, error) {
	var b Bead
	if err := c.Call(ctx, "Release", []any{id, reason, Expect{Revision: revision}, c.opts.Actor}, &b); err != nil {
		return nil, err
	}
	return &b, nil
}

// CancelBead closes a bead at the revision read.
func (c *Client) CancelBead(ctx context.Context, id, revision, reason string) (*Bead, error) {
	var b Bead
	if err := c.Call(ctx, "CloseBead", []any{id, reason, Expect{Revision: revision}, c.opts.Actor}, &b); err != nil {
		return nil, err
	}
	return &b, nil
}

// Crew lists the crew.
func (c *Client) Crew(ctx context.Context) ([]CrewMember, error) {
	var out []CrewMember
	return out, c.Call(ctx, "Crew", args{}, &out)
}

// Timers lists the live timers name set or is told by, soonest first; ""
// lists every live timer. It is yardr's own positional call. An empty list
// is a non-nil empty slice; a yard without the call is ErrNoMethod.
func (c *Client) Timers(ctx context.Context, name string) ([]Timer, error) {
	var rows []json.RawMessage
	if err := c.Call(ctx, "Timers", []any{name}, &rows); err != nil {
		return nil, err
	}
	return decodeTimers(rows)
}

// GetCrew reads one crew member.
func (c *Client) GetCrew(ctx context.Context, name string) (*CrewMember, error) {
	var m CrewMember
	if err := c.Call(ctx, "GetCrew", args{"name": name}, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// crewSetTries is how often CrewSet reads again past a revision the yard's
// own bookkeeping minted between its read and write, as yardr crew set does.
const crewSetTries = 5

// CrewSet writes sets over a crew member's runner config and removes unset,
// as `yardr crew set <name> k=v --unset k` does. The definition goes back
// as it was read, every field a later yardr added included.
func (c *Client) CrewSet(ctx context.Context, name string, sets map[string]any, unset []string) (*CrewMember, error) {
	for _, k := range unset {
		if _, both := sets[k]; both {
			return nil, fmt.Errorf("crew set %s: %s is both set and unset", name, k)
		}
	}
	for try := 1; ; try++ {
		var def map[string]json.RawMessage
		if err := c.Call(ctx, "GetCrew", args{"name": name}, &def); err != nil {
			return nil, err
		}
		config := map[string]any{}
		if raw, ok := def["config"]; ok && string(raw) != "null" {
			if err := json.Unmarshal(raw, &config); err != nil {
				return nil, fmt.Errorf("crew set %s: config: %s", name, jsonWhere(err))
			}
		}
		for _, k := range unset {
			if _, ok := config[k]; !ok {
				return nil, fmt.Errorf("crew set %s: unset %s: no such setting", name, k)
			}
			delete(config, k)
		}
		for k, v := range sets {
			config[k] = v
		}
		raw, err := json.Marshal(config)
		if err != nil {
			return nil, fmt.Errorf("crew set %s: config: %w", name, err)
		}
		def["config"] = raw
		var m CrewMember
		err = c.Call(ctx, "PutCrew", []any{def, c.opts.Actor}, &m)
		if err == nil {
			return &m, nil
		}
		if try == crewSetTries || !errors.Is(err, ErrConflict) {
			return nil, err
		}
	}
}

// ListSessions lists the sessions f selects.
func (c *Client) ListSessions(ctx context.Context, f SessionFilter) ([]Session, error) {
	var out []Session
	return out, c.Call(ctx, "ListSessions", []any{f}, &out)
}

// GetSession reads one session by its id.
func (c *Client) GetSession(ctx context.Context, id string) (*Session, error) {
	var s Session
	if err := c.Call(ctx, "GetSession", []any{id}, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// Routes lists the routes.
func (c *Client) Routes(ctx context.Context) ([]Route, error) {
	var out []Route
	return out, c.Call(ctx, "Routes", []any{}, &out)
}

// Groups lists the groups.
func (c *Client) Groups(ctx context.Context) ([]Group, error) {
	var out []Group
	return out, c.Call(ctx, "Groups", []any{}, &out)
}

// Peers lists the linked yards.
func (c *Client) Peers(ctx context.Context) ([]Peer, error) {
	var out []Peer
	return out, c.Call(ctx, "Peers", args{}, &out)
}

// PeerOutbox lists what waits to go to a peer, limit 0 for all.
func (c *Client) PeerOutbox(ctx context.Context, peer string, limit int) ([]PeerOut, error) {
	var out []PeerOut
	return out, c.Call(ctx, "PeerOutbox", []any{peer, limit}, &out)
}

// UserInbox reads a user's unread mail, limit 0 for all.
func (c *Client) UserInbox(ctx context.Context, name string, limit int) (*Mailbox, error) {
	var box Mailbox
	if err := c.Call(ctx, "UserInbox", args{"name": name, "limit": limit, "actor": c.opts.Actor}, &box); err != nil {
		return nil, err
	}
	return &box, nil
}

// AddNotedAs adds a note to a bead as the client's actor, outside any
// session, so the daemon notifies the bead's active session when idle.
func (c *Client) AddNotedAs(ctx context.Context, bead, text string, files []BlobFile) (*BeadNote, error) {
	var out BeadNote
	if err := c.Call(ctx, "AddNotedAs", []any{bead, text, c.opts.Actor, "", files}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SessionScreen reads a session's visible screen, styled; the session is an
// id, agent name or crew name.
func (c *Client) SessionScreen(ctx context.Context, session string) (string, error) {
	var out struct {
		Screen string `json:"screen"`
	}
	return out.Screen, c.Call(ctx, "SessionScreen", args{"session": session}, &out)
}

// ClearNudgeHold lifts a durable stall hold. False means there was no
// hold. An absent reply cannot confirm either result.
func (c *Client) ClearNudgeHold(ctx context.Context, session string) (bool, error) {
	var lifted *bool
	if err := c.Call(ctx, "ClearNudgeHold", []any{session}, &lifted); err != nil {
		return false, err
	}
	if lifted == nil {
		return false, errors.New("yard ClearNudgeHold: missing result")
	}
	return *lifted, nil
}

// InterruptSession soft-cancels a session's turn (one Escape, never a kill).
func (c *Client) InterruptSession(ctx context.Context, session string) error {
	return c.Call(ctx, "InterruptSession", args{"session": session}, nil)
}

// Mail sends mail to a user or crew member as the client's actor.
func (c *Client) Mail(ctx context.Context, to, text string, files []BlobFile) error {
	return c.Call(ctx, "Mail", args{"to": to, "text": text, "actor": c.opts.Actor, "files": files}, nil)
}

// ReplyMail answers one of the actor's mails.
func (c *Client) ReplyMail(ctx context.Context, mail uint64, message string) (*RepliedMail, error) {
	var out RepliedMail
	if err := c.Call(ctx, "ReplyMail", args{"mail": mail, "message": message, "actor": c.opts.Actor}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Depots lists the depots.
func (c *Client) Depots(ctx context.Context) ([]Depot, error) {
	var out []Depot
	return out, c.Call(ctx, "Depots", []any{}, &out)
}

// EventsOfKind lists the newest events of one kind, limit 0 for the yard's
// default. The yard answers them oldest first; callers that need an order
// sort by seq themselves.
func (c *Client) EventsOfKind(ctx context.Context, kind string, limit int) ([]Event, error) {
	var out []Event
	return out, c.Call(ctx, "EventsOfKind", []any{kind, limit}, &out)
}

// EventsSince lists up to limit events after seq, oldest first.
func (c *Client) EventsSince(ctx context.Context, after uint64, limit int) ([]Event, error) {
	var out []Event
	return out, c.Call(ctx, "EventsSince", []any{after, limit}, &out)
}

// Flows reads the flows board as the client's actor may see it.
func (c *Client) Flows(ctx context.Context) (*FlowsBoard, error) {
	var out FlowsBoard
	if err := c.Call(ctx, "Flows", args{"viewer": c.opts.Actor}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Arrivals reads the arrivals board as the client's actor may see it.
func (c *Client) Arrivals(ctx context.Context) (*ArrivalBoard, error) {
	var out ArrivalBoard
	if err := c.Call(ctx, "Arrivals", args{"viewer": c.opts.Actor}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SidingBeads reads, in order, what a fold would make of each bead.
func (c *Client) SidingBeads(ctx context.Context, ids []string) ([]SidingBead, error) {
	var out []SidingBead
	return out, c.Call(ctx, "SidingBeads", []any{ids}, &out)
}

// NextStages reads the stages a bead's flow lets it move to.
func (c *Client) NextStages(ctx context.Context, id string) (*NextStages, error) {
	var out NextStages
	if err := c.Call(ctx, "NextStages", []any{id}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// FoldBeads folds the beads into one carrier that starts in stage to, as
// the client's actor, and answers the carrier.
func (c *Client) FoldBeads(ctx context.Context, ids []string, to string) (*Bead, error) {
	var out Bead
	// FoldOptions has no JSON names: its fields go by their Go names.
	if err := c.Call(ctx, "FoldBeads", []any{ids, map[string]string{"To": to, "Title": ""}, c.opts.Actor}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
