// Package cards draws the yard's native cards in Telegram and acts on them.
// Every card is drawn from the JSON the yard's Cards and GetCard answer, and
// every tap or reply becomes one ActCard naming the guard (turn, held count,
// revision) the card was drawn at. It reads no YAML, parses none of the
// yard's sentences and keeps no list of kinds it can show: an action that
// takes a typed or hidden value is answered at the terminal or in
// Footplate, whatever card it is on.
//
// A button's callback_data is an opaque random token kept in the store,
// bound to the chat, message, card and guard it was drawn for, so a tap
// names nothing the bridge did not draw. A weighty card's action, and one
// the yard says takes weighed, runs only on a second step within
// ConfirmFor: a Confirm tap, or a reply of the ask's number.
package cards

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/i18n"
	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// Yard is what the bridge reads and writes of the yard's cards;
// *yard.Client is one.
type Yard interface {
	Actor() string
	Cards(ctx context.Context, q yard.CardsQuery) ([]yard.Card, error)
	GetBead(ctx context.Context, id string) (*yard.Bead, error)
	GetCard(ctx context.Context, id string) (*yard.Card, error)
	ActCard(ctx context.Context, req yard.CardAction) (*yard.CardActionResult, error)
}

// Bot is the Telegram the cards are drawn in; *tg.Client is one.
type Bot interface {
	SendMessage(ctx context.Context, p tg.SendMessageParams) (*tg.Message, error)
	EditMessageText(ctx context.Context, p tg.EditMessageTextParams) (*tg.Edited, error)
	EditMessageReplyMarkup(ctx context.Context, p tg.EditMessageReplyMarkupParams) (*tg.Edited, error)
	AnswerCallbackQuery(ctx context.Context, p tg.AnswerCallbackQueryParams) error
	SendDocument(ctx context.Context, p tg.SendMediaParams) (*tg.Message, error)
}

// DefaultConfirmFor is how long a weighty action's second step stays open.
const DefaultConfirmFor = 60 * time.Second

// Options configure a Service.
type Options struct {
	// ChatID is the paired private chat and UserID the paired operator:
	// the only chat and sender a tap or reply is taken from.
	ChatID int64
	UserID int64
	// Lang is the catalog language (en, ru); TZ the timezone name used for
	// local ReturnAt formatting.
	Lang string
	TZ   string
	// Push sends each card opened after it was armed to PushThread (0 for
	// the chat's General), of the PushKinds config words (decision, run,
	// move; none for decision and run). It is cards_push, beside cards = true.
	Push         bool
	PushThread   int64
	PushKinds    []string
	Filter       config.CardFilter
	ConfirmFor   time.Duration
	RetryBackoff time.Duration // base delay for bounded reconcile retries; zero uses 1 s
	// SystemPrefix leads the bridge's plain notices ([telegram]
	// system_prefix).
	SystemPrefix string
	Now          func() time.Time
	Log          *slog.Logger
}

// Service draws cards and takes taps and replies on them. Its methods are
// safe for concurrent use; card work is serialised.
type Service struct {
	yard Yard
	bot  Bot
	st   *store.Store
	opts Options
	cat  *i18n.Catalog
	loc  *time.Location

	// mu serialises every read-draw-write on card messages and guards
	// pending.
	mu sync.Mutex
	// pending holds the armed second steps by card message, in memory
	// only: a restart cancels them all.
	pending map[int64]*pending
	// armedAt is when Push was armed, zero while it is off.
	armedAt time.Time
}

// pending is a weighty action waiting for its second step.
type pending struct {
	act   yard.CardAction
	guard string
	token string // the Confirm button's
	ask   uint64
	until time.Time
}

