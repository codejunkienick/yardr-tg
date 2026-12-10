// Package mini serves the Telegram Mini App and its operator-only API.
package mini

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"net/http"
	"strings"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/i18n"
)

//go:embed assets/index.html
var indexHTML string

//go:embed assets/app.css
var appCSS string

//go:embed assets/app.js
var appJS string

const contentPolicy = "default-src 'none'; script-src 'self' 'unsafe-inline' https://telegram.org; style-src 'unsafe-inline'; connect-src 'self'; img-src 'self' blob: data:; media-src 'self' blob:; base-uri 'none'; frame-ancestors 'none'"

type bootstrap struct {
	OK          bool       `json:"ok"`
	Yard        string     `json:"yard"`
	BotUsername string     `json:"bot_username"`
	Lang        string     `json:"lang"`
	Strings     i18n.Table `json:"strings"`
}

// Server holds the assembled shell and the metadata authorized clients see.
type Server struct {
	key       [sha256.Size]byte
	userID    int64
	maxAge    time.Duration
	shell     []byte
	bootstrap []byte
}

// New assembles the Mini App for a validated config. A disabled Mini App is
// represented by a nil Server, which serves the same JSON 404 on every path.
func New(cfg *config.Config, botToken, botUsername string) (*Server, error) {
	if !cfg.Mini.Enabled {
		return nil, nil
	}
	if botToken == "" {
		return nil, errors.New("mini: bot token is required")
	}
	catalogs, err := i18n.Load()
	if err != nil {
		return nil, err
	}
	tmpl, err := template.New("mini").Parse(indexHTML)
	if err != nil {
		return nil, err
	}
	var shell bytes.Buffer
	// CSS and JS come from the source tree. Only public UI strings enter HTML.
	if err := tmpl.Execute(&shell, struct {
		CSS     template.CSS
		JS      template.JS
		Strings i18n.Table
	}{template.CSS(appCSS), template.JS(appJS), catalogs[i18n.English]}); err != nil {
		return nil, err
	}

	catalog := make(i18n.Table)
	for key, value := range catalogs[cfg.Language] {
		if strings.HasPrefix(key, "mini.") {
			catalog[key] = value
		}
	}
	payload, err := json.Marshal(bootstrap{OK: true, Yard: cfg.Yard, BotUsername: botUsername, Lang: cfg.Language, Strings: catalog})
	if err != nil {
		return nil, err
	}
	return &Server{key: deriveKey(botToken), userID: cfg.Bot.UserID,
		maxAge: time.Duration(cfg.Mini.MaxAgeSeconds) * time.Second, shell: shell.Bytes(), bootstrap: payload}, nil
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
	case strings.HasPrefix(p, "/mini/api/"):
		if !s.authorized(r.Header.Get(initDataHeader), time.Now()) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"error":"forbidden"}`)
			return
		}
		if p == "/mini/api/bootstrap" && r.Method == http.MethodGet {
			_, _ = w.Write(s.bootstrap)
			return
		}
	case (p == "/mini" || p == "/mini/") && r.Method == http.MethodGet:
		h.Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(s.shell)
		return
	}
	w.WriteHeader(http.StatusNotFound)
	_, _ = io.WriteString(w, `{"error":"not found"}`)
}
