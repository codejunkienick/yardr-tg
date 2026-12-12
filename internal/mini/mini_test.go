package mini

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/html"

	"yardr-tg/internal/cards"
	"yardr-tg/internal/config"
	"yardr-tg/internal/testutil"
	"yardr-tg/internal/yard"
)

const testToken = "fixture-bot-token"

func signInitData(now time.Time, age time.Duration, user, signature string) string {
	date := strconv.FormatInt(now.Add(age).Unix(), 10)
	check, query := "auth_date="+date, "user="+url.QueryEscape(user)+"&auth_date="+date
	if signature != "" {
		check += "\nsignature=" + signature
		query += "&signature=" + url.QueryEscape(signature)
	}
	key := hmac.New(sha256.New, []byte("WebAppData"))
	key.Write([]byte(testToken))
	mac := hmac.New(sha256.New, key.Sum(nil))
	mac.Write([]byte(check + "\nuser=" + user))
	return query + "&hash=" + hex.EncodeToString(mac.Sum(nil))
}

func TestMiniHTTP(t *testing.T) {
	upstream := testutil.NewYard(t)
	var reads atomic.Int64
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reads.Add(1)
		w.WriteHeader(500)
	}))
	defer local.Close()
	cfg := config.Config{Yard: "fixture-yard", Language: "ru", Bot: config.Bot{UserID: 4503599627370495},
		Yardr: config.Yardr{Socket: upstream.Socket},
		Mini:  config.Mini{Enabled: true, LocalReadURL: local.URL, MaxAgeSeconds: 3600}}
	yc := upstream.Client(t, "nick")
	s, err := New(Options{Config: &cfg, BotToken: testToken, BotUsername: "fixture_bot", Yard: yc})
	cfg.Mini.Enabled = false
	disabled, disabledErr := New(Options{Config: &cfg, BotToken: testToken, BotUsername: "fixture_bot", Yard: yc})
	if err != nil || disabledErr != nil {
		t.Fatal(err, disabledErr)
	}
	now := time.Now()
	const api = "/mini/api/bootstrap"
	const user = `{"id":4503599627370495,"future_field":true}`
	valid := signInitData(now, 0, user, "")
	for _, tc := range []struct {
		name, method, path, header string
		server                     *Server
		status                     int
	}{
		{"valid", "GET", api, valid, s, 200},
		{"signature", "GET", api, signInitData(now, 0, user, "sample_-"), s, 200},
		{"wrong operator", "GET", api, signInitData(now, 0, `{"id":4503599627370494}`, ""), s, 403},
		{"extra JSON", "GET", api, signInitData(now, 0, user+"{}", ""), s, 403},
		{"expired", "GET", api, signInitData(now, -time.Hour-time.Second, user, ""), s, 403},
		{"future", "GET", api, signInitData(now, 2*time.Minute, user, ""), s, 403},
		{"tampered", "GET", api, strings.Replace(valid, "true", "false", 1), s, 403},
		{"duplicate", "GET", api, valid + "&%75ser=x", s, 403},
		{"bad escape", "GET", api, valid + "&extra=%a", s, 403},
		{"decoded control", "GET", api, signInitData(now, 0, user, "line\rbreak"), s, 403},
		{"too large", "GET", api, valid + strings.Repeat("x", 8192), s, 403},
		{"query", "GET", api + "?" + valid, "", s, 403},
		{"unauth home", "GET", "/mini/api/home", "", s, 403},
		{"unauth events", "GET", "/mini/api/events", "", s, 403},
		{"query events", "GET", "/mini/api/events?initData=" + valid, "", s, 403},
		{"events no stream", "GET", "/mini/api/events", valid, s, 503},
		{"unauth bead", "GET", "/mini/api/beads/yt-1", "", s, 403},
		{"unauth open-ask", "POST", "/mini/api/beads/yt-1/open-ask", "", s, 403},
		{"unknown API", "GET", "/mini/api/unknown", "", s, 403},
		{"authorized unknown", "GET", "/mini/api/unknown", valid, s, 404},
		{"disabled API", "GET", api, valid, disabled, 404},
		{"disabled shell", "GET", "/mini", "", disabled, 404},
		{"shell", "GET", "/mini", "", s, 200},
		{"shell slash", "GET", "/mini/", "", s, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, r := httptest.NewRecorder(), httptest.NewRequest(tc.method, tc.path, nil)
			r.Header.Set(initDataHeader, tc.header)
			tc.server.ServeHTTP(w, r)
			if w.Code != tc.status || upstream.Len() != 0 || reads.Load() != 0 {
				t.Fatalf("status=%d, want %d, upstream=%d/%d", w.Code, tc.status, upstream.Len(), reads.Load())
			}
			wantCSP := contentPolicyStatic
			if tc.server != nil {
				wantCSP = tc.server.csp
			}
			for key, want := range map[string]string{"Content-Security-Policy": wantCSP,
				"X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer", "Cache-Control": "no-store"} {
				if w.Header().Get(key) != want {
					t.Errorf("incorrect %s header", key)
				}
			}
			switch {
			case w.Code == 403 && w.Body.String() != `{"error":"forbidden"}`, w.Code == 404 && w.Body.String() != `{"error":"not found"}`:
				t.Error("unexpected error body")
			case w.Code == 200 && r.URL.Path == api:
				var out bootstrap
				if json.Unmarshal(w.Body.Bytes(), &out) != nil || !out.OK || out.Yard != cfg.Yard || out.BotUsername != "fixture_bot" ||
					out.Lang != "ru" || out.Strings["mini.parcels"] != "Посылки" || len(out.Strings) < 25 {
					t.Errorf("invalid bootstrap: %+v", out)
				}
			case w.Code == 200:
				assertMiniShell(t, w, cfg.Yard, "fixture_bot", testToken, valid)
			}
		})
	}
	if _, err := buildContentPolicy([]byte("<!doctype html><html></html>")); err == nil {
		t.Fatal("expected error for shell without inline script")
	}
}

func assertMiniShell(t *testing.T, w *httptest.ResponseRecorder, privateValues ...string) {
	t.Helper()
	body := w.Body.String()
	if w.Header().Get("Content-Type") != "text/html; charset=utf-8" || !strings.HasPrefix(body, "<!doctype html>") {
		t.Fatal("expected an HTML5 document")
	}
	for _, value := range append(privateValues, "{{mini.") {
		if strings.Contains(body, value) {
			t.Fatal("shell contains private metadata or an unresolved placeholder")
		}
	}
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		t.Fatal("embedded shell could not be parsed as HTML")
	}
	var sdk, module, styles, mount int
	for node := range doc.Descendants() {
		if node.Type != html.ElementNode {
			continue
		}
		attrs := make(map[string]string, len(node.Attr))
		for _, attr := range node.Attr {
			attrs[attr.Key] = attr.Val
		}
		switch node.Data {
		case "script":
			switch {
			case attrs["src"] == "https://telegram.org/js/telegram-web-app.js":
				sdk++
			case attrs["src"] == "" && attrs["type"] == "module" && node.FirstChild != nil:
				sum := sha256.Sum256([]byte(node.FirstChild.Data))
				hash := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
				csp := w.Header().Get("Content-Security-Policy")
				if !strings.Contains(csp, "frame-ancestors https://web.telegram.org") ||
					!strings.Contains(csp, "script-src 'self' "+hash+" https://telegram.org;") ||
					strings.Contains(strings.Split(csp, ";")[1], "'unsafe-inline'") {
					t.Fatalf("invalid CSP: %s", csp)
				}
				module++
			default:
				t.Fatal("unexpected script in embedded shell")
			}
		case "style":
			if node.FirstChild == nil || !strings.Contains(node.FirstChild.Data, "#161718") {
				t.Fatal("expected inline graphite stylesheet")
			}
			styles++
		case "div":
			if attrs["id"] == "app" && node.Parent.Data == "body" {
				mount++
			}
		}
		if node.Data == "link" || (attrs["src"] != "" && node.Data != "script") {
			t.Fatal("unexpected external resource in embedded shell")
		}
	}
	if sdk != 1 || module != 1 || styles != 1 || mount != 1 {
		t.Fatal("expected the Telegram SDK, one inline module and stylesheet, and an app mount")
	}
}

