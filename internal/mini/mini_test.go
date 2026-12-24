package mini

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/html"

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
		{"unauth inbox", "GET", "/mini/api/inbox", "", s, 403},
		{"query inbox", "GET", "/mini/api/inbox?initData=" + valid, "", s, 403},
		{"disabled inbox", "GET", "/mini/api/inbox", valid, disabled, 404},
		{"post inbox", "POST", "/mini/api/inbox", valid, s, 404},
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
				if b := w.Body.String(); !strings.Contains(b, `<html lang="ru">`) || !strings.Contains(b, "<title>Трекер посылок</title>") || !strings.Contains(b, "Откройте приложение в Telegram.") {
					t.Error("expected localized Russian shell")
				}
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
					!strings.Contains(csp, "form-action 'none'") ||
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
	y.Result("Routes", `[{"name":"Other","depot":"elsewhere","stage":"new","group":"builders"},
		{"name":"Quick build","stage":"new","group":"builders","future":true,
			"avoid":{"by":"family","stages":["review","repair"]},"prefer":[{"stages":["review"],"from":"a","to":["b"]}]},
		{"stage":"review","group":"reviewers"}]`)
	y.Result("Groups", `[{"name":"builders","config":{"model_family":"alpha","route_model":"a","other":"private-marker"}}]`)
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
		{ID: "ask:yt-default:12", Kind: yard.CardKindAsk, State: yard.CardOpen, Bead: "yt-default", Title: "EN card", AskI18n: yard.AskI18n{I18nKey: "ask.stage.moves", I18nParams: map[string]any{"bead": "yt-default", "title": "Fix", "asking_stage": "new"}}, Since: t30, Default: []int{1}, DefaultAt: &deadline},
		{ID: "ask:yt-ask:13", Kind: yard.CardKindAsk, State: yard.CardOpen, Bead: "yt-ask", Since: t30.Add(-time.Minute), Default: []int{1}, DefaultAt: &deadline},
	})

	cfg := config.Config{Yard: "example", Language: "ru", Bot: config.Bot{UserID: 7},
		Mini: config.Mini{Enabled: true, MaxAgeSeconds: 3600}}
	s, err := New(Options{Config: &cfg, BotToken: testToken, Yard: y.Client(t, "nick"), Now: func() time.Time { return now }})
	must0(t, err)
	hdr := signInitData(now, 0, `{"id":7}`, "")
	w := miniReq(s, "GET", "/mini/api/home", hdr, "")
	if w.Code != 200 {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if len(y.Called("ListBeads", "UserAsks")) != 0 || len(y.Called("Flows")) != 1 || len(y.Called("Cards")) != 1 || len(y.Called("Arrivals")) != 1 || len(y.Called("Limits")) != 1 {
		t.Fatalf("unexpected RPC calls: %+v", y.Called("Flows", "Cards", "Arrivals", "Limits", "ListBeads", "UserAsks"))
	}
	var got homeResponse
	must0(t, json.Unmarshal(w.Body.Bytes(), &got))
	wantRoute := lineRoute{RouteName: "Quick build", RouteAvoid: "family:review,repair", RoutePrefer: 1, ModelFamily: "alpha", RouteModel: "a"}
	if got.Lines[0].Stages[0].lineRoute != wantRoute || got.Lines[0].Stages[1].lineRoute != (lineRoute{}) || strings.Contains(w.Body.String(), "private-marker") {
		t.Fatal("route matched wrong stage or depot")
	}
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
			(id == "yt-default" && (p.DefaultAt == nil || !p.DefaultAt.Equal(deadline) || p.Title != "Этап new задаёт вопрос перед продолжением — yt-default: Fix")) ||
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
	w304 := miniReqTag(s, "/mini/api/home", hdr, etag)
	if w304.Code != 304 || w304.Body.Len() != 0 {
		t.Fatalf("home 304: code=%d body=%d", w304.Code, w304.Body.Len())
	}
	if wUnauth := miniReqTag(s, "/mini/api/home", "", etag); wUnauth.Code != 403 {
		t.Fatalf("home unauth etag: code=%d", wUnauth.Code)
	}
	y.Handle("Waiting", func(w http.ResponseWriter, _ *http.Request) {
		testutil.JSON(w, 500, map[string]string{"error": "boom"})
	})
	y.Handle("Limits", func(w http.ResponseWriter, _ *http.Request) {
		testutil.JSON(w, 500, map[string]string{"error": "limits down"})
	})
	wPart := miniReq(s, "GET", "/mini/api/home", hdr, "")
	var part homeResponse
	if wPart.Code != 200 || json.Unmarshal(wPart.Body.Bytes(), &part) != nil || !part.MovesUnavailable || part.Counts.YourTurn != 3 || len(part.Quota) != 0 {
		t.Fatalf("partial home: code=%d unavail=%v counts=%+v quota=%+v", wPart.Code, part.MovesUnavailable, part.Counts, part.Quota)
	}
	s.limitsTimeout = 30 * time.Millisecond
	y.Handle("Limits", func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	start := time.Now()
	wSlow := miniReq(s, "GET", "/mini/api/home", hdr, "")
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
	got := buildHome("example", board, lineRouting{}, cards, nil, nil, config.CardFilter{}, nil)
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
	got := buildLines(board, nil, lineRouting{})
	st := got[0].Stages
	if len(got) != 1 || len(st) != 2 || st[0].Flow != "a, b" || st[0].Open != 2 || st[1].Flow != "c" || st[1].Open != 1 {
		t.Fatalf("stages=%+v", st)
	}
	quick := "quick"
	board.Depots[0].Flows[0].Type = quick
	routing := lineRouting{routes: []yard.Route{{Stage: "build", Group: "g", Type: &quick, Avoid: &yard.RouteAvoid{By: "model", Stages: []string{"repair"}}}}}
	if stages := buildLines(board, nil, routing)[0].Stages; len(stages) != 3 || stages[0].RouteAvoid != "model:repair" || stages[1].RouteAvoid != "" {
		t.Fatal("different route policies merged")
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
	got := buildHome("y", board, lineRouting{}, nil, nil, arrivals, config.CardFilter{}, nil)
	if len(got.Parcels) != 2 || got.Parcels[0].ID != "yt-a" || got.Parcels[1].ID != "yt-b" {
		t.Fatalf("attention order kept: %+v", got.Parcels)
	}
	a, b := got.Parcels[0], got.Parcels[1]
	if a.ETARank == nil || *a.ETARank != 1 || a.Expected != "~9m" ||
		b.ETARank == nil || *b.ETARank != 0 || b.Expected != "~2m" {
		t.Fatalf("eta attach: %+v %+v", a, b)
	}
	plain := buildHome("y", board, lineRouting{}, nil, nil, nil, config.CardFilter{}, nil)
	if plain.Parcels[0].ETARank != nil || plain.Parcels[1].ETARank != nil {
		t.Fatalf("nil arrivals must omit eta_rank: %+v", plain.Parcels)
	}
}

func miniReq(s *Server, method, path, auth, body string) *httptest.ResponseRecorder {
	w, r := httptest.NewRecorder(), httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set(initDataHeader, auth)
	s.ServeHTTP(w, r)
	return w
}

func miniReqTag(s *Server, path, auth, tag string) *httptest.ResponseRecorder {
	w, r := httptest.NewRecorder(), httptest.NewRequest("GET", path, nil)
	r.Header.Set(initDataHeader, auth)
	r.Header.Set("If-None-Match", tag)
	s.ServeHTTP(w, r)
	return w
}

func must0(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
