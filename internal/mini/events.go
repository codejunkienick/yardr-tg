package mini

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"yardr-tg/internal/yard"
)

const (
	eventKeepaliveInterval = 25 * time.Second
	eventWriteTimeout      = 10 * time.Second
	eventClientBuffer      = 32
	eventMaxClients        = 32
)

var (
	sseConnected = []byte(": ok\n\n")
	sseKeepalive = []byte(": keepalive\n\n")
)

type eventTick struct {
	Seq  uint64 `json:"seq"`
	Kind string `json:"kind"`
	Bead string `json:"bead,omitempty"`
}

// eventHub fans out yard.Stream events to connected Mini App SSE clients
// without ever blocking yard.Stream's dispatch loop or cursor commit.
type eventHub struct {
	sub       *yard.Subscription
	mu        sync.Mutex
	clients   map[chan eventTick]struct{}
	closed    bool
	done      chan struct{}
	closeOnce sync.Once
}

func newEventHub(stream *yard.Stream) *eventHub {
	if stream == nil {
		return nil
	}
	h := &eventHub{
		clients: make(map[chan eventTick]struct{}),
		done:    make(chan struct{}),
	}
	h.sub = stream.Subscribe("mini-events", h.publish)
	return h
}

func (h *eventHub) publish(_ context.Context, e yard.Event) {
	tick := eventTick{Seq: e.Seq, Kind: e.Kind, Bead: e.Bead}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || len(h.clients) == 0 {
		return
	}
	for ch := range h.clients {
		select {
		case ch <- tick:
		default:
			// Drop oldest buffered tick to retain the newest without stalling yard.Stream.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- tick:
			default:
			}
		}
	}
}

func (h *eventHub) add() (chan eventTick, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || len(h.clients) >= eventMaxClients {
		return nil, false
	}
	ch := make(chan eventTick, eventClientBuffer)
	h.clients[ch] = struct{}{}
	return ch, true
}

func (h *eventHub) remove(ch chan eventTick) {
	h.mu.Lock()
	delete(h.clients, ch)
	h.mu.Unlock()
}

func (h *eventHub) clientCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.clients)
}

func (h *eventHub) close() {
	h.closeOnce.Do(func() {
		h.mu.Lock()
		h.closed = true
		h.mu.Unlock()
		close(h.done)
		if h.sub != nil {
			h.sub.Close()
		}
	})
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request, expiresAt time.Time) {
	if s.events == nil {
		writeError(w, http.StatusServiceUnavailable, "events unavailable")
		return
	}
	remaining := expiresAt.Sub(s.now())
	if remaining <= 0 {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	ch, ok := s.events.add()
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "events unavailable")
		return
	}
	defer s.events.remove(ch)

	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("X-Accel-Buffering", "no")
	h.Add("Vary", initDataHeader)
	w.WriteHeader(http.StatusOK)

	rc := http.NewResponseController(w)
	if !writeEventChunk(w, rc, sseConnected) {
		return
	}

	ka := s.eventKeepalive
	if ka <= 0 {
		ka = eventKeepaliveInterval
	}
	keepalive := time.NewTicker(ka)
	defer keepalive.Stop()
	expiry := time.NewTimer(remaining)
	defer expiry.Stop()

	var buf bytes.Buffer
	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.events.done:
			return
		case <-expiry.C:
			return
		case <-keepalive.C:
			if s.now().After(expiresAt) {
				return
			}
			if !writeEventChunk(w, rc, sseKeepalive) {
				return
			}
		case tick := <-ch:
			if s.now().After(expiresAt) {
				return
			}
			raw, err := json.Marshal(tick)
			if err != nil {
				continue
			}
			buf.Reset()
			buf.WriteString("data: ")
			buf.Write(raw)
			buf.WriteString("\n\n")
			if !writeEventChunk(w, rc, buf.Bytes()) {
				return
			}
		}
	}
}

func writeEventChunk(w http.ResponseWriter, rc *http.ResponseController, data []byte) bool {
	_ = rc.SetWriteDeadline(time.Now().Add(eventWriteTimeout))
	if _, err := w.Write(data); err != nil {
		return false
	}
	if err := rc.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return false
	}
	_ = rc.SetWriteDeadline(time.Time{})
	return true
}
