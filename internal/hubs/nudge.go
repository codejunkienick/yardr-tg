package hubs

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"yardr-tg/internal/config"
	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// /nudge verbs: subject is the target (a crew member or a session id),
// guard is kindCrew ("crew") or "session:<bead>".
const (
	verbNudgeList   = "nudge.list"
	verbNudgePick   = "nudge.pick"
	verbNudgeSend   = "nudge.send"
	verbNudgeWords  = "nudge.words"
	verbNudgeCancel = "nudge.cancel"
)

const (
	kindCrew    = "crew"
	kindSession = "session"
)

// DefaultNudge is the line a Send default types into the agent's pane.
const DefaultNudge = "You've been nudged: read your mail and answer."

// Nudge bounds: picker rows, and the words the yard takes.
const (
	maxTargets = 20
	maxWords   = 1000
)

// target is one nudgeable session.
type target struct {
	id      string
	bead    string
	session bool
	title   string
}

func (s *Service) targetOf(b store.CardButton) target {
	if bead, ok := strings.CutPrefix(b.Guard, kindSession+":"); ok {
		return target{id: b.CardID, bead: bead, session: true, title: s.t("nudge.title.session", map[string]any{"target": b.CardID})}
	}
	if b.Guard == kindSession {
		return target{id: b.CardID, session: true, title: s.t("nudge.title.session", map[string]any{"target": b.CardID})}
	}
	return target{id: b.CardID, title: s.t("nudge.title.crew", map[string]any{"target": b.CardID})}
}

func (t target) guard() string {
	if !t.session {
		return kindCrew
	}
	if t.bead != "" {
		return kindSession + ":" + t.bead
	}
	return kindSession
}

// nudgePicker lists the live crew sessions, then the running bead sessions
// newest first.
func (s *Service) nudgePicker(ctx context.Context) view {
	v := view{lines: []string{bold(s.t("nudge.picker.heading", nil))}}
	type row struct{ label, id, kind string }
	var rows []row
	crew, err := s.yard.Crew(ctx)
	if err != nil {
		v.lines = append(v.lines, esc(s.t("nudge.notice.crew_list_unavailable", nil)))
	}
	sort.Slice(crew, func(i, j int) bool { return crew[i].Name < crew[j].Name })
	for _, m := range crew {
		if m.Enabled && m.State == "running" {
			_, word := crewWord(m)
			if k := "nudge.status." + word; s.cat.Has(k) {
				word = s.t(k, nil)
			}
			rows = append(rows, row{s.t("nudge.picker.crew", map[string]any{"name": m.Name, "status": word}), m.Name, kindCrew})
		}
	}
	sessions, err := s.yard.ListSessions(ctx, yard.SessionFilter{Running: true})
	if err != nil {
		v.lines = append(v.lines, esc(s.t("nudge.notice.session_list_unavailable", nil)))
	}
	sort.SliceStable(sessions, func(i, j int) bool { return sessions[i].StartedAt.After(sessions[j].StartedAt) })
	for _, ss := range sessions {
		if ss.Kind == "" || ss.Bead == "" {
			continue // no agent's pane to notify
		}
		key := "nudge.picker.session"
		if ss.Stage == "" {
			key = "nudge.picker.session_no_stage"
		}
		rows = append(rows, row{s.t(key, map[string]any{"bead": ss.Bead, "stage": ss.Stage, "kind": ss.Kind}), ss.ID, kindSession + ":" + ss.Bead})
	}
	if len(rows) == 0 {
		v.lines = append(v.lines, esc(s.t("nudge.picker.empty", nil)))
	}
	for i, r := range rows {
		if i == maxTargets {
			v.lines = append(v.lines, esc(s.t("nudge.picker.overflow", map[string]any{"overflow": len(rows) - maxTargets, "command": "/nudge"})))
			break
		}
		v.rows = append(v.rows, []button{{text: r.label, verb: verbNudgePick, subject: r.id, guard: r.kind}})
	}
	return v
}

// nudgeChoice is the card that asks how to nudge t; note is a line under
// its heading.
func (s *Service) nudgeChoice(t target, note string) view {
	v := view{lines: []string{bold(s.t("nudge.card.heading", map[string]any{"title": t.title}))}}
	if note != "" {
		v.lines = append(v.lines, esc(note))
	}
	lineKey := "nudge.confirm.crew_line"
	if t.session {
		lineKey = "nudge.confirm.session_line"
	}
	v.lines = append(v.lines, esc(s.t(lineKey, nil)), "<pre>"+esc(DefaultNudge)+"</pre>")
	b := func(key, verb string) []button {
		return []button{{text: s.t(key, nil), verb: verb, subject: t.id, guard: t.guard()}}
	}
	v.rows = [][]button{b("nudge.button.send_default", verbNudgeSend), b("nudge.button.type_message", verbNudgeWords),
		b("nudge.button.other_member", verbNudgeList), b("nudge.button.cancel", verbNudgeCancel)}
	return v
}

