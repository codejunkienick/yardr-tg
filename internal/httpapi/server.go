// Package httpapi is the bridge's loopback /v1/* API, drop-in for the
// Python bridge's yard_api.py and the tgbridge source pack: every route but
// /v1/health takes Authorization: Bearer <callback secret>, compared in
// constant time; every answer is one JSON object, and no answer, error or
// log line carries a secret, a token or the raw text of a refused request.
package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"yardr-tg/internal/cards"
	"yardr-tg/internal/config"
	"yardr-tg/internal/hubs"
	"yardr-tg/internal/mini"
	"yardr-tg/internal/relay"
	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// MaxBody is the request bound (the Python bridge's YARD_API_MAX_BODY).
const MaxBody = 256 << 10

// Options configure a Server. Cards is nil unless this bridge owns the
// yard's native cards.
type Options struct {
	Config *config.Config
	Secret string
	Bot    *tg.Client
	Store  *store.Store
	Relay  *relay.Relay
	Cards  *cards.Service
	Yard   *yard.Client  // nil without [yardr] home and operator
	Hubs   *hubs.Service // nil without [yardr] home and operator
	Mini   *mini.Server  // nil when [mini] is disabled
	Log    *slog.Logger
	Now    func() time.Time

	// SendRetryBackoff sets the first ordinary send retry delay. Zero uses one second.
	SendRetryBackoff time.Duration
	// ShutdownGrace sets how long Serve waits for active requests before cancelling them. Zero uses 5 s.
	ShutdownGrace time.Duration
}

// Server answers /v1/* and dispatches /mini requests.
type Server struct {
	cfg              *config.Config
	secret           string
	bot              *tg.Client
	st               *store.Store
	relay            *relay.Relay
	cards            *cards.Service
	yard             *yard.Client
	hubs             *hubs.Service
	mini             *mini.Server
	log              *slog.Logger
	now              func() time.Time
	sendRetryBackoff time.Duration
	shutdownGrace    time.Duration

	pinMu sync.Mutex
	pins  map[string]*sync.Mutex
}

// New is a Server over o.
func New(o Options) (*Server, error) {
	if o.Config == nil || o.Bot == nil || o.Store == nil || o.Relay == nil {
		return nil, errors.New("httpapi: config, bot, store and relay are required")
	}
	if o.Secret == "" {
		return nil, errors.New("httpapi: no callback secret")
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.SendRetryBackoff <= 0 {
		o.SendRetryBackoff = time.Second
	}
	if o.ShutdownGrace <= 0 {
		o.ShutdownGrace = 5 * time.Second
	}
	return &Server{cfg: o.Config, secret: o.Secret, bot: o.Bot, st: o.Store, relay: o.Relay, cards: o.Cards, yard: o.Yard, hubs: o.Hubs, mini: o.Mini,
		log: o.Log, now: o.Now, sendRetryBackoff: o.SendRetryBackoff, shutdownGrace: o.ShutdownGrace, pins: map[string]*sync.Mutex{}}, nil
}

// Listen binds addr, which must be a loopback address unless
// allowNonLoopback: the API is the yard's on this machine only.
func Listen(addr string, allowNonLoopback bool) (net.Listener, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, errors.New("httpapi: listen address must be <host>:<port>")
	}
	if ip := net.ParseIP(host); !allowNonLoopback && (ip == nil || !ip.IsLoopback()) {
		return nil, errors.New("httpapi: refusing a non-loopback listen address")
	}
	return net.Listen("tcp", addr)
}

