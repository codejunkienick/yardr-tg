package yard

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Every typed call: the method it names, the body it sends (by name for a
// call docs/api.md names, an array for yardr's own), and a reply that
// carries fields no yardr has today, which must decode.
func TestTypedCalls(t *testing.T) {
	cases := []struct {
		name   string
		method string
		call   func(c *Client) (any, error)
		body   string
		result string
		ok     func(got any) bool
	}{
		{"Head", "Head", func(c *Client) (any, error) { return c.Head(ctx(t)) },
			`{}`, `42`, func(g any) bool { return g.(uint64) == 42 }},
		{"GetUser", "GetUser", func(c *Client) (any, error) { return c.GetUser(ctx(t), "nick") },
			`{"name":"nick"}`, future(`{"name":"nick","role":"operator","identities":{"tgbridge":{"id":"7","zz":1}}}`),
			func(g any) bool { u := g.(*User); return u.Role == "operator" && u.Identities["tgbridge"].ID == "7" }},
		{"Cards", "Cards", func(c *Client) (any, error) {
			return c.Cards(ctx(t), CardsQuery{User: "nick", State: CardOpen, Kinds: []string{CardKindAsk}, Limit: 5})
		}, `{"user":"nick","state":"open","kinds":["ask"],"limit":5,"actor":"nick","viewer":"nick"}`,
			`[` + future(`{"id":"ask:yd-1:3","kind":"ask","state":"open","turn":2,"held":1,"bead":"yd-1","ask":3,
				"since":"2026-12-02T10:00:00Z","title":"Pick","options":[{"label":"A","consequence":"c","zz":0}],
				"fields":[{"name":"TOKEN","concealed":true}],"weight":[{"class":"secret","line":"l"}],
				"decision":{"option":1,"by":"nick"},"app":{"app":"site","state":"up","proposed_at":"2026-12-02T10:00:00Z","approval":{"x":1}},
				"actions":[{"action":"pick","label":"Pick","requires_weighed":true,"options":[{"number":1,"label":"A","consequence":"c","recommended":true}],
				"moves":[{"kind":"outcome","label":"Done","to":"review","note_required":true}]}],
				"preview":{"title":"T","filename":"f.md","markdown":"# T"}}`) + `]`,
			func(g any) bool {
				cs := g.([]Card)
				if len(cs) != 1 {
					return false
				}
				c := cs[0]
				return c.ID == "ask:yd-1:3" && c.Turn == 2 && c.Held != nil && *c.Held == 1 && c.Ask == 3 &&
					c.Since.Equal(time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)) && c.Options[0].Label == "A" &&
					c.Fields[0].Concealed && c.Weight[0].Class == "secret" && c.Decision.By == "nick" && c.App.App == "site" &&
					c.Actions[0].RequiresWeighed && c.Actions[0].Options[0].Recommended && c.Actions[0].Moves[0].NoteRequired &&
					c.Preview.Filename == "f.md"
			}},
		{"GetCard", "GetCard", func(c *Client) (any, error) { return c.GetCard(ctx(t), "move:yd-2", true, "Asia/Tashkent") },
			`{"id":"move:yd-2","include_preview":true,"tz":"Asia/Tashkent","actor":"nick","viewer":"nick"}`,
			future(`{"id":"move:yd-2","kind":"move","state":"open","turn":0,"revision":"r9","since":"2026-12-02T10:00:00Z","title":"t","actions":[]}`),
			func(g any) bool { c := g.(*Card); return c.Revision == "r9" && c.Kind == CardKindMove }},
		{"ActCard", "ActCard", func(c *Client) (any, error) {
			turn := 2
			return c.ActCard(ctx(t), CardAction{ID: "ask:yd-1:3", Action: "pick", Turn: &turn, Option: 1, Weighed: true, IdempotencyKey: "k1"})
		}, `{"req":{"id":"ask:yd-1:3","action":"pick","turn":2,"option":1,"weighed":true,"idempotency_key":"k1"},"actor":"nick"}`,
			future(`{"id":"ask:yd-1:3","action":"pick","state":"decided","turn":3,"carry_pending":true,
				"approved":{"bead":"yd-1","ask":3,"asker":"a","argv":["x"],"does":[],"result":"ok"},"keyed":{"k":1},
				"moved":{"bead":"yd-1","stage":"review"},"replayed":true}`),
			func(g any) bool {
				r := g.(*CardActionResult)
				return r.Turn == 3 && r.CarryPending && r.Approved.Result == "ok" && r.Moved.Stage == "review" && r.Replayed && len(r.Keyed) > 0
			}},
		{"Limits", "Limits", func(c *Client) (any, error) { return c.Limits(ctx(t), "claude", "") },
			`{"kind":"claude","group":""}`,
			future(`{"limits":[{"provider":"anthropic","kinds":["claude"],"limits":{"plan":"max","windows":[{"label":"5h","used_percent":24.5}]},"window":"5h"}],"sources":[{"source":"gauge","limits_unknown":"x"}],"unmapped":[],"head":9}`),
			func(g any) bool {
				l := g.(*Limits)
				return l.Head == 9 && l.Limits[0].Window == "5h" && *l.Limits[0].Limits.Windows[0].UsedPercent == 24.5 && l.Sources[0].Unknown == "x"
			}},
		{"ListBeads", "ListBeads", func(c *Client) (any, error) {
			return c.ListBeads(ctx(t), BeadFilter{Depot: "yard", Stage: "decide"})
		}, `[{"Stage":"decide","Depot":"yard"}]`,
			`[` + future(`{"id":"yd-1","uuid":"u","title":"t","type":"task","stage":"decide","status":"open","priority":1,"labels":[],"hold":true,"revision":"r1","created_at":"2026-12-02T10:00:00Z","updated_at":"2026-12-02T10:00:00Z"}`) + `]`,
			func(g any) bool { bs := g.([]Bead); return len(bs) == 1 && bs[0].Hold && bs[0].Revision == "r1" }},
		{"GetBead", "GetBead", func(c *Client) (any, error) { return c.GetBead(ctx(t), "yd-1") },
			`["yd-1"]`, future(`{"id":"yd-1","revision":"r2","labels":null}`),
			func(g any) bool { return g.(*Bead).Revision == "r2" }},
		{"Bead", "Bead", func(c *Client) (any, error) { return c.Bead(ctx(t), "yd-1") },
			`{"bead":"yd-1","viewer":"nick"}`,
			future(`{"id":"yd-1","title":"t","body":"","stage":"decide","topic":"","labels":[],"notes":[{"seq":4,"kind":"note","author":"a","text":"x","at":"2026-12-02T10:00:00Z"}],
				"asks":[{"ask":1,"to":"nick","asker":"a","since":"2026-12-02T10:00:00Z","question":"q","context":[],"options":[],"state":"open","turn":0}],
				"now":{"session":{"group":"g","kind":"claude","model":"m","state":"running","started_at":"2026-12-02T10:00:00Z"}}}`),
			func(g any) bool {
				b := g.(*BeadView)
				return b.Notes[0].Seq == 4 && b.Asks[0].Question == "q" && b.Now.Session.State == "running"
			}},
		{"Waiting", "Waiting", func(c *Client) (any, error) { return c.Waiting(ctx(t)) },
			`{"name":"nick","actor":"nick","viewer":"nick"}`, `[{"bead":"yd-1","revision":"r1","actions":[{"kind":"advance","to":"review","note_required":true}]}]`,
			func(g any) bool { return g.([]WaitingBead)[0].Actions[0].NoteRequired }},
		{"BeadMoves", "BeadMoves", func(c *Client) (any, error) { return c.BeadMoves(ctx(t), "yd-1") },
			`{"bead":"yd-1","name":"nick","actor":"nick","viewer":"nick"}`, `null`,
			func(g any) bool { return g.(*WaitingBead) == nil }},
		{"MoveBead", "MoveBead", func(c *Client) (any, error) {
			return c.MoveBead(ctx(t), MoveBeadRequest{Bead: "yd-1", Outcome: "done", Revision: "r1"})
		},
			`{"bead":"yd-1","outcome":"done","to":"","note":"","revision":"r1","actor":"nick"}`, `{"bead":"yd-1","stage":"merged","closed":true}`,
			func(g any) bool { b := g.(*Bead); return b.ID == "yd-1" && b.Stage == "merged" && b.Status == "closed" }},
		{"GetDepot", "GetDepot", func(c *Client) (any, error) { return c.GetDepot(ctx(t), "yard") },
			`["yard"]`, future(`{"name":"yard","path":"/repo","base":"main"}`),
			func(g any) bool { return g.(*Depot).Path == "/repo" }},
		{"Links", "Links", func(c *Client) (any, error) { return c.Links(ctx(t), "yd-1") },
			`["yd-1"]`, `[{"url":"https://forge.example/item"}]`,
			func(g any) bool { return g.([]Link)[0].URL == "https://forge.example/item" }},
		{"HoldBead", "SetHold", func(c *Client) (any, error) { return c.HoldBead(ctx(t), "yd-1", "r1") },
			`["yd-1",true,{"revision":"r1"},"nick"]`, future(`{"id":"yd-1","hold":true,"revision":"r2"}`),
			func(g any) bool { b := g.(*Bead); return b.Hold && b.Revision == "r2" }},
		{"UnholdBead", "SetHold", func(c *Client) (any, error) { return c.UnholdBead(ctx(t), "yd-1", "r2") },
			`["yd-1",false,{"revision":"r2"},"nick"]`, `{"id":"yd-1","revision":"r3"}`,
			func(g any) bool { return !g.(*Bead).Hold }},
		{"ReleaseBead", "Release", func(c *Client) (any, error) { return c.ReleaseBead(ctx(t), "yd-1", "r3", "from Telegram") },
			`["yd-1","from Telegram",{"revision":"r3"},"nick"]`, `{"id":"yd-1","revision":"r4"}`, nil},
		{"CancelBead", "CloseBead", func(c *Client) (any, error) { return c.CancelBead(ctx(t), "yd-1", "r4", "cancelled") },
			`["yd-1","cancelled",{"revision":"r4"},"nick"]`, `{"id":"yd-1","status":"closed","revision":"r5"}`,
			func(g any) bool { return g.(*Bead).Status == "closed" }},
		{"Crew", "Crew", func(c *Client) (any, error) { return c.Crew(ctx(t)) },
			`{}`, `[` + future(`{"name":"yardmaster","runner":"herdr","config":{"model":"opus"},"enabled":true,"state":"running","session_generation":"g1","cursor":5,"notified":5}`) + `]`,
			func(g any) bool {
				m := g.([]CrewMember)
				return m[0].State == "running" && m[0].Generation == "g1" && m[0].Config["model"] == "opus"
			}},
		{"GetCrew", "GetCrew", func(c *Client) (any, error) { return c.GetCrew(ctx(t), "yardmaster") },
			`{"name":"yardmaster"}`, future(`{"name":"yardmaster","revision":"c1","state":"stopped"}`),
			func(g any) bool { return g.(*CrewMember).Revision == "c1" }},
		{"ListSessions", "ListSessions", func(c *Client) (any, error) {
			return c.ListSessions(ctx(t), SessionFilter{Bead: "yd-1", Running: true})
		}, `[{"Bead":"yd-1","Running":true}]`,
			`[` + future(`{"id":"s1","bead":"yd-1","group":"g","stage":"new","state":"running","stopped":false,"started_at":"2026-12-02T10:00:00Z"}`) + `]`,
			func(g any) bool { s := g.([]Session); return s[0].ID == "s1" && s[0].State == "running" }},
		{"Routes", "Routes", func(c *Client) (any, error) { return c.Routes(ctx(t)) },
			`[]`, `[` + future(`{"id":"r1","stage":"new","group":"builders","else":[{"group":"x"}]}`) + `]`,
			func(g any) bool { return g.([]Route)[0].Group == "builders" }},
		{"Groups", "Groups", func(c *Client) (any, error) { return c.Groups(ctx(t)) },
			`[]`, `[` + future(`{"name":"builders","runner":"herdr","config":{},"limit":2}`) + `]`,
			func(g any) bool { return g.([]Group)[0].Limit == 2 }},
		{"Peers", "Peers", func(c *Client) (any, error) { return c.Peers(ctx(t)) },
			`{}`, `[` + future(`{"name":"daisy","key":"k","send":["mail"],"receive":[],"added_at":"2026-12-02T10:00:00Z","away":0,"beads":0,"waiting":1,"failed":0,"roster":[{"x":1}]}`) + `]`,
			func(g any) bool { p := g.([]Peer); return p[0].Name == "daisy" && p[0].Waiting == 1 }},
		{"PeerOutbox", "PeerOutbox", func(c *Client) (any, error) { return c.PeerOutbox(ctx(t), "daisy", 0) },
			`["daisy",0]`, `[` + future(`{"peer":"daisy","id":"m1","kind":"mail","body":{"text":"hi"},"at":"2026-12-02T10:00:00Z","attempts":2}`) + `]`,
			func(g any) bool {
				o := g.([]PeerOut)
				return o[0].ID == "m1" && o[0].Attempts == 2 && string(o[0].Body) == `{"text":"hi"}`
			}},
		{"UserInbox", "UserInbox", func(c *Client) (any, error) { return c.UserInbox(ctx(t), "nick", 1) },
			`{"name":"nick","limit":1,"actor":"nick"}`,
			future(`{"mail":[{"seq":8,"at":"2026-12-02T10:00:00Z","from":"yardmaster","to":"nick","text":"hi","read":false,"files":[{"hash":"h","type":"text/plain","bytes":2}]}],"unread":3,"last":8,"from":["yardmaster"]}`),
			func(g any) bool {
				b := g.(*Mailbox)
				return b.Unread == 3 && b.Mail[0].Seq == 8 && b.Mail[0].Files[0].Hash == "h"
			}},
		{"AddNotedAs", "AddNotedAs", func(c *Client) (any, error) { return c.AddNotedAs(ctx(t), "yd-1", "go on", nil) },
			`["yd-1","go on","nick","",null]`,
			future(`{"seq":9,"kind":"note","author":"nick","text":"go on","at":"2026-12-02T10:00:00Z","notify":"s1"}`),
			func(g any) bool {
				n := g.(*BeadNote)
				return n.Seq == 9 && n.Author == "nick" && n.Text == "go on" && n.Notify == "s1"
			}},
		{"SessionScreen", "SessionScreen", func(c *Client) (any, error) { return c.SessionScreen(ctx(t), "neon") },
			`{"session":"neon"}`, future(`{"screen":"hi"}`), func(g any) bool { return g == "hi" }},
		{"InterruptSession", "InterruptSession", func(c *Client) (any, error) { return nil, c.InterruptSession(ctx(t), "neon") },
			`{"session":"neon"}`, future(`{"sent":true}`), nil},
		{"Mail", "Mail", func(c *Client) (any, error) {
			return nil, c.Mail(ctx(t), "yardmaster", "hello", []BlobFile{{Hash: "h1", Name: "a.png"}})
		}, `{"to":"yardmaster","text":"hello","actor":"nick","files":[{"hash":"h1","name":"a.png"}]}`, ``, nil},
		{"ReplyMail", "ReplyMail", func(c *Client) (any, error) { return c.ReplyMail(ctx(t), 8, "Friday.") },
			`{"mail":8,"message":"Friday.","actor":"nick"}`, future(`{"to":"yardmaster","reply_to":8}`),
			func(g any) bool { r := g.(*RepliedMail); return r.To == "yardmaster" && r.ReplyTo == 8 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			y := newFakeYard(t)
			if tc.result == "" {
				y.answer(tc.method, reply{200, `{}`})
			} else {
				y.result(tc.method, tc.result)
			}
			got, err := tc.call(y.client(t))
			if err != nil {
				t.Fatal(err)
			}
			calls := y.taken()
			if len(calls) != 1 || calls[0].Method != tc.method {
				t.Fatalf("calls %+v, want one %s", calls, tc.method)
			}
			sameJSON(t, "request", calls[0].Body, tc.body)
			if tc.ok != nil && !tc.ok(got) {
				t.Fatalf("%s: got %+v", tc.name, got)
			}
		})
	}
}

