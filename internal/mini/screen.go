package mini

import (
	"errors"
	"net/http"
	"strings"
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

func (s *Server) handleScreen(w http.ResponseWriter, r *http.Request, id string) {
	if !beadIDRE.MatchString(id) {
		writeError(w, http.StatusBadRequest, "invalid bead id")
		return
	}
	if s.yard == nil {
		writeError(w, http.StatusServiceUnavailable, "yard unavailable")
		return
	}
	sessions, err := s.yard.ListSessions(r.Context(), yard.SessionFilter{Bead: id, Running: true})
	if err != nil {
		s.log.Warn("mini: screen sessions read failed", "bead", id, "err", err)
		writeError(w, http.StatusServiceUnavailable, "yard unavailable")
		return
	}
	if len(sessions) == 0 {
		writeError(w, http.StatusNotFound, "no live session")
		return
	}
	best := sessions[0]
	for _, sess := range sessions[1:] {
		if c := sess.StartedAt.Compare(best.StartedAt); c > 0 || (c == 0 && sess.ID > best.ID) {
			best = sess
		}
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
		Lines:   screenTail(screen, s.botToken),
	})
}

// screenTail strips a styled session screen to plain text: ANSI CSI/OSC
// sequences and other controls go, \n and \t stay, \r breaks a line. Any
// screen carrying a credential or botToken is suppressed before clipping.
// Otherwise the answer is the last screenLines lines trimmed of trailing
// blanks, capped at screenBytes on a UTF-8 boundary.
func screenTail(screen, botToken string) string {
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
	plain := b.String()
	if config.HasSecret(plain, botToken) {
		return ""
	}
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
