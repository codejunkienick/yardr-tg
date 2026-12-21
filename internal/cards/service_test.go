package cards

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/store"
	"yardr-tg/internal/testutil"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

func TestReconcileDrawsWhatWasDecidedElsewhere(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.SystemPrefix = "<Bridge>" })
	h.y.put(askCard())
	h.y.put(routineRunCard())
	h.y.put(moveCard())
	ask, run, move := h.publish("ask:yt-1:3"), h.publish("ask:yt-9:2"), h.publish("move:yt-8")
	edits := len(h.tgf.Called("editMessageText"))
	if err := h.s.Reconcile(h.ctx()); err != nil {
		t.Fatal(err)
	}
	if n := len(h.tgf.Called("editMessageText")); n != edits {
		t.Fatalf("an unmoved card was redrawn: %d edits", n-edits)
	}
	// Footplate answered the ask, the CLI declined the run and the move
	// card's bead moved on.
	h.y.edit("ask:yt-1:3", func(c *yard.Card) {
		c.State, c.Turn, c.Actions = "answered", 3, nil
		c.Decision = &yard.CardDecision{Option: 1, OptionLabel: "SQLite", By: "operator"}
	})
	h.y.edit("ask:yt-9:2", func(c *yard.Card) {
		c.State, c.Turn, c.Actions = "declined", 2, nil
		c.Decision = &yard.CardDecision{Words: "not today", By: "operator"}
	})
	h.y.remove("move:yt-8")
	h.tgf.Down.Store(true) // an edit that may not have got through keeps a gone card's row open
	h.s.Reconcile(h.ctx())
	h.tgf.Down.Store(false)
	if r := h.row(move); r.State != store.CardOpen {
		t.Fatalf("gone card closed on a 502: %+v", r)
	}
	if err := h.s.Reconcile(h.ctx()); err != nil {
		t.Fatal(err)
	}
	for msg, want := range map[int64][]string{
		ask:  {"✓ Answered", "Chosen: 1. SQLite", "By operator"},
		run:  {"✕ Declined", "Reason: not today"},
		move: {"&lt;Bridge&gt; This card is no longer in the yard."},
	} {
		m := h.tgf.Message(msg)
		for _, w := range want {
			if !strings.Contains(m.Text, w) {
				t.Errorf("message %d lacks %q:\n%s", msg, w, m.Text)
			}
		}
		if bs, _ := h.st.CardButtons(h.ctx(), msg); len(m.Keyboard) != 0 || len(bs) != 0 || h.row(msg).State != store.CardClosed {
			t.Errorf("message %d keeps buttons %q or %d tokens, row %+v", msg, testutil.Labels(m.Keyboard), len(bs), h.row(msg))
		}
	}
	// A turn that moved on an open card redraws it once.
	h.y.put(stageAskCard())
	stage := h.publish("ask:yt-2:1")
	h.y.edit("ask:yt-2:1", func(c *yard.Card) { c.Turn, c.Title = 2, "Ship it now?" })
	h.s.Reconcile(h.ctx())
	if m := h.tgf.Message(stage); !strings.Contains(m.Text, "Ship it now?") || h.row(stage).Guard != "open/t2" {
		t.Fatalf("moved card: %s", m.Text)
	}
	edits = len(h.tgf.Called("editMessageText"))
	h.s.Reconcile(h.ctx())
	if n := len(h.tgf.Called("editMessageText")); n != edits {
		t.Fatalf("redrawn again: %d", n-edits)
	}
}

