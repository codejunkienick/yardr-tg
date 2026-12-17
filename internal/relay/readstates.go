package relay

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"yardr-tg/internal/i18n"
	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// Nudge offer timing and formatting.
const (
	offerEvery  = 5 * time.Second
	offerPrefix = "rs1:"
	// offerLine is what a nudge from an offer mails to the crew member.
	offerLine = "yardr: Telegram message (event %d) waits unread; read with yardr inbox."
)

func isOffer(data string) bool { return strings.HasPrefix(data, offerPrefix) }

// ReadStates owns the durable SQLite read_states ledger (landed -> read ->
// done), idempotent /v1/react deliveries, and unread nudge offers. Live turn,
// typing, and draft state live in Awareness.
type ReadStates struct {
	r    *Relay
	yard *yard.Client
	cat  *i18n.Catalog

	offerEvery time.Duration

	// mu serialises reactions, state steps and offers with each other.
	mu sync.Mutex
}

func (rs *ReadStates) tracking() bool {
	re := rs.r.cfg.Reactions
	return re != nil && re.Read != "" && rs.r.sub != nil
}

// records is whether accepted messages get a store row: for read tracking,
// the status pin, or yard-backed live drafts.
func (rs *ReadStates) records() bool {
	return rs.tracking() || (rs.r.status != nil && rs.r.status.pin != nil) || rs.yard != nil
}

// landLocked persists a newly accepted message when durable tracking is active
// and reports whether an existing row for row.MessageID is already ReadDone.
// rs.mu is held.
func (rs *ReadStates) landLocked(ctx context.Context, row store.ReadState) bool {
	if rs.r.st == nil || !rs.records() {
		return false
	}
	inserted, err := rs.r.st.Land(ctx, row, rs.r.now())
	if err != nil {
		rs.r.log.Warn("relay: read state not recorded", "msg", row.MessageID, "err", err)
		return false
	}
	if !inserted {
		if cur, ok, err := rs.r.st.ReadStateOf(ctx, row.MessageID); err == nil && ok && cur.State == store.ReadDone {
			return true
		}
	}
	return false
}

// React sets an agent's reaction (empty clears) on a message under the
// reaction lock; a confirmed non-empty reaction settles the turn in Awareness.
// Calls with the same key are answered from the ledger.
func (rs *ReadStates) React(ctx context.Context, mid int64, emoji, key string) (store.Delivery, error) {
	d, err := rs.react(ctx, mid, emoji, key)
	if err == nil && d.Status == store.DeliverySent && emoji != "" && rs.r.aware != nil {
		rs.r.aware.OnReact(mid)
	}
	return d, err
}

func (rs *ReadStates) react(ctx context.Context, mid int64, emoji, key string) (store.Delivery, error) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	d, reserved, err := rs.r.st.ReserveDelivery(ctx, key, "reaction:"+emoji, rs.r.now())
	if err != nil || !reserved {
		return d, err
	}
	var rx []tg.ReactionType
	if emoji != "" {
		rx = []tg.ReactionType{tg.EmojiReaction(emoji)}
	}
	err = rs.r.bot.SetMessageReaction(ctx, rs.r.cfg.Bot.ChatID, mid, rx...)
	d.Status = Outcome(err)
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if ferr := rs.r.st.FinishDelivery(save, key, d.Status, "", rs.r.now()); ferr != nil && err == nil {
		err = ferr
	}
	if err == nil && rs.tracking() && emoji == rs.r.cfg.Reactions.Done {
		if moved, _ := rs.r.st.AdvanceReadState(save, mid, store.ReadDone, rs.r.now()); moved {
			rs.closeOffer(save, ctx, mid, "readstates.offer.done")
		}
	}
	return d, err
}

// Outcome is the ledger status of a Telegram call's error.
func Outcome(err error) store.DeliveryStatus {
	switch {
	case err == nil:
		return store.DeliverySent
	case tg.IsUnconfirmed(err):
		return store.DeliveryAmbiguous
	}
	return store.DeliveryFailed
}

// handleEvent advances durable read_states rows on yard stream events.
func (rs *ReadStates) handleEvent(ctx context.Context, e yard.Event, d event) {
	if rs.r.st == nil || !rs.records() {
		return
	}
	rows, err := rs.r.st.OpenReadStates(ctx)
	if err != nil {
		rs.r.log.Warn("relay: read states unreadable", "err", err)
		return
	}
	src := rs.r.cfg.Yardr.Source
	for _, row := range rows {
		switch {
		case e.Kind == "hook" && d.Source == src && row.Seq == int64(e.Seq) && d.Deliveries != nil &&
			d.Deliveries[row.Crew] == "":
			// The crew is not among the hook's deliveries: it will never
			// read it, so tracking ends silently.
			rs.step(ctx, row, store.ReadDone, "readstates.offer.ended")
		case (e.Kind == "inbox_read" || e.Kind == "inbox_shown") && d.Session == "" && d.Through != nil &&
			row.State == store.ReadLanded && row.Crew == d.Reader && row.Seq > 0 && row.Seq <= *d.Through:
			rs.step(ctx, row, store.ReadRead, "readstates.offer.read")
		case e.Kind == "replied" && d.Source == src && d.Seq != nil && row.Seq == *d.Seq && row.Crew == d.Crew:
			rs.step(ctx, row, store.ReadDone, "readstates.offer.done")
		}
	}
}

