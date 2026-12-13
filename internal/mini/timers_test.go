package mini

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"yardr-tg/internal/config"
	"yardr-tg/internal/testutil"
)

func TestMiniTimers(t *testing.T) {
	y := testutil.NewYard(t)
	s, auth := newInboxServer(t, y, "nick", config.CardFilter{})
	if a, b := miniReq(s, "GET", "/mini/api/timers", "", ""), miniReq(s, "POST", "/mini/api/timers", auth, "{}"); a.Code != 403 || b.Code != 404 || y.Len() != 0 {
		t.Fatalf("unauth=%d post=%d calls=%d", a.Code, b.Code, y.Len())
	}
	nilYard, nilAuth := newInboxServer(t, nil, "nick", config.CardFilter{})
	// An older yard (no such method), null and a bad row are all one safe 503.
	for _, result := range []string{"", `null`, `[{"id":"t1","due":"BOT_TOKEN=sekrit"}]`} {
		if result != "" {
			y.Result("Timers", result)
		}
		a, b := miniReq(nilYard, "GET", "/mini/api/timers", nilAuth, ""), miniReq(s, "GET", "/mini/api/timers", auth, "")
		if a.Code != 503 || b.Code != 503 || b.Body.String() != `{"error":"yard unavailable"}` {
			t.Fatalf("%q: status=%d/%d body=%s", result, a.Code, b.Code, b.Body.String())
		}
	}
	row := func(id, by, to, extra string) string {
		return fmt.Sprintf(`{"id":%q,"by":%q,"to":%q,"due":"2026-12-13T1%c:00:00Z"%s}`, id, by, to, id[len(id)-1], extra)
	}
	reason := func(r string) string { b, _ := json.Marshal(r); return `,"reason":` + string(b) }
	long := strings.Repeat("a", timerReasonMax)
	y.Result("Timers", `[`+strings.Join([]string{
		row("t1", "yardmaster", "nick", `,"to_user":true,"every":"1d","ends":"2026-12-20T10:00:00Z","set_at":"2026-12-12T00:00:00Z","fired":3,"zz_future":{"x":1}`+reason("check /home/nick/x/notes.md and https://forge.example/pr/3")),
		row("t2", "secretary", "secretary", `,"every":"1h30m","unless":{"bead":"yd-1","stage":"review"}`+reason(long)),
		row("t3", "nick", "nick", `,"unless":{"bead":"yd-2"}`+reason("\x1b[1mbot_token\x1b[0m=abc")),
		row("t4", "nick", "nick", reason(long+" https://u:pw@host/x")),
		row("t5", "nick", "nick", reason("machine example.com login u password p")),
		row("t6", "nick", "nick", reason("-----BEGIN PGP PRIVATE KEY BLOCK-----\n\nxVgEZsynthetic")),
		row("t7", "nick", "BOT_TOKEN=xyz", ""), row("t8", "nick", "nick", `,"unless":{"bead":"","stage":"review"}`),
		row("t9", "nick", "nick", `,"every":"weekly"`), row("t1", "nick", "nick", ""), `{"id":"t0","by":"nick","to":"nick","due":"0001-01-01T00:00:00Z"}`,
	}, ",")+`]`)
	w := miniReq(s, "GET", "/mini/api/timers", auth, "")
	body := w.Body.String()
	var got timersResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || !got.Partial || got.Limited {
		t.Fatalf("status=%d body=%s", w.Code, body)
	}
	for _, leak := range []string{"set_at", "fired", "zz_future", "abc", "pw@", "password", "PRIVATE", "xyz"} {
		if strings.Contains(body, leak) {
			t.Fatalf("leaked %q: %s", leak, body)
		}
	}
	var rows []string
	for _, it := range got.Items {
		u := "-"
		if it.Unless != nil {
			u = it.Unless.Bead + "/" + it.Unless.Stage + "/" + it.Unless.DropsWhen
		}
		rows = append(rows, fmt.Sprintf("%s %s>%s user=%v %s every=%s ends=%v unless=%s reason=%d hidden=%v",
			it.ID, it.By, it.To, it.ToUser, it.Due.Format("15"), it.Every, it.Ends != nil, u, len(it.Reason), it.ReasonHidden))
	}
	want := "t1 yardmaster>nick user=true 11 every=1d ends=true unless=- reason=58 hidden=false|" +
		"t2 secretary>secretary user=false 12 every=1h30m ends=false unless=yd-1/review/reached_or_closed reason=1024 hidden=false|" +
		"t3 nick>nick user=false 13 every= ends=false unless=yd-2//closed reason=0 hidden=true|" +
		"t4 nick>nick user=false 14 every= ends=false unless=- reason=0 hidden=true|" +
		"t5 nick>nick user=false 15 every= ends=false unless=- reason=0 hidden=true|" +
		"t6 nick>nick user=false 16 every= ends=false unless=- reason=0 hidden=true"
	if g := strings.Join(rows, "|"); g != want || got.Items[0].Reason != "check /home/nick/x/notes.md and https://forge.example/pr/3" || got.Items[1].Reason != long {
		t.Fatalf("rows:\n%s\nwant:\n%s", g, want)
	}
	many := make([]string, timersLimit+1)
	for i := range many {
		many[i] = fmt.Sprintf(`{"id":"t%03d","by":"nick","to":"nick","due":"2026-12-13T10:00:%02dZ"}`, i, i%60)
	}
	y.Result("Timers", "["+strings.Join(many, ",")+"]")
	if w := miniReq(s, "GET", "/mini/api/timers", auth, ""); json.Unmarshal(w.Body.Bytes(), &got) != nil ||
		!got.Limited || got.Partial || len(got.Items) != timersLimit || got.Items[timersLimit-1].ID != "t099" {
		t.Fatalf("limit body=%.200s", w.Body.String())
	}
	calls := y.Called("Timers")
	if len(calls) != y.Len() || len(calls) != 5 || len(y.OpenedAfter()) != 0 {
		t.Fatalf("calls %d/%d opened %v", len(calls), y.Len(), y.OpenedAfter())
	}
	for _, c := range calls {
		if c.Raw != `[""]` {
			t.Fatalf("body %s", c.Raw)
		}
	}
}
