package relay

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"math"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"yardr-tg/internal/config"
	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// NudgeHeldKeyPrefix reserves alert receipts and callback claims from caller sends.
const NudgeHeldKeyPrefix = "nudge-held:"

func execNudge(ctx context.Context, bin string, args ...string) error {
	// Run discards both streams, which can contain the cleared draft or settings.
	return exec.CommandContext(ctx, bin, args...).Run()
}

func (r *Relay) nudgeHeld(ctx context.Context, e yard.Event) error {
	if y := r.cfg.Yardr; !y.OperatorActs() || y.Bin == "" {
		return nil
	}
	if e.Seq == 0 || e.Seq > math.MaxInt64 {
		return errors.New("nudge_held seq is out of range")
	}
	var d struct {
		Crew     string `json:"crew"`
		User     string `json:"user"`
		Pane     string `json:"pane"`
		Reason   string `json:"reason"`
		Recovery string `json:"recovery"`
		Gate     string `json:"gate"`
	}
	if err := json.Unmarshal(e.Data, &d); err != nil {
		return errors.New("invalid nudge_held data")
	}
	if d.Crew == "" || d.User != "" {
		// Bridge routes and the unqualified CLI target name the standing crew session.
		return nil
	}
	routes, err := r.topics.crewRoutes(ctx, d.Crew)
	if err != nil || len(routes) == 0 {
		return err
	}
	// The stream starts from its persisted cursor (or the yard head on
	// first startup). Keep our own progress if another subscriber lags
	// behind and the Telegram delivery receipt has already expired.
	boundary := NudgeHeldKeyPrefix + d.Crew
	seq := strconv.FormatUint(e.Seq, 10)
	last, _, err := r.st.Cursor(ctx, boundary)
	if err != nil || int64(e.Seq) <= last {
		return err
	}
	text := r.cat.T("bridge.nudge_held", map[string]any{
		"crew": html.EscapeString(d.Crew), "pane": nudgeHeldField(d.Pane, 100), "reason": nudgeHeldField(d.Reason, 320),
	})
	if snip := r.nudgeHeldTail(ctx, d.Crew); snip != "" {
		text += "\n\n<pre>" + snip + "</pre>"
	}
	p := tg.SendMessageParams{
		ChatID: r.cfg.Bot.ChatID, MessageThreadID: routes[0].Thread, Text: text, ParseMode: tg.ParseModeHTML,
		LinkPreviewOptions: &tg.LinkPreviewOptions{IsDisabled: true},
	}
	// --clear refuses at a dialog or login screen, and a gate hold still
	// blocks delivery after a clear, so those alerts go buttonless.
	clearable := d.Gate == "" && d.Reason != "dialog" && d.Reason != "not_logged_in" &&
		!strings.HasPrefix(d.Reason, "the agent is at a dialog")
	callback := config.NudgeHeldCallbackPrefix + d.Crew + ":" + seq + ":"
	if clearable && len(callback+"dismiss") <= tg.MaxCallbackDataBytes {
		p.ReplyMarkup = &tg.InlineKeyboardMarkup{InlineKeyboard: [][]tg.InlineKeyboardButton{{
			{Text: r.cat.T("bridge.nudge_held_clear", nil), CallbackData: callback + "clear"},
			{Text: r.cat.T("bridge.nudge_held_dismiss", nil), CallbackData: callback + "dismiss"},
		}}}
	}
	err = r.once(ctx, boundary+":"+seq, "nudge_held", func() (string, error) {
		m, err := r.bot.SendMessage(ctx, p)
		if err != nil {
			return "", err
		}
		return strconv.FormatInt(m.MessageID, 10), nil
	})
	if err != nil {
		return err
	}
	_, err = r.st.AdvanceCursor(ctx, boundary, int64(e.Seq), r.now())
	return err
}

// The pane tail's bounds: lines kept, its length in runes, and how long
// the alert waits for the screen before sending without it.
const (
	nudgeHeldTailLines  = 6
	nudgeHeldTailRunes  = 450
	nudgeHeldScreenWait = 2 * time.Second
)

// nudgeHeldSecretRE recognizes credential-bearing pane output: secret
// assignments (BOT_TOKEN=…, "token": …) and authorization headers. A
// match suppresses the preview, never the alert.
var nudgeHeldSecretRE = regexp.MustCompile(`(?i)[A-Za-z0-9_.-]*(token|secret|credential|passw(?:or)?d|api[-_]?key)[A-Za-z0-9_.-]*\s*=\s*\S|[A-Za-z0-9_.-]*(token|secret|credential|passw(?:or)?d|api[-_]?key)\b["']?\s*:\s*\S|Authorization\s*:\s*\S+`)

// nudgeHeldBotPathRE recognizes a Bot API request path carrying a
// credential (/bot<id>:<secret>/…), which names no assignment or header.
var nudgeHeldBotPathRE = regexp.MustCompile(`/bot\d+:[A-Za-z0-9_-]+`)

// nudgeHeldHasToken reports whether ln carries the active bot credential,
// mirroring tg.Client's scrub: the full token or its secret half.
func nudgeHeldHasToken(bot *tg.Client, ln string) bool {
	if bot == nil || bot.Token == "" {
		return false
	}
	if strings.Contains(ln, bot.Token) {
		return true
	}
	if i := strings.IndexByte(bot.Token, ':'); i > 0 && i+1 < len(bot.Token) {
		return strings.Contains(ln, bot.Token[i+1:])
	}
	return false
}

