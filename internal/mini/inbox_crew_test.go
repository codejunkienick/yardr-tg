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
		{"install_failed", "", false}, {"gave_up", "", false}, {"crew_gave_up", "", false},
		{"session_harness_error", "", false},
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
	y := testutil.NewYard(t)
	y.Result("EventsOfKind", []yard.Event{
		mailEv(1, "yor", `{"to":"yardmaster","text":"local to crew: see https://github.com/org/repo and /home/nick/bridge.toml"}`),
		mailEv(2, "quartermaster@imd", `{"to":"yardmaster","from":"quartermaster","from_peer":"imd","text":"peer to crew"}`),
		mailEv(3, "yor", `{"to":"stranger","text":"not crew"}`), mailEv(4, "yor", `{"to":"yardmaster","to_peer":"imd","text":"outgoing"}`),
		mailEv(5, "yard", `{"to":"yardmaster","text":"system mail"}`), mailEv(6, "yor", `{"to":"yardmaster","text":"leak BOT_TOKEN=xyz"}`),
		mailEv(7, "yor", `{"to":"nick","to_user":true,"text":"to a user"}`), mailEv(8, "yor", `{"to":"ops/.config/bridge.toml","text":"path recipient"}`),
		mailEv(9, "yardmaster", `{"to":"qm","to_peer":"imd","to_member":"quartermaster","text":"use quiet coast"}`),
		mailEv(10, "qm@imd", `{"to":"yardmaster","from":"qm","from_peer":"imd","sender":"quartermaster","text":"crop ok","answered":9}`),
		mailEv(11, "art@east", `{"to":"design","from":"art","from_peer":"east","from_member":"art","as":"artist","text":"exports ready"}`),
		mailEv(12, "yardmaster", `{"to":"secretary","text":"digest"}`), mailEv(12, "yardmaster", `{"to":"secretary","text":"digest"}`),
		mailEv(13, "secretary", `{"to":"yardmaster","text":"done","answered":12}`), mailEv(14, "yardmaster", `{"to":"nick","to_user":true,"text":"to op"}`),
		mailEv(15, "yardmaster", `{"to":"yor","to_user":true,"text":"another user's inbox"}`),
		mailEv(16, "yardmaster", `{"to":"bob","to_peer":"imd","to_member":"","text":"unbound"}`),
		mailEv(17, "yardmaster", `{"to":"qm","to_peer":"imd","to_member":"quartermaster","text":"check again"}`),
		mailEv(18, "evil@imd", `{"to":"nobody","from":"evil","from_peer":"imd","sender":"evil","as":"yardmaster","text":"as crew"}`),
		// north was replaced after #20 under the same name; south was west until #23.
		mailEv(19, "ann@north", `{"to":"design","from":"ann","from_peer":"north","from_member":"ann","as":"artist","text":"old link"}`),
		mailEv(21, "design", `{"to":"ann","to_peer":"north","to_member":"ann","text":"new link"}`),
		mailEv(22, "bo@west", `{"to":"design","from":"bo","from_peer":"west","from_member":"bo","text":"before rename"}`),
		mailEv(24, "design", `{"to":"bo","to_peer":"south","to_member":"bo","text":"after rename"}`),
	})
	y.Result("Peers", []yard.Peer{{Name: "imd", Key: "k1"}, {Name: "east", Key: "k2"}, {Name: "north", Key: "k3", Since: 20}, {Name: "south", Key: "k4", Was: []yard.PeerWas{{Name: "west", Until: 23}}}})
	y.Result("Crew", []yard.CrewMember{{Name: "yardmaster"}, {Name: "ops/.config/bridge.toml"}, {Name: "design"}, {Name: "secretary"}})
	s, auth := newInboxServer(t, y, "nick", config.CardFilter{})

	if w := miniReq(s, "GET", "/mini/api/inbox?scope=bogus", auth, ""); w.Code != 400 {
		t.Fatalf("bogus scope status=%d", w.Code)
	}
	w := miniReq(s, "GET", "/mini/api/inbox?scope=crew", auth, "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "xyz") {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var got inboxResponse
	must0(t, json.Unmarshal(w.Body.Bytes(), &got))
	var rows []string
	for _, it := range got.Items {
		row := fmt.Sprintf("%s %s %q", it.Origin, it.Sender, it.Excerpt)
		if tp := it.Topic; tp != nil {
			row = fmt.Sprintf("%s %s↔%s", row, tp.A, tp.B)
			for _, m := range tp.Messages {
				row += fmt.Sprintf(" [%s %s→%s %v %s %q %v %s]", m.Seq, m.From, m.To, m.FromA, m.Origin, m.As, m.Hidden, m.ReplyTo)
			}
		} else {
			row = it.Key + " " + row + " " + it.To
		}
		rows = append(rows, row)
	}
	want := []string{
		`external design "after rename" design↔bo@south [22 bo@west→design false external "" false ] [24 design→bo@south true internal "" false ]`,
		`external design "new link" design↔ann@north [21 design→ann@north true internal "" false ]`,
		`crewmail:19 external ann@north "old link" design`,
		`external yardmaster "check again" yardmaster↔quartermaster@imd [9 yardmaster→qm@imd true internal "" false ] [10 qm@imd→yardmaster false external "" false 9] [17 yardmaster→qm@imd true internal "" false ]`,
		`internal yardmaster "to op" nick↔yardmaster [14 yardmaster→nick false internal "" false ]`,
		`internal secretary "done" secretary↔yardmaster [12 yardmaster→secretary false internal "" false ] [13 secretary→yardmaster true internal "" false 12]`,
		`external art@east "exports ready" design↔art@east [11 art@east→design false external "artist" false ]`,
		`internal yor "path recipient" ops/.config/bridge.toml↔yor [8 yor→ops/.config/bridge.toml false internal "" false ]`,
		`internal yor "" yardmaster↔yor [1 yor→yardmaster false internal "" false ] [6 yor→yardmaster false internal "" true ]`,
		`crewmail:2 external quartermaster@imd "peer to crew" yardmaster`,
	}
	if !slices.Equal(rows, want) {
		t.Fatalf("rows=\n%s", strings.Join(rows, "\n"))
	}

	y2 := testutil.NewYard(t)
	y2.Result("EventsOfKind", []yard.Event{})
	y2.Refuse("Crew", "internal")
	s2, auth2 := newInboxServer(t, y2, "nick", config.CardFilter{})
	if w := miniReq(s2, "GET", "/mini/api/inbox?scope=crew", auth2, ""); w.Code != 503 {
		t.Fatalf("outage status=%d", w.Code)
	}
}