func TestCallHeaders(t *testing.T) {
	y := newFakeYard(t)
	y.result("Head", "1")
	if _, err := y.client(t).Head(ctx(t)); err != nil {
		t.Fatal(err)
	}
	h := y.taken()[0].Header
	if h.Get("X-Yardr-Client") != ClientName || h.Get("X-Yardr-Connection") != "tgbridge" || h.Get("Content-Type") != "application/json" {
		t.Fatalf("headers %v", h)
	}
	if h.Get("X-Yardr-Revision") != "" {
		t.Fatal("a client that is not yardr sends no revision: it would make the yard replace itself")
	}
}

func TestCallErrors(t *testing.T) {
	cases := []struct {
		name string
		rep  reply
		is   error
		code string
	}{
		{"conflict code", reply{200, `{"error":{"code":"conflict","message":"stale: ask 3 is at turn 1, not 0"}}`}, ErrConflict, "conflict"},
		{"http 409", reply{409, `{"error":{"code":"error","message":"stale"}}`}, ErrConflict, "conflict"},
		{"http 409 without a body", reply{409, ``}, ErrConflict, "conflict"},
		{"not found", reply{200, `{"error":{"code":"not-found","message":"user nobody: not found"}}`}, ErrNotFound, "not-found"},
		{"no such method", reply{200, `{"error":{"code":"error","message":"no such method GetCard"}}`}, ErrNoMethod, "error"},
		{"unknown code", reply{200, `{"error":{"code":"sing\nlog-forged","message":"x"}}`}, nil, "unknown"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			y := newFakeYard(t)
			y.answer("GetCard", tc.rep)
			_, err := y.client(t).GetCard(ctx(t), "ask:yd-1:3", false, "")
			var ce *CallError
			if !errors.As(err, &ce) || ce.Code != tc.code {
				t.Fatalf("err %v, want code %s", err, tc.code)
			}
			if tc.is != nil && !errors.Is(err, tc.is) {
				t.Fatalf("err %v is not %v", err, tc.is)
			}
			if errors.Is(err, ErrConflict) != (tc.is == ErrConflict) {
				t.Fatalf("err %v: conflict mapping wrong", err)
			}
			if strings.Contains(err.Error(), "stale") || strings.Contains(err.Error(), "nobody") || strings.Contains(err.Error(), "\n") {
				t.Fatalf("err %q carries the yard's words", err)
			}
			if len(y.taken()) != 1 {
				t.Fatalf("a refusal was made again: %d calls", len(y.taken()))
			}
		})
	}
}