func TestPushSendsCardsOpenedSinceArmedOnce(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.Push, o.PushThread, o.PushKinds = true, 9, []string{"decision"} })
	old := askCard()
	old.Since = t0.Add(-time.Hour)
	h.y.put(old)
	armed, err := h.s.arm(h.ctx())
	if err != nil || !armed.Equal(t0) {
		t.Fatalf("armed %v %v", armed, err)
	}
	h.s.armedAt = armed
	fresh := stageAskCard()
	h.y.put(fresh)
	h.y.put(routineRunCard()) // a run: not among the kinds pushed
	for range 2 {
		if err := h.s.Reconcile(h.ctx()); err != nil {
			t.Fatal(err)
		}
	}
	sent := h.tgf.Called("sendMessage")
	if len(sent) != 1 || sent[0].Params.MessageThreadID != 9 || !strings.Contains(sent[0].Params.Text, "Ship it?") {
		t.Fatalf("pushed %+v", sent)
	}
	if r := h.row(h.tgf.Last().ID); r.ConversationID != "42:topic:9" || r.CardID != fresh.ID {
		t.Fatalf("row %+v", r)
	}
	// Decided and pushed again? Never: a card shown once is not pushed.
	h.y.edit(fresh.ID, func(c *yard.Card) { c.State, c.Actions = "answered", nil })
	h.s.Reconcile(h.ctx())
	h.y.edit(fresh.ID, func(c *yard.Card) { c.State = "open" })
	h.s.Reconcile(h.ctx())
	if n := len(h.tgf.Called("sendMessage")); n != 1 {
		t.Fatalf("%d sends", n)
	}

	// Turned off, then on again: what opened meanwhile is not pushed.
	h.s.opts.Push = false
	if a, err := h.s.arm(h.ctx()); err != nil || !a.IsZero() {
		t.Fatalf("disarm %v %v", a, err)
	}
	h.advance(time.Minute)
	meanwhile := identityCard()
	meanwhile.Since = t0.Add(90 * time.Second)
	h.y.put(meanwhile)
	h.advance(time.Minute)
	h.s.opts.Push = true
	if h.s.armedAt, err = h.s.arm(h.ctx()); err != nil || !h.s.armedAt.Equal(t0.Add(2*time.Minute)) {
		t.Fatalf("rearmed %v %v", h.s.armedAt, err)
	}
	h.s.Reconcile(h.ctx())
	if n := len(h.tgf.Called("sendMessage")); n != 1 {
		t.Fatalf("pushed what opened while off: %d sends", n)
	}
}

// Move cards are strictly opt-in: the default push sends decision and run
// cards only; with PushKinds ["move"], the move goes and the ask stays.
func TestPushSkipsMoveByDefault(t *testing.T) {
	for _, tc := range []struct {
		kinds []string
		want  []string
	}{{nil, []string{"Which database?", "Nudge the builder"}}, {[]string{"move"}, []string{"Fix it"}}} {
		h := newHarness(t, func(o *Options) { o.Push, o.PushKinds = true, tc.kinds })
		h.s.armedAt = t0
		h.y.put(askCard())
		h.y.put(routineRunCard())
		h.y.put(moveCard())
		if err := h.s.Reconcile(h.ctx()); err != nil {
			t.Fatal(err)
		}
		sent := h.tgf.Called("sendMessage")
		if len(sent) != len(tc.want) {
			t.Fatalf("%v pushed %d cards", tc.kinds, len(sent))
		}
		for i, w := range tc.want {
			if !strings.Contains(sent[i].Params.Text, w) {
				t.Fatalf("%v push %d lacks %q", tc.kinds, i, w)
			}
		}
	}
}

func TestPushNeverResendsAnUnconfirmedCard(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.Push = true })
	h.s.armedAt = t0
	h.y.put(askCard())
	// The send's answer is lost: it may have reached Telegram.
	ask := askCard()
	key := "cards:push:" + opening(&ask)
	if _, _, err := h.st.ReserveDelivery(h.ctx(), key, "card:ask:yt-1:3@42", t0); err != nil {
		t.Fatal(err)
	}
	h.st.FinishDelivery(h.ctx(), key, store.DeliveryAmbiguous, "", t0)
	if err := h.s.Reconcile(h.ctx()); err != nil {
		t.Fatal(err)
	}
	if n := len(h.tgf.Called("sendMessage")); n != 0 {
		t.Fatalf("%d sends", n)
	}
	// A send Telegram refused outright is tried again on the next pass;
	// one that may have got through (a 502) is not.
	h.y.put(stageAskCard())
	h.tgf.Refuse.Store(true)
	if err := h.s.Reconcile(h.ctx()); err == nil {
		t.Fatal("a failed push reported nothing")
	}
	h.tgf.Refuse.Store(false)
	if err := h.s.Reconcile(h.ctx()); err != nil {
		t.Fatal(err)
	}
	if sent := h.tgf.Called("sendMessage"); len(sent) != 1 || !strings.Contains(sent[0].Params.Text, "Ship it?") {
		t.Fatalf("sent %+v", sent)
	}
	h.y.put(identityCard())
	h.tgf.Down.Store(true)
	h.s.Reconcile(h.ctx())
	h.tgf.Down.Store(false)
	h.s.Reconcile(h.ctx())
	if n := len(h.tgf.Called("sendMessage")); n != 1 {
		t.Fatalf("a maybe-sent push was sent again: %d", n)
	}
	identity := identityCard()
	if d, _, _ := h.st.Delivery(h.ctx(), "cards:push:"+opening(&identity)); d.Status != store.DeliveryAmbiguous {
		t.Fatalf("delivery %+v", d)
	}
}

