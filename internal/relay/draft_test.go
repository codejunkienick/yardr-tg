package relay

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"yardr-tg/internal/store"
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
		{"claude ran prose boundary", "⏺ Edit(old.go)\n● Ran all tests successfully.\n✢ Scurrying…\n❯", "Scurrying…"},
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
		{"agy singular steps", "● Ran 1 command (go test ./...)\n● Explored 2 files (a.go, b.go)\n○ Running (go vet ./...) (ctrl+o to expand)\n>\nesc to cancel", "Running (go vet ./...)"},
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
		{"codex testing passed prose", "• Testing passed.\n• Working (4s • esc to interrupt)\n› ask", "Working"},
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
		{"wrapped prompt", "❯ Summarize\n  Reading the changelog...\n? for shortcuts", ""},
		{"codex answer bullet", "• Writing release notes... done\n• Working (4s • esc to interrupt)\n› ask", "Working"},
		{"codex answer only", "› Write notes\n• Writing release notes... done\n› ask", ""},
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
// draft; a stop tap interrupts the crew, settles only the stopped turn
// (including ReadDone in SQLite), and rotates any queued turn.
func TestDraftStreamStopsAndInterrupts(t *testing.T) {
	tr := newTestRelay(t, true)
	ctx := t.Context()
	tr.yard.Result("SessionScreen", map[string]string{"screen": "• Reading draft.go\n• Working (3s • esc to interrupt)\n› ask\n"})
	// the stopped turn's reply lands while the interrupt is in flight
	tr.yard.Handle("InterruptSession", func(w http.ResponseWriter, _ *http.Request) {
		tr.r.TurnSent("c", 100)
		testutil.JSON(w, 200, map[string]any{"result": map[string]any{"sent": true}})
	})

	rt := Route{Conversation: "c", Crew: "neon"}
	tr.r.aware.OnStreamEvent("crew_status", 1, event{Crew: "neon", Status: "working"})
	tr.r.aware.Landed(ctx, rt, 9, 100, 1, "hi")
	tr.r.aware.Landed(ctx, rt, 9, 101, 2, "again")
	testutil.Wait(t, "two drafts", func() bool { return len(tr.tg.Called("sendRichMessageDraft")) >= 2 })
	d := tr.tg.Called("sendRichMessageDraft")[0].Body
	id, _ := d["draft_id"].(float64)
	if trailOf(d) != "Reading draft.go" || d["rich_message"].(map[string]any)["blocks"].([]any)[0].(map[string]any)["is_completed"] != false || d["can_stop"] != true || d["chat_id"] != 5.0 || d["message_thread_id"] != 9.0 || id < 1 || id > maxDraftID {
		t.Fatalf("draft %+v", d)
	}
	for _, u := range []*tg.Update{stopUpdate(t, 6, int(id)), stopUpdate(t, 5, int(id)+1), stopUpdate(t, 5, 0)} {
		tr.r.handle(ctx, u)
	}
	if len(tr.yard.Called("InterruptSession")) != 0 {
		t.Fatal("interrupted on an unauthorised stop")
	}
	tr.r.handle(ctx, stopUpdate(t, 5, int(id)))
	if c := tr.yard.Called("InterruptSession"); len(c) != 1 || c[0].Body["session"] != "neon" {
		t.Fatalf("interrupt %+v", c)
	}
	testutil.Wait(t, "queued turn rotates", func() bool { return lastDraft(tr.tg)["draft_id"] != id })
	n := len(tr.tg.Called("sendRichMessageDraft"))
	testutil.Wait(t, "queued turn streams", func() bool { return len(tr.tg.Called("sendRichMessageDraft")) > n+1 })
	tr.r.status.pin = func(context.Context, string, int64, string) error { t.Error("pin edited during a turn"); return nil }
	tr.r.status.lastPending[9] = 1 // the pin already shows the live count
	tr.r.status.refresh(ctx, 9, []string{"new ask"}, false)
	tr.r.status.pin = nil
	// Lone stop without concurrent reply interrupts, frees topic, and marks SQLite ReadDone.
	tr.yard.Result("InterruptSession", map[string]any{"sent": true})
	cur, _ := lastDraft(tr.tg)["draft_id"].(float64)
	tr.r.handle(ctx, stopUpdate(t, 5, int(cur)))
	busy, _ := tr.r.aware.ThreadState(9)
	if row, ok, _ := tr.st.ReadStateOf(ctx, 101); busy || !ok || row.State != store.ReadDone {
		t.Fatalf("after lone stop busy=%v state=%+v %v, want idle ReadDone", busy, row, ok)
	}
	tr.r.aware.Landed(ctx, rt, 9, 102, 3, "next")
	testutil.Wait(t, "next turn gets a new id", func() bool {
		id2, _ := lastDraft(tr.tg)["draft_id"].(float64)
		return id2 != cur && id2 >= 1 && id2 <= maxDraftID
	})
	tr.r.TurnSent("c", 0) // a send without reply_to ends the stream
	assertNoMoreDrafts(t, tr.tg)
}

