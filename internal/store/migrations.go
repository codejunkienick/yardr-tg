package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// migration is one schema version; its statements, then fill, run in one
// transaction with the schema_migrations row that records it.
type migration struct {
	version int
	name    string
	stmts   []string
	fill    func(context.Context, *sql.Tx) error
}

// Timestamps are Unix milliseconds (UTC). Every table but schema_migrations
// is created by v1 or later; later versions only append.
var migrations = []migration{{
	version: 1,
	name:    "initial",
	stmts: []string{
		// Named monotonic cursors: the Telegram getUpdates offset and the
		// yard.sock event sequence.
		`CREATE TABLE cursor (
			name       TEXT PRIMARY KEY,
			value      INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		) STRICT`,
		// The outbound idempotency ledger: one row per delivery key, the
		// request's fingerprint, its status and Telegram's receipt.
		`CREATE TABLE deliveries (
			key         TEXT PRIMARY KEY,
			fingerprint TEXT NOT NULL,
			status      TEXT NOT NULL CHECK (status IN ('pending', 'sent', 'failed', 'ambiguous')),
			receipt     TEXT,
			created_at  INTEGER NOT NULL,
			updated_at  INTEGER NOT NULL
		) STRICT`,
		`CREATE INDEX deliveries_updated ON deliveries (updated_at)`,
		// The message log backing /v1/read: the newest 500 per conversation.
		`CREATE TABLE messages (
			seq             INTEGER PRIMARY KEY AUTOINCREMENT,
			conversation_id TEXT NOT NULL,
			direction       TEXT NOT NULL CHECK (direction IN ('in', 'out')),
			message_id      TEXT NOT NULL,
			sender          TEXT NOT NULL,
			text            TEXT NOT NULL,
			at              INTEGER NOT NULL,
			UNIQUE (conversation_id, direction, message_id)
		) STRICT`,
		`CREATE INDEX messages_conversation ON messages (conversation_id, seq)`,
		// Forum topics of the paired chat: configured ([[topic]]) ones by
		// name, auto-discovered ones by thread id, their name once known.
		`CREATE TABLE topics (
			thread_id     INTEGER PRIMARY KEY CHECK (thread_id > 0),
			name          TEXT,
			kind          TEXT NOT NULL CHECK (kind IN ('configured', 'auto')),
			crew          TEXT NOT NULL,
			name_implicit INTEGER NOT NULL DEFAULT 0 CHECK (name_implicit IN (0, 1)),
			created_at    INTEGER NOT NULL,
			updated_at    INTEGER NOT NULL,
			CHECK (kind = 'auto' OR name IS NOT NULL)
		) STRICT`,
		`CREATE UNIQUE INDEX topics_configured_name ON topics (name COLLATE NOCASE) WHERE kind = 'configured'`,
		// /v1/pin slots: the live pinned message and its content hash.
		`CREATE TABLE pins (
			slot         TEXT PRIMARY KEY,
			message_id   INTEGER,
			content_hash TEXT,
			generation   INTEGER NOT NULL DEFAULT 1,
			revision     INTEGER NOT NULL DEFAULT 0,
			updated_at   INTEGER NOT NULL
		) STRICT`,
		// Telegram card messages and the canonical card each shows; legacy
		// ask:/act: ids map onto the same card.
		`CREATE TABLE cards (
			message_id      INTEGER PRIMARY KEY CHECK (message_id > 0),
			card_id         TEXT NOT NULL,
			legacy_id       TEXT UNIQUE CHECK (legacy_id IS NULL OR legacy_id GLOB 'ask:?*' OR legacy_id GLOB 'act:?*'),
			kind            TEXT NOT NULL,
			conversation_id TEXT NOT NULL,
			state           TEXT NOT NULL CHECK (state IN ('open', 'closed')),
			created_at      INTEGER NOT NULL,
			updated_at      INTEGER NOT NULL,
			closed_at       INTEGER,
			CHECK ((state = 'closed') = (closed_at IS NOT NULL))
		) STRICT`,
		`CREATE INDEX cards_card ON cards (card_id)`,
		`CREATE INDEX cards_closed ON cards (closed_at) WHERE closed_at IS NOT NULL`,
		// Read state of the paired user's messages, and the nudge offer made
		// on an unread one.
		`CREATE TABLE read_states (
			message_id       INTEGER PRIMARY KEY CHECK (message_id > 0),
			conversation_id  TEXT NOT NULL,
			state            TEXT NOT NULL CHECK (state IN ('landed', 'read', 'done')),
			offer            TEXT NOT NULL DEFAULT 'none' CHECK (offer IN ('none', 'offered', 'closed')),
			offer_message_id INTEGER,
			landed_at        INTEGER NOT NULL,
			read_at          INTEGER,
			done_at          INTEGER,
			updated_at       INTEGER NOT NULL
		) STRICT`,
		`CREATE INDEX read_states_conversation ON read_states (conversation_id, state)`,
		`CREATE INDEX read_states_updated ON read_states (updated_at)`,
		// Peer mail mirror: per-peer outbox and inbound cursors (key ''),
		// and the thread map from a mail thread to its Telegram thread.
		`CREATE TABLE peer_mail (
			scope      TEXT NOT NULL CHECK (scope IN ('outbox', 'inbound', 'thread')),
			peer       TEXT NOT NULL,
			key        TEXT NOT NULL,
			cursor     INTEGER,
			thread_id  INTEGER,
			message_id INTEGER,
			updated_at INTEGER NOT NULL,
			PRIMARY KEY (scope, peer, key),
			CHECK ((scope = 'thread') = (key != '')),
			CHECK (scope = 'thread' OR cursor IS NOT NULL)
		) STRICT`,
	},
}, {
	version: 2,
	name:    "card buttons",
	stmts: []string{
		// The guard (turn, held count, revision) a card message was drawn at,
		// so a reconcile redraws it only once the card moved.
		`ALTER TABLE cards ADD COLUMN guard TEXT NOT NULL DEFAULT ''`,
		// One inline button of a card message: an opaque random token (the
		// button's callback_data) bound to the chat, message, card and guard
		// it was drawn for, and what a tap on it does.
		`CREATE TABLE card_buttons (
			token      TEXT PRIMARY KEY CHECK (length(token) BETWEEN 16 AND 48),
			chat_id    INTEGER NOT NULL,
			message_id INTEGER NOT NULL CHECK (message_id > 0),
			card_id    TEXT NOT NULL,
			guard      TEXT NOT NULL,
			verb       TEXT NOT NULL CHECK (verb != ''),
			choice     INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL
		) STRICT`,
		`CREATE INDEX card_buttons_message ON card_buttons (message_id)`,
	},
}, {
	version: 3,
	name:    "read state seq",
	stmts: []string{
		// The yard event seq a message was accepted as, the crew it went to
		// and its Telegram thread: what the event stream's inbox_read,
		// replied and crew_status name, and where typing shows.
		`ALTER TABLE read_states ADD COLUMN seq INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE read_states ADD COLUMN crew TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE read_states ADD COLUMN thread_id INTEGER NOT NULL DEFAULT 0`,
		`CREATE INDEX read_states_open ON read_states (state) WHERE state != 'done'`,
	},
}, {
	version: 4,
	name:    "topic name fold",
	stmts: []string{
		// A configured topic's name folded as config folds it (Unicode,
		// where COLLATE NOCASE folds ASCII only): what names match and
		// conflict by.
		`ALTER TABLE topics ADD COLUMN name_fold TEXT`,
		`DROP INDEX topics_configured_name`,
		`CREATE UNIQUE INDEX topics_configured_fold ON topics (name_fold) WHERE kind = 'configured'`,
	},
	fill: foldTopicNames,
}, {
	version: 5,
	name:    "agent asks and peer mail out",
	stmts: []string{
		// An agent keyboard's ask:<id> (answered once) or act:<id> (tapped
		// any number of times) buttons: the message they went out on, the
		// question as sent and its options as JSON [{"text", "data"}].
		`CREATE TABLE agent_asks (
			id              TEXT PRIMARY KEY CHECK (id GLOB 'ask:?*' OR id GLOB 'act:?*'),
			message_id      INTEGER NOT NULL DEFAULT 0,
			conversation_id TEXT NOT NULL,
			thread_id       INTEGER NOT NULL DEFAULT 0,
			question        TEXT NOT NULL,
			format          TEXT NOT NULL CHECK (format IN ('plain', 'html')),
			media           TEXT NOT NULL CHECK (media IN ('text', 'photo', 'document')),
			options         TEXT NOT NULL,
			answer          TEXT,
			relayed         INTEGER NOT NULL DEFAULT 0 CHECK (relayed IN (0, 1)),
			created_at      INTEGER NOT NULL,
			updated_at      INTEGER NOT NULL
		) STRICT`,
		`CREATE INDEX agent_asks_updated ON agent_asks (updated_at)`,
		// Mail a listed crew member sent to a linked yard, by the link and
		// wire id the yard's peer_message_sent names, until it confirms.
		`CREATE TABLE peer_mail_out (
			peer       TEXT NOT NULL,
			wire_id    TEXT NOT NULL,
			seq        INTEGER NOT NULL CHECK (seq > 0),
			created_at INTEGER NOT NULL,
			PRIMARY KEY (peer, wire_id)
		) STRICT`,
	},
}, {
	version: 6,
	name:    "inline checklists",
	stmts: []string{
		`CREATE TABLE checklists (
			message_id INTEGER PRIMARY KEY CHECK (message_id > 0),
			conversation_id TEXT NOT NULL,
			thread_id INTEGER NOT NULL,
			title TEXT NOT NULL,
			tasks TEXT NOT NULL,
			interactive INTEGER NOT NULL CHECK (interactive IN (0, 1)),
			button_token TEXT NOT NULL,
			last_tap TEXT NOT NULL DEFAULT ''
		) STRICT`,
		`CREATE TABLE checklist_batches (
			id TEXT PRIMARY KEY,
			message_id INTEGER NOT NULL REFERENCES checklists ON DELETE CASCADE,
			title TEXT NOT NULL,
			changes TEXT NOT NULL,
			due_at INTEGER NOT NULL,
			sealed INTEGER NOT NULL DEFAULT 0 CHECK (sealed IN (0, 1))
		) STRICT`,
		`CREATE INDEX checklist_batches_due ON checklist_batches (due_at)`,
		`CREATE UNIQUE INDEX checklist_batches_pending ON checklist_batches (message_id) WHERE sealed = 0`,
	},
}, {
	version: 7,
	name:    "agent asks video and superseded",
	stmts: []string{
		`CREATE TABLE agent_asks_v7 (
			id              TEXT PRIMARY KEY CHECK (id GLOB 'ask:?*' OR id GLOB 'act:?*'),
			message_id      INTEGER NOT NULL DEFAULT 0,
			conversation_id TEXT NOT NULL,
			thread_id       INTEGER NOT NULL DEFAULT 0,
			question        TEXT NOT NULL,
			format          TEXT NOT NULL CHECK (format IN ('plain', 'html')),
			media           TEXT NOT NULL CHECK (media IN ('text', 'photo', 'document', 'video')),
			options         TEXT NOT NULL,
			answer          TEXT,
			relayed         INTEGER NOT NULL DEFAULT 0 CHECK (relayed IN (0, 1)),
			superseded      INTEGER NOT NULL DEFAULT 0 CHECK (superseded IN (0, 1)),
			created_at      INTEGER NOT NULL,
			updated_at      INTEGER NOT NULL
		) STRICT`,
		`INSERT INTO agent_asks_v7 (id, message_id, conversation_id, thread_id, question, format, media, options, answer, relayed, created_at, updated_at)
			SELECT id, message_id, conversation_id, thread_id, question, format, media, options, answer, relayed, created_at, updated_at FROM agent_asks`,
		`DROP TABLE agent_asks`,
		`ALTER TABLE agent_asks_v7 RENAME TO agent_asks`,
		`CREATE INDEX agent_asks_updated ON agent_asks (updated_at)`,
		`ALTER TABLE deliveries ADD COLUMN conversation_id TEXT NOT NULL DEFAULT ''`,
		`CREATE INDEX deliveries_receipt ON deliveries (receipt) WHERE receipt IS NOT NULL`,
	},
}, {
	version: 8,
	name:    "carousels",
	stmts: []string{
		`CREATE TABLE carousels (
			id              TEXT PRIMARY KEY,
			conversation_id TEXT NOT NULL,
			thread_id       INTEGER NOT NULL DEFAULT 0,
			message_id      INTEGER NOT NULL CHECK (message_id > 0),
			current_page    INTEGER NOT NULL DEFAULT 0 CHECK (current_page >= 0),
			format          TEXT NOT NULL CHECK (format IN ('plain', 'html')),
			pages_json      TEXT NOT NULL,
			pick_label      TEXT NOT NULL DEFAULT '',
			actions_json    TEXT NOT NULL DEFAULT '[]',
			picked_value    TEXT NOT NULL DEFAULT '',
			closed          INTEGER NOT NULL DEFAULT 0 CHECK (closed IN (0, 1)),
			created_at      INTEGER NOT NULL,
			updated_at      INTEGER NOT NULL
		) STRICT`,
		`CREATE INDEX carousels_updated ON carousels (updated_at)`,
		`CREATE INDEX carousels_message ON carousels (message_id)`,
	},
}, {
	version: 9,
	name:    "dynamic topic lifecycle",
	stmts: []string{
		`ALTER TABLE topics ADD COLUMN on_demand INTEGER NOT NULL DEFAULT 0 CHECK (on_demand IN (0, 1))`,
		`ALTER TABLE topics ADD COLUMN deleted INTEGER NOT NULL DEFAULT 0 CHECK (deleted IN (0, 1))`,
	},
}, {
	version: 10,
	name:    "checklists updated_at",
	stmts: []string{
		`ALTER TABLE checklists ADD COLUMN updated_at INTEGER NOT NULL DEFAULT 0`,
		`CREATE INDEX checklists_updated ON checklists (updated_at)`,
	},
	fill: func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE checklists SET updated_at = ? WHERE updated_at = 0`, ms(time.Now()))
		return err
	},
}, {
	version: 11,
	name:    "peer mail pending",
	stmts: []string{
		`CREATE TABLE peer_mail_pending (
			seq        INTEGER PRIMARY KEY CHECK (seq > 0),
			incoming   INTEGER NOT NULL CHECK (incoming IN (0, 1)),
			peer       TEXT NOT NULL,
			crew       TEXT NOT NULL DEFAULT '',
			remote     TEXT NOT NULL DEFAULT '',
			text       TEXT NOT NULL DEFAULT '',
			files_json TEXT NOT NULL DEFAULT '[]',
			ready      INTEGER NOT NULL CHECK (ready IN (0, 1)),
			attempts   INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
			due_at     INTEGER NOT NULL,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		) STRICT`,
		`CREATE INDEX peer_mail_pending_due ON peer_mail_pending (due_at, seq)`,
	},
}, {
	version: 12,
	name:    "peer mail parts",
	stmts: []string{
		`ALTER TABLE peer_mail_pending ADD COLUMN parts_json TEXT NOT NULL DEFAULT '[]'`,
	},
}, {
	version: 13,
	name:    "carousel callback replay",
	stmts: []string{
		`ALTER TABLE carousels ADD COLUMN last_callback_id TEXT NOT NULL DEFAULT ''`,
	},
}}

// foldTopic is the key configured topic names match and conflict by.
func foldTopic(name string) string { return strings.ToLower(name) }

// foldTopicNames fills name_fold; of configured topics whose names only
// Unicode folding makes equal, the latest updated keeps the name and the
// rest become auto topics of their crew.
func foldTopicNames(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT thread_id, name FROM topics WHERE kind = 'configured'
		ORDER BY updated_at DESC, thread_id DESC`)
	if err != nil {
		return err
	}
	type topic struct {
		thread int64
		name   string
	}
	var all []topic
	for rows.Next() {
		var t topic
		if err := rows.Scan(&t.thread, &t.name); err != nil {
			rows.Close()
			return err
		}
		all = append(all, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, t := range all {
		fold := foldTopic(t.name)
		q, args := `UPDATE topics SET name_fold = ? WHERE thread_id = ?`, []any{fold, t.thread}
		if seen[fold] {
			q, args = `UPDATE topics SET kind = 'auto' WHERE thread_id = ?`, []any{t.thread}
		}
		seen[fold] = true
		if _, err := tx.ExecContext(ctx, q, args...); err != nil {
			return err
		}
	}
	return nil
}

// SchemaVersion is the newest schema this binary knows.
func SchemaVersion() int { return migrations[len(migrations)-1].version }

func migrate(ctx context.Context, db *sql.DB, now time.Time) error {
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version    INTEGER PRIMARY KEY,
		name       TEXT NOT NULL,
		applied_at INTEGER NOT NULL
	) STRICT`); err != nil {
		return fmt.Errorf("store: create schema_migrations: %w", err)
	}
	var current int
	if err := db.QueryRowContext(ctx, `SELECT coalesce(max(version), 0) FROM schema_migrations`).Scan(&current); err != nil {
		return fmt.Errorf("store: read schema version: %w", err)
	}
	if current > SchemaVersion() {
		return fmt.Errorf("store: database schema v%d is newer than this binary's v%d", current, SchemaVersion())
	}
	for _, m := range migrations {
		if m.version <= current {
			continue
		}
		if err := apply(ctx, db, m, now); err != nil {
			return err
		}
	}
	return nil
}

func apply(ctx context.Context, db *sql.DB, m migration, now time.Time) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: migration v%d: %w", m.version, err)
	}
	defer tx.Rollback()
	// A second process may have applied it while this one waited for the lock.
	var done int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM schema_migrations WHERE version = ?`, m.version).Scan(&done); err != nil {
		return fmt.Errorf("store: migration v%d: %w", m.version, err)
	}
	if done > 0 {
		return nil
	}
	for i, stmt := range m.stmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("store: migration v%d (%s) statement %d: %w", m.version, m.name, i+1, err)
		}
	}
	if m.fill != nil {
		if err := m.fill(ctx, tx); err != nil {
			return fmt.Errorf("store: migration v%d (%s) fill: %w", m.version, m.name, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)`,
		m.version, m.name, ms(now)); err != nil {
		return fmt.Errorf("store: migration v%d: %w", m.version, err)
	}
	return tx.Commit()
}
