package store

import (
	"context"
	"database/sql"
	"time"
)

const (
	quotaAlertFingerprint = "quota-alert"
	quotaResetTolerance   = 10 * time.Minute
)

// ReserveQuotaAlert claims one delivery per provider window and reset cycle.
// The returned key identifies the ledger row to finish. Without a reset time,
// alerts use the UTC date and can be sent once a day.
func (s *Store) ReserveQuotaAlert(ctx context.Context, provider, window string, resetsAt *time.Time, now time.Time) (string, bool, error) {
	prefix := "quota-alert:" + provider + ":" + window + ":"
	if resetsAt == nil || resetsAt.IsZero() {
		key := prefix + now.UTC().Format(time.DateOnly)
		_, reserved, err := s.ReserveDelivery(ctx, key, quotaAlertFingerprint, now)
		return key, reserved, err
	}

	reset := resetsAt.UTC()
	key := prefix + reset.Format(time.RFC3339)
	lower := prefix + reset.Add(-quotaResetTolerance).Format(time.RFC3339)
	upper := prefix + reset.Add(quotaResetTolerance).Format(time.RFC3339)
	var reserved bool
	err := s.tx(ctx, func(tx *sql.Tx) error {
		// UTC RFC3339 keys sort by reset time. The length excludes date-only
		// keys when the interval crosses midnight. If older code recorded
		// several matches, prefer a delivery that already blocks a retry.
		err := tx.QueryRowContext(ctx, `SELECT COALESCE((
			SELECT key FROM deliveries
			WHERE key BETWEEN ? AND ? AND length(key) = length(?) AND fingerprint = ?
			ORDER BY status = ?, key DESC LIMIT 1
		), ?)`, lower, upper, key, quotaAlertFingerprint, DeliveryFailed, key).Scan(&key)
		if err != nil {
			return err
		}
		_, reserved, err = reserveDelivery(ctx, tx, key, quotaAlertFingerprint, "", now)
		return err
	})
	return key, reserved, err
}
