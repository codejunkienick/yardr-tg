// Package store is the bridge's durable state: one pure-Go SQLite database
// in WAL mode, written by the one daemon (a single connection) and read by
// CLI invocations, with versioned migrations and TTL garbage collection.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite" // pure-Go driver "sqlite"
)

// Errors a caller branches on.
var (
	ErrNotFound            = errors.New("store: not found")
	ErrFingerprintMismatch = errors.New("store: delivery key reused for a different request")
	ErrTopicNameTaken      = errors.New("store: topic name already recorded on another thread")
	ErrThreadTaken         = errors.New("store: thread already recorded for another topic")
)

// Store is an open bridge database.
type Store struct {
	db *sql.DB
}

// Open opens (creating if needed) the database at path and migrates it to
// SchemaVersion. A schema newer than this binary is refused.
func Open(ctx context.Context, path string) (*Store, error) {
	if path == "" || strings.ContainsAny(path, "?#") {
		return nil, errors.New("store: database path must be non-empty without ? or #")
	}
	dsn := path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)" +
		"&_pragma=synchronous(FULL)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open: %w", err)
	}
	db.SetMaxOpenConns(1) // single-daemon writer; also serialises this process's transactions
	db.SetConnMaxLifetime(0)
	s := &Store{db: db}
	if err := s.check(ctx); err != nil {
		db.Close()
		return nil, err
	}
	if err := migrate(ctx, db, time.Now()); err != nil {
		db.Close()
		return nil, err
	}
	// The database holds chat content: owner-only, WAL sidecars included.
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Chmod(path+suffix, 0o600); err != nil && (suffix == "" || !errors.Is(err, fs.ErrNotExist)) {
			db.Close()
			return nil, errors.New("store: database permissions cannot be tightened")
		}
	}
	return s, nil
}

// OpenReadOnly opens an existing database for reading only, as a CLI
// invocation beside the running daemon does: nothing is created or
// migrated, and a schema newer than this binary is refused.
func OpenReadOnly(ctx context.Context, path string) (*Store, error) {
	if path == "" || strings.ContainsAny(path, "?#") {
		return nil, errors.New("store: database path must be non-empty without ? or #")
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, fmt.Errorf("store: open: %w", err)
	}
	var v int
	if err := db.QueryRowContext(ctx, `SELECT coalesce(max(version), 0) FROM schema_migrations`).Scan(&v); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: read schema version: %w", err)
	}
	if v > SchemaVersion() {
		db.Close()
		return nil, fmt.Errorf("store: database schema v%d is newer than this binary's v%d", v, SchemaVersion())
	}
	return &Store{db: db}, nil
}

func (s *Store) check(ctx context.Context) error {
	var mode string
	if err := s.db.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&mode); err != nil {
		return fmt.Errorf("store: open: %w", err)
	}
	if mode != "wal" {
		return fmt.Errorf("store: journal mode is %q, want wal", mode)
	}
	return nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// tx runs fn in one immediate transaction.
func (s *Store) tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin: %w", err)
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func ms(t time.Time) int64 { return t.UnixMilli() }

func fromMS(v int64) time.Time { return time.UnixMilli(v).UTC() }

func fromNullMS(v sql.NullInt64) time.Time {
	if !v.Valid {
		return time.Time{}
	}
	return fromMS(v.Int64)
}

func nullInt(v int64) sql.NullInt64 { return sql.NullInt64{Int64: v, Valid: v != 0} }

func nullString(v string) sql.NullString { return sql.NullString{String: v, Valid: v != ""} }

