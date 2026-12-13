package mini

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/store"
	"yardr-tg/internal/testutil"
	"yardr-tg/internal/yard"
)

func hookEv(seq uint64, at time.Time, hook string, data map[string]any) yard.Event {
	raw, _ := json.Marshal(data)
	return yard.Event{Seq: seq, Kind: "hook", Actor: "hook:" + hook, At: at, Data: raw}
}

func TestMiniInboxHooksProjectionGroupingAndSecurity(t *testing.T) {
	base := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	y := testutil.NewYard(t)
	y.Result("UserInbox", yard.Mailbox{})
	y.Result("EventsOfKind", []yard.Event{})
	y.Result("Peers", []yard.Peer{})
	y.Result("Cards", []yard.Card{})

	notes := make([]yard.Notification, 0, 22)
	fgEvents := make([]yard.Event, 0, 16)
	for i := range 10 {
		seq, at := uint64(100+i), base.Add(time.Duration(i)*time.Minute)
		notes = append(notes, yard.Notification{Seq: seq, At: at, Source: "forgejo", Kind: "hook", Reason: "mention"})
		typ, act, txt := "issue_comment", "created", "comment https://git.internal/org/repo/pulls/42"
		if i == 9 {
			typ, act, txt = "pull_request_review", "reviewed", "Looks \x1b[31mgood\x1b[0m \u202e"
		}
		fgEvents = append(fgEvents, hookEv(seq, at, "fg-main", map[string]any{
			"hook": "fg-main", "source": "forgejo", "type": typ, "action": act, "text": txt,
			"url": "https://git.internal/org/repo/pulls/42", "delivery_id": "deliv-999",
			"actor": map[string]any{"id": "bob", "name": "Bob"}, "thread": map[string]any{"id": "org/repo#42", "title": "Fix parser"},
			"fields": map[string]any{"state": []string{"approved"}}, "notified": map[string]any{"nick": "mention"},
		}))
	}
	notes = append(notes,
		yard.Notification{Seq: 109, At: base.Add(9 * time.Minute), Source: "forgejo", Kind: "hook", Reason: "mention"},
		yard.Notification{Seq: 110, At: base.Add(11 * time.Minute), Source: "forgejo", Kind: "hook", Reason: "mention"},
		yard.Notification{Seq: 111, At: base.Add(12 * time.Minute), Source: "forgejo", Kind: "hook", Reason: "mention"},
		yard.Notification{Seq: 112, At: base.Add(13 * time.Minute), Source: "forgejo", Kind: "hook", Reason: "mention"},
		yard.Notification{Seq: 113, At: base.Add(14 * time.Minute), Source: "forgejo", Kind: "hook", Reason: "mention"},
		yard.Notification{Seq: 114, At: base.Add(15 * time.Minute), Source: "forgejo", Kind: "hook", Reason: "mention"},
		yard.Notification{Seq: 120, At: base.Add(16 * time.Minute), Source: "gh-webhook", Kind: "hook", Reason: "sub"},
		yard.Notification{Seq: 130, At: base.Add(17 * time.Minute), Source: "homelab-alerts", Kind: "hook", Reason: "sub"},
		yard.Notification{Seq: 131, At: base.Add(17*time.Minute + time.Second), Source: "homelab-alerts", Kind: "hook", Reason: "sub"},
		yard.Notification{Seq: 140, At: base.Add(18 * time.Minute), Source: "peer", Kind: "hook", Reason: "peer"},
		yard.Notification{Seq: 141, At: base.Add(19 * time.Minute), Source: "tgbridge", Kind: "hook", Reason: "mirror"},
	)
	forged := hookEv(113, base.Add(14*time.Minute), "fg-main", map[string]any{
		"hook": "fg-main", "source": "forgejo", "type": "issue_comment", "action": "created", "text": "forged-body",
		"thread": map[string]any{"id": "org/repo#99", "title": "Forged"}, "notified": map[string]any{"nick": "mention"},
	})
	forged.Actor = "hook:other"
	fgEvents = append(fgEvents,
		fgEvents[9],
		hookEv(110, base.Add(11*time.Minute), "fg-main", map[string]any{
			"hook": "fg-main", "source": "forgejo", "type": "issue_comment", "action": "created",
			"text": strings.Repeat("x", 350) + " BOT_TOKEN=leak123", "thread": map[string]any{}, "notified": map[string]any{"nick": "mention"},
		}),
		hookEv(111, base.Add(12*time.Minute), "fg-main", map[string]any{
			"hook": "fg-main", "source": "forgejo", "type": "issue_comment", "action": "created",
			"text": "no thread id 2", "notified": map[string]any{"nick": "mention"},
		}),
		hookEv(112, base.Add(13*time.Minute), "fg-main", map[string]any{
			"hook": "fg-main", "source": "forgejo", "type": "issue_comment", "action": "created",
			"text": "other-user-secret", "notified": map[string]any{"alice": "mention"}, "deliveries": map[string]any{"crew1": "sub"},
		}),
		forged,
	)

	y.Result("UserNotifications", yard.NotificationPage{Unread: len(notes), Notifications: notes})
	y.Handle("Hooks", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"result":[` +
			`{"name":"fg-main","source":"forgejo","secret_file":"/home/nick/secret.key","refused":"2026-12-12T09:00:00Z","refused_for":"bad hmac","accepted":"2026-12-12T10:09:00Z","map":{"task:review":"review"}},` +
			`{"name":"fg-unused","source":"forgejo","accepted":"2026-12-12T10:00:00Z"},` +
			`{"name":"gh-main","source":"gh-webhook","blocked":"secret_file mode 0644","accepted":"2026-12-12T10:10:00Z"},` +
			`{"name":"hl-main","source":"homelab-alerts"},` +
			`{"name":"peer:north","source":"peer","accepted":"2026-12-12T10:00:00Z"},` +
			`{"name":"tg-hook","source":"tgbridge","accepted":"2026-12-12T10:00:00Z"}` +
			`]}`))
	})
	y.Handle("EventsOfHook", func(w http.ResponseWriter, r *http.Request) {
		var args []any
		_ = json.NewDecoder(r.Body).Decode(&args)
		name, _ := args[1].(string)
		var evs []yard.Event
		switch name {
		case "fg-main":
			evs = fgEvents
		case "gh-main":
			evs = []yard.Event{hookEv(120, base.Add(16*time.Minute), "gh-main", map[string]any{
				"hook": "gh-main", "source": "gh-webhook", "type": "check_run", "action": "completed",
				"text": "https://github.com/org/repo/runs/1 raw output", "thread": map[string]any{"id": "org/repo#42", "title": "Checks on org/repo#42"},
				"fields": map[string]any{"check_name": []string{"ci/unit"}, "status": []string{"completed"}, "conclusion": []string{"failure"}}, "notified": map[string]any{"nick": "sub"},
			})}
		case "hl-main":
			evs = []yard.Event{
				hookEv(130, base.Add(17*time.Minute), "hl-main", map[string]any{
					"hook": "hl-main", "source": "homelab-alerts", "type": "alert", "action": "firing",
					"text": "[beszel/pve-secret-host] HighCPU — firing (critical): raw summary secret", "thread": map[string]any{"id": "beszel:pve-secret-host:HighCPU"},
					"fields": map[string]any{"alert": []string{"HighCPU"}, "host": []string{"pve-secret-host"}, "summary": []string{"raw summary secret"}, "state": []string{"firing"}, "severity": []string{"critical"}}, "notified": map[string]any{"nick": "sub"},
				}),
				hookEv(131, base.Add(17*time.Minute+time.Second), "hl-main", map[string]any{
					"hook": "hl-main", "source": "homelab-alerts", "type": "alert", "action": "firing",
					"text": "[beszel/pve-beszel-01] PVE-BESZEL-01 CPU above threshold — firing (warning): raw beszel summary", "thread": map[string]any{"id": "beszel:pve-beszel-01:cpu"},
					"fields": map[string]any{"alert": []string{"PVE-BESZEL-01 CPU above threshold"}, "host": []string{"pve-beszel-01"}, "summary": []string{"raw beszel summary"}, "state": []string{"firing"}, "severity": []string{"warning"}}, "notified": map[string]any{"nick": "sub"},
				}),
			}
		}
		testutil.JSON(w, 200, map[string]any{"result": yard.HookEvents{Events: evs, Complete: true}})
	})

	s, auth := newInboxServer(t, y, "nick", config.CardFilter{})
	s.cfg.Yardr.Source = "tgbridge"
	w := miniReq(s, "GET", "/mini/api/inbox", auth, "")
	if w.Code != 200 {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	bodyLower := strings.ToLower(body)
	for _, leak := range []string{"fg-main", "fg-unused", "gh-main", "hl-main", "secret.key", "bad hmac", "mode 0644", "deliv-999", "leak123", "forged-body", "other-user-secret", "pve-secret-host", "raw summary secret", "pve-beszel-01", "raw beszel summary"} {
		if strings.Contains(bodyLower, strings.ToLower(leak)) {
			t.Errorf("response leaked %q", leak)
		}
	}
	var got inboxResponse
	must0(t, json.Unmarshal(w.Body.Bytes(), &got))
	if len(got.Unavailable) != 0 || len(got.Limited) != 0 || len(got.Sources) != 3 {
		t.Fatalf("unav=%v lim=%v sources=%+v", got.Unavailable, got.Limited, got.Sources)
	}
	wantStatus := map[string]string{"forgejo": "accepted", "gh-webhook": "blocked", "homelab-alerts": "unknown"}
	for _, src := range got.Sources {
		if wantStatus[src.Source] != src.Status || !strings.HasPrefix(src.Key, "hook-rx:") {
			t.Errorf("source=%+v", src)
		}
	}
	var fgThread, ghThread, hlThread, hlHostThread *inboxItem
	unthreaded := 0
	for i := range got.Items {
		it := &got.Items[i]
		switch {
		case it.Source == "forgejo" && it.Thread != nil:
			fgThread = it
		case it.Source == "gh-webhook" && it.Thread != nil:
			ghThread = it
		case it.Source == "homelab-alerts" && it.Thread != nil && it.Title == "HighCPU":
			hlThread = it
		case it.Source == "homelab-alerts" && it.Thread != nil:
			hlHostThread = it
		case it.Key == "notice:110" || it.Key == "notice:111":
			unthreaded++
			if it.Key == "notice:110" && (!it.Hidden || it.Excerpt != "") {
				t.Errorf("oversized secret not withheld: %+v", it)
			}
		case it.Key == "notice:112" || it.Key == "notice:113" || it.Key == "notice:114":
			if it.ReceiverKey != "" || len(it.Deliveries) != 0 {
				t.Errorf("unmatched/forged/pruned must stay generic: %+v", it)
			}
		}
	}
	if fgThread == nil || fgThread.Thread.Count != 10 || len(fgThread.Deliveries) != 8 ||
		fgThread.Deliveries[0].Key != "notice:102" || fgThread.Deliveries[7].Key != "notice:109" ||
		!fgThread.At.Equal(base.Add(9*time.Minute)) || fgThread.Deliveries[7].Excerpt != "Looks good" || fgThread.Deliveries[7].State != "approved" || fgThread.Deliveries[0].Excerpt != "comment https://git.internal/org/repo/pulls/42" {
		t.Fatalf("fgThread=%+v", fgThread)
	}
	if ghThread == nil || ghThread.Key == fgThread.Key || ghThread.Deliveries[0].State != "completed/failure" || ghThread.Deliveries[0].Excerpt != "ci/unit" {
		t.Fatalf("ghThread=%+v", ghThread)
	}
	if hlThread == nil || hlThread.Title != "HighCPU" || hlThread.Deliveries[0].State != "firing (critical)" || unthreaded != 2 {
		t.Fatalf("hlThread=%+v unthreaded=%d", hlThread, unthreaded)
	}
	if hlHostThread == nil || !hlHostThread.Hidden || hlHostThread.Title != "Homelab alert" || hlHostThread.Thread.Title != "Homelab alert" ||
		hlHostThread.Excerpt != "Homelab alert" || hlHostThread.Deliveries[0].Excerpt != "Homelab alert" || hlHostThread.Deliveries[0].State != "firing (warning)" {
		t.Fatalf("hlHostThread=%+v", hlHostThread)
	}
	if w304 := miniReqTag(s, "/mini/api/inbox", auth, w.Header().Get("ETag")); w304.Code != 304 {
		t.Fatalf("repeat ETag=%d", w304.Code)
	}
}

func TestMiniInboxHooksBoundsUnavailableAndCanceled(t *testing.T) {
	base := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name                                                        string
		hooksErr, complete, eventsErr, cancelCtx, wantUnav, wantLim bool
		numHooks, maxCalls                                          int
	}{
		{"cap_4_receivers", false, true, false, false, false, true, 5, 4},
		{"incomplete_scan", false, false, false, false, false, true, 1, 1},
		{"missing_hooks_rpc", true, true, false, false, true, false, 0, 0},
		{"events_error", false, true, true, false, true, false, 1, 1},
		{"canceled_scan", false, true, false, true, true, false, 1, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			y := testutil.NewYard(t)
			y.Result("UserInbox", yard.Mailbox{})
			y.Result("Cards", []yard.Card{})
			y.Result("UserNotifications", yard.NotificationPage{
				Notifications: []yard.Notification{{Seq: 1, At: base, Source: "forgejo", Kind: "hook", Reason: "sub"}},
			})
			if tc.hooksErr {
				y.Refuse("Hooks", "error")
			} else {
				hs := make([]yard.HookSummary, tc.numHooks)
				for i := range tc.numHooks {
					hs[i] = yard.HookSummary{Name: "fg-" + string(rune('a'+i)), Source: "forgejo"}
				}
				y.Result("Hooks", hs)
			}
			y.Handle("EventsOfHook", func(w http.ResponseWriter, r *http.Request) {
				if tc.eventsErr {
					testutil.JSON(w, 200, map[string]any{"error": map[string]any{"code": "error", "message": "boom"}})
					return
				}
				if tc.cancelCtx {
					<-r.Context().Done()
					return
				}
				testutil.JSON(w, 200, map[string]any{"result": yard.HookEvents{Complete: tc.complete}})
			})
			s, auth := newInboxServer(t, y, "nick", config.CardFilter{})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.cancelCtx {
				time.AfterFunc(40*time.Millisecond, cancel)
			}
			req := httptest.NewRequest("GET", "/mini/api/inbox", nil).WithContext(ctx)
			req.Header.Set(initDataHeader, auth)
			w := httptest.NewRecorder()
			s.ServeHTTP(w, req)
			var got inboxResponse
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
			if slices.Contains(got.Unavailable, "hooks") != tc.wantUnav || slices.Contains(got.Limited, "hooks") != tc.wantLim ||
				len(y.Called("EventsOfHook")) > tc.maxCalls || len(got.Items) != 1 || len(got.Sources) != 0 {
				t.Fatalf("unav=%v lim=%v calls=%d items=%d sources=%+v", got.Unavailable, got.Limited, len(y.Called("EventsOfHook")), len(got.Items), got.Sources)
			}
		})
	}
}

func TestMiniInboxHooksSyntheticNativeSocketReadOnly(t *testing.T) {
	base := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	y, st := testutil.NewYard(t), testutil.OpenStore(t)
	_, err := st.AdvanceCursor(t.Context(), store.CursorYardEventSeq, 10, base)
	must0(t, err)
	_, err = st.AdvanceCursor(t.Context(), store.CursorTelegramOffset, 55, base)
	must0(t, err)
	_, _, err = st.ReserveDelivery(t.Context(), "ev:10", "fp1", base)
	must0(t, err)

	cursors := map[string]uint64{"nick": 100, "alice": 200}
	events := []yard.Event{
		hookEv(101, base.Add(1*time.Minute), "fg-local", map[string]any{
			"hook": "fg-local", "source": "forgejo", "type": "issue_comment", "action": "created",
			"text": "Addressed to nick", "actor": map[string]any{"name": "reviewer"},
			"thread": map[string]any{"id": "org/app#7", "title": "PR seven"}, "notified": map[string]any{"nick": "mention"},
		}),
		hookEv(102, base.Add(2*time.Minute), "fg-local", map[string]any{
			"hook": "fg-local", "source": "forgejo", "type": "issue_comment", "action": "created",
			"text": "Private to alice", "actor": map[string]any{"name": "reviewer"},
			"thread": map[string]any{"id": "org/app#8", "title": "Alice PR"}, "notified": map[string]any{"alice": "mention"},
		}),
	}
	y.Result("UserInbox", yard.Mailbox{})
	y.Result("Cards", []yard.Card{})
	y.Handle("UserNotifications", func(w http.ResponseWriter, r *http.Request) {
		var p struct{ Name string }
		_ = json.NewDecoder(r.Body).Decode(&p)
		if p.Name == "nick" {
			testutil.JSON(w, 200, map[string]any{"result": yard.NotificationPage{
				Unread: 1, Last: 101,
				Notifications: []yard.Notification{{Seq: 101, At: base.Add(time.Minute), Source: "forgejo", Kind: "hook", Reason: "mention"}},
			}})
			return
		}
		testutil.JSON(w, 200, map[string]any{"result": yard.NotificationPage{Unread: 1, Last: 102}})
	})
	y.Handle("Hooks", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"result":[{"name":"fg-local","source":"forgejo","secret_file":"/home/nick/.yardr/hooks/fg-local.secret","accepted":"2026-12-12T10:02:00Z"}]}`))
	})
	y.Handle("EventsOfHook", func(w http.ResponseWriter, _ *http.Request) {
		testutil.JSON(w, 200, map[string]any{"result": yard.HookEvents{Events: events, Complete: true}})
	})

	s, auth := newInboxServer(t, y, "nick", config.CardFilter{})
	w := miniReq(s, "GET", "/mini/api/inbox", auth, "")
	body := w.Body.String()
	var got inboxResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil ||
		strings.Contains(body, "Private to alice") || strings.Contains(body, "Alice PR") || strings.Contains(body, "fg-local") ||
		len(got.Items) != 1 || got.Items[0].Title != "PR seven" || got.Items[0].Excerpt != "Addressed to nick" ||
		len(got.Sources) != 1 || got.Sources[0].Status != "accepted" ||
		len(y.Called("Hooks")) != 1 || len(y.Called("EventsOfHook")) != 1 || len(y.Called("HookPayload")) != 0 || len(y.Called("EventsSince")) != 0 {
		t.Fatalf("status=%d got=%+v body=%s", w.Code, got, body)
	}
	evCur, _, _ := st.Cursor(t.Context(), store.CursorYardEventSeq)
	tgOff, _, _ := st.Cursor(t.Context(), store.CursorTelegramOffset)
	del, ok, _ := st.Delivery(t.Context(), "ev:10")
	if cursors["nick"] != 100 || cursors["alice"] != 200 || evCur != 10 || tgOff != 55 || !ok || del.Fingerprint != "fp1" {
		t.Fatalf("mutated state: cursors=%v evCur=%d tgOff=%d del=%+v", cursors, evCur, tgOff, del)
	}
}