// liveSessionBead returns t's bead when session t.id is still running on it
// (or on any bead for a legacy button with t.bead == ""), or "" when not.
func (s *Service) liveSessionBead(ctx context.Context, t target) (string, error) {
	running, err := s.yard.ListSessions(ctx, yard.SessionFilter{Bead: t.bead, Running: true})
	if errors.Is(err, yard.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	for _, ss := range running {
		if ss.ID == t.id && ss.Bead != "" && (t.bead == "" || ss.Bead == t.bead) {
			return ss.Bead, nil
		}
	}
	return "", nil
}

// live reports whether t still has a live session to type into.
func (s *Service) live(ctx context.Context, t target) (bool, error) {
	if !t.session {
		m, err := s.yard.GetCrew(ctx, t.id)
		if errors.Is(err, yard.ErrNotFound) {
			return false, nil
		}
		return err == nil && m.Enabled && m.State == "running", err
	}
	bead, err := s.liveSessionBead(ctx, t)
	return bead != "", err
}

func (s *Service) tapNudgeList(ctx context.Context, m *tg.Message, _ store.CardButton) (string, bool) {
	return s.redraw(ctx, m, s.nudgePicker(ctx), "")
}

func (s *Service) tapNudgePick(ctx context.Context, m *tg.Message, b store.CardButton) (string, bool) {
	t := s.targetOf(b)
	ok, err := s.live(ctx, t)
	switch {
	case err != nil:
		return s.t("nudge.notice.unavailable", nil), false
	case !ok:
		return s.redraw(ctx, m, s.nudgePicker(ctx), s.t("nudge.notice.no_such_kind", map[string]any{"kind": t.title}))
	}
	return s.redraw(ctx, m, s.nudgeChoice(t, ""), "")
}

func (s *Service) tapNudgeWords(ctx context.Context, m *tg.Message, b store.CardButton) (string, bool) {
	t := s.targetOf(b)
	v := view{lines: []string{bold(s.t("nudge.card.heading", map[string]any{"title": t.title})),
		esc(s.t("nudge.choice.words_prompt", nil))},
		rows: [][]button{{{text: s.t("nudge.button.cancel", nil), verb: verbNudgeCancel, subject: t.id, guard: t.guard()}}}}
	return s.redraw(ctx, m, v, s.t("nudge.reply.words", nil))
}

func (s *Service) tapNudgeCancel(ctx context.Context, m *tg.Message, b store.CardButton) (string, bool) {
	t := s.targetOf(b)
	v := view{lines: []string{bold(s.t("nudge.card.heading", map[string]any{"title": t.title})), esc(s.t("nudge.notice.cancelled", nil))}}
	return s.redraw(ctx, m, v, s.t("nudge.notice.cancelled", nil))
}

func (s *Service) tapNudgeSend(ctx context.Context, m *tg.Message, b store.CardButton) (string, bool) {
	notice, _ := s.nudge(ctx, m, s.targetOf(b), DefaultNudge)
	return notice, false
}

// nudge delivers words to t using stock yardr RPCs: Mail for a crew member
// (which the daemon nudges the crew's pane with when idle) or AddNotedAs on
// the bead for an active bead session (which wakes/notifies the session when
// idle). ok is false when nothing was recorded: the card stands.
func (s *Service) nudge(ctx context.Context, card *tg.Message, t target, words string) (notice string, ok bool) {
	var err error
	var bead string
	var noted *yard.BeadNote
	if !t.session {
		err = s.yard.Mail(ctx, t.id, words, nil)
	} else {
		bead, err = s.liveSessionBead(ctx, t)
		if err != nil {
			var refused *yard.CallError
			if !errors.Is(err, yard.ErrUnavailable) && !errors.Is(err, yard.ErrReplacing) && errors.As(err, &refused) {
				return s.t("nudge.notice.refused", nil), false
			}
			return s.t("nudge.notice.unavailable", nil), false
		}
		if bead == "" {
			return s.t("nudge.notice.no_such_kind", map[string]any{"kind": t.title}), false
		}
		noted, err = s.yard.AddNotedAs(ctx, bead, words, nil)
	}
	var refused *yard.CallError
	switch {
	case err == nil:
	case errors.Is(err, yard.ErrNotFound):
		return s.t("nudge.notice.no_such", map[string]any{"target": t.id}), false
	case errors.Is(err, yard.ErrUnavailable), errors.Is(err, yard.ErrReplacing):
		return s.t("nudge.notice.unavailable", nil), false
	case errors.As(err, &refused):
		return s.t("nudge.notice.refused", nil), false
	default:
		// It may have been recorded: never asked again from here.
		s.log.Warn("hubs: nudge uncertain", "err", err)
		notice = s.t("nudge.notice.uncertain", nil)
	}
	showTail := true
	if notice == "" {
		switch {
		case !t.session || (noted != nil && noted.Notify == t.id):
			notice = s.t("nudge.notice.requested", nil)
		case noted != nil && noted.Notify != "":
			notice = s.t("nudge.notice.note_recorded_other_session", map[string]any{"bead": bead, "target": t.id, "notify": noted.Notify})
			showTail = false
		default:
			notice = s.t("nudge.notice.note_recorded_no_session", map[string]any{"bead": bead, "target": t.id})
			showTail = false
		}
	}
	v := view{lines: []string{bold(s.t("nudge.card.heading", map[string]any{"title": t.title})),
		"<pre>" + esc(words) + "</pre>", esc(notice)}}
	if showTail {
		if tail := s.paneTail(ctx, t.id); tail != "" {
			v.lines = append(v.lines, "<pre>"+tail+"</pre>")
		}
	}
	if _, err := s.show(ctx, card, v); err != nil {
		s.log.Warn("hubs: nudge card redraw", "err", err)
	}
	return notice, true
}

// The pane tail's bounds: lines kept, and its display length in UTF-16
// units.
const (
	maxPaneLines = 10
	maxPaneUnits = 1500
)

// paneTail is the last maxPaneLines non-empty lines of session's screen,
// HTML-escaped, "" when the screen is unreadable, blank, or carries a
// credential. It never fails the nudge it reports on.
func (s *Service) paneTail(ctx context.Context, session string) string {
	screen, err := s.yard.SessionScreen(ctx, session)
	if err != nil {
		return ""
	}
	// Scan the raw screen too: stripping first can let an unterminated
	// escape swallow a credential's first bytes and blind detection.
	tok := s.botToken()
	if config.HasSecret(screen, tok) {
		return ""
	}
	var lines []string
	for _, ln := range strings.Split(config.StripANSI(screen), "\n") {
		if ln = strings.Map(keepPaneRune, strings.TrimSuffix(ln, "\r")); strings.TrimSpace(ln) != "" {
			lines = append(lines, ln)
		}
	}
	if len(lines) == 0 || config.HasSecret(strings.Join(lines, "\n"), tok) {
		return ""
	}
	if len(lines) > maxPaneLines {
		lines = lines[len(lines)-maxPaneLines:]
	}
	for len(lines) > 1 && tg.UTF16Len(strings.Join(lines, "\n")) > maxPaneUnits {
		lines = lines[1:]
	}
	return esc(clamp(strings.Join(lines, "\n"), maxPaneUnits))
}

// keepPaneRune drops the control characters Telegram would 400 on,
// keeping tab.
func keepPaneRune(r rune) rune {
	if r == '\t' || !unicode.IsControl(r) {
		return r
	}
	return -1
}

// checkWords is why words cannot be a nudge, "" when they can.
func (s *Service) checkWords(words string) string {
	if n := utf8.RuneCountInString(words); n > maxWords {
		return s.t("nudge.notice.words_too_long", map[string]any{"count": n, "limit": maxWords})
	}
	if strings.TrimSpace(words) == "" || strings.IndexFunc(words, unicode.IsControl) >= 0 {
		return s.t("nudge.notice.words_controls", nil)
	}
	return ""
}

// HandleReply takes the paired operator's reply to a nudge card as the
// words to nudge with. handled is false with a nil error for a reply to
// anything else; a non-nil error with handled false is a pre-action lookup
// failure that must hold the update rather than fall through; a non-nil
// error with handled true is a post-action notice failure only.
func (s *Service) HandleReply(ctx context.Context, m *tg.Message) (handled bool, err error) {
	if s == nil || m == nil || m.ReplyToMessage == nil || !s.operator(m.From, m.Chat) {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	card := m.ReplyToMessage
	bs, err := s.st.CardButtons(ctx, card.MessageID)
	if err != nil {
		return false, fmt.Errorf("hubs: lookup nudge reply target: %w", err)
	}
	var t *target
	for _, b := range bs {
		if b.ChatID == m.Chat.ID && (b.Verb == verbNudgeSend || b.Verb == verbNudgeCancel) {
			tt := s.targetOf(b)
			t = &tt
			break
		}
	}
	if t == nil {
		return false, nil
	}
	card.Chat = m.Chat
	notice := s.checkWords(m.Text)
	if notice == "" {
		var ok bool
		if notice, ok = s.nudge(ctx, card, *t, m.Text); ok {
			return true, nil
		}
	}
	_, err = s.bot.SendMessage(ctx, tg.SendMessageParams{ChatID: m.Chat.ID, MessageThreadID: m.MessageThreadID, Text: s.notice(notice),
		ReplyParameters: &tg.ReplyParameters{MessageID: m.MessageID, AllowSendingWithoutReply: true}})
	return true, err
}
