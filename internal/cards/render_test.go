package cards

import (
	"strings"
	"testing"

	"yardr-tg/internal/testutil"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// shown is a card published through the real clients: its message's
// visible text and button labels.
func shown(t *testing.T, h *harness, c yard.Card) (string, []string, int64) {
	t.Helper()
	h.y.put(c)
	msg := h.publish(c.ID)
	m := h.tgf.Message(msg)
	vis, err := tg.VisibleText(m.Text)
	if err != nil {
		t.Fatalf("%s: invalid HTML: %v\n%s", c.Kind, err, m.Text)
	}
	if n := tg.UTF16Len(vis); n > cardUnits {
		t.Fatalf("%s: %d units", c.Kind, n)
	}
	for _, row := range m.Keyboard {
		for _, b := range row {
			if len(b.CallbackData) > tg.MaxCallbackDataBytes || !strings.HasPrefix(b.CallbackData, callbackPrefix) {
				t.Fatalf("%s: callback data %q", c.Kind, b.CallbackData)
			}
			if strings.Contains(b.CallbackData, c.ID) || c.Bead != "" && strings.Contains(b.CallbackData, c.Bead) {
				t.Fatalf("%s: callback data names the card: %q", c.Kind, b.CallbackData)
			}
		}
	}
	return vis, testutil.Labels(m.Keyboard), msg
}

func TestRendersEveryKindFromItsJSON(t *testing.T) {
	cases := map[string]struct {
		text    []string // visible text it must hold
		buttons []string // its buttons, in order
		not     []string // text it must not hold
	}{
		"ask": {
			text: []string{"Decision · yt-1 · ask #3", "Which database?", "SQLite is <simple> & local.",
				"1. SQLite — one file ★", "2. Postgres — a server", "Recommended: 1. SQLite", "Why: fewer moving parts",
				"Reply to this card with decline <reason> · take back <reason>."},
			buttons: []string{"1. SQLite ★", "2. Postgres", "⏳ Later", "↻ Refresh"},
		},
		"stage_ask": {text: []string{"Stage decision · yt-2 · ask #1", "Ship it?"}, buttons: []string{"1. Yes", "2. No", "⏳ Later", "↻ Refresh"}},
		"run": {
			text:    []string{"Run · yt-3 · ask #7", "yardr depot test yt", "⚠ code: runs a program the yard keeps"},
			buttons: []string{"✓ Approve", "⏳ Later", "↻ Refresh"},
		},
		"setup": {
			text:    []string{"Setup · yt-4", "Takes: host, API_KEY (hidden)", "only in the terminal or Footplate"},
			buttons: []string{"⏳ Later", "↻ Refresh"},
			not:     []string{".secrets", "mail.env"},
		},
		"secret": {
			text:    []string{"Secret · yt-5", "Takes: GITHUB_TOKEN (hidden)", "only in the terminal or Footplate"},
			buttons: []string{"⏳ Later", "✕ Decline", "↻ Refresh"},
		},
		"depot_push": {text: []string{"Depot push · yt-6", "⚠ outside: pushes to origin"}, buttons: []string{"✓ Approve", "⏳ Later", "↻ Refresh"}},
		"identity":   {text: []string{"Identity · yard · ask #9", "who is @kim in telegram"}, buttons: []string{"1. operator", "2. nobody", "⏳ Later", "↻ Refresh"}},
		"pairing": {
			text:    []string{"Pairing · yt-7", "⚠ trust:", "Reply to this card with your answer · decline <reason>."},
			buttons: []string{"⏳ Later", "↻ Refresh"},
		},
		"move":    {text: []string{"Move · yt-8", "waits in decide for people", "1. Done", "2. Back to plan"}, buttons: []string{"1. Done", "2. Back to plan", "↻ Refresh"}},
		"preview": {text: []string{"Preview", "site", "npm run dev"}, buttons: []string{"✓ Approve preview", "✕ Refuse preview", "↻ Refresh"}},
	}
	h := newHarness(t)
	for _, c := range allKinds() {
		want, ok := cases[c.Kind]
		if !ok {
			t.Fatalf("no case for kind %s", c.Kind)
		}
		vis, buttons, _ := shown(t, h, c)
		for _, s := range want.text {
			if !strings.Contains(vis, s) {
				t.Errorf("%s: text lacks %q:\n%s", c.Kind, s, vis)
			}
		}
		for _, s := range want.not {
			if strings.Contains(vis, s) {
				t.Errorf("%s: text shows %q", c.Kind, s)
			}
		}
		if strings.Join(buttons, "|") != strings.Join(want.buttons, "|") {
			t.Errorf("%s: buttons %q, want %q", c.Kind, buttons, want.buttons)
		}
	}
	if len(cases) != 10 {
		t.Fatalf("%d kinds", len(cases))
	}
}

func TestPutAsideCardShowsItsReturn(t *testing.T) {
	c := askCard()
	c.State, c.Decision = "put aside", &yard.CardDecision{ReturnAt: &t0}
	if vis, _, _ := shown(t, newHarness(t), c); !strings.Contains(vis, "⏳ Put aside\nBack at 2026-12-02 12:00 UTC\n\nReply") {
		t.Fatalf("put aside card:\n%s", vis)
	}
}

func TestRendersRussian(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.Lang = "ru" })
	vis, buttons, _ := shown(t, h, askCard())
	joined := vis + "|" + strings.Join(buttons, "|")
	for _, s := range []string{"Решение · yt-1 · вопрос #3", "Ответьте на эту карточку: отклонить <причина>", "⏳ Позже"} {
		if !strings.Contains(joined, s) {
			t.Errorf("lacks %q:\n%s", s, joined)
		}
	}
}

