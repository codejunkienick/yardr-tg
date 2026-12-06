package hubs

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/testutil"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

func TestTapIsTheOperatorsOnTheMessageDrawn(t *testing.T) {
	h := newHarness(t, nil)
	h.y.Result("Depots", []any{})
	msg := h.command("yard", "")
	data := h.button("Waiting")
	before := h.y.Len()
	for _, c := range []struct {
		name      string
		from      int64
		msg       int64
		data      string
		want      string
		readsYard bool
	}{
		{"stranger", 8, msg, data, "Not authorized for this yard.", false},
		{"other message", userID, msg + 1, data, "Button expired; refreshed", false},
		{"unknown token", userID, msg, Prefix + "nope", "Button expired; refreshed", false},
		{"v1 button", userID, msg, "crew:c:tok:yardmaster", "That crew button is out of date.", false},
		{"operator", userID, msg, data, "", true},
	} {
		got := h.tapAs(c.from, c.msg, c.data)
		if got != c.want || (h.y.Len() > before) != c.readsYard {
			t.Errorf("%s: toast %q, yard read %v", c.name, got, h.y.Len() > before)
		}
	}
	h.y.Result("ListBeads", []any{}) // the yard moved
	if got := h.tap(msg, "Refresh"); got != "Refreshed" {
		t.Fatalf("refresh: %q", got)
	}
}

func TestNewNeedsHomeAndOperator(t *testing.T) {
	h := newHarness(t, func(c *config.Config) {
		c.Yardr.SwitchModel = nil
		c.Commands = []config.Command{{Name: "quota"}}
	})
	if s, err := New(Options{Config: &config.Config{}}); s != nil || err != nil {
		t.Fatalf("New without operator: %v %v", s, err)
	}
	var none *Service
	served := map[string]bool{}
	for _, n := range []string{"yard", "crew", "nudge", "quota", "decide"} {
		served[n] = h.s.Serves(n)
		if none.Serves(n) {
			t.Errorf("a nil Service serves /%s", n)
		}
	}
	if !served["yard"] || !served["nudge"] || served["crew"] || served["quota"] || served["decide"] {
		t.Fatalf("served %v: /crew needs a switchable crew, a [[command]] keeps /quota", served)
	}
	if menu := h.s.MenuCommands(); len(menu) != 2 || menu[0].Command != "yard" || menu[1].Command != "nudge" {
		t.Fatalf("menu %+v", menu)
	}
}

func TestYardBeadControlsAreRevisionGuarded(t *testing.T) {
	h := newHarness(t, nil)
	h.y.Result("Cards", []any{})
	bead := map[string]any{"id": "yt-1", "title": "Fix it", "stage": "decide", "status": "open", "hold": true,
		"revision": "r1", "labels": []string{}, "updated_at": "2026-12-03T08:00:00Z"}
	h.y.Result("ListBeads", []any{bead, map[string]any{"id": "yt-2", "stage": "new", "status": "open"}})
	h.y.Result("GetBead", bead)
	h.y.Result("ListSessions", []any{})
	h.y.Result("Bead", map[string]any{"notes": []any{map[string]any{"seq": 2, "author": "rev", "text": "<b>late</b>"},
		map[string]any{"seq": 1, "author": "a", "text": "early"}}})
	msg := h.command("yard", "waiting")
	h.contains(h.text(), "<code>yt-1</code> [held] Fix it (2h00m)", "No open asks.")
	if strings.Contains(h.text(), "yt-2") {
		t.Fatal("an open bead that waits on no one is listed")
	}
	h.tap(msg, "yt-1")
	h.contains(h.text(), "Latest note (rev)", "&lt;b&gt;late", "decide · open · held")
	h.y.Refuse("SetHold", "conflict")
	if got := h.tap(msg, "Unhold"); got != "Bead changed; refreshed" {
		t.Fatalf("stale unhold: %q", got)
	}
	if got := h.called("SetHold"); len(got) != 1 || got[0] != `["yt-1",false,{"revision":"r1"},"nick"]` {
		t.Fatalf("SetHold %v", got)
	}
	h.y.Result("SetHold", bead)
	if got := h.tap(msg, "Unhold"); got != "Bead unheld" {
		t.Fatalf("unhold: %q", got)
	}

	// Cancel takes a second tap within a minute.
	h.y.Result("CloseBead", bead)
	h.tap(msg, "Cancel")
	h.contains(h.text(), "Cancel bead yt-1?")
	h.now = h.now.Add(cancelFor)
	if got := h.tap(msg, "Confirm cancel"); got != "Confirmation expired; refreshed" || len(h.called("CloseBead")) != 0 {
		t.Fatalf("expired confirm: %q, %v", got, h.called("CloseBead"))
	}
	h.tap(msg, "Cancel")
	if got := h.tap(msg, "Confirm cancel"); got != "Bead cancelled" {
		t.Fatalf("confirm: %q", got)
	}
	if got := h.called("CloseBead"); len(got) != 1 || !strings.Contains(got[0], `"r1"`) || !strings.Contains(got[0], cancelReason) {
		t.Fatalf("CloseBead %v", got)
	}
}

