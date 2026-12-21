package cards

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// Publishing errors.
var (
	// ErrNoCard is a card the yard does not have.
	ErrNoCard = errors.New("cards: no such card")
	// ErrNotOpen is a card that waits on nobody any more.
	ErrNotOpen = errors.New("cards: card is not open")
	// ErrStillOpen is a close of a card that still waits on a person.
	ErrStillOpen = errors.New("cards: card is still open")
	// ErrUnconfirmed is a card whose earlier send may have reached
	// Telegram: it is never sent again on its own.
	ErrUnconfirmed = errors.New("cards: an earlier send of this card is not confirmed")
)

// PublishRequest is one card to show in the paired chat, as /v1/card (and
// /v1/run-ask, /v1/ask-card by AskCardID) asks for it.
type PublishRequest struct {
	CardID   string
	ThreadID int64
	Silent   bool
	// Key is the caller's idempotency key; "" keys the send by the card's
	// opening and conversation, so an opening is shown once in each.
	Key string
	// resurface is set by /decide to replace an open copy in this conversation.
	resurface bool
	// ownOnly requires the card to belong to the bridge’s operator.
	ownOnly bool
}

// Published is where a card stands shown: Already says it was shown
// before this call.
type Published struct {
	MessageID int64
	Already   bool
}

// Publish shows a card in the paired chat (a topic of it with ThreadID),
// once per key; a card already open there comes back Already.
func (s *Service) Publish(ctx context.Context, r PublishRequest) (Published, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.publish(ctx, r, false)
}

// Resurface posts or replaces an open card for the bridge's operator in the
// configured push thread.
func (s *Service) Resurface(ctx context.Context, cardID string) (Published, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.publish(ctx, PublishRequest{CardID: cardID, ThreadID: s.opts.PushThread, resurface: true, ownOnly: true}, true)
}

func (s *Service) publish(ctx context.Context, r PublishRequest, matchFilter bool) (Published, error) {
	if r.CardID == "" || r.ThreadID < 0 {
		return Published{}, errors.New("cards: publish needs a card id and a thread of 0 or more")
	}
	conv := yard.Conversation(s.opts.ChatID, r.ThreadID)
	rows, err := s.openRows(ctx, r.CardID)
	if err != nil {
		return Published{}, err
	}
	var retired []int64
	for _, row := range rows {
		if row.ConversationID != conv {
			continue
		}
		if !r.resurface {
			return Published{MessageID: row.MessageID, Already: true}, nil
		}
		retired = append(retired, row.MessageID)
	}
	c, err := s.read(ctx, r.CardID)
	switch {
	case errors.Is(err, yard.ErrNotFound):
		return Published{}, ErrNoCard
	case err != nil:
		return Published{}, err
	case matchFilter && !c.Matches(s.opts.Filter):
		return Published{}, ErrNoCard
	case r.ownOnly && c.Kind != yard.CardKindPreview && (s.yard.Actor() == "" || c.To != s.yard.Actor()):
		return Published{}, ErrNoCard
	case r.ownOnly && c.State != yard.CardOpen && !s.canReviseDefault(c):
		return Published{}, ErrNotOpen
	case !live(c) && !r.ownOnly:
		return Published{}, ErrNotOpen
	}
	if len(retired) > 0 {
		// An explicit re-send replaces the binding without reusing its delivery key.
		id, err := s.send(ctx, c, r.ThreadID, r.Silent, "", retired...)
		if err != nil && id > 0 {
			return Published{MessageID: id}, fmt.Errorf("%w: %w", ErrUnconfirmed, err)
		}
		return Published{MessageID: id}, err
	}
	key := r.Key
	if key == "" {
		key = "cards:" + opening(c) + "@" + conv
		if c.State == stateAnswered {
			key += "#" + guardOf(c)
		}
	}
	d, reserved, err := s.st.ReserveDelivery(ctx, key, "card:"+c.ID+"@"+conv, s.opts.Now())
	if err != nil {
		return Published{}, err
	}
	if !reserved {
		if id, err := strconv.ParseInt(d.Receipt, 10, 64); err == nil && id > 0 && d.Status == store.DeliverySent {
			if row, ok, cerr := s.st.CardByMessage(ctx, id); cerr != nil {
				return Published{}, cerr
			} else if ok && row.CardID == c.ID {
				return Published{MessageID: id, Already: true}, nil
			}
		}
		return Published{}, ErrUnconfirmed
	}
	id, err := s.send(ctx, c, r.ThreadID, r.Silent, key)
	if err != nil {
		save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if id == 0 {
			status := store.DeliveryFailed
			if tg.IsUnconfirmed(err) {
				status = store.DeliveryAmbiguous
			}
			if ferr := s.st.FinishDelivery(save, key, status, "", s.opts.Now()); ferr != nil {
				s.opts.Log.Error("cards: record card send", "err", ferr)
			}
			return Published{}, err
		}
		if ferr := s.st.FinishDelivery(save, key, store.DeliveryAmbiguous, strconv.FormatInt(id, 10), s.opts.Now()); ferr != nil {
			s.opts.Log.Error("cards: record unconfirmed card bind", "err", ferr)
		}
		return Published{MessageID: id}, fmt.Errorf("%w: %w", ErrUnconfirmed, err)
	}
	return Published{MessageID: id}, nil
}