// A move card comes back under its id each time its bead parks again: the
// new opening is shown again, by /decide and by the push alike.
func TestReopenedCardIsShownAgain(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.Push, o.PushKinds = true, []string{"move"} })
	h.s.armedAt = t0
	h.y.put(moveCard())
	if err := h.s.Reconcile(h.ctx()); err != nil {
		t.Fatal(err)
	}
	pushed := h.tgf.Last()
	if err := h.s.HandleDecide(h.ctx(), operatorMessage(3)); err != nil {
		t.Fatal(err)
	}
	list := h.tgf.Last()
	h.wantTap(list.ID, "1. Fix it", "Card sent")
	opened := h.tgf.Last()
	// decide -> plan: the bead moves on and its card goes.
	h.y.remove("move:yt-8")
	if err := h.s.Reconcile(h.ctx()); err != nil {
		t.Fatal(err)
	}
	for _, msg := range []int64{pushed.ID, opened.ID} {
		if r := h.row(msg); r.State != store.CardClosed {
			t.Fatalf("message %d row %+v", msg, r)
		}
	}
	// plan -> decide: the same id opens again, later.
	h.advance(time.Hour)
	back := moveCard()
	back.Since, back.Revision = t0.Add(time.Hour), "r9"
	h.y.put(back)
	sends := len(h.tgf.Called("sendMessage"))
	if err := h.s.Reconcile(h.ctx()); err != nil {
		t.Fatal(err)
	}
	if n := len(h.tgf.Called("sendMessage")); n != sends+1 {
		t.Fatalf("reopened card pushed %d times", n-sends)
	}
	if again := h.tgf.Last(); again.ID == pushed.ID || h.row(again.ID).State != store.CardOpen || len(again.Keyboard) == 0 {
		t.Fatalf("pushed again %+v", again)
	}
	h.tap(list.ID, "Refresh")
	h.wantTap(list.ID, "1. Fix it", "Card sent")
	fresh := h.tgf.Last()
	if fresh.ID == opened.ID || fresh.Thread != 3 || h.row(fresh.ID).State != store.CardOpen {
		t.Fatalf("opened again %+v", fresh)
	}
	// Ordinary publish and reconcile still deduplicate the reopened card.
	if again, err := h.s.Publish(h.ctx(), PublishRequest{CardID: back.ID, ThreadID: 3}); err != nil || !again.Already || again.MessageID != fresh.ID {
		t.Fatalf("publish reopened %+v %v", again, err)
	}
	sends = len(h.tgf.Called("sendMessage"))
	h.s.Reconcile(h.ctx())
	if n := len(h.tgf.Called("sendMessage")); n != sends {
		t.Fatalf("pushed twice: %d", n-sends)
	}
}