// A session or bead under a minute old spans "<1m": it must be escaped,
// or Telegram 400s the whole /yard card on the bogus tag.
func TestYardRowsEscapeFreshSpan(t *testing.T) {
	h := newHarness(t, nil)
	h.y.Result("Depots", []any{})
	h.y.Result("Crew", []any{})
	h.y.Result("Cards", []any{})
	h.y.Result("ListSessions", []any{map[string]any{"id": "s1", "bead": "yt-1", "stage": "new",
		"state": "running", "started_at": "2026-12-03T09:59:30Z"}})
	h.y.Result("ListBeads", []any{map[string]any{"id": "yt-2", "title": "Fresh", "stage": "new",
		"status": "open", "hold": true, "updated_at": "2026-12-03T09:59:30Z"}})
	for _, tab := range []string{"", "waiting"} {
		h.command("yard", tab)
		if text := h.text(); !strings.Contains(text, "&lt;1m") || strings.Contains(text, "<1m") {
			t.Fatalf("/yard %q: %s", tab, text)
		}
	}
	for _, tt := range []struct{ title, want string }{
		{"Fix poll", "Fix poll"},
		{"<fix>\n& " + strings.Repeat("🚀", 30), "&lt;fix&gt; &amp; " + strings.Repeat("🚀", 17) + "…"},
	} {
		h.y.Result("GetBead", map[string]any{"id": "yt-1", "title": tt.title})
		h.command("yard", "")
		h.contains(h.text(), "<code>yt-1</code> "+tt.want+" · new · &lt;1m")
	}
}

// crewMember is the yardmaster as GetCrew answers it.
func crewMember(rev, gen string, sw map[string]any) map[string]any {
	m := map[string]any{"name": "yardmaster", "enabled": true, "state": "running", "status": "idle", "revision": rev,
		"session_generation": gen, "launch": map[string]any{"kind": "claude", "model": "opus"}, "context_pct": 40,
		"some_later_field": map[string]any{"x": 1}}
	if sw != nil {
		m["switch"] = sw
	}
	return m
}

// TestCrewPickReadsTheCrewLive is the frozen-snapshot regression: a pick
// switches at the revision and session the yard has at the tap, not at the
// draw.
func TestCrewPickReadsTheCrewLive(t *testing.T) {
	h := newHarness(t, nil)
	h.y.Result("CrewSwitchCapabilities", map[string]any{"crew_handoff_switch": 1})
	h.y.Result("GetCrew", crewMember("r1", "g1", nil))
	// A plain notice carries the bridge's prefix; a hub panel never does.
	h.command("crew", "nobody")
	if got := h.text(); got != "⚙️ Yard: Unknown crew nobody; switchable: yardmaster." {
		t.Fatalf("unknown crew: %q", got)
	}
	msg := h.command("crew", "")
	if h.contains(h.text(), "yardmaster: claude · opus · ctx 40%"); strings.Contains(h.text(), "Yard:") {
		t.Fatalf("panel prefixed: %q", h.text())
	}
	h.tap(msg, "yardmaster")
	h.contains(h.text(), "Current: claude · opus")
	h.button("✓ Opus")

	h.y.Result("GetCrew", crewMember("r2", "g2", nil))
	h.y.Result("RequestCrewSwitch", map[string]any{"request_id": "x", "operation": map[string]any{"id": "op1"}})
	if got := h.tap(msg, "Sonnet"); got != "Switch requested; please wait for the handoff." {
		t.Fatalf("pick: %q", got)
	}
	reqs := h.called("RequestCrewSwitch")
	if len(reqs) != 1 {
		t.Fatalf("RequestCrewSwitch %v", reqs)
	}
	h.contains(reqs[0], `"revision":"r2"`, `"session_generation":"g2"`, `"args":["--x"]`, `"wait_seconds":600`,
		`"request_id":"tg-switch-`, `"actor":"nick"`)

	// A switch the yard holds unresolved refuses another pick, and offers Force.
	h.y.Result("GetCrew", crewMember("r3", "g2", map[string]any{"id": "op1", "generation": "og", "mode": "handoff",
		"state": "waiting", "unresolved": true, "target": map[string]any{"kind": "claude", "model": "sonnet"}}))
	if got := h.tap(msg, "Opus"); got != "A switch is already pending; a different pick is refused." {
		t.Fatalf("second pick: %q", got)
	}
	h.y.Result("ForceCrewSwitch", map[string]any{"existing": true, "operation": map[string]any{"id": "op1", "mode": "force"}})
	if got := h.tap(msg, "Force apply"); got != "That tap is already recorded; nothing retried." {
		t.Fatalf("force: %q", got)
	}
	if got := h.called("ForceCrewSwitch"); len(got) != 1 || !strings.Contains(got[0], `"generation":"og","operation_id":"op1"`) {
		t.Fatalf("ForceCrewSwitch %v", got)
	}
	if len(h.called("RequestCrewSwitch")) != 1 {
		t.Fatal("a pick under a pending switch was asked of the yard")
	}
}

