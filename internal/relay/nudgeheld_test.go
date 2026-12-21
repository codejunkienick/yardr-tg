package relay

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

func TestNudgeHeldDelivery(t *testing.T) {
	tr, ctx := newTestRelay(t, false), t.Context()
	tr.r.cfg.Yardr = config.Yardr{Bin: "/yardr", Home: "/yard", Operator: "nick"}
	tr.r.cfg.Topic = []config.Topic{{Name: "crew topic", Crew: "c"}}
	if err := tr.st.RecordTopic(ctx, "crew topic", 42, "c", tr.now); err != nil {
		t.Fatal(err)
	}
	e := yard.Event{Seq: 5, Kind: "nudge_held", Data: []byte(`{"crew":"c","pane":"<p>","reason":"text & more","recovery":"refused","future":true}`)}
	tr.r.handleEvent(ctx, e)
	tr.r.handleEvent(ctx, e)
	if _, err := tr.st.RunGC(ctx, tr.now.Add(store.DeliveryTTL+time.Hour)); err != nil {
		t.Fatal(err)
	}
	tr.r.handleEvent(ctx, e)
	e.Seq++
	e.Data = []byte(`{"crew":"unserved"}`)
	tr.r.handleEvent(ctx, e)
	e.Seq++
	e.Data = []byte(`{"crew":"c","user":"other"}`)
	tr.r.handleEvent(ctx, e)
	calls := tr.tg.Called("sendMessage")
	if len(calls) != 1 || calls[0].Body["message_thread_id"] != float64(42) || calls[0].Body["parse_mode"] != "HTML" ||
		!strings.Contains(calls[0].Params.Text, "<b>c</b>") || !strings.Contains(calls[0].Params.Text, "<code>&lt;p&gt;</code>: text &amp; more") {
		t.Fatalf("sendMessage calls = %+v", calls)
	}
	if kb := tr.tg.Last().Keyboard; len(kb) != 1 || len(kb[0]) != 2 ||
		kb[0][0].CallbackData != "nh:c:5:clear" || kb[0][1].CallbackData != "nh:c:5:dismiss" {
		t.Fatalf("keyboard = %+v", kb)
	}
	held := []string{`{"crew":"c","reason":"dialog"}`, `{"crew":"c","reason":"not_logged_in"}`,
		`{"crew":"c","reason":"the agent is at a dialog, so a nudge is not typed there: its Enter would answer the dialog. It is typed once the dialog is gone. Answer it in its pane"}`, `{"crew":"c","reason":"deploy window closed","gate":"pre_nudge_gate"}`}
	for _, d := range held {
		e.Seq++
		e.Data = []byte(d)
		tr.r.handleEvent(ctx, e)
		if kb := tr.tg.Last().Keyboard; len(kb) != 0 {
			t.Fatalf("held keyboard = %+v", kb)
		}
	}
}

