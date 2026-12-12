package yard

import (
	"context"
	"time"
)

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
