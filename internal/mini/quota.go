package mini

import (
	"cmp"
	"math"
	"strings"
	"time"

	"yardr-tg/internal/yard"
)

type quotaSummary struct {
	Provider  string     `json:"provider"`
	Label     string     `json:"label"`
	UsedPct   float64    `json:"used_pct"`
	TargetPct *float64   `json:"target_pct,omitempty"`
	ResetsAt  *time.Time `json:"resets_at,omitempty"`
	BurnedBy  []string   `json:"burned_by,omitempty"`
	Exhausted bool       `json:"exhausted,omitempty"`
}

// buildQuota projects yard.Limits into compact provider window rows for the
// Mini App Lines tab. Unknown/error providers and host machine stats are
// skipped; nil or empty limits produce nil so the field omits cleanly.
func buildQuota(limits *yard.Limits) []quotaSummary {
	if limits == nil {
		return nil
	}
	var out []quotaSummary
	appendProvider := func(p yard.ProviderLimits, isSource bool) {
		name := cmp.Or(p.Provider, p.Kind)
		if isSource {
			name = cmp.Or(p.Source, p.Provider, p.Kind)
		}
		name = strings.TrimSpace(name)
		if name == "" || strings.EqualFold(name, "machine") || p.Unknown != "" {
			return
		}
		burned := cleanStrings(p.BurnedBy)
		if p.Limits == nil || len(p.Limits.Windows) == 0 {
			if len(burned) > 0 {
				out = append(out, quotaSummary{
					Provider: name,
					Label:    strings.TrimSpace(p.Window),
					UsedPct:  100,
					ResetsAt: p.ResetsAt,
					BurnedBy: burned,
				})
			}
			return
		}
		start := len(out)
		matchedBurn := false
		for _, w := range p.Limits.Windows {
			if w.UsedPercent == nil || math.IsNaN(*w.UsedPercent) || math.IsInf(*w.UsedPercent, 0) {
				continue
			}
			resets := w.ResetsAt
			if resets == nil {
				resets = p.ResetsAt
			}
			used := clampPct(*w.UsedPercent)
			row := quotaSummary{
				Provider:  name,
				Label:     strings.TrimSpace(w.Label),
				UsedPct:   used,
				TargetPct: clampPctPtr(w.TargetPercent),
				ResetsAt:  resets,
				Exhausted: used >= 100,
			}
			if p.Window != "" && strings.EqualFold(row.Label, strings.TrimSpace(p.Window)) {
				row.Exhausted = true
				if len(burned) > 0 {
					row.BurnedBy = burned
					matchedBurn = true
				}
			}
			out = append(out, row)
		}
		if len(burned) > 0 && !matchedBurn {
			if len(out) == start {
				out = append(out, quotaSummary{
					Provider: name,
					Label:    strings.TrimSpace(p.Window),
					UsedPct:  100,
					ResetsAt: p.ResetsAt,
					BurnedBy: burned,
				})
			} else {
				for i := start; i < len(out); i++ {
					out[i].BurnedBy = burned
				}
			}
		}
	}
	for _, p := range limits.Limits {
		appendProvider(p, false)
	}
	for _, p := range limits.Sources {
		appendProvider(p, true)
	}
	return out
}

func cleanStrings(in []string) []string {
	var out []string
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func clampPct(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return math.Round(v*10) / 10
}

func clampPctPtr(p *float64) *float64 {
	if p == nil || math.IsNaN(*p) || math.IsInf(*p, 0) {
		return nil
	}
	v := clampPct(*p)
	return &v
}