// Close draws a decided card's outcome on every message of it and takes
// its buttons off, as /v1/ask-close asks; a card still open is refused.
func (s *Service) Close(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.close(ctx, id)
}

// CloseMessage is Close of the card a message shows.
func (s *Service) CloseMessage(ctx context.Context, messageID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, ok, err := s.st.CardByMessage(ctx, messageID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNoCard
	}
	return s.close(ctx, row.CardID)
}

func (s *Service) close(ctx context.Context, id string) error {
	c, err := s.read(ctx, id)
	if errors.Is(err, yard.ErrNotFound) {
		rows, err := s.openRows(ctx, id)
		if err != nil {
			return err
		}
		return s.closeGone(ctx, rows)
	}
	if err != nil {
		return err
	}
	if live(c) {
		return ErrStillOpen
	}
	return s.refresh(ctx, id, false)
}

// OpenAskTitles returns the actor's open ask titles in yard order after
// applying the service's filter. A limit of zero means no cap.
func (s *Service) OpenAskTitles(ctx context.Context, limit int) ([]string, error) {
	q := yard.CardsQuery{User: s.yard.Actor(), State: yard.CardOpen,
		Kinds: []string{yard.CardKindAsk}, Limit: limit}
	if s.opts.Filter.Active() {
		q.Limit = 0
	}
	cs, err := s.yard.Cards(ctx, q)
	if err != nil {
		return nil, err
	}
	var titles []string
	for _, c := range cs {
		if c.Matches(s.opts.Filter) {
			titles = append(titles, LocalizeCard(s.cat, &c).Title)
			if len(titles) == limit {
				break
			}
		}
	}
	return titles, nil
}

// Reconcile brings the chat to the yard: each card message is redrawn
// once its card moved (decided in Footplate, the CLI or the web included)
// and closed once it waits on nobody, an expired second step is taken
// off, and with Push armed each card opened since is sent.
func (s *Service) Reconcile(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	open, err := s.yard.Cards(ctx, yard.CardsQuery{User: s.yard.Actor(), State: yard.CardOpen})
	if err != nil {
		return fmt.Errorf("cards: reconcile: %w", err)
	}
	rows, err := s.st.OpenCards(ctx)
	if err != nil {
		return fmt.Errorf("cards: reconcile: %w", err)
	}
	shown := map[string][]store.Card{}
	for _, r := range rows {
		shown[r.CardID] = append(shown[r.CardID], r)
	}
	var first error
	keep := func(err error) {
		if err == nil {
			return
		}
		if first == nil || (!isRetryableReconcileErr(first) && isRetryableReconcileErr(err)) {
			first = err
		}
	}
	listed := map[string]bool{}
	for i := range open {
		c := &open[i]
		listed[c.ID] = true
		if rs := shown[c.ID]; len(rs) > 0 {
			if s.moved(ctx, rs, c) {
				keep(s.refresh(ctx, c.ID, false))
			}
			continue
		}
		keep(s.push(ctx, c))
	}
	for id := range shown {
		if !listed[id] {
			keep(s.refresh(ctx, id, false))
		}
	}
	return first
}

