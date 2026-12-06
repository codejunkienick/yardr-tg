package relay

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/testutil"
	"yardr-tg/internal/tg"
)

func TestLastLine(t *testing.T) {
	for _, tc := range []struct{ name, screen, want string }{
		{"claude latest tool", "❯ Check the relay\n⏺ Grep(draft)\n\x1b[38:2:1:2:3m⏺ Read(internal/relay/draft.go)\x1b[0m\n✢ Scurrying… (3s · ↓ 96 tokens)\n❯", "Read(internal/relay/draft.go)"},
		{"claude bash header", "⏺ Bash(go test ./...)\n  ⎿  $ go test ./...\n✢ Scurrying…\n❯", "Bash(go test ./...)"},
		{"claude thought", "⏺ Agent(Review the patch)\n✻ Thinking…\n✽ Reticulating…\n❯", "Agent(Review the patch)\nThinking…"},
		{"claude tool above thought", "⏺ WebFetch(https://example.org)\n✻ Thinking…\n✽ Scurrying…\n❯", "WebFetch(https://example.org)\nThinking…"},
		{"claude command and thought", "⎿ $ go test ./...\n✻ Thinking…\n✽ Scurrying…\n❯", "$ go test ./...\nThinking…"},
		{"claude queued input", "❯ Run checks\n  Checking the relay\n  ⎿  $ go test ./internal/relay\n❯ Then build\n  ⎿  Queued · ctrl+enter to send now\n✢ Scurrying…\n❯ Press up to edit queued messages", "$ go test ./internal/relay"},
		{"claude spinner", "❯ Old task\n⏺ Edit(old.go)\n● Finished the edit.\n❯ New task\n✢ Scurrying… (3s · ↓ 96 tokens)\n❯", "Scurrying…"},
		{"claude completion boundary", "⏺ Edit(old.go)\n● Finished the edit.\n✢ Scurrying…\n❯", "Scurrying…"},
		{"claude unlisted tool", "❯ Check\n⏺ WebFetch(https://example.com/changelog)\n✢ Scurrying…\n❯", "WebFetch(https://example.com/changelog)"},
		{"claude mcp tool", "⏺ mcp__github__get_pr(123)\n✢ Scurrying…\n❯", "mcp__github__get_pr(123)"},
		{"claude completed prose", "❯ Check\n⏺ Done with the refactor.\n✢ Scurrying…\n❯", "Scurrying…"},
		{"claude tool and thought", "✻ Thinking…\n⏺ WebFetch(https://example.com)\n✽ Scurrying…\n❯", "WebFetch(https://example.com)\nThinking…"},
		{"prior turn tool", "⏺ WebFetch(https://old.example)\n● All done.\n❯ New task\n✢ Scurrying…\n❯", "Scurrying…"},
		{"agy tool", "> Run checks\n● Running (go test  ./...) (ctrl+o to expand)\n⣽ Running Command: 1…\n>\nesc to cancel", "Running (go test ./...)"},
		{"agy command", "⣽ Running Command: go vet ./...\nRunning Command: 4s…\n>", "Running Command: go vet ./..."},
		{"agy thought", "Thought: Comparing the panes\nRunning Command: 4s…\n>", "Thought: Comparing the panes"},
		{"agy counter", "⣽ Running Command: 4s…\n>", "Running Command: 4s…"},
		{"agy live pane", "○ Thought for 6.4s (User feedback highlights an issue where execution output overwrites messages and internal reasoning is printed below. Reviewing screen capture logic in...)\n● Ran (/home/nick/.local/bin/yardr inbox)\n● Explored 1 file (draft.go)\n● Ran 3 commands (+2 · herdr agent list | grep -i yardmaster; ...)\n○ Running (herdr pane read w6F2:p1 | tail -n 30) (ctrl+o to expand)\n⣽  Running command... 1s\n└ Tip: Use /help to see all commands.\n────────────────────────────────────\n>\n────────────────────────────────────\nesc to cancel                                              auto · Gemini 4 Neon · medium", "Running (herdr pane read w6F2:p1 | tail -n 30)\nThought for 6.4s (User feedback highlights an issue where execution output overwrites messages and internal reasoning i…"},
		{"agy hollow action", "○ Running (go vet ./...) (ctrl+o to expand)\n>\nesc to cancel", "Running (go vet ./...)"},
		{"agy thought alone", "○ Thought for 2.1s (Checking the relay)\n⣽ Running command... 1s\n>\nesc to cancel", "Thought for 2.1s (Checking the relay)"},
		{"agy trailing counter", "⣽  Running command... 1s\n>", "Running command... 1s"},
		{"stale thought idle", "○ Thought for 2.1s (old turn)\n>", ""},
		{"thought stops at prompt", "○ Running (old command)\n> New task\n○ Thinking: checking inputs\nesc to cancel", "Thinking: checking inputs"},
		{"braille thought", "⣽ Thinking: comparing panes\n⣽ Running command... 1s\n>", "Thinking: comparing panes"},
		{"codex action", "› Check the relay\n• Reading draft.go\n• Running go test ./... (3s • esc to interrupt)\n• Working (4s • esc to interrupt)\n› Ask Codex to do anything", "Running go test ./..."},
		{"codex interruptible action", "• Running go test ./... (3s • esc to interrupt)\n› Ask Codex to do anything", "Running go test ./..."},
		{"codex old action", "• Explored old.go\n› Check the relay\n• Working (4s • esc to interrupt)\n› Ask Codex to do anything", "Working"},
		{"codex idle", "• Explored draft.go\n• Editing draft.go…\n› Ask Codex to do anything\n← for agents · ? for shortcuts", ""},
		{"codex new verb", "• Writing notes.md\n• Working (4s • esc to interrupt)\n› ask", "Writing notes.md"},
		{"codex completed prose", "• Done with tests\n• Working (3s • esc to interrupt)\n› ask", "Working"},
		{"codex everything prose", "• Everything passed.\n• Working (3s • esc to interrupt)\n› ask", "Working"},
		{"codex testing complete", "• Testing is complete.\n• Working (4s • esc to interrupt)\n› ask", "Working"},
		{"interrupted boundary", "• Reading old.go\n■ Conversation interrupted\n• Working (4s • esc to interrupt)\n› Ask Codex to do anything", "Working"},
		{"muse tool", "❯ Run the tests\n└ ◆ Run depot test gate in worktree  running    27m 03s\n◇ Thinking (3s · esc to interrupt)\n◆ Queued input · ↑ to edit\n└ Continue\n❯", "Run depot test gate in worktree"},
		{"muse action", "❯ Check the relay\n◆ Double checking (24s · esc to interrupt)\n❯", "Double checking"},
		{"muse fallback", "❯ Run the tests\n◈ Thinking (2s · esc to interrupt)\n❯", "Thinking"},
		{"muse idle", "❯ Run the tests\n◆ Ran command · Run the tests · ✓ · 8.1s · ctrl+o\n◆ The tests passed.\n❯", ""},
		{"grok action", "❯ Run checks\n◆ Thought for 1.0s\n◆ Running go test ./...\n⠙ Checking… 0.1s   3.6s ⇣21.3k [↓][stop]\n│ ❯    │\nShift+Tab:mode │ Ctrl+c:cancel │ Ctrl+.:shortcuts", "Running go test ./..."},
		{"grok thought", "┃  ◆ Thinking…\n┃  Checking how the relay works.\n⠧ Thinking… 0.1s   2.3s ⇣1.44k [stop]\n│ ❯    │", "Thinking…"},
		{"grok fallback", "⠙ Checking the relay… 0.1s   3.6s ⇣21.3k [stop]\n│ ❯    │", "Checking the relay…"},
		{"grok idle", "◆ Running go test ./...\nWorked for 1.5s\n│ ❯    │\nShift+Tab:mode │ Ctrl+.:shortcuts", ""},
		{"styled fallback", "\x1b[1m• \x1b[2mWorking\x1b[0m (3s • esc to interrupt)\n› Ask\n  ← for agents · ? for shortcuts", "Working"},
		{"bare fallback", "Working", "Working"},
		{"timed fallback", "• Working (3s)", "Working"},
		{"thinking fallback", "✻ Thinking…\n\n   \n", "Thinking…"},
		{"generic fallback", "⣾  Generating...\n> \nesc to cancel", "Generating..."},
		{"reading fallback", "  Reading files…\n› ask\n", "Reading files…"},
		{"unicode bound", "⏺ Read(" + strings.Repeat("я", draftLineMax) + ")\n✢ Scurrying…", "Read(" + strings.Repeat("я", draftLineMax-len("Read(")-1) + "…"},
		{"prompts and footers", "› Reading the changelog...\n❯ Thinking about the last release…\n> Generating...\nesc to cancel\n? for shortcuts", ""},
		{"completed answer", "⏺ Write(notes.md)\n✢ Scurrying…\n● Writing release notes... done\n❯", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := lastLine(tc.screen); got != tc.want {
				t.Errorf("lastLine = %q, want %q", got, tc.want)
			}
		})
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
	y.Result("SessionScreen", map[string]string{"screen": "• Reading draft.go\n• Working (3s • esc to interrupt)\n› ask\n"})
	r := &Relay{cfg: &config.Config{Bot: config.Bot{ChatID: 5, UserID: 5}}, bot: bot, log: slog.New(slog.NewTextHandler(io.Discard, nil)), now: time.Now}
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
	if d["text"] != "Reading draft.go" || d["can_stop"] != true || d["chat_id"] != 5.0 || d["message_thread_id"] != 9.0 || id < 1 || id > maxDraftID {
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
	r.status.refresh(ctx, 9, []string{"new ask"}, false)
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

// A reply settling one of two turns in flight rotates the draft id: the
// sendMessage retires the active draft, so the queued turn needs a fresh one.
func TestDraftRotatesOnReplyWithQueuedTurn(t *testing.T) {
	ctx := t.Context()
	fake, bot := testutil.NewTelegram(t)
	y := testutil.NewYard(t)
	y.Result("SessionScreen", map[string]string{"screen": "• Working (3s • esc to interrupt)\n› ask\n"})
	r := &Relay{cfg: &config.Config{Bot: config.Bot{ChatID: 5, UserID: 5}}, bot: bot, log: slog.New(slog.NewTextHandler(io.Discard, nil)), now: time.Now}
	r.reads = &ReadStates{r: r}
	r.status = &StatusPin{r: r, yard: y.Client(t, "nick"), flights: map[int64][]flight{}, last: map[int64]string{}}
	r.drafts = &drafts{r: r, every: 10 * time.Millisecond, ctx: ctx, live: map[int64]draftRun{}}
	r.status.landed(Route{Conversation: "c", Crew: "neon"}, 9, 100, 1, "hi")
	r.status.landed(Route{Conversation: "c", Crew: "neon"}, 9, 101, 2, "again")
	testutil.Wait(t, "first draft", func() bool { return len(fake.Called("sendMessageDraft")) >= 1 })
	id := lastDraft(fake)["draft_id"]
	r.status.answered("c", 100)
	testutil.Wait(t, "draft id rotates", func() bool {
		for _, c := range fake.Called("sendMessageDraft") {
			if c.Body["draft_id"] != id {
				return true
			}
		}
		return false
	})
	r.status.answered("c", 101) // the last reply ends the stream
	time.Sleep(30 * time.Millisecond)
	n := len(fake.Called("sendMessageDraft"))
	time.Sleep(60 * time.Millisecond)
	if got := len(fake.Called("sendMessageDraft")); got != n {
		t.Fatalf("drafts continued after the last reply: %d -> %d", n, got)
	}
}

func lastDraft(f *testutil.Telegram) map[string]any {
	c := f.Called("sendMessageDraft")
	return c[len(c)-1].Body
}
