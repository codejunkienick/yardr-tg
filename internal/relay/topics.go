package relay

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"yardr-tg/internal/config"
	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// Resolve's refusals, worded as the Python bridge's.
var (
	ErrUnresolved   = errors.New("conversation ID is not the paired private chat or a configured topic")
	ErrNoTopic      = errors.New("topic is not configured, created or served")
	ErrTopicDeleted = errors.New("topic has been deleted")
	ErrNotDynamic   = errors.New("topic must be a served dynamic topic")
	ErrConflict     = errors.New("topic and conversation do not match")
)

// Topics maps the paired chat's forum topics: configured [[topic]] tables
// created once and recorded by name, and dynamic topics recorded by thread ID.
type Topics struct {
	cfg *config.Config
	bot *tg.Client
	st  *store.Store
	log *slog.Logger
	now func() time.Time

	// Keep poll discovery behind the bridge's topic mutations.
	mu sync.Mutex
}

// NewTopics is the topic map of cfg's chat over st; bot may be nil for a
// reader that creates nothing.
func NewTopics(cfg *config.Config, bot *tg.Client, st *store.Store, log *slog.Logger) *Topics {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Topics{cfg: cfg, bot: bot, st: st, log: log, now: time.Now}
}

// Route is where an entry of one Telegram thread goes in the yard.
type Route struct {
	Conversation string
	Thread       int64 // the Telegram thread a send goes to; 0 for General
	Topic        string
	Crew         string
	// Prefix is the [topic: …] line an inbound entry starts with.
	Prefix string
}

func (t *Topics) main() Route {
	return Route{Conversation: yard.Conversation(t.cfg.Bot.ChatID, 0), Topic: "general", Crew: t.cfg.Crew}
}

func (t *Topics) auto() bool { return t.cfg.Topics.Auto != nil && *t.cfg.Topics.Auto }

// route is the conversation an inbound entry of thread goes on: General
// the chat's; a configured or served auto topic its own, under a
// [topic: <name>] line; any other thread the chat's, labelled not
// configured.
func (t *Topics) route(ctx context.Context, thread int64) (Route, error) {
	if thread <= 0 {
		return t.main(), nil
	}
	rows, err := t.st.Topics(ctx)
	if err != nil {
		return Route{}, err
	}
	for _, row := range rows {
		if row.ThreadID == thread && row.Deleted {
			return Route{}, ErrTopicDeleted
		}
	}
	for _, rt := range t.served(rows) {
		if rt.Thread == thread {
			rt.Prefix = "[topic: " + rt.Topic + "]\n"
			return rt, nil
		}
	}
	rt := t.main()
	rt.Prefix = fmt.Sprintf("[topic: thread %d | not configured: reply lands in the main chat]\n", thread)
	t.log.Info("relay: topic thread not configured; relayed to the main conversation", "thread", thread)
	return rt, nil
}

// served are the topics a send may name: every configured topic recorded
// and dynamic topics under their display names.
func (t *Topics) served(rows []store.Topic) []Route {
	var out []Route
	var autos []store.Topic
	for _, row := range rows {
		switch {
		case row.Deleted:
			continue
		case row.Kind == store.TopicConfigured && t.cfg.TopicByName(row.Name) != nil:
			c := t.cfg.TopicByName(row.Name)
			out = append(out, Route{Conversation: yard.Conversation(t.cfg.Bot.ChatID, row.ThreadID),
				Thread: row.ThreadID, Topic: c.Name, Crew: c.Crew})
		case row.Kind == store.TopicAuto && (row.OnDemand || t.auto()):
			autos = append(autos, row)
		}
	}
	names := autoNames(autos, t.cfg.Topic)
	for _, row := range autos {
		out = append(out, Route{Conversation: yard.Conversation(t.cfg.Bot.ChatID, row.ThreadID),
			Thread: row.ThreadID, Topic: names[row.ThreadID], Crew: row.Crew})
	}
	return out
}

// Served lists the topics a send may name, configured first.
func (t *Topics) Served(ctx context.Context) ([]Route, error) {
	rows, err := t.st.Topics(ctx)
	if err != nil {
		return nil, err
	}
	return t.served(rows), nil
}

// crewRoutes lists a crew's served topics first, then General if bound to it.
func (t *Topics) crewRoutes(ctx context.Context, crew string) ([]Route, error) {
	routes, err := t.Served(ctx)
	if err != nil {
		return nil, err
	}
	routes = slices.DeleteFunc(routes, func(rt Route) bool { return rt.Crew != crew })
	if rt := t.main(); rt.Crew == crew {
		routes = append(routes, rt)
	}
	return routes, nil
}

