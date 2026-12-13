package mini

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"yardr-tg/internal/config"
	"yardr-tg/internal/yard"
)

const (
	// screenLines is how many tail lines a terminal peek carries.
	screenLines = 40
	// screenBytes caps a peek on a UTF-8 boundary.
	screenBytes = 16 << 10
)

type screenResponse struct {
	Session string `json:"session"`
	Stage   string `json:"stage"`
	Model   string `json:"model"`
	Lines   string `json:"lines"`
}

func (s *Server) resolveLiveSession(w http.ResponseWriter, r *http.Request, id, op string) (yard.Session, bool) {
	if !beadIDRE.MatchString(id) {
		writeError(w, http.StatusBadRequest, "invalid bead id")
		return yard.Session{}, false
	}
	if s.yard == nil {
		writeError(w, http.StatusServiceUnavailable, "yard unavailable")
		return yard.Session{}, false
	}
	sessions, err := s.yard.ListSessions(r.Context(), yard.SessionFilter{Bead: id, Running: true})
	if errors.Is(err, yard.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no live session")
		return yard.Session{}, false
	}
	if err != nil {
		s.log.Warn("mini: "+op+" sessions read failed", "bead", id, "err", err)
		writeError(w, http.StatusServiceUnavailable, "yard unavailable")
		return yard.Session{}, false
	}
	var (
		best  yard.Session
		found bool
	)
	for _, sess := range sessions {
		if sess.ID == "" || sess.Bead != id || sess.Stopped || sess.EndedAt != nil {
			continue
		}
		if !found {
			best, found = sess, true
			continue
		}
		if c := sess.StartedAt.Compare(best.StartedAt); c > 0 || (c == 0 && sess.ID > best.ID) {
			best = sess
		}
	}
	if !found {
		writeError(w, http.StatusNotFound, "no live session")
		return yard.Session{}, false
	}
	return best, true
}

func (s *Server) handleScreen(w http.ResponseWriter, r *http.Request, id string) {
	best, ok := s.resolveLiveSession(w, r, id, "screen")
	if !ok {
		return
	}
	screen, err := s.yard.SessionScreen(r.Context(), best.ID)
	if errors.Is(err, yard.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no live session")
		return
	}
	if err != nil {
		s.log.Warn("mini: screen read failed", "bead", id, "err", err)
		writeError(w, http.StatusServiceUnavailable, "yard unavailable")
		return
	}
	writeJSON(w, http.StatusOK, screenResponse{
		Session: best.ID,
		Stage:   best.Stage,
		Model:   best.Model,
		Lines:   screenTail(screen, s.hasSecret),
	})
}

func (s *Server) handleInterrupt(w http.ResponseWriter, r *http.Request, id string) {
	best, ok := s.resolveLiveSession(w, r, id, "interrupt")
	if !ok {
		return
	}
	err := s.yard.InterruptSession(r.Context(), best.ID)
	if errors.Is(err, yard.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no live session")
		return
	}
	if err != nil {
		s.log.Warn("mini: interrupt failed", "bead", id, "err", err)
		writeError(w, http.StatusServiceUnavailable, "yard unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "session": best.ID})
}

// screenTail strips a styled session screen to plain text (screenPlain).
// Any screen the secret matcher flags is suppressed before clipping;
// otherwise the answer is clipScreen of it.
func screenTail(screen string, hasSecret func(string) bool) string {
	plain := screenPlain(screen)
	if secretMatcher(hasSecret)(plain) {
		return ""
	}
	return clipScreen(plain)
}

// crewSecretRE adds crew-screen credential shapes beyond isSuspectText:
// any private key header (armored OpenPGP's "PRIVATE KEY BLOCK" included)
// with its words fused or spread by a wrap, and HTTP(S) userinfo, which
// carries an access token even with no or an empty password. SSH usernames,
// credential-free URLs, paths and filenames do not match.
var crewSecretRE = regexp.MustCompile(`(?i)-----\s*BEGIN[A-Z0-9\s]*PRIVATE\s*KEY|https?://[^\s/@:?#]+:?@`)

// crewScanWindow bounds each row-start rescan of a fused join.
const crewScanWindow = 1 << 10

// crewScreenTail is screenTail for a crew line, reporting a withheld screen
// apart from a blank one. Unicode format characters and remaining controls
// go and Unicode spaces become plain ones (crewPlain). Before any clipping,
// the raw screen, its plain text and its rows rejoined fused (a wrap inside
// a word) and spaced (a wrap at a word break, trailing blanks trimmed) go
// through the secret matcher, the Mini's private key, URL credential and
// netrc checks (isSuspectText) and crewSecretRE. Fused joins are rescanned
// from every row start, where a split record's left boundary is.
func crewScreenTail(screen string, hasSecret func(string) bool) (lines string, hidden bool) {
	match := secretMatcher(hasSecret)
	suspect := func(text string) bool { return isSuspectText(text, match) || crewSecretRE.MatchString(text) }
	plain := screenPlain(screen)
	clean := crewPlain(plain)
	rows := strings.Split(clean, "\n")
	trimmed := make([]string, len(rows))
	for i, row := range rows {
		trimmed[i] = strings.TrimRight(row, " \t")
	}
	for _, text := range []string{screen, plain, clean, strings.Join(trimmed, " ")} {
		if suspect(text) {
			return "", true
		}
	}
	for _, rs := range [][]string{rows, trimmed} {
		fused := strings.Join(rs, "")
		if suspect(fused) {
			return "", true
		}
		for off, i := 0, 0; i < len(rs)-1; i++ {
			off += len(rs[i])
			if suspect(fused[off:min(len(fused), off+crewScanWindow)]) {
				return "", true
			}
		}
	}
	return clipScreen(clean), false
}

// crewPlain drops Unicode format characters and controls other than \n and
// \t from plain and turns other Unicode spaces into ' '.
func crewPlain(plain string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			return -1
		case unicode.IsSpace(r):
			return ' '
		}
		return r
	}, plain)
}

func secretMatcher(hasSecret func(string) bool) func(string) bool {
	if hasSecret == nil {
		return func(s string) bool { return config.HasSecret(s, "") }
	}
	return hasSecret
}

// screenPlain strips ANSI CSI/OSC sequences and other controls: \n and \t
// stay, \r breaks a line, and invalid UTF-8 goes.
func screenPlain(screen string) string {
	stripped := config.StripANSI(screen)
	var b strings.Builder
	b.Grow(len(stripped))
	for i := 0; i < len(stripped); {
		c := stripped[i]
		switch {
		case c == '\n' || c == '\t':
			b.WriteByte(c)
			i++
		case c == '\r':
			b.WriteByte('\n')
			i++
			if i < len(stripped) && stripped[i] == '\n' {
				i++
			}
		case c < 0x20 || c == 0x7f:
			i++
		default:
			_, size := utf8.DecodeRuneInString(stripped[i:])
			if size <= 1 && c >= 0x80 {
				i++
				continue
			}
			b.WriteString(stripped[i : i+size])
			i += size
		}
	}
	return b.String()
}

// clipScreen is the last screenLines lines of plain trimmed of trailing
// blanks, capped at screenBytes on a UTF-8 boundary.
func clipScreen(plain string) string {
	lines := strings.Split(plain, "\n")
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > screenLines {
		lines = lines[len(lines)-screenLines:]
	}
	out := strings.Join(lines, "\n")
	if len(out) > screenBytes {
		cut := len(out) - screenBytes
		for cut < len(out) && !utf8.RuneStart(out[cut]) {
			cut++
		}
		out = out[cut:]
	}
	return out
}
