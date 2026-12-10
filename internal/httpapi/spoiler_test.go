package httpapi_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"yardr-tg/internal/testutil"
)

func TestSendSpoiler(t *testing.T) {
	b := startWith(t, "", func(f *fakes) {
		f.tg.Reply = func(w http.ResponseWriter, c testutil.Call) bool {
			if c.Method != "sendMediaGroup" {
				return false
			}
			testutil.JSON(w, 200, map[string]any{"ok": true, "result": []map[string]any{
				{"message_id": 30, "media_group_id": "g"}, {"message_id": 31, "media_group_id": "g"},
			}})
			return true
		}
	})
	dir := t.TempDir()
	attachment := func(name, content string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	photo := attachment("photo.png", "png")
	video := attachment("video.mp4", "mp4")
	sniffedPhoto := attachment("photo", "\x89PNG\r\n\x1a\n")
	sniffedDocument := attachment("document", "%PDF-")

	for _, tc := range []struct {
		name, method string
		body         map[string]any
		spoiler      bool
	}{
		{"photo", "sendPhoto", map[string]any{"attachment": photo, "spoiler": "true"}, true},
		{"video", "sendVideo", map[string]any{"attachment": video, "spoiler": true}, true},
		{"unset", "sendPhoto", map[string]any{"attachment": photo}, false},
		{"false", "sendVideo", map[string]any{"attachment": video, "spoiler": false}, false},
		{"album", "sendMediaGroup", map[string]any{"attachments": []string{sniffedPhoto, video}, "spoiler": true}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.body["key"] = tc.name
			if code, ans := b.post(t, "/v1/send", secret, tc.body); code != 200 || ans["delivered"] != true {
				t.Fatalf("send: %d %v", code, ans)
			}
			call := b.tg.Called(tc.method)
			if len(call) == 0 {
				t.Fatalf("missing %s", tc.method)
			}
			body := call[len(call)-1].Body
			if tc.method == "sendMediaGroup" {
				var items []map[string]any
				raw, _ := body["media"].(string)
				if err := json.Unmarshal([]byte(raw), &items); err != nil || len(items) != 2 ||
					items[0]["type"] != "photo" || items[1]["type"] != "video" ||
					items[0]["has_spoiler"] != true || items[1]["has_spoiler"] != true {
					t.Fatalf("album media %v: %v", items, err)
				}
			} else if value, present := body["has_spoiler"]; present != tc.spoiler || present && value != "true" {
				t.Fatalf("has_spoiler = %v, present = %t", value, present)
			}
		})
	}

	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{"text", map[string]any{"text": "hello"}},
		{"document", map[string]any{"attachment": photo, "attachment_kind": "document"}},
		{"voice", map[string]any{"attachment": video, "attachment_kind": "voice"}},
		{"video note", map[string]any{"attachment": video, "attachment_kind": "video_note"}},
		{"mixed album", map[string]any{"attachments": []string{photo, sniffedDocument}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.body["key"], tc.body["spoiler"] = tc.name, true
			if code, ans := b.post(t, "/v1/send", secret, tc.body); code != 200 ||
				ans["reason"] != "spoiler_requires_photo_or_video" || ans["failure_kind"] != "permanent" {
				t.Fatalf("refused send: %d %v", code, ans)
			}
		})
	}
	req := map[string]any{"key": "unset", "attachment": photo, "spoiler": false}
	if code, ans := b.post(t, "/v1/send", secret, req); code != 200 || ans["delivered"] != true {
		t.Fatalf("explicit false replays unset: %d %v", code, ans)
	}
	req["spoiler"] = "blur"
	if code, ans := b.post(t, "/v1/send", secret, req); code != 400 || ans["error"] != "spoiler must be true or false" {
		t.Fatalf("invalid spoiler: %d %v", code, ans)
	}
	req["spoiler"] = true
	if code, ans := b.post(t, "/v1/send", secret, req); code != 200 || ans["reason"] != "idempotency_key_conflict" {
		t.Fatalf("changed spoiler: %d %v", code, ans)
	}
	req["replace_message_id"] = 1
	if code, ans := b.post(t, "/v1/send", secret, req); code != 400 || ans["error"] != "replace_message_id cannot be used with spoiler" {
		t.Fatalf("spoiler edit: %d %v", code, ans)
	}
	if n := len(b.tg.Called("sendPhoto", "sendVideo", "sendMediaGroup", "sendDocument", "sendMessage", "sendVoice", "sendVideoNote", "editMessageMedia")); n != 5 {
		t.Fatalf("Telegram got %d sends, want 5", n)
	}
}
