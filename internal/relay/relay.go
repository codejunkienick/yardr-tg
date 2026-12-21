// Package relay is the bridge's inbound half: one getUpdates long poll
// whose cursor lives in the store, the paired chat/user allowlist applied
// before anything an update names is read, forum topic routing, inbound
// files through internal/media, and delivery to the yard's hook. Live turn,
// typing, and draft state live in Awareness (awareness.go); durable read
// states and nudge offers live in ReadStates (readstates.go); per-topic
// pins consume Awareness in StatusPin (statuspin.go).
package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"yardr-tg/internal/cards"
	"yardr-tg/internal/commands"
	"yardr-tg/internal/config"
	"yardr-tg/internal/hubs"
	"yardr-tg/internal/i18n"
	"yardr-tg/internal/media"
	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// Poll defaults.
const (
	PollTimeout  = 20 // seconds Telegram holds a getUpdates open
	PollFailures = 10 // consecutive failures before Run gives up for a restart
	GCEvery      = 24 * time.Hour
	quoteMax     = 240
	replyMax     = 120
)

// AllowedUpdates are the update kinds the bridge asks Telegram for.
var AllowedUpdates = []string{"message", "callback_query", "widget_query", "stopped_message_generation"}

// forwardKeys mark a forwarded message, in Bot API 7+ and older form.
var forwardKeys = []string{"forward_origin", "forward_from", "forward_from_chat", "forward_from_message_id",
	"forward_signature", "forward_sender_name", "forward_date"}

var quoteDelimiters = strings.NewReplacer("[", "(", "]", ")", "|", "/")

// Options configure a Relay. Yard, Stream, Cards and Hubs are nil without
// [yardr] home and operator; Media is required.
type Options struct {
	Config *config.Config
	Bot    *tg.Client
	Store  *store.Store
	Hook   *yard.Hook
	Yard   *yard.Client
	Stream *yard.Stream
	Cards  *cards.Service
	Hubs   *hubs.Service
	Media  *media.Media
	Log    *slog.Logger
	Now    func() time.Time
	// PollTimeout overrides the long-poll seconds (tests use 0).
	PollTimeout *int
	// Backoff is the wait unit after a failed poll (default 2s).
	Backoff time.Duration
	// Tick overrides how often typing is shown and offers are looked for
	// (default 4 s and 5 s); tests shorten it.
	Tick time.Duration
}

// Relay polls Telegram and relays the paired user's messages to the yard.
type Relay struct {
	cfg    *config.Config
	bot    *tg.Client
	st     *store.Store
	hook   *yard.Hook
	cards  *cards.Service
	hubs   *hubs.Service
	media  *media.Media
	log    *slog.Logger
	now    func() time.Time
	poll   int
	wait   time.Duration
	cat    *i18n.Catalog
	sub    *yard.Subscription
	topics *Topics
	reads  *ReadStates
	aware  *Awareness
	status *StatusPin

	checklists checklists
	runNudge   func(context.Context, string, ...string) error

	editMu sync.Mutex
	edits  map[int64]*msgLock
	// Replacements the HTTP API recorded since the current getUpdates
	// batch arrived. A tap queued in the batch behind a slow handler
	// still sees one that completed before its command started.
	batchReplacements map[int64]struct{}

	lastPoll atomic.Int64 // unix ms of the last good getUpdates
}

type msgLock struct {
	mu   sync.Mutex
	refs int
}

// LockMessageEdit serializes Telegram edits and control state updates for mid
// across replacements and callback redraws.
func (r *Relay) LockMessageEdit(mid int64) func() {
	r.editMu.Lock()
	if r.edits == nil {
		r.edits = map[int64]*msgLock{}
	}
	l := r.edits[mid]
	if l == nil {
		l = &msgLock{}
		r.edits[mid] = l
	}
	l.refs++
	r.editMu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		r.editMu.Lock()
		l.refs--
		if l.refs == 0 {
			delete(r.edits, mid)
		}
		r.editMu.Unlock()
	}
}

