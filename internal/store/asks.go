package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// AgentAsk is one agent keyboard's ask:<id> or act:<id>: the message it went
// out on (0 until confirmed), what it asked and the buttons it carries.
type AgentAsk struct {
	ID             string
	MessageID      int64
	ConversationID string
	ThreadID       int64
	Question       string
	Format         string // plain or html
	Media          string // text, photo, document or video
	Options        []AskOption
	Answer         string // the label an ask: was answered with, "" while open
	Relayed        bool
	Superseded     bool
}

// AskOption is one button of an agent ask.
type AskOption struct {
	Text string `json:"text"`
	Data string `json:"data"`
}

// PutAgentAsk records an ask before its message goes out; a replay of the
// same send keeps the row (and its answer) as it stands.
func (s *Store) PutAgentAsk(ctx context.Context, a AgentAsk, now time.Time) error {
	opts, err := json.Marshal(a.Options)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO agent_asks (id, conversation_id, thread_id, question, format, media, options,
		created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
		a.ID, a.ConversationID, a.ThreadID, a.Question, a.Format, a.Media, string(opts), ms(now), ms(now))
	return err
}

// BindAgentAsk records the message an ask went out on.
func (s *Store) BindAgentAsk(ctx context.Context, id string, messageID int64, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE agent_asks SET message_id = ?, updated_at = ? WHERE id = ?`, messageID, ms(now), id)
	return err
}

// SupersedeAgentAsks removes prior open or already-relayed asks bound to
// messageID other than keep, and marks answered-but-unrelayed asks superseded
// so their owed relay still completes without redrawing the replaced message.
func (s *Store) SupersedeAgentAsks(ctx context.Context, messageID int64, keep []string) error {
	if messageID <= 0 {
		return nil
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		where := `message_id = ?`
		args := []any{messageID}
		if len(keep) > 0 {
			for _, id := range keep {
				args = append(args, id)
			}
			ph := strings.TrimSuffix(strings.Repeat("?,", len(keep)), ",")
			where += ` AND id NOT IN (` + ph + `)`
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM agent_asks WHERE `+where+` AND (answer IS NULL OR relayed = 1)`, args...); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE agent_asks SET superseded = 1 WHERE `+where+` AND answer IS NOT NULL AND relayed = 0`, args...)
		return err
	})
}

// AgentAskByID is the ask of that id.
func (s *Store) AgentAskByID(ctx context.Context, id string) (AgentAsk, bool, error) {
	var a AgentAsk
	var opts string
	var answer *string
	var relayed, superseded int
	err := s.db.QueryRowContext(ctx, `SELECT id, message_id, conversation_id, thread_id, question, format, media, options,
		answer, relayed, superseded FROM agent_asks WHERE id = ?`, id).Scan(&a.ID, &a.MessageID, &a.ConversationID, &a.ThreadID,
		&a.Question, &a.Format, &a.Media, &opts, &answer, &relayed, &superseded)
	ok, err := found(err)
	if !ok || err != nil {
		return a, ok, err
	}
	if answer != nil {
		a.Answer = *answer
	}
	a.Relayed = relayed == 1
	a.Superseded = superseded == 1
	if json.Unmarshal([]byte(opts), &a.Options) != nil {
		return a, false, errors.New("store: agent ask options are not readable")
	}
	return a, true, nil
}

// AnswerAgentAsk records an open ask's answer; false when it already had one.
func (s *Store) AnswerAgentAsk(ctx context.Context, id, label string, now time.Time) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE agent_asks SET answer = ?, updated_at = ? WHERE id = ? AND answer IS NULL`,
		label, ms(now), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// MarkAgentAskRelayed records that the yard has an ask's answer and reports
// whether the ask was already superseded by a replacement edit.
func (s *Store) MarkAgentAskRelayed(ctx context.Context, id string, now time.Time) (bool, error) {
	var sup int
	ok, err := found(s.db.QueryRowContext(ctx, `UPDATE agent_asks SET relayed = 1, updated_at = ? WHERE id = ? RETURNING superseded`,
		ms(now), id).Scan(&sup))
	return !ok || sup == 1, err
}

// PutPeerMailOut records mail a listed crew member queued for a link.
func (s *Store) PutPeerMailOut(ctx context.Context, peer, wireID string, seq int64, now time.Time) error {
	if peer == "" || wireID == "" || seq <= 0 {
		return errors.New("store: peer mail out needs a peer, a wire id and a seq")
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO peer_mail_out (peer, wire_id, seq, created_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (peer, wire_id) DO UPDATE SET seq = excluded.seq`, peer, wireID, seq, ms(now))
	return err
}

// PeerMailOut is the seq of the mail a link's confirmation names; false
// when none waits under it.
func (s *Store) PeerMailOut(ctx context.Context, peer, wireID string) (int64, bool, error) {
	var seq int64
	ok, err := found(s.db.QueryRowContext(ctx, `SELECT seq FROM peer_mail_out WHERE peer = ? AND wire_id = ?`,
		peer, wireID).Scan(&seq))
	return seq, ok, err
}

// DropPeerMailOut forgets the mail a link's confirmation names, once it is
// mirrored or never will be.
func (s *Store) DropPeerMailOut(ctx context.Context, peer, wireID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM peer_mail_out WHERE peer = ? AND wire_id = ?`, peer, wireID)
	return err
}

// SetCursorOnce sets a named cursor unless it is set, and returns its value.
func (s *Store) SetCursorOnce(ctx context.Context, name string, value int64, now time.Time) (int64, error) {
	if _, err := s.db.ExecContext(ctx, `INSERT INTO cursor (name, value, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (name) DO NOTHING`, name, value, ms(now)); err != nil {
		return 0, err
	}
	v, _, err := s.Cursor(ctx, name)
	return v, err
}
