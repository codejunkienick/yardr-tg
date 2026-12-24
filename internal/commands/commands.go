// Package commands runs the user's own [[command]] handlers: an executable
// (argv alone, never a shell) or a loopback URL, given the JSON of one
// command or tap and answering {"actions": [...]}, the same contract as the
// Python bridge. A handler runs under its timeout with its output capped,
// and with a fixed environment: nothing of the bridge's own (its token, its
// secrets, its settings path) reaches it.
package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"yardr-tg/internal/config"
	"yardr-tg/internal/media"
	"yardr-tg/internal/tg"
)

// Bounds of a handler's run and answer, as the Python bridge's.
const (
	OutputMax     = 64 << 10
	MaxActions    = 32
	MaxButtons    = 100
	MaxPerRow     = 8
	ButtonTextMax = 256
	AnswerMax     = 200
	// Path is a handler's whole PATH.
	Path = "/usr/local/bin:/usr/bin:/bin"
)

// Failure is a run or an answer the bridge will not act on; Reason is a
// fixed code, never anything the handler printed.
type Failure struct{ Reason string }

func (f *Failure) Error() string { return "command handler: " + f.Reason }

func fail(reason string) error { return &Failure{Reason: reason} }

var commandRE = regexp.MustCompile(`(?s)^/([a-z0-9_]{1,32})(?:@([A-Za-z0-9_]{1,64}))?(?: (.*))?$`)

// Match is the [[command]] a message's text runs, and its arguments: the
// registered /<name>, or /<name>@<this bot>, alone or before a space.
func Match(cfg *config.Config, text string) (*config.Command, string, bool) {
	m := commandRE.FindStringSubmatch(text)
	if m == nil || (m[2] != "" && !strings.EqualFold(m[2], cfg.Bot.AccountID)) {
		return nil, "", false
	}
	for i := range cfg.Commands {
		if cfg.Commands[i].Name == m[1] {
			return &cfg.Commands[i], m[3], true
		}
	}
	return nil, "", false
}

// ForCallback is the [[command]] whose callback_prefix starts data; the
// settings keep prefixes from starting one another, so at most one does.
func ForCallback(cfg *config.Config, data string) *config.Command {
	for i := range cfg.Commands {
		if data != "" && strings.HasPrefix(data, cfg.Commands[i].CallbackPrefix) {
			return &cfg.Commands[i]
		}
	}
	return nil
}

// Payload is what a handler reads: one command (Args set) or one tap
// (CallbackData set).
type Payload struct {
	Kind              string  `json:"kind"`
	Command           string  `json:"command"`
	Args              *string `json:"args"`
	UpdateID          int64   `json:"update_id"`
	MessageID         *int64  `json:"message_id"`
	CallbackData      *string `json:"callback_data"`
	CallbackMessageID *int64  `json:"callback_message_id"`
	ReceivedAt        string  `json:"received_at"`
	UserDisplayName   string  `json:"user_display_name"`
}

// Action is one validated step of a handler's answer.
type Action struct {
	Type      string // send, edit, edit_caption or answer_callback
	Text      string // as Telegram takes it (HTML for html and markdown)
	ParseMode string
	MessageID int64
	Keyboard  *tg.InlineKeyboardMarkup
	Alert     bool
}

// Invoke runs cmd for p and answers its validated actions, or a *Failure.
func Invoke(ctx context.Context, cfg *config.Config, cmd *config.Command, p Payload) ([]Action, error) {
	data, err := json.Marshal(p)
	if err != nil {
		return nil, fail("payload_unencodable")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(cmd.Timeout)*time.Second)
	defer cancel()
	var raw []byte
	if cmd.URL != "" {
		raw, err = post(ctx, cmd.URL, data)
	} else {
		raw, err = run(ctx, cfg, cmd, data)
	}
	if err != nil {
		return nil, err
	}
	return Parse(cfg, raw, p.Kind)
}

