package mini

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/store"
	"yardr-tg/internal/testutil"
	"yardr-tg/internal/yard"
)

func TestMiniBasePath(t *testing.T) {
	cfg := config.Config{Yard: "fixture-yard", Language: "en", Bot: config.Bot{UserID: 7},
		Mini: config.Mini{Enabled: true, BasePath: "/example", LocalReadURL: "http://127.0.0.1:8793", MaxAgeSeconds: 3600}}
	s, err := New(Options{Config: &cfg, BotToken: testToken, BotUsername: "fixture_bot"})
	must0(t, err)
	valid := signInitData(time.Now(), 0, `{"id":7}`, "")
	for _, tc := range []struct {
		name, path, auth string
		want             int
	}{
		{"shell", "/example", "", 200},
		{"shell slash", "/example/", "", 200},
		{"old shell gone", "/mini", "", 404},
		{"old shell slash gone", "/mini/", "", 404},
		{"bootstrap", "/example/api/bootstrap", valid, 200},
		{"bootstrap unauth", "/example/api/bootstrap", "", 403},
		{"old bootstrap gone", "/mini/api/bootstrap", valid, 404},
		{"unknown API", "/example/api/unknown", valid, 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, r := httptest.NewRecorder(), httptest.NewRequest("GET", tc.path, nil)
			if tc.auth != "" {
				r.Header.Set(initDataHeader, tc.auth)
			}
			s.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("GET %s: %d, want %d", tc.path, w.Code, tc.want)
			}
		})
	}
}

func TestMiniShellGzipAndParallelReads(t *testing.T) {
	now := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	hdr := signInitData(now, 0, `{"id":7}`, "")
	y := testutil.NewYard(t)

	barrier := func(n int) func(context.Context) {
		var wg sync.WaitGroup
		wg.Add(n)
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		return func(ctx context.Context) {
			wg.Done()
			select {
			case <-done:
			case <-ctx.Done():
			}
		}
	}

	homeWait, beadWait := barrier(4), barrier(4)
	for m, res := range map[string]any{"Flows": yard.FlowsBoard{}, "Cards": []any{}, "Waiting": []any{}, "Arrivals": yard.ArrivalBoard{}} {
		y.Handle(m, func(w http.ResponseWriter, r *http.Request) {
			homeWait(r.Context())
			testutil.JSON(w, 200, map[string]any{"result": res})
		})
	}
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		beadWait(r.Context())
		testutil.JSON(w, 200, localBeadPage{Bead: &yard.Bead{ID: "yt-p", Stage: "new", Status: "open"}})
	}))
	defer local.Close()
	for m, res := range map[string]any{"Bead": yard.BeadView{ID: "yt-p", Stage: "new"}, "Links": []any{}, "BeadMoves": []any{}} {
		y.Handle(m, func(w http.ResponseWriter, r *http.Request) {
			beadWait(r.Context())
			testutil.JSON(w, 200, map[string]any{"result": res})
		})
	}

	cfg := config.Config{Yard: "example", Language: "en", Bot: config.Bot{UserID: 7},
		Mini: config.Mini{Enabled: true, LocalReadURL: local.URL, MaxAgeSeconds: 3600}}
	s, err := New(Options{Config: &cfg, BotToken: testToken, Yard: y.Client(t, "nick"), Now: func() time.Time { return now }})
	must0(t, err)

	req := func(path, enc, inm, auth string) *httptest.ResponseRecorder {
		w, r := httptest.NewRecorder(), httptest.NewRequest("GET", path, nil)
		if enc != "" {
			r.Header.Set("Accept-Encoding", enc)
		}
		if inm != "" {
			r.Header.Set("If-None-Match", inm)
		}
		if auth != "" {
			r.Header.Set(initDataHeader, auth)
		}
		s.ServeHTTP(w, r)
		return w
	}
	w := req("/mini/", "br, gzip", "", "")
	if w.Code != 200 || w.Header().Get("Content-Encoding") != "gzip" || w.Header().Get("Vary") != "Accept-Encoding" ||
		w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("ETag") == "" {
		t.Fatalf("gzip shell: code=%d hdr=%v", w.Code, w.Header())
	}
	gz, err := gzip.NewReader(bytes.NewReader(w.Body.Bytes()))
	must0(t, err)
	raw, err := io.ReadAll(gz)
	must0(t, err)
	if !bytes.Equal(raw, indexHTML) {
		t.Fatal("gzip shell mismatch")
	}
	if w304 := req("/mini/", "gzip", w.Header().Get("ETag"), ""); w304.Code != 304 || w304.Body.Len() != 0 {
		t.Fatalf("shell 304: code=%d len=%d", w304.Code, w304.Body.Len())
	}
	if wQ0 := req("/mini/", "gzip;q=0", "", ""); wQ0.Code != 200 || wQ0.Header().Get("Content-Encoding") != "" {
		t.Fatalf("q=0 shell: code=%d enc=%q", wQ0.Code, wQ0.Header().Get("Content-Encoding"))
	}

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	for _, path := range []string{"/mini/api/home", "/mini/api/beads/yt-p"} {
		wp, rp := httptest.NewRecorder(), httptest.NewRequest("GET", path, nil).WithContext(ctx)
		rp.Header.Set(initDataHeader, hdr)
		s.ServeHTTP(wp, rp)
		if wp.Code != 200 {
			t.Fatalf("parallel %s: code=%d body=%s", path, wp.Code, wp.Body.String())
		}
	}
}

