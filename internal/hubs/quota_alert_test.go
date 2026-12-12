package hubs

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/store"
	"yardr-tg/internal/testutil"
)

func TestQuotaAlertResetJitter(t *testing.T) {
	h := newHarness(t, func(c *config.Config) {
		c.Yardr.Quota = &config.Quota{Timeout: 5, AlertPct: 98}
	})
	// 02:22:30 is the midpoint between adjacent 15-minute grid times.
	reset := time.Date(2026, 12, 10, 2, 22, 30, 0, time.UTC)
	poll := func(ctx context.Context, reset time.Time, want int) {
		t.Helper()
		h.y.Result("Limits", map[string]any{"limits": []any{map[string]any{"provider": "claude",
			"limits": map[string]any{"windows": []any{map[string]any{"label": "5h", "used_percent": 99, "resets_at": reset}}}}}})
		h.s.checkQuotaAlerts(ctx)
		if got := len(h.tg.Called("sendMessage")); got != want {
			t.Fatalf("reset %v: got %d sends, want %d", reset, got, want)
		}
	}
	poll(h.ctx(), reset, 1)
	for _, jitter := range []time.Duration{-time.Second, time.Second, -2 * time.Minute, 2 * time.Minute, -10 * time.Minute, 10 * time.Minute} {
		poll(h.ctx(), reset.Add(jitter), 1)
	}

	if err := h.st.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(h.ctx(), filepath.Join(filepath.Dir(h.y.Socket), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.Close() })
	h.s, err = New(Options{Config: h.s.cfg, Yard: h.s.yard, Bot: h.s.bot, Store: reopened, Now: h.s.now})
	if err != nil {
		t.Fatal(err)
	}
	poll(h.ctx(), reset.Add(-2*time.Second), 1)
	poll(h.ctx(), reset.Add(5*time.Hour), 2)

	failed := reset.Add(10 * time.Hour)
	h.tg.Refuse.Store(true)
	poll(h.ctx(), failed, 2)
	h.tg.Refuse.Store(false)
	poll(h.ctx(), failed.Add(time.Second), 3)
	poll(h.ctx(), failed.Add(-time.Second), 3)
	if d, ok, err := reopened.Delivery(h.ctx(), "quota-alert:claude:5h:"+failed.Format(time.RFC3339)); err != nil || !ok || d.Status != store.DeliverySent {
		t.Fatalf("retry outcome: status %q, found %v, err %v", d.Status, ok, err)
	}
	cctx, cancel := context.WithCancel(h.ctx())
	h.tg.Reply = func(_ http.ResponseWriter, _ testutil.Call) bool { cancel(); return false }
	poll(cctx, reset.Add(15*time.Hour), 4)
	if d, ok, _ := reopened.Delivery(h.ctx(), "quota-alert:claude:5h:"+reset.Add(15*time.Hour).Format(time.RFC3339)); !ok || d.Status == store.DeliveryPending {
		t.Fatalf("cancelled quota alert: %+v %v", d, ok)
	}
}
