package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"
)

// CarouselPage is one slide of a bridge-side carousel.
type CarouselPage struct {
	Attachment string `json:"attachment,omitempty"`
	Kind       string `json:"kind,omitempty"`
	FileID     string `json:"file_id,omitempty"`
	Text       string `json:"text,omitempty"`
}

// CarouselAction is one extra action button on a carousel.
type CarouselAction struct {
	Text  string `json:"text"`
	Value string `json:"value"`
}

// Carousel is the durable state of one bridge-owned carousel message.
type Carousel struct {
	ID             string
	ConversationID string
	ThreadID       int64
	MessageID      int64
	CurrentPage    int
	Format         string // plain or html
	Pages          []CarouselPage
	PickLabel      string
	Actions        []CarouselAction
	PickedValue    string
	Closed         bool
}

// AddCarousel records a new carousel and completes its send reservation together.
func (s *Store) AddCarousel(ctx context.Context, c Carousel, key string, now time.Time) error {
	pages, err := json.Marshal(c.Pages)
	if err != nil {
		return err
	}
	acts := c.Actions
	if acts == nil {
		acts = []CarouselAction{}
	}
	actions, err := json.Marshal(acts)
	if err != nil {
		return err
	}
	ts := ms(now)
	return s.tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO carousels
			(id, conversation_id, thread_id, message_id, current_page, format, pages_json, pick_label, actions_json, picked_value, closed, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`,
			c.ID, c.ConversationID, c.ThreadID, c.MessageID, c.CurrentPage, c.Format, string(pages), c.PickLabel, string(actions), c.PickedValue, ts, ts)
		if err != nil {
			return err
		}
		return finishDelivery(ctx, tx, key, DeliverySent, strconv.FormatInt(c.MessageID, 10), now)
	})
}

func scanCarousel(row *sql.Row) (Carousel, bool, error) {
	var c Carousel
	var pagesRaw, actionsRaw string
	var closed int
	err := row.Scan(&c.ID, &c.ConversationID, &c.ThreadID, &c.MessageID, &c.CurrentPage, &c.Format,
		&pagesRaw, &c.PickLabel, &actionsRaw, &c.PickedValue, &closed)
	ok, err := found(err)
	if !ok || err != nil {
		return c, ok, err
	}
	c.Closed = closed == 1
	if json.Unmarshal([]byte(pagesRaw), &c.Pages) != nil {
		return c, false, errors.New("store: carousel pages do not decode")
	}
	if json.Unmarshal([]byte(actionsRaw), &c.Actions) != nil {
		return c, false, errors.New("store: carousel actions do not decode")
	}
	return c, true, nil
}

// Carousel loads one carousel by its short hex id.
func (s *Store) Carousel(ctx context.Context, id string) (Carousel, bool, error) {
	return scanCarousel(s.db.QueryRowContext(ctx, `SELECT id, conversation_id, thread_id, message_id, current_page, format,
		pages_json, pick_label, actions_json, picked_value, closed FROM carousels WHERE id = ?`, id))
}

// CarouselByMessageID loads one carousel by its Telegram message id.
func (s *Store) CarouselByMessageID(ctx context.Context, mid int64) (Carousel, bool, error) {
	return scanCarousel(s.db.QueryRowContext(ctx, `SELECT id, conversation_id, thread_id, message_id, current_page, format,
		pages_json, pick_label, actions_json, picked_value, closed FROM carousels WHERE message_id = ?`, mid))
}

// UpdateCarouselPage persists the current page and any newly cached file_ids.
func (s *Store) UpdateCarouselPage(ctx context.Context, id string, page int, pages []CarouselPage, now time.Time) error {
	raw, err := json.Marshal(pages)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE carousels SET current_page = ?, pages_json = ?, updated_at = ? WHERE id = ? AND closed = 0`,
		page, string(raw), ms(now), id)
	return err
}

// CloseCarousel marks an open carousel closed with pickedValue; false when already closed.
func (s *Store) CloseCarousel(ctx context.Context, id, pickedValue string, now time.Time) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE carousels SET closed = 1, picked_value = ?, updated_at = ? WHERE id = ? AND closed = 0`,
		pickedValue, ms(now), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// RetireCarouselByMessageID closes any open carousel bound to mid when its
// Telegram message is replaced by another send.
func (s *Store) RetireCarouselByMessageID(ctx context.Context, mid int64, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE carousels SET closed = 1, updated_at = ? WHERE message_id = ? AND closed = 0`,
		ms(now), mid)
	return err
}
