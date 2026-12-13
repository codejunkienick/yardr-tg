package mini

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"yardr-tg/internal/yard"
)

const (
	inboxSectionHooks        = "hooks"
	inboxMaxHookReceivers    = 4
	inboxHookEventLimit      = 32
	inboxMaxThreadDeliveries = 8
)

var hookTokenRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

type inboxHookSource struct {
	Key        string     `json:"key"`
	Source     string     `json:"source"`
	Status     string     `json:"status"`
	AcceptedAt *time.Time `json:"accepted_at,omitempty"`
	RefusedAt  *time.Time `json:"refused_at,omitempty"`
}

type inboxThread struct {
	Title string `json:"title,omitempty"`
	Count int    `json:"count,omitempty"`
}

type inboxDelivery struct {
	Key     string    `json:"key"`
	At      time.Time `json:"at"`
	Kind    string    `json:"kind"`
	Author  string    `json:"author,omitempty"`
	State   string    `json:"state,omitempty"`
	Excerpt string    `json:"excerpt,omitempty"`
}

type hookEventData struct {
	Hook     string                     `json:"hook"`
	Source   string                     `json:"source"`
	Type     string                     `json:"type"`
	Action   string                     `json:"action"`
	Text     string                     `json:"text"`
	Actor    *hookEventActor            `json:"actor"`
	Thread   *hookEventThread           `json:"thread"`
	Fields   map[string]json.RawMessage `json:"fields"`
	Notified map[string]json.RawMessage `json:"notified"`
}

type hookEventActor struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type hookEventThread struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

type matchedHookDelivery struct {
	hook  yard.HookSummary
	event yard.Event
	data  hookEventData
	note  yard.Notification
}

type inboxHooksResult struct {
	matched     map[uint64]matchedHookDelivery
	unavailable bool
	limited     bool
}

type projectedHookDelivery struct {
	seq      uint64
	threadID string
	title    string
	hidden   bool
	delivery inboxDelivery
}

type hookThreadGroup struct {
	key        string
	rxKey      string
	source     string
	srcHidden  bool
	deliveries []projectedHookDelivery
}

func (s *Server) bridgeSource() string {
	if s.cfg == nil {
		return ""
	}
	return strings.TrimSpace(s.cfg.Yardr.Source)
}

func isEligibleHookSource(src, bridgeSource string) bool {
	if src == "" || src == "yardr" || src == "peer" || src == "telegram" {
		return false
	}
	if strings.HasPrefix(src, "peer:") {
		return false
	}
	if bridgeSource != "" && src == bridgeSource {
		return false
	}
	return hookTokenRE.MatchString(src)
}

func isValidHookName(name string) bool {
	if name == "" || strings.HasPrefix(name, "peer:") {
		return false
	}
	return hookTokenRE.MatchString(name)
}

