package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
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

// PeerMailPending is a peer letter waiting to be read back or mirrored to
// Telegram, keyed by its mail event's seq.
type PeerMailPending struct {
	Seq       uint64
	Incoming  bool
	Peer      string
	Crew      string
	Remote    string
	Text      string
	Files     []string
	Parts     []string
	Ready     bool
	Attempts  int
	DueAt     time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
}

func encodeStrings(ss []string) (string, error) {
	if ss == nil {
		return "[]", nil
	}
	b, err := json.Marshal(ss)
	return string(b), err
}

// PutPeerMailPending records a peer letter for durable delivery; an existing
// row for the same seq is kept as it stands.
func (s *Store) PutPeerMailPending(ctx context.Context, p PeerMailPending, now time.Time) error {
	if p.Seq == 0 || p.Seq > math.MaxInt64 || p.Peer == "" {
		return errors.New("store: pending peer mail needs a positive seq and a peer")
	}
	files, err := encodeStrings(p.Files)
	if err != nil {
		return err
	}
	due := p.DueAt
	if due.IsZero() {
		due = now
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO peer_mail_pending
		(seq, incoming, peer, crew, remote, text, files_json, ready, attempts, due_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?) ON CONFLICT (seq) DO NOTHING`,
		int64(p.Seq), p.Incoming, p.Peer, p.Crew, p.Remote, p.Text, files, p.Ready, ms(due), ms(now), ms(now))
	return err
}

// QueuePeerMailOut atomically promotes a tracked outgoing peer mail mapping
// into peer_mail_pending and removes the peer_mail_out row.
func (s *Store) QueuePeerMailOut(ctx context.Context, peer, wireID string, now time.Time) (bool, error) {
	if peer == "" || wireID == "" {
		return false, nil
	}
	queued := false
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var seq int64
		ok, err := found(tx.QueryRowContext(ctx, `SELECT seq FROM peer_mail_out WHERE peer = ? AND wire_id = ?`,
			peer, wireID).Scan(&seq))
		if err != nil || !ok {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO peer_mail_pending
			(seq, incoming, peer, ready, attempts, due_at, created_at, updated_at)
			VALUES (?, 0, ?, 0, 0, ?, ?, ?) ON CONFLICT (seq) DO NOTHING`,
			seq, peer, ms(now), ms(now), ms(now)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM peer_mail_out WHERE peer = ? AND wire_id = ?`, peer, wireID); err != nil {
			return err
		}
		queued = true
		return nil
	})
	return queued, err
}

// NextPeerMailPending returns the earliest-due pending peer letter.
func (s *Store) NextPeerMailPending(ctx context.Context) (PeerMailPending, bool, error) {
	var p PeerMailPending
	var seq, dueAt, createdAt, updatedAt int64
	var incoming, ready int
	var filesJSON, partsJSON string
	err := s.db.QueryRowContext(ctx, `SELECT seq, incoming, peer, crew, remote, text, files_json, parts_json, ready, attempts, due_at, created_at, updated_at
		FROM peer_mail_pending ORDER BY due_at, seq LIMIT 1`).
		Scan(&seq, &incoming, &p.Peer, &p.Crew, &p.Remote, &p.Text, &filesJSON, &partsJSON, &ready, &p.Attempts, &dueAt, &createdAt, &updatedAt)
	ok, err := found(err)
	if !ok || err != nil {
		return PeerMailPending{}, ok, err
	}
	p.Seq, p.Incoming, p.Ready = uint64(seq), incoming == 1, ready == 1
	p.DueAt, p.CreatedAt, p.UpdatedAt = fromMS(dueAt), fromMS(createdAt), fromMS(updatedAt)
	if json.Unmarshal([]byte(filesJSON), &p.Files) != nil {
		return PeerMailPending{}, false, errors.New("store: peer mail pending files do not decode")
	}
	if json.Unmarshal([]byte(partsJSON), &p.Parts) != nil {
		p.Parts = nil // cached parts are a cache: a miss renders again
	}
	return p, true, nil
}

// SavePeerMailPendingBody stores the read-back payload for an outgoing pending
// peer letter so later retries do not need to read it back again.
func (s *Store) SavePeerMailPendingBody(ctx context.Context, seq uint64, crew, remote, text string, files []string, now time.Time) error {
	if seq == 0 || seq > math.MaxInt64 {
		return errors.New("store: pending peer mail needs a positive seq")
	}
	raw, err := encodeStrings(files)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE peer_mail_pending
		SET crew = ?, remote = ?, text = ?, files_json = ?, ready = 1, updated_at = ? WHERE seq = ?`,
		crew, remote, text, raw, ms(now), int64(seq))
	return err
}

// SavePeerMailPendingParts caches a pending peer letter's rendered parts so
// retries send the first rendering, not the current language's.
func (s *Store) SavePeerMailPendingParts(ctx context.Context, seq uint64, parts []string, now time.Time) error {
	if seq == 0 || seq > math.MaxInt64 {
		return errors.New("store: pending peer mail needs a positive seq")
	}
	raw, err := encodeStrings(parts)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE peer_mail_pending SET parts_json = ?, updated_at = ? WHERE seq = ?`,
		raw, ms(now), int64(seq))
	return err
}

// ReschedulePeerMailPending records a retry delay for a pending peer letter.
func (s *Store) ReschedulePeerMailPending(ctx context.Context, seq uint64, attempts int, dueAt, now time.Time) error {
	if seq == 0 || seq > math.MaxInt64 || attempts < 0 {
		return errors.New("store: invalid pending peer mail retry")
	}
	_, err := s.db.ExecContext(ctx, `UPDATE peer_mail_pending SET attempts = ?, due_at = ?, updated_at = ? WHERE seq = ?`,
		attempts, ms(dueAt), ms(now), int64(seq))
	return err
}

// CompletePeerMailPending records the delivered peer thread (when set) and
// removes the pending row in one transaction.
func (s *Store) CompletePeerMailPending(ctx context.Context, seq uint64, t PeerThread, now time.Time) error {
	if seq == 0 || seq > math.MaxInt64 {
		return errors.New("store: pending peer mail needs a positive seq")
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		if t.Peer != "" && t.Key != "" {
			if err := putPeerThread(ctx, tx, t, now); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM peer_mail_pending WHERE seq = ?`, int64(seq))
		return err
	})
}

// DropPeerMailPending removes a pending peer letter.
func (s *Store) DropPeerMailPending(ctx context.Context, seq uint64) error {
	if seq == 0 || seq > math.MaxInt64 {
		return errors.New("store: pending peer mail needs a positive seq")
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM peer_mail_pending WHERE seq = ?`, int64(seq))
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
