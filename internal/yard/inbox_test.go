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
}
