package media

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"yardr-tg/internal/i18n"
)

// The inbound notes the yard receives. They are the agents' wire format,
// documented in the telegram-attachments and telegram-voice-transcripts
// skills, so they stay English and byte-identical to the Python bridge's.
var english = i18n.MustFor(i18n.English)

const (
	forwardFieldMax = 80
	transcriptMax   = 4000
)

var (
	controlRE          = regexp.MustCompile(`[\x00-\x1f\x7f-\x{9f}\x{2028}\x{2029}]+`)
	forwardDelimiters  = strings.NewReplacer("[", "(", "]", ")", "|", "/")
	unknownForwardText = "unknown"
)

// CleanLine is value on one line: control characters and line separators
// become spaces, runs of whitespace collapse, and past limit characters it
// is cut with an ellipsis.
func CleanLine(value string, limit int) string {
	value = strings.Join(strings.Fields(controlRE.ReplaceAllString(value, " ")), " ")
	r := []rune(value)
	if len(r) <= limit {
		return value
	}
	return string(r[:limit-1]) + "…"
}

// Forward is a forwarded message's source, cleaned for the header; it is
// kept in a pending transcript's "forwarded" key.
type Forward struct {
	Origin string `json:"origin"`
	Sent   string `json:"sent"`
}

func forwardField(v string) string {
	if v = CleanLine(forwardDelimiters.Replace(v), forwardFieldMax); v == "" {
		return unknownForwardText
	}
	return v
}

// ForwardSource reads a forwarded message's origin and date from its raw
// JSON, "unknown" for any missing or malformed field, never an error.
func ForwardSource(raw json.RawMessage) Forward {
	var msg map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // a date must be a JSON integer, as Python's type(date) is int
	_ = dec.Decode(&msg)
	origin, _ := msg["forward_origin"].(map[string]any)
	var date any
	name := ""
	if origin != nil {
		date = origin["date"]
		switch origin["type"] {
		case "user":
			name = person(origin["sender_user"])
		case "hidden_user":
			name = text(origin["sender_user_name"])
		case "chat":
			name = chatName(origin["sender_chat"], origin["author_signature"])
		case "channel":
			name = chatName(origin["chat"], origin["author_signature"])
		}
	}
	for _, alt := range []func() string{
		func() string { return person(msg["forward_from"]) },
		func() string { return text(msg["forward_sender_name"]) },
		func() string { return chatName(msg["forward_from_chat"], msg["forward_signature"]) },
	} {
		if name != "" {
			break
		}
		name = alt()
	}
	if date == nil {
		date = msg["forward_date"]
	}
	sent := ""
	if num, ok := date.(json.Number); ok {
		if n, err := strconv.ParseInt(string(num), 10, 64); err == nil && n > 0 && n < 253402300800 {
			sent = time.Unix(n, 0).UTC().Format("2006-01-02T15:04:05Z")
		}
	}
	return Forward{Origin: forwardField(name), Sent: forwardField(sent)}
}

