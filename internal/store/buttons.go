package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"
)

// CardButton is one inline button of a card message: Token is its whole
// callback_data secret, bound to the chat, message, card and guard it was
// drawn for; Verb and Choice say what a tap on it does.
type CardButton struct {
	Token     string
	ChatID    int64
	MessageID int64
	CardID    string
	Guard     string
	Verb      string
	Choice    int
	CreatedAt time.Time
}

const buttonCols = `token, chat_id, message_id, card_id, guard, verb, choice, created_at`

func scanButton(row interface{ Scan(...any) error }) (CardButton, error) {
	var b CardButton
	var created int64
	err := row.Scan(&b.Token, &b.ChatID, &b.MessageID, &b.CardID, &b.Guard, &b.Verb, &b.Choice, &created)
	b.CreatedAt = fromMS(created)
	return b, err
}

// BindCard records the card and its buttons and optionally closes retired
// messages and drops their buttons in the same transaction.
func (s *Store) BindCard(ctx context.Context, c Card, buttons []CardButton, now time.Time, retired ...int64) error {
	return s.BindCardDelivery(ctx, "", c, buttons, now, retired...)
}

// BindCardDelivery records the card and its buttons, optionally closes retired
// messages and drops their buttons, and completes delivery key as sent (when
// key is non-empty) in one transaction.
func (s *Store) BindCardDelivery(ctx context.Context, key string, c Card, buttons []CardButton, now time.Time, retired ...int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		for _, id := range retired {
			if _, err := closeCardMessage(ctx, tx, id, nil, now); err != nil {
				return err
			}
		}
		if err := putCard(ctx, tx, c, now); err != nil {
			return err
		}
		if err := putButtons(ctx, tx, c.MessageID, buttons, now); err != nil {
			return err
		}
		if key != "" {
			return finishDelivery(ctx, tx, key, DeliverySent, strconv.FormatInt(c.MessageID, 10), now)
		}
		return nil
	})
}

// PutCardButtons replaces every button of a message with buttons.
func (s *Store) PutCardButtons(ctx context.Context, messageID int64, buttons []CardButton, now time.Time) error {
	return s.tx(ctx, func(tx *sql.Tx) error { return putButtons(ctx, tx, messageID, buttons, now) })
}

func putButtons(ctx context.Context, tx *sql.Tx, messageID int64, buttons []CardButton, now time.Time) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM card_buttons WHERE message_id = ?`, messageID); err != nil {
		return err
	}
	for _, b := range buttons {
		if b.MessageID != messageID || b.Token == "" || b.Verb == "" {
			return errors.New("store: a card button needs its message's id, a token and a verb")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO card_buttons (`+buttonCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			b.Token, b.ChatID, b.MessageID, b.CardID, b.Guard, b.Verb, b.Choice, ms(now)); err != nil {
			return err
		}
	}
	return nil
}

// CardButtonByToken is the button a callback's token names.
func (s *Store) CardButtonByToken(ctx context.Context, token string) (CardButton, bool, error) {
	b, err := scanButton(s.db.QueryRowContext(ctx, `SELECT `+buttonCols+` FROM card_buttons WHERE token = ?`, token))
	ok, err := found(err)
	return b, ok, err
}

// CardButtons lists a message's buttons in the order they were put.
func (s *Store) CardButtons(ctx context.Context, messageID int64) ([]CardButton, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+buttonCols+` FROM card_buttons WHERE message_id = ? ORDER BY rowid`, messageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CardButton
	for rows.Next() {
		b, err := scanButton(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// OpenCards lists every open card message, oldest first.
func (s *Store) OpenCards(ctx context.Context) ([]Card, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+cardCols+` FROM cards WHERE state = 'open' ORDER BY message_id`)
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

// CloseCardMessage closes one card message and replaces its buttons with
// keep (none drops them all), in one transaction; closed is false when it
// was closed already or is unknown.
func (s *Store) CloseCardMessage(ctx context.Context, messageID int64, keep []CardButton, now time.Time) (closed bool, err error) {
	err = s.tx(ctx, func(tx *sql.Tx) error {
		closed, err = closeCardMessage(ctx, tx, messageID, keep, now)
		return err
	})
	return closed, err
}

func closeCardMessage(ctx context.Context, tx *sql.Tx, messageID int64, keep []CardButton, now time.Time) (bool, error) {
	res, err := tx.ExecContext(ctx, `UPDATE cards SET state = 'closed', closed_at = ?, updated_at = ?
		WHERE message_id = ? AND state = 'open'`, ms(now), ms(now), messageID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, putButtons(ctx, tx, messageID, keep, now)
}