func TestPublishOncePerConversationAndClose(t *testing.T) {
	h := newHarness(t)
	h.y.put(askCard())
	first, err := h.s.Publish(h.ctx(), PublishRequest{CardID: AskCardID("yt-1", 3)})
	if err != nil || first.Already {
		t.Fatalf("%+v %v", first, err)
	}
	again, err := h.s.Publish(h.ctx(), PublishRequest{CardID: "ask:yt-1:3"})
	if err != nil || !again.Already || again.MessageID != first.MessageID {
		t.Fatalf("again %+v %v", again, err)
	}
	topic, err := h.s.Publish(h.ctx(), PublishRequest{CardID: "ask:yt-1:3", ThreadID: 5, Silent: true, Key: "caller-1"})
	if err != nil || topic.Already {
		t.Fatalf("topic %+v %v", topic, err)
	}
	if again, _ := h.s.Publish(h.ctx(), PublishRequest{CardID: "ask:yt-1:3", ThreadID: 5, Key: "caller-1"}); again.MessageID != topic.MessageID {
		t.Fatalf("keyed again %+v", again)
	}
	if _, err := h.s.Publish(h.ctx(), PublishRequest{CardID: "ask:nope:1"}); !errors.Is(err, ErrNoCard) {
		t.Fatalf("missing: %v", err)
	}
	if err := h.s.Close(h.ctx(), "ask:yt-1:3"); !errors.Is(err, ErrStillOpen) {
		t.Fatalf("close open: %v", err)
	}
	h.y.edit("ask:yt-1:3", func(c *yard.Card) { c.State, c.Turn, c.Actions = "taken back", 3, nil })
	if _, err := h.s.Publish(h.ctx(), PublishRequest{CardID: "ask:yt-1:3", ThreadID: 6}); !errors.Is(err, ErrNotOpen) {
		t.Fatalf("decided: %v", err)
	}
	if err := h.s.CloseMessage(h.ctx(), topic.MessageID); err != nil {
		t.Fatal(err)
	}
	for _, msg := range []int64{first.MessageID, topic.MessageID} {
		if m := h.tgf.Message(msg); len(m.Keyboard) != 0 || !strings.Contains(m.Text, "✕ Taken back") {
			t.Fatalf("message %d: %s", msg, m.Text)
		}
	}
	if err := h.s.CloseMessage(h.ctx(), 999); !errors.Is(err, ErrNoCard) {
		t.Fatalf("unknown message: %v", err)
	}
}

func TestResurface(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.PushThread = 7; o.Filter = config.CardFilter{CardsDepots: []string{"yard"}} })
	c := askCard()
	c.Topic = "yard"
	h.y.put(c)
	first, err := h.s.Resurface(h.ctx(), c.ID)
	if err != nil || first.Already || h.tgf.Message(first.MessageID).Thread != 7 {
		t.Fatalf("first resurface: %+v %v", first, err)
	}
	second, err := h.s.Resurface(h.ctx(), c.ID)
	if err != nil || second.Already || second.MessageID == first.MessageID {
		t.Fatalf("second resurface: %+v %v", second, err)
	}
	other := moveCard()
	other.Topic, other.Depot = "other", "other"
	h.y.put(other)
	if _, err := h.s.Resurface(h.ctx(), other.ID); !errors.Is(err, ErrNoCard) {
		t.Fatalf("filtered resurface: %v", err)
	}
	otherUser := askCard()
	otherUser.ID, otherUser.Topic, otherUser.To = "ask:yt-1:4", "yard", "alice"
	h.y.put(otherUser)
	if _, err := h.s.Resurface(h.ctx(), otherUser.ID); !errors.Is(err, ErrNoCard) {
		t.Fatalf("other recipient resurface: %v", err)
	}
	aside := askCard()
	aside.ID, aside.Topic, aside.State = "ask:yt-1:5", "yard", stateAside
	h.y.put(aside)
	if _, err := h.s.Resurface(h.ctx(), aside.ID); !errors.Is(err, ErrNotOpen) {
		t.Fatalf("put-aside resurface: %v", err)
	}
	at := h.clock().Add(-time.Hour)
	recent := askCard()
	recent.ID, recent.Topic, recent.State = "ask:yt-1:6", "yard", stateAnswered
	recent.Decision = &yard.CardDecision{Option: 1, ByDefault: true, AnsweredAt: &at}
	h.y.put(recent)
	h.y.Result("GetBead", yard.Bead{ID: recent.Bead, Status: "open"})
	pub, err := h.s.Resurface(h.ctx(), recent.ID)
	if err != nil {
		t.Fatal(err)
	}
	h.tap(pub.MessageID, "2. ")
	if acts := h.y.acts(); len(acts) != 1 || acts[0].Action != "pick" || acts[0].Option != 2 || acts[0].Turn == nil || *acts[0].Turn != recent.Turn {
		t.Fatalf("change actions=%+v", acts)
	}
	if msg := h.tgf.Message(pub.MessageID); len(msg.Keyboard) != 0 {
		t.Fatal("changed card kept its buttons")
	}
}