// Serve answers on ln until ctx ends, then shuts down within ShutdownGrace
// (5 s by default), cancels any remaining requests, and joins every active
// handler (including its store finalizer) before returning.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	reqCtx, cancelReqs := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelReqs()
	var (
		mu      sync.Mutex
		closing bool
		active  sync.WaitGroup
	)
	base := s.Handler()
	hs := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			if closing {
				mu.Unlock()
				answer(w, http.StatusServiceUnavailable, map[string]string{"error": "shutting down"}, nil)
				return
			}
			active.Add(1)
			mu.Unlock()
			defer active.Done()
			base.ServeHTTP(w, r)
		}),
		BaseContext:       func(net.Listener) context.Context { return reqCtx },
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 120 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 64 << 10,
		ErrorLog: slog.NewLogLogger(s.log.Handler(), slog.LevelWarn),
	}
	serveDone := make(chan struct{})
	done := make(chan struct{})
	var shutdownErr error
	go func() {
		defer close(done)
		select {
		case <-ctx.Done():
			s.mini.Close()
			sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.shutdownGrace)
			shutdownErr = hs.Shutdown(sctx)
			cancel()
			if shutdownErr != nil {
				s.log.Warn("httpapi: shutdown deadline exceeded; cancelling remaining requests", "err", shutdownErr)
				cancelReqs()
				_ = hs.Close()
			}
		case <-serveDone:
			s.mini.Close()
			cancelReqs()
			_ = hs.Close()
		}
		mu.Lock()
		closing = true
		mu.Unlock()
		active.Wait()
	}()
	err := hs.Serve(ln)
	close(serveDone)
	<-done
	if errors.Is(err, http.ErrServerClosed) {
		return shutdownErr
	}
	return err
}

// request is one decoded request body (or query, for a GET).
type request map[string]any

type handler func(ctx context.Context, req request, key string) (any, error)

// apiError is a request refused before anything was sent: 400.
type apiError struct{ msg string }

func (e *apiError) Error() string { return e.msg }

func refuse(format string, args ...any) error { return &apiError{fmt.Sprintf(format, args...)} }

// unavailable is a tell not finished, its rest safe to retry: 503.
type unavailable struct{ retryAfter time.Duration }

func (e *unavailable) Error() string { return "tell unfinished; retry" }

// Handler dispatches the bridge API and the Mini App.
func (s *Server) Handler() http.Handler {
	routes := map[string]handler{
		"/v1/send": s.apiSend, "/v1/tell": s.apiTell, "/v1/posted": s.apiPosted, "/v1/read": s.apiRead,
		"/v1/checklist": s.apiChecklist, "/v1/checklist-edit": s.apiChecklistEdit, "/v1/carousel": s.apiCarousel,
		"/v1/react": s.apiReact, "/v1/pin": s.apiPin, "/v1/unpin": s.apiUnpin, "/v1/ask-close": s.apiAskClose,
		"/v1/card": s.apiCard, "/v1/run-ask": s.apiAskCard, "/v1/ask-card": s.apiAskCard,
		"/v1/siding-card": s.apiSidingCard, "/v1/widget": s.apiWidget, "/v1/rich": s.apiRich, "/v1/poll": s.apiPoll, "/v1/widget/data": s.apiWidgetData,
		"/v1/topic": s.apiTopic, "/v1/topic-create": s.apiTopicCreate, "/v1/topic-delete": s.apiTopicDelete, "/v1/topic-edit": s.apiTopicEdit,
		"/v1/topic-close": s.apiTopicClose, "/v1/topic-reopen": s.apiTopicReopen, "/v1/topic-icons": s.apiTopicIcons,
	}
	gets := map[string]bool{"/v1/posted": true, "/v1/read": true, "/v1/topic-icons": true}
	base := s.cfg.Mini.BasePath
	if base == "" {
		base = config.DefaultMiniBasePath
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == base || strings.HasPrefix(r.URL.Path, base+"/") {
			s.mini.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/v1/health" && r.Method == http.MethodGet {
			answer(w, http.StatusOK, s.health(), nil)
			return
		}
		if !s.authorized(r) {
			answer(w, http.StatusForbidden, map[string]string{"error": "forbidden"}, nil)
			return
		}
		h := routes[r.URL.Path]
		if h == nil || (r.Method != http.MethodPost && !(r.Method == http.MethodGet && gets[r.URL.Path])) {
			answer(w, http.StatusNotFound, map[string]string{"error": "not found"}, nil)
			return
		}
		var req request
		var err error
		if r.Method == http.MethodGet {
			req = fromQuery(r.URL.Query())
		} else if req, err = decode(w, r); err != nil {
			answer(w, http.StatusBadRequest, map[string]string{"error": err.Error()}, nil)
			return
		}
		out, err := h(r.Context(), req, r.Header.Get("Idempotency-Key"))
		var ae *apiError
		var un *unavailable
		switch {
		case err == nil:
			answer(w, http.StatusOK, out, nil)
		case errors.As(err, &ae):
			answer(w, http.StatusBadRequest, map[string]string{"error": ae.msg}, nil)
		case errors.As(err, &un):
			var hdr http.Header
			if un.retryAfter > 0 {
				hdr = http.Header{"Retry-After": {strconv.Itoa(int(un.retryAfter.Seconds()))}}
			}
			answer(w, http.StatusServiceUnavailable, map[string]string{"error": un.Error()}, hdr)
		default:
			// Never a raw error: it may quote a payload.
			s.log.Error("httpapi: request failed", "path", r.URL.Path, "err", err)
			answer(w, http.StatusInternalServerError, map[string]string{"error": "delivery unconfirmed"}, nil)
		}
	})
}

