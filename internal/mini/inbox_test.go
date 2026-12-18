package mini

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"yardr-tg/internal/cards"
	"yardr-tg/internal/config"
	"yardr-tg/internal/store"
	"yardr-tg/internal/testutil"
	"yardr-tg/internal/yard"
)

func newInboxServer(t *testing.T, y *testutil.Yard, actor string, filter config.CardFilter) (*Server, string) {
	t.Helper()
	now := time.Date(2026, 12, 12, 10, 30, 0, 0, time.UTC)
	cfg := config.Config{Yard: "fixture-yard", Language: "en", Bot: config.Bot{UserID: 7}, Yardr: config.Yardr{CardFilter: filter}, Mini: config.Mini{Enabled: true, MaxAgeSeconds: 3600}}
	var yc *yard.Client
	if y != nil {
		yc = y.Client(t, actor)
	}
	s, err := New(Options{Config: &cfg, BotToken: testToken, HasSecret: func(str string) bool { return config.HasSecret(str, testToken) }, Yard: yc, Now: func() time.Time { return now }})
	must0(t, err)
	return s, signInitData(now, 0, `{"id":7}`, "")
}

func mailEv(seq uint64, actor, data string) yard.Event {
	return yard.Event{Seq: seq, Kind: "mail", Actor: actor, At: time.Date(2026, 12, 12, 10, 0, 20*int(seq), 0, time.UTC), Data: json.RawMessage(data)}
}

func TestMiniInboxMissingYardOrActor(t *testing.T) {
	y := testutil.NewYard(t)
	for _, tc := range []struct {
		name string
		yard *testutil.Yard
	}{{"nil yard", nil}, {"empty actor", y}} {
		t.Run(tc.name, func(t *testing.T) {
			s, auth := newInboxServer(t, tc.yard, "", config.CardFilter{})
			if w := miniReq(s, "GET", "/mini/api/inbox?actor=other&seq=99", auth, ""); w.Code != 503 || y.Len() != 0 {
				t.Fatalf("status=%d calls=%d body=%s", w.Code, y.Len(), w.Body.String())
			}
		})
	}
}