func found(err error) (bool, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// ---- cursor ------------------------------------------------------------

// Cursor names.
const (
	CursorTelegramOffset = "telegram_offset"
	CursorYardEventSeq   = "yard_event_seq"
)

// Cursor is the stored value of a named cursor, and whether it is set.
func (s *Store) Cursor(ctx context.Context, name string) (int64, bool, error) {
	var v int64
	ok, err := found(s.db.QueryRowContext(ctx, `SELECT value FROM cursor WHERE name = ?`, name).Scan(&v))
	return v, ok, err
}

// AdvanceCursor raises a named cursor to value, never lowering it, and
// returns the value now stored.
func (s *Store) AdvanceCursor(ctx context.Context, name string, value int64, now time.Time) (int64, error) {
	var v int64
	err := s.db.QueryRowContext(ctx, `INSERT INTO cursor (name, value, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (name) DO UPDATE SET value = max(value, excluded.value), updated_at = excluded.updated_at
		RETURNING value`, name, value, ms(now)).Scan(&v)
	return v, err
}

// ---- deliveries --------------------------------------------------------

// DeliveryStatus is where one outbound delivery stands.
type DeliveryStatus string

// Delivery statuses: pending is reserved and maybe in flight; failed is known
// not sent; ambiguous may have been sent and is never retried automatically.
const (
	DeliveryPending   DeliveryStatus = "pending"
	DeliverySent      DeliveryStatus = "sent"
	DeliveryFailed    DeliveryStatus = "failed"
	DeliveryAmbiguous DeliveryStatus = "ambiguous"
)

// Delivery is one row of the idempotency ledger.
type Delivery struct {
	Key            string
	Fingerprint    string
	Status         DeliveryStatus
	Receipt        string
	ConversationID string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

const deliveryCols = `key, fingerprint, status, receipt, conversation_id, created_at, updated_at`

func scanDelivery(row interface{ Scan(...any) error }) (Delivery, error) {
	var d Delivery
	var receipt sql.NullString
	var created, updated int64
	err := row.Scan(&d.Key, &d.Fingerprint, &d.Status, &receipt, &d.ConversationID, &created, &updated)
	d.Receipt, d.CreatedAt, d.UpdatedAt = receipt.String, fromMS(created), fromMS(updated)
	return d, err
}

// ReserveDelivery claims key for one send in one transaction. reserved is
// true when the caller now holds the key and may send: a new key, or one
// whose last attempt is known failed. Otherwise the saved row is returned.
// The same key with another fingerprint is ErrFingerprintMismatch.
func (s *Store) ReserveDelivery(ctx context.Context, key, fingerprint string, now time.Time) (Delivery, bool, error) {
	return s.ReserveDeliveryIn(ctx, key, fingerprint, "", now)
}

// ReserveDeliveryIn is ReserveDelivery that also records conversationID on
// the ledger row so outbound routing and replays survive message-log eviction.
func (s *Store) ReserveDeliveryIn(ctx context.Context, key, fingerprint, conversationID string, now time.Time) (Delivery, bool, error) {
	if key == "" || fingerprint == "" {
		return Delivery{}, false, errors.New("store: delivery key and fingerprint are required")
	}
	var d Delivery
	var reserved bool
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var err error
		d, reserved, err = reserveDelivery(ctx, tx, key, fingerprint, conversationID, now)
		return err
	})
	return d, reserved, err
}

func reserveDelivery(ctx context.Context, tx *sql.Tx, key, fingerprint, conversationID string, now time.Time) (Delivery, bool, error) {
	saved, err := scanDelivery(tx.QueryRowContext(ctx, `SELECT `+deliveryCols+` FROM deliveries WHERE key = ?`, key))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		d := Delivery{Key: key, Fingerprint: fingerprint, Status: DeliveryPending, ConversationID: conversationID, CreatedAt: fromMS(ms(now)), UpdatedAt: fromMS(ms(now))}
		_, err = tx.ExecContext(ctx, `INSERT INTO deliveries (`+deliveryCols+`) VALUES (?, ?, ?, NULL, ?, ?, ?)`,
			key, fingerprint, DeliveryPending, conversationID, ms(now), ms(now))
		return d, true, err
	case err != nil:
		return Delivery{}, false, err
	case saved.Fingerprint != fingerprint:
		return Delivery{}, false, ErrFingerprintMismatch
	case saved.Status == DeliveryFailed:
		saved.Status, saved.Receipt, saved.ConversationID, saved.UpdatedAt = DeliveryPending, "", conversationID, fromMS(ms(now))
		_, err = tx.ExecContext(ctx, `UPDATE deliveries SET status = ?, receipt = NULL, conversation_id = ?, updated_at = ? WHERE key = ?`,
			DeliveryPending, conversationID, ms(now), key)
		return saved, true, err
	default:
		return saved, false, nil
	}
}

