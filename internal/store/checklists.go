package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"
)

// Checklist is the state of a bridge-owned Telegram message. An empty
// ButtonToken marks one whose message a replacement edit took over.
type Checklist struct {
	MessageID      int64
	ConversationID string
	ThreadID       int64
	Title          string
	Tasks          []ChecklistTask
	Interactive    bool
	ButtonToken    string
	LastTap        string
}

type ChecklistTask struct {
	ID   string `json:"id"`
	Text string `json:"text"`
	Done bool   `json:"done"`
}

// AddChecklist records the message and completes its send reservation together.
func (s *Store) AddChecklist(ctx context.Context, c Checklist, key string, now time.Time) error {
	tasks, err := json.Marshal(c.Tasks)
	if err != nil {
		return err
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO checklists
			(message_id, conversation_id, thread_id, title, tasks, interactive, button_token, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			c.MessageID, c.ConversationID, c.ThreadID, c.Title, string(tasks), c.Interactive, c.ButtonToken, ms(now))
		if err != nil {
			return err
		}
		return finishDelivery(ctx, tx, key, DeliverySent, strconv.FormatInt(c.MessageID, 10), now)
	})
}

func (s *Store) Checklist(ctx context.Context, mid int64) (Checklist, error) {
	c := Checklist{MessageID: mid}
	var tasks string
	err := s.db.QueryRowContext(ctx, `SELECT conversation_id, thread_id, title, tasks, interactive, button_token, last_tap
		FROM checklists WHERE message_id = ?`, mid).
		Scan(&c.ConversationID, &c.ThreadID, &c.Title, &tasks, &c.Interactive, &c.ButtonToken, &c.LastTap)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	if err == nil && json.Unmarshal([]byte(tasks), &c.Tasks) != nil {
		err = errors.New("store: checklist tasks do not decode")
	}
	return c, err
}

// EditChecklist saves the edited message. Its caller serializes edits and taps
// for the same message. A tap also updates the pending batch in this transaction.
func (s *Store) EditChecklist(ctx context.Context, c Checklist, tap *ChecklistTask, at time.Time, quiet time.Duration) error {
	tasks, err := json.Marshal(c.Tasks)
	if err != nil {
		return err
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE checklists SET title = ?, tasks = ?, interactive = ?, button_token = ?, last_tap = ?, updated_at = ?
			WHERE message_id = ?`, c.Title, string(tasks), c.Interactive, c.ButtonToken, c.LastTap, ms(at), c.MessageID)
		if err != nil || tap == nil {
			return err
		}
		return recordChecklistTap(ctx, tx, c, *tap, at, quiet)
	})
}

// RetireChecklist disables a checklist's interactive UI while keeping its
// routing row and any pending webhook batches until they deliver (GC removes
// the row once no batches remain).
func (s *Store) RetireChecklist(ctx context.Context, mid int64, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE checklists SET interactive = 0, button_token = '', updated_at = ? WHERE message_id = ?`, ms(now), mid)
	return err
}

// A change records the state before the first tap and after the latest tap.
type ChecklistChange struct {
	ChecklistTask
	Before bool `json:"before"`
}

type ChecklistBatch struct {
	ID             string
	MessageID      int64
	ConversationID string
	ThreadID       int64
	Title          string
	Changes        []ChecklistChange
	Due            time.Time
}

func recordChecklistTap(ctx context.Context, tx *sql.Tx, c Checklist, tap ChecklistTask, at time.Time, quiet time.Duration) error {
	// A ready batch can be waiting behind another webhook delivery.
	_, err := tx.ExecContext(ctx, `UPDATE checklist_batches SET sealed = 1
		WHERE message_id = ? AND sealed = 0 AND due_at <= ?`, c.MessageID, ms(at))
	if err != nil {
		return err
	}
	var raw string
	err = tx.QueryRowContext(ctx, `DELETE FROM checklist_batches WHERE message_id = ? AND sealed = 0 RETURNING changes`,
		c.MessageID).Scan(&raw)
	var changes []ChecklistChange
	switch {
	case err == nil:
		if json.Unmarshal([]byte(raw), &changes) != nil {
			return errors.New("store: pending checklist changes do not decode")
		}
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	i := slices.IndexFunc(changes, func(ch ChecklistChange) bool { return ch.ID == tap.ID })
	switch {
	case i < 0:
		changes = append(changes, ChecklistChange{ChecklistTask: tap, Before: !tap.Done})
	case changes[i].Before == tap.Done:
		changes = slices.Delete(changes, i, i+1)
	default:
		changes[i].ChecklistTask = tap
	}
	if len(changes) == 0 {
		return nil
	}
	data, err := json.Marshal(changes)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO checklist_batches (id, message_id, title, changes, due_at) VALUES (?, ?, ?, ?, ?)`,
		c.LastTap, c.MessageID, c.Title, string(data), ms(at.Add(quiet)))
	return err
}

func (s *Store) NextChecklistBatch(ctx context.Context) (ChecklistBatch, bool, error) {
	var b ChecklistBatch
	var raw string
	var due int64
	err := s.db.QueryRowContext(ctx, `SELECT b.id, b.message_id, c.conversation_id, c.thread_id, b.title, b.changes, b.due_at
		FROM checklist_batches b JOIN checklists c ON c.message_id = b.message_id
		WHERE b.rowid = (SELECT min(b2.rowid) FROM checklist_batches b2 WHERE b2.message_id = b.message_id)
		ORDER BY b.due_at, b.rowid LIMIT 1`).Scan(&b.ID, &b.MessageID, &b.ConversationID, &b.ThreadID, &b.Title, &raw, &due)
	if err == nil && json.Unmarshal([]byte(raw), &b.Changes) != nil {
		err = errors.New("store: checklist batch changes do not decode")
	}
	b.Due = fromMS(due)
	ok, err := found(err)
	return b, ok, err
}

// SealChecklistBatch freezes the payload for hook retries. A newer tap may
// already have replaced the unsealed batch, in which case nothing is sent.
func (s *Store) SealChecklistBatch(ctx context.Context, id string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE checklist_batches SET sealed = 1 WHERE id = ?`, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n != 0, err
}

// FinishChecklistBatch removes a delivered batch or sets its next attempt.
func (s *Store) FinishChecklistBatch(ctx context.Context, id string, retry time.Time) error {
	if retry.IsZero() {
		_, err := s.db.ExecContext(ctx, `DELETE FROM checklist_batches WHERE id = ?`, id)
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE checklist_batches SET due_at = ? WHERE id = ?`, ms(retry), id)
	return err
}