func TestLocalOnlyCardsAnswerElsewhere(t *testing.T) {
	h := newHarness(t)
	// The yard's word, whatever actions the card carries.
	c := askCard()
	c.Transport = yard.TransportLocalOnly
	vis, buttons, msg := shown(t, h, c)
	if !strings.Contains(vis, "Answer this card in the terminal or Footplate.") || strings.Contains(vis, "Reply to this card") {
		t.Fatalf("text:\n%s", vis)
	}
	if strings.Join(buttons, "|") != "↻ Refresh" {
		t.Fatalf("buttons %q", buttons)
	}
	h.wantReply(msg, "1", "Answer this card in the terminal or Footplate.")
	// A card whose every action takes a value is local-only too, with no
	// list of kinds behind it.
	s := secretCard()
	s.ID, s.Actions = "ask:yt-5:2", s.Actions[:1]
	vis, buttons, _ = shown(t, h, s)
	if !strings.Contains(vis, "Answer this card in the terminal or Footplate.") || strings.Join(buttons, "|") != "↻ Refresh" {
		t.Fatalf("all-local secret: %q\n%s", buttons, vis)
	}
	// An action a newer yard has and this bridge does not know is not
	// offered either.
	n := previewCard()
	n.ID, n.Actions = "preview:new", []yard.CardActionSpec{{Action: "launch_rocket", Label: "Launch"}}
	_, buttons, _ = shown(t, h, n)
	if strings.Join(buttons, "|") != "↻ Refresh" {
		t.Fatalf("unknown action offered: %q", buttons)
	}
	if acts := h.y.acts(); len(acts) != 0 {
		t.Fatalf("acted: %+v", acts)
	}
}

func TestLongCardsFitTelegram(t *testing.T) {
	h := newHarness(t)
	c := askCard()
	c.Title = strings.Repeat("Why so long? ", 400)
	c.Context = nil
	for range 40 {
		c.Context = append(c.Context, strings.Repeat("𝔸 context line ", 60))
	}
	for range 20 {
		c.Options = append(c.Options, yard.AskOption{Label: strings.Repeat("option ", 30), Consequence: strings.Repeat("and then ", 60)})
	}
	c.Actions[0].Options = numbered(c)
	vis, buttons, _ := shown(t, h, c)
	if !strings.Contains(vis, "Decision · yt-1 · ask #3") || !strings.Contains(vis, "…") {
		t.Fatalf("text:\n%s", vis)
	}
	for _, b := range buttons {
		if tg.UTF16Len(b) > buttonUnits {
			t.Fatalf("button %q over %d units", b, buttonUnits)
		}
	}
}

