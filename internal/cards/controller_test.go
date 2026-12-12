package cards

import (
	"strings"
	"sync"
	"testing"
	"time"

	"yardr-tg/internal/store"
	"yardr-tg/internal/testutil"
	"yardr-tg/internal/yard"
)

func TestTapPicksAndDrawsTheOutcome(t *testing.T) {
	h := newHarness(t)
	h.y.put(askCard())
	msg := h.publish("ask:yt-1:3")
	data := h.button(msg, "2. Postgres")
	if got := h.tapAs(opUser, opChat, msg, data); got != "Canonical decision recorded" {
		t.Fatalf("tap answered %q", got)
	}
	acts := h.y.acts()
	if len(acts) != 1 {
		t.Fatalf("acts %+v", acts)
	}
	a := acts[0]
	if a.ID != "ask:yt-1:3" || a.Action != "pick" || a.Option != 2 || a.Turn == nil || *a.Turn != 2 || a.Held != nil ||
		a.Weighed || a.IdempotencyKey != "tg:"+strings.TrimPrefix(data, callbackPrefix) {
		t.Fatalf("act %+v", a)
	}
	m := h.tgf.Message(msg)
	if len(m.Keyboard) != 0 || !strings.Contains(m.Text, "✓ Answered") || !strings.Contains(m.Text, "Chosen: 2. Postgres") {
		t.Fatalf("outcome not drawn: %v\n%s", testutil.Labels(m.Keyboard), m.Text)
	}
	if r := h.row(msg); r.State != store.CardClosed {
		t.Fatalf("row %+v", r)
	}
	// The old button is dead: nothing is written again.
	if got := h.tapAs(opUser, opChat, msg, data); got != "This button is out of date. Use the buttons on the current card." {
		t.Fatalf("second tap %q", got)
	}
	if len(h.y.acts()) != 1 {
		t.Fatal("second tap acted")
	}
}

func TestTapSendsEachActionsGuard(t *testing.T) {
	h := newHarness(t)
	for _, c := range []struct {
		card  func() yard.Card
		label string
		check func(a yard.CardAction) bool
	}{
		{identityCard, "1. operator", func(a yard.CardAction) bool {
			return a.Action == "pick" && a.Option == 1 && a.Held != nil && *a.Held == 2 && *a.Turn == 1
		}},
		{moveCard, "1. Done", func(a yard.CardAction) bool {
			return a.Action == "move" && a.Revision == "r5" && a.Outcome == "done" && a.Turn == nil && a.To == ""
		}},
		{previewCard, "Approve preview", func(a yard.CardAction) bool {
			return a.Action == "approve_preview" && a.Turn == nil && a.Revision == ""
		}},
		{askCard, "Later", func(a yard.CardAction) bool { return a.Action == "defer" && *a.Turn == 2 && a.Held == nil }},
	} {
		card := c.card()
		h.y.put(card)
		msg := h.publish(card.ID)
		n := len(h.y.acts())
		got := h.tap(msg, c.label)
		acts := h.y.acts()
		if len(acts) != n+1 || !c.check(acts[n]) {
			t.Fatalf("%s: answered %q, act %+v", card.Kind, got, acts[n:])
		}
	}
	// An identity pick is weighty where the yard says so: not here.
	if h.y.acts()[0].Weighed {
		t.Fatal("weighed sent unasked")
	}
}

func TestMoveThatNeedsANoteTakesAReply(t *testing.T) {
	h := newHarness(t)
	h.y.put(moveCard())
	msg := h.publish("move:yt-8")
	if got := h.tap(msg, "2. Back to plan"); got != "Reply to this card with 2 and your words." {
		t.Fatalf("tap answered %q", got)
	}
	if len(h.y.acts()) != 0 {
		t.Fatal("acted without its note")
	}
	if got := h.reply(msg, "2 needs another look"); got != "" {
		t.Fatalf("reply answered %q", got)
	}
	a := h.y.acts()[0]
	if a.Action != "move" || a.To != "plan" || a.Note != "needs another look" || a.Revision != "r5" {
		t.Fatalf("act %+v", a)
	}
	// The bead moved on: its card is gone from the yard.
	if m := h.tgf.Message(msg); len(m.Keyboard) != 0 || !strings.Contains(m.Text, "no longer in the yard") {
		t.Fatalf("message %+v", m)
	}
}