func TestCardOwnershipFilters(t *testing.T) {
	byDepot, byAsker, both, neither := moveCard(), stageAskCard(), askCard(), routineRunCard()
	byDepot.Topic, byDepot.Depot = "", "render" // the yard's move card shape
	byAsker.Topic, byAsker.Asker = "example", "secretary"
	both.Topic, both.Asker = "render", "secretary"
	names, askers := []string{"render"}, []string{"secretary"}
	for _, tc := range []struct {
		name   string
		filter config.CardFilter
		want   []yard.Card
	}{
		{"all", config.CardFilter{}, []yard.Card{byDepot, byAsker, both, neither}},
		{"include", config.CardFilter{CardsDepots: names, CardsAskers: askers}, []yard.Card{byDepot, byAsker, both}},
		{"exclude", config.CardFilter{CardsExcludeDepots: names, CardsExcludeAskers: askers}, []yard.Card{neither}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, func(o *Options) {
				o.Push, o.Filter, o.PushKinds = true, tc.filter, []string{"decision", "run", "move"}
			})
			for _, c := range []yard.Card{byDepot, byAsker, both, neither} {
				h.y.put(c)
			}
			var err error
			h.s.armedAt, err = h.s.arm(h.ctx())
			if err != nil {
				t.Fatal(err)
			}
			if err := h.s.Reconcile(h.ctx()); err != nil {
				t.Fatal(err)
			}
			pushes := h.tgf.Called("sendMessage")
			if len(pushes) != len(tc.want) {
				t.Errorf("pushed %d cards, want %d", len(pushes), len(tc.want))
			}
			if err := h.s.HandleDecide(h.ctx(), operatorMessage(3)); err != nil {
				t.Fatal(err)
			}
			list := h.tgf.Last()
			if got := len(list.Keyboard); got != len(tc.want)+1 {
				t.Errorf("/decide has %d button rows, want %d", got, len(tc.want)+1)
			}
			for i, c := range tc.want {
				if i < len(pushes) && !strings.Contains(fmt.Sprint(pushes[i].Body["text"]), c.Title) {
					t.Errorf("push %d should show %q", i, c.Title)
				}
				if !strings.Contains(list.Text, c.Title) {
					t.Errorf("/decide omitted %q", c.Title)
				}
			}
			if tc.name == "include" {
				h.y.edit(byAsker.ID, func(c *yard.Card) { c.Asker = "yardmaster" })
				if h.tap(list.ID, "2. "+byAsker.Title) == "Card sent" || len(h.tgf.Called("sendMessage")) != len(pushes)+1 {
					t.Error("a stale list button sent a card outside the filter")
				}
			}
		})
	}
}