// FinishDelivery records the outcome of a reserved delivery.
func (s *Store) FinishDelivery(ctx context.Context, key string, status DeliveryStatus, receipt string, now time.Time) error {
	return finishDelivery(ctx, s.db, key, status, receipt, now)
}

func finishDelivery(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, key string, status DeliveryStatus, receipt string, now time.Time) error {
	if status != DeliverySent && status != DeliveryFailed && status != DeliveryAmbiguous {
		return fmt.Errorf("store: delivery outcome %q is not sent, failed or ambiguous", status)
	}
	res, err := db.ExecContext(ctx, `UPDATE deliveries SET status = ?, receipt = ?, updated_at = ? WHERE key = ?`,
		status, nullString(receipt), ms(now), key)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Delivery is the ledger row of key.
func (s *Store) Delivery(ctx context.Context, key string) (Delivery, bool, error) {
	d, err := scanDelivery(s.db.QueryRowContext(ctx, `SELECT `+deliveryCols+` FROM deliveries WHERE key = ?`, key))
	ok, err := found(err)
	return d, ok, err
}

// OpenAlerts returns sent deliveries in a colon-delimited namespace with
// no resolution claim. Callers still reserve the claim before acting.
func (s *Store) OpenAlerts(ctx context.Context, namespace string) ([]Delivery, error) {
	// The byte after ':' is ';'. This range uses the key index and treats
	// underscores in crew names literally.
	rows, err := s.db.QueryContext(ctx, `SELECT `+deliveryCols+` FROM deliveries a
		WHERE key >= ? AND key < ? AND status = ? AND receipt <> ''
		AND NOT EXISTS (SELECT 1 FROM deliveries WHERE key = a.key || ':resolved')`,
		namespace+":", namespace+";", DeliverySent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var alerts []Delivery
	for rows.Next() {
		d, err := scanDelivery(rows)
		if err != nil {
			return nil, err
		}
		alerts = append(alerts, d)
	}
	return alerts, rows.Err()
}

// ---- messages ----------------------------------------------------------

// MessageLogKeep is how many messages the log keeps per conversation.
const MessageLogKeep = 500

// Message directions.
const (
	DirectionIn  = "in"
	DirectionOut = "out"
)

// Message is one logged message.
type Message struct {
	Seq            int64
	ConversationID string
	Direction      string
	MessageID      string
	Sender         string
	Text           string
	At             time.Time
}

const messageCols = `seq, conversation_id, direction, message_id, sender, text, at`

func scanMessage(row interface{ Scan(...any) error }) (Message, error) {
	var m Message
	var at int64
	err := row.Scan(&m.Seq, &m.ConversationID, &m.Direction, &m.MessageID, &m.Sender, &m.Text, &at)
	m.At = fromMS(at)
	return m, err
}

// LogMessage adds m once (a replay adds nothing) and trims its conversation
// to the newest MessageLogKeep, in one transaction.
func (s *Store) LogMessage(ctx context.Context, m Message) (bool, error) {
	if m.ConversationID == "" || m.MessageID == "" {
		return false, errors.New("store: message needs a conversation and a message id")
	}
	if m.Direction != DirectionIn && m.Direction != DirectionOut {
		return false, fmt.Errorf("store: message direction %q is not in or out", m.Direction)
	}
	inserted := false
	err := s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO messages
			(conversation_id, direction, message_id, sender, text, at) VALUES (?, ?, ?, ?, ?, ?)`,
			m.ConversationID, m.Direction, m.MessageID, m.Sender, m.Text, ms(m.At))
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		inserted = n == 1
		_, err = tx.ExecContext(ctx, `DELETE FROM messages WHERE conversation_id = ? AND seq <= (
			SELECT seq FROM messages WHERE conversation_id = ? ORDER BY seq DESC LIMIT 1 OFFSET ?)`,
			m.ConversationID, m.ConversationID, MessageLogKeep)
		return err
	})
	return inserted, err
}

// ReplaceMessage records or updates a logged message in place and trims its
// conversation to the newest MessageLogKeep.
func (s *Store) ReplaceMessage(ctx context.Context, m Message) error {
	if m.ConversationID == "" || m.MessageID == "" {
		return errors.New("store: message needs a conversation and a message id")
	}
	if m.Direction != DirectionIn && m.Direction != DirectionOut {
		return fmt.Errorf("store: message direction %q is not in or out", m.Direction)
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO messages
			(conversation_id, direction, message_id, sender, text, at) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (conversation_id, direction, message_id) DO UPDATE SET sender = excluded.sender, text = excluded.text, at = excluded.at`,
			m.ConversationID, m.Direction, m.MessageID, m.Sender, m.Text, ms(m.At))
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM messages WHERE conversation_id = ? AND seq <= (
			SELECT seq FROM messages WHERE conversation_id = ? ORDER BY seq DESC LIMIT 1 OFFSET ?)`,
			m.ConversationID, m.ConversationID, MessageLogKeep)
		return err
	})
}

// ReadMessages is the newest limit messages of a conversation, oldest first.
func (s *Store) ReadMessages(ctx context.Context, conversationID string, limit int) ([]Message, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+messageCols+`
		FROM messages WHERE conversation_id = ? ORDER BY seq DESC LIMIT ?`, conversationID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, rows.Err()
}

// MessageByID finds a logged message in one conversation. If both directions
// have the same ID, the most recently logged entry wins.
func (s *Store) MessageByID(ctx context.Context, conversationID, messageID string) (Message, bool, error) {
	m, err := scanMessage(s.db.QueryRowContext(ctx, `SELECT `+messageCols+`
		FROM messages WHERE conversation_id = ? AND message_id = ? ORDER BY seq DESC LIMIT 1`, conversationID, messageID))
	ok, err := found(err)
	return m, ok, err
}

// OutboundConversation returns the conversation an outbound message_id was
// logged, bound as an ask, or recorded in the delivery ledger in, if known.
func (s *Store) OutboundConversation(ctx context.Context, messageID string) (string, bool, error) {
	var conv string
	ok, err := found(s.db.QueryRowContext(ctx, `SELECT conversation_id FROM messages
		WHERE direction = 'out' AND message_id = ? ORDER BY seq DESC LIMIT 1`, messageID).Scan(&conv))
	if ok || err != nil {
		return conv, ok, err
	}
	if mid, perr := strconv.ParseInt(messageID, 10, 64); perr == nil && mid > 0 {
		ok, err = found(s.db.QueryRowContext(ctx, `SELECT conversation_id FROM agent_asks
			WHERE message_id = ? ORDER BY updated_at DESC LIMIT 1`, mid).Scan(&conv))
		if ok || err != nil {
			return conv, ok, err
		}
	}
	ok, err = found(s.db.QueryRowContext(ctx, `SELECT conversation_id FROM deliveries
		WHERE status = 'sent' AND conversation_id != '' AND receipt = ? ORDER BY updated_at DESC LIMIT 1`, messageID).Scan(&conv))
	if ok || err != nil {
		return conv, ok, err
	}
	ok, err = found(s.db.QueryRowContext(ctx, `SELECT conversation_id FROM deliveries
		WHERE status = 'sent' AND conversation_id != '' AND instr(',' || receipt || ',', ',' || ? || ',') > 0 ORDER BY updated_at DESC LIMIT 1`, messageID).Scan(&conv))
	return conv, ok, err
}

// ---- topics ------------------------------------------------------------

// Topic kinds.
const (
	TopicConfigured = "configured"
	TopicAuto       = "auto"
)

// Topic is one forum topic of the paired chat.
type Topic struct {
	ThreadID     int64
	Name         string // empty for an auto topic whose name is not yet known
	Kind         string
	Crew         string
	NameImplicit bool
	OnDemand     bool
	Deleted      bool
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

const topicCols = `thread_id, name, kind, crew, name_implicit, created_at, updated_at`
const topicFields = topicCols + `, on_demand, deleted`

func scanTopic(row interface{ Scan(...any) error }) (Topic, error) {
	var t Topic
	var name sql.NullString
	var created, updated int64
	err := row.Scan(&t.ThreadID, &name, &t.Kind, &t.Crew, &t.NameImplicit, &created, &updated, &t.OnDemand, &t.Deleted)
	t.Name, t.CreatedAt, t.UpdatedAt = name.String, fromMS(created), fromMS(updated)
	return t, err
}

// RecordTopic records a configured topic's thread in one transaction. The
// same name on the same thread is a no-op (its crew updated);
// ErrTopicNameTaken and ErrThreadTaken refuse a conflicting record.
func (s *Store) RecordTopic(ctx context.Context, name string, threadID int64, crew string, now time.Time) error {
	if name == "" || threadID <= 0 || crew == "" {
		return errors.New("store: topic needs a name, a positive thread id and a crew")
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		fold := foldTopic(name)
		held, err := scanTopic(tx.QueryRowContext(ctx, `SELECT `+topicFields+` FROM topics
			WHERE kind = 'configured' AND name_fold = ?`, fold))
		if err == nil && held.ThreadID != threadID {
			return ErrTopicNameTaken
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		other, err := scanTopic(tx.QueryRowContext(ctx, `SELECT `+topicFields+` FROM topics WHERE thread_id = ?`, threadID))
		if err == nil && (other.Kind != TopicConfigured || foldTopic(other.Name) != fold) {
			return ErrThreadTaken
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO topics (`+topicCols+`, name_fold) VALUES (?, ?, 'configured', ?, 0, ?, ?, ?)
			ON CONFLICT (thread_id) DO UPDATE SET crew = excluded.crew, updated_at = excluded.updated_at`,
			threadID, name, crew, ms(now), ms(now), fold)
		return err
	})
}