func (s *Server) fetchInboxHooks(ctx context.Context, actor string, notifications []yard.Notification) inboxHooksResult {
	if len(notifications) > inboxSectionLimit {
		notifications = notifications[:inboxSectionLimit]
	}
	bridgeSrc := s.bridgeSource()
	eligibleSources := make(map[string]struct{})
	wantNotes := make(map[uint64]yard.Notification)
	for _, n := range notifications {
		if n.Kind != "hook" || !isEligibleHookSource(n.Source, bridgeSrc) {
			continue
		}
		if _, exists := wantNotes[n.Seq]; !exists {
			wantNotes[n.Seq] = n
			eligibleSources[n.Source] = struct{}{}
		}
	}
	if len(wantNotes) == 0 {
		return inboxHooksResult{}
	}

	allHooks, err := s.yard.Hooks(ctx)
	if err != nil {
		s.log.Warn("mini: inbox hooks read failed", "section", inboxSectionHooks)
		return inboxHooksResult{unavailable: true}
	}

	seenHook := make(map[string]struct{}, len(allHooks))
	candidates := make([]yard.HookSummary, 0, len(allHooks))
	for _, h := range allHooks {
		if !isValidHookName(h.Name) || !isEligibleHookSource(h.Source, bridgeSrc) {
			continue
		}
		if _, ok := eligibleSources[h.Source]; !ok {
			continue
		}
		dedupKey := h.Source + "\x00" + h.Name
		if _, dup := seenHook[dedupKey]; dup {
			continue
		}
		seenHook[dedupKey] = struct{}{}
		candidates = append(candidates, h)
	}
	if len(candidates) == 0 {
		return inboxHooksResult{}
	}

	slices.SortFunc(candidates, func(a, b yard.HookSummary) int {
		if c := cmp.Compare(a.Source, b.Source); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})

	res := inboxHooksResult{
		matched: make(map[uint64]matchedHookDelivery, len(wantNotes)),
	}
	if len(candidates) > inboxMaxHookReceivers {
		candidates = candidates[:inboxMaxHookReceivers]
		res.limited = true
	}

	type hookFetch struct {
		events *yard.HookEvents
		err    error
	}
	fetched := make([]hookFetch, len(candidates))
	var wg sync.WaitGroup
	for i, h := range candidates {
		wg.Add(1)
		go func(idx int, name string) {
			defer wg.Done()
			ev, err := s.yard.EventsOfHook(ctx, "hook", name, inboxHookEventLimit)
			fetched[idx] = hookFetch{events: ev, err: err}
		}(i, h.Name)
	}
	wg.Wait()

	if ctx.Err() != nil {
		res.unavailable = true
	}

	for i, h := range candidates {
		f := fetched[i]
		if f.err != nil || f.events == nil {
			res.unavailable = true
			continue
		}
		if !f.events.Complete {
			res.limited = true
		}
		for _, ev := range f.events.Events {
			if ev.Seq == 0 || ev.Kind != "hook" || ev.Actor != "hook:"+h.Name {
				continue
			}
			note, ok := wantNotes[ev.Seq]
			if !ok {
				continue
			}
			if _, dup := res.matched[ev.Seq]; dup {
				continue
			}
			var data hookEventData
			if len(ev.Data) == 0 || json.Unmarshal(ev.Data, &data) != nil {
				continue
			}
			if data.Hook != h.Name || data.Source != h.Source || data.Source != note.Source {
				continue
			}
			if !isEligibleHookSource(data.Source, bridgeSrc) {
				continue
			}
			reason, ok := notifiedReason(data.Notified, actor)
			if !ok || (note.Reason != "" && reason != note.Reason) {
				continue
			}
			res.matched[ev.Seq] = matchedHookDelivery{
				hook:  h,
				event: ev,
				data:  data,
				note:  note,
			}
		}
	}
	if res.unavailable {
		s.log.Warn("mini: inbox hook events read degraded", "section", inboxSectionHooks)
	}
	return res
}

func notifiedReason(notified map[string]json.RawMessage, actor string) (string, bool) {
	if actor == "" || len(notified) == 0 {
		return "", false
	}
	raw, ok := notified[actor]
	if !ok || len(raw) == 0 {
		return "", false
	}
	var reason string
	if err := json.Unmarshal(raw, &reason); err != nil || strings.TrimSpace(reason) == "" {
		return "", false
	}
	return reason, true
}

