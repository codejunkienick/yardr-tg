package yard_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"yardr-tg/internal/testutil"
	. "yardr-tg/internal/yard"
)

// rep answers a call with status and body; status -1 hangs up unanswered.
func rep(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if status == -1 {
			conn, _, _ := w.(http.Hijacker).Hijack()
			conn.Close()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, body)
	}
}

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
		{"Head", "Head", func(c *Client) (any, error) { return c.Head(Ctx(t)) },
			`{}`, `42`, func(g any) bool { return g.(uint64) == 42 }},
		{"GetUser", "GetUser", func(c *Client) (any, error) { return c.GetUser(Ctx(t), "nick") },
			`{"name":"nick"}`, Future(`{"name":"nick","role":"operator","identities":{"tgbridge":{"id":"7","zz":1}}}`),
			func(g any) bool { u := g.(*User); return u.Role == "operator" && u.Identities["tgbridge"].ID == "7" }},
		{"Cards", "Cards", func(c *Client) (any, error) {
			return c.Cards(Ctx(t), CardsQuery{User: "nick", State: CardOpen, Kinds: []string{CardKindAsk}, Limit: 5})
		}, `{"user":"nick","state":"open","kinds":["ask"],"limit":5,"actor":"nick","viewer":"nick"}`,
			`[` + Future(`{"id":"ask:yd-1:3","kind":"ask","state":"open","turn":2,"held":1,"bead":"yd-1","ask":3,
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
		{"GetCard", "GetCard", func(c *Client) (any, error) { return c.GetCard(Ctx(t), "move:yd-2") },
			`{"id":"move:yd-2","actor":"nick","viewer":"nick"}`,
			Future(`{"id":"move:yd-2","kind":"move","state":"open","turn":0,"revision":"r9","since":"2026-12-02T10:00:00Z","title":"t","actions":[]}`),
			func(g any) bool { c := g.(*Card); return c.Revision == "r9" && c.Kind == CardKindMove }},
		{"ActCard", "ActCard", func(c *Client) (any, error) {
			turn := 2
			return c.ActCard(Ctx(t), CardAction{ID: "ask:yd-1:3", Action: "pick", Turn: &turn, Option: 1, Weighed: true})
		}, `{"req":{"id":"ask:yd-1:3","action":"pick","turn":2,"option":1,"weighed":true},"actor":"nick"}`,
			Future(`{"id":"ask:yd-1:3","action":"pick","state":"decided","turn":3,"carry_pending":true,
				"approved":{"bead":"yd-1","ask":3,"asker":"a","argv":["x"],"does":[],"result":"ok"},"keyed":{"k":1},
				"moved":{"bead":"yd-1","stage":"review"},"replayed":true}`),
			func(g any) bool {
				r := g.(*CardActionResult)
				return r.Turn == 3 && r.CarryPending && r.Approved.Result == "ok" && r.Moved.Stage == "review" && r.Replayed && len(r.Keyed) > 0
			}},
		{"Limits", "Limits", func(c *Client) (any, error) { return c.Limits(Ctx(t), "claude", "") },
			`{"kind":"claude","group":""}`,
			Future(`{"limits":[{"provider":"anthropic","kinds":["claude"],"limits":{"plan":"max","windows":[{"label":"5h","used_percent":24.5}]},"window":"5h"}],"sources":[{"source":"gauge","limits_unknown":"x"}],"unmapped":[],"head":9}`),
			func(g any) bool {
				l := g.(*Limits)
				return l.Head == 9 && l.Limits[0].Window == "5h" && *l.Limits[0].Limits.Windows[0].UsedPercent == 24.5 && l.Sources[0].Unknown == "x"
			}},
		{"ListBeads", "ListBeads", func(c *Client) (any, error) {
			return c.ListBeads(Ctx(t), BeadFilter{Depot: "yard", Stage: "decide"})
		}, `[{"Stage":"decide","Depot":"yard"}]`,
			`[` + Future(`{"id":"yd-1","uuid":"u","title":"t","type":"task","stage":"decide","status":"open","priority":1,"labels":[],"hold":true,"revision":"r1","created_at":"2026-12-02T10:00:00Z","updated_at":"2026-12-02T10:00:00Z"}`) + `]`,
			func(g any) bool { bs := g.([]Bead); return len(bs) == 1 && bs[0].Hold && bs[0].Revision == "r1" }},
		{"GetBead", "GetBead", func(c *Client) (any, error) { return c.GetBead(Ctx(t), "yd-1") },
			`["yd-1"]`, Future(`{"id":"yd-1","revision":"r2","labels":null}`),
			func(g any) bool { return g.(*Bead).Revision == "r2" }},
		{"Bead", "Bead", func(c *Client) (any, error) { return c.Bead(Ctx(t), "yd-1") },
			`{"bead":"yd-1","viewer":"nick"}`,
			Future(`{"id":"yd-1","title":"t","body":"","stage":"decide","topic":"","labels":[],"notes":[{"seq":4,"kind":"note","author":"a","text":"x","at":"2026-12-02T10:00:00Z"}],
				"asks":[{"ask":1,"to":"nick","asker":"a","since":"2026-12-02T10:00:00Z","question":"q","context":[],"options":[],"state":"open","turn":0}],
				"now":{"session":{"group":"g","kind":"claude","model":"m","state":"running","started_at":"2026-12-02T10:00:00Z"}}}`),
			func(g any) bool {
				b := g.(*BeadView)
				return b.Notes[0].Seq == 4 && b.Asks[0].Question == "q" && b.Now.Session.State == "running"
			}},
		{"Waiting", "Waiting", func(c *Client) (any, error) { return c.Waiting(Ctx(t)) },
			`{"name":"nick","actor":"nick","viewer":"nick"}`, `[{"bead":"yd-1","revision":"r1","actions":[{"kind":"advance","to":"review","note_required":true}]}]`,
			func(g any) bool { return g.([]WaitingBead)[0].Actions[0].NoteRequired }},
		{"BeadMoves", "BeadMoves", func(c *Client) (any, error) { return c.BeadMoves(Ctx(t), "yd-1") },
			`{"bead":"yd-1","name":"nick","actor":"nick","viewer":"nick"}`, `null`,
			func(g any) bool { return g.(*WaitingBead) == nil }},
		{"MoveBead", "MoveBead", func(c *Client) (any, error) {
			return c.MoveBead(Ctx(t), MoveBeadRequest{Bead: "yd-1", Outcome: "done", Revision: "r1"})
		},
			`{"bead":"yd-1","outcome":"done","to":"","note":"","revision":"r1","actor":"nick"}`, `{"bead":"yd-1","stage":"merged","closed":true}`,
			func(g any) bool { b := g.(*Bead); return b.ID == "yd-1" && b.Stage == "merged" && b.Status == "closed" }},
		{"GetDepot", "GetDepot", func(c *Client) (any, error) { return c.GetDepot(Ctx(t), "yard") },
			`["yard"]`, Future(`{"name":"yard","path":"/repo","base":"main"}`),
			func(g any) bool { return g.(*Depot).Path == "/repo" }},
		{"Links", "Links", func(c *Client) (any, error) { return c.Links(Ctx(t), "yd-1") },
			`["yd-1"]`, `[{"url":"https://forge.example/item"}]`,
			func(g any) bool { return g.([]Link)[0].URL == "https://forge.example/item" }},
		{"HoldBead", "SetHold", func(c *Client) (any, error) { return c.HoldBead(Ctx(t), "yd-1", "r1") },
			`["yd-1",true,{"revision":"r1"},"nick"]`, Future(`{"id":"yd-1","hold":true,"revision":"r2"}`),
			func(g any) bool { b := g.(*Bead); return b.Hold && b.Revision == "r2" }},
		{"UnholdBead", "SetHold", func(c *Client) (any, error) { return c.UnholdBead(Ctx(t), "yd-1", "r2") },
			`["yd-1",false,{"revision":"r2"},"nick"]`, `{"id":"yd-1","revision":"r3"}`,
			func(g any) bool { return !g.(*Bead).Hold }},
		{"ReleaseBead", "Release", func(c *Client) (any, error) { return c.ReleaseBead(Ctx(t), "yd-1", "r3", "from Telegram") },
			`["yd-1","from Telegram",{"revision":"r3"},"nick"]`, `{"id":"yd-1","revision":"r4"}`, nil},
		{"CancelBead", "CloseBead", func(c *Client) (any, error) { return c.CancelBead(Ctx(t), "yd-1", "r4", "cancelled") },
			`["yd-1","cancelled",{"revision":"r4"},"nick"]`, `{"id":"yd-1","status":"closed","revision":"r5"}`,
			func(g any) bool { return g.(*Bead).Status == "closed" }},
		{"Crew", "Crew", func(c *Client) (any, error) { return c.Crew(Ctx(t)) },
			`{}`, `[` + Future(`{"name":"yardmaster","runner":"herdr","config":{"model":"opus"},"enabled":true,"state":"running","session_generation":"g1","cursor":5,"notified":5}`) + `]`,
			func(g any) bool {
				m := g.([]CrewMember)
				return m[0].State == "running" && m[0].Generation == "g1" && m[0].Config["model"] == "opus"
			}},
		{"Timers", "Timers", func(c *Client) (any, error) { return c.Timers(Ctx(t), "") },
			`[""]`, `[` + Future(`{"id":"t2","by":"yardmaster","to":"nick","to_user":true,"reason":"r","set_at":"2026-12-02T09:00:00Z",
				"due":"2026-12-02T10:00:00Z","every":"1d","ends":"2026-12-09T10:00:00Z","unless":{"bead":"yd-1","stage":"review","zz":1},"fired":2}`) + `]`,
			func(g any) bool {
				ts := g.([]Timer)
				return len(ts) == 1 && ts[0].By == "yardmaster" && ts[0].ToUser && ts[0].Every == "1d" && ts[0].Ends != nil &&
					ts[0].Unless.Stage == "review" && ts[0].Due.Equal(time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC))
			}},
		{"GetCrew", "GetCrew", func(c *Client) (any, error) { return c.GetCrew(Ctx(t), "yardmaster") },
			`{"name":"yardmaster"}`, Future(`{"name":"yardmaster","revision":"c1","state":"stopped"}`),
			func(g any) bool { return g.(*CrewMember).Revision == "c1" }},
		{"ListSessions", "ListSessions", func(c *Client) (any, error) {
			return c.ListSessions(Ctx(t), SessionFilter{Bead: "yd-1", Running: true})
		}, `[{"Bead":"yd-1","Running":true}]`,
			`[` + Future(`{"id":"s1","bead":"yd-1","group":"g","stage":"new","state":"running","stopped":false,"started_at":"2026-12-02T10:00:00Z"}`) + `]`,
			func(g any) bool { s := g.([]Session); return s[0].ID == "s1" && s[0].State == "running" }},
		{"Routes", "Routes", func(c *Client) (any, error) { return c.Routes(Ctx(t)) },
			`[]`, `[` + Future(`{"id":"r1","stage":"new","group":"builders","else":[{"group":"x"}],
				"avoid":{"by":"model","stages":["repair"]},"prefer":[{"stages":["new"],"from":"a","to":["b","c"]}]}`) + `]`,
			func(g any) bool {
				r := g.([]Route)[0]
				return r.Group == "builders" && r.Avoid != nil && r.Avoid.By == "model" && slices.Equal(r.Avoid.Stages, []string{"repair"}) &&
					len(r.Prefer) == 1 && slices.Equal(r.Prefer[0].Stages, []string{"new"}) && r.Prefer[0].From == "a" && slices.Equal(r.Prefer[0].To, []string{"b", "c"})
			}},
		{"Groups", "Groups", func(c *Client) (any, error) { return c.Groups(Ctx(t)) },
			`[]`, `[` + Future(`{"name":"builders","runner":"herdr","config":{},"limit":2}`) + `]`,
			func(g any) bool { return g.([]Group)[0].Limit == 2 }},
		{"Peers", "Peers", func(c *Client) (any, error) { return c.Peers(Ctx(t)) },
			`{}`, `[` + Future(`{"name":"daisy","key":"k","send":["mail"],"receive":[],"added_at":"2026-12-02T10:00:00Z","away":0,"beads":0,"waiting":1,"failed":0,"roster":[{"x":1}]}`) + `]`,
			func(g any) bool { p := g.([]Peer); return p[0].Name == "daisy" && p[0].Waiting == 1 }},
		{"PeerOutbox", "PeerOutbox", func(c *Client) (any, error) { return c.PeerOutbox(Ctx(t), "daisy", 0) },
			`["daisy",0]`, `[` + Future(`{"peer":"daisy","id":"m1","kind":"mail","body":{"text":"hi"},"at":"2026-12-02T10:00:00Z","attempts":2}`) + `]`,
			func(g any) bool {
				o := g.([]PeerOut)
				return o[0].ID == "m1" && o[0].Attempts == 2 && string(o[0].Body) == `{"text":"hi"}`
			}},
		{"UserInbox", "UserInbox", func(c *Client) (any, error) { return c.UserInbox(Ctx(t), "nick", 1) },
			`{"name":"nick","limit":1,"actor":"nick"}`,
			Future(`{"mail":[{"seq":8,"at":"2026-12-02T10:00:00Z","from":"yardmaster","to":"nick","text":"hi","read":false,"files":[{"hash":"h","type":"text/plain","bytes":2}]}],"unread":3,"last":8,"from":["yardmaster"]}`),
			func(g any) bool {
				b := g.(*Mailbox)
				return b.Unread == 3 && b.Mail[0].Seq == 8 && b.Mail[0].Files[0].Hash == "h"
			}},
		{"AddNotedAs", "AddNotedAs", func(c *Client) (any, error) { return c.AddNotedAs(Ctx(t), "yd-1", "go on", nil) },
			`["yd-1","go on","nick","",null]`,
			Future(`{"seq":9,"kind":"note","author":"nick","text":"go on","at":"2026-12-02T10:00:00Z","notify":"s1"}`),
			func(g any) bool {
				n := g.(*BeadNote)
				return n.Seq == 9 && n.Author == "nick" && n.Text == "go on" && n.Notify == "s1"
			}},
		{"SessionScreen", "SessionScreen", func(c *Client) (any, error) { return c.SessionScreen(Ctx(t), "neon") },
			`{"session":"neon"}`, Future(`{"screen":"hi"}`), func(g any) bool { return g == "hi" }},
		{"InterruptSession", "InterruptSession", func(c *Client) (any, error) { return nil, c.InterruptSession(Ctx(t), "neon") },
			`{"session":"neon"}`, Future(`{"sent":true}`), nil},
		{"Mail", "Mail", func(c *Client) (any, error) {
			return nil, c.Mail(Ctx(t), "yardmaster", "hello", []BlobFile{{Hash: "h1", Name: "a.png"}})
		}, `{"to":"yardmaster","text":"hello","actor":"nick","files":[{"hash":"h1","name":"a.png"}]}`, ``, nil},
		{"ReplyMail", "ReplyMail", func(c *Client) (any, error) { return c.ReplyMail(Ctx(t), 8, "Friday.") },
			`{"mail":8,"message":"Friday.","actor":"nick"}`, Future(`{"to":"yardmaster","reply_to":8}`),
			func(g any) bool { r := g.(*RepliedMail); return r.To == "yardmaster" && r.ReplyTo == 8 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			y := testutil.NewYard(t)
			if tc.result == "" {
				y.Queue(tc.method, rep(200, `{}`))
			} else {
				y.Result(tc.method, tc.result)
			}
			got, err := tc.call(y.Client(t, "nick"))
			if err != nil {
				t.Fatal(err)
			}
			calls := y.Called(tc.method)
			if len(calls) != 1 || calls[0].Method != tc.method {
				t.Fatalf("calls %+v, want one %s", calls, tc.method)
			}
			if y.Len() != 1 {
				t.Fatalf("%d calls, want only %s", y.Len(), tc.method)
			}
			SameJSON(t, "request", calls[0].Raw, tc.body)
			if tc.ok != nil && !tc.ok(got) {
				t.Fatalf("%s: got %+v", tc.name, got)
			}
		})
	}
}

func TestCallHeaders(t *testing.T) {
	y := testutil.NewYard(t)
	y.Result("Head", "1")
	if _, err := y.Client(t, "nick").Head(Ctx(t)); err != nil {
		t.Fatal(err)
	}
	h := y.Called("Head")[0].Header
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
		rep  http.HandlerFunc
		is   error
		code string
	}{
		{"conflict code", rep(200, `{"error":{"code":"conflict","message":"stale: ask 3 is at turn 1, not 0"}}`), ErrConflict, "conflict"},
		{"http 409", rep(409, `{"error":{"code":"error","message":"stale"}}`), ErrConflict, "conflict"},
		{"http 409 without a body", rep(409, ``), ErrConflict, "conflict"},
		{"not found", rep(200, `{"error":{"code":"not-found","message":"user nobody: not found"}}`), ErrNotFound, "not-found"},
		{"no such method", rep(200, `{"error":{"code":"error","message":"no such method GetCard"}}`), ErrNoMethod, "error"},
		{"unknown code", rep(200, `{"error":{"code":"sing\nlog-forged","message":"x"}}`), nil, "unknown"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			y := testutil.NewYard(t)
			y.Queue("GetCard", tc.rep)
			_, err := y.Client(t, "nick").GetCard(Ctx(t), "ask:yd-1:3")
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
			if y.Len() != 1 {
				t.Fatalf("a refusal was made again: %d calls", y.Len())
			}
		})
	}
}

func TestResultDecodeErrorNamesFieldNotValue(t *testing.T) {
	y := testutil.NewYard(t)
	y.Result("GetCard", `{"id":"ask:yd-1:3","turn":"sekrit-value"}`)
	_, err := y.Client(t, "nick").GetCard(Ctx(t), "ask:yd-1:3")
	if err == nil || !strings.Contains(err.Error(), "turn") || strings.Contains(err.Error(), "sekrit") {
		t.Fatalf("err %v", err)
	}
	y.Queue("Head", rep(200, `{"result": 1, "error": sekrit`))
	_, err = y.Client(t, "nick").Head(Ctx(t))
	if !errors.Is(err, ErrAmbiguous) || strings.Contains(err.Error(), "sekrit") {
		t.Fatalf("err %v", err)
	}
}

// A call refused as replacing was not run: it is made again until the new
// build answers. A call whose answer was lost may have run: never again.
func TestRetryOnlyWhatWasNotRun(t *testing.T) {
	y := testutil.NewYard(t)
	replacing := rep(503, `{"error":{"code":"replacing","message":"yardr server is replacing itself"}}`)
	y.Queue("SetHold", replacing, replacing, rep(200, `{"result":{"id":"yd-1","hold":true}}`))
	b, err := y.Client(t, "nick").HoldBead(Ctx(t), "yd-1", "r1")
	if err != nil || !b.Hold {
		t.Fatalf("hold %+v %v", b, err)
	}
	if n := y.Len(); n != 3 {
		t.Fatalf("%d calls, want 3", n)
	}

	y = testutil.NewYard(t)
	y.Queue("SetHold", rep(-1, ""), rep(200, `{"result":{"id":"yd-1","hold":true}}`))
	_, err = y.Client(t, "nick").HoldBead(Ctx(t), "yd-1", "r1")
	if !errors.Is(err, ErrAmbiguous) {
		t.Fatalf("err %v, want ambiguous", err)
	}
	if n := y.Len(); n != 1 {
		t.Fatalf("a write that may have run was made again: %d calls", n)
	}

	y = testutil.NewYard(t)
	y.Queue("Head", rep(503, `{"error":{"code":"error","message":"x"}}`))
	if _, err = y.Client(t, "nick").Head(Ctx(t)); !errors.Is(err, ErrAmbiguous) || y.Len() != 1 {
		t.Fatalf("a 503 that is not replacing: %v, %d calls", err, y.Len())
	}

	y = testutil.NewYard(t)
	y.Queue("Head", replacing)
	if _, err = y.Client(t, "nick").Head(Ctx(t)); !errors.Is(err, ErrReplacing) || y.Len() < 2 {
		t.Fatalf("replacing past RetryFor: %v, %d calls", err, y.Len())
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
	if _, err := c.Head(Ctx(t)); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("missing socket: %v", err)
	}
	if err := os.WriteFile(opts.Socket, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Head(Ctx(t)); !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "not a unix socket") {
		t.Fatalf("plain file: %v", err)
	}
}

// A yard started while the client waits is reached: the dial is retried.
func TestCallReachesYardStartedLate(t *testing.T) {
	sock := filepath.Join(filepath.Dir(testutil.NewYard(t).Socket), "late.sock")
	c, _ := NewClient(Options{Socket: sock, RetryFor: 3 * time.Second, RetryEvery: 20 * time.Millisecond})
	go func() {
		time.Sleep(100 * time.Millisecond)
		ln, _ := net.Listen("unix", sock)
		srv := &http.Server{Handler: rep(200, `{"result":5}`)}
		t.Cleanup(func() { srv.Close() })
		srv.Serve(ln)
	}()
	head, err := c.Head(Ctx(t))
	if err != nil || head != 5 {
		t.Fatalf("head %d %v", head, err)
	}
}

func TestCrewSetKeepsUnknownFieldsAndRetriesConflict(t *testing.T) {
	y := testutil.NewYard(t)
	def := `{"name":"yardmaster","runner":"herdr","config":{"model":"opus","effort":"high","old":1},"revision":"c1","zz_future":{"keep":true}}`
	y.Result("GetCrew", def)
	y.Queue("PutCrew",
		rep(200, `{"error":{"code":"conflict","message":"stale"}}`),
		rep(200, `{"result":{"name":"yardmaster","revision":"c2","config":{"model":"sonnet","effort":"high"}}}`))
	m, err := y.Client(t, "nick").CrewSet(Ctx(t), "yardmaster", map[string]any{"model": "sonnet"}, []string{"old"})
	if err != nil || m.Revision != "c2" {
		t.Fatalf("crew set %+v %v", m, err)
	}
	puts := y.Called("PutCrew")
	if len(puts) != 2 {
		t.Fatalf("%d PutCrew, want 2", len(puts))
	}
	SameJSON(t, "PutCrew", puts[1].Raw,
		`[{"name":"yardmaster","runner":"herdr","config":{"model":"sonnet","effort":"high"},"revision":"c1","zz_future":{"keep":true}},"nick"]`)

	if _, err := y.Client(t, "nick").CrewSet(Ctx(t), "yardmaster", nil, []string{"nope"}); err == nil {
		t.Fatal("unset of a setting that is not there")
	}
}

func TestNoContextLeakOnCancelledRetry(t *testing.T) {
	y := testutil.NewYard(t)
	y.Queue("Head", rep(503, `{"error":{"code":"replacing","message":"r"}}`))
	c, _ := NewClient(Options{Socket: y.Socket, RetryFor: time.Minute, RetryEvery: 10 * time.Millisecond})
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
	y := testutil.NewYard(t)
	y.Result("GetCard", `{"id":"ask:yd-1:3","turn":98765432109876543210}`)
	_, err := y.Client(t, "nick").GetCard(Ctx(t), "ask:yd-1:3")
	if err == nil || !strings.Contains(err.Error(), "turn") || strings.Contains(err.Error(), "98765") {
		t.Fatalf("err %v", err)
	}
}

// Timers: [] is an empty list; null, an older yard and a bad row are
// errors, a bad row named by index and field, never by value.
func TestTimersResultShapes(t *testing.T) {
	y := testutil.NewYard(t)
	c := y.Client(t, "nick")
	if _, err := c.Timers(Ctx(t), ""); !errors.Is(err, ErrNoMethod) {
		t.Fatalf("older yard: %v", err)
	}
	y.Result("Timers", `[]`)
	if ts, err := c.Timers(Ctx(t), "nick"); err != nil || ts == nil || len(ts) != 0 {
		t.Fatalf("empty: %v %v", ts, err)
	}
	SameJSON(t, "request", y.Called("Timers")[1].Raw, `["nick"]`)
	due := `"due":"2026-12-02T10:00:00Z"`
	for result, want := range map[string]string{
		`null`:                         "result: no list",
		`[{"id":"t1","due":"sekrit"}]`: "row 0: field due: not a time",
		`[{"id":"t1"}]`:                "row 0: field due: missing",
		`[{"id":"t1",` + due + `},{` + due + `,"ends":"sekrit"}]`: "row 1: field ends: not a time",
		`[{"id":"t1",` + due + `,"unless":"sekrit"}]`:             "row 0: field unless: string",
	} {
		y.Result("Timers", result)
		if _, err := c.Timers(Ctx(t), ""); err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "sekrit") {
			t.Fatalf("%s: err %v, want %q", result, err, want)
		}
	}
}