// RecordOnDemandTopic registers a topic created via the bridge, claiming any
// auto-discovery row for the same thread.
func (s *Store) RecordOnDemandTopic(ctx context.Context, threadID int64, name, crew string, now time.Time) error {
	res, err := s.db.ExecContext(ctx, `INSERT INTO topics (`+topicCols+`, on_demand)
		VALUES (?, ?, 'auto', ?, 0, ?, ?, 1)
		ON CONFLICT(thread_id) DO UPDATE SET name = excluded.name, crew = excluded.crew,
			name_implicit = 0, on_demand = 1, updated_at = excluded.updated_at
		WHERE kind = 'auto' AND on_demand = 0 AND deleted = 0`, threadID, name, crew, ms(now), ms(now))
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return ErrThreadTaken
	}
	return err
}

// MarkTopicDeleted keeps a tombstone for late updates to a deleted thread.
func (s *Store) MarkTopicDeleted(ctx context.Context, threadID int64, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE topics SET deleted = 1, updated_at = ? WHERE thread_id = ? AND kind = 'auto'`,
		ms(now), threadID)
	return err
}

// AddAutoTopic records a topic the user created, once; true when this call
// inserted it.
func (s *Store) AddAutoTopic(ctx context.Context, threadID int64, crew string, now time.Time) (bool, error) {
	if threadID <= 0 || crew == "" {
		return false, errors.New("store: auto topic needs a positive thread id and a crew")
	}
	res, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO topics (`+topicCols+`) VALUES (?, NULL, 'auto', ?, 0, ?, ?)`,
		threadID, crew, ms(now), ms(now))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// SetAutoTopicName sets an auto topic's Telegram name; with unnamedOnly only
