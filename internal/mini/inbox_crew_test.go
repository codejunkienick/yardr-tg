package mini

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/testutil"
	"yardr-tg/internal/yard"
)

func TestIsSystemNotificationNoise(t *testing.T) {
	for _, tc := range []struct {
		kind, reason string
		noise        bool
	}{
		{"crew_handoff", "", true}, {"handoff", "", true}, {"crew_whatever", "", true},
		{"session_idle", "", true}, {"heartbeat", "", true}, {"quota_wait", "", true},
		{"noted", "handoff", true},
		{"install_failed", "", false}, {"gave_up", "", false}, {"session_harness_error", "", false},
		{"hook", "", false}, {"noted", "mentioned", false}, {"closed", "sub", false}, {"brand_new", "", false},
	} {
		if got := isSystemNotificationNoise(yard.Notification{Kind: tc.kind, Reason: tc.reason}); got != tc.noise {
			t.Errorf("kind=%q reason=%q: noise=%v want %v", tc.kind, tc.reason, got, tc.noise)
		}
	}
	base := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	items, _ := projectNotificationsWithHooks([]yard.Notification{
		{Seq: 1, At: base, Source: "yardr", Kind: "crew_handoff", Title: "noise"},
		{Seq: 2, At: base, Source: "yardr", Kind: "install_failed", Title: "keep"},
	}, inboxHooksResult{}, func(string) bool { return false })
	if len(items) != 1 || items[0].Key != "notice:2" {
		t.Fatalf("items=%+v", items)
	}
}

func TestMiniInboxCrewScope(t *testing.T) {
	base := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	ev := func(seq uint64, actor string, data map[string]any) yard.Event {
		raw, _ := json.Marshal(data)
		return yard.Event{Seq: seq, Kind: "mail", Actor: actor, At: base.Add(time.Duration(seq) * time.Minute), Data: raw}
	}
	y := testutil.NewYard(t)
	y.Result("EventsOfKind", []yard.Event{
		ev(1, "yor", map[string]any{"to": "yardmaster", "text": "local to crew: see https://github.com/org/repo and /home/nick/bridge.toml"}),
		ev(2, "quartermaster@imd", map[string]any{"to": "yardmaster", "from": "quartermaster", "from_peer": "imd", "text": "peer to crew"}),
		ev(3, "yor", map[string]any{"to": "stranger", "text": "not crew"}),
		ev(4, "yor", map[string]any{"to": "yardmaster", "to_peer": "imd", "text": "outgoing"}),
		ev(5, "yard", map[string]any{"to": "yardmaster", "text": "system mail"}),
		ev(6, "yor", map[string]any{"to": "yardmaster", "text": "leak BOT_TOKEN=xyz"}),
		ev(7, "yor", map[string]any{"to": "nick", "to_user": true, "text": "to a user"}),
		ev(8, "yor", map[string]any{"to": "ops/.config/bridge.toml", "text": "path recipient"}),
	})
	y.Result("Crew", []yard.CrewMember{{Name: "yardmaster"}, {Name: "ops/.config/bridge.toml"}})
	s, auth := newInboxServer(t, y, "nick", config.CardFilter{})

	if w := miniReq(s, "GET", "/mini/api/inbox?scope=bogus", auth, ""); w.Code != 400 {
		t.Fatalf("bogus scope status=%d", w.Code)
	}
	w := miniReq(s, "GET", "/mini/api/inbox?scope=crew", auth, "")
	if w.Code != 200 {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "xyz") {
		t.Fatalf("secret leaked: %s", w.Body.String())
	}
	var got inboxResponse
	must0(t, json.Unmarshal(w.Body.Bytes(), &got))
	want := []string{
		`crewmail:8 internal yor ops/.config/bridge.toml false "path recipient"`, `crewmail:6 internal yor yardmaster true ""`, `crewmail:2 external quartermaster@imd yardmaster false "peer to crew"`, `crewmail:1 internal yor yardmaster false "local to crew: see https://github.com/org/repo and /home/nick/bridge.toml"`,
	}
	var rows []string
	for _, it := range got.Items {
		rows = append(rows, fmt.Sprintf("%s %s %s %s %v %q", it.Key, it.Origin, it.Sender, it.To, it.Hidden, it.Excerpt))
	}
	if !slices.Equal(rows, want) {
		t.Fatalf("rows=%q", rows)
	}

	y2 := testutil.NewYard(t)
	y2.Result("EventsOfKind", []yard.Event{})
	y2.Refuse("Crew", "internal")
	s2, auth2 := newInboxServer(t, y2, "nick", config.CardFilter{})
	if w := miniReq(s2, "GET", "/mini/api/inbox?scope=crew", auth2, ""); w.Code != 503 {
		t.Fatalf("outage status=%d", w.Code)
	}
}
