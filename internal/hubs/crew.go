package hubs

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"yardr-tg/internal/config"
	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// /crew verbs: subject is the crew member; a pick's guard is its pick id.
const (
	verbCrewList = "crew.list"
	verbCrewOpen = "crew.open"
	verbCrewPick = "crew.pick"
)

// handoffMail asks a running crew member to hand off after PutCrew updates
// its config so the new model takes effect cleanly on restart.
const handoffMail = "Model switched to %s · %s in crew config. Please hand off when ready so the new model takes effect on restart."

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

// crewKindModel returns m's launched or configured kind and model.
func crewKindModel(m *yard.CrewMember) (kind, model string) {
	if m.Launch != nil {
		kind, model = m.Launch.Kind, m.Launch.Model
	}
	if kind == "" {
		kind, _ = m.Config["kind"].(string)
	}
	if kind == "" {
		kind = m.Kind
	}
	if model == "" {
		model, _ = m.Config["model"].(string)
	}
	if model == "" {
		model = m.Model
	}
	return kind, model
}

// launchOf formats m's kind and model; ok is false when neither is set.
func launchOf(m *yard.CrewMember) (string, bool) {
	kind, model := crewKindModel(m)
	switch {
	case kind != "" && model != "":
		return kind + " · " + model, true
	case model != "":
		return model, true
	case kind != "":
		return kind, true
	default:
		return "", false
	}
}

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
	kind, model := crewKindModel(m)
	if kind != "" && model != "" {
		info = append(info, s.t("switch.selector.current", map[string]any{"kind": kind, "model": model}))
	} else if cur, ok := launchOf(m); ok {
		info = append(info, s.t("switch.operation.current", map[string]any{"label": cur}))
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
	v.lines = append(v.lines, "<pre>"+esc(strings.Join(info, "\n"))+"</pre>")
	for _, p := range c.picks {
		label := p.Label
		if kind == p.Kind && model == p.Model {
			label = "✓ " + label
		}
		v.rows = append(v.rows, []button{{text: label, verb: verbCrewPick, subject: c.crew, guard: p.ID}})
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

// tapCrewPick saves the pick's kind, model, args (and optional env_file)
// onto the crew member via stock PutCrew, then mails a running crew member
// to hand off cleanly so the new model takes effect on restart.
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
	sets := map[string]any{
		"kind":  p.Kind,
		"model": p.Model,
		"args":  append([]string{}, p.Args...),
	}
	if p.EnvFile != "" {
		sets["env_file"] = p.EnvFile
	}
	updated, err := s.yard.CrewSet(cctx, c.crew, sets, nil)
	if err != nil {
		return s.switchedErr(ctx, m, c, err)
	}
	notice := s.t("switch.notice.saved_restart", map[string]any{"label": p.Label})
	if updated != nil && updated.Enabled && updated.State == "running" {
		if merr := s.yard.Mail(cctx, c.crew, fmt.Sprintf(handoffMail, p.Kind, p.Model), nil); merr != nil {
			s.log.Warn("hubs: crew handoff mail failed", "crew", c.crew, "err", merr)
		} else {
			notice = s.t("switch.notice.saved_handoff", map[string]any{"label": p.Label})
		}
	}
	return s.redraw(ctx, m, s.selector(ctx, c, ""), notice)
}

// switchedErr redraws crew c's selector after a failed PutCrew write.
func (s *Service) switchedErr(ctx context.Context, m *tg.Message, c switchCrew, err error) (string, bool) {
	var refused *yard.CallError
	var notice string
	switch {
	case errors.Is(err, yard.ErrConflict):
		notice = s.t("switch.notice.out_of_date_config", nil)
	case errors.Is(err, yard.ErrUnavailable), errors.Is(err, yard.ErrReplacing):
		notice = s.t("switch.notice.unavailable", nil)
	case errors.As(err, &refused):
		notice = s.t("switch.operation.refused", nil)
	default:
		// It may have been written: read again, never written again.
		s.log.Warn("hubs: crew switch uncertain", "crew", c.crew, "err", err)
		notice = s.t("switch.notice.unknown_outcome", nil)
	}
	return s.redraw(ctx, m, s.selector(ctx, c, ""), notice)
}
