package hubs

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// /yard verbs.
const (
	verbYardTab     = "yard.tab"     // choice: the tab
	verbYardBead    = "yard.bead"    // subject: the bead; choice: the tab to go back to
	verbYardAct     = "yard.act"     // subject, guard: the bead and its revision; choice: the op
	verbYardConfirm = "yard.confirm" // as yard.act for a cancel; choice: its deadline (unix s)
	verbYardNudge   = "yard.nudge"   // subject: the bead; guard: its live session
)

// The tabs, in their row's order.
const (
	tabActive = iota
	tabWaiting
	tabQuota
	tabLanded
)

var tabNames = [...]string{"active", "waiting", "quota", "landed"}

// tabFor is the tab /yard <word> names; Active for none.
func tabFor(word string) int {
	for i, n := range tabNames {
		if strings.EqualFold(strings.TrimSpace(word), n) {
			return i
		}
	}
	return tabActive
}

// Bead ops.
const (
	opHold = iota + 1
	opUnhold
	opRelease
	opCancel
)

// Listing bounds: rows per list, bead buttons per tab, landed reach.
const (
	maxRows           = 12
	maxBeadKeys       = 6
	sessionTitleUnits = 44
	landedWithin      = 24 * time.Hour
	cancelFor         = 60 * time.Second
)

// refreshGuard marks a tab's Refresh button, which says it refreshed.
const refreshGuard = "refresh"

// cancelReason and releaseReason are what /yard writes on the bead.
const (
	cancelReason  = "Cancelled from Telegram /yard"
	releaseReason = "Released from Telegram /yard"
)

func (s *Service) header(what string) string {
	return "<b>" + esc(s.cfg.Yard) + " · /yard · </b>" + what
}

// yardTab draws a tab of the hub from live reads; a section that fails says
// so on its own.
func (s *Service) yardTab(ctx context.Context, tab int) view {
	v := view{lines: []string{s.header(bold(s.t("yard.tab."+tabNames[tab], nil)))}}
	var beads []string
	switch tab {
	case tabActive:
		beads = s.activeTab(ctx, &v)
	case tabWaiting:
		beads = s.waitingTab(ctx, &v)
	case tabQuota:
		v.lines = append(v.lines, "", bold(s.t("yard.quota.windows_heading", nil)), s.quotaBlock(ctx))
	case tabLanded:
		s.landedTab(ctx, &v)
	}
	var tabs []button
	for i, n := range tabNames {
		label := s.t("yard.tab."+n, nil)
		if i == tab {
			label = "• " + label
		}
		tabs = append(tabs, button{text: label, verb: verbYardTab, choice: i})
	}
	v.rows = append(v.rows, tabs, []button{{text: s.t("yard.button.refresh", nil), verb: verbYardTab, guard: refreshGuard, choice: tab}})
	for i := 0; i < len(beads) && i < maxBeadKeys; i += 2 {
		var row []button
		for _, id := range beads[i:min(i+2, len(beads), maxBeadKeys)] {
			row = append(row, button{text: clamp(id, 24), verb: verbYardBead, subject: id, choice: tab})
		}
		v.rows = append(v.rows, row)
	}
	return v
}

// section is a heading and up to maxRows of rows, or empty when none.
func (s *Service) section(v *view, heading string, rows []string, empty string) {
	v.lines = append(v.lines, "", bold(heading))
	if len(rows) == 0 {
		v.lines = append(v.lines, esc(empty))
	}
	for i, r := range rows {
		if i == maxRows {
			v.lines = append(v.lines, esc(s.t("yard.more", map[string]any{"count": len(rows) - maxRows})))
			break
		}
		v.lines = append(v.lines, r)
	}
}

func (s *Service) failed(v *view, heading string, err error) {
	v.lines = append(v.lines, "", bold(heading), esc(s.t("yard.notice.section_unavailable",
		map[string]any{"reason": s.unavailable(err)})))
}

// crewWord is how a crew member's session stands, and its dot.
func crewWord(m yard.CrewMember) (dot, word string) {
	switch {
	case m.LoginScreen:
		return "🔴", "login"
	case m.State != "running":
		return "⚪", "stopped"
	case m.Status == "working":
		return "🟢", "working"
	case m.Status == "blocked":
		return "🔴", "blocked"
	case m.Status == "":
		return "⚪", "unknown"
	}
	return "⚪", m.Status
}