func TestNudgeHeldCallback(t *testing.T) {
	for _, tc := range []struct {
		name, action, result string
		run, fail            bool
	}{
		{"crew", "clear", "✓ Hold lifted.", false, false},
		{"crew fallback", "clear", "✓ Hold lifted.", true, false},
		{"rpc", "clear", "✓ Hold lifted.", false, false},
		{"absent", "clear", "No hold remained.", false, false},
		{"missing", "clear", "Could not confirm hold release.", false, false},
		{"refusal", "clear", "Could not confirm hold release.", false, false},
		{"legacy", "clear", "✓ Draft cleared & delivered.", true, false},
		{"clear", "clear", "✓ Draft cleared & delivered.", true, false},
		{"dismiss", "dismiss", "Dismissed.", false, false},
		{"failed clear", "clear", "Could not confirm draft clearance and delivery.", true, true},
		{"unpaired", "clear", "", false, false},
		{"unserved", "clear", "This alert is no longer actionable.", false, false},
		{"wrong message", "clear", "This alert is no longer actionable.", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr, ctx := newTestRelay(t, true), t.Context()
			tr.r.cfg.Yardr = config.Yardr{Bin: "/yardr", Home: "/yard", Operator: "nick"}
			e := yard.Event{Seq: 5, Kind: "nudge_held", Data: []byte(`{"crew":"c","pane":"p","reason":"draft"}`)}
			switch tc.name {
			case "crew", "crew fallback":
				e.Kind, e.Data = "session_stalled", []byte(`{"crew":"c","what":"mail","pane":"p"}`)
				if tc.name == "crew" {
					tr.r.cfg.Yardr.Bin = ""
					tr.yard.Result("ClearNudgeHold", true)
				}
			case "rpc":
				e.Kind, e.Bead, e.Data = "session_stalled", "b", []byte(`{"session":"s1","what":"mail"}`)
				tr.yard.Result("GetSession", `{"id":"s1","bead":"b","handle":{"nudge_stalled_at":"2026-12-11T12:00:00Z"}}`)
				tr.yard.Result("ClearNudgeHold", true)
			case "legacy", "absent", "refusal", "missing":
				e.Data = []byte(`{"crew":"c","session":"s1"}`)
				if tc.name == "refusal" {
					tr.yard.Refuse("ClearNudgeHold", "error")
				} else if tc.name == "missing" {
					tr.yard.Result("ClearNudgeHold", nil)
				} else if tc.name == "absent" {
					tr.yard.Result("ClearNudgeHold", false)
				}
			}
			tr.r.handleEvent(ctx, e)
			m := tr.tg.Last()
			if e.Kind == "session_stalled" && (len(m.Keyboard) == 0 || m.Keyboard[0][0].Text != "Lift hold") {
				t.Fatal("missing lift button")
			}
			q := &tg.CallbackQuery{ID: "tap", From: tg.User{ID: 5}, Data: strings.TrimSuffix(m.Keyboard[0][0].CallbackData, "clear") + tc.action,
				Message: &tg.Message{MessageID: m.ID, Date: 1, Chat: tg.Chat{ID: 5, Type: "private"}, Text: "Held."}}
			switch tc.name {
			case "unpaired":
				q.From.ID++
			case "unserved":
				tr.r.cfg.Crew = "other"
			case "wrong message":
				q.Message.MessageID++
			}
			runs := 0
			tr.r.runNudge = func(ctx context.Context, bin string, args ...string) error {
				runs++
				want := []string{"--home", "/yard", "--actor", "nick", "session", "nudge", "c", "--clear"}
				deadline, ok := ctx.Deadline()
				if bin != "/yardr" || !slices.Equal(args, want) || !ok || time.Until(deadline) > 35*time.Second || time.Until(deadline) < 30*time.Second {
					t.Fatalf("nudge command = %q %q, deadline = %v", bin, args, deadline)
				}
				if tc.fail {
					return errors.New("secret command output")
				}
				return nil
			}
			tr.r.callback(ctx, 6, q)
			tr.r.callback(ctx, 7, q)
			if (tc.run && runs != 1) || (!tc.run && runs != 0) {
				t.Fatalf("runner calls = %d", runs)
			}
			rpc := e.Kind == "session_stalled" || strings.Contains(string(e.Data), `"session"`)
			target := `["s1"]`
			if strings.HasPrefix(tc.name, "crew") {
				target = `["c"]`
			}
			if calls := tr.yard.Called("ClearNudgeHold"); (rpc && (len(calls) != 1 || calls[0].Raw != target)) || (!rpc && len(calls) != 0) {
				t.Fatal("unexpected hold release")
			}
			wantEdit := rpc || tc.run || tc.action == "dismiss"
			if got := tr.tg.Message(m.ID); wantEdit && (got.Text != "Held.\n\n"+tc.result || len(got.Keyboard) != 0) {
				t.Fatalf("edited message = %+v", got)
			}
			if edits, answers := tr.tg.Called("editMessageText"), tr.tg.Answers(); (len(edits) == 1) != wantEdit ||
				len(edits) > 1 || len(answers) != 2 || answers[0] != tc.result {
				t.Fatalf("edits = %d, answers = %q", len(edits), answers)
			}
		})
	}
}

func TestNudgeHeldPaneTail(t *testing.T) {
	tail := "l1\nl2\n\n───\n\x1b[32ml3\x1b[0m\nl4 & <l5>\nl6\nl7\n" + strings.Repeat("x", 500)
	want := "<pre>…" + strings.Repeat("x", 449) + "</pre>"
	long := strings.Repeat("b", 100)
	kept := strings.Repeat(long+"\n", 5) + "› draft"
	keptWant := "<pre>" + strings.Repeat(long+"\n", 4) + "› draft</pre>"
	for _, tc := range []struct{ name, screen, refuse, want string }{
		{"tail", tail, "", want},
		{"newest kept", kept, "", keptWant},
		{"head clamp", strings.Repeat("x", 500), "", want},
		{"indented and rounded borders", "  ───\n\t──\n╭───╮\nhi\n╰───╯\n", "", "<pre>hi</pre>"},
		{"border only", "╭───╮\n╰───╯\n", "", ""},
		{"error", "", "boom", ""},
		{"blank", "───\n\n", "", ""},
		{"secret", "› draft\nBOT_TOKEN=SYNTHETIC_VALUE\n", "", ""},
		{"secret above tail", "Authorization: Bearer SYNTHETIC\nl1\nl2\nl3\nl4\nl5\nl6\nl7\n", "", ""},
		{"bot url", "curl https://api.telegram.org/bot123:secret/sendMessage\n› draft\n", "", ""},
		{"other bot url", "curl https://api.telegram.org/bot987654:SYNTHETIC_SECRET_VALUE_ABC/sendMessage\n", "", ""},
		{"bare token", "› draft\n123:secret\n", "", ""},
		{"wrap key", "OPENAI_API_\nKEY=SYNTHETIC_VAL\n", "", ""},
		{"wrap val", "OPENAI_API_KEY=\nSYNTHETIC_VAL\n", "", ""},
		{"wrap token", "› draft\n123:sec\nret\n", "", ""},
		{"unterminated escape", "\x1b[ Bearer abcdefghij\n› draft\n", "", ""},
		{"token prose", "token expired\nask\n", "", "<pre>token expired\nask</pre>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr, ctx := newTestRelay(t, true), t.Context()
			tr.r.cfg.Yardr = config.Yardr{Bin: "/yardr", Home: "/yard", Operator: "nick"}
			if tc.refuse != "" {
				tr.yard.Refuse("SessionScreen", tc.refuse)
			} else {
				tr.yard.Result("SessionScreen", map[string]string{"screen": tc.screen})
			}
			tr.r.handleEvent(ctx, yard.Event{Seq: 5, Kind: "nudge_held", Data: []byte(`{"crew":"c","pane":"p","reason":"draft"}`)})
			calls := tr.tg.Called("sendMessage")
			if len(calls) != 1 {
				t.Fatalf("sendMessage calls = %d", len(calls))
			}
			got := calls[0].Params.Text
			if bad := tc.want == "" && strings.Contains(got, "<pre>") || tc.want != "" &&
				(!strings.Contains(got, tc.want) || strings.Contains(got, "───") || strings.Contains(got, "\x1b")); bad {
				t.Fatalf("alert text = %q", got)
			}
		})
	}
}