func TestResultDecodeErrorNamesFieldNotValue(t *testing.T) {
	y := newFakeYard(t)
	y.result("GetCard", `{"id":"ask:yd-1:3","turn":"sekrit-value"}`)
	_, err := y.client(t).GetCard(ctx(t), "ask:yd-1:3", false, "")
	if err == nil || !strings.Contains(err.Error(), "turn") || strings.Contains(err.Error(), "sekrit") {
		t.Fatalf("err %v", err)
	}
	y.answer("Head", reply{200, `{"result": 1, "error": sekrit`})
	_, err = y.client(t).Head(ctx(t))
	if !errors.Is(err, ErrAmbiguous) || strings.Contains(err.Error(), "sekrit") {
		t.Fatalf("err %v", err)
	}
}

// A call refused as replacing was not run: it is made again until the new
// build answers. A call whose answer was lost may have run: never again.
func TestRetryOnlyWhatWasNotRun(t *testing.T) {
	y := newFakeYard(t)
	replacing := reply{503, `{"error":{"code":"replacing","message":"yardr server is replacing itself"}}`}
	y.answer("SetHold", replacing, replacing, reply{200, `{"result":{"id":"yd-1","hold":true}}`})
	b, err := y.client(t).HoldBead(ctx(t), "yd-1", "r1")
	if err != nil || !b.Hold {
		t.Fatalf("hold %+v %v", b, err)
	}
	if n := len(y.taken()); n != 3 {
		t.Fatalf("%d calls, want 3", n)
	}

	y = newFakeYard(t)
	y.answer("SetHold", reply{-1, ""}, reply{200, `{"result":{"id":"yd-1","hold":true}}`})
	_, err = y.client(t).HoldBead(ctx(t), "yd-1", "r1")
	if !errors.Is(err, ErrAmbiguous) {
		t.Fatalf("err %v, want ambiguous", err)
	}
	if n := len(y.taken()); n != 1 {
		t.Fatalf("a write that may have run was made again: %d calls", n)
	}

	y = newFakeYard(t)
	y.answer("Head", reply{503, `{"error":{"code":"error","message":"x"}}`})
	if _, err = y.client(t).Head(ctx(t)); !errors.Is(err, ErrAmbiguous) || len(y.taken()) != 1 {
		t.Fatalf("a 503 that is not replacing: %v, %d calls", err, len(y.taken()))
	}

	y = newFakeYard(t)
	y.answer("Head", replacing)
	if _, err = y.client(t).Head(ctx(t)); !errors.Is(err, ErrReplacing) || len(y.taken()) < 2 {
		t.Fatalf("replacing past RetryFor: %v, %d calls", err, len(y.taken()))
	}
}

func TestUnavailableSocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "yt")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	opts := Options{Socket: filepath.Join(dir, "yard.sock"), RetryFor: 50 * time.Millisecond, RetryEvery: 10 * time.Millisecond}
	c, _ := NewClient(opts)
	if _, err := c.Head(ctx(t)); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("missing socket: %v", err)
	}
	if err := os.WriteFile(opts.Socket, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Head(ctx(t)); !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "not a unix socket") {
		t.Fatalf("plain file: %v", err)
	}
}

// A yard started while the client waits is reached: the dial is retried.
func TestCallReachesYardStartedLate(t *testing.T) {
	y := newFakeYard(t)
	y.srv.Close()
	os.Remove(y.socket)
	c, _ := NewClient(Options{Socket: y.socket, RetryFor: 3 * time.Second, RetryEvery: 20 * time.Millisecond})
	go func() {
		time.Sleep(100 * time.Millisecond)
		y.listen()
		y.result("Head", "5")
	}()
	head, err := c.Head(ctx(t))
	if err != nil || head != 5 {
		t.Fatalf("head %d %v", head, err)
	}
}

func TestCrewSetKeepsUnknownFieldsAndRetriesConflict(t *testing.T) {
	y := newFakeYard(t)
	def := `{"name":"yardmaster","runner":"herdr","config":{"model":"opus","effort":"high","old":1},"revision":"c1","zz_future":{"keep":true}}`
	y.result("GetCrew", def)
	y.answer("PutCrew",
		reply{200, `{"error":{"code":"conflict","message":"stale"}}`},
		reply{200, `{"result":{"name":"yardmaster","revision":"c2","config":{"model":"sonnet","effort":"high"}}}`})
	m, err := y.client(t).CrewSet(ctx(t), "yardmaster", map[string]any{"model": "sonnet"}, []string{"old"})
	if err != nil || m.Revision != "c2" {
		t.Fatalf("crew set %+v %v", m, err)
	}
	var puts []call
	for _, c := range y.taken() {
		if c.Method == "PutCrew" {
			puts = append(puts, c)
		}
	}
	if len(puts) != 2 {
		t.Fatalf("%d PutCrew, want 2", len(puts))
	}
	sameJSON(t, "PutCrew", puts[1].Body,
		`[{"name":"yardmaster","runner":"herdr","config":{"model":"sonnet","effort":"high"},"revision":"c1","zz_future":{"keep":true}},"nick"]`)

	if _, err := y.client(t).CrewSet(ctx(t), "yardmaster", nil, []string{"nope"}); err == nil {
		t.Fatal("unset of a setting that is not there")
	}
}

func TestNoContextLeakOnCancelledRetry(t *testing.T) {
	y := newFakeYard(t)
	y.answer("Head", reply{503, `{"error":{"code":"replacing","message":"r"}}`})
	c, _ := NewClient(Options{Socket: y.socket, RetryFor: time.Minute, RetryEvery: 10 * time.Millisecond})
	cx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := c.Head(cx); !errors.Is(err, ErrReplacing) && !errors.Is(err, ErrAmbiguous) {
		t.Fatalf("err %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("retry outlived its context")
	}
}

// A number of the wrong type is named by its kind, never its digits.
func TestDecodeErrorHidesNumber(t *testing.T) {
	y := newFakeYard(t)
	y.result("GetCard", `{"id":"ask:yd-1:3","turn":98765432109876543210}`)
	_, err := y.client(t).GetCard(ctx(t), "ask:yd-1:3", false, "")
	if err == nil || !strings.Contains(err.Error(), "turn") || strings.Contains(err.Error(), "98765") {
		t.Fatalf("err %v", err)
	}
}
