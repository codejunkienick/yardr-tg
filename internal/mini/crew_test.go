package mini

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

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
		`{"name":"yardmaster","enabled":true,"state":"running","status":"working","session_generation":"g1","started_at":`+at(0)+`,"launch":{"model":"opus"},"model":"sonnet","context_pct":0,"context_at":`+at(5)+`,"config":{"token":"cfg-private"},"dir":"/home/nick/private","handle":{"pane":"p1"},"identities":{"tg":{"id":"x"}},"conversations":{"nick":{"state":"running"}},"future":{"x":1}},`+
		`{"name":"secretary","enabled":true,"state":"running","status":"blocked","session_generation":"g2","started_at":`+at(10)+`,"model":"/opt/models/m.gguf","context_pct":40,"context_at":`+at(5)+`},`+
		`{"name":"makima","enabled":true,"state":"running","status":"thinking","model":"BOT_TOKEN=qqz"},`+
		`{"name":"archivist","enabled":true,"state":"stopped","model":"sonnet","session_generation":"g0","context_pct":30,"context_at":`+at(1)+`},`+
		`{"name":"off","enabled":false,"state":"failed"},{"name":"odd","enabled":true,"state":"paused"},`+
		`{"name":"BOT_TOKEN=xyz"},{"name":""},{"name":"bad‮name"},{"name":"yardmaster","state":"running"}]`)
	w := miniReq(s, "GET", "/mini/api/crew", auth, "")
	body := w.Body.String()
	var got crewResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || !got.Partial || got.Limited || len(y.Called("Crew")) != 2 || y.Len() != 2 {
		t.Fatalf("status=%d calls=%d body=%s", w.Code, y.Len(), body)
	}
	for _, leak := range []string{"cfg-private", "/home/nick/private", "p1", "identities", "conversations", "future", "g1", "xyz", "qqz"} {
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
		"secretary true running blocked /opt/models/m.gguf/configured ctx=- started=true key=true|" +
		"makima true running unknown / ctx=- started=false key=false|" +
		"archivist true stopped  sonnet/configured ctx=- started=false key=false|" +
		"off false failed  / ctx=- started=false key=false|odd true unknown  / ctx=- started=false key=false"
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