func TestNudgeByButtonAndReply(t *testing.T) {
	h := newHarness(t, nil)
	h.y.Result("Crew", []any{crewMember("r", "g", nil)})
	h.y.Result("GetCrew", crewMember("r", "g", nil))
	h.y.Result("ListSessions", []any{map[string]any{"id": "s1", "bead": "yt-1", "stage": "new", "kind": "claude",
		"state": "running", "started_at": "2026-12-03T09:00:00Z"}})
	h.y.Result("NudgeSession", map[string]any{"id": "n1", "state": "asked"})
	msg := h.command("nudge", "")
	h.button("yardmaster · idle")
	h.tap(msg, "yt-1 · new · claude")
	h.contains(h.text(), "Nudge session s1?")
	if got := h.tap(msg, "Send default"); got != "Nudge requested; waiting for the daemon." {
		t.Fatalf("send: %q", got)
	}
	if got := h.called("NudgeSession"); len(got) != 1 || got[0] !=
		`{"actor":"nick","clear":true,"interrupt":true,"target":"s1","text":"`+DefaultNudge+`","user":""}` {
		t.Fatalf("NudgeSession %v", got)
	}

	card := h.command("nudge", "")
	h.tap(card, "yardmaster")
	reply := func(to int64, text string) (bool, string) {
		m := &tg.Message{MessageID: 50, From: &tg.User{ID: userID}, Chat: tg.Chat{ID: chatID, Type: "private"}, Text: text,
			ReplyToMessage: &tg.Message{MessageID: to}}
		handled, err := h.s.HandleReply(h.ctx(), m)
		if err != nil {
			t.Fatal(err)
		}
		sent := h.tg.Called("sendMessage")
		return handled, sent[len(sent)-1].Params.Text
	}
	if handled, _ := reply(card+100, "go on"); handled {
		t.Fatal("a reply to no nudge card was taken")
	}
	if _, notice := reply(card, "go\x07on"); notice != "⚙️ Yard: Words are one line with no control characters. Nothing nudged." {
		t.Fatalf("control words: %q", notice)
	}
	h.y.Refuse("NudgeSession", "conflict")
	if _, notice := reply(card, "go on"); notice != "⚙️ Yard: Another nudge stands already; nothing nudged." {
		t.Fatalf("standing: %q", notice)
	}
	got := h.called("NudgeSession")
	if len(got) != 2 || !strings.Contains(got[1], `"target":"yardmaster","text":"go on"`) {
		t.Fatalf("NudgeSession %v", got)
	}
}