func projectNotificationsWithHooks(list []yard.Notification, hooks inboxHooksResult, hasSecret func(string) bool) ([]inboxItem, []inboxHookSource) {
	items := make([]inboxItem, 0, len(list))
	seenSeq := make(map[uint64]struct{}, len(list))
	groups := make(map[string]*hookThreadGroup)
	usedReceivers := make(map[string]inboxHookSource)

	for _, n := range list {
		if isSystemNotificationNoise(n) {
			continue
		}
		if _, dup := seenSeq[n.Seq]; dup {
			continue
		}
		seenSeq[n.Seq] = struct{}{}

		if n.Kind != "hook" {
			items = append(items, projectNotification(n, hasSecret))
			continue
		}
		m, ok := hooks.matched[n.Seq]
		if !ok {
			items = append(items, projectNotification(n, hasSecret))
			continue
		}

		src, srcWithheld := sanitizeInboxText(m.hook.Source, inboxMaxTitle, false, hasSecret)
		rxKey := opaqueHookKey("hook-rx", m.hook.Source, m.hook.Name)
		if _, exists := usedReceivers[rxKey]; !exists {
			usedReceivers[rxKey] = inboxHookSource{
				Key:        rxKey,
				Source:     src,
				Status:     normalizeHookStatus(m.hook.Status),
				AcceptedAt: m.hook.AcceptedAt,
				RefusedAt:  m.hook.RefusedAt,
			}
		}

		pd := projectHookDelivery(m, hasSecret)
		if pd.threadID != "" {
			gKey := opaqueHookKey("hook-thread", m.hook.Source, m.hook.Name, pd.threadID)
			g, exists := groups[gKey]
			if !exists {
				g = &hookThreadGroup{
					key:       gKey,
					rxKey:     rxKey,
					source:    src,
					srcHidden: srcWithheld,
				}
				groups[gKey] = g
			}
			g.deliveries = append(g.deliveries, pd)
			continue
		}

		items = append(items, inboxItem{
			Key:         "notice:" + strconv.FormatUint(n.Seq, 10),
			Kind:        "hook",
			Origin:      inboxOriginExternal,
			At:          pd.delivery.At,
			Sender:      pd.delivery.Author,
			Source:      src,
			Title:       pd.title,
			Excerpt:     pd.delivery.Excerpt,
			Hidden:      pd.hidden || srcWithheld,
			Deliveries:  []inboxDelivery{pd.delivery},
			ReceiverKey: rxKey,
			seq:         n.Seq,
			eventKind:   n.Kind,
		})
	}

	for _, g := range groups {
		items = append(items, finalizeHookThread(g))
	}

	if len(usedReceivers) == 0 {
		return items, nil
	}
	sources := make([]inboxHookSource, 0, len(usedReceivers))
	for _, s := range usedReceivers {
		sources = append(sources, s)
	}
	slices.SortFunc(sources, func(a, b inboxHookSource) int {
		if c := cmp.Compare(a.Source, b.Source); c != 0 {
			return c
		}
		return cmp.Compare(a.Key, b.Key)
	})
	return items, sources
}

func finalizeHookThread(g *hookThreadGroup) inboxItem {
	slices.SortFunc(g.deliveries, func(a, b projectedHookDelivery) int {
		if c := a.delivery.At.Compare(b.delivery.At); c != 0 {
			return c
		}
		return cmp.Compare(a.seq, b.seq)
	})
	total := len(g.deliveries)
	kept := g.deliveries
	if len(kept) > inboxMaxThreadDeliveries {
		kept = kept[len(kept)-inboxMaxThreadDeliveries:]
	}
	deliveries := make([]inboxDelivery, len(kept))
	hidden := g.srcHidden
	var title string
	for i, pd := range kept {
		deliveries[i] = pd.delivery
		if pd.hidden {
			hidden = true
		}
		if pd.title != "" {
			title = pd.title
		}
	}
	if title == "" {
		for i := len(g.deliveries) - 1; i >= 0; i-- {
			if g.deliveries[i].title != "" {
				title = g.deliveries[i].title
				break
			}
		}
	}
	newest := kept[len(kept)-1]
	return inboxItem{
		Key:         g.key,
		Kind:        "hook",
		Origin:      inboxOriginExternal,
		At:          newest.delivery.At,
		Sender:      newest.delivery.Author,
		Source:      g.source,
		Title:       title,
		Excerpt:     newest.delivery.Excerpt,
		Hidden:      hidden,
		Thread:      &inboxThread{Title: title, Count: total},
		Deliveries:  deliveries,
		ReceiverKey: g.rxKey,
		seq:         newest.seq,
		eventKind:   "hook",
	}
}

