package mini

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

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
	screen, err := s.yard.SessionScreen(r.Context(), sessions[0].ID)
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
		Session: sessions[0].ID,
		Stage:   sessions[0].Stage,
		Model:   sessions[0].Model,
		Lines:   screenTail(screen),
	})
}

// screenTail strips a styled session screen to plain text: ANSI CSI/OSC
// sequences and other controls go, \n and \t stay, \r breaks a line. The
// answer is the last screenLines lines trimmed of trailing blanks, capped
// at screenBytes on a UTF-8 boundary.
func screenTail(screen string) string {
	var b strings.Builder
	b.Grow(len(screen))
	for i := 0; i < len(screen); {
		c := screen[i]
		switch {
		case c == 0x1b:
			i = skipEscape(screen, i)
		case c == '\n' || c == '\t':
			b.WriteByte(c)
			i++
		case c == '\r':
			b.WriteByte('\n')
			i++
			if i < len(screen) && screen[i] == '\n' {
				i++
			}
		case c < 0x20 || c == 0x7f:
			i++
		default:
			_, size := utf8.DecodeRuneInString(screen[i:])
			if size <= 1 && c >= 0x80 {
				i++
				continue
			}
			b.WriteString(screen[i : i+size])
			i += size
		}
	}
	lines := strings.Split(b.String(), "\n")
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

// skipEscape consumes one escape sequence at s[i] == ESC: CSI (ESC [ …
// final), OSC (ESC ] … BEL or ESC \) and single-character sequences.
func skipEscape(s string, i int) int {
	j := i + 1
	if j >= len(s) {
		return j
	}
	switch s[j] {
	case '[':
		for j++; j < len(s); j++ {
			if s[j] >= 0x40 && s[j] <= 0x7e {
				return j + 1
			}
		}
		return len(s)
	case ']':
		for j++; j < len(s); j++ {
			if s[j] == 0x07 {
				return j + 1
			}
			if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
				return j + 2
			}
		}
		return len(s)
	case '(', ')', '#':
		if j+1 < len(s) {
			return j + 2
		}
		return len(s)
	default:
		return j + 1
	}
}
