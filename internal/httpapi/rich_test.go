package httpapi_test

import (
	"testing"
	"time"

	"yardr-tg/internal/testutil"
)

// A /v1/rich send settles the conversation's active turn like /v1/send,
// so the live draft stops instead of rotating underneath the message.
func TestRichSendSettlesDraft(t *testing.T) {
	b := start(t)
	b.tg.Updates <- []map[string]any{message(50, 60, "please fix it", nil)}
	testutil.Wait(t, "draft", func() bool { return len(b.called("sendRichMessageDraft")) > 0 })
	if code, ans := b.post(t, "/v1/rich", secret, map[string]any{"rich_message": map[string]any{"markdown": "fixed"}, "key": "rich-settle"}); code != 200 || ans["delivered"] != true {
		t.Fatalf("rich: %d %v", code, ans)
	}
	n := len(b.called("sendRichMessageDraft"))
	time.Sleep(150 * time.Millisecond)
	if got := len(b.called("sendRichMessageDraft")); got != n {
		t.Fatalf("drafts continued after the rich send: %d -> %d", n, got)
	}
}