// while it has none. False when no row changed.
func (s *Store) SetAutoTopicName(ctx context.Context, threadID int64, name string, implicit, unnamedOnly bool, now time.Time) (bool, error) {
	q := `UPDATE topics SET name = ?, name_implicit = ?, updated_at = ? WHERE thread_id = ? AND kind = 'auto' AND deleted = 0`
	if unnamedOnly {
		q += ` AND name IS NULL`
	}
	res, err := s.db.ExecContext(ctx, q, nullString(name), implicit, ms(now), threadID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// TopicByThread is the topic of a thread id.
func (s *Store) TopicByThread(ctx context.Context, threadID int64) (Topic, bool, error) {
	t, err := scanTopic(s.db.QueryRowContext(ctx, `SELECT `+topicFields+` FROM topics WHERE thread_id = ?`, threadID))
	ok, err := found(err)
	return t, ok, err
}

// ConfiguredTopic is the configured topic of a name, ignoring case.
func (s *Store) ConfiguredTopic(ctx context.Context, name string) (Topic, bool, error) {
	t, err := scanTopic(s.db.QueryRowContext(ctx, `SELECT `+topicFields+` FROM topics
		WHERE kind = 'configured' AND name_fold = ?`, foldTopic(name)))
	ok, err := found(err)
	return t, ok, err
}

// Topics lists every topic by thread id.
func (s *Store) Topics(ctx context.Context) ([]Topic, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+topicFields+` FROM topics ORDER BY thread_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Topic
	for rows.Next() {
		t, err := scanTopic(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// DeleteTopic forgets a thread's topic.
func (s *Store) DeleteTopic(ctx context.Context, threadID int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM topics WHERE thread_id = ?`, threadID)
	return err
}

// ---- pins --------------------------------------------------------------

// Pin is one /v1/pin slot. MessageID 0 means no live pinned message.
type Pin struct {
	Slot        string
	MessageID   int64
	ContentHash string
	Generation  int64
	Revision    int64
	UpdatedAt   time.Time
}

// Pin is the state of slot.
func (s *Store) Pin(ctx context.Context, slot string) (Pin, bool, error) {
	p := Pin{Slot: slot}
	var mid sql.NullInt64
	var hash sql.NullString
	var updated int64
	err := s.db.QueryRowContext(ctx, `SELECT message_id, content_hash, generation, revision, updated_at
		FROM pins WHERE slot = ?`, slot).Scan(&mid, &hash, &p.Generation, &p.Revision, &updated)
	p.MessageID, p.ContentHash, p.UpdatedAt = mid.Int64, hash.String, fromMS(updated)
	ok, err := found(err)
	return p, ok, err
}

// PutPin stores a slot's state whole. Generation below 1 is stored as 1.
func (s *Store) PutPin(ctx context.Context, p Pin, now time.Time) error {
	if p.Slot == "" {
		return errors.New("store: pin needs a slot")
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO pins (slot, message_id, content_hash, generation, revision, updated_at)
		VALUES (?, ?, ?, max(?, 1), ?, ?)
		ON CONFLICT (slot) DO UPDATE SET message_id = excluded.message_id, content_hash = excluded.content_hash,
			generation = excluded.generation, revision = excluded.revision, updated_at = excluded.updated_at`,
		p.Slot, nullInt(p.MessageID), nullString(p.ContentHash), p.Generation, p.Revision, ms(now))
	return err
}

// PinsWithPrefix lists the pins whose slot starts with prefix.
func (s *Store) PinsWithPrefix(ctx context.Context, prefix string) ([]Pin, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT slot, message_id FROM pins WHERE substr(slot, 1, length(?1)) = ?1`, prefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Pin
	for rows.Next() {
		var p Pin
		var mid sql.NullInt64
		if err := rows.Scan(&p.Slot, &mid); err != nil {
			return nil, err
		}
		p.MessageID = mid.Int64
		out = append(out, p)
	}
	return out, rows.Err()
}

// DeletePin forgets a slot.
func (s *Store) DeletePin(ctx context.Context, slot string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM pins WHERE slot = ?`, slot)
	return err
}