// A reply settling one of two turns in flight rotates the draft id.
func TestDraftRotatesOnReplyWithQueuedTurn(t *testing.T) {
	tr := newTestRelay(t, true)
	ctx := t.Context()
	tr.yard.Result("SessionScreen", map[string]string{"screen": "• Working (3s • esc to interrupt)\n› ask\n"})
	rt := Route{Conversation: "c", Crew: "neon"}
	tr.r.aware.Landed(ctx, rt, 9, 100, 1, "hi")
	tr.r.aware.Landed(ctx, rt, 9, 101, 2, "again")
	testutil.Wait(t, "first draft", func() bool { return len(tr.tg.Called("sendRichMessageDraft")) >= 1 })
	id := lastDraft(tr.tg)["draft_id"]
	tr.r.TurnSent("c", 100)
	testutil.Wait(t, "draft id rotates", func() bool {
		for _, c := range tr.tg.Called("sendRichMessageDraft") {
			if c.Body["draft_id"] != id {
				return true
			}
		}
		return false
	})
	tr.r.TurnSent("c", 101)
	assertNoMoreDrafts(t, tr.tg)
}

// Concurrent Landed + OnSend/OnReact under -race keeps SQLite and live turn
// state in agreement, never leaks an orphan draft stream, and preserves
// nonexistent-ID fallback sends.
func TestAwarenessConcurrentLandedAndSettleNoOrphanDraft(t *testing.T) {
	tr, ctx := newTestRelay(t, true), t.Context()
	tr.yard.Handle("SessionScreen", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(15 * time.Millisecond):
		}
		testutil.JSON(w, 200, map[string]any{"result": map[string]string{"screen": "Working\n"}})
	})
	rt := Route{Conversation: "c", Crew: "neon"}
	for i := int64(1); i <= 30; i++ {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); tr.r.aware.Landed(ctx, rt, 9, i, uint64(i), "msg") }()
		go func() {
			defer wg.Done()
			if i%2 == 0 {
				tr.r.aware.OnReact(i)
			} else {
				tr.r.TurnSent("c", i)
			}
		}()
		wg.Wait()
		row, ok, _ := tr.st.ReadStateOf(ctx, i)
		busy, _ := tr.r.aware.ThreadState(9)
		if i%2 != 0 {
			if !ok || (row.State == store.ReadDone && busy) || (row.State != store.ReadDone && !busy) {
				t.Fatalf("send race mid=%d row=%+v %v busy=%v", i, row, ok, busy)
			}
			if row.State != store.ReadDone {
				tr.r.TurnSent("c", i)
			}
		} else if !ok || row.State != store.ReadDone || busy {
			t.Fatalf("react race mid=%d row=%+v %v busy=%v, want ReadDone and idle", i, row, ok, busy)
		}
	}
	// Already-ReadDone row never starts a draft, while a nonexistent reply_to does not pre-settle.
	tr.st.Land(ctx, store.ReadState{MessageID: 200, ConversationID: "c", ThreadID: 9, Seq: 200, Crew: "neon"}, tr.now)
	tr.r.TurnSent("c", 200)
	tr.r.aware.Landed(ctx, rt, 9, 200, 200, "already answered")
	if busy, _ := tr.r.aware.ThreadState(9); busy {
		t.Fatal("Landed started draft for ReadDone row")
	}
	tr.r.TurnSent("c", 201)
	tr.r.aware.Landed(ctx, rt, 9, 201, 201, "future")
	if busy, _ := tr.r.aware.ThreadState(9); !busy {
		t.Fatal("TurnSent with nonexistent id pre-settled future turn")
	}
	tr.r.TurnSent("c", 201)
	if active := tr.r.aware.ActiveThreads(); len(active) != 0 {
		t.Fatalf("threads left active: %v", active)
	}
	assertNoMoreDrafts(t, tr.tg)
}

