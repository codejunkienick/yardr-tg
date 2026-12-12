package yard

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// Hook receiver status values derived from Hooks().
const (
	HookStatusUnknown  = "unknown"
	HookStatusAccepted = "accepted"
	HookStatusRefused  = "refused"
	HookStatusBlocked  = "blocked"
)

// HookSummary is the narrowly typed webhook summary returned by Hooks.
// Sensitive configuration fields (secret_file, blocked reason text,
// refused_for, mappings, says, makes) are discarded on decode.
type HookSummary struct {
	Name       string     `json:"name"`
	Source     string     `json:"source"`
	Status     string     `json:"-"`
	AcceptedAt *time.Time `json:"-"`
	RefusedAt  *time.Time `json:"-"`
}

// UnmarshalJSON decodes a hook entry while discarding blocked text,
// secret_file, refused_for, mappings and other configuration fields.
func (h *HookSummary) UnmarshalJSON(data []byte) error {
	var wire struct {
		Name     string     `json:"name"`
		Source   string     `json:"source"`
		Blocked  string     `json:"blocked"`
		Accepted *time.Time `json:"accepted"`
		Refused  *time.Time `json:"refused"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	var acc, ref *time.Time
	if wire.Accepted != nil && !wire.Accepted.IsZero() {
		t := wire.Accepted.UTC()
		acc = &t
	}
	if wire.Refused != nil && !wire.Refused.IsZero() {
		t := wire.Refused.UTC()
		ref = &t
	}
	*h = HookSummary{
		Name:       wire.Name,
		Source:     wire.Source,
		Status:     hookStatus(strings.TrimSpace(wire.Blocked) != "", acc, ref),
		AcceptedAt: acc,
		RefusedAt:  ref,
	}
	return nil
}

func hookStatus(blocked bool, accepted, refused *time.Time) string {
	switch {
	case blocked:
		return HookStatusBlocked
	case refused != nil && (accepted == nil || refused.After(*accepted)):
		return HookStatusRefused
	case accepted != nil:
		return HookStatusAccepted
	default:
		return HookStatusUnknown
	}
}

// HookEvents is one hook's recent events of one kind (EventsOfHook), oldest first.
type HookEvents struct {
	Events   []Event `json:"events"`
	Complete bool    `json:"complete"`
}

// EventsOfHook lists one hook's most recent events of one kind, oldest first.
func (c *Client) EventsOfHook(ctx context.Context, kind, hook string, limit int) (*HookEvents, error) {
	var out HookEvents
	if err := c.Call(ctx, "EventsOfHook", []any{kind, hook, limit}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Notification is the minimal structured read model of one user notification
// (yardr internal/store/notifications.go). Unstructured Text, URL and Commit
// fields are omitted so callers never forward them.
type Notification struct {
	Seq    uint64    `json:"seq"`
	At     time.Time `json:"at"`
	Source string    `json:"source"`
	Kind   string    `json:"kind"`
	Reason string    `json:"reason"`
	Bead   string    `json:"bead,omitempty"`
	Title  string    `json:"title,omitempty"`
	Read   bool      `json:"read"`
}

// NotificationPage is a user's unread-first notification window (UserNotifications).
type NotificationPage struct {
	Notifications []Notification `json:"notifications"`
	Unread        int            `json:"unread"`
	Last          uint64         `json:"last"`
}

// UserNotifications reads a user's notification window, limit 0 for all.
func (c *Client) UserNotifications(ctx context.Context, name string, limit int) (*NotificationPage, error) {
	var page NotificationPage
	if err := c.Call(ctx, "UserNotifications", args{"name": name, "limit": limit, "actor": c.opts.Actor}, &page); err != nil {
		return nil, err
	}
	return &page, nil
}
