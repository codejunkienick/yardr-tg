package mini

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/testutil"
)

func TestMiniCrewRoster(t *testing.T) {
	y := testutil.NewYard(t)
	s, auth := newInboxServer(t, y, "nick", config.CardFilter{})
	if w := miniReq(s, "GET", "/mini/api/crew", "", ""); w.Code != 403 || y.Len() != 0 {
		t.Fatalf("unauth status=%d calls=%d", w.Code, y.Len())
	}
	nilYard, nilAuth := newInboxServer(t, nil, "nick", config.CardFilter{})
	y.Refuse("Crew", "error")
	if a, b := miniReq(nilYard, "GET", "/mini/api/crew", nilAuth, ""), miniReq(s, "GET", "/mini/api/crew", auth, ""); a.Code != 503 || b.Code != 503 || b.Body.String() != `{"error":"yard unavailable"}` {
		t.Fatalf("outage status=%d/%d body=%s", a.Code, b.Code, b.Body.String())
	}
	at := func(m int) string { return fmt.Sprintf(`"2026-12-12T10:%02d:00Z"`, m) }
	y.Result("Crew", `[`+
		`{"name":"yardmaster","enabled":true,"state":"running","status":"working","session_generation":"g1","started_at":`+at(0)+`,"launch":{"model":"opus"},"model":"sonnet","context_pct":0,"context_at":`+at(5)+`,"config":{"token":"cfg-private"},"dir":"/home/nick/private","handle":{"agent":"ym-agent","pane":"p1","nudge_stalled_at":"2026-12-12T10:02:00Z"},"identities":{"tg":{"id":"x"}},"conversations":{"nick":{"state":"running"}},"future":{"x":1}},`+
		`{"name":"secretary","enabled":true,"state":"running","status":"blocked","session_generation":"g2","started_at":`+at(10)+`,"model":"/opt/models/m.gguf","handle":{"agent":"se","pane":"p2"},"login_screen":true,"login_led":true,"context_pct":40,"context_at":`+at(5)+`},`+
		`{"name":"makima","enabled":true,"state":"running","status":"thinking","model":"BOT_TOKEN=qqz"},`+
		`{"name":"archivist","enabled":true,"state":"stopped","model":"sonnet","session_generation":"g0","context_pct":30,"context_at":`+at(1)+`},`+
		`{"name":"off","enabled":false,"state":"failed"},{"name":"paused","enabled":false,"state":"running","session_generation":"g3","handle":{"agent":"pa","pane":"p3"}},{"name":"odd","enabled":true,"state":"paused"},`+
		`{"name":"BOT_TOKEN=xyz"},{"name":""},{"name":"bad‮name"},{"name":"secretary","state":"running"}]`)
	w := miniReq(s, "GET", "/mini/api/crew", auth, "")
	body := w.Body.String()
	var got crewResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || !got.Partial || got.Limited || len(y.Called("Crew")) != 2 || y.Len() != 2 {
		t.Fatalf("status=%d calls=%d body=%s", w.Code, y.Len(), body)
	}
	for _, leak := range []string{"cfg-private", "/home/nick/private", "p1", "identities", "conversations", "future", "g1", "ym-agent", "xyz", "qqz"} {
		if strings.Contains(body, leak) {
			t.Fatalf("leaked %q: %s", leak, body)
		}
	}
	var rows []string
	for _, m := range got.Members {
		ctx := "-"
		if m.ContextPct != nil {
			ctx = fmt.Sprint(*m.ContextPct)
		}
		rows = append(rows, fmt.Sprintf("%s %v %s %s %s/%s ctx=%s started=%v key=%v", m.Name, m.Enabled, m.State, m.Status, m.Model, m.ModelSource, ctx, m.StartedAt != nil, len(m.LineKey) == 32))
	}
	want := "yardmaster true running working opus/live ctx=0 started=true key=true|" +
		"secretary true running blocked /opt/models/m.gguf/configured ctx=- started=true key=false|" +
		"makima true running unknown / ctx=- started=false key=false|" +
		"archivist true stopped  sonnet/configured ctx=- started=false key=false|" +
		"off false failed  / ctx=- started=false key=false|paused false running unknown / ctx=- started=false key=false|odd true unknown  / ctx=- started=false key=false"
	if !got.Members[0].NudgeStalled || !got.Members[1].LoginScreen || !got.Members[1].LoginLed || strings.Contains(body, "nudge_stalled_at") {
		t.Fatal("crew hold/login projection")
	}
	if g := strings.Join(rows, "|"); g != want || got.Members[0].LineKey != s.lineKey("yardmaster", "g1") || s.lineKey("yardmaster", "g1") == s.lineKey("yardmaster", "g2") {
		t.Fatalf("rows:\n%s\nwant:\n%s", g, want)
	}
	many := make([]map[string]any, crewLimit+1)
	for i := range many {
		many[i] = map[string]any{"name": fmt.Sprintf("c%d", i), "state": "stopped"}
	}
	y.Result("Crew", many)
	if w := miniReq(s, "GET", "/mini/api/crew", auth, ""); json.Unmarshal(w.Body.Bytes(), &got) != nil || !got.Limited || got.Partial || len(got.Members) != crewLimit {
		t.Fatalf("limit body=%s", w.Body.String())
	}
	if len(y.OpenedAfter()) != 0 || len(y.Called("Crew")) != y.Len() {
		t.Fatalf("opened streams %v or extra RPCs %d", y.OpenedAfter(), y.Len())
	}
}

