package relay

import (
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"yardr-tg/internal/cards"
	"yardr-tg/internal/config"
	"yardr-tg/internal/hubs"
	"yardr-tg/internal/i18n"
	"yardr-tg/internal/store"
	"yardr-tg/internal/testutil"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

type durEnv struct {
	r     *Relay
	tg    *testutil.Telegram
	yard  *testutil.Yard
	hooks []string
	acts  []yard.CardAction
	open  func()
	sql   func(string)
	cur   func() int64
	seed  func(kind string, upd, mid int64, id, text string) tg.Update
}

func newDurEnv(t *testing.T) *durEnv {
	t.Helper()
	ctx, dbPath := t.Context(), filepath.Join(t.TempDir(), "bridge.db")
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := sql.Open("sqlite", dbPath)
	must(err)
	t.Cleanup(func() { _ = db.Close() })
	fakeTG, bot := testutil.NewTelegram(t)
	e := &durEnv{tg: fakeTG, yard: testutil.NewYard(t)}
	e.yard.Result("Mail", `{}`)
	turn, rev := 1, "r1"
	e.yard.Handle("GetCard", func(w http.ResponseWriter, req *http.Request) {
		var body struct{ ID string }
		_ = json.NewDecoder(req.Body).Decode(&body)
		card := `{"id":"ask:yt-1:1","kind":"ask","state":"open","turn":1,"bead":"yt-1","ask":1,"to":"nick","title":"Ship?","options":[{"label":"Yes"},{"label":"No"}],"actions":[{"action":"pick","label":"Pick","options":[{"number":1,"label":"Yes"},{"number":2,"label":"No"}]}]}`
		if body.ID == "bead:b-1" {
			card = `{"id":"bead:b-1","kind":"bead","state":"open","bead":"b-1","revision":"` + rev + `","to":"nick","title":"Ship","actions":[{"action":"move","label":"Move","moves":[{"number":1,"outcome":"done","label":"Done"}]}]}`
		}
		testutil.JSON(w, 200, map[string]any{"result": json.RawMessage(card)})
	})
	e.yard.Handle("ActCard", func(w http.ResponseWriter, req *http.Request) {
		var body struct{ Req json.RawMessage }
		var a yard.CardAction
		var fields map[string]any
		_ = json.NewDecoder(req.Body).Decode(&body)
		_ = json.Unmarshal(body.Req, &a)
		_ = json.Unmarshal(body.Req, &fields)
		switch _, bad := fields["idempotency_key"]; {
		case bad:
			testutil.JSON(w, 200, testutil.Refusal("error", "unexpected idempotency_key"))
		case a.ID == "bead:b-1" && a.Revision != rev, a.ID != "bead:b-1" && (a.Turn == nil || *a.Turn != turn):
			testutil.JSON(w, 409, testutil.Refusal("conflict", "stale guard"))
		default:
			e.acts = append(e.acts, a)
			rev, turn = map[string]string{"r1": "r2", "r2": "r3"}[rev], turn+1
			testutil.JSON(w, 200, map[string]any{"result": map[string]any{"id": a.ID, "action": a.Action, "state": "answered", "turn": turn}})
		}
	})
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var b yard.Inbound
		_ = json.NewDecoder(req.Body).Decode(&b)
		e.hooks = append(e.hooks, b.ID)
		testutil.JSON(w, 200, map[string]any{"seq": 9})
	}))
	t.Cleanup(hs.Close)
	yc, now, cat := e.yard.Client(t, "nick"), func() time.Time { return time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC) }, i18n.MustFor("en")
	cfg := &config.Config{Language: "en", Crew: "c", Bot: config.Bot{BotID: 42, ChatID: 5, UserID: 5},
		Telegram: config.Telegram{SystemPrefix: config.DefaultSystemPrefix}, Yardr: config.Yardr{Home: filepath.Dir(e.yard.Socket), Operator: "nick"}}
	hk, _ := yard.NewHook(hs.URL+"/hooks/tg", "sec")
	e.open = func() {
		st, err := store.Open(ctx, dbPath)
		must(err)
		t.Cleanup(func() { _ = st.Close() })
		cs, _ := cards.New(yc, bot, st, cards.Options{ChatID: 5, UserID: 5, Lang: "en", Now: now})
		hb, _ := hubs.New(hubs.Options{Config: cfg, Yard: yc, Bot: bot, Store: st, Now: now})
		e.r = &Relay{cfg: cfg, bot: bot, st: st, hook: hk, cards: cs, hubs: hb, cat: cat, log: slog.New(slog.DiscardHandler), now: now}
		e.r.topics, e.r.reads, e.r.aware, e.r.status = NewTopics(cfg, nil, st, nil), &ReadStates{r: e.r, yard: yc, cat: cat, offerEvery: time.Hour}, newAwareness(e.r, yc), newStatusPin(e.r, yc, cat)
	}
	e.sql = func(q string) { _, err := db.Exec(q); must(err) }
	e.cur = func() int64 { v, _, err := e.r.st.Cursor(ctx, store.CursorTelegramOffset); must(err); return v }
	e.seed = func(kind string, upd, mid int64, id, text string) tg.Update {
		chat := tg.Chat{ID: 5, Type: "private"}
		if kind == "card" {
			if id == "" {
				id = "ask:yt-1:1"
			}
			pub, err := e.r.cards.Publish(ctx, cards.PublishRequest{CardID: id})
			must(err)
			mid = pub.MessageID
		} else if kind == "nudge" {
			must(e.r.st.PutCardButtons(ctx, mid, []store.CardButton{{Token: "nudge-token-00001", ChatID: 5, MessageID: mid, CardID: "yardmaster", Guard: "crew", Verb: "nudge.send"}}, now()))
		} else if kind != "plain" {
			if kind != "ask-missing" {
				must(e.r.st.PutAgentAsk(ctx, store.AgentAsk{ID: id, ConversationID: "5", Question: "Ship?", Format: "plain", Media: "text", Options: []store.AskOption{{Text: "Yes", Data: id + ":" + text}}}, now()))
				if kind == "ask" {
					must(e.r.st.BindAgentAsk(ctx, id, mid, now()))
				}
			}
			return tg.Update{UpdateID: upd, CallbackQuery: &tg.CallbackQuery{ID: "q1", From: tg.User{ID: 5}, Data: id + ":" + text, Message: &tg.Message{MessageID: mid, Chat: chat}}}
		}
		return tg.Update{UpdateID: upd, Message: &tg.Message{MessageID: 500 + upd, Chat: chat, From: &tg.User{ID: 5}, Text: text, ReplyToMessage: &tg.Message{MessageID: mid, Chat: chat}}}
	}
	e.open()
	return e
}