func projectHookDelivery(m matchedHookDelivery, hasSecret func(string) bool) projectedHookDelivery {
	at := m.event.At.UTC()
	if at.IsZero() {
		at = m.note.At.UTC()
	}
	pd := projectedHookDelivery{
		seq: m.event.Seq,
		delivery: inboxDelivery{
			Key: "notice:" + strconv.FormatUint(m.event.Seq, 10),
			At:  at,
		},
	}
	if m.data.Thread != nil {
		pd.threadID = strings.TrimSpace(m.data.Thread.ID)
	}

	switch m.data.Source {
	case "forgejo":
		projectForgejoDelivery(&pd, m.data, hasSecret)
	case "gh-webhook":
		projectGHWebhookDelivery(&pd, m.data, hasSecret)
	case "homelab-alerts":
		projectHomelabAlertDelivery(&pd, m.data, hasSecret)
	default:
		pd.delivery.Kind = "event"
		pd.threadID = ""
	}
	return pd
}

func projectForgejoDelivery(pd *projectedHookDelivery, data hookEventData, hasSecret func(string) bool) {
	var titleRaw, authorRaw string
	if data.Thread != nil {
		titleRaw = data.Thread.Title
	}
	if data.Actor != nil {
		authorRaw = data.Actor.Name
		if authorRaw == "" {
			authorRaw = data.Actor.ID
		}
	}
	title, titleWithheld := sanitizeInboxText(titleRaw, inboxMaxTitle, false, hasSecret)
	author, authorWithheld := sanitizeInboxText(authorRaw, inboxMaxTitle, false, hasSecret)
	excerpt, excerptWithheld := sanitizeInboxText(data.Text, inboxMaxExcerpt, false, hasSecret)

	switch data.Type {
	case "pull_request_review":
		pd.delivery.Kind = "pull_request_review"
		state := allowToken(fieldFirst(data.Fields, "state"), "approved", "changes_requested", "commented")
		if state == "" {
			state = allowToken(data.Action, "reviewed", "approved", "changes_requested", "commented")
		}
		if state == "" {
			state = "reviewed"
		}
		pd.delivery.State = state
		pd.delivery.Author = author
		pd.delivery.Excerpt = excerpt
		if title == "" {
			title = "Forgejo pull request"
		}
		pd.title = title
		pd.hidden = titleWithheld || authorWithheld || excerptWithheld
	case "issue_comment":
		pd.delivery.Kind = "issue_comment"
		state := allowToken(data.Action, "created", "edited", "deleted")
		if state == "" {
			state = "commented"
		}
		pd.delivery.State = state
		pd.delivery.Author = author
		pd.delivery.Excerpt = excerpt
		if title == "" {
			title = "Forgejo pull request"
		}
		pd.title = title
		pd.hidden = titleWithheld || authorWithheld || excerptWithheld
	default:
		pd.delivery.Kind = "event"
		pd.delivery.State = "update"
		if title == "" {
			title = "Forgejo update"
		}
		pd.title = title
		pd.hidden = titleWithheld
	}
}

