package hubs

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/store"
	"yardr-tg/internal/testutil"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

func TestSidingCardRecordsFailureAfterCancellation(t *testing.T) {
	h := newHarness(t, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h.y.Handle("Flows", func(w http.ResponseWriter, _ *http.Request) { cancel(); w.WriteHeader(http.StatusBadGateway) })
	if _, _, err := h.s.SidingCard(ctx, SidingRequest{Key: "siding:1"}); err == nil {
		t.Fatal("siding unexpectedly sent")
	}
	if d, ok, err := h.st.Delivery(t.Context(), "siding:1"); err != nil || !ok || d.Status != store.DeliveryFailed {
		t.Fatalf("cancelled siding delivery: %+v, %t, %v", d, ok, err)
	}
}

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
		{"v1 nudge", userID, msg, "nudge:old", "That nudge button is out of date.", false},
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

func TestRetiredNudgeButtonsExpire(t *testing.T) {
	h := newHarness(t, nil)
	for _, verb := range []string{"yard.nudge", "nudge.list", "nudge.pick", "nudge.words", "nudge.send", "nudge.cancel"} {
		b := store.CardButton{Token: newToken(), ChatID: chatID, MessageID: 42, Verb: verb, CardID: "yardmaster", Guard: "crew"}
		if err := h.st.PutCardButtons(t.Context(), b.MessageID, []store.CardButton{b}, h.now); err != nil {
			t.Fatal(err)
		}
		if got := h.tapAs(userID, b.MessageID, Prefix+b.Token); got != "Button expired; refreshed" || h.y.Len() != 0 {
			t.Fatalf("%s: toast %q, yard calls %d", verb, got, h.y.Len())
		}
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
	if !served["yard"] || served["nudge"] || served["crew"] || served["quota"] || served["decide"] {
		t.Fatalf("served %v: /crew needs a switchable crew, a [[command]] keeps /quota", served)
	}
	if menu := h.s.MenuCommands(); len(menu) != 1 || menu[0].Command != "yard" {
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
	h.y.Result("Events", `[{"kind":"quota_wait","bead":"yt-1","data":{"stage":"decide","route_name":"Check artwork"}}]`)
	h.y.Result("ListSessions", []any{})
	h.y.Result("Bead", map[string]any{"notes": []any{map[string]any{"seq": 2, "author": "rev", "text": "<b>late</b>"},
		map[string]any{"seq": 1, "author": "a", "text": "early"}}})
	msg := h.command("yard", "waiting")
	h.contains(h.text(), "<code>yt-1</code> [held] Fix it (2h00m)", "No open asks.")
	if strings.Contains(h.text(), "yt-2") {
		t.Fatal("an open bead that waits on no one is listed")
	}
	h.tap(msg, "yt-1")
	h.contains(h.text(), "Latest note (rev)", "&lt;b&gt;late", "decide · open · held", "Route · Check artwork")
	h.y.Result("ListSessions", `[{"id":"s1","bead":"yt-1","state":"running"}]`)
	h.y.Refuse("SetHold", "conflict")
	if got := h.tap(msg, "Unhold"); got != "Bead changed; refreshed" {
		t.Fatalf("stale unhold: %q", got)
	}
	if labels := testutil.Labels(h.drawn().ReplyMarkup.InlineKeyboard); !slices.Contains(labels, "Release") || slices.Contains(labels, "Nudge") {
		t.Fatalf("live bead controls: %v", labels)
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
func TestActiveHoldsAndLiveTickets(t *testing.T) {
	h := newHarness(t, nil)
	t.Setenv("HOME", t.TempDir())
	dir := filepath.Join(os.Getenv("HOME"), ".yardr", "compute")
	for _, name := range []string{"grant.lock", "log.lock", "held/1-a", "waiting/b", "waiting/dead"} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if name == "held/1-a" || name == "waiting/b" {
			if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
				t.Fatal(err)
			}
			f.WriteString(`{"id":"live","extra":true}`)
		}
	}
	h.y.Result("ListSessions", `[{"bead":"yt-1","stage":"new","handle":{"nudge_stalled_at":"2026-12-03T09:57:00Z"}}]`)
	h.y.Result("Crew", `[{"name":"c","enabled":true,"state":"running","handle":{"nudge_stalled_at":"2026-12-03T09:58:00Z"}}]`)
	h.command("yard", "")
	h.contains(h.text(), "1 active · 1 waiting", "new · 🔴 Nudges on hold", "<code>c</code> · Nudges on hold")
}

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

// crewMember is the yardmaster as stock GetCrew answers it.
func crewMember(rev, state string) map[string]any {
	return map[string]any{"name": "yardmaster", "enabled": true, "state": state, "status": "idle", "revision": rev,
		"kind": "claude", "model": "opus", "config": map[string]any{"kind": "claude", "model": "opus", "prompt": "/p"},
		"context_pct": 40, "some_later_field": map[string]any{"x": 1}}
}

func TestCrewPickSavesViaPutCrewAndMailsHandoff(t *testing.T) {
	h := newHarness(t, nil)
	h.y.Result("GetCrew", crewMember("r1", "running"))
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

	h.y.Result("PutCrew", crewMember("r2", "running"))
	h.y.Result("Mail", map[string]any{})
	if got := h.tap(msg, "Sonnet"); got != "Saved Sonnet; handoff mail sent." {
		t.Fatalf("pick: %q", got)
	}
	puts := h.called("PutCrew")
	if len(puts) != 1 {
		t.Fatalf("PutCrew %v", puts)
	}
	h.contains(puts[0], `"model":"sonnet"`, `"kind":"claude"`, `"args":["--x"]`, `"prompt":"/p"`, `"some_later_field":{"x":1}`, `"nick"`)
	if mails := h.called("Mail"); len(mails) != 1 || !strings.Contains(mails[0], `"to":"yardmaster"`) || !strings.Contains(mails[0], "claude · sonnet") {
		t.Fatalf("Mail %v", mails)
	}

	// A stopped crew saves via PutCrew without sending handoff mail.
	h.y.Result("GetCrew", crewMember("r2", "stopped"))
	h.y.Result("PutCrew", crewMember("r3", "stopped"))
	if got := h.tap(msg, "Opus"); got != "Saved Opus; takes effect on next restart." {
		t.Fatalf("stopped pick: %q", got)
	}
	// A PutCrew refusal sends no handoff mail.
	h.y.Refuse("PutCrew", "error")
	if got := h.tap(msg, "Sonnet"); got != "Switch refused." {
		t.Fatalf("refused pick: %q", got)
	}
	if len(h.called("Mail")) != 1 {
		t.Fatalf("unexpected extra Mail: %v", h.called("Mail"))
	}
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

func TestQuotaAlertFiresOncePerResetCycle(t *testing.T) {
	h := newHarness(t, func(c *config.Config) {
		c.Yardr.Quota = &config.Quota{Timeout: 5, AlertPct: 98, AlertInterval: 300}
	})
	limits := func(used float64, resets string) {
		w := map[string]any{"label": "Weekly", "used_percent": used}
		if resets != "" {
			w["resets_at"] = resets
		}
		h.y.Result("Limits", map[string]any{
			"limits":  []any{map[string]any{"provider": "codex", "limits": map[string]any{"windows": []any{w}}}},
			"sources": []any{map[string]any{"source": "machine", "limits": map[string]any{"windows": []any{map[string]any{"label": "load", "used_percent": 99.9}}}}}})
	}
	sent := func() int { return len(h.tg.Called("sendMessage")) }
	limits(98, "2026-12-10T07:40:00Z")
	h.s.checkQuotaAlerts(h.ctx())
	if sent() != 1 { // the machine at 99.9% stays silent
		t.Fatalf("trigger: %d messages", sent())
	}
	first := h.tg.Called("sendMessage")[0].Params
	if first.ChatID != chatID || first.ParseMode != tg.ParseModeHTML {
		t.Fatalf("alert to %d as %q", first.ChatID, first.ParseMode)
	}
	h.contains(first.Text, "<code>codex</code>", "Weekly", "98%", "Thu 12:40")
	h.s.checkQuotaAlerts(h.ctx())
	if sent() != 1 {
		t.Fatalf("same cycle: %d messages", sent())
	}
	limits(97.9, "2026-12-10T07:40:00Z")
	h.s.checkQuotaAlerts(h.ctx())
	limits(99, "2026-12-17T07:40:00Z") // the window reset: re-arms
	h.s.checkQuotaAlerts(h.ctx())
	if sent() != 2 {
		t.Fatalf("re-arm: %d messages", sent())
	}
	limits(98, "") // without resets_at: once a day
	h.s.checkQuotaAlerts(h.ctx())
	h.s.checkQuotaAlerts(h.ctx())
	if sent() != 3 {
		t.Fatalf("no reset: %d messages", sent())
	}
	limits(98, "2026-12-03T00:00:02Z") // the reset range crosses the ledger's date-only key
	h.s.checkQuotaAlerts(h.ctx())
	if sent() != 4 {
		t.Fatalf("dated reset: %d messages", sent())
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
