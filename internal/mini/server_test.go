package mini

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"yardr-tg/internal/config"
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