// nudgeHeldTail is a compact HTML-escaped tail of crew's live pane for the
// held-nudge alert. Best effort: "" when the screen is unavailable, blank,
// unreadable or credential-bearing, so the alert still sends without it.
func (r *Relay) nudgeHeldTail(ctx context.Context, crew string) string {
	if r.aware == nil || r.aware.yard == nil {
		return ""
	}
	screenCtx, cancel := context.WithTimeout(ctx, nudgeHeldScreenWait)
	defer cancel()
	screen, err := r.aware.yard.SessionScreen(screenCtx, crew)
	if err != nil {
		return ""
	}
	var lines []string
	for _, ln := range strings.Split(ansi.ReplaceAllString(screen, ""), "\n") {
		ln = strings.TrimRight(strings.Map(nudgeHeldRune, strings.TrimSuffix(ln, "\r")), " \t")
		if ln == "" || strings.Trim(strings.TrimSpace(ln), "─━―‐‑‒–—-_=*#│┃┌┐└┘├┤┬┴┼╭╮╰╯") == "" {
			continue
		}
		lines = append(lines, ln)
	}
	// Scan before truncation: a credential anywhere in the pane
	// suppresses the preview, never the alert.
	for _, ln := range lines {
		if nudgeHeldSecretRE.MatchString(ln) || nudgeHeldBotPathRE.MatchString(ln) || nudgeHeldHasToken(r.bot, ln) {
			return ""
		}
	}
	if len(lines) > nudgeHeldTailLines {
		lines = lines[len(lines)-nudgeHeldTailLines:]
	}
	if len(lines) == 0 {
		return ""
	}
	s := strings.Join(lines, "\n")
	// Drop oldest lines first so the newest text survives; a single
	// over-long line clamps from the head instead of the tail.
	for len(lines) > 1 && len([]rune(s)) > nudgeHeldTailRunes {
		lines = lines[1:]
		s = strings.Join(lines, "\n")
	}
	if runes := []rune(s); len(runes) > nudgeHeldTailRunes {
		s = "…" + string(runes[len(runes)-nudgeHeldTailRunes+1:])
	}
	return html.EscapeString(s)
}

// nudgeHeldRune drops the control characters Telegram would 400 on,
// keeping tab.
func nudgeHeldRune(r rune) rune {
	if r == '\t' || !unicode.IsControl(r) {
		return r
	}
	return -1
}

func nudgeHeldField(s string, limit int) string {
	s = strings.Join(strings.Fields(s), " ")
	if runes := []rune(s); len(runes) > limit {
		s = string(runes[:limit]) + "…"
	}
	return html.EscapeString(s)
}

// nudgeHeldClearWait exceeds yardr's own 30s wait for session_nudged.
const nudgeHeldClearWait = 35 * time.Second

// nudgeHeldTap is called after the paired private chat and user check.
func (r *Relay) nudgeHeldTap(ctx context.Context, q *tg.CallbackQuery) {
	stale := r.cat.T("bridge.nudge_held_stale", nil)
	y := r.cfg.Yardr
	parts := strings.Split(strings.TrimPrefix(q.Data, config.NudgeHeldCallbackPrefix), ":")
	if !y.OperatorActs() || y.Bin == "" || q.Message.Date == 0 || q.Message.Text == "" ||
		len(q.Data) > tg.MaxCallbackDataBytes || len(parts) != 3 || parts[0] == "" ||
		(parts[2] != "clear" && parts[2] != "dismiss") {
		r.answer(ctx, q, stale, false)
		return
	}
	crew, seq, action := parts[0], parts[1], parts[2]
	routes, err := r.topics.crewRoutes(ctx, crew)
	if err != nil || len(routes) == 0 {
		r.answer(ctx, q, stale, false)
		return
	}
	key := NudgeHeldKeyPrefix + crew + ":" + seq
	alert, ok, err := r.st.Delivery(ctx, key)
	if err != nil || !ok || alert.Status != store.DeliverySent || alert.Receipt != strconv.FormatInt(q.Message.MessageID, 10) {
		r.answer(ctx, q, stale, false)
		return
	}
	// Claim either action once, before running the CLI. A killed process
	// or failed edit may leave the button visible even after a clear took.
	claim := key + ":resolved"
	if _, reserved, err := r.st.ReserveDelivery(ctx, claim, "nudge-held callback", r.now()); err != nil || !reserved {
		r.answer(ctx, q, stale, false)
		return
	}
	result := "bridge.nudge_held_dismissed"
	if action == "clear" {
		runCtx, cancel := context.WithTimeout(ctx, nudgeHeldClearWait)
		err := r.runNudge(runCtx, y.Bin, "--home", y.Home, "--actor", y.Operator, "session", "nudge", crew, "--clear")
		cancel()
		result = "bridge.nudge_held_cleared"
		if err != nil {
			result = "bridge.nudge_held_failed"
		}
	}
	if err := r.st.FinishDelivery(ctx, claim, store.DeliverySent, "", r.now()); err != nil {
		r.log.Warn("relay: nudge_held resolution not recorded", "msg", q.Message.MessageID)
	}
	text := r.cat.T(result, nil)
	r.answer(ctx, q, text, result == "bridge.nudge_held_failed")
	_, err = r.bot.EditMessageText(ctx, tg.EditMessageTextParams{
		ChatID: r.cfg.Bot.ChatID, MessageID: q.Message.MessageID, Text: q.Message.Text + "\n\n" + text,
		Entities: q.Message.Entities, ReplyMarkup: &tg.InlineKeyboardMarkup{InlineKeyboard: [][]tg.InlineKeyboardButton{}},
		LinkPreviewOptions: &tg.LinkPreviewOptions{IsDisabled: true},
	})
	if err != nil {
		r.log.Warn("relay: nudge_held alert not updated", "msg", q.Message.MessageID)
	}
}