func TestMiniInboxProjectionAndSecurity(t *testing.T) {
	base := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	defAt := base.Add(time.Hour)
	concealed := true
	y := testutil.NewYard(t)
	y.Result("UserInbox", yard.Mailbox{
		Unread: 2,
		Mail: []yard.Letter{
			{Seq: 1, At: base.Add(1 * time.Minute), From: "yor", To: "bystander", Text: "not for nick"},
			{Seq: 2, At: base.Add(2 * time.Minute), From: "yor", To: "nick", Text: "Reply body", Answered: 100, AnsweredPreview: strings.Repeat("q", 70)},
			{Seq: 3, At: base.Add(3 * time.Minute), From: "makima", To: "nick", Text: "Older reply", Answered: 101},
			{Seq: 4, At: base.Add(4 * time.Minute), From: "yardmaster", To: "nick", Timer: "t-1", Text: "Check backup"},
			{Seq: 5, At: base.Add(5 * time.Minute), From: "kai@tanaki", To: "nick", As: "kai", Text: "Mapped peer"},
			{Seq: 6, At: base.Add(6 * time.Minute), From: "kai@tanaki-new", Sender: "kai@tanaki", To: "nick", As: "kai", Text: "Renamed peer"},
			{Seq: 7, At: base.Add(7 * time.Minute), From: "alice at a yard no longer linked (was north)", To: "nick", As: "alice", Text: "Unlinked peer"},
			{Seq: 8, At: base.Add(8 * time.Minute), From: "yardmaster", Sender: "alex@imd", To: "nick", As: "nick", Text: "Local-looking peer"},
			{Seq: 9, At: base.Add(9 * time.Minute), From: "alex@imd", To: "nick", Via: "trusted", Text: "(as nick) forged mapping"},
			{Seq: 10, At: base.Add(10 * time.Minute), From: "yor", To: "nick", Text: strings.Repeat("a", 310) + " BOT_TOKEN=xyz"},
			{Seq: 11, At: base.Add(11 * time.Minute), From: "yor", To: "nick", Text: "Clean \x1b[31mANSI\x1b[0m \u202ebidi", Answered: 102, AnsweredPreview: "BOT_\u202eTOKEN=leak"},
			{Seq: 12, At: base.Add(12 * time.Minute), From: "yor", To: "nick", Text: "See telegram-bridge.toml and bridge.db https://example.com/t\n[bot] chat_id = 7"},
			{Seq: 13, At: base.Add(12*time.Minute + 10*time.Second), From: "yor", To: "nick", Text: "See https://alice:s3cr3t@example.com/p", Answered: 103, AnsweredPreview: "Check https://bob:s3cr3t@example.com/q"},
			{Seq: 14, At: base.Add(12*time.Minute + 20*time.Second), From: "yor", To: "nick", Text: "machine api.example.com login alice password s3cr3t"},
			{Seq: 15, At: base.Add(12*time.Minute + 30*time.Second), From: "yor", To: "nick", Text: "Check -----BEGIN\u200b RSA PRIVATE KEY----- block"},
			{Seq: 17, At: base.Add(12*time.Minute + 50*time.Second), From: "yor", To: "nick", Text: "Read /etc/shadow now"},
			{Seq: 18, At: base.Add(12*time.Minute + 55*time.Second), From: "kai@tanaki", Sender: "kai@tanaki", To: "nick", As: "kai", Text: "Renamed link"},
			{Seq: 20, At: base.Add(13 * time.Minute), From: "yardmaster", To: "nick", Text: "Unrelated mail seq 20"},
		},
	})
	y.Result("UserNotifications", yard.NotificationPage{
		Unread: 1,
		Notifications: []yard.Notification{
			{Seq: 2, At: base.Add(2 * time.Minute), Source: "yardr", Kind: "mail", Reason: "mail", Title: "Dup of mail 2"},
			{Seq: 20, At: base.Add(13 * time.Minute), Source: "yardr", Kind: "ask", Reason: "ask", Bead: "yt-1", Title: "Dup of ask 20"},
			{Seq: 29, At: base.Add(1 * time.Minute), Source: "yardr", Kind: "ask", Reason: "ask", Bead: "yt-1", Title: "Dup of ask by bead+at"},
			{Seq: 30, At: base.Add(14 * time.Minute), Source: "yardr", Kind: "noted", Reason: "mentioned", Bead: "yt-2", Title: strings.Repeat("m", 130)},
			{Seq: 31, At: base.Add(15 * time.Minute), Source: "forgejo", Kind: "hook", Reason: "hook", Bead: "yt-2", Title: "must not leak"},
			{Seq: 32, At: base.Add(16 * time.Minute), Source: "yardr", Kind: "closed", Reason: "sub", Bead: "yt-3", Title: "Landed"},
			{Seq: 33, At: base.Add(16*time.Minute + 10*time.Second), Source: "yardr", Kind: "noted", Reason: "mentioned", Bead: "yt-3", Title: "Open https://example.com/n"},
		},
	})
	y.Result("Hooks", []yard.HookSummary{})
	// tanaki was kao until #40; imd is a replacement link added after #44.
	y.Result("Peers", []yard.Peer{{Name: "tanaki", Key: "k1", Was: []yard.PeerWas{{Name: "kao", Until: 40}}}, {Name: "imd", Key: "k2", Since: 44}})
	y.Result("EventsOfKind", []yard.Event{
		mailEv(40, "nick", `{"to":"yor","text":"answer","answered":11,"files":[{"page_kind":"board","name":"plan.html","type":"text/html","hash":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]}`), mailEv(12, "yor", `{"to":"nick","to_user":true,"text":"dup"}`),
		mailEv(41, "nick", `{"to":"qm","to_peer":"tanaki","to_member":"kai","text":"to peer"}`), mailEv(42, "nick", `{"to":"yor","text":"later","answered":99}`),
		mailEv(39, "nick", `{"to":"qm","to_peer":"kao","to_member":"kai","text":"before rename"}`), mailEv(38, "nick", `{"to":"bob","to_peer":"imd","to_member":"bob","text":"old imd link"}`),
		mailEv(43, "nick", `{"to":"bob","to_peer":"imd","to_member":"","text":"unbound"}`), mailEv(44, "yor", `{"to":"bystander","to_user":true,"text":"not mine"}`),
		mailEv(46, "nick", `{"to":"BOT_TOKEN=abc","to_peer":"imd","to_member":"bob","text":"alias"}`), mailEv(45, "kai@tanaki", `{"to":"ops","from":"kai","from_peer":"tanaki","sender":"kai","as":"nick","text":"as nick"}`),
	})
	y.Result("Cards", []yard.Card{
		{ID: "ask:yt-1:20", Kind: yard.CardKindAsk, State: yard.CardOpen, Bead: "yt-1", Ask: 20, To: "nick", Asker: "yardmaster", Since: base.Add(1 * time.Minute),
			Title: "Switch queues?", Topic: "yardr-tg"},
		{ID: "ask:yt-2:21", Kind: yard.CardKindAsk, State: yard.CardOpen, Bead: "yt-2", Ask: 21, To: "nick", Asker: "yardmaster", Since: base.Add(17 * time.Minute),
			Title: "Defaulted ask", Default: []int{1}, DefaultAt: &defAt, Topic: "yardr-tg"},
		{ID: "ask:yt-3:22", Kind: "run", State: yard.CardOpen, Bead: "yt-3", Ask: 22, To: "nick", Asker: "yardmaster", Since: base.Add(2 * time.Minute),
			Title: "Run rm -rf /", Run: &yard.RunAsked{Command: "rm -rf /"}, Weighty: true, Topic: "yardr-tg"},
		{ID: "ask:yt-4:23", Kind: yard.CardKindAsk, State: yard.CardOpen, Bead: "yt-4", Ask: 23, To: "nick", Asker: "yardmaster", Since: base.Add(3 * time.Minute),
			Title: "Secret ask", Concealed: &concealed, Topic: "yardr-tg"},
		{ID: "ask:yt-5:24", Kind: yard.CardKindAsk, State: yard.CardOpen, Bead: "yt-5", Ask: 24, To: "other", Asker: "yardmaster", Since: base, Title: "Wrong actor"},
		{ID: "ask:yt-6:25", Kind: yard.CardKindAsk, State: yard.CardOpen, Bead: "yt-6", Ask: 25, To: "nick", Asker: "yardmaster", Since: base, Title: "Excluded depot", Topic: "other-depot"},
		{ID: "move:yt-7", Kind: yard.CardKindMove, State: yard.CardOpen, Bead: "yt-7", To: "nick", Since: base, Title: "Move"},
		{ID: "ask:yt-8@peer:26", Kind: yard.CardKindAsk, State: yard.CardOpen, Bead: "yt-8@peer", Ask: 26, To: "nick", Asker: "bot@peer", Since: base, Title: "Foreign"},
		{ID: "ask:yt-9:27", Kind: yard.CardKindAsk, State: yard.CardOpen, Bead: "yt-9", Ask: 27, To: "nick", Asker: "yardmaster", Since: base, Title: "Local only", Transport: yard.TransportLocalOnly},
		{ID: "ask:yt-10:28", Kind: yard.CardKindAsk, State: yard.CardOpen, Bead: "yt-10", Ask: 28, To: "nick", Asker: "yardmaster", Since: base.Add(30 * time.Second), Title: "Visit https://example.com/a", Topic: "yardr-tg"},
	})

	s, auth := newInboxServer(t, y, "nick", config.CardFilter{CardsDepots: []string{"yardr-tg"}})
	w := miniReq(s, "GET", "/mini/api/inbox?actor=other&limit=999", auth, "")
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("ETag") == "" {
		t.Fatalf("status=%d headers=%v body=%s", w.Code, w.Header(), w.Body.String())
	}
	// Reads only, the mail window once: no acknowledgement or other write.
	if ek := y.Called("EventsOfKind"); len(ek) != 1 || ek[0].Raw != `["mail",40]` || len(y.Called("Peers")) != 1 || len(y.Called("UserInbox", "UserNotifications", "Cards", "Hooks", "EventsOfHook", "EventsOfKind", "Peers")) != y.Len() {
		t.Fatalf("calls=%d eventsOfKind=%+v", y.Len(), ek)
	}
	var got inboxResponse
	must0(t, json.Unmarshal(w.Body.Bytes(), &got))
	if len(got.Unavailable) != 0 || len(got.Limited) != 0 {
		t.Fatalf("unexpected flags: unavailable=%v limited=%v", got.Unavailable, got.Limited)
	}
	// Blocking asks come first (newest blocking first: 23, 22, 20, 28), then quiet defaulted ask 21 (10:17) before older items.
	wantHead := []string{"ask:yt-4:23", "ask:yt-3:22", "ask:yt-1:20", "ask:yt-10:28", "ask:yt-2:21"}
	if len(got.Items) < len(wantHead) {
		t.Fatalf("too few items: %+v", got.Items)
	}
	for i, k := range wantHead {
		if got.Items[i].Key != k {
			t.Fatalf("order[%d]=%s, want %s", i, got.Items[i].Key, k)
		}
	}
	byKey := map[string]inboxItem{}
	for _, it := range got.Items {
		byKey[it.Key] = it
	}
	for _, absent := range []string{"mail:1", "mail:2", "mail:20", "notice:2", "notice:20", "notice:29", "ask:yt-5:24", "ask:yt-6:25", "move:yt-7", "ask:yt-8@peer:26", "ask:yt-9:27"} {
		if _, ok := byKey[absent]; ok {
			t.Errorf("unexpected item %s", absent)
		}
	}
	// Groupable mail folds into one topic per exact pair; read and sent mail
	// of the window only joins topics, and the letter wins a duplicate seq.
	msgs := map[string]inboxTopicMessage{}
	var pairs []string
	for _, it := range got.Items {
		if it.Topic == nil {
			continue
		}
		var seqs []string
		for _, m := range it.Topic.Messages {
			msgs[m.Seq] = m
			seqs = append(seqs, m.Seq)
		}
		pairs = append(pairs, fmt.Sprintf("%s %s↔%s %d %v", it.Origin, it.Topic.A, it.Topic.B, it.Topic.Count, seqs))
	}
	slices.Sort(pairs)
	if want := []string{"external nick↔bob@imd 1 [46]", "external nick↔kai@tanaki 3 [18 39 41]", "internal nick↔makima 1 [3]", "internal nick↔yardmaster 1 [20]",
		"internal nick↔yor 10 [2 10 11 12 13 14 15 17 40 42]"}; !slices.Equal(pairs, want) {
		t.Fatalf("topics=%q", pairs)
	}
	if m := msgs["2"]; !m.ReplyGone || m.ReplyTo != "" || m.From != "yor" || m.To != "nick" || m.FromA {
		t.Errorf("reply out of window: %+v", m)
	}
	if p := msgs["40"].Pages; len(p) != 1 || p[0].PageKind != "board" {
		t.Fatal("missing board in reply")
	}
	if m, m40 := msgs["11"], msgs["40"]; m.Excerpt != "Clean ANSI bidi" || m.ReplyTo != "" || m40.ReplyTo != "11" || !m40.FromA || m40.To != "yor" {
		t.Errorf("in-topic reply: %+v %+v", m, m40)
	}
	if m := msgs["41"]; m.To != "qm@tanaki" || m.Origin != "internal" || msgs["12"].Excerpt == "dup" || msgs["46"].To != "" || !msgs["46"].Hidden {
		t.Errorf("alias spelling/dup: %+v", m)
	}
	for _, k := range []string{"10", "13", "14", "15"} {
		if m := msgs[k]; !m.Hidden || m.Excerpt != "" {
			t.Errorf("%s must withhold excluded content: %+v", k, m)
		}
	}
	for _, kept := range []string{"See telegram-bridge.toml and bridge.db https://example.com/t [bot] chat_id = 7", "Read /etc/shadow now", "Open https://example.com/n", "Visit https://example.com/a"} {
		if !strings.Contains(w.Body.String(), kept) {
			t.Errorf("response body lost %q", kept)
		}
	}
	for _, leaked := range []string{"BOT_TOKEN", "s3cr3t", "machine api.example.com", "PRIVATE KEY"} {
		if strings.Contains(w.Body.String(), leaked) {
			t.Errorf("response body leaked %q", leaked)
		}
	}
	if it := byKey["notice:30"]; it.Kind != "mention" || it.Bead != "yt-2" || utf8.RuneCountInString(it.Title) != 120 {
		t.Errorf("notice:30=%+v", it)
	}
	if it := byKey["notice:31"]; it.Kind != "hook" || it.Origin != "external" || it.Source != "forgejo" || it.Title != "" || it.Bead != "" {
		t.Errorf("hook notice must be generic source-only: %+v", it)
	}
	if it := byKey["ask:yt-3:22"]; !it.Hidden || strings.Contains(it.Title, "rm -rf") || it.CardID != "ask:yt-3:22" {
		t.Errorf("sensitive run ask leaked: %+v", it)
	}
	if it := byKey["ask:yt-4:23"]; !it.Hidden || strings.Contains(it.Title, "Secret") {
		t.Errorf("concealed ask leaked: %+v", it)
	}
	if it := byKey["ask:yt-2:21"]; it.DefaultAt == nil || !it.DefaultAt.Equal(defAt) {
		t.Errorf("defaulted ask missing default_at: %+v", it)
	}

	// ETag / 304 on repeat GET.
	w304 := miniReqTag(s, "/mini/api/inbox", auth, w.Header().Get("ETag"))
	if w304.Code != 304 || w304.Body.Len() != 0 {
		t.Fatalf("304=%d body=%q", w304.Code, w304.Body.String())
	}
}