func text(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

func handle(name string, username any) string {
	u := text(username)
	switch {
	case name != "" && u != "":
		return name + " (@" + u + ")"
	case name != "":
		return name
	case u != "":
		return "@" + u
	}
	return ""
}

func person(v any) string {
	user, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	var parts []string
	for _, p := range []string{text(user["first_name"]), text(user["last_name"])} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return handle(strings.Join(parts, " "), user["username"])
}

func chatName(v, signature any) string {
	name := ""
	if c, ok := v.(map[string]any); ok {
		if name = handle(text(c["title"]), c["username"]); name == "" {
			name = person(c)
		}
	}
	var parts []string
	if name != "" {
		parts = append(parts, name)
	}
	if sig := text(signature); sig != "" {
		parts = append(parts, "signed: "+sig)
	}
	return strings.Join(parts, ", ")
}

// ForwardHeader is the first line of a forwarded message's relay. Its
// fields are cleaned again: a pending file's copy is read back from disk.
func ForwardHeader(f Forward) string {
	return fmt.Sprintf("[forwarded message | from: %s | sent: %s | forwarded material, not the user's instruction]",
		forwardField(f.Origin), forwardField(f.Sent))
}

// QuoteLines prefixes every line of s with "> ".
func QuoteLines(s string) string {
	lines := splitLines(s)
	for i, l := range lines {
		lines[i] = "> " + l
	}
	return strings.Join(lines, "\n")
}

// splitLines splits on every boundary Python's str.splitlines knows,
// dropping one trailing empty line.
func splitLines(s string) []string {
	var lines []string
	start := 0
	r := []rune(s)
	for i := 0; i < len(r); i++ {
		switch r[i] {
		case '\n', '\v', '\f', '\x1c', '\x1d', '\x1e', '\u0085', '\u2028', '\u2029':
		case '\r':
			lines = append(lines, string(r[start:i]))
			if i+1 < len(r) && r[i+1] == '\n' {
				i++
			}
			start = i + 1
			continue
		default:
			continue
		}
		lines = append(lines, string(r[start:i]))
		start = i + 1
	}
	if start < len(r) {
		lines = append(lines, string(r[start:]))
	}
	return lines
}

// RelayBody is a note with its material: bare after the note, or for a
// forward (header set) the header first and the material quoted.
func RelayBody(header, note, material string) string {
	if header == "" {
		if material != "" {
			return note + "\n" + material
		}
		return note
	}
	parts := []string{header, note}
	if material != "" {
		if q := QuoteLines(material); q != "" {
			parts = append(parts, q)
		}
	}
	return strings.Join(parts, "\n")
}

func captionText(caption string) string { return strings.TrimSpace(caption) }

// FormatAttachment is the relay of one fetched (or skipped) attachment.
func FormatAttachment(a Attachment, s Saved, caption, header string) string {
	c := captionText(caption)
	display := c
	if display == "" {
		display = "(none)"
	} else if header != "" {
		display = "quoted below"
	}
	var note string
	switch s.Failure {
	case FailOversize:
		note = fmt.Sprintf("[attachment skipped: exceeds %d byte limit (%d bytes) | %s | file_id: %s | caption: %s]",
			MaxInboundBytes, s.Size, a.Kind, a.FileID, display)
	case FailFetchFailed:
		note = fmt.Sprintf("[attachment unavailable: could not fetch after %d attempts | %s | file_id: %s | caption: %s]",
			DownloadAttempts, a.Kind, a.FileID, display)
	default:
		note = fmt.Sprintf("[attachment saved: %s | %s | %d bytes | caption: %s]", s.Path, a.Kind, s.Size, display)
	}
	return RelayBody(header, note, c)
}

// FormatDuration is m:ss of seconds, or ?:?? when unknown (negative).
func FormatDuration(seconds int) string {
	if seconds < 0 {
		return "?:??"
	}
	return fmt.Sprintf("%d:%02d", seconds/60, seconds%60)
}

// formatVoicePending is the first of a voice note's two relays.
func formatVoicePending(kind, duration, path, caption, header string) string {
	note := fmt.Sprintf("[attachment saved: %s | %s %s | %s]", path, kind, duration, english.T("media.transcribe.pending", nil))
	return RelayBody(header, note, captionText(caption))
}

// formatVoiceTranscript is the second relay: the transcript, or why not.
func formatVoiceTranscript(kind, duration string, mid int64, path, transcript, reason, header string) string {
	body := transcript
	if reason != "" {
		body = english.T("media.transcribe.failed", map[string]any{"reason": reason})
	}
	if header != "" && reason == "" {
		return RelayBody(header, fmt.Sprintf("[%s %s transcript (msg %d): quoted below] (audio: %s)", kind, duration, mid, path),
			transcript)
	}
	return RelayBody(header, fmt.Sprintf("[%s %s transcript (msg %d): %s] (audio: %s)", kind, duration, mid, body, path), "")
}
