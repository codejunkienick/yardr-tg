package relay

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"math"
	"os/exec"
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

// A bead session has no crew topic. This ledger slot cannot be a crew name.
const beadHold = "~session"

func execNudge(ctx context.Context, bin string, args ...string) error {
	// Run discards both streams, which can contain the cleared draft or settings.
	return exec.CommandContext(ctx, bin, args...).Run()
}

func (r *Relay) nudgeHeld(ctx context.Context, e yard.Event) error {
	if !r.cfg.Yardr.OperatorActs() {
		return nil
	}
	if e.Seq == 0 || e.Seq > math.MaxInt64 {
		return errors.New("nudge_held seq is out of range")
	}
	var d struct {
		Crew    string `json:"crew"`
		User    string `json:"user"`
		Pane    string `json:"pane"`
		Reason  string `json:"reason"`
		Session string `json:"session"`
		What    string `json:"what"`
		Gate    string `json:"gate"`
	}
	if err := json.Unmarshal(e.Data, &d); err != nil {
		return errors.New("invalid nudge_held data")
	}
	// An idle first prompt also raises session_stalled, without a held
	// send ("what"). Conversation sessions have no operator crew route.
	if d.User != "" || (d.Session != "" && !config.ValidCrewName(d.Session)) || (e.Kind == "session_stalled" && d.What == "") {
		return nil
	}
	crewStall := e.Kind == "session_stalled" && d.Crew != ""
	slot, target := d.Crew, d.Session
	var thread int64
	if d.Crew != "" {
		routes, err := r.topics.crewRoutes(ctx, d.Crew)
		if err != nil || len(routes) == 0 {
			return err
		}
		thread = routes[0].Thread
		if target == "" {
			if r.cfg.Yardr.Bin == "" && (!crewStall || r.aware == nil || r.aware.yard == nil) {
				return nil
			}
			target = d.Crew
		}
	} else {
		// Only a live bead session can address General. Never resolve an
		// unbound event as a crew name or use it as a CLI argument.
		if e.Bead == "" || target == "" || r.aware == nil || r.aware.yard == nil {
			return nil
		}
		ss, err := r.aware.yard.GetSession(ctx, target)
		if err != nil || ss.ID != target || ss.Bead != e.Bead || ss.Stopped || ss.EndedAt != nil || !ss.Handle.NudgeStalled() {
			return err
		}
		slot = beadHold
	}
	// The stream starts from its persisted cursor (or the yard head on
	// first startup). Keep our own progress if another subscriber lags
	// behind and the Telegram delivery receipt has already expired.
	boundary := NudgeHeldKeyPrefix + slot
	seq := strconv.FormatUint(e.Seq, 10)
	last, _, err := r.st.Cursor(ctx, boundary)
	if err != nil || int64(e.Seq) <= last {
		return err
	}
	title, button := "bridge.nudge_held", "bridge.nudge_held_clear"
	if e.Kind == "session_stalled" || (d.Session != "" && d.Reason == "") {
		title = "bridge.nudge_stalled"
	}
	if crewStall || d.Session != "" {
		button = "bridge.nudge_release"
	}
	text := r.cat.T(title, map[string]any{
		"crew": html.EscapeString(target), "pane": nudgeHeldField(d.Pane, 100), "reason": nudgeHeldField(d.Reason, 320),
	})
	if snip := r.nudgeHeldTail(ctx, target); snip != "" {
		text += "\n\n<pre>" + snip + "</pre>"
	}
	p := tg.SendMessageParams{
		ChatID: r.cfg.Bot.ChatID, MessageThreadID: thread, Text: text, ParseMode: tg.ParseModeHTML,
		LinkPreviewOptions: &tg.LinkPreviewOptions{IsDisabled: true},
	}
	// --clear refuses at a dialog or login screen, and a gate hold still
	// blocks delivery after a clear, so those alerts go buttonless.
	clearable := d.Gate == "" && d.Reason != "dialog" && d.Reason != "not_logged_in" &&
		!strings.HasPrefix(d.Reason, "the agent is at a dialog")
	callback := config.NudgeHeldCallbackPrefix + slot + ":" + seq + ":"
	if clearable && len(callback+"dismiss") <= tg.MaxCallbackDataBytes {
		p.ReplyMarkup = &tg.InlineKeyboardMarkup{InlineKeyboard: [][]tg.InlineKeyboardButton{{
			{Text: r.cat.T(button, nil), CallbackData: callback + "clear"},
			{Text: r.cat.T("bridge.nudge_held_dismiss", nil), CallbackData: callback + "dismiss"},
		}}}
	}
	err = r.once(ctx, boundary+":"+seq, "nudge_held", func() (string, error) {
		m, err := r.bot.SendMessage(ctx, p)
		if err != nil {
			return "", err
		}
		// Bind the target to our durable receipt, never callback data.
		// Legacy crew-only receipts contain just the message ID.
		receipt := strconv.FormatInt(m.MessageID, 10)
		if p.ReplyMarkup == nil {
			receipt = "notice:" + receipt
		} else if crewStall {
			// Preserve lift copy even when an older yard requires the CLI.
			receipt += ":stall:" + target
		} else if d.Session != "" {
			receipt += ":" + d.Session
		}
		return receipt, nil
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

// botToken returns bot's token when bot is non-nil.
func botToken(bot *tg.Client) string {
	if bot == nil {
		return ""
	}
	return bot.Token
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
	// Scan the raw screen: stripping first can let an unterminated
	// escape swallow a credential's first bytes and blind detection.
	tok := botToken(r.bot)
	if config.HasSecret(screen, tok) {
		return ""
	}
	plain := config.StripANSI(screen)
	var lines []string
	for _, ln := range strings.Split(plain, "\n") {
		ln = strings.TrimRight(strings.Map(nudgeHeldRune, strings.TrimSuffix(ln, "\r")), " \t")
		if ln == "" || strings.Trim(strings.TrimSpace(ln), "─━―‐‑‒–—-_=*#│┃┌┐└┘├┤┬┴┼╭╮╰╯") == "" {
			continue
		}
		lines = append(lines, ln)
	}
	// Scan normalized screen before truncation: a credential anywhere in
	// the pane suppresses the preview, never the alert.
	if len(lines) == 0 || config.HasSecret(strings.Join(lines, "\n"), tok) {
		return ""
	}
	if len(lines) > nudgeHeldTailLines {
		lines = lines[len(lines)-nudgeHeldTailLines:]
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
	if !y.OperatorActs() || q.Message.Date == 0 || q.Message.Text == "" ||
		len(q.Data) > tg.MaxCallbackDataBytes || len(parts) != 3 || parts[0] == "" ||
		(parts[2] != "clear" && parts[2] != "dismiss") {
		r.answer(ctx, q, stale, false)
		return
	}
	crew, seq, action := parts[0], parts[1], parts[2]
	if crew != beadHold {
		routes, err := r.topics.crewRoutes(ctx, crew)
		if err != nil || len(routes) == 0 {
			r.answer(ctx, q, stale, false)
			return
		}
	}
	key := NudgeHeldKeyPrefix + crew + ":" + seq
	alert, ok, err := r.st.Delivery(ctx, key)
	mid, session, bound := strings.Cut(alert.Receipt, ":")
	session, crewStall := strings.CutPrefix(session, "stall:")
	if err != nil || !ok || alert.Status != store.DeliverySent || mid != strconv.FormatInt(q.Message.MessageID, 10) ||
		(session == "" && (bound || crew == beadHold || y.Bin == "")) {
		r.answer(ctx, q, stale, false)
		return
	}
	// Claim either action once, before the operator call. A killed process
	// or failed edit may leave the button visible even after a clear took.
	claim, reserved, err := r.claimNudge(ctx, key)
	if err != nil || !reserved {
		r.answer(ctx, q, stale, false)
		return
	}
	result := "bridge.nudge_held_dismissed"
	if action == "clear" {
		runCtx, cancel := context.WithTimeout(ctx, nudgeHeldClearWait)
		result = r.clearNudge(runCtx, crew, session, crewStall)
		cancel()
	}
	r.finishNudge(ctx, claim, q.Message.MessageID)
	text := r.cat.T(result, nil)
	r.answer(ctx, q, text, result == "bridge.nudge_held_failed" || result == "bridge.nudge_release_failed")
	_, err = r.bot.EditMessageText(ctx, tg.EditMessageTextParams{
		ChatID: r.cfg.Bot.ChatID, MessageID: q.Message.MessageID, Text: q.Message.Text + "\n\n" + text,
		Entities: q.Message.Entities, ReplyMarkup: &tg.InlineKeyboardMarkup{InlineKeyboard: [][]tg.InlineKeyboardButton{}},
		LinkPreviewOptions: &tg.LinkPreviewOptions{IsDisabled: true},
	})
	if err != nil {
		r.log.Warn("relay: nudge_held alert not updated", "msg", q.Message.MessageID)
	}
}

func (r *Relay) claimNudge(ctx context.Context, key string) (string, bool, error) {
	claim := key + ":resolved"
	_, reserved, err := r.st.ReserveDelivery(ctx, claim, "nudge-held callback", r.now())
	return claim, reserved, err
}

func (r *Relay) finishNudge(ctx context.Context, claim string, mid int64) {
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	err := r.st.FinishDelivery(save, claim, store.DeliverySent, "", r.now())
	cancel()
	if err != nil {
		r.log.Warn("relay: nudge_held resolution not recorded", "msg", mid)
	}
}

// settleNudges matches the crew slot or, in the shared bead slot, the
// session bound to each receipt. A lift can retire several older alerts.
func (r *Relay) settleNudges(ctx context.Context, e yard.Event) error {
	if !r.cfg.Yardr.OperatorActs() {
		return nil
	}
	var d struct {
		Crew    string `json:"crew"`
		Session string `json:"session"`
		User    string `json:"user"`
	}
	if e.Seq == 0 || e.Seq > math.MaxInt64 || json.Unmarshal(e.Data, &d) != nil {
		return errors.New("invalid nudge lift event")
	}
	if d.User != "" {
		return nil
	}
	slot := d.Crew
	if slot == "" && config.ValidCrewName(d.Session) {
		slot = beadHold
	} else if !config.ValidCrewName(slot) {
		return nil
	}
	prefix := NudgeHeldKeyPrefix + slot
	alerts, err := r.st.OpenAlerts(ctx, prefix)
	if err != nil {
		return err
	}
	for _, alert := range alerts {
		seq, err := strconv.ParseUint(strings.TrimPrefix(alert.Key, prefix+":"), 10, 64)
		if err != nil || seq >= e.Seq {
			continue
		}
		id, target, _ := strings.Cut(alert.Receipt, ":")
		mid, err := strconv.ParseInt(id, 10, 64)
		if err != nil || mid <= 0 || target == "" {
			continue // buttonless notice or legacy draft
		}
		if slot == beadHold && target != d.Session || slot != beadHold && !strings.HasPrefix(target, "stall:") {
			continue
		}
		claim, reserved, err := r.claimNudge(ctx, alert.Key)
		if err != nil {
			return err
		}
		if !reserved {
			continue
		}
		_, err = r.bot.EditMessageReplyMarkup(ctx, tg.EditMessageReplyMarkupParams{ChatID: r.cfg.Bot.ChatID, MessageID: mid})
		if err != nil {
			r.log.Warn("relay: nudge_held keyboard not removed", "msg", mid)
		}
		// The hold is gone even if Telegram cannot update the message.
		r.finishNudge(ctx, claim, mid)
	}
	return nil
}

// A refusal or an uncertain RPC must never trigger a second write. The
// older CLI clears a draft and delivers it, which the RPC does not do.
func (r *Relay) clearNudge(ctx context.Context, crew, session string, crewStall bool) string {
	y := r.cfg.Yardr
	if session != "" {
		if r.aware == nil || r.aware.yard == nil {
			return "bridge.nudge_release_failed"
		}
		lifted, err := r.aware.yard.ClearNudgeHold(ctx, session)
		switch {
		case err == nil && lifted:
			return "bridge.nudge_released"
		case err == nil:
			return "bridge.nudge_no_hold"
		case !errors.Is(err, yard.ErrNoMethod) || crew == beadHold || y.Bin == "":
			return "bridge.nudge_release_failed"
		}
	}
	success, failure := "bridge.nudge_held_cleared", "bridge.nudge_held_failed"
	if crewStall {
		success, failure = "bridge.nudge_released", "bridge.nudge_release_failed"
	}
	if err := r.runNudge(ctx, y.Bin, "--home", y.Home, "--actor", y.Operator, "session", "nudge", crew, "--clear"); err != nil {
		return failure
	}
	return success
}
