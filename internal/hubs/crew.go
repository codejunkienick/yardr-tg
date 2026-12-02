package hubs

import (
	"context"
	"errors"
	"strings"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// /crew verbs: subject is the crew member; a pick's guard is its pick id,
// a Force's the operation id and generation, space-separated.
const (
	verbCrewList  = "crew.list"
	verbCrewOpen  = "crew.open"
	verbCrewPick  = "crew.pick"
	verbCrewForce = "crew.force"
)

// switchCrew is one switchable crew of the settings.
type switchCrew struct {
	crew, label string
	timeout     int
	picks       []config.SwitchPick
}

// crews are the switchable crews: [yardr.switch_model]'s first, labelled
// by its name, then each [[yardr.switch_crews]].
func (s *Service) crews() []switchCrew {
	var out []switchCrew
	if sm := s.cfg.Yardr.SwitchModel; sm != nil {
		out = append(out, switchCrew{sm.Crew, sm.Crew, sm.Timeout, sm.Picks})
	}
	for _, sc := range s.cfg.Yardr.SwitchCrews {
		out = append(out, switchCrew{sc.Crew, sc.Label, sc.Timeout, sc.Picks})
	}
	return out
}

func (s *Service) crewNamed(name string) (switchCrew, bool) {
	for _, c := range s.crews() {
		if c.crew == name {
			return c, true
		}
	}
	return switchCrew{}, false
}

func (c switchCrew) pick(id string) (config.SwitchPick, bool) {
	for _, p := range c.picks {
		if p.ID == id {
			return p, true
		}
	}
	return config.SwitchPick{}, false
}

// launchOf is what m runs, as kind · model; ok is false when the yard has
// not recorded it.
func launchOf(m *yard.CrewMember) (string, bool) {
	if m.Launch == nil || (m.Launch.Kind == "" && m.Launch.Model == "") {
		return "", false
	}
	return m.Launch.Kind + " · " + m.Launch.Model, true
}

func pending(m *yard.CrewMember) bool { return m.Switch != nil && m.Switch.Unresolved }

// crewOpen is /crew: the list, or the named crew's selector.
func (s *Service) crewOpen(ctx context.Context, name string) view {
	if name == "" {
		return s.crewList(ctx)
	}
	c, ok := s.crewNamed(name)
	if !ok {
		var names []string
		for _, c := range s.crews() {
			names = append(names, c.crew)
		}
		return view{lines: []string{esc(s.notice(s.t("crew.notice.unknown_crew", map[string]any{"crew": name, "names": strings.Join(names, ", ")})))}}
	}
	return s.selector(ctx, c, "")
}

// crewList draws one line per switchable crew from a live read of each.
func (s *Service) crewList(ctx context.Context) view {
	var v view
	var lines []string
	for _, c := range s.crews() {
		cctx, cancel := timeout(ctx, c.timeout)
		m, err := s.yard.GetCrew(cctx, c.crew)
		cancel()
		if err != nil {
			lines = append(lines, s.t("crew.picker.unavailable", map[string]any{"label": c.label}))
		} else {
			current, ok := launchOf(m)
			if !ok {
				current = s.t("crew.picker.launch_unavailable", nil)
			}
			line := s.t("crew.picker.line", map[string]any{"label": c.label, "current": current})
			if m.ContextPct > 0 {
				line += s.t("crew.picker.ctx", map[string]any{"pct": m.ContextPct})
			}
			if pending(m) {
				line += s.t("crew.picker.pending", nil)
			}
			lines = append(lines, line)
		}
		v.rows = append(v.rows, []button{{text: c.label, verb: verbCrewOpen, subject: c.crew}})
	}
	v.lines = []string{bold(s.t("yard.active.crew_heading", nil)), "<pre>" + esc(strings.Join(lines, "\n")) + "</pre>"}
	v.rows = append(v.rows, []button{{text: s.t("yard.button.refresh", nil), verb: verbCrewList}})
	return v
}

// selector draws crew c as it now runs, with its picks; note heads it.
func (s *Service) selector(ctx context.Context, c switchCrew, note string) view {
	v := view{lines: []string{bold(c.label)}}
	if note != "" {
		v.lines = append(v.lines, esc(note))
	}
	back := []button{{text: s.t("switch.button.back", nil), verb: verbCrewList},
		{text: s.t("yard.button.refresh", nil), verb: verbCrewOpen, subject: c.crew}}
	cctx, cancel := timeout(ctx, c.timeout)
	defer cancel()
	m, err := s.yard.GetCrew(cctx, c.crew)
	if err != nil {
		v.lines = append(v.lines, esc(s.t("crew.picker.unavailable", map[string]any{"label": c.label})))
		v.rows = [][]button{back}
		return v
	}
	var info []string
	if _, ok := launchOf(m); ok {
		info = append(info, s.t("switch.selector.current", map[string]any{"kind": m.Launch.Kind, "model": m.Launch.Model}))
	} else {
		info = append(info, s.t("switch.selector.current_unavailable", nil))
	}
	_, word := crewWord(*m)
	info = append(info, s.t("switch.selector.session", map[string]any{"status": word}))
	switch {
	case m.ContextPct > 0 && m.ContextWindow > 0 && m.ContextAt != nil:
		info = append(info, s.t("switch.selector.context_window", map[string]any{"pct": m.ContextPct, "window": m.ContextWindow, "at": s.stamp(*m.ContextAt)}))
	case m.ContextPct > 0 && m.ContextAt != nil:
		info = append(info, s.t("switch.selector.context", map[string]any{"pct": m.ContextPct, "at": s.stamp(*m.ContextAt)}))
	default:
		info = append(info, s.t("switch.selector.context_unavailable", nil))
	}
	if op := m.Switch; op != nil {
		info = append(info, "", s.t("switch.operation.status", map[string]any{"state": op.State}),
			s.t("switch.operation.target_launch", map[string]any{"kind": op.Target.Kind, "model": op.Target.Model}))
		if k := "switch.operation." + op.State; s.cat.Has(k) {
			info = append(info, s.t(k, nil))
		}
		if op.Deadline != nil && op.Unresolved {
			info = append(info, s.t("switch.operation.waited", map[string]any{
				"elapsed":  int(s.now().Sub(op.Deadline.Add(-yard.CrewSwitchWait*time.Second)) / time.Second),
				"deadline": s.stamp(*op.Deadline)}))
		}
	}
	v.lines = append(v.lines, "<pre>"+esc(strings.Join(info, "\n"))+"</pre>")
	for _, p := range c.picks {
		label := p.Label
		if m.Launch != nil && m.Launch.Kind == p.Kind && m.Launch.Model == p.Model {
			label = "✓ " + label
		}
		v.rows = append(v.rows, []button{{text: label, verb: verbCrewPick, subject: c.crew, guard: p.ID}})
	}
	if op := m.Switch; op != nil && op.Unresolved && op.Mode == "handoff" {
		v.rows = append(v.rows, []button{{text: s.t("switch.button.force_apply", nil), verb: verbCrewForce,
			subject: c.crew, guard: op.ID + " " + op.Generation}})
	}
	v.rows = append(v.rows, back)
	return v
}

func (s *Service) tapCrewList(ctx context.Context, m *tg.Message, _ store.CardButton) (string, bool) {
	return s.redraw(ctx, m, s.crewList(ctx), "")
}

func (s *Service) tapCrewOpen(ctx context.Context, m *tg.Message, b store.CardButton) (string, bool) {
	c, ok := s.crewNamed(b.CardID)
	if !ok {
		return s.redraw(ctx, m, s.crewList(ctx), s.t("crew.notice.out_of_date", nil))
	}
	return s.redraw(ctx, m, s.selector(ctx, c, ""), "")
}

// tapCrewPick admits a switch of the crew to the pick tapped, at the
// revision and session generation read now: the pick is checked against
// the settings and the crew's live state, nothing else the card showed.
func (s *Service) tapCrewPick(ctx context.Context, m *tg.Message, b store.CardButton) (string, bool) {
	c, ok := s.crewNamed(b.CardID)
	if !ok {
		return s.redraw(ctx, m, s.crewList(ctx), s.t("crew.notice.out_of_date", nil))
	}
	p, ok := c.pick(b.Guard)
	if !ok {
		return s.redraw(ctx, m, s.selector(ctx, c, ""), s.t("switch.notice.out_of_date_changed", nil))
	}
	cctx, cancel := timeout(ctx, c.timeout)
	defer cancel()
	if v, err := s.yard.CrewSwitchCapabilities(cctx); err != nil || v < 1 {
		return s.t("switch.notice.model_unavailable", nil), true
	}
	live, err := s.yard.GetCrew(cctx, c.crew)
	if err != nil {
		return s.t("switch.notice.unavailable", nil), false
	}
	if op := live.Switch; op != nil && op.Unresolved {
		notice := "switch.notice.pending_different"
		if op.Target.Kind == p.Kind && op.Target.Model == p.Model {
			notice = "switch.notice.already_recorded"
		}
		return s.redraw(ctx, m, s.selector(ctx, c, ""), s.t(notice, nil))
	}
	target := yard.CrewSwitchTarget{Kind: p.Kind, Model: p.Model, Args: append([]string{}, p.Args...)}
	if p.EnvFile != "" {
		target.EnvFile = &p.EnvFile
	}
	// The request id is the button's: a second tap replays the receipt.
	res, err := s.yard.RequestCrewSwitch(cctx, yard.CrewSwitchRequest{RequestID: "tg-switch-" + b.Token, Crew: c.crew,
		Revision: live.Revision, SessionGeneration: live.Generation, Target: target, WaitSeconds: yard.CrewSwitchWait})
	return s.switched(ctx, m, c, res, err, "switch.notice.switch_requested", "switch.notice.out_of_date_config")
}

func (s *Service) tapCrewForce(ctx context.Context, m *tg.Message, b store.CardButton) (string, bool) {
	c, ok := s.crewNamed(b.CardID)
	op, gen, _ := strings.Cut(b.Guard, " ")
	if !ok || op == "" || gen == "" {
		return s.t("switch.notice.force_out_of_date", nil), false
	}
	cctx, cancel := timeout(ctx, c.timeout)
	defer cancel()
	res, err := s.yard.ForceCrewSwitch(cctx, "tg-force-"+b.Token, op, gen)
	return s.switched(ctx, m, c, res, err, "switch.notice.force_apply_requested", "switch.notice.force_out_of_date")
}

// switched redraws crew c's selector after a switch write, with its notice.
func (s *Service) switched(ctx context.Context, m *tg.Message, c switchCrew, res *yard.CrewSwitchReceipt, err error, done, stale string) (string, bool) {
	var refused *yard.CallError
	notice := s.t(done, nil)
	switch {
	case err == nil && res.Existing:
		notice = s.t("switch.notice.already_recorded", nil)
	case err == nil:
	case errors.Is(err, yard.ErrConflict):
		notice = s.t(stale, nil)
	case errors.Is(err, yard.ErrUnavailable), errors.Is(err, yard.ErrReplacing):
		notice = s.t("switch.notice.unavailable", nil)
	case errors.As(err, &refused):
		notice = s.t("switch.operation.refused", nil)
	default:
		// It may have been admitted: read again, never asked again.
		s.log.Warn("hubs: crew switch uncertain", "crew", c.crew, "err", err)
		notice = s.t("switch.notice.unknown_outcome", nil)
	}
	return s.redraw(ctx, m, s.selector(ctx, c, ""), notice)
}
