package testutil

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type spyTB struct {
	testing.TB
	mu   sync.Mutex
	errs []string
}

func (s *spyTB) Errorf(format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.errs = append(s.errs, fmt.Sprintf(format, args...))
}

func (s *spyTB) errors() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.errs...)
}

func TestTelegramCanceledAndMalformedBodies(t *testing.T) {
	t.Run("canceled mid-body is ignored", func(t *testing.T) {
		spy := &spyTB{TB: t}
		f := &Telegram{t: spy, msgs: map[int64]*Message{}, Updates: make(chan []map[string]any, 1)}
		entered := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(entered)
			f.ServeHTTP(w, r)
		}))

		pr, pw := io.Pipe()
		ctx, cancel := context.WithCancel(context.Background())
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/bot123:secret/getUpdates", pr)
		if err != nil {
			t.Fatal(err)
		}
		req.ContentLength = 32
		req.Header.Set("Content-Type", "application/json")

		done := make(chan error, 1)
		go func() {
			resp, err := srv.Client().Do(req)
			if err == nil {
				resp.Body.Close()
			}
			done <- err
		}()
		go func() { _, _ = pw.Write([]byte(`{"offset":`)) }()

		<-entered
		cancel()
		_ = pw.Close()
		<-done
		srv.Close()

		if errs := spy.errors(); len(errs) != 0 {
			t.Fatalf("canceled request reported errors: %v", errs)
		}
		if f.Len() != 0 {
			t.Fatalf("canceled request recorded %d calls, want 0", f.Len())
		}
	})

	for _, tc := range []struct {
		name, method, body string
	}{
		{"invalid json", "sendMessage", "{bad"},
		{"empty body", "getUpdates", ""},
	} {
		t.Run("malformed "+tc.name, func(t *testing.T) {
			spy := &spyTB{TB: t}
			f := &Telegram{t: spy, msgs: map[int64]*Message{}, Updates: make(chan []map[string]any, 1)}
			srv := httptest.NewServer(f)
			defer srv.Close()

			resp, err := srv.Client().Post(srv.URL+"/bot123:secret/"+tc.method, "application/json", strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()

			errs := spy.errors()
			if len(errs) != 1 || !strings.HasPrefix(errs[0], tc.method+" body:") {
				t.Fatalf("got errors %v, want 1 error with prefix %q", errs, tc.method+" body:")
			}
		})
	}
}

func TestTelegramRecordsGetFile(t *testing.T) {
	f, c := NewTelegram(t)
	f.Files["known"] = []byte("ok")
	if _, err := c.GetFile(context.Background(), "known"); err != nil {
		t.Fatalf("known GetFile: %v", err)
	}
	if _, err := c.GetFile(context.Background(), "missing"); err == nil {
		t.Fatal("missing GetFile unexpectedly succeeded")
	}
	got := f.Called("getFile")
	if len(got) != 2 || got[0].Body["file_id"] != "known" || got[1].Body["file_id"] != "missing" {
		t.Fatalf("recorded getFile calls = %+v, want [known missing]", got)
	}
}
