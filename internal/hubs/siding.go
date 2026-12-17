package hubs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// Siding card verbs: fold the beads a card showed, or leave them waiting.
const (
	verbSidingFold  = "siding.fold"
	verbSidingLeave = "siding.leave"
	sidingExpiry    = 15 * time.Minute
)

// ErrAmbiguous is a card send under a key whose earlier send may have
// landed: it is never sent again.
var ErrAmbiguous = errors.New("hubs: an earlier send under this key is unconfirmed")

// SidingRequest selects the sidings of one depot a card shows: every stage
// whose routed group is a siding, narrowed by flow, stage and group.
type SidingRequest struct {
	Depot, Flow, Stage, Group string
	Thread                    int64
	Silent                    bool
	Key                       string
}

// siding is one siding as read now: its waiting beads, those a fold takes
// (eligible, in shown order) and the stage their carrier starts in.
type siding struct {
	depot, flow, stage, group string
	fold                      int
	beads                     []yard.FlowBead
	stuck                     map[string]string
	points                    map[string]int
	eligible                  []string
	to                        string
}

func (sd siding) subject() string {
	return strings.Join([]string{sd.depot, sd.flow, sd.stage, sd.group}, "|")
}

// guard binds a Fold button to exactly the beads and carrier stage shown.
func (sd siding) guard(expires time.Time) string {
	sum := sha256.Sum256([]byte(sd.to + "\n" + strings.Join(sd.eligible, "\n")))
	return strconv.FormatInt(expires.Unix(), 10) + "|" + hex.EncodeToString(sum[:16])
}

// foldable reports why a fold of the eligible beads cannot run ("" when it can).
func (sd siding) foldable() string {
	switch {
	case len(sd.eligible) < 2:
		return "siding.status.few"
	case sd.to == "":
		return "siding.status.next"
	}
	return ""
}

// sidings reads every siding of req's depot that matches it, from the flows
// board, SidingBeads and NextStages: what the yard says now.
func (s *Service) sidings(ctx context.Context, req SidingRequest) ([]siding, error) {
	board, err := s.yard.Flows(ctx)
	if err != nil {
		return nil, err
	}
	var out []siding
	for _, d := range board.Depots {
		if d.Name != req.Depot {
			continue
		}
		for _, f := range d.Flows {
			for _, st := range f.Stages {
				if st.Fold == nil || (req.Flow != "" && req.Flow != f.Name) || (req.Stage != "" && req.Stage != st.Stage) ||
					(req.Group != "" && req.Group != st.Group) {
					continue
				}
				sd := siding{depot: d.Name, flow: f.Name, stage: st.Stage, group: st.Group, fold: *st.Fold, beads: st.Beads,
					stuck: map[string]string{}, points: map[string]int{}}
				if err := s.readSiding(ctx, &sd); err != nil {
					return nil, err
				}
				out = append(out, sd)
			}
		}
	}
	return out, nil
}

func (s *Service) readSiding(ctx context.Context, sd *siding) error {
	if len(sd.beads) == 0 {
		return nil
	}
	ids := make([]string, len(sd.beads))
	for i, b := range sd.beads {
		ids[i] = b.Bead
	}
	rows, err := s.yard.SidingBeads(ctx, ids)
	if err != nil {
		return err
	}
	for _, r := range rows {
		sd.stuck[r.Bead], sd.points[r.Bead] = r.Stuck, r.Points
	}
	tos := map[string]bool{}
	for _, id := range ids {
		if r, ok := sd.stuck[id]; !ok || r != "" {
			continue
		}
		sd.eligible = append(sd.eligible, id)
		next, err := s.yard.NextStages(ctx, id)
		if err != nil {
			return err
		}
		to := ""
		if len(next.Stages) > 0 {
			to = next.Stages[0]
		}
		tos[to] = true
		sd.to = to
	}
	if len(tos) != 1 {
		sd.to = "" // no single stage for the carrier
	}
	return nil
}

// sidingView draws the sidings read, with a Fold button for each that can
// fold and one Leave waiting; buttons expire with the card.
func (s *Service) sidingView(req SidingRequest, sds []siding, expires time.Time) view {
	v := view{lines: []string{bold(s.t("siding.card.heading", map[string]any{"yard": s.cfg.Yard, "depot": req.Depot}))}}
	if len(sds) == 0 {
		sel := req.Depot + " " + strings.TrimSpace(strings.Join([]string{req.Flow, req.Stage, req.Group}, " "))
		v.lines = append(v.lines, esc(s.t("siding.card.no_match", map[string]any{"selection": strings.TrimSpace(sel)})))
		return v
	}
	for _, sd := range sds {
		to := sd.to
		if to == "" {
			to = s.t("siding.card.no_next", nil)
		}
		v.lines = append(v.lines, "", code(s.t("siding.card.flow_line", map[string]any{"flow": sd.flow, "stage": sd.stage,
			"group": sd.group, "to": to})), esc(s.t("siding.card.waiting", map[string]any{"n": len(sd.beads)})))
		for _, b := range sd.beads {
			state := sd.stuck[b.Bead]
			if state == "" {
				state = s.t("siding.card.eligible", nil)
			}
			v.lines = append(v.lines, esc(s.t("siding.card.member", map[string]any{"bead": b.Bead,
				"title": strings.Join(strings.Fields(b.Title), " "), "points": sd.points[b.Bead], "state": state})))
		}
		if reason := sd.foldable(); reason != "" {
			v.lines = append(v.lines, esc(s.t("siding.card.status_line", map[string]any{"reason": s.t(reason, nil)})))
			continue
		}
		v.lines = append(v.lines, esc(s.t("siding.card.fold_explains", map[string]any{"to": sd.to})))
		v.rows = append(v.rows, []button{{text: s.t("siding.button.fold_count", map[string]any{"count": len(sd.eligible), "to": sd.to}),
			verb: verbSidingFold, subject: sd.subject(), guard: sd.guard(expires)}})
	}
	if len(v.rows) > 0 {
		v.rows = append(v.rows, []button{{text: s.t("siding.button.leave", nil), verb: verbSidingLeave}})
	}
	return v
}