func (s *Service) sessionNotice(handle yard.SessionHandle, login, led bool) string {
	switch {
	case handle.NudgeStalled():
		return s.t("yard.active.stalled", nil)
	case led:
		return s.t("yard.active.login_led", nil)
	case login:
		return s.t("nudge.status.login", nil)
	}
	return ""
}

func (s *Service) activeTab(ctx context.Context, v *view) []string {
	sessions, serr := s.yard.ListSessions(ctx, yard.SessionFilter{Running: true})
	crew, cerr := s.yard.Crew(ctx)
	working, idle, blocked := 0, 0, 0
	var crewRows []string
	sort.Slice(crew, func(i, j int) bool { return crew[i].Name < crew[j].Name })
	for _, m := range crew {
		if !m.Enabled {
			continue
		}
		dot, word := crewWord(m)
		if notice := s.sessionNotice(m.Handle, m.LoginScreen, m.LoginLed); m.State == "running" && notice != "" {
			dot, word = "🔴", notice
		} else if word != "working" && word != "blocked" && word != "login" && word != "idle" && word != "unknown" {
			word = s.t("yard.status.stopped", nil)
		} else if k := "nudge.status." + word; s.cat.Has(k) {
			word = s.t(k, nil)
		}
		switch dot {
		case "🟢":
			working++
		case "🔴":
			blocked++
		default:
			idle++
		}
		crewRows = append(crewRows, dot+" "+code(m.Name)+" · "+esc(word))
	}
	if serr == nil && cerr == nil {
		v.lines = append(v.lines, esc(s.t("yard.active.summary", map[string]any{"sessions": len(sessions),
			"working": working, "idle": idle, "blocked": blocked})))
	}
	if pool := yard.Compute(ctx); pool != nil {
		v.lines = append(v.lines, esc(s.t("yard.active.compute", map[string]any{"held": pool.Held, "waiting": pool.Waiting})))
	}
	if depots, err := s.yard.Depots(ctx); err == nil && len(depots) > 0 {
		names := make([]string, 0, len(depots))
		for _, d := range depots {
			names = append(names, d.Name)
		}
		sort.Strings(names)
		v.lines = append(v.lines, esc(s.t("yard.depots", map[string]any{"names": strings.Join(names, " · ")})))
	}
	var beads []string
	if serr != nil {
		s.failed(v, s.t("yard.active.sessions_heading", nil), serr)
	} else {
		sort.SliceStable(sessions, func(i, j int) bool { return sessions[i].StartedAt.Before(sessions[j].StartedAt) })
		var rows []string
		titles := make(map[string]string)
		for i, ss := range sessions {
			row := "• " + code(ss.Bead)
			if i < maxRows && ss.Bead != "" {
				if _, seen := titles[ss.Bead]; !seen {
					title := ""
					if b, err := s.yard.GetBead(ctx, ss.Bead); err == nil {
						title = clamp(strings.Join(strings.Fields(b.Title), " "), sessionTitleUnits)
					}
					titles[ss.Bead] = title
				}
				if title := titles[ss.Bead]; title != "" {
					row += " " + esc(title)
				}
			}
			row += " · " + esc(ss.Stage)
			if ss.Model != "" {
				row += " · " + esc(ss.Model)
			}
			if status := s.sessionNotice(ss.Handle, ss.LoginScreen, ss.LoginLed); status != "" {
				row += " · 🔴 " + esc(status)
			}
			rows = append(rows, row+" · "+esc(span(s.now().Sub(ss.StartedAt))))
			if ss.Bead != "" && !slices.Contains(beads, ss.Bead) {
				beads = append(beads, ss.Bead)
			}
		}
		s.section(v, s.t("yard.active.sessions_heading", nil), rows, s.t("yard.active.no_sessions", nil))
	}
	if cerr != nil {
		s.failed(v, s.t("yard.active.crew_heading", nil), cerr)
	} else {
		s.section(v, s.t("yard.active.crew_heading", nil), crewRows, s.t("yard.active.no_crew", nil))
	}
	return beads
}