func TestNudgeConfirmationShowsPaneTail(t *testing.T) {
	var many []string
	for i := 1; i <= 13; i++ {
		many = append(many, "line"+string(rune('0'+i/10))+string(rune('0'+i%10)))
	}
	many[12] = "\x1b[32mline13 <b>done</b>\x07"
	for _, c := range []struct {
		name       string
		screen     string
		refuse     bool
		want, miss []string
		wantPres   int
	}{
		{"tail", "\n" + strings.Join(many, "\n\n") + "\n",
			false, []string{"line04", "line13 &lt;b&gt;done&lt;/b&gt;"}, []string{"line01\n", "line02\n", "line03\n", "[32m", "\x07", "<b>done"}, 2},
		{"error", "", true, nil, []string{"line"}, 1},
		{"blank", " \n\t\n", false, nil, []string{"line"}, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t, nil)
			h.y.Result("Crew", []any{crewMember("r", "g", nil)})
			h.y.Result("GetCrew", crewMember("r", "g", nil))
			h.y.Result("ListSessions", []any{map[string]any{"id": "s1", "bead": "yt-1", "stage": "new", "kind": "claude",
				"state": "running", "started_at": "2026-12-03T09:00:00Z"}})
			h.y.Result("NudgeSession", map[string]any{"id": "n1", "state": "asked"})
			if c.refuse {
				h.y.Refuse("SessionScreen", "unavailable")
			} else {
				h.y.Result("SessionScreen", map[string]string{"screen": c.screen})
			}
			msg := h.command("nudge", "")
			h.tap(msg, "yt-1 · new · claude")
			if got := h.tap(msg, "Send default"); got != "Nudge requested; waiting for the daemon." {
				t.Fatalf("send: %q", got)
			}
			text := h.text()
			h.contains(text, c.want...)
			for _, m := range c.miss {
				if strings.Contains(text, m) {
					t.Errorf("shows %q in:\n%s", m, text)
				}
			}
			if got := strings.Count(text, "<pre>"); got != c.wantPres {
				t.Errorf("%d <pre> blocks, want %d:\n%s", got, c.wantPres, text)
			}
		})
	}
}

// A nudge whose card fits Telegram's visible limit keeps its pane tail:
// escaped markup weighs what it shows, not what it sources.
func TestNudgeKeepsPaneTailWhenVisibleFits(t *testing.T) {
	row := strings.Repeat("<a&b>", 25) // 125 shown, 375 sourced
	h := newHarness(t, nil)
	h.y.Result("Crew", []any{crewMember("r", "g", nil)})
	h.y.Result("GetCrew", crewMember("r", "g", nil))
	h.y.Result("ListSessions", []any{map[string]any{"id": "s1", "bead": "yt-1", "stage": "new", "kind": "claude",
		"state": "running", "started_at": "2026-12-03T09:00:00Z"}})
	h.y.Result("NudgeSession", map[string]any{"id": "n1", "state": "asked"})
	h.y.Result("SessionScreen", map[string]string{"screen": strings.Repeat(row+"\n", 10)})
	msg := h.command("nudge", "")
	h.tap(msg, "yt-1 · new · claude")
	words := strings.Repeat("w", 783)
	m := &tg.Message{MessageID: 50, From: &tg.User{ID: userID}, Chat: tg.Chat{ID: chatID, Type: "private"}, Text: words,
		ReplyToMessage: &tg.Message{MessageID: msg}}
	if handled, err := h.s.HandleReply(h.ctx(), m); err != nil || !handled {
		t.Fatalf("handled %v err %v", handled, err)
	}
	text := h.text()
	if got := strings.Count(text, "<pre>"); got != 2 {
		t.Fatalf("%d <pre> blocks, want 2:\n%s", got, text)
	}
	h.contains(text, "&lt;a&amp;b&gt;", words)
}

func TestQuotaRendersTheYardsLimitsInTheTimezone(t *testing.T) {
	h := newHarness(t, func(c *config.Config) {
		c.Yardr.Quota = &config.Quota{Timeout: 5, Groups: []string{"night", "day"}, MachineLogin: true}
	})
	h.y.Handle("Limits", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), `"group":"night"`) {
			testutil.JSON(w, 200, testutil.Refusal("not-found", "x"))
			return
		}
		if strings.Contains(string(body), `"group":"day"`) { // a group read names the kind, not the provider
			testutil.JSON(w, 200, map[string]any{"result": map[string]any{"limits": []any{map[string]any{"kind": "codex", "group": "day", "limits_unknown": "x"}}}})
			return
		}
		testutil.JSON(w, 200, map[string]any{"result": map[string]any{
			"limits": []any{
				map[string]any{"provider": "zai", "limits_unknown": "its stderr ended: SECRET"},
				map[string]any{"provider": "claude", "limits": map[string]any{"plan": "max", "windows": []any{
					map[string]any{"label": "5h", "used_percent": 24, "target_percent": 40, "resets_at": "2026-12-03T12:10:00Z"},
					map[string]any{"label": "Weekly", "used_percent": 95, "resets_at": "2026-12-07T04:00:00Z"}}}}},
			"sources":  []any{map[string]any{"source": "machine", "limits": map[string]any{"windows": []any{map[string]any{"label": "load"}}}}},
			"unmapped": []string{"grok"}, "future": true}})
	})
	msg := h.command("quota", "")
	text := h.text()
	h.contains(text, "claude (max)\n🟢 5h          24%  17:10  2h10m", "🔴 Weekly      95%  Mon 09:00  3d18h",
		"⚪ limits unknown for zai", "not asked: grok", "⚪ night: quota unavailable: yardr read failed",
		"⚪ limits unknown for codex · day")
	if strings.Contains(text, "SECRET") || strings.Contains(text, "load") || strings.Index(text, "claude") > strings.Index(text, "zai") {
		t.Fatalf("quota shows a source's stderr, the machine, or zai before claude:\n%s", text)
	}
	if got := h.called("Limits"); len(got) != 3 {
		t.Fatalf("Limits %v", got)
	}

	// An unchanged redraw keeps its buttons' tokens: Telegram says it shows
	// it already, and the message keeps the buttons it carries.
	data := h.button("Refresh")
	if got := h.tapAs(userID, msg, data); got != "Up to date" {
		t.Fatalf("refresh: %q", got)
	}
	if got := h.tapAs(userID, msg, data); got != "Up to date" {
		t.Fatalf("refresh after not modified: %q", got)
	}
}