func TestMiniHome(t *testing.T) {
	now := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	t10 := now.Add(-10 * time.Minute)
	t30 := now.Add(-30 * time.Minute)
	y := testutil.NewYard(t)
	limit, taken := 3, 1
	y.Result("Flows", yard.FlowsBoard{
		Travelling: 4,
		Depots: []yard.FlowsDepot{{
			Name: "yardr-tg", Kind: "git", Travelling: 4,
			Flows: []yard.FlowsFlow{{
				Name: "example.default", Source: "store",
				Landings: []yard.FlowLanding{{Bead: "yt-landed", Title: "Landed", LandedAt: t30}},
				Stages: []yard.FlowsStage{
					{Stage: "backlog", Human: true, Beads: []yard.FlowBead{
						{Bead: "yt-bl-plain", Title: "Plain backlog"},
						{Bead: "yt-bl-held", Title: "Held backlog", Tone: "red", HeldBy: "nick", Remark: "held by nick"},
						{Bead: "yt-bl-ask", Title: "Asked backlog"},
					}},
					{Stage: "new", Group: "builders", Limit: &limit, Taken: &taken, Beads: []yard.FlowBead{
						{Bead: "yt-wait", Title: "Queued bead", Remark: "waits for a seat", EnteredStageAt: &t10},
					}},
					{Stage: "review", Group: "reviewers", Beads: []yard.FlowBead{
						{Bead: "yt-run", Title: "Running bead", Working: true, Model: "google/neon", Expected: "~4m", EnteredStageAt: &t10},
					}},
					{Stage: "decide", Human: true, Lamp: "turn", Beads: []yard.FlowBead{
						{Bead: "yt-ask", Title: "Blocking ask", EnteredStageAt: &t30},
						{Bead: "yt-parked", Title: "Parked manual", EnteredStageAt: &t10},
					}},
					{Stage: "merged", Terminal: true},
				},
			}},
		}},
	})
	waitingMove := yard.Move{Kind: "done", Outcome: "ship", To: "merged"}
	y.Result("Waiting", []yard.WaitingBead{
		{Bead: "yt-parked", Stage: "decide", Since: t10, Revision: "r1", Actions: []yard.Move{waitingMove}},
		{Bead: "yt-extra", Stage: "manual", Since: t30, Revision: "r2", Actions: []yard.Move{waitingMove}},
	})
	deadline := now.Add(time.Hour)
	y.Result("Cards", []yard.Card{
		{ID: "ask:yt-ask:10", Kind: yard.CardKindAsk, State: yard.CardOpen, Bead: "yt-ask", Ask: 10, Since: t30},
		{ID: "ask:yt-ask:14", Kind: yard.CardKindAsk, State: yard.CardOpen, Bead: "yt-ask", Ask: 14, Since: t30.Add(time.Minute)},
		{ID: "ask:yt-bl-ask:11", Kind: yard.CardKindAsk, State: yard.CardOpen, Bead: "yt-bl-ask", Ask: 11, Since: t10},
		{ID: "ask:yt-default:12", Kind: yard.CardKindAsk, State: yard.CardOpen, Bead: "yt-default", Since: t30, Default: []int{1}, DefaultAt: &deadline},
		{ID: "ask:yt-ask:13", Kind: yard.CardKindAsk, State: yard.CardOpen, Bead: "yt-ask", Since: t30.Add(-time.Minute), Default: []int{1}, DefaultAt: &deadline},
	})

	cfg := config.Config{Yard: "example", Language: "en", Bot: config.Bot{UserID: 7},
		Mini: config.Mini{Enabled: true, MaxAgeSeconds: 3600}}
	s, err := New(Options{Config: &cfg, BotToken: testToken, Yard: y.Client(t, "nick"), Now: func() time.Time { return now }})
	must0(t, err)
	w, r := httptest.NewRecorder(), httptest.NewRequest("GET", "/mini/api/home", nil)
	r.Header.Set(initDataHeader, signInitData(now, 0, `{"id":7}`, ""))
	s.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if len(y.Called("ListBeads", "UserAsks")) != 0 || len(y.Called("Flows")) != 1 || len(y.Called("Cards")) != 1 || len(y.Called("Arrivals")) != 1 || len(y.Called("Limits")) != 1 {
		t.Fatalf("unexpected RPC calls: %+v", y.Called("Flows", "Cards", "Arrivals", "Limits", "ListBeads", "UserAsks"))
	}
	var got homeResponse
	must0(t, json.Unmarshal(w.Body.Bytes(), &got))
	// Ordinary backlog bead excluded; held & asked backlog beads included.
	if got.Counts != (homeCounts{InTransit: 8, Moving: 1, YourTurn: 5, BlockingAsks: 2, Held: 1}) {
		t.Fatalf("counts=%+v", got.Counts)
	}
	wantOrder := []string{"yt-ask", "yt-bl-ask", "yt-bl-held", "yt-run", "yt-default", "yt-extra", "yt-parked", "yt-wait"}
	if len(got.Parcels) != len(wantOrder) {
		t.Fatalf("parcels=%d want %d", len(got.Parcels), len(wantOrder))
	}
	byID := map[string]parcelItem{}
	for i, p := range got.Parcels {
		if p.ID != wantOrder[i] {
			t.Errorf("pos %d: got %s want %s", i, p.ID, wantOrder[i])
		}
		byID[p.ID] = p
	}
	for _, id := range []string{"yt-default", "yt-extra", "yt-parked"} {
		p := byID[id]
		if p.State != "idle" || !p.Filters.YourTurn || p.OpenAsk ||
			(id == "yt-default" && (p.DefaultAt == nil || !p.DefaultAt.Equal(deadline))) ||
			(id != "yt-default" && !p.ParkedMove) {
			t.Errorf("quiet your-turn parcel %s: %+v", id, p)
		}
	}
	if byID["yt-ask"].AskCount != 2 || got.MovesUnavailable {
		t.Fatalf("multi-ask/complete: ask_count=%d moves_unavail=%v", byID["yt-ask"].AskCount, got.MovesUnavailable)
	}
	if byID["yt-run"].Model != "neon" || byID["yt-run"].StageDots != (stageDots{Total: 4, Current: 1}) {
		t.Errorf("running parcel: %+v", byID["yt-run"])
	}
	for _, unused := range []string{`"held_by"`, `"ask_card_id"`, `"revision"`, `"moves"`} {
		if strings.Contains(w.Body.String(), unused) {
			t.Errorf("unused parcel field %s serialized", unused)
		}
	}
	etag := w.Header().Get("ETag")
	if etag == "" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("etag=%q cc=%q", etag, w.Header().Get("Cache-Control"))
	}
	w304, r304 := httptest.NewRecorder(), httptest.NewRequest("GET", "/mini/api/home", nil)
	r304.Header.Set(initDataHeader, signInitData(now, 0, `{"id":7}`, ""))
	r304.Header.Set("If-None-Match", etag)
	s.ServeHTTP(w304, r304)
	if w304.Code != 304 || w304.Body.Len() != 0 {
		t.Fatalf("home 304: code=%d body=%d", w304.Code, w304.Body.Len())
	}
	wUnauth, rUnauth := httptest.NewRecorder(), httptest.NewRequest("GET", "/mini/api/home", nil)
	rUnauth.Header.Set("If-None-Match", etag)
	s.ServeHTTP(wUnauth, rUnauth)
	if wUnauth.Code != 403 {
		t.Fatalf("home unauth etag: code=%d", wUnauth.Code)
	}
	y.Handle("Waiting", func(w http.ResponseWriter, _ *http.Request) {
		testutil.JSON(w, 500, map[string]string{"error": "boom"})
	})
	y.Handle("Limits", func(w http.ResponseWriter, _ *http.Request) {
		testutil.JSON(w, 500, map[string]string{"error": "limits down"})
	})
	wPart, rPart := httptest.NewRecorder(), httptest.NewRequest("GET", "/mini/api/home", nil)
	rPart.Header.Set(initDataHeader, signInitData(now, 0, `{"id":7}`, ""))
	s.ServeHTTP(wPart, rPart)
	var part homeResponse
	if wPart.Code != 200 || json.Unmarshal(wPart.Body.Bytes(), &part) != nil || !part.MovesUnavailable || part.Counts.YourTurn != 3 || len(part.Quota) != 0 {
		t.Fatalf("partial home: code=%d unavail=%v counts=%+v quota=%+v", wPart.Code, part.MovesUnavailable, part.Counts, part.Quota)
	}
	s.limitsTimeout = 30 * time.Millisecond
	y.Handle("Limits", func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	start := time.Now()
	wSlow, rSlow := httptest.NewRecorder(), httptest.NewRequest("GET", "/mini/api/home", nil)
	rSlow.Header.Set(initDataHeader, signInitData(now, 0, `{"id":7}`, ""))
	s.ServeHTTP(wSlow, rSlow)
	var slow homeResponse
	if wSlow.Code != 200 || time.Since(start) >= time.Second || json.Unmarshal(wSlow.Body.Bytes(), &slow) != nil || len(slow.Parcels) == 0 || len(slow.Quota) != 0 {
		t.Fatalf("slow limits: code=%d dur=%v parcels=%d quota=%+v", wSlow.Code, time.Since(start), len(slow.Parcels), slow.Quota)
	}
}

