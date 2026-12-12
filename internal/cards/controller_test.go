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
	h.wantTapData(opUser, opChat, msg, data, "Canonical decision recorded")
	if acts := h.y.acts(); len(acts) != 1 || acts[0].ID != "ask:yt-1:3" || acts[0].Action != "pick" || acts[0].Option != 2 ||
		acts[0].Turn == nil || *acts[0].Turn != 2 || acts[0].Held != nil || acts[0].Weighed {
		t.Fatalf("acts %+v", acts)
	}
	if m := h.tgf.Message(msg); len(m.Keyboard) != 0 || !strings.Contains(m.Text, "✓ Answered") || !strings.Contains(m.Text, "Chosen: 2. Postgres") || h.row(msg).State != store.CardClosed {
		t.Fatalf("outcome not drawn: %v %+v\n%s", testutil.Labels(m.Keyboard), h.row(msg), m.Text)
	}
	h.wantTapData(opUser, opChat, msg, data, "This button is out of date. Use the buttons on the current card.")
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
			return a.Action == "approve_preview" && a.Turn == nil && a.Revision == "rev-1"
		}},
		{func() yard.Card { c := previewCard(); c.ID = "preview:refuse"; return c }, "Refuse preview", func(a yard.CardAction) bool {
			return a.Action == "refuse_preview" && a.Turn == nil && a.Revision == "rev-1"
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
	h.wantTap(msg, "2. Back to plan", "Reply to this card with 2 and your words.")
	if len(h.y.acts()) != 0 {
		t.Fatal("acted without its note")
	}
	h.wantReply(msg, "2 needs another look", "")
	if a := h.y.acts()[0]; a.Action != "move" || a.To != "plan" || a.Note != "needs another look" || a.Revision != "r5" {
		t.Fatalf("act %+v", a)
	}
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
	const stale = "This button is out of date. Use the buttons on the current card."
	h.wantTapData(opUser, opChat, msg+1, q, stale)
	h.wantTapData(opUser, opChat, msg, "cb1:forgedforgedforgedfo", stale)
	if handled, _ := h.replyAs(opUser, opChat, msg+5, "1"); handled || len(h.y.acts()) != 0 {
		t.Fatal("a forged or moved token, or a reply to no card, acted")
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
	h.wantTapData(opUser, opChat, msg, data, "Ask changed; answer the newer card")
	if len(h.y.acts()) != 1 || len(h.tgf.Message(msg).Keyboard) != 0 || !strings.Contains(h.tgf.Message(msg).Text, "✓ Answered") || h.row(msg).State != store.CardClosed {
		t.Fatalf("not redrawn: acts=%d msg=%+v row=%+v", len(h.y.acts()), h.tgf.Message(msg), h.row(msg))
	}
}

func TestConflictRedrawsTheCardInPlace(t *testing.T) {
	h := newHarness(t)
	h.y.put(askCard())
	msg := h.publish("ask:yt-1:3")
	first := h.button(msg, "1. SQLite")
	// The yard moved the card between our read and our write.
	h.y.conflict.Store(1)
	h.y.edit("ask:yt-1:3", func(c *yard.Card) { c.Title = "Which database, again?" })
	h.wantTapData(opUser, opChat, msg, first, "Ask changed; answer the newer card")
	if m := h.tgf.Message(msg); !strings.Contains(m.Text, "Which database, again?") || len(m.Keyboard) == 0 {
		t.Fatalf("not refreshed: %s", m.Text)
	}
	// Same turn: a 409 retry and a manual Refresh mint fresh tokens while
	// the card stays open at its guard.
	retry := h.button(msg, "1. SQLite")
	h.y.conflict.Store(1)
	h.wantTapData(opUser, opChat, msg, retry, "Ask changed; answer the newer card")
	if a := h.y.acts(); len(a) != 2 || *a[1].Turn != 2 || h.button(msg, "1. SQLite") == retry {
		t.Fatalf("retry acts %+v", a)
	}
	beforeRefresh := h.button(msg, "1. SQLite")
	h.y.edit("ask:yt-1:3", func(c *yard.Card) { c.Why = "simpler backups" })
	h.wantTap(msg, "Refresh", "")
	if m := h.tgf.Message(msg); !strings.Contains(m.Text, "Why: simpler backups") || h.button(msg, "1. SQLite") == beforeRefresh ||
		h.row(msg).State != store.CardOpen || h.row(msg).Guard != "open/t2" {
		t.Fatalf("not refreshed: %s %+v", m.Text, h.row(msg))
	}
	if got := h.tapAs(opUser, opChat, msg, beforeRefresh); !strings.Contains(got, "out of date") {
		t.Fatalf("old token %q", got)
	}
	h.y.edit("ask:yt-1:3", func(c *yard.Card) { c.Turn = 9 })
	before := len(h.y.acts())
	h.wantTap(msg, "1. SQLite", "Ask changed; answer the newer card")
	if len(h.y.acts()) != before || h.row(msg).Guard != "open/t9" {
		t.Fatalf("stale tap: acts=%d guard=%q", len(h.y.acts()), h.row(msg).Guard)
	}
	h.wantTap(msg, "1. SQLite", "Canonical decision recorded")
	if a := h.y.acts(); len(a) != 3 || *a[2].Turn != 9 {
		t.Fatalf("acts %+v", a)
	}
}

func TestWeightyActionsTakeASecondStep(t *testing.T) {
	h := newHarness(t)
	h.y.put(runCard())
	msg := h.publish("ask:yt-3:7")
	h.wantTap(msg, "Approve", "Weighty: confirm within 60 s.")
	if len(h.y.acts()) != 0 {
		t.Fatal("a single tap wrote")
	}
	m := h.tgf.Message(msg)
	if h.labels(msg) != "Cancel|✓ Confirm ask 7" || len(m.Keyboard[0]) != 1 ||
		!strings.Contains(m.Text, "confirm within 60 s with Confirm ask 7, or reply 7") {
		t.Fatalf("keyboard %q\n%s", h.labels(msg), m.Text)
	}
	h.wantReply(msg, "8", "Reply to this card with decline <reason>.")
	if len(h.y.acts()) != 0 {
		t.Fatal("wrong number confirmed")
	}
	h.wantTap(msg, "Confirm ask 7", "Canonical decision recorded")
	if a := h.y.acts(); len(a) != 1 || a[0].Action != "approve" || !a[0].Weighed || *a[0].Turn != 4 {
		t.Fatalf("acts %+v", a)
	}
	// The ask number confirms by reply too, weighed as ever.
	h.y.put(depotPushCard())
	msg = h.publish("ask:yt-6:1")
	h.tap(msg, "Approve")
	h.wantReply(msg, "1", "")
	if a := h.y.acts(); len(a) != 2 || a[1].Action != "approve" || !a[1].Weighed || *a[1].Turn != 1 {
		t.Fatalf("acts %+v", a)
	}
	// A card whose action is not weighed still confirms but never claims
	// weighed, and Later alone writes nothing.
	h.y.put(pairingCard())
	msg = h.publish("ask:yt-7:1")
	h.tap(msg, "Later")
	if len(h.y.acts()) != 2 {
		t.Fatal("Later wrote on one tap")
	}
	h.wantReply(msg, "1", "")
	if a := h.y.acts(); len(a) != 3 || a[2].Action != "defer" || a[2].Weighed {
		t.Fatalf("defer must not claim weighed: %+v", a)
	}
}

func TestSecondStepExpiresCancelsAndIsLostOnRestart(t *testing.T) {
	const plain = "✓ Approve|⏳ Later|↻ Refresh"
	h := newHarness(t)
	h.y.put(depotPushCard())
	msg := h.publish("ask:yt-6:1")

	h.tap(msg, "Approve")
	h.wantTap(msg, "Cancel", "Cancelled; nothing was done.")
	if got := h.labels(msg); got != plain {
		t.Fatalf("after cancel %q", got)
	}

	h.tap(msg, "Approve")
	confirm := h.button(msg, "Confirm")
	h.advance(61 * time.Second)
	h.wantTapData(opUser, opChat, msg, confirm, "Confirmation expired; nothing was done. Tap again.")
	if got := h.labels(msg); got != plain {
		t.Fatalf("after expiry %q", got)
	}

	// Expiry takes the step off on its own too.
	h.tap(msg, "Approve")
	h.advance(61 * time.Second)
	h.s.expire(h.ctx())
	if got := h.labels(msg); got != plain {
		t.Fatalf("after sweep %q", got)
	}
	if got := h.tapAs(opUser, opChat, msg, confirm); !strings.Contains(got, "out of date") {
		t.Fatalf("stale confirm %q", got)
	}

	// A new process: the same store, no step in memory.
	h.tap(msg, "Approve")
	confirm = h.button(msg, "Confirm")
	s2, err := New(h.y.Client(t, "operator"), h.s.bot, h.st, h.s.opts)
	if err != nil {
		t.Fatal(err)
	}
	h.s = s2
	h.wantTapData(opUser, opChat, msg, confirm, "Nothing to confirm; nothing was done.")
	if got := h.labels(msg); got != plain {
		t.Fatalf("after restart %q", got)
	}
	// The new process's reconcile takes a lost step's buttons off too.
	h.tap(msg, "Approve")
	h.s, _ = New(h.y.Client(t, "operator"), h.s.bot, h.st, h.s.opts)
	if err := h.s.Reconcile(h.ctx()); err != nil || h.labels(msg) != plain {
		t.Fatalf("after reconcile %v %q", err, h.labels(msg))
	}
	if len(h.y.acts()) != 0 {
		t.Fatalf("acted: %+v", h.y.acts())
	}
}

func TestRepliesAnswerTheCard(t *testing.T) {
	h := newHarness(t)
	h.y.put(askCard())
	msg := h.publish("ask:yt-1:3")
	h.wantReply(msg, "decline", "Reply to this card with your words.")
	h.wantReply(msg, "Hello there", "Reply to this card with decline <reason> · take back <reason>.")
	h.wantReply(msg, "2) because it scales", "Reply to this card with decline <reason> · take back <reason>.")
	if len(h.y.acts()) != 0 {
		t.Fatal("pick with trailing words wrote")
	}
	h.wantReply(msg, "2)", "")
	if a := h.y.acts(); len(a) != 1 || a[0].Action != "pick" || a[0].Option != 2 || a[0].Words != "" {
		t.Fatalf("acts %+v", a)
	}
	h.wantReply(msg, "1", "This card is no longer open.")

	for _, tc := range []struct {
		id, reply string
		opt       int
	}{{"ask:yt-1:4", "1", 1}, {"ask:yt-1:5", "2.", 2}} {
		c := askCard()
		c.ID = tc.id
		h.y.put(c)
		h.wantReply(h.publish(c.ID), tc.reply, "")
		if got := h.y.acts()[len(h.y.acts())-1]; got.Action != "pick" || got.Option != tc.opt || got.Words != "" {
			t.Fatalf("%s: %+v", tc.reply, got)
		}
	}
	held := 3
	wc := pairingCard()
	wc.ID, wc.Held, wc.Weighty, wc.Strong = "ask:yt-7:2", &held, false, false
	h.y.put(wc)
	h.wantReply(h.publish(wc.ID), "answer", "")
	if got := h.y.acts()[len(h.y.acts())-1]; got.Action != "words" || got.Words != "answer" || got.Held != nil {
		t.Fatalf("words with held: %+v", got)
	}

	h.y.put(stageAskCard())
	h.wantReply(h.publish("ask:yt-2:1"), "Decline: not now", "")
	if got := h.y.acts()[len(h.y.acts())-1]; got.Action != "decline" || got.Words != "not now" {
		t.Fatalf("decline %+v", got)
	}

	h.y.put(identityCard())
	msg = h.publish("ask:yard:9")
	h.wantReply(msg, "LATER", "")
	if got := h.y.acts()[len(h.y.acts())-1]; got.Action != "defer" || got.Held != nil {
		t.Fatalf("defer %+v", got)
	}
	// Put aside, the card stays live, with no Later.
	if got := h.labels(msg); got != "1. operator|2. nobody|↻ Refresh" {
		t.Fatalf("aside keyboard %q", got)
	}
}

// A reply the card took is absorbed silently: the card redraws itself
// above as the receipt. The bridge's own notices carry the prefix. Reply
// words work in Russian too.
func TestReplyAbsorbedSilently(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.SystemPrefix = "\u2699\ufe0f Yard:"; o.Lang = "ru" })
	h.y.put(askCard())
	msg := h.publish("ask:yt-1:3")
	h.wantReply(msg, "Отклонить", "\u2699\ufe0f Yard: "+h.s.cat.T("cards.notice.needs_words", nil))
	h.wantReply(msg, "Отклонить слишком рано", "")
	if a := h.y.acts(); len(a) != 1 || a[0].Action != "decline" || a[0].Words != "слишком рано" {
		t.Fatalf("acts %+v", a)
	}
	h.y.Refuse("Cards", "unavailable")
	if err := h.s.HandleDecide(h.ctx(), operatorMessage(0)); err != nil || !strings.HasPrefix(h.tgf.Last().Text, "\u2699\ufe0f Yard: "+h.s.cat.T("cards.notice.unavailable", nil)) {
		t.Fatalf("/decide unavailable %v %q", err, h.tgf.Last().Text)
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
	h.wantReply(msg, "913", "Weighty: confirm within 60 s.")
	if len(h.y.acts()) != 0 {
		t.Fatal("weighty words written on one step")
	}
	h.wantTap(msg, "Confirm ask 1", "Canonical decision recorded")
	a := h.y.acts()
	if len(a) != 1 || a[0].Action != "words" || a[0].Words != "913" || a[0].Weighed {
		t.Fatalf("acts %+v", a)
	}
	// The answered card does not echo its words, and nothing kept them.
	if strings.Contains(h.tgf.Message(msg).Text, "913") || strings.Contains(h.logs.String(), "913") || storeHolds(t, h, "913") {
		t.Fatal("the digits were echoed, logged or stored")
	}
}
