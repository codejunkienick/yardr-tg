// Package mini serves the Telegram Mini App and its operator-only API.
package mini

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"yardr-tg/internal/cards"
	"yardr-tg/internal/config"
	"yardr-tg/internal/i18n"
	"yardr-tg/internal/yard"
)

//go:embed assets/index.html
var indexHTML []byte

const contentPolicy = "default-src 'none'; script-src 'self' 'unsafe-inline' https://telegram.org; style-src 'unsafe-inline'; connect-src 'self'; img-src 'self' blob: data:; media-src 'self' blob:; base-uri 'none'; frame-ancestors 'none'"

// CardResurfacer resurfaces an open native card in Telegram chat.
type CardResurfacer interface {
	Resurface(ctx context.Context, cardID string) (cards.Published, error)
}

// Options configure a Mini App Server.
type Options struct {
	Config      *config.Config
	BotToken    string
	BotUsername string
	Yard        *yard.Client
	Cards       CardResurfacer
	Log         *slog.Logger
	Now         func() time.Time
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
	cfg          *config.Config
	base         string
	key          [sha256.Size]byte
	botToken     string
	userID       int64
	maxAge       time.Duration
	yardName     string
	cardFilter   config.CardFilter
	yard         *yard.Client
	cards        CardResurfacer
	localReadURL string
	localClient  *http.Client
	log          *slog.Logger
	now          func() time.Time
	bootstrap    []byte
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
	return &Server{
		cfg:          cfg,
		base:         base,
		key:          deriveKey(o.BotToken),
		botToken:     o.BotToken,
		userID:       cfg.Bot.UserID,
		maxAge:       time.Duration(cfg.Mini.MaxAgeSeconds) * time.Second,
		yardName:     cfg.Yard,
		cardFilter:   cfg.Yardr.CardFilter,
		yard:         o.Yard,
		cards:        o.Cards,
		localReadURL: cfg.Mini.LocalReadURL,
		localClient: &http.Client{
			Timeout: 5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errRedirectRefused
			},
		},
		log:       log,
		now:       now,
		bootstrap: payload,
	}, nil
}

// ServeHTTP authenticates every API path before dispatch. A nil receiver is
// the disabled Mini App and always returns 404.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", contentPolicy)

	h.Set("Content-Type", "application/json")
	p := r.URL.Path
	switch {
	case s == nil:
	case strings.HasPrefix(p, s.base+"/api/"):
		if !s.authorized(r.Header.Get(initDataHeader), s.now()) {
			writeError(w, http.StatusForbidden, "forbidden")
			return
		}
		if s.dispatchAPI(w, r) {
			return
		}
	case (p == s.base || p == s.base+"/") && r.Method == http.MethodGet:
		h.Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(indexHTML)
		return
	}
	writeError(w, http.StatusNotFound, "not found")
}

func (s *Server) dispatchAPI(w http.ResponseWriter, r *http.Request) bool {
	p := r.URL.Path
	api := s.base + "/api"
	switch {
	case p == api+"/bootstrap" && r.Method == http.MethodGet:
		_, _ = w.Write(s.bootstrap)
		return true
	case p == api+"/home" && r.Method == http.MethodGet:
		s.handleHome(w, r)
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

func writeError(w http.ResponseWriter, status int, msg string) {
	w.WriteHeader(status)
	raw, _ := json.Marshal(struct {
		Error string `json:"error"`
	}{Error: msg})
	_, _ = w.Write(raw)
}