func TestMiniLines(t *testing.T) {
	now := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	l0, l1, l2, t0, t2 := 0, 1, 2, 0, 2
	mk := func(id, title string) yard.FlowBead { return yard.FlowBead{Bead: id, Title: title} }
	board := &yard.FlowsBoard{Depots: []yard.FlowsDepot{
		{Name: "yardr-tg", Flows: []yard.FlowsFlow{
			{Name: "main", Source: "store", Stages: []yard.FlowsStage{
				{Stage: "backlog", Human: true, Beads: []yard.FlowBead{mk("yt-bl", "Queued"), {Bead: "yt-blh", Title: "Held queued", Hold: true}}},
				{Stage: "build", Group: "g1", Limit: &l2, Taken: &t2, Beads: []yard.FlowBead{mk("yt-wait", "Queued bead"), {Bead: "yt-run", Title: "Running", Working: true}}},
				{Stage: "polish", Group: "g0", Limit: &l0, Taken: &t0, Beads: []yard.FlowBead{mk("yt-paused", "Paused bead")}},
				{Stage: "triage", Beads: []yard.FlowBead{mk("yt-triage", "Triaging")}},
				{Stage: "merged", Terminal: true, Beads: []yard.FlowBead{mk("yt-merged", "Merged bead")}},
			}, Landings: []yard.FlowLanding{
				{Bead: "yt-old", Title: "Old", LandedAt: now.Add(-20 * time.Hour)},
				{Bead: "yt-new", Title: "New", LandedAt: now.Add(-time.Hour)},
			}},
			{Name: "side", Source: "store", Stages: []yard.FlowsStage{
				{Stage: "build", Human: true, Group: "g1", Limit: &l0, Taken: &t0, Beads: []yard.FlowBead{mk("yt-side", "Side bead")}},
			}, Landings: []yard.FlowLanding{{Bead: "yt-new", Title: "New", LandedAt: now.Add(-30 * time.Minute)}}},
		}},
		{Name: "city", Flows: []yard.FlowsFlow{{Name: "main", Source: "store", Stages: []yard.FlowsStage{
			{Stage: "backlog", Human: true, Beads: []yard.FlowBead{mk("ct-bl", "City queued")}},
			{Stage: "ship", Group: "g2", Limit: &l1, Taken: &t0, Beads: []yard.FlowBead{{Bead: "ct-ship", Title: "Shipping", Working: true}}},
			{Stage: "crew", Group: "hands", Beads: []yard.FlowBead{mk("ct-crew", "Crewed")}},
		}}}},
	}}
	cards := []yard.Card{{ID: "ask:yt-run:7", Kind: yard.CardKindAsk, State: yard.CardOpen, Bead: "yt-run", Ask: 7}}
	got := buildHome("example", board, cards, nil, nil, config.CardFilter{})
	byDepot := map[string]depotLine{}
	for _, l := range got.Lines {
		byDepot[l.Depot] = l
	}
	for _, w := range []struct {
		depot        string
		taken, limit int
		capped       bool
		badges       []string
		backlog      int
		landings     []string
	}{
		{"yardr-tg", 2, 2, true, []string{"paused", "unrouted", "waits", "your_turn", "held"}, 2, []string{"yt-new", "yt-old"}},
		{"city", 0, 1, true, nil, 1, nil},
	} {
		t.Run("line/"+w.depot, func(t *testing.T) {
			l := byDepot[w.depot]
			if l.Seats.Taken != w.taken || l.Seats.Limit != w.limit || l.Seats.Capped != w.capped ||
				!slices.Equal(l.Badges, w.badges) || l.Backlog.Count != w.backlog || len(l.Backlog.Beads) != w.backlog {
				t.Fatalf("badges=%v seats=%+v backlog=%d", l.Badges, l.Seats, l.Backlog.Count)
			}
			var ids []string
			for _, land := range l.Landings {
				ids = append(ids, land.Bead)
			}
			if !slices.Equal(ids, w.landings) {
				t.Fatalf("landings=%v", ids)
			}
		})
	}
	for _, w := range []struct {
		depot, stage, flow, group string
		open, limit, taken        int
		hasLimit                  bool
		badges                    []string
		human                     bool
	}{
		{"yardr-tg", "build", "main", "g1", 2, 2, 2, true, []string{"waits", "your_turn"}, false},
		{"yardr-tg", "build", "side", "g1", 1, 0, 0, true, []string{"paused"}, true},
		{"yardr-tg", "polish", "", "g0", 1, 0, 0, true, []string{"paused"}, false},
		{"yardr-tg", "triage", "", "", 1, 0, 0, false, []string{"unrouted"}, false},
		{"yardr-tg", "merged", "", "", 1, 0, 0, false, nil, false},
		{"city", "ship", "", "g2", 1, 1, 0, true, nil, false},
		{"city", "crew", "", "hands", 1, 0, 0, false, nil, false},
	} {
		t.Run("stage/"+w.depot+"/"+w.stage+"/"+w.flow, func(t *testing.T) {
			for _, s := range byDepot[w.depot].Stages {
				if s.Stage == w.stage && s.Flow == w.flow {
					limitOK := (s.Limit != nil) == w.hasLimit && (!w.hasLimit || (*s.Limit == w.limit && s.Taken != nil && *s.Taken == w.taken))
					if s.Open != w.open || s.Human != w.human || s.Group != w.group || !limitOK || !slices.Equal(s.Badges, w.badges) || len(s.Beads) != w.open {
						t.Fatalf("stage=%+v", s)
					}
					return
				}
			}
			t.Fatal("stage missing")
		})
	}
	if byDepot["yardr-tg"].Stages[0].Stage != "build" {
		t.Fatal("merged stage lost first-seen order")
	}
}