// step moves a message forward, then closes its offer. Only forward: a
// step the row is past does nothing.
func (rs *ReadStates) step(ctx context.Context, row store.ReadState, state, notice string) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	rs.stepLocked(ctx, row, state, notice)
}

func (rs *ReadStates) stepLocked(ctx context.Context, row store.ReadState, state, notice string) {
	moved, err := rs.r.st.AdvanceReadState(ctx, row.MessageID, state, rs.r.now())
	if err != nil || !moved {
		return
	}
	rs.closeOffer(ctx, ctx, row.MessageID, notice)
}

// closeOffer draws an offered nudge's end on its message, without its
// button. storeCtx persists past a disconnect; tgCtx calls Telegram so a
// slow edit is not cut off by the persistence deadline; rs.mu is held.
func (rs *ReadStates) closeOffer(storeCtx, tgCtx context.Context, mid int64, notice string) {
	row, ok, err := rs.r.st.ReadStateOf(storeCtx, mid)
	if err != nil || !ok || row.Offer != store.OfferOffered {
		return
	}
	if _, err := rs.r.st.SetNudgeOffer(storeCtx, mid, store.OfferClosed, row.OfferMessageID, rs.r.now()); err != nil {
		return
	}
	if row.OfferMessageID > 0 {
		_, err = rs.r.bot.EditMessageText(tgCtx, tg.EditMessageTextParams{ChatID: rs.r.cfg.Bot.ChatID,
			MessageID: row.OfferMessageID, Text: rs.r.notice(rs.cat.T(notice, nil))})
		if err != nil {
			rs.r.log.Warn("relay: nudge offer not closed", "msg", mid, "err", err)
		}
	}
}

// run checks for unread nudge offers until ctx ends.
func (rs *ReadStates) run(ctx context.Context) {
	offers := time.NewTicker(rs.offerEvery)
	defer offers.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-offers.C:
			rs.offer(ctx)
		}
	}
}

// offer sends the nudge offer on each message unread for nudge_after: a
// reply to it with a Nudge button, once (the ledger key
// readstate:offer:<id>).
func (rs *ReadStates) offer(ctx context.Context) {
	re := rs.r.cfg.Reactions
	if !rs.tracking() || re.NudgeAfter <= 0 || rs.yard == nil {
		return
	}
	rows, err := rs.r.st.OpenReadStates(ctx)
	if err != nil {
		return
	}
	now := rs.r.now()
	for _, row := range rows {
		if row.State != store.ReadLanded || row.Offer != store.OfferNone ||
			now.Sub(row.LandedAt) < time.Duration(re.NudgeAfter)*time.Second {
			continue
		}
		rs.sendOffer(ctx, row, now)
	}
}

// sendOffer offers a nudge on row's message unless, read again under
// rs.mu, a step moved it on since offer listed it.
func (rs *ReadStates) sendOffer(ctx context.Context, row store.ReadState, now time.Time) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	row, ok, err := rs.r.st.ReadStateOf(ctx, row.MessageID)
	if err != nil || !ok || row.State != store.ReadLanded || row.Offer != store.OfferNone {
		return
	}
	mid := strconv.FormatInt(row.MessageID, 10)
	key := "readstate:offer:" + mid
	if _, reserved, err := rs.r.st.ReserveDelivery(ctx, key, "offer:"+mid, now); err != nil || !reserved {
		if err == nil {
			_, _ = rs.r.st.SetNudgeOffer(ctx, row.MessageID, store.OfferClosed, 0, now)
		}
		return
	}
	sent, err := rs.r.bot.SendMessage(ctx, tg.SendMessageParams{
		ChatID: rs.r.cfg.Bot.ChatID, MessageThreadID: row.ThreadID, DisableNotification: true,
		Text:            rs.r.notice(rs.cat.T("readstates.offer.header", map[string]any{"age": rs.age(now.Sub(row.LandedAt))})),
		ReplyParameters: &tg.ReplyParameters{MessageID: row.MessageID, AllowSendingWithoutReply: true},
		ReplyMarkup: &tg.InlineKeyboardMarkup{InlineKeyboard: [][]tg.InlineKeyboardButton{{
			{Text: rs.cat.T("nudge.button.nudge", nil), CallbackData: offerPrefix + mid}}}},
	})
	status := Outcome(err)
	receipt := ""
	if err == nil {
		receipt = strconv.FormatInt(sent.MessageID, 10)
	}
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = rs.r.st.FinishDelivery(save, key, status, receipt, now)
	switch status {
	case store.DeliverySent:
		_, _ = rs.r.st.SetNudgeOffer(save, row.MessageID, store.OfferOffered, sent.MessageID, now)
	case store.DeliveryAmbiguous:
		_, _ = rs.r.st.SetNudgeOffer(save, row.MessageID, store.OfferClosed, 0, now)
		rs.r.log.Warn("relay: nudge offer unconfirmed; not offered again", "msg", row.MessageID)
	}
}