// Resolve is the route a /v1 request names: topic by a served topic's
// name, else conversation by id, else the paired chat. ErrUnresolved for
// one this bridge does not serve, ErrConflict for a general topic paired
// with a non-general conversation.
func (t *Topics) Resolve(ctx context.Context, topic, conversation string) (Route, error) {
	if topic == "" || topic == "general" {
		if conversation == "" || conversation == t.main().Conversation {
			return t.main(), nil
		}
		if topic == "general" {
			return Route{}, ErrConflict
		}
	}
	served, err := t.Served(ctx)
	if err != nil {
		return Route{}, err
	}
	for _, rt := range served {
		if (topic != "" && topic != "general" && strings.EqualFold(rt.Topic, topic)) ||
			((topic == "" || topic == "general") && rt.Conversation == conversation) {
			return rt, nil
		}
	}
	if topic != "" && topic != "general" {
		return Route{}, ErrNoTopic
	}
	return Route{}, ErrUnresolved
}

// Create adds an explicitly served topic in the paired chat.
func (t *Topics) Create(ctx context.Context, p tg.CreateForumTopicParams, crew string) (Route, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	p.ChatID = t.cfg.Bot.ChatID
	if crew == "" {
		crew = t.cfg.Crew
	}
	ft, err := t.bot.CreateForumTopic(ctx, p)
	if err != nil || ft.MessageThreadID <= 0 || ft.Name == "" {
		return Route{}, errors.New("Telegram topic creation unconfirmed")
	}
	// Finish recording a confirmed mutation even if the caller disconnected.
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := t.st.RecordOnDemandTopic(save, ft.MessageThreadID, ft.Name, crew, t.now()); err != nil {
		return Route{}, err
	}
	return Route{Thread: ft.MessageThreadID, Topic: ft.Name, Crew: crew,
		Conversation: yard.Conversation(p.ChatID, ft.MessageThreadID)}, nil
}

// dynamic resolves the selector to a served dynamic topic's route.
func (t *Topics) dynamic(ctx context.Context, topic, conversation string, threadID int64) (Route, error) {
	if threadID > 0 {
		conversation = yard.Conversation(t.cfg.Bot.ChatID, threadID)
	}
	rt, err := t.Resolve(ctx, topic, conversation)
	if err != nil {
		return Route{}, err
	}
	row, ok, err := t.st.TopicByThread(ctx, rt.Thread)
	if err != nil {
		return Route{}, err
	}
	if !ok || row.Kind != store.TopicAuto {
		return Route{}, ErrNotDynamic
	}
	return rt, nil
}

// Delete removes a served dynamic topic. Keep its thread ID so late Telegram
// updates cannot recreate the route or fall back to the main conversation.
func (t *Topics) Delete(ctx context.Context, topic, conversation string, threadID int64) (int64, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	rt, err := t.dynamic(ctx, topic, conversation, threadID)
	if err != nil {
		return 0, err
	}
	if err := t.bot.DeleteForumTopic(ctx, t.cfg.Bot.ChatID, rt.Thread); err != nil {
		return 0, errors.New("Telegram topic deletion unconfirmed")
	}
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return rt.Thread, t.st.MarkTopicDeleted(save, rt.Thread, t.now())
}

// SetClosed closes or reopens a served dynamic topic.
func (t *Topics) SetClosed(ctx context.Context, closed bool, topic, conversation string, threadID int64) (int64, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	rt, err := t.dynamic(ctx, topic, conversation, threadID)
	if err != nil {
		return 0, err
	}
	call := t.bot.ReopenForumTopic
	if closed {
		call = t.bot.CloseForumTopic
	}
	if err := call(ctx, t.cfg.Bot.ChatID, rt.Thread); err != nil {
		return 0, errors.New("Telegram topic state change unconfirmed")
	}
	return rt.Thread, nil
}

// Edit renames a served dynamic topic or changes its icon, updating the
// stored name when a new one is given.
func (t *Topics) Edit(ctx context.Context, topic, conversation string, threadID int64, name, iconCustomEmojiID string) (Route, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	rt, err := t.dynamic(ctx, topic, conversation, threadID)
	if err != nil {
		return Route{}, err
	}
	p := tg.EditForumTopicParams{ChatID: t.cfg.Bot.ChatID, MessageThreadID: rt.Thread, Name: name}
	if iconCustomEmojiID != "" {
		p.IconCustomEmojiID = &iconCustomEmojiID
	}
	if err := t.bot.EditForumTopic(ctx, p); err != nil {
		return Route{}, errors.New("Telegram topic edit unconfirmed")
	}
	if name == "" {
		return rt, nil
	}
	// Finish recording a confirmed mutation even if the caller disconnected.
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, err := t.st.SetAutoTopicName(save, rt.Thread, name, false, false, t.now()); err != nil {
		return Route{}, err
	}
	rt.Topic = name
	return rt, nil
}