func TestReplyAndTapLookupDurability(t *testing.T) {
	ctx, askID, actID := t.Context(), AskID("k-ask"), AskID("k-act")
	for _, tc := range []struct {
		name, kind, id, text, breakSQL, fixSQL, failTG, wantHookID string
		upd, mid                                                   int64
		failHooks, acts, mail, hooks, ed                           int
	}{
		{"card reply lookup", "card", "", "1", `ALTER TABLE cards RENAME TO cards_off`, `ALTER TABLE cards_off RENAME TO cards`, "", "", 10, 0, 0, 1, 0, 0, 1},
		{"card reply cmd text", "card", "", "/yard", `ALTER TABLE cards RENAME TO cards_off`, `ALTER TABLE cards_off RENAME TO cards`, "", "", 11, 0, 0, 0, 0, 0, 0},
		{"nudge reply lookup", "nudge", "", "check mail", `ALTER TABLE card_buttons RENAME TO cb_off`, `ALTER TABLE cb_off RENAME TO card_buttons`, "", "", 12, 20, 0, 0, 1, 0, 1},
		{"ask lookup", "ask", AskPrefix + askID, "y", `ALTER TABLE agent_asks RENAME TO aa_off`, `ALTER TABLE aa_off RENAME TO agent_asks`, "", "42:5:ask-" + askID, 13, 30, 0, 0, 0, 1, 1},
		{"act lookup", "ask", ActPrefix + actID, "go", `ALTER TABLE agent_asks RENAME TO aa_off`, `ALTER TABLE aa_off RENAME TO agent_asks`, "", "42:5:act-14", 14, 31, 0, 0, 0, 1, 0},
		{"ask bind", "ask-unbound", AskPrefix + askID, "y", `CREATE TRIGGER f_bind BEFORE UPDATE OF message_id ON agent_asks BEGIN SELECT RAISE(ABORT, 'fail'); END`, `DROP TRIGGER f_bind`, "", "42:5:ask-" + askID, 15, 32, 0, 0, 0, 1, 1},
		{"ask completion", "ask", AskPrefix + askID, "y", `CREATE TRIGGER f_rel BEFORE UPDATE OF relayed ON agent_asks BEGIN SELECT RAISE(ABORT, 'fail'); END`, `DROP TRIGGER f_rel`, "", "42:5:ask-" + askID, 16, 33, 1, 0, 0, 2, 1},
		{"ordinary reply absence", "plain", "", "hello", "", "", "", "42:5:520", 20, 999, 0, 0, 0, 1, 0},
		{"missing ask absence", "ask-missing", AskPrefix + "0000000000000000", "y", "", "", "", "", 21, 999, 0, 0, 0, 0, 0},
		{"card reply ack error", "card", "", "???", "", "", "sendMessage", "", 22, 0, 0, 0, 0, 0, 0},
		{"nudge reply ack error", "nudge", "", "bad\x07words", "", "", "sendMessage", "", 23, 25, 0, 0, 0, 0, 0},
		{"ask tap ack error", "ask", AskPrefix + askID, "y", "", "", "answerCallbackQuery", "42:5:ask-" + askID, 24, 35, 0, 0, 0, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newDurEnv(t)
			u, sendsBefore := e.seed(tc.kind, tc.upd, tc.mid, tc.id, tc.text), len(e.tg.Called("sendMessage"))
			e.tg.Reply = func(w http.ResponseWriter, c testutil.Call) bool {
				if c.Method == tc.failTG {
					testutil.JSON(w, 400, map[string]any{"ok": false, "error_code": 400, "description": "bad"})
				}
				return c.Method == tc.failTG
			}
			if tc.breakSQL != "" {
				e.sql(tc.breakSQL)
				if off, err := e.r.drain(ctx, []tg.Update{u}, 0); err == nil || off != 0 || e.cur() != 0 || len(e.acts) != 0 || len(e.yard.Called("Mail")) != 0 || len(e.hooks) != tc.failHooks || len(e.tg.Called("answerCallbackQuery", "editMessageText")) != 0 || len(e.tg.Called("sendMessage")) != sendsBefore {
					t.Fatalf("fail: off=%d cur=%d err=%v acts=%d mail=%d hooks=%d", off, e.cur(), err, len(e.acts), len(e.yard.Called("Mail")), len(e.hooks))
				}
				e.sql(tc.fixSQL)
			}
			if off, err := e.r.drain(ctx, []tg.Update{u}, 0); err != nil || off != tc.upd+1 || e.cur() != tc.upd+1 || len(e.acts) != tc.acts || len(e.yard.Called("Mail")) != tc.mail || len(e.hooks) != tc.hooks || len(e.tg.Called("editMessageText")) != tc.ed {
				t.Fatalf("drain: off=%d cur=%d acts=%d mail=%d hooks=%d edits=%d err=%v", off, e.cur(), len(e.acts), len(e.yard.Called("Mail")), len(e.hooks), len(e.tg.Called("editMessageText")), err)
			}
			for _, id := range e.hooks {
				if id != tc.wantHookID {
					t.Fatalf("hook id %q, want %q", id, tc.wantHookID)
				}
			}
			if tc.id == AskPrefix+askID {
				if a, ok, err := e.r.st.AgentAskByID(ctx, tc.id); err != nil || !ok || a.MessageID != tc.mid || !a.Relayed {
					t.Fatalf("ask row: %+v ok=%v err=%v", a, ok, err)
				}
			}
		})
	}
	// Interrupt between native action / hook delivery and offset commit, reopen SQLite and replay.
	// Move card advances r1 -> r2 while staying open across consecutive manual stages.
	e := newDurEnv(t)
	cardU, msgU := e.seed("card", 30, 0, "bead:b-1", "1"), e.seed("plain", 31, 999, "", "hi")
	e.sql(`CREATE TRIGGER fail_cur BEFORE INSERT ON cursor BEGIN SELECT RAISE(ABORT, 'fail'); END`)
	for _, u := range []tg.Update{cardU, msgU} {
		if off, err := e.r.drain(ctx, []tg.Update{u}, 0); err == nil || off != 0 || e.cur() != 0 {
			t.Fatalf("interrupted %d: off=%d cur=%d err=%v", u.UpdateID, off, e.cur(), err)
		}
	}
	if row, ok, err := e.r.st.CardByMessage(ctx, cardU.Message.ReplyToMessage.MessageID); err != nil || !ok || row.Guard != "open/t0/rr2" {
		t.Fatalf("row after r1 redraw: %+v ok=%v err=%v", row, ok, err)
	}
	e.sql(`DROP TRIGGER fail_cur`)
	_ = e.r.st.Close()
	e.open()
	if off, err := e.r.drain(ctx, []tg.Update{cardU, msgU}, 0); err != nil || off != 32 || e.cur() != 32 || len(e.yard.Called("ActCard")) != 1 || len(e.acts) != 1 || e.acts[0].Revision != "r1" || len(e.hooks) != 2 || e.hooks[0] != "42:5:531" || e.hooks[1] != "42:5:531" {
		t.Fatalf("reopen replay: off=%d cur=%d actCalls=%d acts=%+v hooks=%+v err=%v", off, e.cur(), len(e.yard.Called("ActCard")), e.acts, e.hooks, err)
	}
	// A distinct second operator reply still advances r2 -> r3.
	nextU := e.seed("plain", 32, cardU.Message.ReplyToMessage.MessageID, "", "1")
	if off, err := e.r.drain(ctx, []tg.Update{nextU}, 32); err != nil || off != 33 || len(e.acts) != 2 || e.acts[1].Revision != "r2" {
		t.Fatalf("second decision: off=%d acts=%+v err=%v", off, e.acts, err)
	}
}