func TestMiniLinesMergedStageJoinsFlows(t *testing.T) {
	l, k := 1, 0
	bead := func(id string) yard.FlowBead { return yard.FlowBead{Bead: id, Title: id} }
	board := &yard.FlowsBoard{Depots: []yard.FlowsDepot{{Name: "d", Flows: []yard.FlowsFlow{
		{Name: "a", Stages: []yard.FlowsStage{{Stage: "build", Group: "g", Limit: &l, Taken: &k, Beads: []yard.FlowBead{bead("a1")}}}},
		{Name: "b", Stages: []yard.FlowsStage{{Stage: "build", Group: "g", Limit: &l, Taken: &k, Beads: []yard.FlowBead{bead("b1")}}}},
		{Name: "c", Stages: []yard.FlowsStage{{Stage: "build", Group: "other", Beads: []yard.FlowBead{bead("c1")}}}},
	}}}}
	got := buildLines(board, nil)
	st := got[0].Stages
	if len(got) != 1 || len(st) != 2 || st[0].Flow != "a, b" || st[0].Open != 2 || st[1].Flow != "c" || st[1].Open != 1 {
		t.Fatalf("stages=%+v", st)
	}
}

type fakeResurfacer struct {
	called []string
	err    error
}

func (f *fakeResurfacer) Resurface(_ context.Context, cardID string) (cards.Published, error) {
	f.called = append(f.called, cardID)
	if f.err != nil {
		return cards.Published{}, f.err
	}
	return cards.Published{MessageID: 88}, nil
}