func (s *Service) waitingTab(ctx context.Context, v *view) []string {
	if open, err := s.yard.Cards(ctx, yard.CardsQuery{User: s.yard.Actor(), State: yard.CardOpen}); err != nil {
		s.failed(v, s.t("yard.waiting.asks_heading", nil), err)
	} else {
		line := s.t("yard.waiting.no_asks", nil)
		if len(open) > 0 {
			line = s.t("yard.waiting.asks_count", map[string]any{"count": len(open)})
		}
		v.lines = append(v.lines, "", bold(s.t("yard.waiting.asks_heading", nil)), esc(line))
	}
	all, err := s.yard.ListBeads(ctx, yard.BeadFilter{})
	if err != nil {
		s.failed(v, s.t("yard.waiting.beads_heading", nil), err)
		return nil
	}
	var waiting []yard.Bead
	for _, b := range all {
		if b.Status != "closed" && (b.Hold || b.Stage == "decide") {
			waiting = append(waiting, b)
		}
	}
	since := func(b yard.Bead) time.Time {
		if b.UpdatedAt.IsZero() {
			return b.CreatedAt
		}
		return b.UpdatedAt
	}
	sort.SliceStable(waiting, func(i, j int) bool { return since(waiting[i]).Before(since(waiting[j])) })
	var rows, beads []string
	for _, b := range waiting {
		badge := b.Stage
		if b.Hold {
			badge = s.t("yard.waiting.reason_held", nil)
		}
		rows = append(rows, "• "+code(b.ID)+" ["+esc(badge)+"] "+esc(clamp(b.Title, 56))+" ("+esc(span(s.now().Sub(since(b))))+")")
		beads = append(beads, b.ID)
	}
	s.section(v, s.t("yard.waiting.beads_heading", nil), rows, s.t("yard.waiting.no_beads", nil))
	return beads
}

func (s *Service) landedTab(ctx context.Context, v *view) {
	heading := s.t("yard.tab.landed", nil)
	events, err := s.yard.EventsOfKind(ctx, "closed", 50)
	if err != nil {
		s.failed(v, heading, err)
		return
	}
	var rows []string
	seen := map[string]bool{}
	for _, e := range events {
		if e.Bead == "" || seen[e.Bead] || s.now().Sub(e.At) > landedWithin || len(rows) == maxRows {
			continue
		}
		seen[e.Bead] = true
		b, err := s.yard.GetBead(ctx, e.Bead)
		if err != nil || b.Status != "closed" {
			continue
		}
		at := e.At
		if b.ClosedAt != nil {
			at = *b.ClosedAt
		}
		id := b.ID
		if b.Depot != nil && *b.Depot != "" {
			id = *b.Depot + "/" + id
		}
		rows = append(rows, "• "+code(id)+" "+esc(clamp(b.Title, 56))+" ("+esc(s.stamp(at))+")")
	}
	s.section(v, heading, rows, s.t("yard.landed.empty", nil))
}

// ---- the bead inspector ----------------------------------------------------

