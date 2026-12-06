package relay

import (
	"context"
	"encoding/json"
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

// Read-state and typing timing.
const (
	typingEvery = 4 * time.Second  // Telegram shows typing for about 5 s
	typingMax   = 15 * time.Minute // a typing window never outlasts this
	offerEvery  = 5 * time.Second
	offerPrefix = "rs1:"
	// offerLine is what a nudge from an offer types to the crew member.
	offerLine = "yardr: Telegram message (event %d) waits unread; read with yardr inbox."
)

func isOffer(data string) bool { return strings.HasPrefix(data, offerPrefix) }

// ReadStates follows the yard's event stream for the paired user's
// messages: landed (accepted by the hook) -> read (the crew's inbox read
// through it) -> done (the crew replied to it), typing while the crew
// works on one, and an offer to nudge a message left unread. Tracking is
// active only with [reactions] read; typing with [typing]. Nothing here
// reacts on its own: reactions come only from /v1/react.
type ReadStates struct {
	r    *Relay
	yard *yard.Client
	sub  *yard.Subscription
	cat  *i18n.Catalog

	typingEvery, offerEvery time.Duration

	// mu serialises reactions, state steps and offers with each other.
	mu sync.Mutex

	tmu     sync.Mutex
	windows map[int64]*window // typing, by Telegram thread (0: General)
	working map[string]bool   // crew members in a working turn
	wake    chan struct{}
}

type window struct {
	conv   string
	crew   string
	opened time.Time
	until  time.Time
}

func newReadStates(r *Relay, y *yard.Client) (*ReadStates, error) {
	cat, err := i18n.For(r.cfg.Language)
	if err != nil {
		return nil, fmt.Errorf("relay: %w", err)
	}
	rs := &ReadStates{r: r, yard: y, cat: cat, typingEvery: typingEvery, offerEvery: offerEvery,
		windows: map[int64]*window{}, working: map[string]bool{}, wake: make(chan struct{}, 1)}
	return rs, nil
}

func (rs *ReadStates) tracking() bool {
	re := rs.r.cfg.Reactions
	return re != nil && re.Read != "" && rs.sub != nil
}

// records is whether accepted messages get a store row: for tracking, and
// for the status pin, which restores its pending messages from them.
func (rs *ReadStates) records() bool { return rs.tracking() || rs.r.status.pin != nil }

func (rs *ReadStates) typingFor() time.Duration {
	if t := rs.r.cfg.Typing; t != nil {
		return time.Duration(t.Seconds) * time.Second
	}
	return 0
}

// accepted is the accept point: the yard has the message as event seq.
// Never fails: the cursor is not held by a chat action.
func (rs *ReadStates) accepted(ctx context.Context, mid int64, rt Route, thread int64, seq uint64) {
	if rs.records() {
		row := store.ReadState{MessageID: mid, ConversationID: rt.Conversation, ThreadID: thread, Seq: int64(seq), Crew: rt.Crew}
		if _, err := rs.r.st.Land(ctx, row, rs.r.now()); err != nil {
			rs.r.log.Warn("relay: read state not recorded", "msg", mid, "err", err)
		}
	}
	if d := rs.typingFor(); d > 0 {
		now := rs.r.now()
		rs.tmu.Lock()
		w := rs.windows[thread]
		if w == nil || w.conv != rt.Conversation {
			w = &window{conv: rt.Conversation, opened: now}
			rs.windows[thread] = w
		}
		w.crew, w.until = rt.Crew, now.Add(d)
		rs.tmu.Unlock()
		rs.kick()
	}
}

// React sets an agent's reaction (empty clears) on a message under the
// reaction lock; a done reaction on a tracked message makes it done.
// Calls with the same key are answered from the ledger.
func (rs *ReadStates) React(ctx context.Context, mid int64, emoji, key string) (store.Delivery, error) {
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
	if ferr := rs.r.st.FinishDelivery(ctx, key, d.Status, "", rs.r.now()); ferr != nil && err == nil {
		err = ferr
	}
	if err == nil && rs.tracking() && emoji == rs.r.cfg.Reactions.Done {
		if moved, _ := rs.r.st.AdvanceReadState(ctx, mid, store.ReadDone, rs.r.now()); moved {
			rs.closeOffer(ctx, mid, "readstates.offer.done")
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

// Sent ends the typing window of the conversation a send went to.
func (rs *ReadStates) Sent(conv string) {
	rs.tmu.Lock()
	defer rs.tmu.Unlock()
	for th, w := range rs.windows {
		if w.conv == conv {
			delete(rs.windows, th)
		}
	}
}

func (rs *ReadStates) kick() {
	select {
	case rs.wake <- struct{}{}:
	default:
	}
}

// event is one stream event's data, every field any handled kind reads.
type event struct {
	Source     string            `json:"source"`
	Deliveries map[string]string `json:"deliveries"`
	Reader     string            `json:"reader"`
	Through    *int64            `json:"through"`
	Session    string            `json:"session"`
	Crew       string            `json:"crew"`
	Seq        *int64            `json:"seq"`
	Status     string            `json:"status"`
	User       string            `json:"user"`
}

// handle takes one event of the stream. A malformed event is logged by
// kind and skipped.
func (rs *ReadStates) handle(ctx context.Context, e yard.Event) {
	switch e.Kind {
	case "hook", "inbox_read", "inbox_shown", "replied", "crew_status", "crew_stopped":
	case "crew_usage", "crew_started", "crew_rotation_asked", "crew_context_asked", "crew_restart_requested", "crew_switch_requested", "handoff":
		rs.handleCrew(ctx, e)
		return
	default:
		return
	}
	var d event
	if len(e.Data) > 0 {
		if err := json.Unmarshal(e.Data, &d); err != nil {
			rs.r.log.Warn("relay: stream event refused", "kind", e.Kind, "seq", e.Seq)
			return
		}
	}
	switch e.Kind {
	case "crew_status", "crew_stopped":
		if d.Crew == "" || d.User != "" {
			return
		}
		rs.tmu.Lock()
		rs.working[d.Crew] = e.Kind == "crew_status" && d.Status == "working"
		rs.tmu.Unlock()
		if e.Kind == "crew_status" && d.Status == "idle" {
			rs.r.status.crewIdle(d.Crew, e.Seq)
		}
		rs.kick()
		return
	}
	rs.r.status.settle(e.Kind, e, d)
	if !rs.records() {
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
	moved, err := rs.r.st.AdvanceReadState(ctx, row.MessageID, state, rs.r.now())
	if err != nil || !moved {
		return
	}
	rs.closeOffer(ctx, row.MessageID, notice)
}

// closeOffer draws an offered nudge's end on its message, without its
// button; rs.mu is held.
func (rs *ReadStates) closeOffer(ctx context.Context, mid int64, notice string) {
	row, ok, err := rs.r.st.ReadStateOf(ctx, mid)
	if err != nil || !ok || row.Offer != store.OfferOffered {
		return
	}
	if _, err := rs.r.st.SetNudgeOffer(ctx, mid, store.OfferClosed, row.OfferMessageID, rs.r.now()); err != nil {
		return
	}
	if row.OfferMessageID > 0 {
		_, err = rs.r.bot.EditMessageText(ctx, tg.EditMessageTextParams{ChatID: rs.r.cfg.Bot.ChatID,
			MessageID: row.OfferMessageID, Text: rs.r.notice(rs.cat.T(notice, nil))})
		if err != nil {
			rs.r.log.Warn("relay: nudge offer not closed", "msg", mid, "err", err)
		}
	}
}

// run drives typing and offers until ctx ends.
func (rs *ReadStates) run(ctx context.Context) {
	typing := time.NewTicker(rs.typingEvery)
	defer typing.Stop()
	offers := time.NewTicker(rs.offerEvery)
	defer offers.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-rs.wake:
			rs.typeNow(ctx)
		case <-typing.C:
			rs.typeNow(ctx)
		case <-offers.C:
			rs.offer(ctx)
		}
	}
}

// typeNow shows typing in every thread whose window is open, or whose
// crew member works on its message; a window past both ends.
func (rs *ReadStates) typeNow(ctx context.Context) {
	now := rs.r.now()
	var threads []int64
	rs.tmu.Lock()
	for th, w := range rs.windows {
		if now.Sub(w.opened) > typingMax || (!now.Before(w.until) && !rs.working[w.crew]) {
			delete(rs.windows, th)
			continue
		}
		threads = append(threads, th)
	}
	rs.tmu.Unlock()
	for _, th := range threads {
		if err := rs.r.bot.SendChatAction(ctx, rs.r.cfg.Bot.ChatID, th, "typing"); err != nil && ctx.Err() == nil {
			rs.r.log.Info("relay: typing not shown", "thread", th, "err", err)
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
	_ = rs.r.st.FinishDelivery(ctx, key, status, receipt, now)
	switch status {
	case store.DeliverySent:
		_, _ = rs.r.st.SetNudgeOffer(ctx, row.MessageID, store.OfferOffered, sent.MessageID, now)
	case store.DeliveryAmbiguous:
		_, _ = rs.r.st.SetNudgeOffer(ctx, row.MessageID, store.OfferClosed, 0, now)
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
	_, err = rs.yard.NudgeSession(ctx, yard.Nudge{Target: row.Crew, Text: fmt.Sprintf(offerLine, row.Seq)})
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

// settleSent makes the message a send of conv replied to done in the store,
// so a restart does not bring it back as pending. An unknown conv (a
// reaction by explicit id) settles mid on its own: Telegram ids are unique
// per chat.
func (rs *ReadStates) settleSent(conv string, mid int64) {
	if !rs.records() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if row, ok, err := rs.r.st.ReadStateOf(ctx, mid); err == nil && ok && (conv == "" || row.ConversationID == conv) {
		rs.step(ctx, row, store.ReadDone, "readstates.offer.done")
	}
}
