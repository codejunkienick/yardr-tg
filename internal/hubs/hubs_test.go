package hubs

import (
	"strings"
	"testing"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/tg"
)

func TestTapIsTheOperatorsOnTheMessageDrawn(t *testing.T) {
	h := newHarness(t, nil)
	h.y.result("Depots", []any{})
	msg := h.command("yard", "")
	data := h.button("Waiting")
	before := len(h.y.calls)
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
		if got != c.want || (len(h.y.calls) > before) != c.readsYard {
			t.Errorf("%s: toast %q, yard read %v", c.name, got, len(h.y.calls) > before)
		}
	}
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
	h.y.result("Cards", []any{})
	bead := map[string]any{"id": "yt-1", "title": "Fix it", "stage": "decide", "status": "open", "hold": true,
		"revision": "r1", "labels": []string{}, "updated_at": "2026-12-03T08:00:00Z"}
	h.y.result("ListBeads", []any{bead, map[string]any{"id": "yt-2", "stage": "new", "status": "open"}})
	h.y.result("GetBead", bead)
	h.y.result("ListSessions", []any{})
	h.y.result("Bead", map[string]any{"notes": []any{map[string]any{"seq": 2, "author": "rev", "text": "<b>late</b>"},
		map[string]any{"seq": 1, "author": "a", "text": "early"}}})
	msg := h.command("yard", "waiting")
	h.contains(h.text(), "<code>yt-1</code> [held] Fix it (2h00m)", "No open asks.")
	if strings.Contains(h.text(), "yt-2") {
		t.Fatal("an open bead that waits on no one is listed")
	}
	h.tap(msg, "yt-1")
	h.contains(h.text(), "Latest note (rev)", "&lt;b&gt;late", "decide · open · held")
	h.y.set("SetHold", func(string) answer { return answer{code: "conflict"} })
	if got := h.tap(msg, "Unhold"); got != "Bead changed; refreshed" {
		t.Fatalf("stale unhold: %q", got)
	}
	if got := h.y.called("SetHold"); len(got) != 1 || got[0] != `["yt-1",false,{"revision":"r1"},"nick"]` {
		t.Fatalf("SetHold %v", got)
	}
	h.y.result("SetHold", bead)
	if got := h.tap(msg, "Unhold"); got != "Bead unheld" {
		t.Fatalf("unhold: %q", got)
	}

	// Cancel takes a second tap within a minute.
	h.y.result("CloseBead", bead)
	h.tap(msg, "Cancel")
	h.contains(h.text(), "Cancel bead yt-1?")
	h.now = h.now.Add(cancelFor)
	if got := h.tap(msg, "Confirm cancel"); got != "Confirmation expired; refreshed" || len(h.y.called("CloseBead")) != 0 {
		t.Fatalf("expired confirm: %q, %v", got, h.y.called("CloseBead"))
	}
	h.tap(msg, "Cancel")
	if got := h.tap(msg, "Confirm cancel"); got != "Bead cancelled" {
		t.Fatalf("confirm: %q", got)
	}
	if got := h.y.called("CloseBead"); len(got) != 1 || !strings.Contains(got[0], `"r1"`) || !strings.Contains(got[0], cancelReason) {
		t.Fatalf("CloseBead %v", got)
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
	h.y.result("CrewSwitchCapabilities", map[string]any{"crew_handoff_switch": 1})
	h.y.result("GetCrew", crewMember("r1", "g1", nil))
	msg := h.command("crew", "")
	h.contains(h.text(), "yardmaster: claude · opus · ctx 40%")
	h.tap(msg, "yardmaster")
	h.contains(h.text(), "Current: claude · opus")
	h.button("✓ Opus")

	h.y.result("GetCrew", crewMember("r2", "g2", nil))
	h.y.set("RequestCrewSwitch", func(body string) answer {
		return answer{result: map[string]any{"request_id": "x", "operation": map[string]any{"id": "op1"}}}
	})
	if got := h.tap(msg, "Sonnet"); got != "Switch requested; please wait for the handoff." {
		t.Fatalf("pick: %q", got)
	}
	reqs := h.y.called("RequestCrewSwitch")
	if len(reqs) != 1 {
		t.Fatalf("RequestCrewSwitch %v", reqs)
	}
	h.contains(reqs[0], `"revision":"r2"`, `"session_generation":"g2"`, `"args":["--x"]`, `"wait_seconds":600`,
		`"request_id":"tg-switch-`, `"actor":"nick"`)

	// A switch the yard holds unresolved refuses another pick, and offers Force.
	h.y.result("GetCrew", crewMember("r3", "g2", map[string]any{"id": "op1", "generation": "og", "mode": "handoff",
		"state": "waiting", "unresolved": true, "target": map[string]any{"kind": "claude", "model": "sonnet"}}))
	if got := h.tap(msg, "Opus"); got != "A switch is already pending; a different pick is refused." {
		t.Fatalf("second pick: %q", got)
	}
	h.y.result("ForceCrewSwitch", map[string]any{"existing": true, "operation": map[string]any{"id": "op1", "mode": "force"}})
	if got := h.tap(msg, "Force apply"); got != "That tap is already recorded; nothing retried." {
		t.Fatalf("force: %q", got)
	}
	if got := h.y.called("ForceCrewSwitch"); len(got) != 1 || !strings.Contains(got[0], `"generation":"og","operation_id":"op1"`) {
		t.Fatalf("ForceCrewSwitch %v", got)
	}
	if len(h.y.called("RequestCrewSwitch")) != 1 {
		t.Fatal("a pick under a pending switch was asked of the yard")
	}
}