// autoNames are the auto topics' display names: Telegram's name with [, ]
// and | and control characters made spaces, "thread <id>" when empty, and
// " #<id>" on every name that meets a configured or another auto name
// ignoring case.
func autoNames(rows []store.Topic, configured []config.Topic) map[int64]string {
	names := map[int64]string{}
	for _, row := range rows {
		n := strings.Map(func(r rune) rune {
			if strings.ContainsRune("[]|", r) || unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
				return ' '
			}
			return r
		}, row.Name)
		n = strings.Join(strings.Fields(n), " ")
		if rs := []rune(n); len(rs) > 128 {
			n = strings.TrimRight(string(rs[:128]), " ")
		}
		if n == "" {
			n = "thread " + strconv.FormatInt(row.ThreadID, 10)
		}
		names[row.ThreadID] = n
	}
	taken := map[string]bool{"general": true}
	for _, c := range configured {
		taken[strings.ToLower(c.Name)] = true
	}
	for {
		count := map[string]int{}
		for _, n := range names {
			count[strings.ToLower(n)]++
		}
		clash := false
		for id, n := range names {
			if k := strings.ToLower(n); taken[k] || count[k] > 1 {
				names[id] = n + " #" + strconv.FormatInt(id, 10)
				clash = true
			}
		}
		if !clash {
			return names
		}
	}
}

// observe records what a topic message says of its thread. With auto on,
// a thread first seen becomes an auto topic, and
// forum_topic_created (on the message or its root) names it once,
// forum_topic_edited renames it.
func (t *Topics) observe(ctx context.Context, thread int64, m *tg.Message, in inbound) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	row, ok, err := t.st.TopicByThread(ctx, thread)
	if err != nil {
		return err
	}
	if row.Deleted {
		return ErrTopicDeleted
	}
	if (ok && row.Kind != store.TopicAuto) || (!t.auto() && !row.OnDemand) {
		return nil
	}
	now := t.now()
	if in.Edited != nil {
		if ok && in.Edited.Name != nil {
			_, err = t.st.SetAutoTopicName(ctx, thread, *in.Edited.Name, false, false, now)
		}
		return err
	}
	if !ok {
		if _, err := t.st.AddAutoTopic(ctx, thread, t.cfg.Crew, now); err != nil {
			return err
		}
	}
	created := in.Created
	if created == nil && m.ReplyToMessage != nil {
		root, _ := parseInbound(m.ReplyToMessage.Raw)
		created = root.Created
	}
	if created != nil && created.Name != nil {
		_, err = t.st.SetAutoTopicName(ctx, thread, *created.Name, created.Implicit, true, now)
	}
	return err
}

// EnsureConfigured creates each configured topic not yet recorded, once:
// the creation goes under the ledger key topic:create:<name>, so a
// creation whose answer was lost is never repeated (it is logged and the
// topic stays unserved until the operator records it). A configured
// topic's crew follows the settings.
func (t *Topics) EnsureConfigured(ctx context.Context) error {
	for _, c := range t.cfg.Topic {
		if row, ok, err := t.st.ConfiguredTopic(ctx, c.Name); err != nil {
			return err
		} else if ok {
			if row.Crew != c.Crew {
				if err := t.st.RecordTopic(ctx, c.Name, row.ThreadID, c.Crew, t.now()); err != nil {
					return err
				}
			}
			continue
		}
		key := "topic:create:" + strings.ToLower(c.Name)
		d, reserved, err := t.st.ReserveDelivery(ctx, key, "topic:"+strings.ToLower(c.Name), t.now())
		if err != nil {
			return err
		}
		if !reserved {
			id, perr := strconv.ParseInt(d.Receipt, 10, 64)
			if d.Status != store.DeliverySent || perr != nil {
				t.log.Warn("relay: topic creation unconfirmed; record it by hand", "topic", c.Name)
				continue
			}
			if err := t.st.RecordTopic(ctx, c.Name, id, c.Crew, t.now()); err != nil {
				return err
			}
			continue
		}
		ft, err := t.bot.CreateForumTopic(ctx, tg.CreateForumTopicParams{ChatID: t.cfg.Bot.ChatID, Name: c.Name})
		save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		if err != nil {
			status := store.DeliveryFailed
			if tg.IsUnconfirmed(err) {
				status = store.DeliveryAmbiguous
			}
			_ = t.st.FinishDelivery(save, key, status, "", t.now())
			cancel()
			t.log.Warn("relay: topic not created", "topic", c.Name, "err", err)
			continue
		}
		id := strconv.FormatInt(ft.MessageThreadID, 10)
		err = t.st.FinishDelivery(save, key, store.DeliverySent, id, t.now())
		cancel()
		if err != nil {
			return err
		}
		if err := t.st.RecordTopic(ctx, c.Name, ft.MessageThreadID, c.Crew, t.now()); err != nil {
			return err
		}
	}
	return nil
}
