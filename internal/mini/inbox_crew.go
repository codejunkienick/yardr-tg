package mini

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"

	"yardr-tg/internal/config"
	"yardr-tg/internal/yard"
)

// noisyNotificationKinds are lifecycle and handoff notices the operator does
// not act on. Actionable failures (install_failed, rolled_back,
// session_harness_error, gave_up), mentions and hooks are never listed here.
var noisyNotificationKinds = map[string]bool{
	"crew_handoff": true, "handoff": true, "crew_started": true, "crew_stopped": true,
	"crew_settled": true, "crew_gone": true, "crew_left": true, "crew_status": true,
	"crew_launch_failed": true, "crew_lost_start": true,
	"session_started": true, "session_ended": true, "session_idle": true,
	"session_stalled": true, "quota_wait": true, "heartbeat": true,
}

var actionableNotificationKinds = map[string]bool{
	"install_failed": true, "rolled_back": true, "session_harness_error": true,
	"gave_up": true, "mention": true, "hook": true,
}

// isSystemNotificationNoise reports whether n is routine system or lifecycle
// noise: a listed kind, any other crew_* kind, or a handoff reason. Unknown
// kinds are kept.
func isSystemNotificationNoise(n yard.Notification) bool {
	if actionableNotificationKinds[n.Kind] {
		return false
	}
	return noisyNotificationKinds[n.Kind] || strings.HasPrefix(n.Kind, "crew_") || n.Reason == "handoff"
}

// serveCrewInbox answers scope=crew: recent mail events addressed to local
// crew members, projected through the same redaction as operator mail.
func (s *Server) serveCrewInbox(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	var (
		events  []yard.Event
		crew    []yard.CrewMember
		evErr   error
		crewErr error
		wg      sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		events, evErr = s.yard.EventsOfKind(ctx, "mail", inboxSectionLimit)
	}()
	go func() {
		defer wg.Done()
		crew, crewErr = s.yard.Crew(ctx)
	}()
	wg.Wait()
	if evErr != nil || crewErr != nil {
		s.log.Warn("mini: inbox crew mail read failed", "section", inboxSectionMail)
		writeError(w, http.StatusServiceUnavailable, "yard unavailable")
		return
	}
	hasSecret := s.hasSecret
	if hasSecret == nil {
		hasSecret = func(str string) bool { return config.HasSecret(str, "") }
	}
	resp := inboxResponse{Items: []inboxItem{}, Unavailable: []string{}, Limited: []string{}}
	if len(events) >= inboxSectionLimit {
		resp.Limited = append(resp.Limited, inboxSectionMail)
	}
	names := make([]string, 0, len(crew))
	for _, m := range crew {
		names = append(names, m.Name)
	}
	var items []inboxItem
	for _, e := range events {
		if item, ok := projectCrewMail(e, names, hasSecret); ok {
			items = append(items, item)
		}
	}
	resp.Items = dedupAndSortInbox(items)
	writeJSONWithETag(w, r, resp)
}

// projectCrewMail turns one mail event into an inbox item when it was
// delivered to a local crew member. Outgoing peer mail, system-authored mail
// and malformed events are dropped.
func projectCrewMail(e yard.Event, crew []string, hasSecret func(string) bool) (inboxItem, bool) {
	if e.Seq == 0 || e.At.IsZero() || e.Actor == "yard" {
		return inboxItem{}, false
	}
	var d struct {
		To     string `json:"to"`
		ToPeer string `json:"to_peer"`
		ToUser bool   `json:"to_user"`
		Text   string `json:"text"`
		Sender string `json:"sender"`
		As     string `json:"as"`
	}
	if err := json.Unmarshal(e.Data, &d); err != nil || d.ToPeer != "" || d.ToUser || !slices.Contains(crew, d.To) {
		return inboxItem{}, false
	}
	item := projectMail(yard.Letter{
		Seq: e.Seq, At: e.At, From: e.Actor, Sender: d.Sender, To: d.To, Text: d.Text, As: d.As,
	}, hasSecret)
	item.Key = "crewmail:" + strconv.FormatUint(e.Seq, 10)
	to, toWithheld := sanitizeInboxText(d.To, inboxMaxTitle, false, hasSecret)
	item.To = to
	item.Hidden = item.Hidden || toWithheld
	return item, true
}
