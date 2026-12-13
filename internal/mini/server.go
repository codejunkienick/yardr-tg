// Package mini serves the Telegram Mini App and its operator-only API.
package mini

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"

	"yardr-tg/internal/cards"
	"yardr-tg/internal/config"
	"yardr-tg/internal/i18n"
	"yardr-tg/internal/yard"
)

//go:embed assets/index.html
var indexHTML []byte

const (
	contentPolicyStatic   = "default-src 'none'; script-src 'self' https://telegram.org; style-src 'unsafe-inline'; connect-src 'self'; img-src 'self' blob: data:; media-src 'self' blob:; base-uri 'none'; form-action 'none'; frame-ancestors https://web.telegram.org"
	contentPolicyTemplate = "default-src 'none'; script-src 'self' %s https://telegram.org; style-src 'unsafe-inline'; connect-src 'self'; img-src 'self' blob: data:; media-src 'self' blob:; base-uri 'none'; form-action 'none'; frame-ancestors https://web.telegram.org"
)

// CardResurfacer resurfaces an open native card in Telegram chat.
type CardResurfacer interface {
	Resurface(ctx context.Context, cardID string) (cards.Published, error)
}

// Options configure a Mini App Server.
type Options struct {
	Config      *config.Config
	BotToken    string
	BotUsername string
	// HasSecret matches credential-bearing screen text. It is owned by the
	// bot-token holder; nil scans without the token.
	HasSecret func(string) bool
	Yard      *yard.Client
	Stream    *yard.Stream
	Cards     CardResurfacer
	Log       *slog.Logger
	Now       func() time.Time
}

type bootstrap struct {
	OK          bool       `json:"ok"`
	Yard        string     `json:"yard"`
	BotUsername string     `json:"bot_username"`
	Lang        string     `json:"lang"`
	Strings     i18n.Table `json:"strings"`
}

// Server holds the metadata authorized clients see.
type Server struct {
	cfg            *config.Config
	cat            *i18n.Catalog
	base           string
	key            [sha256.Size]byte
	hasSecret      func(string) bool
	userID         int64
	maxAge         time.Duration
	yardName       string
	cardFilter     config.CardFilter
	yard           *yard.Client
	events         *eventHub
	eventKeepalive time.Duration
	limitsTimeout  time.Duration
	cards          CardResurfacer
	localReadURL   string
	localClient    *http.Client
	log            *slog.Logger
	now            func() time.Time
	bootstrap      []byte
	csp            string
	indexHTML      []byte
	indexGzip      []byte
	indexETag      string
	openAskMu      sync.Mutex
	openAskLast    map[string]openAskEntry
	openAskFlight  map[string]*openAskCall
}

// openAskCall is one in-flight Resurface shared by overlapping open-ask
// POSTs for a card; waiters read pub/err after done closes.
type openAskCall struct {
	done chan struct{}
	pub  cards.Published
	err  error
}

// New assembles the Mini App for a validated config. A disabled Mini App is
// represented by a nil Server, which serves the same JSON 404 on every path.
func New(o Options) (*Server, error) {
	if o.Config == nil || !o.Config.Mini.Enabled {
		return nil, nil
	}
	if o.BotToken == "" {
		return nil, errors.New("mini: bot token is required")
	}
	cfg := o.Config
	catalogs, err := i18n.Load()
	if err != nil {
		return nil, err
	}
	cat, err := i18n.For(cfg.Language)
	if err != nil {
		return nil, err
	}
	catalog := make(i18n.Table)
	for key, value := range catalogs[cfg.Language] {
		if strings.HasPrefix(key, "mini.") {
			catalog[key] = value
		}
	}
	payload, err := json.Marshal(bootstrap{OK: true, Yard: cfg.Yard, BotUsername: o.BotUsername, Lang: cfg.Language, Strings: catalog})
	if err != nil {
		return nil, err
	}
	log := o.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}
	base := cfg.Mini.BasePath
	if base == "" {
		base = config.DefaultMiniBasePath
	}
	shell := localizeShell(indexHTML, cat, catalogs[i18n.English])
	csp, err := buildContentPolicy(shell)
	if err != nil {
		return nil, err
	}
	indexGzip, err := gzipBytes(shell)
	if err != nil {
		return nil, err
	}
	hasSecret := o.HasSecret
	if hasSecret == nil {
		hasSecret = func(s string) bool { return config.HasSecret(s, "") }
	}
	return &Server{
		cfg:            cfg,
		cat:            cat,
		base:           base,
		key:            deriveKey(o.BotToken),
		hasSecret:      hasSecret,
		userID:         cfg.Bot.UserID,
		maxAge:         time.Duration(cfg.Mini.MaxAgeSeconds) * time.Second,
		yardName:       cfg.Yard,
		cardFilter:     cfg.Yardr.CardFilter,
		yard:           o.Yard,
		events:         newEventHub(o.Stream),
		eventKeepalive: eventKeepaliveInterval,
		cards:          o.Cards,
		localReadURL:   cfg.Mini.LocalReadURL,
		localClient: &http.Client{
			Timeout: 5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errRedirectRefused
			},
		},
		log:           log,
		now:           now,
		bootstrap:     payload,
		csp:           csp,
		indexHTML:     shell,
		indexGzip:     indexGzip,
		indexETag:     weakETag(shell),
		openAskLast:   make(map[string]openAskEntry),
		openAskFlight: make(map[string]*openAskCall),
	}, nil
}