func TestNudgeAutoSettle(t *testing.T) {
	for _, tc := range []struct{ kind, target, other, slot string }{
		{"session_unstalled", `"crew":"c"`, `"crew":"x"`, "c"},
		{"nudge_hold_lifted", `"session":"s1"`, `"session":"s2"`, beadHold},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			tr, ctx := newTestRelay(t, true), t.Context()
			tr.r.cfg.Yardr = config.Yardr{Home: "/yard", Operator: "nick"}
			tr.yard.Result("GetSession", `{"id":"s1","bead":"b","handle":{"nudge_stalled_at":"2026-12-11T12:00:00Z"}}`)
			send := func(seq uint64, kind, fields string) {
				tr.r.handleEvent(ctx, yard.Event{Seq: seq, Kind: kind, Bead: "b", Data: []byte("{" + fields + "}")})
			}
			send(5, "session_stalled", tc.target+`,"what":"mail"`)
			m := tr.tg.Last()
			send(6, "session_stalled", tc.target+`,"what":"mail","reason":"dialog"`)
			send(9, "session_stalled", tc.target+`,"what":"mail"`)
			newer := tr.tg.Last()
			tr.r.cfg.Yardr.Operator = ""
			send(10, tc.kind, tc.target)
			tr.r.cfg.Yardr.Operator = "nick"
			send(4, tc.kind, tc.target)
			send(5, tc.kind, tc.target)
			send(10, tc.kind, tc.other)
			send(10, tc.kind, tc.target+`,"user":"other"`)
			if len(tr.tg.Called("editMessageReplyMarkup")) != 0 || len(m.Keyboard) == 0 {
				t.Fatal("expected open alert")
			}
			send(8, tc.kind, tc.target)
			send(8, tc.kind, tc.target)
			d, ok, err := tr.st.Delivery(ctx, NudgeHeldKeyPrefix+tc.slot+":5:resolved")
			if err != nil || !ok || d.Status != store.DeliverySent || len(tr.tg.Message(m.ID).Keyboard) != 0 || len(tr.tg.Called("editMessageReplyMarkup")) != 1 {
				t.Fatal("expected only the older alert to settle once")
			}
			tap := func(id int64, data string) {
				tr.r.nudgeHeldTap(ctx, &tg.CallbackQuery{ID: "tap", Data: data,
					Message: &tg.Message{MessageID: id, Date: 1, Text: "Held."}})
			}
			tap(m.ID, m.Keyboard[0][0].CallbackData)
			if !slices.Equal(tr.tg.Answers(), []string{"This alert is no longer actionable."}) || len(tr.yard.Called("ClearNudgeHold")) != 0 {
				t.Fatal("late tap was actionable")
			}
			tr.yard.Result("ClearNudgeHold", true)
			var wg sync.WaitGroup
			wg.Go(func() { tap(newer.ID, newer.Keyboard[0][0].CallbackData) })
			wg.Go(func() { send(10, tc.kind, tc.target) })
			wg.Wait()
			manual := len(tr.tg.Called("editMessageText"))
			if manual+len(tr.tg.Called("editMessageReplyMarkup")) != 2 || len(tr.yard.Called("ClearNudgeHold")) != manual {
				t.Fatal("expected one winner for concurrent tap and lift")
			}
		})
	}
}