// beadView draws bead id with its controls, from live reads.
func (s *Service) beadView(ctx context.Context, id string, tab int) (view, error) {
	b, err := s.yard.GetBead(ctx, id)
	if err != nil {
		return view{}, err
	}
	live, _ := s.yard.ListSessions(ctx, yard.SessionFilter{Bead: id, Running: true})
	v := view{lines: []string{s.header(code(b.ID))}}
	status := s.t("yard.bead.status_open", nil)
	if b.Status == "closed" {
		status = s.t("yard.bead.status_closed", nil)
	}
	head := []string{}
	if b.Depot != nil && *b.Depot != "" {
		head = append(head, *b.Depot)
	}
	head = append(head, b.Stage, status)
	if b.Hold {
		head = append(head, s.t("yard.bead.badge_held", nil))
	}
	v.lines = append(v.lines, esc(strings.Join(head, " · ")), bold(clamp(b.Title, 120)))
	session := ""
	if len(live) > 0 {
		ss := live[0]
		info := nonEmpty(ss.Model, ss.Group, ss.Runner, s.sessionNotice(ss.Handle, ss.LoginScreen, ss.LoginLed))
		v.lines = append(v.lines, esc(s.t("yard.bead.session_label", map[string]any{"value": strings.Join(info, " · ")})))
		session = ss.ID
	} else if b.Group != nil && *b.Group != "" {
		v.lines = append(v.lines, esc(s.t("yard.bead.group_label", map[string]any{"value": *b.Group})))
	}
	if b.Status != "closed" {
		for _, r := range slices.Backward(s.yard.BeadRoutes(ctx, id)) {
			if r.Stage == b.Stage && r.Session == session {
				if r.RouteName != "" {
					v.lines = append(v.lines, esc(s.t("yard.bead.route", map[string]any{"name": r.RouteName})))
				}
				break
			}
		}
	}
	if b.CloseReason != nil && *b.CloseReason != "" {
		v.lines = append(v.lines, esc(s.t("yard.bead.closed_reason", map[string]any{"reason": clamp(*b.CloseReason, 200)})))
	}
	if bv, err := s.yard.Bead(ctx, id); err == nil && len(bv.Notes) > 0 {
		n := bv.Notes[0]
		for _, x := range bv.Notes {
			if x.Seq > n.Seq {
				n = x
			}
		}
		v.lines = append(v.lines, "", bold(s.t("yard.bead.note_heading_author", map[string]any{"author": n.Author})),
			"<blockquote expandable>"+esc(clamp(strings.TrimSpace(n.Text), 600))+"</blockquote>")
	} else if err == nil {
		v.lines = append(v.lines, "", esc(s.t("yard.bead.no_notes", nil)))
	}
	if b.Status != "closed" {
		var ops []button
		act := func(key string, op int) {
			ops = append(ops, button{text: s.t(key, nil), verb: verbYardAct, subject: b.ID, guard: b.Revision, choice: op})
		}
		if b.Hold {
			act("yard.bead.button.unhold", opUnhold)
		} else {
			act("yard.bead.button.hold", opHold)
		}
		if session != "" || b.Session != nil || b.Group != nil {
			act("yard.bead.button.release", opRelease)
		}
		if session != "" && s.Serves("nudge") {
			ops = append(ops, button{text: s.t("yard.bead.button.nudge", nil), verb: verbYardNudge, subject: b.ID, guard: session})
		}
		act("yard.bead.button.cancel", opCancel)
		for i := 0; i < len(ops); i += 2 {
			v.rows = append(v.rows, ops[i:min(i+2, len(ops))])
		}
	}
	v.rows = append(v.rows, []button{{text: s.t("yard.bead.button.back", nil), verb: verbYardTab, choice: tab},
		{text: s.t("yard.button.refresh", nil), verb: verbYardBead, subject: b.ID, choice: tab}})
	return v, nil
}

func nonEmpty(xs ...string) []string {
	var out []string
	for _, x := range xs {
		if x != "" {
			out = append(out, x)
		}
	}
	return out
}

// ---- taps ------------------------------------------------------------------

func (s *Service) tapYardTab(ctx context.Context, m *tg.Message, b store.CardButton) (string, bool) {
	tab := min(max(b.Choice, 0), len(tabNames)-1)
	unchanged, err := s.show(ctx, m, s.yardTab(ctx, tab))
	switch {
	case err != nil:
		s.log.Warn("hubs: /yard redraw", "err", err)
		return s.t("yard.toast.edit_failed", nil), false
	case unchanged:
		return s.t("yard.toast.up_to_date", nil), false
	case b.Guard == refreshGuard:
		return s.t("yard.toast.refreshed", nil), false
	}
	return "", false
}

// inspect redraws the bead inspector on m with toast; a bead the yard has
// not falls back to its tab.
func (s *Service) inspect(ctx context.Context, m *tg.Message, id string, tab int, toast string) (string, bool) {
	v, err := s.beadView(ctx, id, tab)
	switch {
	case errors.Is(err, yard.ErrNotFound):
		s.redraw(ctx, m, s.yardTab(ctx, tab), "")
		return s.t("yard.bead.toast.not_found", nil), true
	case err != nil:
		return s.t("yard.notice.section_unavailable", map[string]any{"reason": s.unavailable(err)}), false
	}
	return s.redraw(ctx, m, v, toast)
}

func (s *Service) tapYardBead(ctx context.Context, m *tg.Message, b store.CardButton) (string, bool) {
	return s.inspect(ctx, m, b.CardID, b.Choice, "")
}

// backTab is the tab an inspector's Back button goes to.
func (s *Service) backTab(ctx context.Context, m *tg.Message) int {
	bs, err := s.st.CardButtons(ctx, m.MessageID)
	if err == nil {
		for _, b := range bs {
			if b.Verb == verbYardTab || b.Verb == verbYardBead {
				return b.Choice
			}
		}
	}
	return tabActive
}