func TestMiniInboxCapsMalformedAndOutages(t *testing.T) {
	base := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	y := testutil.NewYard(t)
	letters, cardList := make([]yard.Letter, 41), make([]yard.Card, 41)
	for i := range 41 {
		letters[i] = yard.Letter{Seq: uint64(i + 1), At: base.Add(time.Duration(i) * time.Second), From: "yor", To: "nick", Timer: "t", Text: "m"}
		seq := uint64(100 + i)
		cardList[i] = yard.Card{ID: "ask:yt-1:" + strconv.FormatUint(seq, 10), Kind: yard.CardKindAsk, State: yard.CardOpen, Bead: "yt-1", Ask: seq, To: "nick", Asker: "yardmaster", Since: base, Title: "q"}
	}
	y.Result("UserInbox", yard.Mailbox{Unread: 50, Mail: letters})
	y.Result("UserNotifications", yard.NotificationPage{Unread: 45, Notifications: []yard.Notification{{Seq: 200, At: base, Source: "yardr", Kind: "closed", Title: "ok"}}})
	y.Result("Cards", cardList)
	y.Result("EventsOfKind", []yard.Event{mailEv(300, "nick", `{"to":"yor","text":"sent"}`)})
	y.Result("Peers", []yard.Peer{})

	s, auth := newInboxServer(t, y, "nick", config.CardFilter{})
	var got inboxResponse
	if w := miniReq(s, "GET", "/mini/api/inbox", auth, ""); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || !slices.Equal(got.Limited, []string{"mail", "notifications", "asks"}) || len(got.Items) != 82 {
		t.Fatalf("cap limited=%v len=%d", got.Limited, len(got.Items))
	}
	if tp := got.Items[40].Topic; tp == nil || !tp.Clipped || tp.SentGone || tp.Count != 1 {
		t.Fatalf("clipped topic=%+v", got.Items[40])
	}
	// The sent read failing keeps the unread inbox and marks sent context gone.
	y.Result("UserInbox", yard.Mailbox{Mail: []yard.Letter{{Seq: 9, At: base, From: "yor", To: "nick", Text: "hi"}}})
	y.Refuse("EventsOfKind", "internal")
	if w := miniReq(s, "GET", "/mini/api/inbox", auth, ""); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || !slices.Equal(got.Unavailable, []string{"sent"}) {
		t.Fatalf("sent outage=%v", got.Unavailable)
	}
	if tp := got.Items[len(got.Items)-1].Topic; tp == nil || !tp.SentGone || tp.Messages[0].Seq != "9" {
		t.Fatalf("sent outage topic=%+v", got.Items)
	}
	// So does failing to read the links that verify peer ends.
	y.Result("EventsOfKind", []yard.Event{})
	y.Refuse("Peers", "internal")
	if w := miniReq(s, "GET", "/mini/api/inbox", auth, ""); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || !slices.Equal(got.Unavailable, []string{"sent"}) || !got.Items[len(got.Items)-1].Topic.SentGone {
		t.Fatalf("links outage=%v", got.Unavailable)
	}
	// Malformed mail section (seq=0) fails independently; notifications refuses; asks survives.
	y.Result("UserInbox", yard.Mailbox{Mail: []yard.Letter{{Seq: 0, At: base, From: "yor", To: "nick", Text: "bad"}}})
	y.Refuse("UserNotifications", "internal")
	var partial inboxResponse
	if w := miniReq(s, "GET", "/mini/api/inbox", auth, ""); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &partial) != nil || !slices.Equal(partial.Unavailable, []string{"mail", "notifications"}) || len(partial.Items) != 40 {
		t.Fatalf("partial=%+v len=%d", partial.Unavailable, len(partial.Items))
	}
	// Total outage -> 503.
	y.Refuse("Cards", "internal")
	if w := miniReq(s, "GET", "/mini/api/inbox", auth, ""); w.Code != 503 {
		t.Fatalf("total outage status=%d, want 503", w.Code)
	}
}