// SidingCard sends the card of req's sidings once under req.Key: a repeat
// answers the message the first sent (already). The caller has checked
// that the bridge acts for the operator.
func (s *Service) SidingCard(ctx context.Context, req SidingRequest) (mid int64, already bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fp, _ := json.Marshal(req)
	sum := sha256.Sum256(fp)
	d, reserved, err := s.st.ReserveDelivery(ctx, req.Key, "siding-card:"+hex.EncodeToString(sum[:]), s.now())
	if err != nil {
		return 0, false, err
	}
	if !reserved {
		id, perr := strconv.ParseInt(d.Receipt, 10, 64)
		if d.Status != store.DeliverySent || perr != nil {
			return 0, false, ErrAmbiguous
		}
		return id, true, nil
	}
	sds, err := s.sidings(ctx, req)
	if err != nil {
		save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = s.st.FinishDelivery(save, req.Key, store.DeliveryFailed, "", s.now())
		return 0, false, err
	}
	v := s.sidingView(req, sds, s.now().Add(sidingExpiry))
	m, err := s.sendView(ctx, s.cfg.Bot.ChatID, req.Thread, 0, req.Silent, v)
	status := store.DeliverySent // a message sent is sent, whatever followed it
	switch {
	case m != nil:
	case tg.IsUnconfirmed(err):
		status = store.DeliveryAmbiguous
	case err != nil:
		status = store.DeliveryFailed
	}
	receipt := ""
	if m != nil {
		receipt = strconv.FormatInt(m.MessageID, 10)
	}
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if ferr := s.st.FinishDelivery(save, req.Key, status, receipt, s.now()); ferr != nil && err == nil {
		err = ferr
	}
	if m != nil {
		if err != nil {
			s.log.Warn("hubs: siding card sent, not all recorded", "msg", m.MessageID, "err", err)
		}
		return m.MessageID, false, nil
	}
	return 0, false, err
}

// sidingOf is the request a card's button was drawn for, read back from
// its subject.
func sidingOf(subject string) SidingRequest {
	p := strings.SplitN(subject, "|", 4)
	for len(p) < 4 {
		p = append(p, "")
	}
	return SidingRequest{Depot: p[0], Flow: p[1], Stage: p[2], Group: p[3]}
}

// tapSidingFold folds exactly the beads the card showed, into the stage it
// showed, once each is read again and still the same; anything changed
// redraws the card as it stands and folds nothing.
func (s *Service) tapSidingFold(ctx context.Context, m *tg.Message, b store.CardButton) (string, bool) {
	exp, _, _ := strings.Cut(b.Guard, "|")
	if at, err := strconv.ParseInt(exp, 10, 64); err != nil || s.now().Unix() > at {
		return s.redraw(ctx, m, view{lines: []string{esc(s.t("siding.present.expired", map[string]any{"minutes": int(sidingExpiry.Minutes())}))}},
			s.t("siding.closed.expired_fold", nil))
	}
	req := sidingOf(b.CardID)
	sds, err := s.sidings(ctx, req)
	if err != nil {
		return s.unavailable(err), false
	}
	var sd *siding
	for i := range sds {
		if sds[i].guard(time.Unix(mustInt(exp), 0)) == b.Guard && sds[i].foldable() == "" {
			sd = &sds[i]
		}
	}
	if sd == nil {
		return s.redraw(ctx, m, s.sidingView(req, sds, s.now().Add(sidingExpiry)), s.t("siding.closed.stale_fold", nil))
	}
	carrier, err := s.yard.FoldBeads(ctx, sd.eligible, sd.to)
	var ce *yard.CallError
	switch {
	case errors.As(err, &ce):
		s.log.Warn("hubs: fold refused", "code", ce.Code)
		return s.t("siding.notice.fold_refused", nil), true
	case err != nil:
		return s.t("siding.notice.fold_open", nil), true
	}
	out := s.t("siding.outcome.folded", map[string]any{"carrier": carrier.ID, "stage": carrier.Stage,
		"members": strings.Join(sd.eligible, ", ")})
	return s.redraw(ctx, m, view{lines: []string{esc(out)}}, s.t("siding.notice.folded", map[string]any{"carrier": carrier.ID}))
}

func mustInt(s string) int64 { v, _ := strconv.ParseInt(s, 10, 64); return v }

// tapSidingLeave withdraws the card: nothing folds from it.
func (s *Service) tapSidingLeave(ctx context.Context, m *tg.Message, _ store.CardButton) (string, bool) {
	return s.redraw(ctx, m, view{lines: []string{esc(s.t("siding.present.withdrawn", nil))}}, s.t("siding.notice.left_waiting", nil))
}