// New is a Service over the yard, Telegram and the bridge's store.
func New(y Yard, b Bot, st *store.Store, opts Options) (*Service, error) {
	if y == nil || b == nil || st == nil {
		return nil, errors.New("cards: yard, bot and store are required")
	}
	if opts.ChatID == 0 || opts.UserID == 0 {
		return nil, errors.New("cards: the paired chat and user are required")
	}
	cat, err := i18n.For(opts.Lang)
	if err != nil {
		return nil, fmt.Errorf("cards: %w", err)
	}
	if opts.ConfirmFor <= 0 {
		opts.ConfirmFor = DefaultConfirmFor
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Log == nil {
		opts.Log = slog.New(slog.DiscardHandler)
	}
	loc := time.UTC
	if opts.TZ != "" {
		if l, err := time.LoadLocation(opts.TZ); err == nil {
			loc = l
		}
	}
	return &Service{yard: y, bot: b, st: st, opts: opts, cat: cat, loc: loc, pending: map[int64]*pending{}}, nil
}

// ---- card state ---------------------------------------------------------

// Card states beyond yard.CardOpen, as the yard writes them.
const (
	stateAside    = "put aside"
	stateAnswered = "answered"
	stateDeclined = "declined"
	stateTaken    = "taken back"
)

// live reports whether a card still waits on a person: its message keeps
// its buttons.
func live(c *yard.Card) bool { return c.State == yard.CardOpen || c.State == stateAside }

// canReviseDefault keeps the yard's offered picks available on a recent default.
func (s *Service) canReviseDefault(c *yard.Card) bool {
	if c.State != stateAnswered || c.Kind != yard.CardKindAsk {
		return false
	}
	now := s.opts.Now()
	recent := yard.RecentDefault(c.ByDefault, c.AnsweredAt, now)
	if !recent && c.Decision != nil {
		recent = yard.RecentDefault(c.Decision.ByDefault, c.Decision.AnsweredAt, now)
	}
	if !recent {
		return false
	}
	for _, a := range s.actions(c) {
		if a.Action == "pick" && len(a.Options) > 0 {
			return true
		}
	}
	return false
}

// guardOf is what a card's guarded write names, with its state: a message
// drawn at another guard shows a card that moved.
func guardOf(c *yard.Card) string {
	g := c.State + "/t" + strconv.Itoa(c.Turn)
	if c.Held != nil {
		g += "/h" + strconv.Itoa(*c.Held)
	}
	if c.Revision != "" {
		g += "/r" + c.Revision
	}
	return g
}

// actionTakes is what each action's write takes beside the card's id, as
// yardr's ActCard reads it (store.cardActionSpecs). An action missing here
// comes from a newer yard and is not offered in Telegram.
var actionTakes = map[string]string{
	"pick":            "turn held option weighed",
	"words":           "turn words weighed",
	"approve":         "turn values weighed",
	"give_secret":     "turn values weighed",
	"defer":           "turn",
	"decline":         "turn held words",
	"take_back":       "turn words",
	"move":            "revision outcome to note",
	"approve_preview": "revision",
	"refuse_preview":  "revision",
}

func takes(action, field string) bool {
	return strings.Contains(" "+actionTakes[action]+" ", " "+field+" ")
}

// isShellCard reports whether c is a yard shell-command run ask.
func isShellCard(c *yard.Card) bool {
	return c != nil && c.Kind == "run" && c.Run != nil && len(c.Run.General) == 2 && strings.HasPrefix(c.Run.Command, "cd ")
}

// executableFor reports whether an action can be taken in Telegram: the yard
// knows it, the card is not local-only, an oversized shell card withholds
// approve, and it takes no typed or hidden value (a secret, an account, a host).
func (s *Service) executableFor(c *yard.Card, a yard.CardActionSpec, shellFits bool) bool {
	if c.State == stateAnswered && a.Action != "pick" {
		return false
	}
	if c.Transport == yard.TransportLocalOnly {
		return false
	}
	if a.Action == "approve" && isShellCard(c) && !shellFits {
		return false
	}
	if _, ok := actionTakes[a.Action]; !ok {
		return false
	}
	for _, f := range a.Fields {
		if f.Concealed || !f.Optional {
			return false
		}
	}
	return true
}

// actionsFor are the card's actions Telegram can take, in the yard's order.
func (s *Service) actionsFor(c *yard.Card, shellFits bool) []yard.CardActionSpec {
	var out []yard.CardActionSpec
	for _, a := range c.Actions {
		if s.executableFor(c, a, shellFits) {
			out = append(out, a)
		}
	}
	return out
}

// actions are the card's actions Telegram can take, in the yard's order.
func (s *Service) actions(c *yard.Card) []yard.CardActionSpec {
	return s.actionsFor(c, s.shellCommandFits(c))
}

// findAction is the card's executable action named, and whether choice is
// one of its options or moves (0 for an action that has neither).
func (s *Service) findAction(c *yard.Card, name string, choice int) (yard.CardActionSpec, bool) {
	for _, a := range s.actions(c) {
		if a.Action != name {
			continue
		}
		switch {
		case len(a.Options) > 0:
			for _, o := range a.Options {
				if o.Number == choice {
					return a, true
				}
			}
			return a, false
		case len(a.Moves) > 0:
			return a, choice >= 1 && choice <= len(a.Moves)
		}
		return a, choice == 0
	}
	return yard.CardActionSpec{}, false
}

// needsWords reports whether the action at choice cannot go without words.
func needsWords(a yard.CardActionSpec, choice int) bool {
	if a.RequiresWords {
		return true
	}
	return len(a.Moves) > 0 && choice >= 1 && choice <= len(a.Moves) && a.Moves[choice-1].NoteRequired
}

// needsConfirm reports whether the action takes a second step: the yard
// says it takes weighed, or the card is weighty or strong.
func needsConfirm(c *yard.Card, a yard.CardActionSpec) bool {
	return a.RequiresWeighed || c.Weighty || c.Strong
}

// cardAction is the write of action a at choice with words on card c, at
// the guard c was read at. Weighed is never set here.
func cardAction(c *yard.Card, a yard.CardActionSpec, choice int, words string) yard.CardAction {
	act := yard.CardAction{ID: c.ID, Action: a.Action}
	if takes(a.Action, "turn") {
		turn := c.Turn
		act.Turn = &turn
	}
	if takes(a.Action, "held") && c.Held != nil {
		held := *c.Held
		act.Held = &held
	}
	if takes(a.Action, "revision") {
		act.Revision = c.Revision
	}
	if takes(a.Action, "option") && len(a.Options) > 0 {
		act.Option = choice
	}
	if len(a.Moves) > 0 && choice >= 1 && choice <= len(a.Moves) {
		m := a.Moves[choice-1]
		if m.Outcome != "" {
			act.Outcome = m.Outcome
		} else {
			act.To = m.To
		}
	}
	if words != "" {
		if takes(a.Action, "words") {
			act.Words = words
		} else if takes(a.Action, "note") {
			act.Note = words
		}
	}
	return act
}

// ---- conversations and tokens -------------------------------------------

// parseConversation reads a conversation id back; ok is false for any id
// not in that form.
func parseConversation(id string) (chat, thread int64, ok bool) {
	head, rest, topic := strings.Cut(id, ":topic:")
	chat, err := strconv.ParseInt(head, 10, 64)
	if err != nil || chat == 0 {
		return 0, 0, false
	}
	if topic {
		if thread, err = strconv.ParseInt(rest, 10, 64); err != nil || thread <= 0 {
			return 0, 0, false
		}
	}
	return chat, thread, true
}

// callbackPrefix marks the bridge's card buttons; the rest of the data is
// the token alone.
const callbackPrefix = "cb1:"

// newToken is 128 random bits, URL-safe: 22 bytes.
func newToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("cards: no randomness: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// IsCallback reports whether callback data is a card button's, so the
// caller hands it to HandleCallback.
func IsCallback(data string) bool { return strings.HasPrefix(data, callbackPrefix) }

// AskCardID is the id of a bead's ask card, as the legacy /v1/run-ask and
// /v1/ask-card name it by bead and ask.
func AskCardID(bead string, ask uint64) string {
	return "ask:" + bead + ":" + strconv.FormatUint(ask, 10)
}