// Answering a queued turn while Stop is interrupting the head rotates the
// draft; once the interrupt succeeds and empties the queue, the replacement
// stream must stop too.
func TestDraftStopCancelsRotatedStreamOnEmptyQueue(t *testing.T) {
	tr, ctx := newTestRelay(t, true), t.Context()
	tr.r.aware.draftEvery = 20 * time.Millisecond
	tr.yard.Result("SessionScreen", map[string]string{"screen": "Working\n"})
	rt := Route{Conversation: "c", Crew: "neon"}
	tr.r.aware.Landed(ctx, rt, 9, 100, 1, "first")
	tr.r.aware.Landed(ctx, rt, 9, 101, 2, "second")
	testutil.Wait(t, "first draft", func() bool { return len(tr.tg.Called("sendRichMessageDraft")) >= 1 })
	id1, _ := lastDraft(tr.tg)["draft_id"].(float64)
	tr.yard.Handle("InterruptSession", func(w http.ResponseWriter, _ *http.Request) {
		tr.r.TurnSent("c", 101)
		testutil.Wait(t, "rotated draft", func() bool { return lastDraft(tr.tg)["draft_id"] != id1 })
		testutil.JSON(w, 200, map[string]any{"result": map[string]any{"sent": true}})
	})
	tr.r.handle(ctx, stopUpdate(t, 5, int(id1)))
	for _, mid := range []int64{100, 101} {
		if row, ok, _ := tr.st.ReadStateOf(ctx, mid); !ok || row.State != store.ReadDone {
			t.Fatalf("mid=%d row=%+v %v, want ReadDone", mid, row, ok)
		}
	}
	if active := tr.r.aware.ActiveThreads(); len(active) != 0 {
		t.Fatalf("threads left active: %v", active)
	}
	assertNoMoreDrafts(t, tr.tg)
}

// Restore serialized with concurrent TurnSent never reinstalls an answered
// turn, so a subsequent Landed + Stop settles the new message cleanly.
func TestRestoreSerializedWithConcurrentTurnSent(t *testing.T) {
	tr, ctx := newTestRelay(t, true), t.Context()
	tr.r.aware.draftEvery = 20 * time.Millisecond
	tr.yard.Result("SessionScreen", map[string]string{"screen": "Working\n"})
	tr.yard.Result("InterruptSession", map[string]any{"sent": true})
	rt := Route{Conversation: "c", Crew: "neon"}
	for i := int64(300); i < 325; i++ {
		tr.st.Land(ctx, store.ReadState{MessageID: i, ConversationID: "c", ThreadID: 9, Seq: i, Crew: "neon"}, tr.now)
		fresh := newAwareness(tr.r, tr.r.aware.yard)
		fresh.draftEvery, fresh.ctx = 20*time.Millisecond, ctx
		tr.r.aware = fresh
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); fresh.Restore(ctx) }()
		go func() { defer wg.Done(); tr.r.TurnSent("c", i) }()
		wg.Wait()
		if row, ok, _ := tr.st.ReadStateOf(ctx, i); !ok || row.State != store.ReadDone {
			t.Fatalf("mid=%d row=%+v %v, want ReadDone", i, row, ok)
		}
		if active := fresh.ActiveThreads(); len(active) != 0 {
			t.Fatalf("mid=%d reinstalled after TurnSent: %v", i, active)
		}
	}
	tr.r.aware.Landed(ctx, rt, 9, 400, 400, "fresh")
	testutil.Wait(t, "fresh draft", func() bool { return len(tr.tg.Called("sendRichMessageDraft")) >= 1 })
	id, _ := lastDraft(tr.tg)["draft_id"].(float64)
	tr.r.handle(ctx, stopUpdate(t, 5, int(id)))
	if row, ok, _ := tr.st.ReadStateOf(ctx, 400); !ok || row.State != store.ReadDone {
		t.Fatalf("stopped fresh mid=400 row=%+v %v, want ReadDone", row, ok)
	}
	assertNoMoreDrafts(t, tr.tg)
}