func TestDecidePagesAndOpensCards(t *testing.T) {
	h := newHarness(t)
	for i := 1; i <= 8; i++ {
		c := askCard()
		c.ID, c.Bead, c.Title = fmt.Sprintf("ask:yt-%d:1", i), fmt.Sprintf("yt-%d", i), fmt.Sprintf("Question %d", i)
		h.y.put(c)
	}
	if err := h.s.HandleDecide(h.ctx(), callbackQuery(strange, opChat, 1, "").Message); !errors.Is(err, ErrNotOperator) {
		t.Fatalf("stranger: %v", err)
	}
	cmd := operatorMessage(3)
	cmd.From = nil
	if err := h.s.HandleDecide(h.ctx(), cmd); !errors.Is(err, ErrNotOperator) {
		t.Fatalf("no sender: %v", err)
	}
	if err := h.s.HandleDecide(h.ctx(), operatorMessage(3)); err != nil {
		t.Fatal(err)
	}
	list := h.tgf.Last()
	if list.Thread != 3 || !strings.Contains(list.Text, "8 questions need your answer · page 1/2") ||
		!strings.Contains(list.Text, "6. Decision: Question 6 · yt-6") || strings.Contains(list.Text, "Question 7") {
		t.Fatalf("page 1:\n%s", list.Text)
	}
	if got := testutil.Labels(list.Keyboard); got[6] != "↻ Refresh" || got[7] != "Next ›" || len(got) != 8 {
		t.Fatalf("page 1 buttons %q", got)
	}
	h.wantTap(list.ID, "Next", "")
	page := h.tgf.Message(list.ID)
	if !strings.Contains(page.Text, "page 2/2") || !strings.Contains(page.Text, "2. Decision: Question 8") {
		t.Fatalf("page 2:\n%s", page.Text)
	}
	if got := testutil.Labels(page.Keyboard); strings.Join(got, "|") != "1. Question 7|2. Question 8|‹ Prev|↻ Refresh" {
		t.Fatalf("page 2 buttons %q", got)
	}
	h.wantTap(list.ID, "2. Question 8", "Card sent")
	card := h.tgf.Last()
	if card.Thread != 3 || !strings.Contains(card.Text, "Question 8") || h.row(card.ID).CardID != "ask:yt-8:1" {
		t.Fatalf("card %+v", card)
	}
	// Answer it from the opened card; the list reads the yard again.
	h.tap(card.ID, "1. SQLite")
	h.tap(list.ID, "Refresh")
	if page := h.tgf.Message(list.ID); !strings.Contains(page.Text, "7 questions") || strings.Contains(page.Text, "Question 8") {
		t.Fatalf("after answer:\n%s", page.Text)
	}
	// Past the end shows the last page; none open says so.
	for i := 1; i <= 7; i++ {
		h.y.edit(fmt.Sprintf("ask:yt-%d:1", i), func(c *yard.Card) { c.State = "answered" })
	}
	h.tap(list.ID, "Refresh")
	if page := h.tgf.Message(list.ID); page.Text != "You're all caught up." {
		t.Fatalf("empty:\n%s", page.Text)
	}
}

func TestDecideResurfacesOpenCard(t *testing.T) {
	for _, oldMessage := range []string{"present", "no keyboard", "deleted"} {
		t.Run(oldMessage, func(t *testing.T) {
			h := newHarness(t)
			c := runCard()
			h.y.put(c)
			req := PublishRequest{CardID: c.ID, ThreadID: 3, Key: "caller-1"}
			old, err := h.s.Publish(h.ctx(), req)
			if err != nil {
				t.Fatal(err)
			}
			other := h.publish(c.ID)
			h.tap(old.MessageID, "Approve")
			confirm := h.button(old.MessageID, "Confirm")
			switch oldMessage {
			case "no keyboard":
				if _, err := h.s.bot.EditMessageReplyMarkup(h.ctx(), tg.EditMessageReplyMarkupParams{ChatID: opChat, MessageID: old.MessageID}); err != nil {
					t.Fatal(err)
				}
			case "deleted":
				h.tgf.Forget(old.MessageID)
			}
			if err := h.s.HandleDecide(h.ctx(), operatorMessage(3)); err != nil {
				t.Fatal(err)
			}
			list := h.tgf.Last()
			h.y.edit(c.ID, func(c *yard.Card) { c.Turn, c.Title = 5, "Run the updated depot test" })
			if got := h.tap(list.ID, c.Title); got != "Card sent" {
				t.Fatalf("resurface %q", got)
			}
			fresh := h.tgf.Last()
			if fresh.ID <= list.ID || fresh.Thread != 3 || !strings.Contains(fresh.Text, "Run the updated depot test") {
				t.Fatal("updated card was not sent to the list's thread")
			}
			if row := h.row(fresh.ID); row.State != store.CardOpen || row.Guard != "open/t5" {
				t.Fatalf("fresh binding %+v", row)
			}
			if m, ok := h.tgf.Find(old.MessageID); ok && len(m.Keyboard) != 0 {
				t.Fatal("retired message kept its keyboard")
			}
			if h.row(old.MessageID).State != store.CardClosed || h.s.pending[old.MessageID] != nil || h.row(other).State != store.CardOpen {
				t.Fatal("replacement did not retire only the old binding in this thread")
			}
			if got := h.tapAs(opUser, opChat, old.MessageID, confirm); got != h.s.cat.T("run.hook.button_changed", nil) {
				t.Fatalf("retired confirmation %q", got)
			}
			again, err := h.s.Publish(h.ctx(), req)
			if err != nil || !again.Already || again.MessageID != fresh.ID || h.tgf.Last().ID != fresh.ID {
				t.Fatalf("publish retry %+v %v", again, err)
			}
			h.tap(fresh.ID, "Approve")
			h.tap(fresh.ID, "Confirm")
			if acts := h.y.acts(); len(acts) != 1 || acts[0].Turn == nil || *acts[0].Turn != 5 {
				t.Fatal("only the fresh confirmation should act on the current turn")
			}
		})
	}
}