func TestLimitRowsSplitsGroupedWindowsIntoSections(t *testing.T) {
	if providerRank("agy") != providerRank("antigravity") {
		t.Fatal("agy lost its rank")
	}
	h := newHarness(t, nil)
	pct := func(v float64) *float64 { return &v }
	grouped := []yard.LimitWindow{ // Weekly first: 5h must still come first
		{Label: "Gemini Models - Weekly", UsedPercent: pct(0)},
		{Label: "Gemini Models - 5h", UsedPercent: pct(1)},
		{Label: "Claude and GPT models - Weekly", UsedPercent: pct(0)},
		{Label: "Claude and GPT models - 5h", UsedPercent: pct(0)},
	}
	plain := []yard.LimitWindow{
		{Label: "5h", UsedPercent: pct(24)},
		{Label: "Weekly", UsedPercent: pct(95)},
	}
	for _, c := range []struct {
		name, rowName, provider, plan string
		windows                       []yard.LimitWindow
		heads, labels                 []string
	}{
		{"antigravity", "agy", "Antigravity", "Google AI Ultra", grouped,
			[]string{"Antigravity · Gemini (Google AI Ultra)", "Antigravity · Claude & GPT"},
			[]string{"5h", "Weekly", "5h", "Weekly"}},
		{"group read", "agy · night", "Antigravity", "Google AI Ultra", grouped,
			[]string{"agy · night · Gemini (Google AI Ultra)", "agy · night · Claude & GPT"},
			[]string{"5h", "Weekly", "5h", "Weekly"}},
		{"plain provider", "claude", "", "max", plain,
			[]string{"claude (max)"},
			[]string{"5h", "Weekly"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := yard.ProviderLimits{Limits: &yard.LimitsReport{Provider: c.provider, Plan: c.plan, Windows: c.windows}}
			rows := h.s.limitRows(c.rowName, p, false)
			if strings.Contains(strings.Join(rows, "\n"), "…") {
				t.Fatalf("truncated:\n%s", strings.Join(rows, "\n"))
			}
			var heads, labels []string
			for _, r := range rows { // every window row carries a percent; headings do not
				if strings.Contains(r, "%") {
					labels = append(labels, strings.TrimSpace(string([]rune(r)[2:12])))
				} else {
					heads = append(heads, r)
				}
			}
			if !slices.Equal(heads, c.heads) || !slices.Equal(labels, c.labels) {
				t.Fatalf("heads %q labels %q", heads, labels)
			}
		})
	}
}

func TestViewTextFitsOneMessage(t *testing.T) {
	v := view{}
	for range 300 {
		v.lines = append(v.lines, "• <code>"+strings.Repeat("я", 30)+"</code> 🟢")
	}
	got := v.text()
	vis, err := tg.VisibleText(got)
	if err != nil || tg.UTF16Len(vis) > tg.MaxTextUnits || !strings.HasSuffix(got, "\n…") {
		t.Fatalf("%d visible units, err %v", tg.UTF16Len(vis), err)
	}
	if got := span(26*time.Hour + 30*time.Minute); got != "1d2h" {
		t.Fatalf("span %q", got)
	}
}
