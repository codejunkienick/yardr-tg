package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ---- cards -------------------------------------------------------------

// Card states.
const (
	CardOpen   = "open"
	CardClosed = "closed"
)

// Card is one Telegram message showing a canonical card. LegacyID, when
// set, is the card's ask:<id> or act:<id> form from the Python bridge.
type Card struct {
	MessageID      int64
	CardID         string
	LegacyID       string
	Kind           string
	ConversationID string
	// Guard is the card's turn, held count or revision as the message
	// shows it, in the caller's own spelling.
	Guard     string
	State     string
	CreatedAt time.Time
	UpdatedAt time.Time
	ClosedAt  time.Time // zero while open
}

const cardCols = `message_id, card_id, legacy_id, kind, conversation_id, guard, state, created_at, updated_at, closed_at`

func scanCard(row interface{ Scan(...any) error }) (Card, error) {
	var c Card
	var legacy sql.NullString
	var created, updated int64
	var closed sql.NullInt64
	err := row.Scan(&c.MessageID, &c.CardID, &legacy, &c.Kind, &c.ConversationID, &c.Guard, &c.State, &created, &updated, &closed)
	c.LegacyID, c.CreatedAt, c.UpdatedAt, c.ClosedAt = legacy.String, fromMS(created), fromMS(updated), fromNullMS(closed)
	return c, err
}