func TestMiniBeadTimelineAndOpenAsk(t *testing.T) {
	now := time.Date(2026, 12, 10, 8, 30, 0, 0, time.UTC)
	t0 := now.Add(-30 * time.Minute)
	t1 := now.Add(-20 * time.Minute)
	t2 := now.Add(-15 * time.Minute)
	t3 := now.Add(-10 * time.Minute)
	depot := "yardr-tg"
	sessErr := "lint failed"
	group := "reviewers"
	bead := yard.Bead{Group: &group, ID: "yt-loop", Title: "Fix parser", Depot: &depot, Stage: "review", Status: "open", Revision: "abc1234", CreatedAt: t0, UpdatedAt: t3}
	sessions := []yard.Session{
		{ID: "s1", Bead: "yt-loop", Stage: "new", Model: "spark", State: "ended", StartedAt: t0, EndedAt: &t1},
		{ID: "s2", Bead: "yt-loop", Stage: "review", Model: "opus", State: "ended", StartedAt: t1, EndedAt: &t2, Error: &sessErr},
		{ID: "s3", Bead: "yt-loop", Stage: "repair", Model: "spark", State: "ended", StartedAt: t2, EndedAt: &t3},
		{ID: "s4", Bead: "yt-loop", Stage: "review", Model: "neon", State: "running", StartedAt: t3},
	}
	moves := []yard.BeadMove{
		{From: "backlog", To: "new", At: t0},
		{From: "new", To: "review", At: t1, Outcome: "done"},
		{From: "review", To: "repair", At: t2, Outcome: "changes"},
		{From: "repair", To: "review", At: t3, Outcome: "done"},
	}

	var mode atomic.Int32 // 0=ok, 1=redirect, 2=500
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode.Load() {
		case 1:
			http.Redirect(w, r, "/elsewhere?token=redirect-secret", http.StatusFound)
		case 2:
			w.WriteHeader(http.StatusInternalServerError)
		default:
			testutil.JSON(w, 200, localBeadPage{
				Bead: &bead, Working: true, ETA: &localLine{Line: "~4m"},
				Route: []string{"backlog", "new", "review", "repair", "approved", "merged"}, Terminal: []string{"merged"},
				Sessions: sessions,
				Notes: []yard.BeadNote{
					{Seq: 1, Kind: "note", Author: "reviewer", Text: "fix edge case", At: t1.Add(time.Minute)},
					{Seq: 2, Kind: "ask", Author: "reviewer", Text: `{"question":"run settings?"}`, At: t2},
					{Seq: 3, Kind: "answer", Author: "nick", Text: `{"ask":2,"ran":{"argv":["settings","set","k","secret-setting-val"],"result":"ok"}}`, At: t2.Add(time.Minute)},
				},
			})
		}
	}))
	defer local.Close()

	concealed := true
	y := testutil.NewYard(t)
	y.Result("Bead", yard.BeadView{
		ID: "yt-loop", Title: "Fix parser", Stage: "review", Moves: moves,
		Asks: []yard.BeadAsk{
			{Ask: 41, To: "alice", Asker: "reviewer", Question: "Alice only?", State: yard.CardOpen, Since: t1},
			{Ask: 43, To: "nick", Asker: "reviewer", Question: "Put aside?", State: "put aside", Since: t2},
			{Ask: 44, To: "nick", Asker: "other-bot", Question: "Filtered?", State: yard.CardOpen, Since: t2},
			{Ask: 47, To: "nick", Asker: "reviewer", Question: "Auto?", State: yard.CardOpen, Since: t1, Default: []int{1}, DefaultAt: &t3,
				Options: []yard.AskOption{{Label: "Keep"}}, Weight: []yard.AskWeight{{Class: "code", Line: "brings a program the yard will run: follow-on-argv-secret"}}},
			{Ask: 46, To: "nick", Asker: "reviewer", Question: "Second?", State: yard.CardOpen, Since: t3.Add(time.Minute)},
			{Ask: 42, To: "nick", Asker: "reviewer", Question: "Ship it?", State: yard.CardOpen, Since: t3,
				Options:   []yard.AskOption{{Label: "SQLite", Consequence: "one file", Kind: "choice"}, {Label: "Postgres", Consequence: "a server"}},
				Recommend: 1, Why: "fewer moving parts",
				Weight: []yard.AskWeight{
					{Class: "outside", Line: "lets the yard change something outside it: pushes to origin"},
					{Class: "code", Line: "brings a program the yard will run: a yardr command no card fits, shown whole and unchecked: cmd run-argv-secret"},
					{Class: "trust", Line: "widens who the yard listens to: the soonest the yard may answer an ask with its default: secret-setting-val"},
					{Class: "credential", Line: "gives a credential or an address to the yard: env SECRET_API_KEY --account acct-secret"},
					{Class: "credential", Line: "gives a credential or an address to the yard: duplicate-secret"},
					{Class: "unknown", Line: "unknown-weight-secret"},
				},
				Secret:    &yard.SecretAsked{Source: "env", Env: []string{"SECRET_API_KEY"}, LoginPaste: "raw-paste-token", Line: "secret-line"},
				Concealed: &concealed, Given: []string{"given-secret-val"},
				Run:   &yard.RunAsked{Argv: []string{"cmd", "run-argv-secret"}, Command: "cmd"},
				Setup: &yard.SetupAsked{Pack: "setup-pack-secret", Account: []string{"acct-secret"}}},
			{Ask: 45, To: "nick", Asker: "reviewer", State: "answered", ByDefault: true, AnsweredAt: &t3},
		},
	})
	y.Result("GetBead", bead)
	y.Result("BeadMoves", yard.WaitingBead{Bead: "yt-loop", Stage: "review", Revision: bead.Revision, Actions: []yard.Move{{Kind: "advance", To: "repair", NoteRequired: true}}})
	y.Result("ListSessions", sessions)
	y.Result("NextStages", yard.NextStages{Bead: "yt-loop", Stage: "review", Stages: []string{"approved", "merged"}})
	repo, head := beadGitRepo(t, "yt-loop")
	y.Result("GetDepot", yard.Depot{Path: repo, Base: "main"})

	var logBuf bytes.Buffer
	resurf := &fakeResurfacer{}
	clock := now
	cfg := config.Config{Yard: "example", Language: "en", Bot: config.Bot{UserID: 7},
		Yardr: config.Yardr{CardFilter: config.CardFilter{CardsExcludeAskers: []string{"other-bot"}}},
		Mini:  config.Mini{Enabled: true, LocalReadURL: local.URL, MaxAgeSeconds: 3600}}
	s, err := New(Options{Config: &cfg, BotToken: testToken, Yard: y.Client(t, "nick"), Cards: resurf,
		Log: slog.New(slog.NewTextHandler(&logBuf, nil)), Now: func() time.Time { return clock }})
	if err != nil {
		t.Fatal(err)
	}
	hdr := signInitData(now, 0, `{"id":7}`, "")

	// Strict ID validation rejects traversal/bad IDs before touching upstream.
	for _, bad := range []string{"/mini/api/beads/-bad", "/mini/api/beads/..%2Fetc", "/mini/api/beads/a%2Fb", "/mini/api/beads/-bad/open-ask"} {
		method := "GET"
		if strings.HasSuffix(bad, "/open-ask") {
			method = "POST"
		}
		w, r := httptest.NewRecorder(), httptest.NewRequest(method, bad, nil)
		r.Header.Set(initDataHeader, hdr)
		s.ServeHTTP(w, r)
		if w.Code != 400 {
			t.Errorf("%s: status=%d want 400", bad, w.Code)
		}
	}
	if y.Len() != 0 {
		t.Fatalf("bad IDs touched yard: %d", y.Len())
	}

	// Local-read + yard.Bead merge, redirect refusal fallback, and 500 fallback.
	for _, tc := range []struct {
		name     string
		m        int32
		fallback bool
	}{
		{"local_read", 0, false},
		{"redirect_fallback", 1, true},
		{"error_fallback", 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode.Store(tc.m)
			w, r := httptest.NewRecorder(), httptest.NewRequest("GET", "/mini/api/beads/yt-loop", nil)
			r.Header.Set(initDataHeader, hdr)
			s.ServeHTTP(w, r)
			if w.Code != 200 {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
			var got beadDetailResponse
			must0(t, json.Unmarshal(w.Body.Bytes(), &got))
			if got.Fallback != tc.fallback || len(got.Asks) != 4 || got.Asks[0].CardID != "ask:yt-loop:42" ||
				got.Asks[1].CardID != "ask:yt-loop:46" || got.Asks[2].DefaultAt == nil || got.Asks[3].AnsweredAt == nil {
				t.Fatalf("fallback=%v asks=%+v", got.Fallback, got.Asks)
			}
			if !got.CanRelease || got.Revision != bead.Revision || len(got.Moves) != 1 || !got.Moves[0].NoteRequired {
				t.Fatalf("actions=%+v revision=%s", got.beadActions, got.Revision)
			}
			if got.HeadSHA != head || got.DiffStat == "" || got.ForgeURL != "https://forge.example/project/repo/compare/main...yard/yt-loop" {
				t.Fatalf("live changes=%+v", got.beadChanges)
			}
			wantOpts := []askOptionItem{{Number: 1, Label: "SQLite", Consequence: "one file", Recommended: true}, {Number: 2, Label: "Postgres", Consequence: "a server"}}
			wantWeights := []string{"lets the yard change something outside it", "brings a program the yard will run", "widens who the yard listens to", "gives a credential or an address to the yard"}
			if !slices.Equal(got.Asks[0].Options, wantOpts) || got.Asks[0].Why != "fewer moving parts" ||
				!got.Asks[0].Weighty || !slices.Equal(got.Asks[0].WeightLines, wantWeights) || got.Asks[1].Weighty ||
				!got.Asks[2].Weighty || !slices.Equal(got.Asks[2].WeightLines, []string{"brings a program the yard will run"}) {
				t.Fatalf("ask projection=%+v follow=%+v", got.Asks[0], got.Asks[2])
			}
			for _, leaked := range []string{"secret-setting-val", "run settings?", "SECRET_API_KEY", "raw-paste-token", "given-secret-val", "run-argv-secret", "setup-pack-secret", "acct-secret", "follow-on-argv-secret", "duplicate-secret", "unknown-weight-secret"} {
				if strings.Contains(w.Body.String(), leaked) {
					t.Fatalf("sensitive field %q leaked", leaked)
				}
			}
			if tc.m == 0 && !strings.Contains(w.Body.String(), "fix edge case") {
				t.Fatalf("plain note missing: %s", w.Body.String())
			}
			if tc.m == 1 {
				logged := logBuf.String()
				if !strings.Contains(logged, "reason=redirect_refused") || strings.Contains(logged, "redirect-secret") || strings.Contains(logged, local.URL) {
					t.Fatalf("unsafe redirect log: %s", logged)
				}
			}
			var labels []string
			for _, st := range got.Stops {
				labels = append(labels, st.Label)
			}
			wantPrefix := []string{"new", "review", "repair", "review (attempt 2)"}
			if len(labels) < len(wantPrefix) || strings.Join(labels[:4], ",") != strings.Join(wantPrefix, ",") {
				t.Fatalf("stops=%v want prefix %v", labels, wantPrefix)
			}
			if got.Stops[1].Error != sessErr || got.Stops[3].Status != "current" || got.Stops[3].Tone != "wait" {
				t.Fatalf("stop details: [1]=%+v [3]=%+v", got.Stops[1], got.Stops[3])
			}
			if tc.m == 0 {
				etag := w.Header().Get("ETag")
				w304, r304 := httptest.NewRecorder(), httptest.NewRequest("GET", "/mini/api/beads/yt-loop", nil)
				r304.Header.Set(initDataHeader, hdr)
				r304.Header.Set("If-None-Match", etag)
				s.ServeHTTP(w304, r304)
				if etag == "" || w304.Code != 304 || w304.Body.Len() != 0 {
					t.Fatalf("bead 304: etag=%q code=%d body=%d", etag, w304.Code, w304.Body.Len())
				}
			}
		})
	}

	// Closed local_read_url falls back without logging configured URL or path.
	logBuf.Reset()
	local.Close()
	w, r := httptest.NewRecorder(), httptest.NewRequest("GET", "/mini/api/beads/yt-loop", nil)
	r.Header.Set(initDataHeader, hdr)
	s.ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(logBuf.String(), "reason=request_failed") ||
		strings.Contains(logBuf.String(), local.URL) || strings.Contains(logBuf.String(), "/beads/") {
		t.Fatalf("connect fallback code=%d log=%s", w.Code, logBuf.String())
	}

	// POST /mini/api/beads/{id}/open-ask resurfaces canonical ask card, debounces rapid taps, & maps errors.
	for _, tc := range []struct {
		name, body string
		advance    time.Duration
		err        error
		wantCode   int
	}{
		{"default ask", `{}`, 0, nil, 200},
		{"debounced tap", `{"card_id":"ask:yt-loop:42"}`, time.Second, nil, 200},
		{"explicit ask after window", `{"card_id":"ask:yt-loop:42"}`, openAskDebounce, nil, 200},
		{"second open ask", `{"card_id":"ask:yt-loop:46"}`, 0, nil, 200},
		{"change default", `{"card_id":"ask:yt-loop:45"}`, 0, nil, 200},
		{"other recipient", `{"card_id":"ask:yt-loop:41"}`, 0, nil, 404},
		{"put aside", `{"card_id":"ask:yt-loop:43"}`, 0, nil, 404},
		{"filtered ask", `{"card_id":"ask:yt-loop:44"}`, 0, nil, 404},
		{"wrong card", `{"card_id":"ask:other:1"}`, 0, nil, 404},
		{"unconfirmed", `{}`, openAskDebounce, cards.ErrUnconfirmed, 409},
		{"bad json", `{bad`, 0, nil, 400},
	} {
		t.Run("open-ask/"+tc.name, func(t *testing.T) {
			clock = clock.Add(tc.advance)
			resurf.err = tc.err
			w, r := httptest.NewRecorder(), httptest.NewRequest("POST", "/mini/api/beads/yt-loop/open-ask", strings.NewReader(tc.body))
			r.Header.Set(initDataHeader, hdr)
			s.ServeHTTP(w, r)
			if w.Code != tc.wantCode {
				t.Fatalf("status=%d want %d body=%s", w.Code, tc.wantCode, w.Body.String())
			}
		})
	}
	if !slices.Equal(resurf.called, []string{"ask:yt-loop:42", "ask:yt-loop:42", "ask:yt-loop:46", "ask:yt-loop:45", "ask:yt-loop:42"}) {
		t.Fatalf("resurfaced=%v", resurf.called)
	}
}

