package mini

import (
	"slices"
	"testing"
	"time"

	"yardr-tg/internal/yard"
)

func TestMiniQuota(t *testing.T) {
	now := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	r1, r2 := now.Add(2*time.Hour), now.Add(5*time.Hour)
	f := func(v float64) *float64 { return &v }
	cases := []struct {
		name string
		in   *yard.Limits
		want []quotaSummary
	}{
		{"nil", nil, nil},
		{"normal_and_filtered", &yard.Limits{
			Limits: []yard.ProviderLimits{
				{Provider: "claude", Limits: &yard.LimitsReport{Windows: []yard.LimitWindow{
					{Label: "5h", UsedPercent: f(42.36), TargetPercent: f(60), ResetsAt: &r1},
					{Label: "empty"},
				}}},
				{Provider: "broken", Unknown: "stderr secret", Limits: &yard.LimitsReport{Windows: []yard.LimitWindow{{Label: "5h", UsedPercent: f(10)}}}},
			},
			Sources: []yard.ProviderLimits{
				{Source: "machine", Limits: &yard.LimitsReport{Windows: []yard.LimitWindow{{Label: "cpu", UsedPercent: f(50)}}}},
				{Source: "codex", ResetsAt: &r2, Limits: &yard.LimitsReport{Windows: []yard.LimitWindow{{Label: "daily", UsedPercent: f(115)}}}},
			},
		}, []quotaSummary{
			{Provider: "claude", Label: "5h", UsedPct: f(42.4), TargetPct: f(60), ResetsAt: &r1},
			{Provider: "codex", Label: "daily", UsedPct: f(100), ResetsAt: &r2, Exhausted: true},
		}},
		{"burned_by", &yard.Limits{Limits: []yard.ProviderLimits{
			{Provider: "claude", Window: "5h", ResetsAt: &r1, BurnedBy: []string{"builders", " "}, Limits: &yard.LimitsReport{Windows: []yard.LimitWindow{
				{Label: "5h", UsedPercent: f(98)},
				{Label: "7d", UsedPercent: f(30)},
			}}},
			{Provider: "grok", Window: "daily", ResetsAt: &r2, BurnedBy: []string{"reviewers"}},
		}}, []quotaSummary{
			{Provider: "claude", Label: "5h", UsedPct: f(98), ResetsAt: &r1, BurnedBy: []string{"builders"}, Exhausted: true},
			{Provider: "claude", Label: "7d", UsedPct: f(30)},
			{Provider: "grok", Label: "daily", ResetsAt: &r2, BurnedBy: []string{"reviewers"}},
		}},
		{"healthy_consumers", &yard.Limits{Limits: []yard.ProviderLimits{
			{Provider: "claude", ResetsAt: &r1, BurnedBy: []string{"group builders"}, Limits: &yard.LimitsReport{Windows: []yard.LimitWindow{
				{Label: "5h", UsedPercent: f(10)},
				{Label: "7d", UsedPercent: f(5)},
			}}},
		}}, []quotaSummary{
			{Provider: "claude", Label: "5h", UsedPct: f(10), BurnedBy: []string{"group builders"}},
			{Provider: "claude", Label: "7d", UsedPct: f(5), BurnedBy: []string{"group builders"}},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := buildQuota(tc.in)
			if len(got) != len(tc.want) {
				t.Fatalf("len=%d want %d: %+v", len(got), len(tc.want), got)
			}
			for i := range got {
				a, b := got[i], tc.want[i]
				usedOK := (a.UsedPct == nil) == (b.UsedPct == nil) && (a.UsedPct == nil || *a.UsedPct == *b.UsedPct)
				tgtOK := (a.TargetPct == nil) == (b.TargetPct == nil) && (a.TargetPct == nil || *a.TargetPct == *b.TargetPct)
				rstOK := (a.ResetsAt == nil) == (b.ResetsAt == nil) && (a.ResetsAt == nil || a.ResetsAt.Equal(*b.ResetsAt))
				if a.Provider != b.Provider || a.Label != b.Label || !usedOK || a.Exhausted != b.Exhausted || !tgtOK || !rstOK || !slices.Equal(a.BurnedBy, b.BurnedBy) {
					t.Fatalf("row %d: got %+v want %+v", i, a, b)
				}
			}
		})
	}
}