// authorized compares the bearer credential in constant time.
func (s *Server) authorized(r *http.Request) bool {
	return config.EqualSecret(r.Header.Get("Authorization"), "Bearer "+s.secret)
}

func (s *Server) health() map[string]any {
	var last any
	if t := s.relay.LastPollOK(); !t.IsZero() {
		last = t.Format(time.RFC3339)
	}
	return map[string]any{"ok": true, "bot": s.cfg.Bot.AccountID, "last_poll_ok": last}
}

var errBody = errors.New("a JSON object of at most 256 KiB is required")

func decode(w http.ResponseWriter, r *http.Request) (request, error) {
	if r.ContentLength > MaxBody {
		return nil, errBody
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBody))
	if err != nil || len(raw) == 0 {
		return nil, errBody
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var req request
	if err := dec.Decode(&req); err != nil || req == nil || dec.More() {
		return nil, errors.New("a JSON object is required")
	}
	return req, nil
}

func fromQuery(q url.Values) request {
	req := request{}
	for k, v := range q {
		if len(v) > 0 {
			req[k] = v[0]
		}
	}
	return req
}

func answer(w http.ResponseWriter, status int, v any, hdr http.Header) {
	body, err := json.Marshal(v)
	if err != nil {
		status, body = http.StatusInternalServerError, []byte(`{"error":"delivery unconfirmed"}`)
	}
	for k, vs := range hdr {
		w.Header()[k] = vs
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// ---- request fields -----------------------------------------------------

// str is a string field; absent or null is "".
func (r request) str(name string) (string, error) {
	switch v := r[name].(type) {
	case nil:
		return "", nil
	case string:
		return v, nil
	}
	return "", refuse("%s must be a string", name)
}

// flag is a boolean field as the pack sends it: true/false, "true"/"false",
// "1"/"0", 1/0, or empty for false.
func (r request) flag(name string) (bool, error) {
	switch v := r[name].(type) {
	case nil:
		return false, nil
	case bool:
		return v, nil
	case string:
		switch v {
		case "", "false", "0":
			return false, nil
		case "true", "1":
			return true, nil
		}
	case json.Number:
		switch v.String() {
		case "0":
			return false, nil
		case "1":
			return true, nil
		}
	}
	return false, refuse("%s must be true or false", name)
}

// positive is a positive integer field, as a number or decimal string; 0
// when absent or empty.
func (r request) positive(name string) (int64, error) {
	var s string
	switch v := r[name].(type) {
	case nil:
		return 0, nil
	case string:
		if v == "" {
			return 0, nil
		}
		s = v
	case json.Number:
		s = v.String()
	default:
		return 0, refuse("%s must be a positive integer", name)
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, refuse("%s must be a positive integer", name)
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return 0, refuse("%s must be a positive integer", name)
	}
	return n, nil
}

// only refuses a request with a field outside allowed.
func (r request) only(what string, allowed ...string) error {
	ok := map[string]bool{}
	for _, a := range allowed {
		ok[a] = true
	}
	for k := range r {
		if !ok[k] {
			return refuse("%s accepts only %s", what, joinFields(allowed))
		}
	}
	return nil
}

func joinFields(fs []string) string {
	var b bytes.Buffer
	for i, f := range fs {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(f)
	}
	return b.String()
}