// NoteMessageReplacement records an HTTP edit that may have changed mid,
// even with no command running: a tap queued in the current batch reads
// the record when its command starts. The caller holds mid's edit lock
// until the replacement outcome is recorded.
func (r *Relay) NoteMessageReplacement(mid int64) {
	r.editMu.Lock()
	defer r.editMu.Unlock()
	if r.batchReplacements == nil {
		r.batchReplacements = map[int64]struct{}{}
	}
	r.batchReplacements[mid] = struct{}{}
}

// New is a Relay over o.
func New(o Options) (*Relay, error) {
	if o.Config == nil || o.Bot == nil || o.Store == nil || o.Hook == nil || o.Media == nil {
		return nil, errors.New("relay: config, bot, store, hook and media are required")
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	r := &Relay{cfg: o.Config, bot: o.Bot, st: o.Store, hook: o.Hook, cards: o.Cards, hubs: o.Hubs, media: o.Media,
		log: o.Log, now: o.Now, poll: PollTimeout, wait: o.Backoff, runNudge: execNudge}
	if o.PollTimeout != nil {
		r.poll = *o.PollTimeout
	}
	if r.wait <= 0 {
		r.wait = 2 * time.Second
	}
	r.topics = NewTopics(o.Config, o.Bot, o.Store, o.Log)
	r.topics.now = o.Now
	cat, err := i18n.For(o.Config.Language)
	if err != nil {
		return nil, fmt.Errorf("relay: %w", err)
	}
	r.cat = cat
	r.reads = &ReadStates{r: r, yard: o.Yard, cat: cat, offerEvery: offerEvery}
	r.aware = newAwareness(r, o.Yard)
	r.status = newStatusPin(r, o.Yard, cat)
	seconds := o.Config.Telegram.ChecklistDebounceSeconds
	if seconds <= 0 {
		seconds = config.DefaultChecklistDebounceSeconds
	}
	r.checklists.wake = make(chan struct{}, 1)
	r.checklists.debounce = time.Duration(seconds) * time.Second
	if o.Tick > 0 {
		r.aware.typingEvery = o.Tick
		r.aware.draftEvery = o.Tick
		r.status.debounce = o.Tick
		r.reads.offerEvery = o.Tick
	}
	// Register before the yard stream can start replaying its backlog.
	if o.Stream != nil {
		r.sub = o.Stream.Subscribe("read-states", r.handleEvent)
	}
	return r, nil
}

func (r *Relay) notice(text string) string { return config.Notice(r.cfg.Telegram.SystemPrefix, text) }

// Topics is the relay's topic map, shared with the HTTP API.
func (r *Relay) Topics() *Topics { return r.topics }

// React sets or clears an agent's reaction through the delivery ledger.
func (r *Relay) React(ctx context.Context, mid int64, emoji, key string) (store.Delivery, error) {
	return r.reads.React(ctx, mid, emoji, key)
}

// LockThreadPost coordinates an outbound reply with the thread's draft stream.
func (r *Relay) LockThreadPost(ctx context.Context, thread int64) (func(), error) {
	return r.bot.LockThreadPost(ctx, r.cfg.Bot.ChatID, thread)
}

// TurnSent ends typing on conv and settles replyTo, or all turns on conv
// when there is no reply target.
func (r *Relay) TurnSent(conv string, replyTo int64) { r.aware.OnSend(conv, replyTo) }

// OutboundPosted ends initial typing and rotates a live draft after a post
// that leaves the crew's turns active.
func (r *Relay) OutboundPosted(thread int64, conv string) {
	r.aware.OnOutboundPosted(thread, conv)
}

// LastPollOK is when getUpdates last answered, zero before the first.
func (r *Relay) LastPollOK() time.Time {
	if v := r.lastPoll.Load(); v != 0 {
		return time.UnixMilli(v).UTC()
	}
	return time.Time{}
}

// Run polls until ctx ends (nil) or Telegram answers 409 Conflict (an
// error matching tg.ErrConflict409, for exit code 2), or PollFailures polls
// in a row failed. An update whose relay fails keeps the cursor: it is
// fetched and relayed again. Awareness, read states, status pins and the
// daily GC run beside it.
func (r *Relay) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	var bg sync.WaitGroup
	start := func(fn func()) {
		bg.Add(1)
		go func() {
			defer bg.Done()
			fn()
		}()
	}
	defer func() {
		cancel()
		r.aware.Stop()
		if r.sub != nil {
			r.sub.Close()
		}
		bg.Wait()
	}()
	r.aware.Start(ctx, &bg)
	start(func() { r.aware.runTyping(ctx) })
	start(func() { r.reads.run(ctx) })
	start(func() { r.status.run(ctx) })
	start(func() { r.gcLoop(ctx) })
	offset, err := r.startOffset(ctx)
	if err != nil {
		return fmt.Errorf("relay: read cursor: %w", err)
	}
	start(func() { r.runChecklists(ctx) })
	failures := 0
	for ctx.Err() == nil {
		ups, err := r.bot.GetUpdates(ctx, tg.GetUpdatesParams{Offset: offset, Timeout: r.poll, AllowedUpdates: AllowedUpdates})
		if err == nil {
			r.lastPoll.Store(r.now().UnixMilli())
			offset, err = r.drain(ctx, ups, offset)
		}
		switch {
		case ctx.Err() != nil:
			return nil
		case errors.Is(err, tg.ErrConflict409):
			return err
		case err == nil:
			failures = 0
			continue
		}
		failures++
		r.log.Warn("relay: poll failed; inbound cursor retained", "err", err, "failures", failures)
		if failures >= PollFailures {
			return fmt.Errorf("relay: %d polls failed in a row: %w", failures, err)
		}
		wait := r.wait * time.Duration(min(failures, 5))
		var rl *tg.RateLimitError
		if errors.As(err, &rl) {
			wait = max(wait, rl.RetryAfter)
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
	}
	return nil
}

func (r *Relay) startOffset(ctx context.Context) (int64, error) {
	v, ok, err := r.st.Cursor(ctx, store.CursorTelegramOffset)
	if err != nil || ok {
		return v, err
	}
	if r.cfg.PairingUpdateID >= 0 {
		return r.cfg.PairingUpdateID + 1, nil
	}
	return 0, nil
}

// drain handles updates in order, advancing the stored cursor past each
// one handled; the first failure stops it with the cursor on that update.
func (r *Relay) drain(ctx context.Context, ups []tg.Update, offset int64) (int64, error) {
	// Only replacements recorded from here on fence this batch's
	// commands; earlier ones predate anything queued in it.
	r.editMu.Lock()
	r.batchReplacements = map[int64]struct{}{}
	r.editMu.Unlock()
	for i := range ups {
		u := &ups[i]
		if u.UpdateID < 0 {
			return offset, errors.New("relay: update with a negative update_id")
		}
		if u.UpdateID < offset {
			continue
		}
		if err := r.handle(ctx, u); err != nil {
			return offset, fmt.Errorf("update %d: %w", u.UpdateID, err)
		}
		next, err := r.st.AdvanceCursor(ctx, store.CursorTelegramOffset, u.UpdateID+1, r.now())
		if err != nil {
			return offset, err
		}
		offset = next
	}
	return offset, nil
}

func (r *Relay) gcLoop(ctx context.Context) {
	t := time.NewTicker(GCEvery)
	defer t.Stop()
	for {
		now := r.now()
		r.aware.Expire(now)
		if res, err := r.st.RunGC(ctx, now); err != nil && ctx.Err() == nil {
			r.log.Warn("relay: store gc", "err", err)
		} else if err == nil {
			r.log.Info("relay: store gc", "deliveries", res.Deliveries, "cards", res.Cards, "buttons", res.Buttons,
				"read_states", res.ReadStates, "carousels", res.Carousels, "checklists", res.Checklists)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// paired is the allowlist: the paired user, a person, in the paired
// private chat. Nothing else an update names is read before it passes.
func (r *Relay) paired(chat tg.Chat, from *tg.User) bool {
	return chat.Type == "private" && chat.ID == r.cfg.Bot.ChatID &&
		from != nil && !from.IsBot && from.ID == r.cfg.Bot.UserID
}

func (r *Relay) handle(ctx context.Context, u *tg.Update) error {
	switch {
	case u.DecodeErr != nil:
		r.log.Warn("relay: undecodable update skipped", "update", u.UpdateID, "err", u.DecodeErr)
		return nil
	case u.CallbackQuery != nil:
		return r.callback(ctx, u.UpdateID, u.CallbackQuery)
	case u.WidgetQuery != nil:
		// Acked empty for the paired user only; the bridge keeps no widget state.
		if q := u.WidgetQuery; q.From.ID == r.cfg.Bot.UserID && !q.From.IsBot {
			if err := r.bot.AnswerWidgetQuery(ctx, tg.AnswerWidgetQueryParams{WidgetQueryID: q.ID}); err != nil {
				r.log.Warn("relay: widget query not answered", "update", u.UpdateID, "err", err)
			}
		}
		return nil
	case u.GenerationStopped != nil:
		if g := u.GenerationStopped; g.Chat.Type == "private" && g.Chat.ID == r.cfg.Bot.ChatID {
			r.aware.OnDraftStopped(ctx, g)
		}
		return nil
	case u.Message != nil:
		if !r.paired(u.Message.Chat, u.Message.From) {
			r.log.Warn("relay: update dropped: not the paired user in the paired chat", "update", u.UpdateID)
			return nil
		}
		return r.message(ctx, u.UpdateID, u.Message)
	}
	return nil
}

// callback routes a tap. Its answer failing never holds the cursor: the
// tap was taken, and Telegram expires an unanswered query.
func (r *Relay) callback(ctx context.Context, update int64, q *tg.CallbackQuery) error {
	var err error
	command := commands.ForCallback(r.cfg, q.Data)
	switch {
	case q.Message == nil || !r.paired(q.Message.Chat, &q.From):
		r.log.Warn("relay: callback dropped: not the paired user in the paired chat", "update", update)
		err = r.bot.AnswerCallbackQuery(ctx, tg.AnswerCallbackQueryParams{CallbackQueryID: q.ID})
	case cards.IsCallback(q.Data) && r.cards != nil:
		err = r.cards.HandleCallback(ctx, q)
	case strings.HasPrefix(q.Data, hubs.Prefix) && r.hubs != nil:
		err = r.hubs.HandleCallback(ctx, q)
	case isOffer(q.Data):
		err = r.reads.tap(ctx, q)
	case strings.HasPrefix(q.Data, config.NudgeHeldCallbackPrefix):
		r.nudgeHeldTap(ctx, q)
	case strings.HasPrefix(q.Data, config.ChecklistCallbackPrefix):
		return r.checklistTap(ctx, q)
	case strings.HasPrefix(q.Data, config.CarouselCallbackPrefix):
		if err := r.carouselTap(ctx, q); err != nil {
			if errors.Is(err, ErrTopicDeleted) {
				r.answer(ctx, q, "", false)
				return nil
			}
			return fmt.Errorf("carousel tap not relayed: %w", err)
		}
	case strings.HasPrefix(q.Data, AskPrefix) || strings.HasPrefix(q.Data, ActPrefix):
		if err := r.agentTap(ctx, update, q); err != nil {
			if errors.Is(err, ErrTopicDeleted) {
				r.answer(ctx, q, "", false)
				return nil
			}
			return fmt.Errorf("agent tap not relayed: %w", err) // held: the tap is taken again
		}
	case command != nil:
		mid, data := q.Message.MessageID, q.Data
		r.runCommand(ctx, command, commands.Payload{Kind: "callback", UpdateID: update,
			CallbackData: &data, CallbackMessageID: &mid}, q, topicThread(q.Message))
	// Legacy hub prefixes can also belong to a configured command.
	case hubs.IsCallback(q.Data) && r.hubs != nil:
		err = r.hubs.HandleCallback(ctx, q)
	default:
		r.log.Info("relay: callback dropped: no registered prefix", "update", update)
		err = r.bot.AnswerCallbackQuery(ctx, tg.AnswerCallbackQueryParams{CallbackQueryID: q.ID})
	}
	if err != nil {
		r.log.Warn("relay: callback not answered", "update", update, "err", err)
	}
	return nil
}

// topicThread is the forum thread a message is in, 0 for none.
func topicThread(m *tg.Message) int64 {
	if m.IsTopicMessage && m.MessageThreadID > 0 {
		return m.MessageThreadID
	}
	return 0
}

// inbound is a message's raw fields the typed Message does not model.
type inbound struct {
	Quote *struct {
		Text *string `json:"text"`
	} `json:"quote"`
	Created *topicService `json:"forum_topic_created"`
	Edited  *topicService `json:"forum_topic_edited"`
}

type topicService struct {
	Name     *string `json:"name"`
	Implicit bool    `json:"is_name_implicit"`
}

func parseInbound(raw json.RawMessage) (inbound, map[string]json.RawMessage) {
	var in inbound
	var keys map[string]json.RawMessage
	_ = json.Unmarshal(raw, &in) // a malformed extra reads as absent
	_ = json.Unmarshal(raw, &keys)
	return in, keys
}

// Command is the bot command a message's text starts with ("decide" for
// "/decide@bot now"), lower case; "" for none.
func Command(text string) string {
	if !strings.HasPrefix(text, "/") {
		return ""
	}
	word, _, _ := strings.Cut(text[1:], " ")
	word, _, _ = strings.Cut(word, "\n")
	word, _, _ = strings.Cut(word, "@")
	return strings.ToLower(word)
}

func (r *Relay) message(ctx context.Context, update int64, m *tg.Message) error {
	extra, keys := parseInbound(m.Raw)
	forwarded := false
	for _, k := range forwardKeys {
		if _, ok := keys[k]; ok {
			forwarded = true
		}
	}
	thread := topicThread(m)
	if thread > 0 {
		if err := r.topics.observe(ctx, thread, m, extra); errors.Is(err, ErrTopicDeleted) {
			return nil
		} else if err != nil {
			return err
		}
	}
	// Forwarded material is not the user's instruction: it never answers a
	// card, runs a command or starts anything.
	if !forwarded && m.ReplyToMessage != nil && r.cards != nil {
		handled, err := r.cards.HandleReply(ctx, m)
		if !handled && err != nil {
			return err
		}
		if handled {
			if err != nil {
				r.log.Warn("relay: card reply", "update", update, "err", err)
			}
			return nil
		}
	}
	att, hasFile := media.ExtractAttachment(m)
	if !forwarded && !hasFile {
		if c, args, ok := commands.Match(r.cfg, m.Text); ok { // a command goes to its handler, never the yard
			mid := m.MessageID
			r.runCommand(ctx, c, commands.Payload{Kind: "command", UpdateID: update, Args: &args, MessageID: &mid}, nil, thread)
			return nil
		}
		switch cmd := Command(m.Text); {
		case r.hubs.Serves(cmd):
			_, args, _ := strings.Cut(m.Text, " ")
			if err := r.hubs.HandleCommand(ctx, m, cmd, args); err != nil {
				r.log.Warn("relay: /"+cmd, "update", update, "err", err)
			}
			return nil
		case cmd == "decide":
			if r.cards != nil {
				if err := r.cards.HandleDecide(ctx, m); err != nil {
					r.log.Warn("relay: /decide", "update", update, "err", err)
				}
				return nil
			}
		case cmd == "start":
			return nil
		}
	}
	if !hasFile && strings.TrimSpace(m.Text) == "" {
		return nil // a service message, a sticker: nothing to relay
	}
	if m.MessageID <= 0 {
		return errors.New("relay: message without a positive message_id")
	}
	var fwd *media.Forward
	header := ""
	if forwarded {
		f := media.ForwardSource(m.Raw)
		fwd, header = &f, media.ForwardHeader(f)
	}
	var job *media.Job
	text := m.Text
	if hasFile {
		text, job = r.media.Prepare(ctx, att, m.MessageID, m.Caption, fwd, thread)
	} else if forwarded {
		text = header + "\n" + media.QuoteLines(text)
	}
	quote := ""
	if !forwarded && extra.Quote != nil && extra.Quote.Text != nil {
		quote = media.CleanLine(quoteDelimiters.Replace(*extra.Quote.Text), quoteMax)
	}
	route, err := r.topics.route(ctx, thread)
	if errors.Is(err, ErrTopicDeleted) {
		return nil
	}
	if err != nil {
		return err
	}
	var reply *string
	if rt := m.ReplyToMessage; rt != nil && rt.MessageID > 0 && rt.MessageID != thread {
		s := strconv.FormatInt(rt.MessageID, 10) // in a topic, a reply to its root is no reply
		reply = &s
		if quote == "" {
			if excerpt := r.replyExcerpt(ctx, route.Conversation, s, rt); excerpt != "" {
				text = "[reply to " + s + ": " + excerpt + "]\n" + text
			}
		}
	}
	if quote != "" {
		text = "[quoted: " + quote + "]\n" + text
	}
	seq, err := r.deliver(ctx, route, strconv.FormatInt(m.MessageID, 10), yard.KindMessage, text, reply, forwarded)
	if errors.Is(err, yard.ErrDropped) {
		r.log.Warn("relay: the yard does not hear this sender; message dropped", "update", update)
		return nil
	}
	if err != nil {
		return err
	}
	r.aware.Landed(ctx, route, thread, m.MessageID, seq, text)
	if job != nil {
		return r.media.Confirm(job)
	}
	return nil
}

func (r *Relay) replyExcerpt(ctx context.Context, conversation, id string, parent *tg.Message) string {
	for _, body := range []string{parent.Text, parent.Caption} {
		if excerpt := media.CleanLine(quoteDelimiters.Replace(body), replyMax); excerpt != "" {
			return excerpt
		}
	}
	logged, ok, err := r.st.MessageByID(ctx, conversation, id)
	if err != nil {
		r.log.Warn("relay: reply preview lookup failed", "msg", id)
	}
	if !ok {
		return ""
	}
	return media.CleanLine(quoteDelimiters.Replace(logged.Text), replyMax)
}

// RelayTranscript is media's RelayFunc: a voice note's transcript, on the
// conversation of the thread the note was written in.
func (r *Relay) RelayTranscript(ctx context.Context, t media.Transcript) error {
	route, err := r.topics.route(ctx, t.ThreadID)
	if errors.Is(err, ErrTopicDeleted) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = r.deliver(ctx, route, t.ProviderID, yard.KindTranscript, t.Text, nil, t.Forwarded)
	if errors.Is(err, yard.ErrDropped) {
		return nil
	}
	return err
}

// deliver posts one entry to the yard's hook and, once the yard has it,
// adds it whole to the message log /v1/read serves.
func (r *Relay) deliver(ctx context.Context, rt Route, provider, kind, text string, reply *string, forwarded bool) (uint64, error) {
	now := r.now()
	var thread *int64
	if rt.Thread > 0 {
		thread = &rt.Thread
	}
	body := rt.Prefix + text
	seq, err := r.hook.Deliver(ctx, yard.Inbound{
		ID:           yard.DeliveryID(r.cfg.Bot.BotID, rt.Conversation, provider),
		Kind:         kind,
		Chat:         strconv.FormatInt(r.cfg.Bot.ChatID, 10),
		Conversation: rt.Conversation,
		Topic:        rt.Topic,
		ThreadID:     thread,
		MessageID:    provider,
		ReplyTo:      reply,
		From:         yard.InboundFrom{ID: strconv.FormatInt(r.cfg.Bot.UserID, 10), Name: r.cfg.UserDisplayName},
		Text:         body,
		Forwarded:    forwarded,
		ReceivedAt:   now,
	})
	if err != nil {
		return 0, err
	}
	if _, lerr := r.st.LogMessage(ctx, store.Message{ConversationID: rt.Conversation, Direction: store.DirectionIn,
		MessageID: provider, Sender: r.cfg.UserDisplayName, Text: body, At: now}); lerr != nil {
		r.log.Warn("relay: inbound message not logged", "msg", provider, "err", lerr)
	}
	return seq, nil
}