func TestPreviewInlineWhenSmallElseReport(t *testing.T) {
	h := newHarness(t)
	small := runCard()
	small.Preview = &yard.CardPreview{Title: "run", Filename: "run.md", Markdown: "# Run\n\nRuns **the tests**."}
	m := h.tgf
	_, buttons, msg := shown(t, h, small)
	if !strings.Contains(m.Message(msg).Text, "<blockquote expandable>") || strings.Contains(strings.Join(buttons, "|"), "Report") {
		t.Fatalf("small preview not inline: %q\n%s", buttons, m.Message(msg).Text)
	}

	big := routineRunCard()
	big.Preview = &yard.CardPreview{Title: "diff", Filename: "../../etc/diff.md", Markdown: strings.Repeat("- a changed line\n", 400)}
	_, buttons, msg = shown(t, h, big)
	if strings.Contains(m.Message(msg).Text, "blockquote") || !strings.Contains(strings.Join(buttons, "|"), "📄 Report") {
		t.Fatalf("big preview: %q", buttons)
	}
	h.wantTap(msg, "Report", "Report sent")
	doc := m.Last()
	if doc.ReplyTo != msg || !strings.HasPrefix(doc.Document, "diff.md:- a changed line") {
		t.Fatalf("document %+v", doc)
	}
	if acts := h.y.acts(); len(acts) != 0 {
		t.Fatalf("report acted: %+v", acts)
	}
}

func TestClampCountsUTF16(t *testing.T) {
	for _, c := range []struct {
		in   string
		n    int
		want string
	}{{"abc", 3, "abc"}, {"abcd", 3, "ab…"}, {"𝔸𝔸𝔸", 4, "𝔸…"}, {"𝔸𝔸𝔸", 6, "𝔸𝔸𝔸"}, {"ab", 1, "…"}} {
		if got := clamp(c.in, c.n); got != c.want {
			t.Errorf("clamp(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
	}
}

func TestShellAndRunCards(t *testing.T) {
	shell := func(cmd string) yard.Card {
		c := runCard()
		c.Summary, c.Run = cmd, &yard.RunAsked{General: []string{"sh", "-c"}, Command: cmd, Does: []string{"runs in <repo> & may edit"}}
		return c
	}
	for _, tc := range []struct{ lang, head, confirm string }{{"en", "Shell · yt-3 · ask #7", "Confirm"}, {"ru", "Команда shell · yt-3 · вопрос #7", "Подтвердить"}} {
		h, c := newHarness(t, func(o *Options) { o.Lang = tc.lang }), shell(`cd /tmp && echo "<ok>" & "hi"`)
		vis, btns, msg := shown(t, h, c)
		if raw := h.tgf.Message(msg).Text; !strings.Contains(vis, tc.head) || !strings.Contains(raw, `<code>cd /tmp &amp;&amp; echo "&lt;ok&gt;" &amp; "hi"</code>`) || !strings.Contains(vis, "runs in <repo> & may edit") || strings.Contains(vis, "Take back:") || strings.Contains(vis, "Откат:") || strings.Count(vis, c.Run.Command) != 1 || len(btns) != 3 {
			t.Fatalf("%s shell: btns=%q\n%s", tc.lang, btns, raw)
		}
		h.tap(msg, btns[0])
		if pre := len(h.y.acts()); pre != 0 || h.tap(msg, tc.confirm) == "" || len(h.y.acts()) != 1 || h.y.acts()[0].Action != "approve" || !h.y.acts()[0].Weighed {
			t.Fatalf("%s shell confirm: pre=%d acts=%+v", tc.lang, pre, h.y.acts())
		}
	}
	h, big, reg := newHarness(t), shell("cd /tmp && "+strings.Repeat("a", cardUnits)), routineRunCard()
	if vis, btns, _ := shown(t, h, big); strings.Join(btns, "|") != "⏳ Later|↻ Refresh" || !strings.Contains(vis, "Command is too long") {
		t.Fatalf("oversized shell: btns=%q\n%s", btns, vis)
	} else if _, ok := h.s.findAction(&big, "approve", 0); ok {
		t.Fatal("oversized shell approve executable")
	}
	reg.Summary, reg.Run = "yardr status", &yard.RunAsked{Command: "yardr status", Description: "Checks yard", Does: []string{"reads state"}, Back: "yardr reset", BackBy: "operator"}
	if vis, _, msg := shown(t, h, reg); !strings.Contains(h.tgf.Message(msg).Text, "<code>yardr status</code>") || !strings.Contains(vis, "Checks yard") || !strings.Contains(vis, "reads state") || !strings.Contains(vis, "Take back: yardr reset (operator)") || strings.Count(vis, "yardr status") != 1 {
		t.Fatalf("regular run: %s", vis)
	}
}