func TestStrangersAreRefusedBeforeTheYardIsRead(t *testing.T) {
	h := newHarness(t)
	h.y.put(askCard())
	msg := h.publish("ask:yt-1:3")
	data := h.button(msg, "1. SQLite")
	reads := len(h.y.Called("GetCard"))
	for _, who := range []struct{ from, chat int64 }{{strange, opChat}, {opUser, strange}, {strange, strange}} {
		if got := h.tapAs(who.from, who.chat, msg, data); got != "Native card not authorized" {
			t.Fatalf("%+v: tap answered %q", who, got)
		}
		handled, notice := h.replyAs(who.from, who.chat, msg, "1")
		if !handled || notice != "" {
			t.Fatalf("%+v: reply %v %q", who, handled, notice)
		}
	}
	if len(h.y.acts()) != 0 || len(h.y.Called("GetCard")) != reads {
		t.Fatalf("a stranger reached the yard: %d acts", len(h.y.acts()))
	}
	// A bot's tap, and a tap with no message, are no operator's either.
	q := h.button(msg, "1. SQLite")
	if got := h.tapAs(opUser, opChat, msg+1, q); got != "This button is out of date. Use the buttons on the current card." {
		t.Fatalf("token on another message: %q", got)
	}
	if got := h.tapAs(opUser, opChat, msg, "cb1:forgedforgedforgedfo"); got != "This button is out of date. Use the buttons on the current card." {
		t.Fatalf("forged token: %q", got)
	}
	if len(h.y.acts()) != 0 {
		t.Fatal("a forged or moved token acted")
	}
}

func TestUnboundRepliesAreNotTheCards(t *testing.T) {
	h := newHarness(t)
	h.y.put(askCard())
	h.publish("ask:yt-1:3")
	if handled, _ := h.replyAs(opUser, opChat, 5, "1"); handled {
		t.Fatal("a reply to no card message was taken")
	}
	if len(h.y.acts()) != 0 {
		t.Fatal("acted")
	}
}

func TestDuplicateTapsWriteOnce(t *testing.T) {
	h := newHarness(t)
	h.y.put(askCard())
	msg := h.publish("ask:yt-1:3")
	data := h.button(msg, "1. SQLite")
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() { defer wg.Done(); h.s.HandleCallback(h.ctx(), callbackQuery(opUser, opChat, msg, data)) }()
	}
	wg.Wait()
	if n := len(h.y.acts()); n != 1 {
		t.Fatalf("%d writes for one button", n)
	}
}

func TestUncertainWriteIsReadAgainNeverRepeated(t *testing.T) {
	h := newHarness(t)
	h.y.put(routineRunCard())
	msg := h.publish("ask:yt-9:2")
	data := h.button(msg, "Approve")
	// The write lands, its answer is lost, and Telegram is down for the
	// redraw: the row stays open at its old guard.
	h.y.hangUp.Store(true)
	h.tgf.Down.Store(true)
	if got := h.s.callback(h.ctx(), callbackQuery(opUser, opChat, msg, data)); got != "the yard did not answer; read the card again" {
		t.Fatalf("uncertain: %q", got)
	}
	if r := h.row(msg); r.State != store.CardOpen || r.Guard != "open/t1" {
		t.Fatalf("row %+v", r)
	}
	h.tgf.Down.Store(false)
	// A tap of the same button reads the card again and writes nothing.
	if got := h.tapAs(opUser, opChat, msg, data); got != "Ask changed; answer the newer card" {
		t.Fatalf("again: %q", got)
	}
	if n := len(h.y.acts()); n != 1 {
		t.Fatalf("%d writes", n)
	}
	if m := h.tgf.Message(msg); len(m.Keyboard) != 0 || !strings.Contains(m.Text, "✓ Answered") {
		t.Fatalf("not redrawn: %+v", m)
	}
	if r := h.row(msg); r.State != store.CardClosed {
		t.Fatalf("row %+v", r)
	}
}

func TestSameButtonReplaysUnderItsKey(t *testing.T) {
	h := newHarness(t)
	h.y.put(routineRunCard())
	msg := h.publish("ask:yt-9:2")
	data := h.button(msg, "Approve")
	// The write is refused once (409) and the card has not moved: the
	// redraw mints new buttons, and the key of each is its own token.
	h.y.conflict.Store(1)
	h.tapAs(opUser, opChat, msg, data)
	h.tap(msg, "Approve")
	acts := h.y.acts()
	if len(acts) != 2 || acts[0].IdempotencyKey == acts[1].IdempotencyKey ||
		acts[0].IdempotencyKey != "tg:"+strings.TrimPrefix(data, callbackPrefix) {
		t.Fatalf("keys %+v", acts)
	}
}