// Close shuts down active event streams and releases the yard.Stream subscription.
func (s *Server) Close() {
	if s != nil && s.events != nil {
		s.events.close()
	}
}

// ServeHTTP authenticates every API path before dispatch. A nil receiver is
// the disabled Mini App and always returns 404.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	csp := contentPolicyStatic
	if s != nil && s.csp != "" {
		csp = s.csp
	}
	h.Set("Content-Security-Policy", csp)

	h.Set("Content-Type", "application/json")
	p := r.URL.Path
	switch {
	case s == nil:
	case strings.HasPrefix(p, s.base+"/api/"):
		expiresAt, ok := s.authorize(r.Header.Get(initDataHeader), s.now())
		if !ok {
			writeError(w, http.StatusForbidden, "forbidden")
			return
		}
		if s.dispatchAPI(w, r, expiresAt) {
			return
		}
	case (p == s.base || p == s.base+"/") && r.Method == http.MethodGet:
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Vary", "Accept-Encoding")
		if s.indexETag != "" {
			h.Set("ETag", s.indexETag)
			if etagMatches(r.Header.Get("If-None-Match"), s.indexETag) {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		if len(s.indexGzip) > 0 && acceptsGzip(r.Header.Get("Accept-Encoding")) {
			h.Set("Content-Encoding", "gzip")
			_, _ = w.Write(s.indexGzip)
			return
		}
		_, _ = w.Write(s.indexHTML)
		return
	}
	writeError(w, http.StatusNotFound, "not found")
}

func (s *Server) dispatchAPI(w http.ResponseWriter, r *http.Request, expiresAt time.Time) bool {
	p := r.URL.Path
	api := s.base + "/api"
	switch {
	case p == api+"/bootstrap" && r.Method == http.MethodGet:
		_, _ = w.Write(s.bootstrap)
		return true
	case p == api+"/home" && r.Method == http.MethodGet:
		s.handleHome(w, r)
		return true
	case p == api+"/inbox" && r.Method == http.MethodGet:
		s.handleInbox(w, r)
		return true
	case p == api+"/crew" && r.Method == http.MethodGet:
		s.handleCrew(w, r)
		return true
	case p == api+"/timers" && r.Method == http.MethodGet:
		s.handleTimers(w, r)
		return true
	case strings.HasPrefix(p, api+"/crew/"):
		// One escaped segment: an encoded slash or any query selects nothing.
		key, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.EscapedPath(), api+"/crew/"), "/screen")
		if !ok || r.Method != http.MethodGet || r.URL.RawQuery != "" || !lineKeyRE.MatchString(key) {
			return false
		}
		s.handleCrewScreen(w, r, key)
		return true
	case p == api+"/events" && r.Method == http.MethodGet:
		s.handleEvents(w, r, expiresAt)
		return true
	case strings.HasPrefix(r.URL.EscapedPath(), api+"/media/") && r.Method == http.MethodGet:
		s.handleMedia(w, r, strings.TrimPrefix(r.URL.EscapedPath(), api+"/media/"))
		return true
	case strings.HasPrefix(p, api+"/beads/"):
		// Use EscapedPath so encoded slashes cannot smuggle past segment splitting.
		rest := strings.TrimPrefix(r.URL.EscapedPath(), api+"/beads/")
		if rest == "" {
			return false
		}
		if r.Method == http.MethodPost {
			id, action, _ := strings.Cut(rest, "/")
			switch action {
			case "open-ask":
				s.handleOpenAsk(w, r, id)
				return true
			case "move", "release":
				s.handleBeadAction(w, r, id, action)
				return true
			case "note":
				s.handleBeadNote(w, r, id)
				return true
			case "hold":
				s.handleBeadHold(w, r, id)
				return true
			case "cancel":
				s.handleBeadCancel(w, r, id)
				return true
			case "interrupt":
				s.handleInterrupt(w, r, id)
				return true
			}
		}
		if id, ok := strings.CutSuffix(rest, "/screen"); ok {
			if r.Method != http.MethodGet {
				return false
			}
			s.handleScreen(w, r, id)
			return true
		}
		if r.Method == http.MethodGet {
			if strings.Contains(rest, "/") {
				return false
			}
			s.handleBead(w, r, rest)
			return true
		}
	}
	return false
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "encode failed")
		return
	}
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func writeJSONWithETag(w http.ResponseWriter, r *http.Request, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "encode failed")
		return
	}
	etag := weakETag(raw)
	w.Header().Set("ETag", etag)
	w.Header().Add("Vary", initDataHeader)
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func weakETag(data []byte) string {
	sum := sha256.Sum256(data)
	return `W/"` + hex.EncodeToString(sum[:16]) + `"`
}