// PutCard records the card a message shows, open; a message already
// recorded is re-pointed (and reopened), keeping its created_at.
func (s *Store) PutCard(ctx context.Context, c Card, now time.Time) error {
	return putCard(ctx, s.db, c, now)
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func putCard(ctx context.Context, db execer, c Card, now time.Time) error {
	if c.MessageID <= 0 || c.CardID == "" || c.Kind == "" || c.ConversationID == "" {
		return errors.New("store: card needs a message id, card id, kind and conversation")
	}
	if c.LegacyID != "" && !(strings.HasPrefix(c.LegacyID, "ask:") || strings.HasPrefix(c.LegacyID, "act:")) {
		return errors.New("store: card legacy id must start with ask: or act:")
	}
	_, err := db.ExecContext(ctx, `INSERT INTO cards (`+cardCols+`) VALUES (?, ?, ?, ?, ?, ?, 'open', ?, ?, NULL)
		ON CONFLICT (message_id) DO UPDATE SET card_id = excluded.card_id, legacy_id = excluded.legacy_id,
			kind = excluded.kind, conversation_id = excluded.conversation_id, guard = excluded.guard, state = 'open',
			updated_at = excluded.updated_at, closed_at = NULL`,
		c.MessageID, c.CardID, nullString(c.LegacyID), c.Kind, c.ConversationID, c.Guard, ms(now), ms(now))
	return err
}

// CardByMessage is the card a Telegram message shows.
func (s *Store) CardByMessage(ctx context.Context, messageID int64) (Card, bool, error) {
	c, err := scanCard(s.db.QueryRowContext(ctx, `SELECT `+cardCols+` FROM cards WHERE message_id = ?`, messageID))
	ok, err := found(err)
	return c, ok, err
}

// CardByLegacyID is the card a legacy ask:/act: id maps to.
func (s *Store) CardByLegacyID(ctx context.Context, legacyID string) (Card, bool, error) {
	c, err := scanCard(s.db.QueryRowContext(ctx, `SELECT `+cardCols+` FROM cards WHERE legacy_id = ?`, legacyID))
	ok, err := found(err)
	return c, ok, err
}

// CardMessages lists every message showing a canonical card, oldest first.
func (s *Store) CardMessages(ctx context.Context, cardID string) ([]Card, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+cardCols+` FROM cards WHERE card_id = ? ORDER BY message_id`, cardID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Card
	for rows.Next() {
		c, err := scanCard(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// CloseCard closes every open message of a canonical card; it returns how
// many it closed (0 when already closed or unknown).
func (s *Store) CloseCard(ctx context.Context, cardID string, now time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE cards SET state = 'closed', closed_at = ?, updated_at = ?
		WHERE card_id = ? AND state = 'open'`, ms(now), ms(now), cardID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ---- read states -------------------------------------------------------

// Read states, in the only order a message moves through them.
const (
	ReadLanded = "landed"
	ReadRead   = "read"
	ReadDone   = "done"
)

// Nudge offer states of an unread message.
const (
	OfferNone    = "none"
	OfferOffered = "offered"
	OfferClosed  = "closed"
)

var readRank = map[string]int{ReadLanded: 0, ReadRead: 1, ReadDone: 2}

// ReadState is where one of the paired user's messages stands.
type ReadState struct {
	MessageID      int64
	ConversationID string
	ThreadID       int64
	Seq            int64 // the yard event the message was accepted as; 0 unknown
	Crew           string
	State          string
	Offer          string
	OfferMessageID int64
	LandedAt       time.Time
	ReadAt         time.Time
	DoneAt         time.Time
	UpdatedAt      time.Time
}

const readCols = `message_id, conversation_id, state, offer, offer_message_id, landed_at, read_at, done_at, updated_at,
	seq, crew, thread_id`

func scanReadState(row interface{ Scan(...any) error }) (ReadState, error) {
	var r ReadState
	var offerMID, readAt, doneAt sql.NullInt64
	var landed, updated int64
	err := row.Scan(&r.MessageID, &r.ConversationID, &r.State, &r.Offer, &offerMID, &landed, &readAt, &doneAt, &updated,
		&r.Seq, &r.Crew, &r.ThreadID)
	r.OfferMessageID, r.LandedAt, r.ReadAt, r.DoneAt, r.UpdatedAt =
		offerMID.Int64, fromMS(landed), fromNullMS(readAt), fromNullMS(doneAt), fromMS(updated)
	return r, err
}

// MarkLanded starts tracking a message the yard accepted; true when new.
func (s *Store) MarkLanded(ctx context.Context, messageID int64, conversationID string, now time.Time) (bool, error) {
	return s.Land(ctx, ReadState{MessageID: messageID, ConversationID: conversationID}, now)
}

// Land starts tracking a message the yard accepted as event r.Seq for
// r.Crew, written in thread r.ThreadID; true when new.
func (s *Store) Land(ctx context.Context, r ReadState, now time.Time) (bool, error) {
	if r.MessageID <= 0 || r.ConversationID == "" {
		return false, errors.New("store: read state needs a positive message id and a conversation")
	}
	res, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO read_states
		(message_id, conversation_id, state, landed_at, updated_at, seq, crew, thread_id)
		VALUES (?, ?, 'landed', ?, ?, ?, ?, ?)`, r.MessageID, r.ConversationID, ms(now), ms(now), r.Seq, r.Crew, r.ThreadID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// OpenReadStates lists every message not yet done, oldest first.
func (s *Store) OpenReadStates(ctx context.Context) ([]ReadState, error) {
	return s.readStates(ctx, `WHERE state != 'done' ORDER BY message_id`)
}

func (s *Store) readStates(ctx context.Context, where string, args ...any) ([]ReadState, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+readCols+` FROM read_states `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ReadState
	for rows.Next() {
		r, err := scanReadState(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// LastInbound is the newest message the yard accepted from the paired
// user on a conversation ("" for any), by the message log: a transcript's
// second relay is not a Telegram message and is passed over.
func (s *Store) LastInbound(ctx context.Context, conversationID string) (int64, bool, error) {
	var id int64
	ok, err := found(s.db.QueryRowContext(ctx, `SELECT CAST(message_id AS INTEGER) FROM messages
		WHERE direction = 'in' AND (? = '' OR conversation_id = ?) AND message_id NOT GLOB '*[^0-9]*'
		ORDER BY seq DESC LIMIT 1`, conversationID, conversationID).Scan(&id))
	return id, ok, err
}

// AdvanceReadState moves a message forward to state (read or done), never
// back; true when it moved. Reaching done without read sets read_at too.
func (s *Store) AdvanceReadState(ctx context.Context, messageID int64, state string, now time.Time) (bool, error) {
	rank, ok := readRank[state]
	if !ok || state == ReadLanded {
		return false, fmt.Errorf("store: read state %q is not read or done", state)
	}
	moved := false
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var current string
		err := tx.QueryRowContext(ctx, `SELECT state FROM read_states WHERE message_id = ?`, messageID).Scan(&current)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if readRank[current] >= rank {
			return nil
		}
		moved = true
		var doneAt sql.NullInt64
		if state == ReadDone {
			doneAt = nullInt(ms(now))
		}
		_, err = tx.ExecContext(ctx, `UPDATE read_states SET state = ?, read_at = coalesce(read_at, ?),
			done_at = coalesce(done_at, ?), updated_at = ? WHERE message_id = ?`,
			state, ms(now), doneAt, ms(now), messageID)
		return err
	})
	return moved, err
}

// SetNudgeOffer records the nudge offer state of a message and the offer
// card's message id (0 for none); false when the message is not tracked.
func (s *Store) SetNudgeOffer(ctx context.Context, messageID int64, offer string, offerMessageID int64, now time.Time) (bool, error) {
	if offer != OfferNone && offer != OfferOffered && offer != OfferClosed {
		return false, fmt.Errorf("store: nudge offer %q is not none, offered or closed", offer)
	}
	res, err := s.db.ExecContext(ctx, `UPDATE read_states SET offer = ?, offer_message_id = ?, updated_at = ?
		WHERE message_id = ?`, offer, nullInt(offerMessageID), ms(now), messageID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// ReadStateOf is the read state of a message.
func (s *Store) ReadStateOf(ctx context.Context, messageID int64) (ReadState, bool, error) {
	r, err := scanReadState(s.db.QueryRowContext(ctx, `SELECT `+readCols+` FROM read_states WHERE message_id = ?`, messageID))
	ok, err := found(err)
	return r, ok, err
}

// Unread lists a conversation's landed (unread) messages, oldest first.
func (s *Store) Unread(ctx context.Context, conversationID string) ([]ReadState, error) {
	return s.readStates(ctx, `WHERE conversation_id = ? AND state = 'landed' ORDER BY message_id`, conversationID)
}

// ---- peer mail ---------------------------------------------------------

// Peer mail cursor scopes.
const (
	PeerOutbox  = "outbox"
	PeerInbound = "inbound"
)

// PeerThread maps one mail thread of a peer to its Telegram thread and the
// message replies attach to.
type PeerThread struct {
	Peer      string
	Key       string
	ThreadID  int64
	MessageID int64
	UpdatedAt time.Time
}

func peerScope(scope string) error {
	if scope != PeerOutbox && scope != PeerInbound {
		return fmt.Errorf("store: peer mail scope %q is not outbox or inbound", scope)
	}
	return nil
}

// PeerCursor is a peer's outbox or inbound mirror cursor.
func (s *Store) PeerCursor(ctx context.Context, scope, peer string) (int64, bool, error) {
	if err := peerScope(scope); err != nil {
		return 0, false, err
	}
	var v int64
	ok, err := found(s.db.QueryRowContext(ctx, `SELECT cursor FROM peer_mail
		WHERE scope = ? AND peer = ? AND key = ''`, scope, peer).Scan(&v))
	return v, ok, err
}

// AdvancePeerCursor raises a peer's mirror cursor, never lowering it, and
// returns the value now stored.
func (s *Store) AdvancePeerCursor(ctx context.Context, scope, peer string, value int64, now time.Time) (int64, error) {
	if err := peerScope(scope); err != nil {
		return 0, err
	}
	if peer == "" {
		return 0, errors.New("store: peer mail cursor needs a peer")
	}
	var v int64
	err := s.db.QueryRowContext(ctx, `INSERT INTO peer_mail (scope, peer, key, cursor, updated_at) VALUES (?, ?, '', ?, ?)
		ON CONFLICT (scope, peer, key) DO UPDATE SET cursor = max(cursor, excluded.cursor), updated_at = excluded.updated_at
		RETURNING cursor`, scope, peer, value, ms(now)).Scan(&v)
	return v, err
}

// PutPeerThread records where a peer's mail thread lives in Telegram.
func (s *Store) PutPeerThread(ctx context.Context, t PeerThread, now time.Time) error {
	return putPeerThread(ctx, s.db, t, now)
}

func putPeerThread(ctx context.Context, db execer, t PeerThread, now time.Time) error {
	if t.Peer == "" || t.Key == "" {
		return errors.New("store: peer thread needs a peer and a key")
	}
	_, err := db.ExecContext(ctx, `INSERT INTO peer_mail (scope, peer, key, thread_id, message_id, updated_at)
		VALUES ('thread', ?, ?, ?, ?, ?)
		ON CONFLICT (scope, peer, key) DO UPDATE SET thread_id = excluded.thread_id,
			message_id = excluded.message_id, updated_at = excluded.updated_at`,
		t.Peer, t.Key, nullInt(t.ThreadID), nullInt(t.MessageID), ms(now))
	return err
}

// PeerThreadOf is the Telegram place of a peer's mail thread.
func (s *Store) PeerThreadOf(ctx context.Context, peer, key string) (PeerThread, bool, error) {
	t := PeerThread{Peer: peer, Key: key}
	var thread, mid sql.NullInt64
	var updated int64
	err := s.db.QueryRowContext(ctx, `SELECT thread_id, message_id, updated_at FROM peer_mail
		WHERE scope = 'thread' AND peer = ? AND key = ?`, peer, key).Scan(&thread, &mid, &updated)
	t.ThreadID, t.MessageID, t.UpdatedAt = thread.Int64, mid.Int64, fromMS(updated)
	ok, err := found(err)
	return t, ok, err
}