func TestConflictRedrawsTheCardInPlace(t *testing.T) {
	h := newHarness(t)
	h.y.put(askCard())
	msg := h.publish("ask:yt-1:3")
	// The yard moved the card between our read and our write.
	h.y.conflict.Store(1)
	h.y.edit("ask:yt-1:3", func(c *yard.Card) { c.Title = "Which database, again?" })
	if got := h.tap(msg, "1. SQLite"); got != "Ask changed; answer the newer card" {
		t.Fatalf("tap answered %q", got)
	}
	if m := h.tgf.Message(msg); !strings.Contains(m.Text, "Which database, again?") || len(m.Keyboard) == 0 {
		t.Fatalf("not refreshed: %s", m.Text)
	}
	// A turn moved before the tap is caught before any write.
	h.y.edit("ask:yt-1:3", func(c *yard.Card) { c.Turn = 9 })
	before := len(h.y.acts())
	if got := h.tap(msg, "1. SQLite"); got != "Ask changed; answer the newer card" {
		t.Fatalf("stale tap %q", got)
	}
	if len(h.y.acts()) != before {
		t.Fatal("a stale tap wrote")
	}
	if r := h.row(msg); r.Guard != "open/t9" {
		t.Fatalf("guard %q", r.Guard)
	}
	if got := h.tap(msg, "1. SQLite"); got != "Canonical decision recorded" {
		t.Fatalf("fresh tap %q", got)
	}
	if a := h.y.acts(); *a[len(a)-1].Turn != 9 {
		t.Fatalf("turn %d", *a[len(a)-1].Turn)
	}
}

func TestWeightyActionTakesASecondStep(t *testing.T) {
	h := newHarness(t)
	h.y.put(runCard())
	msg := h.publish("ask:yt-3:7")
	if got := h.tap(msg, "Approve"); got != "Weighty: confirm within 60 s." {
		t.Fatalf("first tap %q", got)
	}
	if len(h.y.acts()) != 0 {
		t.Fatal("a single tap wrote")
	}
	m := h.tgf.Message(msg)
	if got := testutil.Labels(m.Keyboard); strings.Join(got, "|") != "Cancel|✓ Confirm ask 7" || len(m.Keyboard[0]) != 1 {
		t.Fatalf("keyboard %q", got)
	}
	if !strings.Contains(m.Text, "confirm within 60 s with Confirm ask 7, or reply 7") {
		t.Fatalf("text %s", m.Text)
	}
	if got := h.tap(msg, "Confirm ask 7"); got != "Canonical decision recorded" {
		t.Fatalf("confirm %q", got)
	}
	a := h.y.acts()
	if len(a) != 1 || a[0].Action != "approve" || !a[0].Weighed || *a[0].Turn != 4 {
		t.Fatalf("acts %+v", a)
	}
}

func TestWeightyCardWithoutWeighedActionStillConfirms(t *testing.T) {
	h := newHarness(t)
	h.y.put(runCard())
	msg := h.publish("ask:yt-3:7")
	h.tap(msg, "Later")
	if len(h.y.acts()) != 0 {
		t.Fatal("put aside on one tap")
	}
	h.tap(msg, "Confirm")
	a := h.y.acts()
	if len(a) != 1 || a[0].Action != "defer" || a[0].Weighed {
		t.Fatalf("defer must not claim weighed: %+v", a)
	}
}