func TestMiniMedia(t *testing.T) {
	now, home := time.Now().UTC(), t.TempDir()
	blobs := filepath.Join(home, "blobs")
	must0(t, os.Mkdir(blobs, 0700))
	hash := func(i int) string { return strings.Repeat(strconv.FormatInt(int64(i), 16), 64) }
	png := "\x89PNG\r\n\x1a\n"
	y := testutil.NewYard(t)
	cfg := config.Config{Language: "en", Bot: config.Bot{UserID: 7}, Yardr: config.Yardr{Home: home},
		Path: filepath.Join(blobs, hash(7)), Mini: config.Mini{Enabled: true, MaxAgeSeconds: 3600}}
	s, err := New(Options{Config: &cfg, BotToken: testToken, Yard: y.Client(t, "nick")})
	must0(t, err)
	hdr := signInitData(now, 0, `{"id":7}`, "")
	samples := []struct{ data, mime string }{{png, "image/png"}, {"\xff\xd8\xff", "image/jpeg"}, {"\x00\x00\x00\x10ftypmp42\x00\x00\x00\x00", "video/mp4"}, {"<html>", "text/html"}, {"<svg/>", "image/svg+xml"}, {"", ""}, {"", ""}, {png, ""}, {png, ""}, {png, ""}}
	note := yard.BeadNote{Seq: 42, Author: "reviewer", At: now}
	for i, sample := range samples {
		if sample.data != "" {
			must0(t, os.WriteFile(filepath.Join(blobs, hash(i)), []byte(sample.data), 0600))
		}
		note.Files = append(note.Files, yard.BlobRef{Hash: hash(i), Type: sample.mime, Name: "capture", Bytes: int64(len(sample.data))})
	}
	note.Files[8] = yard.BlobRef{}
	note.Files[9].Type, note.Files[9].NotTaken = "image/png", "refused"
	if err := errors.Join(os.Symlink(filepath.Join(blobs, hash(0)), filepath.Join(blobs, hash(5))),
		os.Link(filepath.Join(blobs, hash(8)), filepath.Join(blobs, hash(6)))); err != nil {
		t.Fatal(err)
	}
	y.Result("Bead", yard.BeadView{ID: "parcel", Notes: []yard.BeadNote{note}})
	y.Result("GetBead", yard.Bead{ID: "parcel"})
	request := func(path, auth, tag string) *httptest.ResponseRecorder {
		w, r := httptest.NewRecorder(), httptest.NewRequest("GET", path, nil)
		r.Header.Set(initDataHeader, auth)
		r.Header.Set("If-None-Match", tag)
		s.ServeHTTP(w, r)
		return w
	}
	queryOnly := request("/mini/api/media/parcel/"+hash(0)+"?initData="+hdr, "", "")
	traversal := request("/mini/api/media/..%2fparcel/"+hash(0), hdr, "")
	nonHex := request("/mini/api/media/parcel/"+strings.ToUpper(hash(10)), hdr, "")
	if queryOnly.Code != 403 || traversal.Code != 400 || nonHex.Code != 400 || y.Len() != 0 {
		t.Fatalf("query-only=%d traversal=%d non-hex=%d yard calls=%d", queryOnly.Code, traversal.Code, nonHex.Code, y.Len())
	}
	for i, want := range []int{200, 200, 200, 415, 415, 404, 404, 404, 404, 404} {
		path, tag := "/mini/api/media/parcel/"+hash(i), `"`+hash(i)+`"`
		w := request(path, hdr, "")
		if w.Code != want {
			t.Fatalf("media %d: status=%d want=%d", i, w.Code, want)
		}
		if want == 200 && (w.Body.String() != samples[i].data || w.Header().Get("Content-Type") != samples[i].mime ||
			w.Header().Get("Content-Security-Policy") != "default-src 'none'" || w.Header().Get("X-Content-Type-Options") != "nosniff" ||
			w.Header().Get("Cache-Control") != "private, max-age=3600" || w.Header().Get("Vary") != initDataHeader ||
			w.Header().Get("ETag") != tag || request(path, hdr, tag).Code != 304 || request(path, "", tag).Code != 403) {
			t.Fatalf("media %d: invalid representation or cache policy", i)
		}
	}
	w := request("/mini/api/beads/parcel", hdr, "")
	var detail beadDetailResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &detail) != nil || len(detail.Media) != 3 ||
		detail.Media[0] != (mediaItem{Hash: hash(0), Name: "capture", Type: "image/png", Bytes: int64(len(png)), NoteSeq: 42, Author: "reviewer", At: now.Round(0)}) {
		t.Fatalf("status=%d media=%+v", w.Code, detail.Media)
	}
}

