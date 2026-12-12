package mini

import (
	"encoding/json"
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
			{Seq: 12, At: base.Add(12 * time.Minute), From: "yor", To: "nick", Text: "See telegram-bridge.toml for keys"},
			{Seq: 13, At: base.Add(12*time.Minute + 10*time.Second), From: "yor", To: "nick", Text: "See https://alice:s3cr3t@example.com/p", Answered: 103, AnsweredPreview: "Check https://bob:s3cr3t@example.com/q"},
			{Seq: 14, At: base.Add(12*time.Minute + 20*time.Second), From: "yor", To: "nick", Text: "machine api.example.com login alice password s3cr3t"},
			{Seq: 15, At: base.Add(12*time.Minute + 30*time.Second), From: "yor", To: "nick", Text: "Check .\u200bnetrc for login"},
			{Seq: 16, At: base.Add(12*time.Minute + 40*time.Second), From: "yor", To: "nick", Text: "[bot]\nchat_id = 7"},
			{Seq: 17, At: base.Add(12*time.Minute + 50*time.Second), From: "yor", To: "nick", Text: "Read /etc/shadow now"},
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
			{Seq: 33, At: base.Add(16*time.Minute + 10*time.Second), Source: "yardr", Kind: "noted", Reason: "mentioned", Bead: "yt-3", Title: "Open https://alice:s3cr3t@example.com/n"},
		},
	})
	y.Result("Hooks", []yard.HookSummary{})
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
		{ID: "ask:yt-10:28", Kind: yard.CardKindAsk, State: yard.CardOpen, Bead: "yt-10", Ask: 28, To: "nick", Asker: "yardmaster", Since: base.Add(30 * time.Second), Title: "Visit https://alice:s3cr3t@example.com/a", Topic: "yardr-tg"},
	})

	s, auth := newInboxServer(t, y, "nick", config.CardFilter{CardsDepots: []string{"yardr-tg"}})
	w := miniReq(s, "GET", "/mini/api/inbox?actor=other&limit=999", auth, "")
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("ETag") == "" {
		t.Fatalf("status=%d headers=%v body=%s", w.Code, w.Header(), w.Body.String())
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
	for _, absent := range []string{"mail:1", "notice:2", "notice:20", "notice:29", "ask:yt-5:24", "ask:yt-6:25", "move:yt-7", "ask:yt-8@peer:26", "ask:yt-9:27"} {
		if _, ok := byKey[absent]; ok {
			t.Errorf("unexpected item %s", absent)
		}
	}
	if _, ok := byKey["mail:20"]; !ok {
		t.Error("mail:20 must not collide with per-bead ask number 20")
	}
	if it := byKey["mail:2"]; it.Kind != "reply" || it.ReplyTo != "100" || utf8.RuneCountInString(it.AnsweredPreview) != 61 || !strings.HasSuffix(it.AnsweredPreview, "…") {
		t.Errorf("mail:2=%+v", it)
	}
	if it := byKey["mail:3"]; it.Kind != "reply" || it.ReplyTo != "101" || it.AnsweredPreview != "" {
		t.Errorf("mail:3=%+v", it)
	}
	if it := byKey["mail:4"]; it.Kind != "timer" || it.Origin != "internal" {
		t.Errorf("mail:4=%+v", it)
	}
	for _, tc := range []struct{ key, kind, sender, as string }{
		{"mail:5", "peer", "kai@tanaki", "kai"},
		{"mail:6", "peer", "kai@tanaki-new", "kai"},
		{"mail:7", "peer", "", ""},
		{"mail:8", "peer", "alex@imd", ""},
		{"mail:9", "peer", "alex@imd", ""},
	} {
		it := byKey[tc.key]
		if it.Origin != "external" || it.Kind != tc.kind || it.As != tc.as || (tc.sender != "" && it.Sender != tc.sender) {
			t.Errorf("%s=%+v", tc.key, it)
		}
	}
	if it := byKey["mail:11"]; it.Excerpt != "Clean ANSI bidi" || it.AnsweredPreview != "" {
		t.Errorf("ANSI/bidi/quote secret handling: %+v", it)
	}
	for _, k := range []string{"mail:10", "mail:12", "mail:13", "mail:14", "mail:15", "mail:16", "mail:17"} {
		if it := byKey[k]; !it.Hidden || it.Excerpt != "" || it.AnsweredPreview != "" {
			t.Errorf("%s must withhold excluded content: %+v", k, it)
		}
	}
	if it := byKey["notice:33"]; !it.Hidden || it.Title != "" {
		t.Errorf("notice:33 link must be withheld: %+v", it)
	}
	if it := byKey["ask:yt-10:28"]; !it.Hidden || strings.Contains(it.Title, "https://") {
		t.Errorf("ask:yt-10:28 link must be withheld: %+v", it)
	}
	for _, leaked := range []string{"s3cr3t", "https://", ".netrc", "chat_id", "/etc/shadow", "machine api.example.com"} {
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
		letters[i] = yard.Letter{Seq: uint64(i + 1), At: base.Add(time.Duration(i) * time.Second), From: "yor", To: "nick", Text: "m"}
		seq := uint64(100 + i)
		cardList[i] = yard.Card{ID: "ask:yt-1:" + strconv.FormatUint(seq, 10), Kind: yard.CardKindAsk, State: yard.CardOpen, Bead: "yt-1", Ask: seq, To: "nick", Asker: "yardmaster", Since: base, Title: "q"}
	}
	y.Result("UserInbox", yard.Mailbox{Unread: 50, Mail: letters})
	y.Result("UserNotifications", yard.NotificationPage{Unread: 45, Notifications: []yard.Notification{{Seq: 200, At: base, Source: "yardr", Kind: "closed", Title: "ok"}}})
	y.Result("Cards", cardList)

	s, auth := newInboxServer(t, y, "nick", config.CardFilter{})
	var got inboxResponse
	if w := miniReq(s, "GET", "/mini/api/inbox", auth, ""); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || !slices.Equal(got.Limited, []string{"mail", "notifications", "asks"}) || len(got.Items) != 81 {
		t.Fatalf("cap limited=%v len=%d", got.Limited, len(got.Items))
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