// moved reports whether any message of a listed card shows it at another
// guard, or shows a second step that no longer stands.
func (s *Service) moved(ctx context.Context, rows []store.Card, c *yard.Card) bool {
	return slices.ContainsFunc(rows, func(r store.Card) bool { return r.Guard != guardOf(c) || s.stepStale(ctx, r) })
}

// cursor names of the push's arming: armed since, disarmed since (ms).
const (
	cursorPushArmed    = "cards_push_armed"
	cursorPushDisarmed = "cards_push_disarmed"
)

// arm records whether Push is on: a push turned on arms afresh, so a card
// opened while it was off is never sent on its own. It answers the time
// armed, zero when off.
func (s *Service) arm(ctx context.Context) (time.Time, error) {
	now := s.opts.Now()
	armed, isArmed, err := s.st.Cursor(ctx, cursorPushArmed)
	if err != nil {
		return time.Time{}, err
	}
	disarmed, _, err := s.st.Cursor(ctx, cursorPushDisarmed)
	if err != nil {
		return time.Time{}, err
	}
	if !s.opts.Push {
		if isArmed && armed > disarmed {
			_, err = s.st.AdvanceCursor(ctx, cursorPushDisarmed, max(now.UnixMilli(), armed+1), now)
		}
		return time.Time{}, err
	}
	if !isArmed || armed <= disarmed {
		if armed, err = s.st.AdvanceCursor(ctx, cursorPushArmed, max(now.UnixMilli(), disarmed+1), now); err != nil {
			return time.Time{}, err
		}
	}
	return time.UnixMilli(armed), nil
}

// opening names one opening of a card: move:<bead> and preview:<app> come
// back under the same id each time the bead parks again or the app is
// proposed again, with a later Since. yardr moves a move card's Since on
// any change to its bead, so an unconfirmed send of it may go once more
// after one.
func opening(c *yard.Card) string {
	return c.ID + "#" + strconv.FormatInt(c.Since.UnixMicro(), 10)
}

// push sends a card nobody has been shown when Push is armed, it opened
// since, matches the filter, and its kind is pushed. Each opening goes
// once under its own key. A closed message belongs to an earlier opening.
func (s *Service) push(ctx context.Context, c *yard.Card) error {
	if s.armedAt.IsZero() || !c.Since.After(s.armedAt) || !s.pushes(c.Kind) || !c.Matches(s.opts.Filter) {
		return nil
	}
	if rows, err := s.openRows(ctx, c.ID); err != nil || len(rows) > 0 {
		return err // shown already, by /decide or an earlier push
	}
	_, err := s.publish(ctx, PublishRequest{CardID: c.ID, ThreadID: s.opts.PushThread, Key: "cards:push:" + opening(c)}, true)
	if errors.Is(err, ErrUnconfirmed) || errors.Is(err, ErrNotOpen) || errors.Is(err, ErrNoCard) {
		return nil
	}
	return err
}

// pushes reports whether a kind is pushed: "move" is a bead move, "run" a
// card that approves a command (run, depot_push), "decision" any other.
// With no PushKinds, decision and run cards are pushed; "move" only goes
// when PushKinds names it.
func (s *Service) pushes(kind string) bool {
	word := "decision"
	switch kind {
	case "move":
		word = "move"
	case "run", "depot_push":
		word = "run"
	}
	if len(s.opts.PushKinds) == 0 {
		return word != "move"
	}
	return slices.Contains(s.opts.PushKinds, word)
}

// expire takes off every second step whose time is up.
func (s *Service) expire(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.opts.Now()
	for msg, p := range s.pending {
		if now.Before(p.until) {
			continue
		}
		delete(s.pending, msg)
		if row, ok, err := s.st.CardByMessage(ctx, msg); err == nil && ok && row.State == store.CardOpen {
			s.refreshQuiet(ctx, row.CardID)
		}
	}
}

