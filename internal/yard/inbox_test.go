package yard_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"yardr-tg/internal/testutil"
	"yardr-tg/internal/yard"
)

func TestInboxRPC(t *testing.T) {
	y := testutil.NewYard(t)
	y.Handle("UserNotifications", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name  string `json:"name"`
			Limit int    `json:"limit"`
			Actor string `json:"actor"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode params: %v", err)
		}
		if req.Name != "nick" || req.Limit != 40 || req.Actor != "nick" {
			t.Errorf("unexpected params: %+v", req)
		}
		_, _ = w.Write([]byte(`{"result":` + yard.Future(`{"unread":2,"last":9,"notifications":[{"seq":9,"at":"2026-12-12T10:00:00Z","source":"yardr","kind":"noted","reason":"mentioned","bead":"yt-1","title":"Check","text":"SECRET_TOKEN=1","url":"https://x","commit":"abc","read":false,"extra":1}]}`) + `}`))
	})
	y.Handle("UserInbox", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"result":` + yard.Future(`{"unread":1,"last":2,"from":["yor"],"mail":[{"seq":1,"at":"2026-12-12T09:00:00Z","from":"yor","to":"nick","text":"old","answered":5},{"seq":2,"at":"2026-12-12T09:05:00Z","from":"yor","to":"nick","text":"new","answered":6,"answered_preview":"prev text","future_field":true}]}`) + `}`))
	})
	c := y.Client(t, "nick")
	page, err := c.UserNotifications(yard.Ctx(t), "nick", 40)
	if err != nil || page.Unread != 2 || page.Last != 9 || len(page.Notifications) != 1 || page.Notifications[0].Reason != "mentioned" {
		t.Fatalf("UserNotifications=%+v err=%v", page, err)
	}
	box, err := c.UserInbox(yard.Ctx(t), "nick", 40)
	if err != nil || len(box.Mail) != 2 || box.Mail[0].AnsweredPreview != "" || box.Mail[1].AnsweredPreview != "prev text" {
		t.Fatalf("UserInbox=%+v err=%v", box, err)
	}
	y.Handle("UserNotifications", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"result":{"notifications":"bad"}}`))
	})
	if _, err := c.UserNotifications(yard.Ctx(t), "nick", 40); err == nil {
		t.Fatal("expected decode error for malformed notifications")
	}

	y.Handle("Hooks", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"result":[` +
			`{"name":"h-blk","source":"forgejo","secret_file":"/etc/s","blocked":"open perms","refused":"2026-12-12T10:05:00Z","refused_for":"bad sig","accepted":"2026-12-12T10:06:00Z","as":"nick","map":{"t:s":"done"},"says":[],"makes":[],"extra":1},` +
			`{"name":"h-ref","source":"forgejo","accepted":"2026-12-12T10:00:00Z","refused":"2026-12-12T10:05:00Z"},` +
			`{"name":"h-acc","source":"gh-webhook","refused":"2026-12-12T10:00:00Z","accepted":"2026-12-12T10:05:00Z"},` +
			`{"name":"h-unk","source":"homelab-alerts"}` +
			`]}`))
	})
	hooks, err := c.Hooks(yard.Ctx(t))
	if err != nil || len(hooks) != 4 ||
		hooks[0].Status != yard.HookStatusBlocked ||
		hooks[1].Status != yard.HookStatusRefused ||
		hooks[2].Status != yard.HookStatusAccepted ||
		hooks[3].Status != yard.HookStatusUnknown ||
		hooks[2].AcceptedAt == nil || hooks[2].RefusedAt == nil || hooks[3].AcceptedAt != nil {
		t.Fatalf("Hooks=%+v err=%v", hooks, err)
	}

	y.Handle("EventsOfHook", func(w http.ResponseWriter, r *http.Request) {
		var args []any
		if err := json.NewDecoder(r.Body).Decode(&args); err != nil || len(args) != 3 || args[0] != "hook" || args[1] != "h-acc" || args[2] != float64(32) {
			t.Errorf("EventsOfHook args=%v err=%v", args, err)
		}
		_, _ = w.Write([]byte(`{"result":{"complete":true,"events":[{"seq":7,"kind":"hook","actor":"hook:h-acc","at":"2026-12-12T10:05:00Z","data":{"hook":"h-acc","source":"gh-webhook"}}]}}`))
	})
	he, err := c.EventsOfHook(yard.Ctx(t), "hook", "h-acc", 32)
	if err != nil || !he.Complete || len(he.Events) != 1 || he.Events[0].Seq != 7 || len(he.Events[0].Data) == 0 {
		t.Fatalf("EventsOfHook=%+v err=%v", he, err)
	}
}