func operatorMessage(thread int64) *tg.Message {
	return &tg.Message{MessageID: 1, MessageThreadID: thread, From: &tg.User{ID: opUser}, Chat: tg.Chat{ID: opChat, Type: "private"}, Text: "/decide"}
}

func TestFilteredRunSharesCardsLock(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.Filter.CardsDepots = []string{"render"} })
	stream, err := h.y.Client(t, "operator").NewStream(yard.StreamOptions{Cursor: h.st})
	if err != nil {
		t.Fatal(err)
	}
	home, locks := t.TempDir(), t.TempDir()
	peer, err := yard.LockFilteredCards(locks, home)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	ctx, cancel := context.WithCancel(h.ctx())
	done := make(chan error, 1)
	go func() { done <- h.s.Run(ctx, stream, locks, home) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("filtered run: %v", err)
		}
	}()
	testutil.Wait(t, "filtered service reconciles under a shared lock", func() bool { return len(h.y.Called("Cards")) > 0 })
	if lock, err := yard.LockCards(locks, home); !errors.Is(err, yard.ErrLocked) {
		if lock != nil {
			lock.Close()
		}
		t.Fatalf("unfiltered owner was not refused: %v", err)
	}
}

func TestRunFollowsTheStreamUnderTheCardsLock(t *testing.T) {
	for _, mode := range []string{"quiet", "stream kick"} {
		t.Run(mode, func(t *testing.T) { runCardsUnderLock(t, mode == "stream kick") })
	}
}