const (
	defaultReconcileRetry = time.Second
	maxReconcileRetry     = 60 * time.Second
	maxReconcileAttempts  = 5
)

// isRetryableReconcileErr reports whether err is a proven non-delivery or a
// transient read failure that is safe to retry automatically on a quiet stream.
// Unconfirmed Telegram sends are never retried.
func isRetryableReconcileErr(err error) bool {
	if err == nil || tg.IsUnconfirmed(err) || errors.Is(err, ErrUnconfirmed) {
		return false
	}
	var rl *tg.RateLimitError
	return errors.As(err, &rl) || tg.IsNotSent(err) ||
		errors.Is(err, yard.ErrUnavailable) || errors.Is(err, yard.ErrReplacing) || errors.Is(err, yard.ErrAmbiguous)
}

func reconcileRetryDelay(err error, attempt int, base time.Duration) (time.Duration, bool) {
	if attempt >= maxReconcileAttempts || !isRetryableReconcileErr(err) {
		return 0, false
	}
	if base <= 0 {
		base = defaultReconcileRetry
	}
	backoff := min(base<<min(attempt, 6), maxReconcileRetry)
	var rl *tg.RateLimitError
	if errors.As(err, &rl) {
		return max(rl.RetryAfter, backoff), true
	}
	return backoff, true
}

// Run holds the yard's cards lock, shared for filtered bridges, until ctx
// ends. It arms or disarms Push, reconciles after each event of stream,
// schedules bounded retries for proven non-delivery and transient reads, and
// expires second steps. The caller runs stream.
func (s *Service) Run(ctx context.Context, stream *yard.Stream, lockDir, home string) error {
	lockCards := yard.LockCards
	if s.opts.Filter.Active() {
		lockCards = yard.LockFilteredCards
	}
	lock, err := lockCards(lockDir, home)
	if err != nil {
		return err
	}
	defer lock.Close()
	armed, err := s.arm(ctx)
	if err != nil {
		return fmt.Errorf("cards: arming push: %w", err)
	}
	s.mu.Lock()
	s.armedAt = armed
	s.mu.Unlock()

	kick := make(chan struct{}, 1)
	sub := stream.Subscribe("cards", func(context.Context, yard.Event) {
		select {
		case kick <- struct{}{}:
		default: // one reconcile pending covers every event before it
		}
	})
	defer sub.Close()
	tick := time.NewTicker(max(s.opts.ConfirmFor/4, time.Second))
	defer tick.Stop()
	var retryTimer *time.Timer
	var retryC <-chan time.Time
	var cooldownUntil time.Time
	retryAttempts := 0
	scheduleRetry := func(delay time.Duration) {
		retryTimer = time.NewTimer(delay)
		retryC = retryTimer.C
	}
	stopRetry := func() {
		if retryTimer != nil {
			retryTimer.Stop()
			retryTimer, retryC = nil, nil
		}
	}
	defer stopRetry()
	reconcile := func(fromRetry bool) {
		stopRetry()
		if !fromRetry {
			retryAttempts = 0
		}
		err := s.Reconcile(ctx)
		if err == nil {
			retryAttempts = 0
			return
		}
		if ctx.Err() != nil {
			return
		}
		s.opts.Log.Warn("cards: reconcile", "err", err)
		var rl *tg.RateLimitError
		if errors.As(err, &rl) {
			cooldownUntil = time.Now().Add(rl.RetryAfter)
		}
		if delay, ok := reconcileRetryDelay(err, retryAttempts, s.opts.RetryBackoff); ok {
			retryAttempts++
			scheduleRetry(delay)
		}
	}
	reconcile(false)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-kick:
			if remaining := time.Until(cooldownUntil); remaining > 0 {
				// An armed retry covers this kick. After the retry cap,
				// only a new event can schedule another attempt.
				if retryC == nil {
					retryAttempts = 0
					scheduleRetry(remaining)
				}
				continue
			}
			reconcile(false)
		case <-retryC:
			reconcile(true)
		case <-tick.C:
			s.expire(ctx)
		}
	}
}
