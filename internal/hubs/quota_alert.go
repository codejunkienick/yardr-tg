package hubs

import (
	"cmp"
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// Quota alerts poll yard.Limits every [yardr.quota] alert_interval and send
// the operator one Telegram message per provider window per reset cycle once
// its used percent reaches alert_pct. The deliveries ledger keys each alert,
// so it goes exactly once across restarts and re-arms when resets_at moves.

// quotaAlertFingerprint is every quota alert's ledger fingerprint: the key
// already names provider, window and reset, so the body (the percent) stays
// out of what a retry compares.
const quotaAlertFingerprint = "quota-alert"

// defaultAlertInterval is the poll gap when alert_pct is set without one.
const defaultAlertInterval = 300 * time.Second

// QuotaAlertsEnabled reports whether quota threshold alerts run.
func (s *Service) QuotaAlertsEnabled() bool {
	return s != nil && s.yard != nil && s.cfg.Yardr.Quota != nil && s.cfg.Yardr.Quota.AlertPct > 0
}

func (s *Service) quotaAlertInterval() time.Duration {
	if q := s.cfg.Yardr.Quota; q != nil && q.AlertInterval > 0 {
		return time.Duration(q.AlertInterval) * time.Second
	}
	return defaultAlertInterval
}

// RunQuotaAlerts checks once at startup, then every alert_interval, until
// ctx ends; it returns at once without [yardr.quota] alert_pct.
func (s *Service) RunQuotaAlerts(ctx context.Context) {
	if !s.QuotaAlertsEnabled() {
		return
	}
	s.checkQuotaAlerts(ctx)
	t := time.NewTicker(s.quotaAlertInterval())
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.checkQuotaAlerts(ctx)
		}
	}
}

func (s *Service) checkQuotaAlerts(ctx context.Context) {
	q := s.cfg.Yardr.Quota
	if q == nil || q.AlertPct <= 0 {
		return
	}
	ctx, cancel := timeout(ctx, q.Timeout)
	defer cancel()
	l, err := s.yard.Limits(ctx, "", "")
	if err != nil {
		s.log.Warn("hubs: quota alert limits unreadable", "err", err)
		return
	}
	for _, p := range l.Limits {
		if name := cmp.Or(p.Provider, p.Kind); !strings.EqualFold(name, "machine") {
			s.alertWindows(ctx, name, p, q.AlertPct)
		}
	}
	for _, p := range l.Sources {
		if strings.EqualFold(p.Source, "machine") {
			continue
		}
		s.alertWindows(ctx, cmp.Or(p.Source, p.Provider, p.Kind), p, q.AlertPct)
	}
}

func (s *Service) alertWindows(ctx context.Context, name string, p yard.ProviderLimits, pct int) {
	if p.Limits == nil {
		return
	}
	for _, w := range p.Limits.Windows {
		if w.UsedPercent == nil || *w.UsedPercent < float64(pct) {
			continue
		}
		key := quotaAlertKey(name, w.Label, w.ResetsAt, s.now())
		_, reserved, err := s.st.ReserveDelivery(ctx, key, quotaAlertFingerprint, s.now())
		if err != nil {
			s.log.Warn("hubs: quota alert not reserved", "err", err)
			continue
		}
		if !reserved {
			continue // already alerted this cycle; a failed send re-reserves
		}
		m, err := s.bot.SendMessage(ctx, tg.SendMessageParams{ChatID: s.cfg.Bot.ChatID,
			Text: s.quotaAlertText(name, w), ParseMode: tg.ParseModeHTML,
			LinkPreviewOptions: &tg.LinkPreviewOptions{IsDisabled: true}})
		status, receipt := store.DeliverySent, ""
		if err != nil {
			status = store.DeliveryFailed
			if tg.IsUnconfirmed(err) {
				status = store.DeliveryAmbiguous
			}
			s.log.Warn("hubs: quota alert not sent", "err", err)
		} else if m != nil {
			receipt = strconv.FormatInt(m.MessageID, 10)
		}
		if ferr := s.st.FinishDelivery(ctx, key, status, receipt, s.now()); ferr != nil {
			s.log.Warn("hubs: quota alert outcome not recorded", "err", ferr)
		}
	}
}

// quotaAlertKey names one provider window's reset cycle; without a reset
// time it falls back to the UTC date, so at most one alert a day.
func quotaAlertKey(provider, window string, resetsAt *time.Time, now time.Time) string {
	reset := now.UTC().Format("2006-01-02")
	if resetsAt != nil && !resetsAt.IsZero() {
		reset = resetsAt.UTC().Format(time.RFC3339)
	}
	return "quota-alert:" + provider + ":" + window + ":" + reset
}

func (s *Service) quotaAlertText(name string, w yard.LimitWindow) string {
	used := 0.0
	if w.UsedPercent != nil {
		used = *w.UsedPercent
	}
	args := map[string]any{"provider": esc(name), "window": esc(w.Label), "pct": fmt.Sprintf("%.0f", used)}
	if w.ResetsAt == nil {
		return s.t("quota.alert_no_reset", args)
	}
	args["when"] = esc(s.stamp(*w.ResetsAt))
	return s.t("quota.alert", args)
}