// Idle clears can_stop at once (not next tick), working re-arms it, and
// crew_stopped ends the draft.
func TestDraftCanStopFollowsCrewStatus(t *testing.T) {
	tr, ctx := newTestRelay(t, true), t.Context()
	tr.r.aware.draftEvery = time.Hour
	for i, step := range []struct{ kind, status string }{{"crew_status", "working"}, {"crew_status", "idle"}, {"crew_status", "working"}} {
		tr.r.aware.OnStreamEvent(step.kind, uint64(i+1), event{Crew: "neon", Status: step.status})
		if i == 0 {
			tr.r.aware.Landed(ctx, Route{Conversation: "c", Crew: "neon"}, 9, 100, 4, "hi")
		}
		testutil.Wait(t, "draft", func() bool { return len(tr.tg.Called("sendRichMessageDraft")) > i })
		if got := tr.tg.Called("sendRichMessageDraft")[i].Body["can_stop"]; got != (step.status == "working") {
			t.Fatalf("step %d can_stop = %v", i, got)
		}
	}
	tr.r.aware.OnStreamEvent("crew_stopped", 9, event{Crew: "neon"})
	assertNoMoreDrafts(t, tr.tg)
}

// A react settling the last turn waits for an in-flight draft tick so the
// drop lands after the tick completes instead of re-arming CanStop after it.
func TestReactWaitsForInflightDraft(t *testing.T) {
	tr, ctx := newTestRelay(t, true), t.Context()
	tr.yard.Result("SessionScreen", map[string]string{"screen": "Working\n"})
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	tr.tg.Reply = func(_ http.ResponseWriter, c testutil.Call) bool {
		if c.Method == "sendRichMessageDraft" {
			once.Do(func() { close(entered) })
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return false
	}
	tr.r.aware.Landed(ctx, Route{Conversation: "c", Crew: "neon"}, 9, 100, 1, "hi")
	<-entered
	reacted := make(chan struct{})
	go func() { tr.r.aware.OnReact(100); close(reacted) }()
	select {
	case <-reacted:
		t.Fatal("react settled while a draft tick was in flight")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	<-reacted
	assertNoMoreDrafts(t, tr.tg)
}

func assertNoMoreDrafts(t *testing.T, f *testutil.Telegram) {
	t.Helper()
	time.Sleep(30 * time.Millisecond)
	n := len(f.Called("sendRichMessageDraft"))
	time.Sleep(50 * time.Millisecond)
	if got := len(f.Called("sendRichMessageDraft")); got != n {
		t.Fatalf("drafts continued: %d -> %d", n, got)
	}
}

func lastDraft(f *testutil.Telegram) map[string]any {
	c := f.Called("sendRichMessageDraft")
	return c[len(c)-1].Body
}

func trailOf(d map[string]any) string {
	return d["rich_message"].(map[string]any)["blocks"].([]any)[0].(map[string]any)["text"].(string)
}

// The thinking block keeps the last five distinct rows across ticks, URLs
// scrubbed, and a chat that refuses sendRichMessageDraft falls back to text.
func TestDraftTrailAndPlainFallback(t *testing.T) {
	if got := addTrail(addTrail(nil, "A\nA"), "A"); len(got) != 1 {
		t.Fatalf("consecutive dupes kept: %v", got)
	}
	if got := addTrail(addTrail(addTrail(nil, "x"), "A\nB"), "A\nB"); len(got) != 3 || got[2] != "B" {
		t.Fatalf("unchanged batch re-added: %v", got)
	}
	var tr []string
	for _, l := range []string{"1", "2", "3", "4", "5", "WebFetch(https://x.example/?k=s)"} {
		tr = addTrail(tr, l)
	}
	if len(tr) != 5 || tr[4] != "WebFetch(…)" || tr[0] != "2" {
		t.Fatalf("trail %v", tr)
	}
	r := newTestRelay(t, true)
	r.yard.Result("SessionScreen", map[string]string{"screen": "⏺ Read(a.go)\n✢ Scurrying…\n❯"})
	r.tg.Reply = func(w http.ResponseWriter, c testutil.Call) bool {
		if c.Method == "sendRichMessageDraft" {
			testutil.JSON(w, 400, map[string]any{"ok": false, "error_code": 400, "description": "Bad Request: method not supported"})
			return true
		}
		return false
	}
	r.r.aware.OnStreamEvent("crew_status", 1, event{Crew: "neon", Status: "working"})
	r.r.aware.Landed(t.Context(), Route{Conversation: "c", Crew: "neon"}, 9, 100, 1, "hi")
	testutil.Wait(t, "plain draft", func() bool { return len(r.tg.Called("sendMessageDraft")) >= 2 })
	if d := r.tg.Called("sendMessageDraft")[1].Body; d["text"] != "Read(a.go)" || d["can_stop"] != true || len(r.tg.Called("sendRichMessageDraft")) != 1 {
		t.Fatalf("fallback %v, rich calls %d", d, len(r.tg.Called("sendRichMessageDraft")))
	}
}
