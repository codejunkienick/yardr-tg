package httpapi_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"yardr-tg/internal/store"
	"yardr-tg/internal/testutil"
)

func TestCarouselValidationAndTextFlow(t *testing.T) {
	b := start(t)
	img := filepath.Join(t.TempDir(), "a.png")
	_ = os.WriteFile(img, []byte("png-bytes"), 0o600)

	for _, tc := range []struct {
		name, want string
		body       map[string]any
	}{
		{"too_few_pages", "pages", map[string]any{"pages": []map[string]any{{"text": "only one"}}}},
		{"mixed_media_text", "all media or all text", map[string]any{"pages": []map[string]any{{"attachment": img, "text": "a"}, {"text": "b"}}}},
		{"protected_path", "bridge_credential", map[string]any{"pages": []map[string]any{{"attachment": b.cfg.TokenFile}, {"attachment": img}}}},
		{"bad_kind", "photo, video or document", map[string]any{"pages": []map[string]any{{"attachment": img, "kind": "voice"}, {"attachment": img}}}},
		{"too_many_actions", "at most 4", map[string]any{"pages": []map[string]any{{"text": "1"}, {"text": "2"}},
			"actions": []map[string]any{{"text": "A", "value": "a"}, {"text": "B", "value": "b"}, {"text": "C", "value": "c"}, {"text": "D", "value": "d"}, {"text": "E", "value": "e"}}}},
		{"bad_format", "format", map[string]any{"pages": []map[string]any{{"text": "1"}, {"text": "2"}}, "format": "rst"}},
	} {
		code, ans := b.post(t, "/v1/carousel", secret, tc.body)
		if errMsg, _ := ans["error"].(string); code != 400 || !strings.Contains(errMsg, tc.want) {
			t.Fatalf("%s: got %d %v, want %q", tc.name, code, ans, tc.want)
		}
	}
	if len(b.called("sendMessage"))+len(b.called("sendPhoto")) != 0 {
		t.Fatal("refused carousel reached Telegram")
	}

	body := map[string]any{"pages": `[{"text":"<b>Slide 1</b>"},{"text":"Slide 2"},{"text":"Slide 3"}]`,
		"pick_label": "Pick this", "actions": `[{"text":"Other","value":"other"}]`, "format": "auto", "key": "car-text-1"}
	code, ans := b.post(t, "/v1/carousel", secret, body)
	if code != 200 || ans["delivered"] != true || ans["pages"] != float64(3) || ans["carousel_id"] == "" {
		t.Fatalf("send: %d %v", code, ans)
	}
	cid := ans["carousel_id"].(string)
	mid, _ := strconv.Atoi(ans["message_id"].(string))
	// Idempotent replay returns same carousel_id without re-sending; changed body conflicts.
	if code, replay := b.post(t, "/v1/carousel", secret, body); code != 200 || replay["carousel_id"] != cid || replay["message_id"] != ans["message_id"] || len(b.called("sendMessage")) != 1 {
		t.Fatalf("replay: %d %v (sends=%d)", code, replay, len(b.called("sendMessage")))
	}
	body["pick_label"] = "Different"
	if _, conf := b.post(t, "/v1/carousel", secret, body); conf["reason"] != "idempotency_key_conflict" {
		t.Fatalf("conflict: %v", conf)
	}
	// Tap prev -> wraps to 3/3, noop does nothing, next -> wraps back to 1/3; paging emits no hooks.
	b.tg.Updates <- tap(10, mid, "car:"+cid+":prev")
	b.drained(t, 10)
	if m := b.tg.Message(int64(mid)); m.Text != "Slide 3" || m.Keyboard[0][1].Text != "3 / 3" {
		t.Fatalf("after prev wrap: %+v", m)
	}
	b.tg.Updates <- append(tap(11, mid, "car:"+cid+":noop"), tap(12, mid, "car:"+cid+":next")...)
	b.drained(t, 12)
	if m := b.tg.Message(int64(mid)); m.Text != "<b>Slide 1</b>" || m.Keyboard[0][1].Text != "1 / 3" || len(b.called("hook")) != 0 {
		t.Fatalf("after next wrap: %+v hooks=%v", m, b.called("hook"))
	}
	// Tap pick -> delivers one hook, closes carousel, clears keyboard; post-close tap is ignored.
	b.tg.Updates <- tap(13, mid, "car:"+cid+":pick")
	b.drained(t, 13)
	wantHook := "[carousel pick | page: 1/3 | value: pick | message: " + strconv.Itoa(mid) + "] Slide 1"
	if hooks := b.called("hook"); len(hooks) != 1 || hooks[0].Body["text"] != wantHook || hooks[0].Body["kind"] != "action" {
		t.Fatalf("hook: got %v, want %q", hooks, wantHook)
	}
	if m := b.tg.Message(int64(mid)); len(m.Keyboard) != 0 || !strings.Contains(m.Text, "✓ Pick this") {
		t.Fatalf("closed message: %+v", m)
	}
	editsBefore := len(b.called("editMessageText"))
	b.tg.Updates <- tap(14, mid, "car:"+cid+":act:0")
	b.drained(t, 14)
	if len(b.called("hook")) != 1 || len(b.called("editMessageText")) != editsBefore {
		t.Fatalf("post-close tap acted: hooks=%d edits=%d", len(b.called("hook")), len(b.called("editMessageText")))
	}
}

