package hubs

import (
	"cmp"
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"

	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// verbQuota redraws /quota.
const verbQuota = "quota.refresh"

// quotaUnits bounds the windows block, under textUnits with room for the
// heading.
const quotaUnits = 3500

// providerOrder puts the common providers first, as v1 did.
var providerOrder = []string{"claude", "codex", "muse", "antigravity", "grok"}

func providerRank(name string) int {
	if strings.EqualFold(name, "agy") {
		name = "antigravity"
	}
	for i, p := range providerOrder {
		if strings.EqualFold(name, p) {
			return i
		}
	}
	return len(providerOrder)
}

// quotaSettings are [yardr.quota], or its defaults without one.
func (s *Service) quotaSettings() (timeoutSecs int, groups []string, machineLogin, machine bool) {
	if q := s.cfg.Yardr.Quota; q != nil {
		return q.Timeout, q.Groups, q.MachineLogin, q.Machine
	}
	return 30, nil, true, false
}

func (s *Service) quotaView(ctx context.Context) view {
	return view{lines: []string{"<b>" + esc(s.cfg.Yard) + " · /quota</b>", s.quotaBlock(ctx)},
		rows: [][]button{{{text: s.t("yard.button.refresh", nil), verb: verbQuota}}}}
}

func (s *Service) tapQuota(ctx context.Context, m *tg.Message, _ store.CardButton) (string, bool) {
	unchanged, err := s.show(ctx, m, s.quotaView(ctx))
	switch {
	case err != nil:
		s.log.Warn("hubs: /quota redraw", "err", err)
		return s.t("yard.toast.edit_failed", nil), false
	case unchanged:
		return s.t("yard.toast.up_to_date", nil), false
	}
	return s.t("yard.toast.refreshed", nil), false
}

// quotaBlock reads the yard's limits, and each [yardr.quota] group's, at
// once, and draws them as one <pre> block.
func (s *Service) quotaBlock(ctx context.Context) string {
	secs, groups, machineLogin, machine := s.quotaSettings()
	ctx, cancel := timeout(ctx, secs)
	defer cancel()
	type read struct {
		l   *yard.Limits
		err error
	}
	reads := make([]read, len(groups)+1)
	var wg sync.WaitGroup
	for i := range reads {
		wg.Add(1)
		go func() {
			defer wg.Done()
			group := ""
			if i > 0 {
				group = groups[i-1]
			}
			reads[i].l, reads[i].err = s.yard.Limits(ctx, "", group)
		}()
	}
	wg.Wait()
	var lines []string
	if err := reads[0].err; err != nil {
		lines = append(lines, "⚪ "+s.t("quota.unavailable", nil)+": "+s.unavailable(err))
	} else {
		l := reads[0].l
		if machineLogin {
			ps := append([]yard.ProviderLimits(nil), l.Limits...)
			sort.SliceStable(ps, func(i, j int) bool { return providerRank(ps[i].Provider) < providerRank(ps[j].Provider) })
			for _, p := range ps {
				lines = append(lines, s.limitRows(p.Provider, p, false)...)
			}
		}
		for _, p := range l.Sources {
			if p.Source == "machine" && !machine {
				continue
			}
			lines = append(lines, s.limitRows(p.Source, p, p.Source == "machine")...)
		}
		if len(l.Unmapped) > 0 {
			lines = append(lines, s.t("quota.not_asked", map[string]any{"kinds": strings.Join(l.Unmapped, ", ")}))
		}
	}
	for i, g := range groups {
		r := reads[i+1]
		if r.err != nil {
			lines = append(lines, "⚪ "+g+": "+s.t("quota.unavailable", nil)+": "+s.unavailable(r.err))
			continue
		}
		for _, p := range r.l.Limits {
			lines = append(lines, s.limitRows(cmp.Or(p.Provider, p.Kind)+" · "+g, p, false)...)
		}
	}
	if len(lines) == 0 {
		lines = append(lines, s.t("quota.no_sources", nil))
	}
	out := ""
	for i, line := range lines {
		next := out + esc(line) + "\n"
		if tg.UTF16Len(next) > quotaUnits {
			out += "…" + fmt.Sprintf(" (+%d)", len(lines)-i)
			break
		}
		out = next
	}
	return "<pre>" + strings.TrimRight(out, "\n") + "</pre>"
}

// limitRows are one provider's or source's heading and windows.
func (s *Service) limitRows(name string, p yard.ProviderLimits, figureOnly bool) []string {
	switch {
	case p.Unknown != "":
		// The yard's reason may quote a command's stderr: it is not shown.
		return []string{"⚪ " + s.t("quota.unknown_limits", map[string]any{"name": name})}
	case p.Limits == nil || len(p.Limits.Windows) == 0:
		return []string{"⚪ " + name + ": " + s.t("quota.no_windows", nil)}
	}
	head := name
	if p.Limits.Plan != "" {
		head += " (" + p.Limits.Plan + ")"
	}
	if groups, rest := splitWindowGroups(p.Limits.Windows); len(groups) > 0 {
		return s.groupedRows(name, p, figureOnly, head, groups, rest)
	}
	rows := []string{head}
	for _, w := range p.Limits.Windows {
		rows = append(rows, s.windowRow(w, figureOnly))
	}
	return rows
}

// splitWindowGroups clusters windows whose labels carry a "<group> -
// <window>" prefix, preserving first-seen group order; the rest keep their
// original order.
func splitWindowGroups(ws []yard.LimitWindow) (groups []windowGroup, rest []yard.LimitWindow) {
	byGroup := map[string]int{}
	for _, w := range ws {
		g, label, ok := strings.Cut(w.Label, " - ")
		if !ok || strings.TrimSpace(g) == "" || strings.TrimSpace(label) == "" {
			rest = append(rest, w)
			continue
		}
		w.Label = label
		if i, seen := byGroup[g]; seen {
			groups[i].windows = append(groups[i].windows, w)
			continue
		}
		byGroup[g] = len(groups)
		groups = append(groups, windowGroup{name: g, windows: []yard.LimitWindow{w}})
	}
	return groups, rest
}

// windowGroup is one "<group>" prefix's windows, with stripped labels.
type windowGroup struct {
	name    string
	windows []yard.LimitWindow
}

// windowOrder puts the 5h window before Weekly; anything else follows in
// its original order.
func windowOrder(label string) int {
	switch label {
	case "5h":
		return 0
	case "Weekly":
		return 1
	}
	return 2
}

// compactGroup shortens a window group for a sub-section heading:
// "Gemini Models" to "Gemini", "Claude and GPT models" to "Claude & GPT".
func compactGroup(g string) string {
	g = strings.TrimSuffix(g, " Models")
	g = strings.TrimSuffix(g, " models")
	return strings.ReplaceAll(g, " and ", " & ")
}

// groupedRows renders each window group under its own sub-section heading,
// with the plan on the first heading drawn.
func (s *Service) groupedRows(name string, p yard.ProviderLimits, figureOnly bool, head string, groups []windowGroup, rest []yard.LimitWindow) []string {
	base := cmp.Or(p.Limits.Provider, name)
	if strings.Contains(name, " · ") { // a group read already names provider and group
		base = name
	}
	var rows []string
	if len(rest) > 0 {
		rows = append(rows, base+strings.TrimPrefix(head, name))
		for _, w := range rest {
			rows = append(rows, s.windowRow(w, figureOnly))
		}
	}
	for _, g := range groups {
		sort.SliceStable(g.windows, func(i, j int) bool { return windowOrder(g.windows[i].Label) < windowOrder(g.windows[j].Label) })
		h := base + " · " + compactGroup(g.name)
		if len(rows) == 0 && p.Limits.Plan != "" {
			h += " (" + p.Limits.Plan + ")"
		}
		rows = append(rows, h)
		for _, w := range g.windows {
			rows = append(rows, s.windowRow(w, figureOnly))
		}
	}
	return rows
}

// windowRow is "🟢 5h        24%  Thu 14:30  2h10m".
func (s *Service) windowRow(w yard.LimitWindow, figureOnly bool) string {
	dot, pct := "⚪", "  ?%"
	if u := w.UsedPercent; u != nil {
		pct = fmt.Sprintf("%3.0f%%", *u)
		switch {
		case *u >= 90:
			dot = "🔴"
		case *u >= 70 || (w.TargetPercent != nil && *u > *w.TargetPercent):
			dot = "🟡"
		default:
			dot = "🟢"
		}
	}
	label := clamp(w.Label, 10)
	label += strings.Repeat(" ", max(0, 10-len([]rune(label))))
	row := dot + " " + label + " " + pct
	switch {
	case figureOnly:
	case w.ResetsAt != nil:
		row += "  " + s.stamp(*w.ResetsAt) + "  " + span(w.ResetsAt.Sub(s.now()))
	case w.UsedPercent == nil:
		row += "  " + s.t("quota.no_window", nil)
	default:
		row += "  " + s.t("quota.no_reset", nil)
	}
	return row
}