// Env is a handler's whole environment.
func Env(cfg *config.Config, name string) []string {
	home := os.Getenv("HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	lang := os.Getenv("LANG")
	if lang == "" {
		lang = "C.UTF-8"
	}
	return []string{"PATH=" + Path, "HOME=" + home, "LANG=" + lang, "TZ=" + cfg.TimezoneName,
		"TELEGRAM_BRIDGE_COMMAND=" + name}
}

func run(ctx context.Context, cfg *config.Config, cmd *config.Command, data []byte) ([]byte, error) {
	out, code, err := media.RunHandler(ctx, []string{cmd.Handler}, Env(cfg, cmd.Name), filepath.Dir(cmd.Handler), data, OutputMax)
	switch {
	case ctx.Err() != nil:
		return nil, fail("timeout")
	case errors.Is(err, media.ErrOverflow):
		return nil, fail("output_too_large")
	case err != nil:
		return nil, fail("handler_not_started")
	case code != 0:
		return nil, fail("exit_status")
	}
	return out, nil
}

// handlerClient posts to a loopback handler: no proxy, no redirect.
var handlerClient = &http.Client{
	Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func post(ctx context.Context, url string, data []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return nil, fail("handler_unreachable")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := handlerClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, fail("timeout")
		}
		return nil, fail("handler_unreachable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fail("http_status")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, OutputMax+1))
	switch {
	case ctx.Err() != nil:
		return nil, fail("timeout")
	case err != nil:
		return nil, fail("handler_unreachable")
	case len(body) > OutputMax:
		return nil, fail("output_too_large")
	}
	return body, nil
}

// actionKeys are each action's required and optional keys.
var actionKeys = map[string][2][]string{
	"send":            {{"type", "text"}, {"format", "keyboard"}},
	"edit":            {{"type", "message_id", "text"}, {"format", "keyboard"}},
	"edit_caption":    {{"type", "message_id", "text"}, {"format", "keyboard"}},
	"answer_callback": {{"type"}, {"text", "alert"}},
}

// Parse validates one handler answer. It is an instruction to the bridge,
// not a read model: a key it does not know refuses it.
func Parse(cfg *config.Config, raw []byte, kind string) ([]Action, error) {
	if len(raw) > OutputMax {
		return nil, fail("output_too_large")
	}
	if !utf8.Valid(raw) {
		return nil, fail("invalid_unicode")
	}
	var answer map[string]json.RawMessage
	if json.Unmarshal(raw, &answer) != nil {
		return nil, fail("malformed_json")
	}
	var items []map[string]json.RawMessage
	if len(answer) != 1 || answer["actions"] == nil || json.Unmarshal(answer["actions"], &items) != nil {
		return nil, fail("not_an_actions_object")
	}
	if len(items) > MaxActions {
		return nil, fail("too_many_actions")
	}
	var out []Action
	answered := false
	for _, it := range items {
		var a Action
		if it == nil || json.Unmarshal(it["type"], &a.Type) != nil {
			return nil, fail("unknown_action_type")
		}
		keys, ok := actionKeys[a.Type]
		if !ok {
			return nil, fail("unknown_action_type")
		}
		for _, k := range keys[0] {
			if it[k] == nil {
				return nil, fail("unknown_action_key")
			}
		}
		for k := range it {
			if !slices.Contains(keys[0], k) && !slices.Contains(keys[1], k) {
				return nil, fail("unknown_action_key")
			}
		}
		if a.Type == "answer_callback" {
			if kind != "callback" || answered || !str(it["text"], &a.Text) || utf8.RuneCountInString(a.Text) > AnswerMax ||
				(it["alert"] != nil && json.Unmarshal(it["alert"], &a.Alert) != nil) {
				return nil, fail("invalid_answer")
			}
			answered = true
			out = append(out, a)
			continue
		}
		if err := actionText(it, &a); err != nil {
			return nil, err
		}
		if a.Type != "send" && (json.Unmarshal(it["message_id"], &a.MessageID) != nil || a.MessageID <= 0) {
			return nil, fail("invalid_message_id")
		}
		if it["keyboard"] != nil {
			var v any
			_ = json.Unmarshal(it["keyboard"], &v)
			rows, reason := Rows(cfg.Mini, v)
			if reason != "" {
				return nil, fail(reason)
			}
			for _, row := range rows {
				for _, b := range row {
					if b.CopyText != nil || b.WebApp != nil {
						continue // no callback to own
					}
					if ForCallback(cfg, b.CallbackData) == nil {
						return nil, fail("foreign_callback_data")
					}
				}
			}
			a.Keyboard = &tg.InlineKeyboardMarkup{InlineKeyboard: rows}
		}
		out = append(out, a)
	}
	return out, nil
}

// str reads an optional string; absent is "".
func str(raw json.RawMessage, into *string) bool {
	return raw == nil || json.Unmarshal(raw, into) == nil
}

func actionText(it map[string]json.RawMessage, a *Action) error {
	format := "plain"
	if !str(it["format"], &format) || (format != "plain" && format != "html" && format != "markdown") {
		return fail("format_unsupported")
	}
	var text string
	if json.Unmarshal(it["text"], &text) != nil {
		return fail("invalid_text")
	}
	body, visible, reason := tg.Render(text, format)
	if reason != "" {
		if format == "markdown" {
			return fail(reason)
		}
		return fail("invalid_html")
	}
	limit := tg.MaxTextUnits
	if a.Type == "edit_caption" {
		limit = tg.MaxCaptionUnits
	}
	if strings.TrimSpace(visible) == "" || tg.UTF16Len(visible) > limit {
		return fail("invalid_text")
	}
	a.Text = body
	if format != "plain" {
		a.ParseMode = tg.ParseModeHTML
	}
	return nil
}

var beadIDRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Rows requires exactly a label and one action per button. Only the
// configured Mini App may supply a web_app URL.
func Rows(mini config.Mini, v any) ([][]tg.InlineKeyboardButton, string) {
	rows, ok := v.([]any)
	if !ok || len(rows) == 0 {
		return nil, "invalid_keyboard"
	}
	var out [][]tg.InlineKeyboardButton
	n := 0
	for _, r := range rows {
		row, ok := r.([]any)
		if !ok || len(row) < 1 || len(row) > MaxPerRow {
			return nil, "invalid_keyboard"
		}
		var bs []tg.InlineKeyboardButton
		for _, b := range row {
			n++
			m, ok := b.(map[string]any)
			text, tok := m["text"].(string)
			if !ok || len(m) != 2 || !tok || n > MaxButtons || strings.TrimSpace(text) == "" ||
				utf8.RuneCountInString(text) > ButtonTextMax {
				return nil, "invalid_keyboard"
			}
			btn := tg.InlineKeyboardButton{Text: text}
			data, hasData := m["callback_data"].(string)
			_, hasCopy := m["copy_text"]
			id, hasBead := m["mini_bead"].(string)
			switch {
			case hasBead:
				if !beadIDRE.MatchString(id) {
					return nil, "invalid_keyboard"
				}
				link := mini.BeadURL(id)
				if link == "" {
					return nil, "mini_public_url_not_configured"
				}
				btn.WebApp = &tg.WebAppInfo{URL: link}
			case hasData:
				if data == "" || len(data) > tg.MaxCallbackDataBytes {
					return nil, "invalid_keyboard"
				}
				btn.CallbackData = data
			case hasCopy:
				ctext, ok := copyText(m["copy_text"])
				if !ok {
					return nil, "invalid_keyboard"
				}
				btn.CopyText = &tg.CopyTextButton{Text: ctext}
			default:
				return nil, "invalid_keyboard"
			}
			bs = append(bs, btn)
		}
		out = append(out, bs)
	}
	return out, ""
}

// copyText reads a copy_text payload: Telegram's {"text": ...} or a string
// shorthand. The text holds 1-256 characters.
func copyText(v any) (string, bool) {
	if s, ok := v.(string); ok {
		n := utf8.RuneCountInString(s)
		return s, n >= 1 && n <= tg.MaxCopyTextRunes
	}
	m, ok := v.(map[string]any)
	text, tok := m["text"].(string)
	if !ok || len(m) != 1 || !tok {
		return "", false
	}
	n := utf8.RuneCountInString(text)
	return text, n >= 1 && n <= tg.MaxCopyTextRunes
}
