package yard

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// call is one request the fake yard took.
type call struct {
	Method string
	Body   string
	Header http.Header
}

// reply is what the fake yard answers a call: a status and a body.
type reply struct {
	Status int
	Body   string
}

// fakeYard serves yard.sock in a short temp dir: /call/<Method> from
// replies queued per method, and /events from events.
type fakeYard struct {
	t      *testing.T
	dir    string
	socket string
	srv    *http.Server

	mu      sync.Mutex
	calls   []call
	replies map[string][]reply
	// events is called for each GET /events with its after.
	events func(w http.ResponseWriter, r *http.Request, after string)
	opened []string
}

func newFakeYard(t *testing.T) *fakeYard {
	t.Helper()
	// A unix socket path is short: t.TempDir's can be too long.
	dir, err := os.MkdirTemp("", "yt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	f := &fakeYard{t: t, dir: dir, socket: filepath.Join(dir, "yard.sock"), replies: map[string][]reply{}}
	f.listen()
	return f
}

func (f *fakeYard) listen() {
	ln, err := net.Listen("unix", f.socket)
	if err != nil {
		f.t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /call/{method}", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		m := r.PathValue("method")
		f.mu.Lock()
		f.calls = append(f.calls, call{Method: m, Body: string(body), Header: r.Header.Clone()})
		var rep reply
		if q := f.replies[m]; len(q) > 0 {
			rep = q[0]
			if len(q) > 1 {
				f.replies[m] = q[1:]
			}
		} else {
			rep = reply{200, `{"error":{"code":"error","message":"no such method ` + m + `"}}`}
		}
		f.mu.Unlock()
		if rep.Status == -1 { // hang up without an answer
			hj, _ := w.(http.Hijacker)
			conn, _, _ := hj.Hijack()
			conn.Close()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(rep.Status)
		io.WriteString(w, rep.Body)
	})
	mux.HandleFunc("GET /events", func(w http.ResponseWriter, r *http.Request) {
		after := r.URL.Query().Get("after")
		f.mu.Lock()
		f.opened = append(f.opened, after)
		ev := f.events
		f.mu.Unlock()
		if ev == nil {
			http.Error(w, "no", http.StatusNotFound)
			return
		}
		ev(w, r, after)
	})
	f.srv = &http.Server{Handler: mux}
	go f.srv.Serve(ln)
	f.t.Cleanup(func() { f.srv.Close() })
}

// answer queues replies to method, the last answered for good.
func (f *fakeYard) answer(method string, rs ...reply) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replies[method] = append(f.replies[method], rs...)
}

// result queues {"result": result} to method.
func (f *fakeYard) result(method, result string) {
	f.answer(method, reply{200, `{"result":` + result + `}`})
}

func (f *fakeYard) taken() []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]call(nil), f.calls...)
}

func (f *fakeYard) openedAfter() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.opened...)
}

func (f *fakeYard) client(t *testing.T) *Client {
	t.Helper()
	c, err := NewClient(Options{Socket: f.socket, Source: "tgbridge", Actor: "nick",
		Timeout: 2 * time.Second, RetryFor: 300 * time.Millisecond, RetryEvery: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// sameJSON fails unless got and want are the same JSON value.
func sameJSON(t *testing.T, what, got, want string) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal([]byte(got), &g); err != nil {
		t.Fatalf("%s: got no JSON: %v", what, err)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatalf("%s: want no JSON: %v", what, err)
	}
	gb, _ := json.Marshal(g)
	wb, _ := json.Marshal(w)
	if string(gb) != string(wb) {
		t.Fatalf("%s:\n got %s\nwant %s", what, gb, wb)
	}
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return c
}

// future adds a field no yardr has today to a JSON object.
func future(obj string) string {
	obj = strings.TrimSpace(obj)
	if obj == "{}" {
		return `{"zz_future":{"a":[1,2]}}`
	}
	return `{"zz_future":{"a":[1,2]},` + obj[1:]
}