func etagMatches(inm, etag string) bool {
	inm = strings.TrimSpace(inm)
	if inm == "" || etag == "" {
		return false
	}
	if inm == "*" {
		return true
	}
	target := strings.TrimPrefix(etag, "W/")
	for part := range strings.SplitSeq(inm, ",") {
		cand := strings.TrimPrefix(strings.TrimSpace(part), "W/")
		if cand == target {
			return true
		}
	}
	return false
}

func acceptsGzip(header string) bool {
	for part := range strings.SplitSeq(header, ",") {
		enc, params, _ := strings.Cut(part, ";")
		if !strings.EqualFold(strings.TrimSpace(enc), "gzip") {
			continue
		}
		q := 1.0
		for param := range strings.SplitSeq(params, ";") {
			k, v, ok := strings.Cut(param, "=")
			if ok && strings.EqualFold(strings.TrimSpace(k), "q") {
				if parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
					q = parsed
				}
			}
		}
		if q > 0 {
			return true
		}
	}
	return false
}

var shellEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", `"`, "&quot;")

func localizeShell(raw []byte, cat *i18n.Catalog, en i18n.Table) []byte {
	if cat == nil || cat.Language() == i18n.English {
		return raw
	}
	esc := shellEscaper.Replace
	out := string(raw)
	out = strings.Replace(out, `<html lang="en">`, `<html lang="`+esc(cat.Language())+`">`, 1)
	out = strings.Replace(out, `<title>`+esc(en["mini.title"])+`</title>`, `<title>`+esc(cat.T("mini.title", nil))+`</title>`, 1)
	out = strings.Replace(out, `data-unavailable="`+esc(en["mini.unavailable"])+`"`, `data-unavailable="`+esc(cat.T("mini.unavailable", nil))+`"`, 1)
	out = strings.Replace(out, `<p id="launch-message">`+esc(en["mini.open_telegram"])+`</p>`, `<p id="launch-message">`+esc(cat.T("mini.open_telegram", nil))+`</p>`, 1)
	return []byte(out)
}

func gzipBytes(data []byte) ([]byte, error) {
	var buf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := gz.Write(data); err != nil {
		_ = gz.Close()
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func buildContentPolicy(raw []byte) (string, error) {
	doc, err := html.Parse(bytes.NewReader(raw))
	if err != nil {
		return "", fmt.Errorf("mini: parse embedded shell: %w", err)
	}
	var hashes []string
	for node := range doc.Descendants() {
		if node.Type != html.ElementNode || node.Data != "script" {
			continue
		}
		hasSrc := false
		for _, attr := range node.Attr {
			if attr.Key == "src" && attr.Val != "" {
				hasSrc = true
				break
			}
		}
		if hasSrc || node.FirstChild == nil || node.FirstChild.Type != html.TextNode {
			continue
		}
		sum := sha256.Sum256([]byte(node.FirstChild.Data))
		hashes = append(hashes, "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'")
	}
	if len(hashes) == 0 {
		return "", errors.New("mini: embedded shell has no inline script")
	}
	return fmt.Sprintf(contentPolicyTemplate, strings.Join(hashes, " ")), nil
}

func writeError(w http.ResponseWriter, status int, msg string) {
	w.WriteHeader(status)
	raw, _ := json.Marshal(struct {
		Error string `json:"error"`
	}{Error: msg})
	_, _ = w.Write(raw)
}