func TestMiniRevisionActions(t *testing.T) {
	y := testutil.NewYard(t)
	now := time.Now()
	hdr := signInitData(now, 0, `{"id":7}`, "")
	s := &Server{base: config.DefaultMiniBasePath, yard: y.Client(t, "nick"), now: func() time.Time { return now },
		key: deriveKey(testToken), userID: 7, maxAge: time.Hour, log: slog.New(slog.DiscardHandler)}
	post := func(path, auth, body string) *httptest.ResponseRecorder {
		w, r := httptest.NewRecorder(), httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set(initDataHeader, auth)
		s.ServeHTTP(w, r)
		return w
	}
	for _, tc := range []struct {
		name, path, rpc, body, bad, args, resp string
	}{
		{"move", "move", "MoveBead", `"outcome":"ship","note":"ready","revision":"r2"`, `{"outcome":"ship","revision":" "}`,
			`{"actor":"nick","bead":"yt-one","note":"ready","outcome":"ship","revision":"r2","to":""}`, `{"id":"yt-one","stage":"review"}`},
		{"release", "release", "Release", `"revision":"r2"`, `{"revision":" "}`,
			`["yt-one","Released from Telegram Mini App",{"revision":"r2"},"nick"]`, `{"id":"yt-one","stage":"review"}`},
		{"hold", "hold", "SetHold", `"hold":true,"revision":"r2"`, `{"revision":"r2"}`,
			`["yt-one",true,{"revision":"r2"},"nick"]`, `{"id":"yt-one","hold":true,"revision":"r3"}`},
		{"unhold", "hold", "SetHold", `"hold":false,"revision":"r3"`, `{"hold":false,"revision":" "}`,
			`["yt-one",false,{"revision":"r3"},"nick"]`, `{"id":"yt-one","hold":false,"revision":"r4"}`},
		{"cancel", "cancel", "CloseBead", `"revision":"r2","reason":" dup "`, `{"revision":"r2","reason":"   "}`,
			`["yt-one","dup",{"revision":"r2"},"nick"]`, `{"id":"yt-one","status":"closed"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := len(y.Called(tc.rpc))
			for _, status := range []int{403, 400, 409, 200} {
				body, auth := "{"+tc.body+"}", hdr
				switch status {
				case 403:
					auth = ""
				case 400:
					body = tc.bad
				case 409:
					y.Refuse(tc.rpc, "conflict")
				case 200:
					y.Result(tc.rpc, tc.resp)
				}
				if w := post("/mini/api/beads/yt-one/"+tc.path, auth, body); w.Code != status ||
					(status == 200 && tc.name == "hold" && !strings.Contains(w.Body.String(), `"revision":"r3"`)) {
					t.Fatalf("status=%d want %d: %s", w.Code, status, w.Body)
				}
			}
			got := y.Called(tc.rpc)[before:]
			if len(got) != 2 || got[0].Raw != tc.args || got[1].Raw != tc.args {
				t.Fatalf("calls=%+v", got)
			}
		})
	}
	// Note endpoint + security/validation bounds (no raw payload echoes).
	for _, tc := range []struct {
		name, path, auth, body string
		status                 int
	}{
		{"note_unauth", "/mini/api/beads/yt-one/note", "", `{"text":"hi"}`, 403},
		{"note_bad_id", "/mini/api/beads/-bad/note", hdr, `{"text":"hi"}`, 400},
		{"hold_bad_id", "/mini/api/beads/a%2Fb/hold", hdr, `{"hold":true,"revision":"r1"}`, 400},
		{"cancel_bad_id", "/mini/api/beads/-bad/cancel", hdr, `{"revision":"r1","reason":"x"}`, 400},
		{"note_empty", "/mini/api/beads/yt-one/note", hdr, `{"text":"  "}`, 400},
		{"note_too_long", "/mini/api/beads/yt-one/note", hdr, `{"text":"` + strings.Repeat("a", maxNoteRunes+1) + `"}`, 400},
		{"cancel_too_long", "/mini/api/beads/yt-one/cancel", hdr, `{"revision":"r1","reason":"` + strings.Repeat("b", maxCancelReasonRunes+1) + `"}`, 400},
		{"oversize_body", "/mini/api/beads/yt-one/note", hdr, `{"text":"` + strings.Repeat("z", maxActionBody+1) + `"}`, 400},
		{"bad_json_no_echo", "/mini/api/beads/yt-one/note", hdr, `{"text":secret-raw-token`, 400},
	} {
		if w := post(tc.path, tc.auth, tc.body); w.Code != tc.status || strings.Contains(w.Body.String(), "secret-raw-token") {
			t.Fatalf("%s: status=%d want %d body=%s", tc.name, w.Code, tc.status, w.Body)
		}
	}
	y.Refuse("AddNotedAs", "not-found")
	if w := post("/mini/api/beads/yt-one/note", hdr, `{"text":"check"}`); w.Code != 404 {
		t.Fatalf("note 404: %d %s", w.Code, w.Body)
	}
	y.Result("AddNotedAs", `{"seq":9,"text":"hello"}`)
	if w := post("/mini/api/beads/yt-one/note", hdr, `{"text":" hello "}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"seq":9`) {
		t.Fatalf("note 200: %d %s", w.Code, w.Body)
	}
	if got := y.Called("AddNotedAs"); len(got) != 2 || got[1].Raw != `["yt-one","hello","nick","",null]` {
		t.Fatalf("AddNotedAs calls=%+v", got)
	}
}

func TestMiniDefaultWindow(t *testing.T) {
	now := time.Now()
	s := Server{yard: testutil.NewYard(t).Client(t, "nick")}
	for _, tc := range []struct {
		age        time.Duration
		open, want bool
	}{
		{0, true, true},
		{72 * time.Hour, true, true},
		{72*time.Hour + time.Second, true, false},
		{-time.Minute, true, false},
		{time.Hour, false, false},
	} {
		at := now.Add(-tc.age)
		view := &yard.BeadView{ID: "yt-one", Asks: []yard.BeadAsk{{Ask: 1, To: "nick", State: "answered", ByDefault: true, AnsweredAt: &at}}}
		asks := s.beadAsks("yt-one", view, tc.open, now)
		if (len(asks) == 1 && asks[0].AnsweredAt != nil && asks[0].AnsweredAt.Equal(at)) != tc.want {
			t.Fatalf("age=%v open=%v asks=%+v", tc.age, tc.open, asks)
		}
	}
}

func TestMiniScreen(t *testing.T) {
	lines := make([]string, 45)
	for i := range lines {
		lines[i] = "line-" + strconv.Itoa(i+1)
	}
	many, want40 := strings.Join(lines, "\n")+"\n", strings.Join(lines[5:], "\n")
	match := func(s string) bool { return config.HasSecret(s, testToken) }
	for _, tc := range []struct{ name, in, want string }{
		{"csi", "\x1b[1;32mok\x1b[0m", "ok"},
		{"osc_bel", "\x1b]0;title\x07out", "out"},
		{"osc_st", "\x1b]8;;http://x\x1b\\link", "link"},
		{"controls", "a\x00b\x08c\td\n", "abc\td"},
		{"crlf", "a\r\nb\rc", "a\nb\nc"},
		{"blanks", "a\n\n  \n", "a"},
		{"tail40", many, want40},
		{"cap16k", strings.Repeat("x", 20000), strings.Repeat("x", 16384)},
		{"cap_rune", strings.Repeat("é", 8999) + "x", strings.Repeat("é", 8191) + "x"},
		{"secret_assign", "ok\nBOT_TOKEN=abc\n", ""},
		{"secret_ansi", "BOT_\x1b[31mTOKEN\x1b[0m=abc", ""},
		{"secret_token", "ok\n" + testToken[strings.IndexByte(testToken, ':')+1:], ""},
		{"secret_wrap_key", "OPENAI_API_\nKEY=sk-live-val\n", ""},
		{"secret_wrap_val", "OPENAI_API_KEY=\nsk-live-val\n", ""},
		{"secret_wrap_token", testToken[:len(testToken)-4] + "\n" + testToken[len(testToken)-4:], ""},
		{"secret_preclip", "API_KEY=leaked\n" + many, ""},
	} {
		t.Run("tail/"+tc.name, func(t *testing.T) {
			if got := screenTail(tc.in, match); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}

	now := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	live := []yard.Session{
		{ID: "s8", Bead: "yt-run", Stage: "new", Model: "old", State: "running", StartedAt: now.Add(-time.Minute)},
		{ID: "s9", Bead: "yt-run", Stage: "review", Model: "muse/spark", State: "running", StartedAt: now},
	}
	y := testutil.NewYard(t)
	y.Result("ListSessions", live)
	y.Result("SessionScreen", map[string]string{"screen": "\x1b[32mhi\x1b[0m"})
	cfg := config.Config{Yard: "example", Language: "en", Bot: config.Bot{UserID: 7}, Mini: config.Mini{Enabled: true, MaxAgeSeconds: 3600}}
	s, err := New(Options{Config: &cfg, BotToken: testToken, Yard: y.Client(t, "nick"), Now: func() time.Time { return now }})
	must0(t, err)
	hdr := signInitData(now, 0, `{"id":7}`, "")
	req := func(method, path, auth string) *httptest.ResponseRecorder {
		w, r := httptest.NewRecorder(), httptest.NewRequest(method, path, nil)
		r.Header.Set(initDataHeader, auth)
		s.ServeHTTP(w, r)
		return w
	}
	if w := req("GET", "/mini/api/beads/yt-run/screen", ""); w.Code != 403 {
		t.Fatalf("unauth screen: %d", w.Code)
	}
	if w := req("GET", "/mini/api/beads/-bad/screen", hdr); w.Code != 400 || y.Len() != 0 {
		t.Fatalf("bad id: %d yard=%d", w.Code, y.Len())
	}
	y.Result("ListSessions", []yard.Session{})
	if w := req("GET", "/mini/api/beads/yt-idle/screen", hdr); w.Code != 404 {
		t.Fatalf("idle bead: %d", w.Code)
	}
	y.Result("ListSessions", live)
	w := req("GET", "/mini/api/beads/yt-run/screen", hdr)
	var got screenResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil ||
		got != (screenResponse{Session: "s9", Stage: "review", Model: "muse/spark", Lines: "hi"}) {
		t.Fatalf("screen=%d %+v", w.Code, got)
	}
	if ss := y.Called("ListSessions"); len(ss) != 2 || !strings.Contains(ss[1].Raw, `"Bead":"yt-run","Running":true`) {
		t.Fatalf("sessions filter: %+v", ss)
	}
	if ss := y.Called("SessionScreen"); len(ss) != 1 || ss[0].Body["session"] != "s9" {
		t.Fatalf("screen call: %+v", ss)
	}
	// Without a matcher the Server keeps no token: a token-bearing screen stays visible.
	y.Result("SessionScreen", map[string]string{"screen": "leak " + testToken})
	wTok := req("GET", "/mini/api/beads/yt-run/screen", hdr)
	var tok screenResponse
	if wTok.Code != 200 || json.Unmarshal(wTok.Body.Bytes(), &tok) != nil || tok.Lines == "" {
		t.Fatalf("unmatched token must stay visible: %+v", tok)
	}
	// An injected matcher drives endpoint scrubbing instead of any stored token.
	s2, err := New(Options{Config: &cfg, BotToken: testToken, Yard: y.Client(t, "nick"), HasSecret: func(s string) bool { return strings.Contains(s, "MARK") }, Now: func() time.Time { return now }})
	must0(t, err)
	y.Result("SessionScreen", map[string]string{"screen": "leak MARK"})
	w2, r2 := httptest.NewRecorder(), httptest.NewRequest("GET", "/mini/api/beads/yt-run/screen", nil)
	r2.Header.Set(initDataHeader, hdr)
	s2.ServeHTTP(w2, r2)
	var got2 screenResponse
	if w2.Code != 200 || json.Unmarshal(w2.Body.Bytes(), &got2) != nil || got2.Lines != "" {
		t.Fatalf("matcher screen: code=%d %+v", w2.Code, got2)
	}

	beforeY := y.Len()
	for _, tc := range []struct {
		m, p, a string
		code    int
	}{
		{"POST", "/mini/api/beads/yt-run/interrupt", "", 403},
		{"POST", "/mini/api/beads/-bad/interrupt", hdr, 400},
		{"POST", "/mini/api/beads/a%2Fb/interrupt", hdr, 400},
		{"GET", "/mini/api/beads/yt-run/interrupt", hdr, 404},
	} {
		if w := req(tc.m, tc.p, tc.a); w.Code != tc.code {
			t.Fatalf("%s %s: %d want %d", tc.m, tc.p, w.Code, tc.code)
		}
	}
	y.Result("ListSessions", []yard.Session{{ID: "s1", Bead: "yt-other"}, {ID: "s2", Bead: "yt-run", Stopped: true}})
	if y.Len() != beforeY || req("POST", "/mini/api/beads/yt-run/interrupt", hdr).Code != 404 || len(y.Called("InterruptSession")) != 0 {
		t.Fatalf("interrupt guard: yard=%d calls=%+v", y.Len(), y.Called("InterruptSession"))
	}
	y.Refuse("ListSessions", "not-found")
	if req("GET", "/mini/api/beads/yt-gone/screen", hdr).Code != 404 || req("POST", "/mini/api/beads/yt-gone/interrupt", hdr).Code != 404 {
		t.Fatalf("not-found ListSessions did not 404")
	}
	y.Result("ListSessions", live)
	y.Refuse("InterruptSession", "not-found")
	if req("POST", "/mini/api/beads/yt-run/interrupt", hdr).Code != 404 {
		t.Fatalf("gone session interrupt did not 404")
	}
	y.Result("InterruptSession", map[string]bool{"ok": true})
	w = req("POST", "/mini/api/beads/yt-run/interrupt", hdr)
	if calls := y.Called("InterruptSession"); w.Code != 200 || !strings.Contains(w.Body.String(), `"session":"s9"`) || len(calls) != 2 || calls[1].Body["session"] != "s9" {
		t.Fatalf("interrupt 200: %d %s calls=%+v", w.Code, w.Body, calls)
	}
}

func TestMiniETAOrder(t *testing.T) {
	beads := []yard.FlowBead{{Bead: "yt-a", Title: "A", Working: true}, {Bead: "yt-b", Title: "B", Working: true}}
	board := &yard.FlowsBoard{Depots: []yard.FlowsDepot{{Name: "d", Flows: []yard.FlowsFlow{{Name: "f",
		Stages: []yard.FlowsStage{{Stage: "new", Group: "g", Beads: beads}}}}}}}
	arrivals := &yard.ArrivalBoard{Rows: []yard.ArrivalRow{
		{Bead: "yt-b", Platform: "new", Expected: "~2m"},
		{Bead: "yt-a", Platform: "new", Expected: "~9m"},
		{Bead: "yt-gone", Platform: "new", Expected: "~1m"},
	}}
	got := buildHome("y", board, nil, nil, arrivals, config.CardFilter{})
	if len(got.Parcels) != 2 || got.Parcels[0].ID != "yt-a" || got.Parcels[1].ID != "yt-b" {
		t.Fatalf("attention order kept: %+v", got.Parcels)
	}
	a, b := got.Parcels[0], got.Parcels[1]
	if a.ETARank == nil || *a.ETARank != 1 || a.Expected != "~9m" ||
		b.ETARank == nil || *b.ETARank != 0 || b.Expected != "~2m" {
		t.Fatalf("eta attach: %+v %+v", a, b)
	}
	plain := buildHome("y", board, nil, nil, nil, config.CardFilter{})
	if plain.Parcels[0].ETARank != nil || plain.Parcels[1].ETARank != nil {
		t.Fatalf("nil arrivals must omit eta_rank: %+v", plain.Parcels)
	}
}

func must0(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