func TestSecondStepExpiresAndCancels(t *testing.T) {
	h := newHarness(t)
	h.y.put(depotPushCard())
	msg := h.publish("ask:yt-6:1")

	h.tap(msg, "Approve")
	if got := h.tap(msg, "Cancel"); got != "Cancelled; nothing was done." {
		t.Fatalf("cancel %q", got)
	}
	if got := testutil.Labels(h.tgf.Message(msg).Keyboard); strings.Join(got, "|") != "✓ Approve|⏳ Later|↻ Refresh" {
		t.Fatalf("after cancel %q", got)
	}

	h.tap(msg, "Approve")
	confirm := h.button(msg, "Confirm")
	h.advance(61 * time.Second)
	if got := h.tapAs(opUser, opChat, msg, confirm); got != "Confirmation expired; nothing was done. Tap again." {
		t.Fatalf("late confirm %q", got)
	}
	if got := testutil.Labels(h.tgf.Message(msg).Keyboard); strings.Join(got, "|") != "✓ Approve|⏳ Later|↻ Refresh" {
		t.Fatalf("after expiry %q", got)
	}

	// Expiry takes the step off on its own too.
	h.tap(msg, "Approve")
	h.advance(61 * time.Second)
	h.s.expire(h.ctx())
	if got := testutil.Labels(h.tgf.Message(msg).Keyboard); strings.Join(got, "|") != "✓ Approve|⏳ Later|↻ Refresh" {
		t.Fatalf("after sweep %q", got)
	}
	if got := h.tapAs(opUser, opChat, msg, confirm); !strings.Contains(got, "out of date") {
		t.Fatalf("stale confirm %q", got)
	}
	if len(h.y.acts()) != 0 {
		t.Fatalf("acted: %+v", h.y.acts())
	}
}

func TestSecondStepIsLostOnRestart(t *testing.T) {
	h := newHarness(t)
	h.y.put(runCard())
	msg := h.publish("ask:yt-3:7")
	h.tap(msg, "Approve")
	confirm := h.button(msg, "Confirm")
	// A new process: the same store, no step in memory.
	s2, err := New(h.y.Client(t, "operator"), h.s.bot, h.st, h.s.opts)
	if err != nil {
		t.Fatal(err)
	}
	h.s = s2
	if got := h.tapAs(opUser, opChat, msg, confirm); got != "Nothing to confirm; nothing was done." {
		t.Fatalf("confirm after restart %q", got)
	}
	if len(h.y.acts()) != 0 {
		t.Fatal("confirmed across a restart")
	}
	if got := testutil.Labels(h.tgf.Message(msg).Keyboard); strings.Join(got, "|") != "✓ Approve|⏳ Later|↻ Refresh" {
		t.Fatalf("keyboard %q", got)
	}
}

func TestSecondStepByReplyingTheAskNumber(t *testing.T) {
	h := newHarness(t)
	h.y.put(runCard())
	msg := h.publish("ask:yt-3:7")
	h.tap(msg, "Approve")
	if got := h.reply(msg, "8"); got != "Reply to this card with decline <reason>." {
		t.Fatalf("wrong number %q", got)
	}
	if len(h.y.acts()) != 0 {
		t.Fatal("wrong number confirmed")
	}
	if got := h.reply(msg, "7"); got != "" {
		t.Fatalf("number reply %q", got)
	}
	if a := h.y.acts(); len(a) != 1 || !a[0].Weighed || a[0].Action != "approve" {
		t.Fatalf("acts %+v", a)
	}
}

func TestRepliesAnswerTheCard(t *testing.T) {
	h := newHarness(t)
	h.y.put(askCard())
	msg := h.publish("ask:yt-1:3")
	if got := h.reply(msg, "decline"); got != "Reply to this card with your words." {
		t.Fatalf("bare decline %q", got)
	}
	if got := h.reply(msg, "Hello there"); got != "Reply to this card with <n> [words] · decline <reason> · take back <reason>." {
		t.Fatalf("usage %q", got)
	}
	if got := h.reply(msg, "2) because it scales"); got != "" {
		t.Fatalf("pick %q", got)
	}
	a := h.y.acts()
	if len(a) != 1 || a[0].Action != "pick" || a[0].Option != 2 || a[0].Words != "because it scales" ||
		!strings.HasPrefix(a[0].IdempotencyKey, "tg:reply:42:") {
		t.Fatalf("acts %+v", a)
	}
	if got := h.reply(msg, "1"); got != "This card is no longer open." {
		t.Fatalf("closed card %q", got)
	}

	h.y.put(stageAskCard())
	msg = h.publish("ask:yt-2:1")
	if got := h.reply(msg, "Decline: not now"); got != "" {
		t.Fatalf("decline %q", got)
	}
	if a := h.y.acts(); a[1].Action != "decline" || a[1].Words != "not now" {
		t.Fatalf("decline %+v", a[1])
	}

	h.y.put(identityCard())
	msg = h.publish("ask:yard:9")
	if got := h.reply(msg, "LATER"); got != "" {
		t.Fatalf("later %q", got)
	}
	if a := h.y.acts(); a[2].Action != "defer" || a[2].Held != nil {
		t.Fatalf("defer %+v", a[2])
	}
	// Put aside, the card stays live, with no Later.
	if got := testutil.Labels(h.tgf.Message(msg).Keyboard); strings.Join(got, "|") != "1. operator|2. nobody|↻ Refresh" {
		t.Fatalf("aside keyboard %q", got)
	}
}

