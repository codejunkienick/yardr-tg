package store

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// BeginReplacement records, before Telegram is asked to edit messageID, the
// asks of the replacement held under key (associated with messageID so a later
// reconciliation retires them even if FinishReplacement aborts) and the message
// it targets. Only a pending row names a target: a recorded outcome clears it,
// so a row left pending by a crash or a failed FinishReplacement keeps the old
// controls from acting on a message that may already show the replacement.
func (s *Store) BeginReplacement(ctx context.Context, key string, messageID int64, asks []AgentAsk, now time.Time) error {
	if messageID <= 0 {
		return fmt.Errorf("store: replacement message id %d is not positive", messageID)
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		for _, a := range asks {
			a.MessageID = messageID
			if err := putAgentAsk(ctx, tx, a, now); err != nil {
				return err
			}
		}
		res, err := tx.ExecContext(ctx, `UPDATE deliveries SET receipt = ?, updated_at = ? WHERE key = ? AND status = ?`,
			strconv.FormatInt(messageID, 10), ms(now), key, DeliveryPending)
		return oneRow(res, err)
	})
}

// FinishReplacement records a confirmed replacement of messageID in one
// transaction: the controls it carried before are retired, the replacement's
// asks are bound and key's delivery is sent. A checklist batch still owed to
// the crew stays queued.
func (s *Store) FinishReplacement(ctx context.Context, key string, messageID int64, asks []AgentAsk, now time.Time) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := supersedeAgentAsks(ctx, tx, messageID, asks); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE carousels SET closed = 1, updated_at = ? WHERE message_id = ? AND closed = 0`,
			ms(now), messageID); err != nil {
			return err
		}
		// The row stays for its batches, which are deleted with it.
		if _, err := tx.ExecContext(ctx, `UPDATE checklists SET interactive = 0, button_token = '', updated_at = ? WHERE message_id = ?`,
			ms(now), messageID); err != nil {
			return err
		}
		for _, a := range asks {
			if err := oneRow(bindAgentAsk(ctx, tx, a.ID, messageID, now)); err != nil {
				return err
			}
		}
		// This edit settles what an earlier unresolved one left on the message.
		target := strconv.FormatInt(messageID, 10)
		if _, err := tx.ExecContext(ctx, `UPDATE deliveries SET receipt = NULL WHERE receipt = ? AND status = ? AND key <> ?`,
			target, DeliveryPending, key); err != nil {
			return err
		}
		return finishDelivery(ctx, tx, key, DeliverySent, target, now)
	})
}

// PendingReplacement is the key of the newest replacement of messageID whose
// outcome is not recorded, "" when there is none. Callers hold the message's
// edit lock, so an edit in flight is never reported.
func (s *Store) PendingReplacement(ctx context.Context, messageID int64) (string, error) {
	var key string
	_, err := found(s.db.QueryRowContext(ctx, `SELECT key FROM deliveries WHERE receipt = ? AND status = ?
		ORDER BY updated_at DESC, rowid DESC LIMIT 1`, strconv.FormatInt(messageID, 10), DeliveryPending).Scan(&key))
	return key, err
}

// supersedeAgentAsks removes prior open or already-relayed asks on messageID
// (including staged ones from unresolved replacements) other than keep, and
// marks answered-but-unrelayed asks superseded so their owed relay still
// completes without redrawing the replaced message.
func supersedeAgentAsks(ctx context.Context, tx *sql.Tx, messageID int64, keep []AgentAsk) error {
	where, args := `message_id = ?`, []any{messageID}
	if len(keep) > 0 {
		for _, a := range keep {
			args = append(args, a.ID)
		}
		where += ` AND id NOT IN (` + strings.TrimSuffix(strings.Repeat("?,", len(keep)), ",") + `)`
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM agent_asks WHERE `+where+` AND (answer IS NULL OR relayed = 1)`, args...); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE agent_asks SET superseded = 1 WHERE `+where+` AND answer IS NOT NULL AND relayed = 0`, args...)
	return err
}

// oneRow is ErrNotFound for an update that matched nothing.
func oneRow(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return err
	}
	return ErrNotFound
}