func TestCarouselMediaFileIDCachingAndAction(t *testing.T) {
	b := start(t)
	dir := t.TempDir()
	p0, p1 := filepath.Join(dir, "0.png"), filepath.Join(dir, "1.png")
	_ = os.WriteFile(p0, []byte("img0"), 0o600)
	_ = os.WriteFile(p1, []byte("img1"), 0o600)

	code, ans := b.post(t, "/v1/carousel", secret, map[string]any{
		"pages":   []map[string]any{{"attachment": p0, "text": "Photo A"}, {"attachment": p1, "text": "Photo B"}},
		"actions": []map[string]any{{"text": "More photos", "value": "more"}}, "key": "car-media-1",
	})
	if code != 200 || ans["delivered"] != true {
		t.Fatalf("media send: %d %v", code, ans)
	}
	cid := ans["carousel_id"].(string)
	mid, _ := strconv.Atoi(ans["message_id"].(string))
	// First flip uploads p1 and caches file_id; revisits reuse cached file_id with no hooks.
	b.tg.Updates <- append(append(tap(20, mid, "car:"+cid+":next"), tap(21, mid, "car:"+cid+":prev")...), tap(22, mid, "car:"+cid+":next")...)
	b.drained(t, 22)
	edits := b.called("editMessageMedia")
	if len(edits) != 3 || len(b.called("hook")) != 0 {
		t.Fatalf("edits=%d hooks=%d", len(edits), len(b.called("hook")))
	}
	mediaField := func(c testutil.Call) string {
		var m struct{ Media string }
		if s, ok := c.Body["media"].(string); ok {
			_ = json.Unmarshal([]byte(s), &m)
		} else if raw, err := json.Marshal(c.Body["media"]); err == nil {
			_ = json.Unmarshal(raw, &m)
		}
		return m.Media
	}
	if mediaField(edits[0]) != "attach://file0" || !strings.HasPrefix(mediaField(edits[1]), "fid-photo-") || !strings.HasPrefix(mediaField(edits[2]), "fid-photo-") {
		t.Fatalf("media fields: [0]=%q [1]=%q [2]=%q", mediaField(edits[0]), mediaField(edits[1]), mediaField(edits[2]))
	}
	// Tap action button on page 1 -> delivers hook with action value and closes via editMessageCaption.
	b.tg.Updates <- tap(23, mid, "car:"+cid+":act:0")
	b.drained(t, 23)
	want := "[carousel pick | page: 2/2 | value: more | message: " + strconv.Itoa(mid) + "] Photo B"
	if hooks := b.called("hook"); len(hooks) != 1 || hooks[0].Body["text"] != want {
		t.Fatalf("action hook: got %v, want %q", hooks, want)
	}
	if m := b.tg.Message(int64(mid)); len(m.Keyboard) != 0 || !strings.Contains(m.Text, "✓ More photos") {
		t.Fatalf("closed media message: %+v", m)
	}
}