func TestMiniInboxEmbeddedAndAskHandoff(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 30, 0, 0, time.UTC)
	y := testutil.NewYard(t)
	askCard := yard.Card{ID: "ask:yt-1:7", Kind: yard.CardKindAsk, State: yard.CardOpen, Bead: "yt-1", Ask: 7, To: "nick", Asker: "yardmaster", Since: now.Add(-2 * time.Minute), Title: "Switch queues?"}
	y.Result("UserInbox", yard.Mailbox{Mail: []yard.Letter{{Seq: 1, At: now.Add(-5 * time.Minute), From: "yor", To: "nick", Text: "Exports ready"}, {Seq: 2, At: now.Add(-4 * time.Minute), From: "kai@tanaki", To: "nick", As: "kai", Text: "Staging updated"}}})
	y.Result("UserNotifications", yard.NotificationPage{})
	y.Result("Cards", []yard.Card{askCard})
	y.Result("GetCard", askCard)
	y.Result("Bead", yard.BeadView{ID: "yt-1", Asks: []yard.BeadAsk{{Ask: 7, State: yard.CardOpen, To: "nick", Asker: "yardmaster", Since: now.Add(-2 * time.Minute), Question: "Switch queues?"}}})
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "bridge.db"))
	must0(t, err)
	t.Cleanup(func() { _ = st.Close() })
	tgf, bot := testutil.NewTelegram(t)
	svc, err := cards.New(y.Client(t, "nick"), bot, st, cards.Options{ChatID: 7, UserID: 7, Lang: "en", Now: func() time.Time { return now }})
	must0(t, err)
	s, auth := newInboxServer(t, y, "nick", config.CardFilter{})
	s.cards = svc

	if w := miniReq(s, "GET", "/mini", "", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "mini.inbox_title") || w.Header().Get("Content-Security-Policy") == "" {
		t.Fatalf("embedded shell status=%d csp=%q", w.Code, w.Header().Get("Content-Security-Policy"))
	}
	var got inboxResponse
	if w := miniReq(s, "GET", "/mini/api/inbox", auth, ""); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Items) != 3 || len(tgf.Called("sendMessage")) != 0 {
		t.Fatalf("inbox items=%d sends=%d", len(got.Items), len(tgf.Called("sendMessage")))
	}
	var (
		wg     sync.WaitGroup
		codes  [2]int
		msgIDs [2]int64
	)
	for i := range 2 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			w := miniReq(s, "POST", "/mini/api/beads/yt-1/open-ask", auth, `{"card_id":"ask:yt-1:7"}`)
			var res struct {
				MessageID int64 `json:"message_id"`
			}
			_ = json.Unmarshal(w.Body.Bytes(), &res)
			codes[idx], msgIDs[idx] = w.Code, res.MessageID
		}(i)
	}
	wg.Wait()
	bindings, err := st.CardMessages(t.Context(), "ask:yt-1:7")
	must0(t, err)
	if _, hasCur, _ := st.Cursor(t.Context(), "events"); hasCur || codes != [2]int{200, 200} || msgIDs[0] == 0 || msgIDs[0] != msgIDs[1] || len(tgf.Called("sendMessage")) != 1 || len(bindings) != 1 || len(y.Called("ActCard")) != 0 {
		t.Fatalf("codes=%v msgIDs=%v sends=%d bindings=%d acts=%d", codes, msgIDs, len(tgf.Called("sendMessage")), len(bindings), len(y.Called("ActCard")))
	}
}
