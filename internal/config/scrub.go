package config

import (
	"regexp"
	"strings"
)

// secretAssignRE recognizes credential-bearing terminal output: secret
// assignments (BOT_TOKEN=…, "token": …), Authorization headers, and bare
// Bearer tokens.
var secretAssignRE = regexp.MustCompile(`(?i)[A-Za-z0-9_.-]*(token|secret|credential|passw(?:or)?d|api[-_]?key)[A-Za-z0-9_.-]*\s*=\s*\S|[A-Za-z0-9_.-]*(token|secret|credential|passw(?:or)?d|api[-_]?key)\b["']?\s*:\s*\S|Authorization\s*:\s*\S+|Bearer\s+[A-Za-z0-9._~+/=-]{8,}`)

// botPathRE recognizes a Bot API request path carrying a credential
// (/bot<id>:<secret>/…), which names no assignment or header.
var botPathRE = regexp.MustCompile(`/bot\d+:[A-Za-z0-9_-]+`)

// StripANSI removes ANSI CSI, OSC, and single-character escape sequences from s.
// Stripping before secret scanning ensures escapes inserted inside a key name
// or token cannot hide a credential.
func StripANSI(s string) string {
	if strings.IndexByte(s, 0x1b) < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			i = skipEscape(s, i)
			continue
		}
		j := strings.IndexByte(s[i:], 0x1b)
		if j < 0 {
			b.WriteString(s[i:])
			break
		}
		b.WriteString(s[i : i+j])
		i += j
	}
	return b.String()
}

// skipEscape consumes one escape sequence starting at s[i] == ESC:
// CSI (ESC [ … final), OSC (ESC ] … BEL, ESC \, or the row end), charset/line 2-byte
// sequences, and single-character escapes.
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
			if s[j] == '\r' || s[j] == '\n' { // unterminated: stop at the row end
				return j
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

var rowBreakReplacer = strings.NewReplacer("\r", "", "\n", "")

// HasSecret reports whether text (raw and with ANSI escape sequences stripped)
// carries a credential assignment, Authorization/Bearer header, Bot API token
// path, or the active botToken (full token or its secret half after ':').
// It checks both the original row layout and the text with row breaks removed
// so wrapped keys, values, or tokens cannot slip past a terminal wrap.
// Callers must invoke this on the entire normalized screen before clipping.
func HasSecret(text, botToken string) bool {
	for _, s := range []string{text, StripANSI(text)} {
		if hasSecretText(s, botToken) {
			return true
		}
		if strings.ContainsAny(s, "\r\n") && hasSecretText(rowBreakReplacer.Replace(s), botToken) {
			return true
		}
	}
	return false
}

func hasSecretText(s, botToken string) bool {
	if secretAssignRE.MatchString(s) || botPathRE.MatchString(s) {
		return true
	}
	return hasBotToken(botToken, s)
}

func hasBotToken(botToken, s string) bool {
	if botToken == "" {
		return false
	}
	if strings.Contains(s, botToken) {
		return true
	}
	if i := strings.IndexByte(botToken, ':'); i > 0 && i+1 < len(botToken) {
		return strings.Contains(s, botToken[i+1:])
	}
	return false
}
