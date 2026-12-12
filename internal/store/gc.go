package store

import (
	"context"
	"database/sql"
	"time"
)

// How long finished state is kept before RunGC prunes it.
const (
	DeliveryTTL   = 30 * 24 * time.Hour // the idempotency window of a delivery key
	ClosedCardTTL = 14 * 24 * time.Hour // a closed card's message still answers taps
	ReadStateTTL  = 7 * 24 * time.Hour  // since the read state last changed
)

// GCResult counts the rows one RunGC pruned.
type GCResult struct {
	Deliveries      int64
	Cards           int64
	Buttons         int64
	ReadStates      int64
	Asks            int64
	PeerMailOut     int64
	PeerMailPending int64
	Carousels       int64
	Checklists      int64
}

// RunGC prunes, in one transaction, deliveries untouched for DeliveryTTL,
// cards closed for ClosedCardTTL (and buttons of no open card that old)
// and read states untouched for ReadStateTTL, all measured back from now.
// A checklist with an undelivered webhook batch is kept until it delivers.
// Open cards are never pruned.
func (s *Store) RunGC(ctx context.Context, now time.Time) (GCResult, error) {
	var r GCResult
	err := s.tx(ctx, func(tx *sql.Tx) error {
		for _, step := range []struct {
			query string
			ttl   time.Duration
			count *int64
		}{
			{`DELETE FROM deliveries WHERE updated_at < ?`, DeliveryTTL, &r.Deliveries},
			{`DELETE FROM cards WHERE state = 'closed' AND closed_at < ?`, ClosedCardTTL, &r.Cards},
			// A button outlives its card's row no longer than a closed card does.
			{`DELETE FROM card_buttons WHERE created_at < ? AND message_id NOT IN (SELECT message_id FROM cards WHERE state = 'open')`,
				ClosedCardTTL, &r.Buttons},
			{`DELETE FROM read_states WHERE updated_at < ?`, ReadStateTTL, &r.ReadStates},
			// An agent ask answers taps as long as its send's key is kept.
			{`DELETE FROM agent_asks WHERE updated_at < ?`, DeliveryTTL, &r.Asks},
			{`DELETE FROM peer_mail_out WHERE created_at < ?`, DeliveryTTL, &r.PeerMailOut},
			{`DELETE FROM peer_mail_pending WHERE created_at < ?`, DeliveryTTL, &r.PeerMailPending},
			{`DELETE FROM carousels WHERE updated_at < ?`, DeliveryTTL, &r.Carousels},
			{`DELETE FROM checklists WHERE updated_at < ? AND message_id NOT IN (SELECT message_id FROM checklist_batches)`,
				DeliveryTTL, &r.Checklists},
		} {
			res, err := tx.ExecContext(ctx, step.query, ms(now.Add(-step.ttl)))
			if err != nil {
				return err
			}
			if *step.count, err = res.RowsAffected(); err != nil {
				return err
			}
		}
		return nil
	})
	return r, err
}