func (s *Service) tapYardAct(ctx context.Context, m *tg.Message, b store.CardButton) (string, bool) {
	tab := s.backTab(ctx, m)
	if b.Choice == opCancel {
		// The confirm step is drawn only over the bead as it was shown.
		cur, err := s.yard.GetBead(ctx, b.CardID)
		if err != nil || cur.Revision != b.Guard {
			return s.inspect(ctx, m, b.CardID, tab, s.t("yard.bead.toast.stale", nil))
		}
		deadline := s.now().Add(cancelFor).Unix()
		v := view{lines: []string{s.header(code(b.CardID)), esc(s.t("yard.bead.cancel_prompt", map[string]any{"bead": b.CardID}))},
			rows: [][]button{{{text: s.t("yard.bead.button.confirm_cancel", nil), verb: verbYardConfirm, subject: b.CardID,
				guard: b.Guard, choice: int(deadline)}, {text: s.t("yard.bead.button.back", nil), verb: verbYardBead,
				subject: b.CardID, choice: tab}}}}
		return s.redraw(ctx, m, v, "")
	}
	return s.beadWrite(ctx, m, b.CardID, b.Guard, b.Choice, tab)
}

func (s *Service) tapYardConfirm(ctx context.Context, m *tg.Message, b store.CardButton) (string, bool) {
	tab := s.backTab(ctx, m)
	if s.now().Unix() >= int64(b.Choice) {
		return s.inspect(ctx, m, b.CardID, tab, s.t("yard.bead.toast.confirm_expired", nil))
	}
	return s.beadWrite(ctx, m, b.CardID, b.Guard, opCancel, tab)
}

// beadWrite makes one op on bead id at the revision shown, and redraws the
// inspector from the yard as it then stands.
func (s *Service) beadWrite(ctx context.Context, m *tg.Message, id, revision string, op, tab int) (string, bool) {
	var err error
	var done string
	switch op {
	case opHold:
		_, err = s.yard.HoldBead(ctx, id, revision)
		done = "yard.bead.toast.held"
	case opUnhold:
		_, err = s.yard.UnholdBead(ctx, id, revision)
		done = "yard.bead.toast.unheld"
	case opRelease:
		_, err = s.yard.ReleaseBead(ctx, id, revision, releaseReason)
		done = "yard.bead.toast.released"
	case opCancel:
		_, err = s.yard.CancelBead(ctx, id, revision, cancelReason)
		done = "yard.bead.toast.cancelled"
	default:
		return s.t("yard.bead.toast.invalid", nil), false
	}
	var refused *yard.CallError
	toast := s.t(done, nil)
	switch {
	case err == nil:
	case errors.Is(err, yard.ErrConflict):
		toast = s.t("yard.bead.toast.stale", nil)
	case errors.Is(err, yard.ErrNotFound):
		return s.inspect(ctx, m, id, tab, "")
	case errors.As(err, &refused):
		toast = s.t("yard.bead.toast.action_failed", map[string]any{"reason": refused.Code})
	default:
		// It may have run: the bead is read again, the write never made again.
		s.log.Warn("hubs: bead write uncertain", "op", op, "err", err)
		toast = s.t("yard.bead.toast.action_failed", map[string]any{"reason": s.unavailable(err)})
	}
	return s.inspect(ctx, m, id, tab, toast)
}

func (s *Service) tapYardNudge(ctx context.Context, m *tg.Message, b store.CardButton) (string, bool) {
	tab := s.backTab(ctx, m)
	t := target{id: b.Guard, bead: b.CardID, session: true, title: s.t("nudge.title.session", map[string]any{"target": b.Guard})}
	if bead, err := s.liveSessionBead(ctx, t); err != nil || bead != b.CardID {
		return s.inspect(ctx, m, b.CardID, tab, s.t("yard.bead.toast.stale", nil))
	}
	v := s.nudgeChoice(t, "")
	if err := s.send(ctx, m.Chat.ID, m.MessageThreadID, m.MessageID, v); err != nil {
		s.log.Warn("hubs: nudge card not sent", "err", err)
		return s.t("yard.toast.edit_failed", nil), false
	}
	return s.t("yard.bead.toast.nudge_opened", nil), false
}