func projectGHWebhookDelivery(pd *projectedHookDelivery, data hookEventData, hasSecret func(string) bool) {
	if data.Type != "check_run" {
		pd.delivery.Kind = "event"
		pd.delivery.State = "update"
		pd.title = "Upstream check"
		return
	}
	pd.delivery.Kind = "check_run"
	checkName, checkWithheld := sanitizeInboxText(fieldFirst(data.Fields, "check_name"), inboxMaxTitle, false, hasSecret)
	status := allowToken(fieldFirst(data.Fields, "status"), "queued", "in_progress", "completed", "waiting", "requested", "pending")
	conclusion := allowToken(fieldFirst(data.Fields, "conclusion"), "success", "failure", "neutral", "cancelled", "skipped", "timed_out", "action_required", "stale")
	switch {
	case status != "" && conclusion != "":
		pd.delivery.State = status + "/" + conclusion
	case conclusion != "":
		pd.delivery.State = conclusion
	case status != "":
		pd.delivery.State = status
	default:
		pd.delivery.State = "unknown"
	}
	var titleRaw string
	if data.Thread != nil {
		titleRaw = data.Thread.Title
	}
	title, titleWithheld := sanitizeInboxText(titleRaw, inboxMaxTitle, false, hasSecret)
	if checkName == "" {
		checkName = "Upstream check"
	}
	if title == "" {
		title = checkName
	}
	pd.title = title
	pd.delivery.Excerpt = checkName
	pd.hidden = checkWithheld || titleWithheld
}

func projectHomelabAlertDelivery(pd *projectedHookDelivery, data hookEventData, hasSecret func(string) bool) {
	if data.Type != "alert" {
		pd.delivery.Kind = "event"
		pd.delivery.State = "unknown"
		pd.title = "Homelab alert"
		return
	}
	pd.delivery.Kind = "alert"
	alertRaw := fieldFirst(data.Fields, "alert")
	alertName, alertWithheld := sanitizeInboxText(alertRaw, inboxMaxTitle, false, hasSecret)
	if !alertWithheld && alertContainsHost(alertRaw, fieldValues(data.Fields, "host")) {
		alertName = ""
		alertWithheld = true
	}
	state := allowToken(fieldFirst(data.Fields, "state"), "firing", "resolved")
	if state == "" {
		state = "unknown"
	}
	severity := allowToken(fieldFirst(data.Fields, "severity"), "info", "warning", "critical")
	if severity != "" {
		pd.delivery.State = state + " (" + severity + ")"
	} else {
		pd.delivery.State = state
	}
	if alertName == "" {
		alertName = "Homelab alert"
	}
	pd.title = alertName
	pd.delivery.Excerpt = alertName
	pd.hidden = alertWithheld
}

func alertContainsHost(raw string, hosts []string) bool {
	if raw == "" || len(hosts) == 0 {
		return false
	}
	rawLower := strings.ToLower(raw)
	normLower := strings.ToLower(normalizeInboxString(raw))
	for _, h := range hosts {
		nh := strings.ToLower(normalizeInboxString(h))
		if nh != "" && (strings.Contains(normLower, nh) || strings.Contains(rawLower, nh)) {
			return true
		}
		rh := strings.ToLower(strings.TrimSpace(h))
		if rh != "" && strings.Contains(rawLower, rh) {
			return true
		}
	}
	return false
}

func fieldFirst(fields map[string]json.RawMessage, key string) string {
	if vals := fieldValues(fields, key); len(vals) > 0 {
		return vals[0]
	}
	return ""
}

func fieldValues(fields map[string]json.RawMessage, key string) []string {
	raw, ok := fields[key]
	if !ok || len(raw) == 0 {
		return nil
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err == nil {
		out := make([]string, 0, len(list))
		for _, v := range list {
			if strings.TrimSpace(v) != "" {
				out = append(out, v)
			}
		}
		return out
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil && strings.TrimSpace(single) != "" {
		return []string{single}
	}
	return nil
}

func allowToken(raw string, allowed ...string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	if slices.Contains(allowed, v) {
		return v
	}
	return ""
}

func normalizeHookStatus(status string) string {
	switch status {
	case yard.HookStatusBlocked, yard.HookStatusRefused, yard.HookStatusAccepted:
		return status
	default:
		return yard.HookStatusUnknown
	}
}

func opaqueHookKey(prefix string, parts ...string) string {
	h := sha256.New()
	for i, p := range parts {
		if i > 0 {
			h.Write([]byte{0})
		}
		h.Write([]byte(p))
	}
	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	return prefix + ":" + hex.EncodeToString(sum[:8])
}