// TestMiniCrewScreen walks the line screen read: refusals before any RPC,
// the one eligible line by its key, the collision probe around the read,
// the recheck that discards a rotated line, and generic failures.
func TestMiniCrewScreen(t *testing.T) {
	y := testutil.NewYard(t)
	s, auth := newInboxServer(t, y, "nick", config.CardFilter{})
	line := func(name, gen, extra string) string {
		return `{"name":"` + name + `","enabled":true,"state":"running","session_generation":"` + gen + `","handle":{"agent":"fy-` + name + `","pane":"w1:p1"}` + extra + `}`
	}
	ym := line("ym", "g1", "")
	y.Result("Crew", "["+ym+","+line("dup", "g1", "")+","+line("dup", "g1", "")+","+line("off", "g1", `,"enabled":false`)+","+
		line("bare", "g1", `,"handle":{"agent":"fy-bare","pane":""}`)+","+line("conv", "g1", `,"state":"stopped","conversations":{"nick":{"state":"running"}}`)+"]")
	y.Result("GetCrew", ym)
	y.Refuse("GetSession", "not-found")
	y.Result("SessionScreen", map[string]string{"screen": "\x1b[1mbuild ok\x1b[0m\nsee https://example.com/x /etc/yardr/a.toml\n\n"})
	key, url := s.lineKey("ym", "g1"), func(k string) string { return "/mini/api/crew/" + k + "/screen" }
	trail := func(n int) string {
		var m []string
		for _, c := range y.Called("Crew", "GetSession", "SessionScreen", "GetCrew")[n:] {
			m = append(m, c.Method)
		}
		return strings.Join(m, ",")
	}
	expired := signInitData(time.Date(2026, 12, 12, 10, 30, 0, 0, time.UTC), -2*time.Hour, `{"id":7}`, "")
	read := "Crew,GetSession,SessionScreen,GetCrew,GetSession"
	for _, tc := range []struct {
		name, method, path, auth string
		setup                    func()
		code                     int
		calls                    string
	}{
		{"unsigned", "GET", url(key), "", nil, 403, ""},
		{"expired", "GET", url(key), expired, nil, 403, ""},
		{"post", "POST", url(key), auth, nil, 404, ""},
		{"upper", "GET", url(strings.ToUpper(key)), auth, nil, 404, ""},
		{"encoded_slash", "GET", url(key[:16] + "%2F" + key[16:]), auth, nil, 404, ""},
		{"extra_segment", "GET", "/mini/api/crew/ym/" + key + "/screen", auth, nil, 404, ""},
		{"query", "GET", url(key) + "?session=s1", auth, nil, 404, ""},
		{"name", "GET", url("ym"), auth, nil, 404, ""},
		{"stale_generation", "GET", url(s.lineKey("ym", "g0")), auth, nil, 404, "Crew"},
		{"duplicate_name", "GET", url(s.lineKey("dup", "g1")), auth, nil, 404, "Crew"},
		{"disabled", "GET", url(s.lineKey("off", "g1")), auth, nil, 404, "Crew"},
		{"no_pane", "GET", url(s.lineKey("bare", "g1")), auth, nil, 404, "Crew"},
		{"conversation_only", "GET", url(s.lineKey("conv", "g1")), auth, nil, 404, "Crew"},
		{"ok", "GET", url(key), auth, nil, 200, read},
		{"id_collision", "GET", url(key), auth, func() { y.Result("GetSession", map[string]string{"id": "fy-ym"}) }, 503, "Crew,GetSession"},
		{"ambiguous_agent", "GET", url(key), auth, func() { y.Refuse("GetSession", "not-found"); y.Refuse("SessionScreen", "error") }, 503, "Crew,GetSession,SessionScreen"},
		{"screen_gone", "GET", url(key), auth, func() { y.Refuse("SessionScreen", "not-found") }, 404, "Crew,GetSession,SessionScreen"},
		{"handoff_during_read", "GET", url(key), auth, func() {
			y.Result("SessionScreen", map[string]string{"screen": "foreign"})
			y.Result("GetCrew", line("ym", "g2", ""))
		}, 404, "Crew,GetSession,SessionScreen,GetCrew"},
		{"pane_moved", "GET", url(key), auth, func() { y.Result("GetCrew", line("ym", "g1", `,"handle":{"agent":"fy-ym","pane":"w2:p9"}`)) }, 404, "Crew,GetSession,SessionScreen,GetCrew"},
		{"line_removed", "GET", url(key), auth, func() { y.Refuse("GetCrew", "not-found") }, 404, "Crew,GetSession,SessionScreen,GetCrew"},
		{"recheck_failed", "GET", url(key), auth, func() { y.Refuse("GetCrew", "error") }, 503, "Crew,GetSession,SessionScreen,GetCrew"},
		{"collision_after_read", "GET", url(key), auth, func() {
			y.Result("GetCrew", ym)
			n := 0
			y.Handle("GetSession", func(w http.ResponseWriter, _ *http.Request) {
				if n++; n == 1 {
					testutil.JSON(w, 200, testutil.Refusal("not-found", "x"))
					return
				}
				testutil.JSON(w, 200, map[string]any{"result": map[string]string{"id": "fy-ym"}})
			})
		}, 503, read},
		{"roster_failed", "GET", url(key), auth, func() { y.Refuse("Crew", "error") }, 503, "Crew"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.setup != nil {
				tc.setup()
			}
			n := len(y.Called("Crew", "GetSession", "SessionScreen", "GetCrew"))
			before := y.Len()
			w := miniReq(s, tc.method, tc.path, tc.auth, "")
			if got := trail(n); w.Code != tc.code || got != tc.calls || y.Len()-before != len(y.Called("Crew", "GetSession", "SessionScreen", "GetCrew"))-n {
				t.Fatalf("code=%d calls=%q all=%d body=%s", w.Code, got, y.Len()-before, w.Body)
			}
			if body := w.Body.String(); w.Code != 200 && (strings.Contains(body, "fy-") || strings.Contains(body, "foreign") || strings.Contains(body, "refused")) {
				t.Fatalf("leaked: %s", body)
			}
			if tc.name != "ok" {
				return
			}
			var got crewScreenResponse
			if json.Unmarshal(w.Body.Bytes(), &got) != nil || got != (crewScreenResponse{LineKey: key, Lines: "build ok\nsee https://example.com/x /etc/yardr/a.toml"}) ||
				w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), "fy-ym") {
				t.Fatalf("ok body=%s", w.Body)
			}
			if c := y.Called("SessionScreen", "GetSession"); c[len(c)-2].Body["session"] != "fy-ym" || c[len(c)-1].Raw != `["fy-ym"]` {
				t.Fatalf("selectors %+v", c[len(c)-2:])
			}
		})
	}
	y.Result("Crew", "["+ym+"]")
	y.Refuse("GetSession", "not-found")
	y.Result("SessionScreen", map[string]string{"screen": "ok\nBOT_TOKEN=abc\n"})
	var hidden crewScreenResponse
	if w := miniReq(s, "GET", url(key), auth, ""); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &hidden) != nil || hidden != (crewScreenResponse{LineKey: key, Hidden: true}) {
		t.Fatalf("hidden body=%s", w.Body)
	}
	if nilYard, nilAuth := newInboxServer(t, nil, "nick", config.CardFilter{}); miniReq(nilYard, "GET", url(nilYard.lineKey("ym", "g1")), nilAuth, "").Code != 503 {
		t.Fatal("nil yard")
	}
}
