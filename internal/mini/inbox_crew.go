package mini

import (
	"context"
	"net/http"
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
	"gave_up": true, "crew_gave_up": true, "mention": true, "hook": true,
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
		events   []yard.Event
		crew     []yard.CrewMember
		links    []yard.Peer
		evErr    error
		crewErr  error
		linksErr error
		wg       sync.WaitGroup
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		events, evErr = s.yard.EventsOfKind(ctx, "mail", inboxSectionLimit)
	}()
	go func() {
		defer wg.Done()
		crew, crewErr = s.yard.Crew(ctx)
	}()
	go func() {
		defer wg.Done()
		links, linksErr = s.yard.Peers(ctx)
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
	// Without the links no peer end is verified: peer mail stays standalone
	// or out, and the sent context says so.
	if linksErr != nil {
		s.log.Warn("mini: inbox peer links read failed", "section", inboxSectionSent)
		resp.Unavailable = append(resp.Unavailable, inboxSectionSent)
	}
	roster := make(map[string]bool, len(crew))
	for _, m := range crew {
		roster[m.Name] = true
	}
	var items []inboxItem
	for _, e := range events {
		if item, ok := projectCrewMail(e, roster, links, s.yard.Actor(), hasSecret); ok {
			items = append(items, item)
		}
	}
	resp.Items = groupInboxTopics(dedupAndSortInbox(items), inboxScopeCrew, "", len(events) >= inboxSectionLimit, linksErr != nil)
	writeJSONWithETag(w, r, resp)
}

// projectCrewMail turns one mail event into an inbox item when a current
// crew member is one of its exact ends (it then joins a topic), or else when
// it was delivered to a local crew member. Other outgoing peer mail,
// yard-authored mail without a peer-failure marker, mail to users other
// than the operator and malformed events are dropped.
func projectCrewMail(e yard.Event, roster map[string]bool, links peerLinks, actor string, hasSecret func(string) bool) (inboxItem, bool) {
	l, d, ends, ok := mailEvent(e, links, hasSecret)
	if !ok || (e.Actor == "yard" && !peerFailureMail(d)) {
		return inboxItem{}, false
	}
	if ends != nil && !ends.crew(roster, actor) {
		ends = nil
	}
	if ends == nil && (d.ToPeer != nil || d.ToUser || !roster[d.To]) {
		return inboxItem{}, false
	}
	item := projectMail(l, hasSecret)
	item.Key = "crewmail:" + strconv.FormatUint(e.Seq, 10)
	to, toWithheld := sanitizeInboxText(d.To, inboxMaxTitle, false, hasSecret)
	if ends != nil {
		to, toWithheld = sanitizeInboxText(ends.toLabel, inboxMaxTitle, false, hasSecret)
	}
	item.To, item.ends = to, ends
	item.Hidden = item.Hidden || toWithheld
	return item, true
}

// peerFailureMail reports yard-authored peer failure mail: refused or
// undeliverable mail the addressed crew member acts on. Broadcasts such
// as peer-rename notices carry no marker and stay dropped.
func peerFailureMail(d mailEventData) bool {
	return d.RefusedFrom != "" || d.Undelivered != "" || d.NotTaken != ""
}