func TestNudgeByButtonAndReply(t *testing.T) {
	h := newHarness(t, nil)
	h.y.result("Crew", []any{crewMember("r", "g", nil)})
	h.y.result("GetCrew", crewMember("r", "g", nil))
	h.y.result("ListSessions", []any{map[string]any{"id": "s1", "bead": "yt-1", "stage": "new", "kind": "claude",
		"state": "running", "started_at": "2026-12-03T09:00:00Z"}})
	h.y.result("NudgeSession", map[string]any{"id": "n1", "state": "asked"})
	msg := h.command("nudge", "")
	h.button("yardmaster · idle")
	h.tap(msg, "yt-1 · new · claude")
	h.contains(h.text(), "Nudge session s1?")
	if got := h.tap(msg, "Send default"); got != "Nudge requested; waiting for the daemon." {
		t.Fatalf("send: %q", got)
	}
	if got := h.y.called("NudgeSession"); len(got) != 1 || got[0] !=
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
		return handled, h.bot.sent[len(h.bot.sent)-1].Text
	}
	if handled, _ := reply(card+100, "go on"); handled {
		t.Fatal("a reply to no nudge card was taken")
	}
	if _, notice := reply(card, "go\x07on"); notice != "Words are one line with no control characters. Nothing nudged." {
		t.Fatalf("control words: %q", notice)
	}
	h.y.set("NudgeSession", func(string) answer { return answer{code: "conflict"} })
	if _, notice := reply(card, "go on"); notice != "Another nudge stands already; nothing nudged." {
		t.Fatalf("standing: %q", notice)
	}
	got := h.y.called("NudgeSession")
	if len(got) != 2 || !strings.Contains(got[1], `"target":"yardmaster","text":"go on"`) {
		t.Fatalf("NudgeSession %v", got)
	}
}

func TestQuotaRendersTheYardsLimitsInTheTimezone(t *testing.T) {
	h := newHarness(t, func(c *config.Config) {
		c.Yardr.Quota = &config.Quota{Timeout: 5, Groups: []string{"night"}, MachineLogin: true}
	})
	h.y.set("Limits", func(body string) answer {
		if strings.Contains(body, `"group":"night"`) {
			return answer{code: "not-found"}
		}
		return answer{result: map[string]any{
			"limits": []any{
				map[string]any{"provider": "zai", "limits_unknown": "its stderr ended: SECRET"},
				map[string]any{"provider": "claude", "limits": map[string]any{"plan": "max", "windows": []any{
					map[string]any{"label": "5h", "used_percent": 24, "target_percent": 40, "resets_at": "2026-12-03T12:10:00Z"},
					map[string]any{"label": "Weekly", "used_percent": 95, "resets_at": "2026-12-07T04:00:00Z"}}}}},
			"sources":  []any{map[string]any{"source": "machine", "limits": map[string]any{"windows": []any{map[string]any{"label": "load"}}}}},
			"unmapped": []string{"grok"}, "future": true}}
	})
	msg := h.command("quota", "")
	text := h.text()
	h.contains(text, "claude (max)\n🟢 5h          24%  17:10  2h10m", "🔴 Weekly      95%  Mon 09:00  3d18h",
		"⚪ limits unknown for zai", "not asked: grok", "⚪ night: quota unavailable: yardr read failed")
	if strings.Contains(text, "SECRET") || strings.Contains(text, "load") || strings.Index(text, "claude") > strings.Index(text, "zai") {
		t.Fatalf("quota shows a source's stderr, the machine, or zai before claude:\n%s", text)
	}
	if got := h.y.called("Limits"); len(got) != 2 {
		t.Fatalf("Limits %v", got)
	}

	// Telegram showing it already keeps the buttons it carries.
	data := h.button("Refresh")
	h.bot.notModified = true
	if got := h.tapAs(userID, msg, data); got != "Up to date" {
		t.Fatalf("refresh: %q", got)
	}
	if got := h.tapAs(userID, msg, data); got != "Up to date" {
		t.Fatalf("refresh after not modified: %q", got)
	}
}

func TestViewTextFitsOneMessage(t *testing.T) {
	v := view{}
	for range 300 {
		v.lines = append(v.lines, "• <code>"+strings.Repeat("я", 30)+"</code> 🟢")
	}
	if got := v.text(); tg.UTF16Len(got) > tg.MaxTextUnits || !strings.HasSuffix(got, "\n…") {
		t.Fatalf("%d units", tg.UTF16Len(got))
	}
	if got := span(26*time.Hour + 30*time.Minute); got != "1d2h" {
		t.Fatalf("span %q", got)
	}
}