func TestProjectCrewMailPeerTrustAndYardFailures(t *testing.T) {
	roster := map[string]bool{"yardmaster": true, "design": true}
	links := peerLinks([]yard.Peer{{Name: "imd", Key: "k1"}, {Name: "east", Key: "k2"}, {Name: "north", Key: "k3", Since: 20}})
	noSecret := func(string) bool { return false }
	for _, tc := range []struct {
		ev         yard.Event
		keep       bool
		sender, as string
	}{
		{mailEv(11, "art@east", `{"to":"design","from":"art","from_peer":"east","from_member":"art","as":"artist","text":"exports ready"}`), true, "art@east", "artist"},
		{mailEv(19, "ann@north", `{"to":"design","from":"ann","from_peer":"north","from_member":"ann","as":"artist","text":"old link"}`), true, "ann@north", ""},
		{mailEv(10, "qm@imd", `{"to":"yardmaster","from":"qm","from_peer":"imd","sender":"quartermaster","text":"crop ok"}`), true, "qm@imd", ""},
		{mailEv(20, "yard", `{"to":"yardmaster","refused_from":"imd","text":"mail from yor@imd was refused: over the hour"}`), true, "yard", ""},
		{mailEv(21, "yard", `{"to":"yardmaster","undelivered":"m1","text":"your mail to qm@imd was not delivered: refused"}`), true, "yard", ""},
		{mailEv(22, "yard", `{"to":"yardmaster","not_taken":"abc","of":"m1","text":"the file of your mail was not taken: refused"}`), true, "yard", ""},
		{mailEv(23, "yard", `{"to":"yardmaster","text":"the linked yard west is called south here now"}`), false, "", ""},
		{mailEv(24, "yard", `{"to":"yardmaster","text":"system mail"}`), false, "", ""},
		{mailEv(25, "yard", `{"to":"stranger","refused_from":"imd","text":"refused"}`), false, "", ""},
		{mailEv(26, "yard", `{"to":"nick","to_user":true,"refused_from":"imd","text":"refused"}`), false, "", ""},
	} {
		item, ok := projectCrewMail(tc.ev, roster, links, "nick", noSecret)
		if ok != tc.keep || (ok && (item.Sender != tc.sender || item.As != tc.as)) {
			t.Errorf("seq=%d: ok=%v sender=%q as=%q want ok=%v sender=%q as=%q", tc.ev.Seq, ok, item.Sender, item.As, tc.keep, tc.sender, tc.as)
		}
	}
}