func TestCarouselFailureAndReplacement(t *testing.T) {
	b := start(t)
	ctx := t.Context()
	if err := b.relay.Topics().EnsureConfigured(ctx); err != nil {
		t.Fatal(err)
	}
	sendCar := func(extra map[string]any) (string, int) {
		body := map[string]any{"pages": []map[string]any{{"text": "A"}, {"text": "B"}, {"text": "C"}}, "pick_label": "Pick"}
		for k, v := range extra {
			body[k] = v
		}
		code, ans := b.post(t, "/v1/carousel", secret, body)
		if code != 200 || ans["delivered"] != true {
			t.Fatalf("carousel send: %d %v", code, ans)
		}
		mid, _ := strconv.Atoi(ans["message_id"].(string))
		return ans["carousel_id"].(string), mid
	}

	// 1. Removed topic suppresses pick delivery instead of falling back to General.
	cid1, mid1 := sendCar(map[string]any{"topic": "Ops", "key": "car-topic-rm"})
	if err := b.st.DeleteTopic(ctx, 77); err != nil {
		t.Fatal(err)
	}
	b.tg.Updates <- tap(30, mid1, "car:"+cid1+":pick")
	b.drained(t, 30)
	if len(b.called("hook")) != 0 {
		t.Fatalf("removed topic pick delivered hook: %v", b.called("hook"))
	}

	// 2. /v1/send replacement retires the carousel so queued taps cannot overwrite or pick it.
	cid2, mid2 := sendCar(map[string]any{"key": "car-replace"})
	if code, rep := b.post(t, "/v1/send", secret, map[string]any{"text": "Replacement", "replace_message_id": mid2, "key": "car-replace-send"}); code != 200 || rep["delivered"] != true || rep["replaced"] != true {
		t.Fatalf("replace: %d %v", code, rep)
	}
	b.tg.Updates <- append(tap(31, mid2, "car:"+cid2+":next"), tap(32, mid2, "car:"+cid2+":pick")...)
	b.drained(t, 32)
	if m := b.tg.Message(int64(mid2)); m.Text != "Replacement" || len(m.Keyboard) != 0 || len(b.called("hook")) != 0 {
		t.Fatalf("queued tap overwrote replacement: %+v hooks=%v", m, b.called("hook"))
	}
	// 3. A lost edit response, failed page write, and failed cursor write each retain Next.
	cid3, mid3 := sendCar(map[string]any{"key": "car-reconcile"})
	dbPath := filepath.Join(b.cfg.StateDir, "yardr-tg.sqlite3")
	next := tap(33, mid3, "car:"+cid3+":next")
	assertRetained := func(want int64) {
		polls := len(b.called("getUpdates"))
		testutil.Wait(t, "poll after fault", func() bool { return len(b.called("getUpdates")) > polls })
		if cur, _, err := b.st.Cursor(ctx, store.CursorTelegramOffset); err != nil || cur != want {
			t.Fatalf("cursor=%d, want %d (err=%v)", cur, want, err)
		}
	}
	editsBefore := len(b.called("editMessageText"))
	b.tg.Cut.Store(true)
	b.tg.Updates <- next
	testutil.Wait(t, "cut edit attempt", func() bool { return len(b.called("editMessageText")) > editsBefore })
	assertRetained(33)
	b.tg.Cut.Store(false)
	testutil.ExecSQL(t, dbPath, `CREATE TRIGGER fail_car_page BEFORE UPDATE OF current_page ON carousels BEGIN SELECT RAISE(ABORT, 'injected'); END`)
	b.tg.Updates <- next
	testutil.Wait(t, "Telegram edited to B", func() bool { return b.tg.Message(int64(mid3)).Text == "B" })
	assertRetained(33)
	testutil.ExecSQL(t, dbPath, `DROP TRIGGER fail_car_page; CREATE TRIGGER fail_car_cursor BEFORE INSERT ON cursor WHEN NEW.name = 'telegram_offset' BEGIN SELECT RAISE(ABORT, 'injected'); END`)
	b.tg.Updates <- next
	testutil.Wait(t, "page B committed", func() bool {
		saved, ok, err := b.st.Carousel(ctx, cid3)
		return err == nil && ok && saved.CurrentPage == 1
	})
	assertRetained(33)
	// Replay the same unacknowledged update after reopening the bridge, then fault CloseCarousel.
	b.stop()
	testutil.ExecSQL(t, dbPath, `DROP TRIGGER fail_car_cursor; CREATE TRIGGER fail_car_close BEFORE UPDATE OF closed ON carousels BEGIN SELECT RAISE(ABORT, 'close'); END`)
	b.stateDir = b.cfg.StateDir
	b = startBridge(t, `read = "✍"`, b.fakes)
	editsBefore = len(b.called("editMessageText"))
	b.tg.Updates <- next
	b.tg.Updates <- append(tap(34, mid3, "car:"+cid3+":pick"), tap(35, mid3, "car:"+cid3+":next")...)
	testutil.Wait(t, "first pick hook", func() bool { return len(b.called("hook")) >= 1 })
	assertRetained(34)
	if len(b.called("editMessageText")) != editsBefore {
		t.Fatalf("close fault edited: %d", len(b.called("editMessageText"))-editsBefore)
	}
	testutil.ExecSQL(t, dbPath, `DROP TRIGGER fail_car_close`)
	b.tg.Updates <- append(tap(34, mid3, "car:"+cid3+":pick"), tap(35, mid3, "car:"+cid3+":next")...)
	b.drained(t, 35)
	want := "[carousel pick | page: 2/3 | value: pick | message: " + strconv.Itoa(mid3) + "] B"
	hooks := b.called("hook")
	if len(hooks) < 2 || hooks[0].Body["id"] != hooks[len(hooks)-1].Body["id"] || hooks[0].Body["text"] != want {
		t.Fatalf("pick retry hooks: got %v, want %q", hooks, want)
	}
	if m := b.tg.Message(int64(mid3)); len(m.Keyboard) != 0 || len(b.called("editMessageText"))-editsBefore != 1 {
		t.Fatalf("close did not block queued Next: %+v edits=%d", m, len(b.called("editMessageText"))-editsBefore)
	}
}