// A reply the card took is absorbed silently: the card redraws itself
// above as the receipt. The bridge's own notices carry the prefix.
func TestReplyAbsorbedSilently(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.SystemPrefix = "\u2699\ufe0f Yard:" })
	h.y.put(askCard())
	msg := h.publish("ask:yt-1:3")
	if got := h.reply(msg, "decline"); got != "\u2699\ufe0f Yard: Reply to this card with your words." {
		t.Fatalf("usage %q", got)
	}
	if got := h.reply(msg, "2 fine"); got != "" || len(h.y.acts()) != 1 {
		t.Fatalf("receipt %q, acts %d", got, len(h.y.acts()))
	}
	h.y.Refuse("Cards", "unavailable")
	if err := h.s.HandleDecide(h.ctx(), operatorMessage(0)); err != nil || !strings.HasPrefix(h.tgf.Last().Text, "\u2699\ufe0f Yard: The yard is unavailable") {
		t.Fatalf("/decide unavailable %v %q", err, h.tgf.Last().Text)
	}
}

func TestRussianReplyWords(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.Lang = "ru" })
	h.y.put(askCard())
	msg := h.publish("ask:yt-1:3")
	h.reply(msg, "Отклонить слишком рано")
	if a := h.y.acts(); len(a) != 1 || a[0].Action != "decline" || a[0].Words != "слишком рано" {
		t.Fatalf("acts %+v", a)
	}
}

func TestKeywordTakesMultiByteWhitespace(t *testing.T) {
	for _, tc := range []struct {
		text, want string
		ok         bool
	}{
		{"decline\u00a0because", "because", true},
		{"decline\u2003because", "because", true},
		{"DECLINE: because", "because", true},
		{"decline", "", true},
		{"declinebecause", "", false},
	} {
		if rest, ok := keyword(tc.text, "decline"); ok != tc.ok || rest != tc.want {
			t.Fatalf("keyword(%q) = %q,%v", tc.text, rest, ok)
		}
	}
}

func TestWordsCardKeepsItsWordsOutOfTheStoreAndLog(t *testing.T) {
	h := newHarness(t)
	h.y.put(pairingCard())
	msg := h.publish("ask:yt-7:1")
	if got := h.reply(msg, "913"); got != "Weighty: confirm within 60 s." {
		t.Fatalf("words %q", got)
	}
	if len(h.y.acts()) != 0 {
		t.Fatal("weighty words written on one step")
	}
	if got := h.tap(msg, "Confirm ask 1"); got != "Canonical decision recorded" {
		t.Fatalf("confirm %q", got)
	}
	a := h.y.acts()
	if len(a) != 1 || a[0].Action != "words" || a[0].Words != "913" || a[0].Weighed {
		t.Fatalf("acts %+v", a)
	}
	// The answered card does not echo its words, and nothing kept them.
	if m := h.tgf.Message(msg); strings.Contains(m.Text, "913") {
		t.Fatalf("outcome shows the digits: %s", m.Text)
	}
	if strings.Contains(h.logs.String(), "913") {
		t.Fatal("log holds the digits")
	}
	if dump := dumpStore(t, h); strings.Contains(dump, "913") {
		t.Fatalf("store holds the digits: %s", dump)
	}
}

func TestRefreshRedrawsFromTheYard(t *testing.T) {
	h := newHarness(t)
	h.y.put(askCard())
	msg := h.publish("ask:yt-1:3")
	old := h.button(msg, "1. SQLite")
	h.y.edit("ask:yt-1:3", func(c *yard.Card) { c.Why = "simpler backups" })
	if got := h.tap(msg, "Refresh"); got != "" {
		t.Fatalf("refresh %q", got)
	}
	if m := h.tgf.Message(msg); !strings.Contains(m.Text, "Why: simpler backups") {
		t.Fatalf("not refreshed: %s", m.Text)
	}
	// Every redraw mints new tokens: the old ones are dead.
	if got := h.tapAs(opUser, opChat, msg, old); !strings.Contains(got, "out of date") {
		t.Fatalf("old token %q", got)
	}
}