// age is a duration as the offer shows it.
func (rs *ReadStates) age(d time.Duration) string {
	s := int(d.Seconds())
	h, m, sec := s/3600, s%3600/60, s%60
	switch {
	case h > 0 && m > 0:
		return rs.cat.T("readstates.age.hours_minutes", map[string]any{"h": h, "m": m})
	case h > 0:
		return rs.cat.T("readstates.age.hours", map[string]any{"h": h})
	case m > 0 && sec > 0:
		return rs.cat.T("readstates.age.minutes_seconds", map[string]any{"m": m, "s": sec})
	case m > 0:
		return rs.cat.T("readstates.age.minutes", map[string]any{"m": m})
	}
	return rs.cat.T("readstates.age.seconds", map[string]any{"s": sec})
}

// tap takes a Nudge tap on an offer (the relay checked who tapped): the
// offer must still stand on that message.
func (rs *ReadStates) tap(ctx context.Context, q *tg.CallbackQuery) error {
	notice := rs.nudge(ctx, q)
	return rs.r.bot.AnswerCallbackQuery(ctx, tg.AnswerCallbackQueryParams{CallbackQueryID: q.ID, Text: notice})
}

func (rs *ReadStates) nudge(ctx context.Context, q *tg.CallbackQuery) string {
	t := rs.cat.T
	mid, err := strconv.ParseInt(strings.TrimPrefix(q.Data, offerPrefix), 10, 64)
	if err != nil || rs.yard == nil {
		return t("nudge.notice.stale_button", nil)
	}
	rs.mu.Lock()
	defer rs.mu.Unlock()
	row, ok, err := rs.r.st.ReadStateOf(ctx, mid)
	if err != nil || !ok || row.Offer != store.OfferOffered || row.OfferMessageID != q.Message.MessageID {
		return t("nudge.notice.stale_button", nil)
	}
	err = rs.yard.Mail(ctx, row.Crew, fmt.Sprintf(offerLine, row.Seq), nil)
	var ce *yard.CallError
	switch {
	case errors.Is(err, yard.ErrUnavailable) || errors.Is(err, yard.ErrReplacing):
		return t("nudge.notice.unavailable", nil)
	case errors.As(err, &ce):
		return t("nudge.notice.refused", nil)
	case err != nil:
		notice := t("nudge.notice.uncertain", nil)
		rs.endOffer(ctx, row, notice)
		return notice
	}
	notice := t("nudge.notice.requested", nil)
	rs.endOffer(ctx, row, notice)
	return notice
}

func (rs *ReadStates) endOffer(ctx context.Context, row store.ReadState, notice string) {
	_, _ = rs.r.st.SetNudgeOffer(ctx, row.MessageID, store.OfferClosed, row.OfferMessageID, rs.r.now())
	_, err := rs.r.bot.EditMessageText(ctx, tg.EditMessageTextParams{ChatID: rs.r.cfg.Bot.ChatID,
		MessageID: row.OfferMessageID, Text: rs.r.notice(notice)})
	if err != nil {
		rs.r.log.Warn("relay: nudge offer not updated", "msg", row.MessageID, "err", err)
	}
}

// settleDoneLocked marks mid done in the store when a matching row exists so a
// restart does not restore it as pending, and reports whether that row existed.
// An empty conv settles mid on its own: Telegram ids are unique per chat.
// rs.mu is held.
func (rs *ReadStates) settleDoneLocked(conv string, mid int64) bool {
	if rs.r.st == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	row, ok, err := rs.r.st.ReadStateOf(ctx, mid)
	if err != nil || !ok || (conv != "" && row.ConversationID != conv) {
		return false
	}
	rs.stepLocked(ctx, row, store.ReadDone, "readstates.offer.done")
	return true
}

// settleConvDoneLocked marks every open read_states row of conv done; rs.mu is held.
func (rs *ReadStates) settleConvDoneLocked(conv string) {
	if rs.r.st == nil || conv == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rows, err := rs.r.st.OpenReadStates(ctx)
	if err != nil {
		return
	}
	for _, row := range rows {
		if row.ConversationID == conv {
			rs.stepLocked(ctx, row, store.ReadDone, "readstates.offer.done")
		}
	}
}