func runCardsUnderLock(t *testing.T, kick bool) {
	h := newHarness(t, func(o *Options) { o.Push, o.RetryBackoff = true, 10*time.Millisecond })
	var limited atomic.Pointer[time.Time]
	h.tgf.Reply = func(w http.ResponseWriter, c testutil.Call) bool {
		now := time.Now()
		if c.Method == "sendMessage" && limited.CompareAndSwap(nil, &now) {
			testutil.JSON(w, 429, map[string]any{"ok": false, "error_code": 429, "parameters": map[string]any{"retry_after": 1}})
			return true
		}
		return false
	}
	stream, err := h.y.Client(t, "operator").NewStream(yard.StreamOptions{Cursor: h.st, MinBackoff: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = h.st.AdvanceCursor(h.ctx(), store.CursorYardEventSeq, 1, t0)
	home, locks := t.TempDir(), t.TempDir()
	ctx, cancel := context.WithCancel(h.ctx())
	done := make(chan error, 2)
	go func() { done <- stream.Run(ctx) }()
	go func() { done <- h.s.Run(ctx, stream, locks, home) }()
	defer func() {
		cancel()
		for range 2 {
			if err := <-done; err != nil {
				t.Errorf("run: %v", err)
			}
		}
	}()
	// Lock is held; a 429 respects RetryAfter while an ambiguous send never retries.
	testutil.Wait(t, "first reconcile", func() bool { return len(h.y.Called("Cards")) >= 1 })
	if l, err := yard.LockCards(locks, home); !errors.Is(err, yard.ErrLocked) {
		t.Fatalf("second owner was not refused: %v %v", l, err)
	}
	c, amb := stageAskCard(), identityCard()
	c.Since, amb.Since = t0.Add(30*time.Second), t0.Add(31*time.Second)
	h.y.put(c)
	h.y.Events <- `{"seq":2,"kind":"ask","actor":"yardmaster","at":"2026-12-02T12:00:30Z","bead":"yt-2"}`
	testutil.Wait(t, "rate limit", func() bool { return limited.Load() != nil })
	if kick {
		h.y.Events <- `{"seq":3,"kind":"ask","actor":"yardmaster","at":"2026-12-02T12:00:30Z","bead":"yt-2"}`
	}
	testutil.Wait(t, "pushed card after 429", func() bool {
		d, ok, _ := h.st.Delivery(h.ctx(), "cards:push:"+opening(&c))
		return ok && d.Status == store.DeliverySent
	})
	if elapsed := time.Since(*limited.Load()); elapsed < time.Second {
		t.Fatalf("retried after %v, want at least 1s", elapsed)
	}
	if !strings.Contains(h.tgf.Last().Text, "Ship it?") {
		t.Fatal("pushed the wrong card")
	}
	h.tgf.Down.Store(true)
	h.y.put(amb)
	h.y.Events <- `{"seq":4,"kind":"ask","actor":"yardmaster","at":"2026-12-02T12:00:31Z","bead":"yt-3"}`
	testutil.Wait(t, "ambiguous push recorded", func() bool {
		d, ok, _ := h.st.Delivery(h.ctx(), "cards:push:"+opening(&amb))
		return ok && d.Status == store.DeliveryAmbiguous
	})
	h.tgf.Down.Store(false)
	time.Sleep(50 * time.Millisecond)
	if n := len(h.tgf.Called("sendMessage")); n != 2 {
		t.Fatalf("ambiguous card retried: sends=%d", n)
	}
}

func TestPublishAtomicBindingReopen(t *testing.T) {
	h, stage := newHarness(t), stageAskCard()
	h.y.put(askCard())
	h.y.put(stage)
	reopen := func() {
		h.st.Close()
		st, err := store.Open(h.ctx(), h.db)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		h.st = st
		if h.s, err = New(h.y.Client(t, "operator"), h.s.bot, st, h.s.opts); err != nil {
			t.Fatal(err)
		}
	}
	testutil.ExecSQL(t, h.db, `CREATE TRIGGER fail_card_bind BEFORE INSERT ON card_buttons BEGIN SELECT RAISE(ABORT, 'bind'); END`)
	pub, err := h.s.Publish(h.ctx(), PublishRequest{CardID: "ask:yt-1:3", Key: "k-fail"})
	testutil.ExecSQL(t, h.db, `DROP TRIGGER fail_card_bind`)
	reopen()
	_, hasRow, _ := h.st.CardByMessage(h.ctx(), pub.MessageID)
	d, _, _ := h.st.Delivery(h.ctx(), "k-fail")
	again, err2 := h.s.Publish(h.ctx(), PublishRequest{CardID: "ask:yt-1:3", Key: "k-fail"})
	if !errors.Is(err, ErrUnconfirmed) || pub.MessageID == 0 || hasRow || d.Status != store.DeliveryAmbiguous ||
		!errors.Is(err2, ErrUnconfirmed) || again.Already || len(h.tgf.Called("sendMessage")) != 1 {
		t.Fatalf("failed bind: pub=%+v err=%v row=%v del=%+v again=%+v err2=%v sends=%d", pub, err, hasRow, d, again, err2, len(h.tgf.Called("sendMessage")))
	}
	okPub := h.publish("ask:yt-2:1")
	reopen()
	if d, ok, _ := h.st.Delivery(h.ctx(), "cards:"+opening(&stage)+"@42"); !ok || d.Status != store.DeliverySent || d.Receipt != fmt.Sprint(okPub) {
		t.Fatalf("reopened delivery: %+v %v", d, ok)
	}
	h.wantTap(okPub, "1. Yes", "Canonical decision recorded")
	if acts := h.y.acts(); len(acts) != 1 || acts[0].Action != "pick" || acts[0].Option != 1 || acts[0].Turn == nil || *acts[0].Turn != 1 {
		t.Fatalf("acts after reopen: %+v", acts)
	}
}