func TestMiniEvents(t *testing.T) {
	y, st := testutil.NewYard(t), testutil.OpenStore(t)
	_, err := st.AdvanceCursor(t.Context(), store.CursorYardEventSeq, 0, time.Now())
	must0(t, err)
	yc := y.Client(t, "nick")
	stream, err := yc.NewStream(yard.StreamOptions{Cursor: st, MinBackoff: 10 * time.Millisecond})
	must0(t, err)
	sctx, scancel := context.WithCancel(context.Background())
	sdone := make(chan struct{})
	go func() { defer close(sdone); _ = stream.Run(sctx) }()
	t.Cleanup(func() { scancel(); <-sdone })
	testutil.Wait(t, "yard stream", func() bool { return len(y.OpenedAfter()) > 0 })

	cfg := config.Config{Yard: "example", Language: "en", Bot: config.Bot{UserID: 7},
		Mini: config.Mini{Enabled: true, MaxAgeSeconds: 3600}}
	s, err := New(Options{Config: &cfg, BotToken: testToken, Yard: yc, Stream: stream})
	must0(t, err)
	s.eventKeepalive = 40 * time.Millisecond
	ts := httptest.NewServer(s)
	t.Cleanup(func() { s.Close(); ts.Close() })

	open := func(ctx context.Context, method, hdr, cookie string) *http.Response {
		req, err := http.NewRequestWithContext(ctx, method, ts.URL+"/mini/api/events", nil)
		must0(t, err)
		req.Header.Set(initDataHeader, hdr)
		if cookie != "" {
			req.Header.Set("Cookie", "initData="+cookie)
		}
		resp, err := ts.Client().Do(req)
		must0(t, err)
		return resp
	}
	valid := signInitData(time.Now(), 0, `{"id":7}`, "")
	if r := open(t.Context(), "GET", "", valid); r.Body.Close() != nil || r.StatusCode != 403 {
		t.Fatalf("cookie auth: %d", r.StatusCode)
	}
	if r := open(t.Context(), "POST", valid, ""); r.Body.Close() != nil || r.StatusCode != 404 {
		t.Fatalf("post events: %d", r.StatusCode)
	}

	c1ctx, c1cancel := context.WithCancel(t.Context())
	c2ctx, c2cancel := context.WithCancel(t.Context())
	r1, r2 := open(c1ctx, "GET", valid, ""), open(c2ctx, "GET", valid, "")
	defer func() { c1cancel(); c2cancel(); r1.Body.Close(); r2.Body.Close() }()
	if r1.StatusCode != 200 || r1.Header.Get("Content-Type") != "text/event-stream; charset=utf-8" ||
		r1.Header.Get("X-Accel-Buffering") != "no" || r1.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("headers: code=%d %v", r1.StatusCode, r1.Header)
	}
	sc1, sc2 := bufio.NewScanner(r1.Body), bufio.NewScanner(r2.Body)
	next := func(sc *bufio.Scanner) string {
		for sc.Scan() {
			if l := sc.Text(); l != "" {
				return l
			}
		}
		t.Fatalf("stream ended: %v", sc.Err())
		return ""
	}
	if next(sc1) != ": ok" || next(sc2) != ": ok" || s.events.clientCount() != 2 {
		t.Fatalf("connect: clients=%d", s.events.clientCount())
	}
	y.Events <- `{"seq":1,"kind":"bead_moved","actor":"secret-actor","at":"2026-12-10T08:00:00Z","bead":"yt-1","data":{"secret":"no-leak"}}`
	y.Events <- `{"seq":2,"kind":"flow_changed","actor":"yard","at":"2026-12-10T08:00:01Z"}`
	for i, sc := range []*bufio.Scanner{sc1, sc2} {
		var got []string
		for len(got) < 2 {
			if l := next(sc); strings.Contains(l, "no-leak") || strings.Contains(l, "secret-actor") {
				t.Fatalf("client %d leaked: %s", i, l)
			} else if strings.HasPrefix(l, "data: ") {
				got = append(got, l)
			}
		}
		if got[0] != `data: {"seq":1,"kind":"bead_moved","bead":"yt-1"}` || got[1] != `data: {"seq":2,"kind":"flow_changed"}` {
			t.Fatalf("client %d ticks=%v", i, got)
		}
	}
	for next(sc1) != ": keepalive" {
	}

	// Disconnect client 1; stalled client 2 & full buffer coalesce without blocking yard.Stream cursor.
	c1cancel()
	r1.Body.Close()
	testutil.Wait(t, "c1 cleanup", func() bool { return s.events.clientCount() == 1 })
	slow, _ := s.events.add()
	defer s.events.remove(slow)
	const lastSeq = eventClientBuffer + 12
	for seq := uint64(3); seq <= lastSeq; seq++ {
		y.Events <- `{"seq":` + strconv.FormatUint(seq, 10) + `,"kind":"bead_moved","actor":"a","at":"2026-12-10T08:00:02Z","bead":"yt-burst"}`
	}
	testutil.Wait(t, "cursor advance", func() bool { v, ok, _ := st.Cursor(t.Context(), store.CursorYardEventSeq); return ok && v == lastSeq })
	var newest eventTick
	for len(slow) > 0 {
		newest = <-slow
	}
	c2cancel()
	r2.Body.Close()
	s.events.remove(slow)
	testutil.Wait(t, "c2 cleanup", func() bool { return s.events.clientCount() == 0 })
	if newest.Seq != lastSeq {
		t.Fatalf("newest=%+v want %d", newest, lastSeq)
	}

	// Long-lived stream closes when initData replay window expires.
	baseSec := time.Unix(time.Now().Unix(), 0)
	s.maxAge = time.Since(baseSec) + 80*time.Millisecond
	expCtx, expCancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer expCancel()
	expResp := open(expCtx, "GET", signInitData(baseSec, 0, `{"id":7}`, ""), "")
	defer expResp.Body.Close()
	if _, err := io.Copy(io.Discard, expResp.Body); err != nil || expCtx.Err() != nil {
		t.Fatalf("replay expiry: err=%v ctx=%v", err, expCtx.Err())
	}
}
