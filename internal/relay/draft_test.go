package relay

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/testutil"
	"yardr-tg/internal/tg"
)

func TestLastLine(t *testing.T) {
	for in, want := range map[string]string{
		"\x1b[1m• \x1b[2mWorking\x1b[0m (3s • esc to interrupt)\n› Ask\n  ← for agents · ? for shortcuts": "Working",
		"✻ Thinking…\n\n   \n":                "Thinking…",
		"⣾  Generating...\n> \nesc to cancel": "Generating...",
		"› Reading the changelog...":          "",
		"❯ Thinking about the last release…":  "",
		"● Writing release notes... done":     "",
	} {
		if got := lastLine(in); got != want {
			t.Errorf("lastLine(%q) = %q, want %q", in, got, want)
		}
	}
}

func stopUpdate(t *testing.T, chat, draft int) *tg.Update {
	var u tg.Update
	raw := fmt.Sprintf(`{"stopped_message_generation":{"chat":{"id":%d,"type":"private"},"message_thread_id":9,"draft_id":%d}}`, chat, draft)
	if err := json.Unmarshal([]byte(raw), &u); err != nil {
		t.Fatal(err)
	}
	return &u
}

// A landed message streams the crew screen's status row as a stoppable
// draft; a stop tap (the wire update, no sender) interrupts the crew and
// settles only the turn it stopped, even if another settles meanwhile.
func TestDraftStreamStopsAndInterrupts(t *testing.T) {
	ctx := t.Context()
	fake, bot := testutil.NewTelegram(t)
	y := testutil.NewYard(t)
	y.Result("SessionScreen", map[string]string{"screen": "\x1b[2mold\x1b[0m\n  Reading files…\n› ask\n"})
	r := &Relay{cfg: &config.Config{Bot: config.Bot{ChatID: 5, UserID: 5}}, bot: bot, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	r.reads = &ReadStates{r: r}
	r.status = &StatusPin{r: r, yard: y.Client(t, "nick"), flights: map[int64][]flight{}, last: map[int64]string{}}
	r.drafts = &drafts{r: r, every: 10 * time.Millisecond, ctx: ctx, live: map[int64]draftRun{}}
	// the stopped turn's reply lands while the interrupt is in flight
	y.Handle("InterruptSession", func(w http.ResponseWriter, _ *http.Request) {
		r.status.answered("c", 100)
		testutil.JSON(w, 200, map[string]any{"result": map[string]any{"sent": true}})
	})

	r.status.landed(Route{Conversation: "c", Crew: "neon"}, 9, 100, 1, "hi")
	r.status.landed(Route{Conversation: "c", Crew: "neon"}, 9, 101, 2, "again")
	testutil.Wait(t, "two drafts", func() bool { return len(fake.Called("sendMessageDraft")) >= 2 })
	d := fake.Called("sendMessageDraft")[0].Body
	id, _ := d["draft_id"].(float64)
	if d["text"] != "Reading files…" || d["can_stop"] != true || d["chat_id"] != 5.0 || d["message_thread_id"] != 9.0 || id < 1 || id > maxDraftID {
		t.Fatalf("draft %+v", d)
	}
	for _, u := range []*tg.Update{stopUpdate(t, 6, int(id)), stopUpdate(t, 5, int(id)+1), stopUpdate(t, 5, 0)} { // other chat, other draft, none
		r.handle(ctx, u)
	}
	if len(y.Called("InterruptSession")) != 0 {
		t.Fatal("interrupted on an unauthorised stop")
	}
	r.handle(ctx, stopUpdate(t, 5, int(id)))
	if c := y.Called("InterruptSession"); len(c) != 1 || c[0].Body["session"] != "neon" {
		t.Fatalf("interrupt %+v", c)
	}
	// the queued turn (101) streams on under a fresh draft id
	testutil.Wait(t, "queued turn rotates", func() bool {
		return lastDraft(fake)["draft_id"] != id
	})
	n := len(fake.Called("sendMessageDraft"))
	testutil.Wait(t, "queued turn streams", func() bool { return len(fake.Called("sendMessageDraft")) > n+1 })
	r.status.pin = func(context.Context, string, int64, string) error { t.Error("pin edited during a turn"); return nil }
	r.status.refresh(ctx, 9, []string{"new ask"})
	r.status.pin = nil
	cur, _ := lastDraft(fake)["draft_id"].(float64)
	r.handle(ctx, stopUpdate(t, 5, int(cur))) // a lone stop frees the topic
	r.status.landed(Route{Conversation: "c", Crew: "neon"}, 9, 102, 3, "next")
	testutil.Wait(t, "next turn gets a new id", func() bool {
		id2, _ := lastDraft(fake)["draft_id"].(float64)
		return id2 != cur && id2 >= 1 && id2 <= maxDraftID
	})
	r.status.answered("c", 0) // a send without reply_to ends the stream
	time.Sleep(30 * time.Millisecond)
	n = len(fake.Called("sendMessageDraft"))
	time.Sleep(60 * time.Millisecond)
	if got := len(fake.Called("sendMessageDraft")); got != n {
		t.Fatalf("drafts continued after the send: %d -> %d", n, got)
	}
}

func lastDraft(f *testutil.Telegram) map[string]any {
	c := f.Called("sendMessageDraft")
	return c[len(c)-1].Body
}
