package yard

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// hookYard is the yard's hook listener on loopback, answering from a list.
type hookYard struct {
	srv     *httptest.Server
	mu      sync.Mutex
	bodies  []string
	secrets []string
	answers []reply
}

func newHookYard(t *testing.T, answers ...reply) *hookYard {
	h := &hookYard{answers: answers}
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		h.mu.Lock()
		h.bodies = append(h.bodies, string(body))
		h.secrets = append(h.secrets, r.Header.Get(HookSecretHeader))
		a := h.answers[0]
		if len(h.answers) > 1 {
			h.answers = h.answers[1:]
		}
		h.mu.Unlock()
		if r.URL.Path != "/hooks/tgbridge" || r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		if a.Status == -1 {
			hj, _ := w.(http.Hijacker)
			c, _, _ := hj.Hijack()
			c.Close()
			return
		}
		w.WriteHeader(a.Status)
		io.WriteString(w, a.Body)
	}))
	t.Cleanup(h.srv.Close)
	return h
}

func (h *hookYard) hook(t *testing.T) *Hook {
	t.Helper()
	hk, err := NewHook(h.srv.URL+"/hooks/tgbridge", "s3cret-value")
	if err != nil {
		t.Fatal(err)
	}
	hk.wait = time.Millisecond
	return hk
}

func (h *hookYard) posts() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.bodies)
}

func inbound() Inbound {
	thread := int64(42)
	reply := "100"
	conv := Conversation(-1001, thread)
	return Inbound{
		ID: DeliveryID(555, conv, "101"), Kind: KindMessage, Chat: "-1001", Conversation: conv, Topic: "build",
		ThreadID: &thread, MessageID: "101", ReplyTo: &reply, From: InboundFrom{ID: "7", Name: "Nick"},
		Text: "[topic: build]\nhello", Forwarded: true,
		ReceivedAt: time.Date(2026, 12, 2, 15, 0, 0, 0, time.FixedZone("+05", 5*3600)),
	}
}

// The body is the Python bridge's, field for field, and the secret goes in
// its header; a 5xx and a lost answer are tried again, and the seq the yard
// recorded is returned.
func TestHookDeliverShapeAndRetry(t *testing.T) {
	y := newHookYard(t, reply{502, ""}, reply{-1, ""}, reply{200, `{"seq":7,"new":true}`})
	seq, err := y.hook(t).Deliver(ctx(t), inbound())
	if err != nil || seq != 7 {
		t.Fatalf("seq %d %v", seq, err)
	}
	if y.posts() != 3 {
		t.Fatalf("%d posts, want 3", y.posts())
	}
	for i, b := range y.bodies {
		if b != y.bodies[0] || y.secrets[i] != "s3cret-value" {
			t.Fatalf("post %d differs from the first, or carries no secret", i)
		}
	}
	sameJSON(t, "body", y.bodies[0], `{
		"id": "555:-1001:topic:42:101", "kind": "message", "chat": "-1001",
		"conversation": "-1001:topic:42", "topic": "build", "thread_id": 42,
		"message_id": "101", "reply_to": "100", "from": {"id": "7", "name": "Nick"},
		"text": "[topic: build]\nhello", "forwarded": true, "received_at": "2026-12-02T10:00:00Z"}`)

	// The general topic of a chat: thread and reply are null, not absent.
	m := inbound()
	m.ThreadID, m.ReplyTo, m.Conversation, m.Topic = nil, nil, Conversation(-1001, 0), "general"
	y = newHookYard(t, reply{200, `{"seq":8}`})
	if _, err := y.hook(t).Deliver(ctx(t), m); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(y.bodies[0], `"thread_id":null`) || !strings.Contains(y.bodies[0], `"reply_to":null`) ||
		!strings.Contains(y.bodies[0], `"conversation":"-1001"`) {
		t.Fatalf("body %s", y.bodies[0])
	}
}

func TestHookDeliverRefusals(t *testing.T) {
	cases := []struct {
		name  string
		reps  []reply
		is    error
		posts int
	}{
		{"refused 4xx is not tried again", []reply{{403, "bad secret"}}, nil, 1},
		{"5xx past the tries", []reply{{500, ""}}, nil, HookTries},
		{"dropped sender", []reply{{200, `{"dropped":true}`}}, ErrDropped, 1},
		{"no seq", []reply{{200, `{}`}}, ErrUnconfirmed, 1},
		{"zero seq", []reply{{200, `{"seq":0}`}}, ErrUnconfirmed, 1},
		{"negative seq", []reply{{200, `{"seq":-3}`}}, ErrUnconfirmed, 1},
		{"no JSON", []reply{{200, `sekrit`}}, ErrUnconfirmed, 1},
		{"redirect is an answer", []reply{{307, ""}}, nil, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			y := newHookYard(t, tc.reps...)
			_, err := y.hook(t).Deliver(ctx(t), inbound())
			if err == nil {
				t.Fatal("delivered")
			}
			if tc.is != nil && !errors.Is(err, tc.is) {
				t.Fatalf("err %v, want %v", err, tc.is)
			}
			if y.posts() != tc.posts {
				t.Fatalf("%d posts, want %d", y.posts(), tc.posts)
			}
			if strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), "sekrit") || strings.Contains(err.Error(), "hello") {
				t.Fatalf("err %q carries a secret or text", err)
			}
		})
	}
}

// A redirect is never followed: the secret would go where it points.
func TestHookDoesNotFollowRedirect(t *testing.T) {
	var hit atomic.Int32
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit.Add(1) }))
	defer elsewhere.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+"/hooks/tgbridge", http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	hk, err := NewHook(redirect.URL+"/hooks/tgbridge", "s3cret-value")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hk.Deliver(ctx(t), inbound()); err == nil {
		t.Fatal("delivered through a redirect")
	}
	if hit.Load() != 0 {
		t.Fatal("followed the redirect with the secret")
	}
}

func TestNewHookRefusesBadSettings(t *testing.T) {
	for _, u := range []string{"http://example.com:80/hooks/x", "https://127.0.0.1:1/hooks/x", "http://127.0.0.1:1/other"} {
		if _, err := NewHook(u, "s"); err == nil {
			t.Errorf("%s taken", u)
		}
	}
	if _, err := NewHook("http://127.0.0.1:8797/hooks/tgbridge", ""); err == nil {
		t.Error("no secret taken")
	}
}
