package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func openAt(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func open(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bridge.db")
	return openAt(t, path), path
}

func reopen(t *testing.T, s *Store, path string) *Store {
	t.Helper()
	s.Close()
	return openAt(t, path)
}

func TestOpenWALPragmasAndSchema(t *testing.T) {
	s, path := open(t)
	ctx := context.Background()
	var mode string
	var fk, busy int
	if err := s.db.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal_mode %q %v", mode, err)
	}
	if err := s.db.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil || fk != 1 {
		t.Fatalf("foreign_keys %d %v", fk, err)
	}
	if err := s.db.QueryRowContext(ctx, `PRAGMA busy_timeout`).Scan(&busy); err != nil || busy != 5000 {
		t.Fatalf("busy_timeout %d %v", busy, err)
	}
	if s.db.Stats().MaxOpenConnections != 1 {
		t.Fatalf("max open conns %d", s.db.Stats().MaxOpenConnections)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var n string
		rows.Scan(&n)
		tables = append(tables, n)
	}
	rows.Close()
	want := "agent_asks,card_buttons,cards,carousels,checklist_batches,checklists,cursor,deliveries,messages,peer_mail,peer_mail_out,peer_mail_pending,pins,read_states,schema_migrations,topics"
	if strings.Join(tables, ",") != want {
		t.Fatalf("tables %v, want %s", tables, want)
	}
	var versions int
	s.db.QueryRowContext(ctx, `SELECT count(*) FROM schema_migrations WHERE version = 1 AND name = 'initial'`).Scan(&versions)
	if versions != 1 {
		t.Fatalf("schema_migrations v1 rows %d", versions)
	}
	s2 := reopen(t, s, path)
	s2.db.QueryRowContext(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&versions)
	if versions != SchemaVersion() || SchemaVersion() != 12 {
		t.Fatalf("schema_migrations rows after reopen %d", versions)
	}
	// A newer schema than this binary knows is refused.
	if _, err := s2.db.ExecContext(ctx, `INSERT INTO schema_migrations VALUES (99, 'future', 0)`); err != nil {
		t.Fatal(err)
	}
	s2.Close()
	if _, err := Open(ctx, path); err == nil || !strings.Contains(err.Error(), "v99 is newer") {
		t.Fatalf("newer schema: %v", err)
	}
}

func TestOpenTightensDatabaseModes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bridge.db")
	sfx := []string{"", "-wal", "-shm"}
	for _, x := range sfx {
		os.WriteFile(path+x, nil, 0o644)
	}
	openAt(t, path)
	for _, x := range sfx {
		if fi, err := os.Stat(path + x); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("%q: %v %v", x, fi, err)
		}
	}
}

func TestOpenRefusesAmbiguousPath(t *testing.T) {
	for _, p := range []string{"", "/tmp/x.db?mode=ro", "/tmp/x#y"} {
		if _, err := Open(context.Background(), p); err == nil {
			t.Errorf("%q accepted", p)
		}
	}
}

func TestCursorIsMonotonic(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if _, ok, err := s.Cursor(ctx, CursorTelegramOffset); ok || err != nil {
		t.Fatalf("unset cursor: %v %v", ok, err)
	}
	for _, step := range []struct{ in, want int64 }{{10, 10}, {5, 10}, {11, 11}} {
		got, err := s.AdvanceCursor(ctx, CursorTelegramOffset, step.in, t0)
		if err != nil || got != step.want {
			t.Fatalf("advance %d: %d %v", step.in, got, err)
		}
	}
	if _, err := s.AdvanceCursor(ctx, CursorYardEventSeq, 3, t0); err != nil {
		t.Fatal(err)
	}
	v, ok, _ := s.Cursor(ctx, CursorTelegramOffset)
	w, _, _ := s.Cursor(ctx, CursorYardEventSeq)
	if !ok || v != 11 || w != 3 {
		t.Fatalf("cursors %d %d", v, w)
	}
}

func TestDeliveryLedger(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	d, reserved, err := s.ReserveDelivery(ctx, "send:1", "fp", t0)
	if err != nil || !reserved || d.Status != DeliveryPending {
		t.Fatalf("first reserve: %+v %v %v", d, reserved, err)
	}
	if _, reserved, _ = s.ReserveDelivery(ctx, "send:1", "fp", t0); reserved {
		t.Fatal("pending key reserved twice")
	}
	if _, _, err = s.ReserveDelivery(ctx, "send:1", "other", t0); !errors.Is(err, ErrFingerprintMismatch) {
		t.Fatalf("mismatch: %v", err)
	}
	if err := s.FinishDelivery(ctx, "send:1", DeliverySent, `{"message_id":7}`, t0.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	d, reserved, _ = s.ReserveDelivery(ctx, "send:1", "fp", t0)
	if reserved || d.Status != DeliverySent || d.Receipt != `{"message_id":7}` || !d.UpdatedAt.Equal(t0.Add(time.Second)) {
		t.Fatalf("sent replay: %+v %v", d, reserved)
	}

	s.ReserveDelivery(ctx, "send:2", "fp", t0)
	s.FinishDelivery(ctx, "send:2", DeliveryFailed, `{"error":"400"}`, t0)
	if d, reserved, _ = s.ReserveDelivery(ctx, "send:2", "fp", t0); !reserved || d.Status != DeliveryPending || d.Receipt != "" {
		t.Fatalf("failed delivery not retaken: %+v %v", d, reserved)
	}
	s.FinishDelivery(ctx, "send:2", DeliveryAmbiguous, "", t0)
	if d, reserved, _ = s.ReserveDelivery(ctx, "send:2", "fp", t0); reserved || d.Status != DeliveryAmbiguous {
		t.Fatalf("ambiguous delivery retaken: %+v %v", d, reserved)
	}

	if err := s.FinishDelivery(ctx, "nope", DeliverySent, "", t0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown key: %v", err)
	}
	if err := s.FinishDelivery(ctx, "send:1", DeliveryPending, "", t0); err == nil {
		t.Fatal("pending accepted as an outcome")
	}
	if _, _, err := s.ReserveDelivery(ctx, "", "fp", t0); err == nil {
		t.Fatal("empty key accepted")
	}
	if got, ok, _ := s.Delivery(ctx, "send:1"); !ok || got.Status != DeliverySent {
		t.Fatalf("delivery: %+v", got)
	}
}

func TestReserveDeliveryIsExclusiveUnderConcurrency(t *testing.T) {
	s, path := open(t)
	other := openAt(t, path) // a CLI process beside the daemon
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(st *Store) {
			defer wg.Done()
			_, reserved, err := st.ReserveDelivery(context.Background(), "race", "fp", t0)
			if err != nil {
				t.Error(err)
			}
			if reserved {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}([]*Store{s, other}[i%2])
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("%d callers reserved one key", wins)
	}
}

func TestMessageRingBuffer(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	for i := 1; i <= MessageLogKeep+10; i++ {
		ins, err := s.LogMessage(ctx, Message{ConversationID: "A", Direction: DirectionIn, MessageID: fmt.Sprint(i),
			Sender: "alex", Text: fmt.Sprint("m", i), At: t0.Add(time.Duration(i) * time.Second)})
		if err != nil || !ins {
			t.Fatalf("insert %d: %v %v", i, ins, err)
		}
	}
	for i := 1; i <= 3; i++ {
		s.LogMessage(ctx, Message{ConversationID: "B", Direction: DirectionOut, MessageID: fmt.Sprint(i), At: t0})
	}
	if ins, _ := s.LogMessage(ctx, Message{ConversationID: "B", Direction: DirectionOut, MessageID: "1", At: t0}); ins {
		t.Fatal("replayed message inserted")
	}
	// The same id in the other direction is a different message.
	if ins, _ := s.LogMessage(ctx, Message{ConversationID: "B", Direction: DirectionIn, MessageID: "1", At: t0}); !ins {
		t.Fatal("other direction refused")
	}
	all, err := s.ReadMessages(ctx, "A", 10000)
	if err != nil || len(all) != MessageLogKeep {
		t.Fatalf("A kept %d, %v", len(all), err)
	}
	if all[0].MessageID != "11" || all[len(all)-1].MessageID != fmt.Sprint(MessageLogKeep+10) {
		t.Fatalf("A range %s..%s", all[0].MessageID, all[len(all)-1].MessageID)
	}
	last, _ := s.ReadMessages(ctx, "A", 2)
	if len(last) != 2 || last[0].MessageID != "509" || last[1].Text != "m510" || !last[1].At.Equal(t0.Add(510*time.Second)) {
		t.Fatalf("newest two oldest first: %+v", last)
	}
	if b, _ := s.ReadMessages(ctx, "B", 100); len(b) != 4 {
		t.Fatalf("B has %d", len(b))
	}
	if _, err := s.LogMessage(ctx, Message{ConversationID: "A", Direction: "sideways", MessageID: "x"}); err == nil {
		t.Fatal("bad direction accepted")
	}
}

func TestMessageRingBufferConcurrentWriters(t *testing.T) {
	s, path := open(t)
	other := openAt(t, path)
	var wg sync.WaitGroup
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			st := []*Store{s, other}[w%2]
			for i := 0; i < 80; i++ {
				if _, err := st.LogMessage(context.Background(), Message{ConversationID: "C", Direction: DirectionIn,
					MessageID: fmt.Sprintf("%d-%d", w, i), At: t0}); err != nil {
					t.Error(err)
					return
				}
			}
		}(w)
	}
	wg.Wait()
	var n int
	s.db.QueryRow(`SELECT count(*) FROM messages WHERE conversation_id = 'C'`).Scan(&n)
	if n != MessageLogKeep {
		t.Fatalf("kept %d after 640 concurrent inserts", n)
	}
}

func TestTopics(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if err := s.RecordTopic(ctx, "Ops", 10, "yardmaster", t0); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordTopic(ctx, "ops", 10, "secretary", t0.Add(time.Minute)); err != nil {
		t.Fatalf("same topic again: %v", err)
	}
	if err := s.RecordTopic(ctx, "OPS", 11, "x", t0); !errors.Is(err, ErrTopicNameTaken) {
		t.Fatalf("name taken: %v", err)
	}
	if ins, _ := s.AddAutoTopic(ctx, 20, "yardmaster", t0); !ins {
		t.Fatal("auto topic not added")
	}
	if ins, _ := s.AddAutoTopic(ctx, 20, "other", t0); ins {
		t.Fatal("auto topic added twice")
	}
	if err := s.RecordTopic(ctx, "web", 20, "x", t0); !errors.Is(err, ErrThreadTaken) {
		t.Fatalf("thread taken: %v", err)
	}
	if ok, _ := s.SetAutoTopicName(ctx, 20, "ops", true, true, t0); !ok {
		t.Fatal("auto name not set")
	}
	if ok, _ := s.SetAutoTopicName(ctx, 20, "later", false, true, t0); ok {
		t.Fatal("unnamedOnly overwrote a name")
	}
	if ok, _ := s.SetAutoTopicName(ctx, 10, "x", false, false, t0); ok {
		t.Fatal("configured topic renamed as auto")
	}
	// An auto topic may share a configured topic's name.
	cfg, ok, _ := s.ConfiguredTopic(ctx, "OPS")
	if !ok || cfg.ThreadID != 10 || cfg.Crew != "secretary" || cfg.Kind != TopicConfigured || !cfg.CreatedAt.Equal(t0) {
		t.Fatalf("configured: %+v", cfg)
	}
	auto, ok, _ := s.TopicByThread(ctx, 20)
	if !ok || auto.Name != "ops" || !auto.NameImplicit || auto.Kind != TopicAuto {
		t.Fatalf("auto: %+v", auto)
	}
	all, _ := s.Topics(ctx)
	if len(all) != 2 || all[0].ThreadID != 10 || all[1].ThreadID != 20 {
		t.Fatalf("topics: %+v", all)
	}
	s.DeleteTopic(ctx, 20)
	if _, ok, _ := s.TopicByThread(ctx, 20); ok {
		t.Fatal("topic not deleted")
	}
	if err := s.RecordTopic(ctx, "Отчёты", 12, "x", t0); err != nil || !errors.Is(s.RecordTopic(ctx, "ОТЧЁТЫ", 13, "x", t0), ErrTopicNameTaken) {
		t.Fatalf("cyrillic name not folded: %v", err)
	}
	if err := s.RecordTopic(ctx, "x", 0, "c", t0); err == nil {
		t.Fatal("thread 0 accepted")
	}
}

func TestPins(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if _, ok, _ := s.Pin(ctx, "yard"); ok {
		t.Fatal("unset pin found")
	}
	if err := s.PutPin(ctx, Pin{Slot: "yard", MessageID: 42, ContentHash: "h1", Revision: 1}, t0); err != nil {
		t.Fatal(err)
	}
	p, ok, _ := s.Pin(ctx, "yard")
	if !ok || p.MessageID != 42 || p.ContentHash != "h1" || p.Generation != 1 || p.Revision != 1 {
		t.Fatalf("pin: %+v", p)
	}
	s.PutPin(ctx, Pin{Slot: "yard", Generation: 2}, t0)
	if p, _, _ = s.Pin(ctx, "yard"); p.MessageID != 0 || p.ContentHash != "" || p.Generation != 2 {
		t.Fatalf("unpinned: %+v", p)
	}
	s.DeletePin(ctx, "yard")
	if _, ok, _ := s.Pin(ctx, "yard"); ok {
		t.Fatal("pin not deleted")
	}
}

func TestCards(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if err := s.PutCard(ctx, Card{MessageID: 100, CardID: "bead-1#1", LegacyID: "ask:abc", Kind: "decision", ConversationID: "c"}, t0); err != nil {
		t.Fatal(err)
	}
	if err := s.PutCard(ctx, Card{MessageID: 101, CardID: "bead-1#1", Kind: "decision", ConversationID: "c"}, t0); err != nil {
		t.Fatal(err)
	}
	if err := s.PutCard(ctx, Card{MessageID: 102, CardID: "x", LegacyID: "run:1", Kind: "run", ConversationID: "c"}, t0); err == nil {
		t.Fatal("bad legacy id accepted")
	}
	if err := s.PutCard(ctx, Card{MessageID: 103, CardID: "y", LegacyID: "ask:abc", Kind: "run", ConversationID: "c"}, t0); err == nil {
		t.Fatal("legacy id mapped twice")
	}
	c, ok, _ := s.CardByLegacyID(ctx, "ask:abc")
	if !ok || c.MessageID != 100 || c.State != CardOpen || !c.ClosedAt.IsZero() {
		t.Fatalf("legacy: %+v", c)
	}
	n, err := s.CloseCard(ctx, "bead-1#1", t0.Add(time.Hour))
	if err != nil || n != 2 {
		t.Fatalf("closed %d %v", n, err)
	}
	if n, _ = s.CloseCard(ctx, "bead-1#1", t0); n != 0 {
		t.Fatal("closed twice")
	}
	c, _, _ = s.CardByMessage(ctx, 101)
	if c.State != CardClosed || !c.ClosedAt.Equal(t0.Add(time.Hour)) {
		t.Fatalf("closed card: %+v", c)
	}
	s.PutCard(ctx, Card{MessageID: 101, CardID: "bead-1#2", Kind: "decision", ConversationID: "c"}, t0.Add(2*time.Hour))
	c, _, _ = s.CardByMessage(ctx, 101)
	if c.State != CardOpen || c.CardID != "bead-1#2" || !c.ClosedAt.IsZero() || !c.CreatedAt.Equal(t0) {
		t.Fatalf("re-pointed card: %+v", c)
	}
	msgs, _ := s.CardMessages(ctx, "bead-1#1")
	if len(msgs) != 1 || msgs[0].MessageID != 100 {
		t.Fatalf("card messages: %+v", msgs)
	}
}

func TestReadStates(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if ins, _ := s.MarkLanded(ctx, 5, "c", t0); !ins {
		t.Fatal("not landed")
	}
	if ins, _ := s.MarkLanded(ctx, 5, "c", t0.Add(time.Hour)); ins {
		t.Fatal("landed twice")
	}
	s.MarkLanded(ctx, 6, "c", t0)
	s.MarkLanded(ctx, 7, "d", t0)
	if moved, _ := s.AdvanceReadState(ctx, 5, ReadRead, t0.Add(time.Minute)); !moved {
		t.Fatal("not read")
	}
	if moved, _ := s.AdvanceReadState(ctx, 5, ReadRead, t0.Add(2*time.Minute)); moved {
		t.Fatal("read twice")
	}
	if moved, _ := s.AdvanceReadState(ctx, 5, ReadDone, t0.Add(3*time.Minute)); !moved {
		t.Fatal("not done")
	}
	if moved, _ := s.AdvanceReadState(ctx, 5, ReadRead, t0.Add(4*time.Minute)); moved {
		t.Fatal("moved back from done")
	}
	r, _, _ := s.ReadStateOf(ctx, 5)
	if r.State != ReadDone || !r.ReadAt.Equal(t0.Add(time.Minute)) || !r.DoneAt.Equal(t0.Add(3*time.Minute)) {
		t.Fatalf("read state: %+v", r)
	}
	s.AdvanceReadState(ctx, 6, ReadDone, t0.Add(time.Minute))
	if r, _, _ = s.ReadStateOf(ctx, 6); !r.ReadAt.Equal(t0.Add(time.Minute)) || !r.DoneAt.Equal(t0.Add(time.Minute)) {
		t.Fatalf("done without read: %+v", r)
	}
	if _, err := s.AdvanceReadState(ctx, 99, ReadRead, t0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown message: %v", err)
	}
	if _, err := s.AdvanceReadState(ctx, 7, ReadLanded, t0); err == nil {
		t.Fatal("landed accepted as an advance")
	}
	if ok, _ := s.SetNudgeOffer(ctx, 7, OfferOffered, 700, t0); !ok {
		t.Fatal("offer not set")
	}
	if _, err := s.SetNudgeOffer(ctx, 7, "maybe", 0, t0); err == nil {
		t.Fatal("bad offer accepted")
	}
	s.MarkLanded(ctx, 8, "d", t0)
	unread, _ := s.Unread(ctx, "d")
	if len(unread) != 2 || unread[0].MessageID != 7 || unread[0].Offer != OfferOffered || unread[0].OfferMessageID != 700 {
		t.Fatalf("unread: %+v", unread)
	}
	s.Land(ctx, ReadState{MessageID: 9, ConversationID: "d:topic:3", ThreadID: 3, Seq: 41, Crew: "ops"}, t0)
	open, _ := s.OpenReadStates(ctx)
	if len(open) != 3 || open[2].Seq != 41 || open[2].Crew != "ops" || open[2].ThreadID != 3 {
		t.Fatalf("open read states: %+v", open)
	}
}

// LastInbound is the newest Telegram message accepted, by conversation or
// at all; a transcript's relay id is no message.
func TestLastInbound(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if _, ok, _ := s.LastInbound(ctx, ""); ok {
		t.Fatal("last inbound of an empty log")
	}
	for _, m := range []Message{{ConversationID: "c", Direction: DirectionIn, MessageID: "5"},
		{ConversationID: "d", Direction: DirectionIn, MessageID: "9"},
		{ConversationID: "c", Direction: DirectionOut, MessageID: "11"},
		{ConversationID: "c", Direction: DirectionIn, MessageID: "6-transcript"}} {
		m.At = t0
		if _, err := s.LogMessage(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	if id, _, _ := s.LastInbound(ctx, "c"); id != 5 {
		t.Fatalf("last inbound of c: %d", id)
	}
	if id, _, _ := s.LastInbound(ctx, ""); id != 9 {
		t.Fatalf("last inbound: %d", id)
	}
}

func TestPeerMail(t *testing.T) {
	s, path := open(t)
	ctx := context.Background()
	for _, step := range []struct {
		scope string
		in    int64
		want  int64
	}{{PeerOutbox, 4, 4}, {PeerOutbox, 2, 4}, {PeerInbound, 1, 1}, {PeerOutbox, 9, 9}} {
		got, err := s.AdvancePeerCursor(ctx, step.scope, "mars", step.in, t0)
		if err != nil || got != step.want {
			t.Fatalf("%s %d: %d %v", step.scope, step.in, got, err)
		}
	}
	if v, ok, _ := s.PeerCursor(ctx, PeerInbound, "mars"); !ok || v != 1 {
		t.Fatalf("inbound %d", v)
	}
	if _, ok, _ := s.PeerCursor(ctx, PeerInbound, "venus"); ok {
		t.Fatal("unknown peer has a cursor")
	}
	if _, err := s.AdvancePeerCursor(ctx, "thread", "mars", 1, t0); err == nil {
		t.Fatal("thread scope accepted as a cursor")
	}
	if err := s.PutPeerThread(ctx, PeerThread{Peer: "mars", Key: "letter-7", ThreadID: 30, MessageID: 300}, t0); err != nil {
		t.Fatal(err)
	}
	s.PutPeerThread(ctx, PeerThread{Peer: "mars", Key: "letter-7", ThreadID: 30, MessageID: 301}, t0)
	th, ok, _ := s.PeerThreadOf(ctx, "mars", "letter-7")
	if !ok || th.ThreadID != 30 || th.MessageID != 301 {
		t.Fatalf("thread: %+v", th)
	}
	if err := s.PutPeerThread(ctx, PeerThread{Peer: "mars"}, t0); err == nil {
		t.Fatal("empty key accepted")
	}
	if err := s.PutPeerMailOut(ctx, "mars", "w1", 21, t0); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.QueuePeerMailOut(ctx, "mars", "w1", t0); err != nil || !ok {
		t.Fatalf("queue out: %v %v", ok, err)
	}
	if _, outOK, _ := s.PeerMailOut(ctx, "mars", "w1"); outOK || s.SavePeerMailPendingBody(ctx, 21, "yardmaster", "clerk", "hi", []string{"a.txt"}, t0) != nil ||
		s.ReschedulePeerMailPending(ctx, 21, 1, t0.Add(time.Minute), t0) != nil {
		t.Fatal("pending update failed")
	}
	s2 := reopen(t, s, path)
	if p, ok, err := s2.NextPeerMailPending(ctx); err != nil || !ok || p.Seq != 21 || !p.Ready || p.Attempts != 1 || len(p.Files) != 1 || p.Files[0] != "a.txt" ||
		s2.CompletePeerMailPending(ctx, 21, PeerThread{Peer: "mars", Key: "21", ThreadID: 5, MessageID: 77}, t0) != nil {
		t.Fatalf("pending reopen/complete: %+v %v %v", p, ok, err)
	}
	_, stillPending, _ := s2.NextPeerMailPending(ctx)
	if th, ok, _ := s2.PeerThreadOf(ctx, "mars", "21"); stillPending || !ok || th.MessageID != 77 {
		t.Fatalf("complete: pending=%v thread=%+v %v", stillPending, th, ok)
	}
}

func TestRunGC(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	now := t0.Add(100 * 24 * time.Hour)
	day := 24 * time.Hour
	for key, age := range map[string]time.Duration{"old": 31 * day, "edge": 30*day - time.Minute, "new": day} {
		s.ReserveDelivery(ctx, key, "fp", now.Add(-age))
	}
	s.ReserveDelivery(ctx, "touched", "fp", now.Add(-40*day))
	s.FinishDelivery(ctx, "touched", DeliverySent, "", now.Add(-day))

	for mid, ago := range map[int64]time.Duration{1: 15 * day, 2: 13 * day, 3: 0} {
		s.PutCard(ctx, Card{MessageID: mid, CardID: fmt.Sprint("card", mid), Kind: "decision", ConversationID: "c"}, now.Add(-100*day))
		if ago > 0 {
			s.CloseCard(ctx, fmt.Sprint("card", mid), now.Add(-ago))
		}
	}

	s.MarkLanded(ctx, 10, "c", now.Add(-8*day)) // pruned
	s.MarkLanded(ctx, 11, "c", now.Add(-6*day)) // kept
	s.MarkLanded(ctx, 12, "c", now.Add(-9*day))
	s.AdvanceReadState(ctx, 12, ReadRead, now.Add(-time.Hour)) // touched recently: kept
	s.AddChecklist(ctx, Checklist{MessageID: 20, ConversationID: "c", Title: "old"}, "old", now.Add(-31*day))
	s.AddChecklist(ctx, Checklist{MessageID: 21, ConversationID: "c", Title: "new"}, "new", now.Add(-day))
	r, err := s.RunGC(ctx, now)
	if err != nil || r != (GCResult{Deliveries: 1, Cards: 1, ReadStates: 1, Checklists: 1}) {
		t.Fatalf("gc %+v %v", r, err)
	}
	if _, e20 := s.Checklist(ctx, 20); !errors.Is(e20, ErrNotFound) {
		t.Fatalf("old checklist: %v", e20)
	} else if _, e21 := s.Checklist(ctx, 21); e21 != nil {
		t.Fatalf("new checklist: %v", e21)
	}
	for key, want := range map[string]bool{"old": false, "edge": true, "new": true, "touched": true} {
		if _, ok, _ := s.Delivery(ctx, key); ok != want {
			t.Errorf("delivery %s kept=%v", key, ok)
		}
	}
	for mid, want := range map[int64]bool{1: false, 2: true, 3: true} {
		if _, ok, _ := s.CardByMessage(ctx, mid); ok != want {
			t.Errorf("card %d kept=%v", mid, ok)
		}
	}
	for mid, want := range map[int64]bool{10: false, 11: true, 12: true} {
		if _, ok, _ := s.ReadStateOf(ctx, mid); ok != want {
			t.Errorf("read state %d kept=%v", mid, ok)
		}
	}
	if r, _ := s.RunGC(ctx, now); r != (GCResult{}) {
		t.Fatalf("second gc %+v", r)
	}
	s.ReserveDeliveryIn(ctx, "wild", "fp", "42:topic:7", now)
	s.FinishDelivery(ctx, "wild", DeliverySent, "101,102", now)
	for id, want := range map[string]bool{"102": true, "%": false, "_": false, "1_1": false, "1%2": false} {
		if c, ok, err := s.OutboundConversation(ctx, id); err != nil || ok != want || (want && c != "42:topic:7") {
			t.Fatalf("OutboundConversation(%q) = %q %v %v", id, c, ok, err)
		}
	}
}

func TestRunGCKeepsChecklistWithPendingBatch(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	s.ReserveDelivery(ctx, "ck", "fp", t0)
	s.AddChecklist(ctx, Checklist{MessageID: 30, ConversationID: "c", Title: "old"}, "ck", t0)
	c := Checklist{MessageID: 30, Title: "old", LastTap: "b1", Tasks: []ChecklistTask{{ID: "a", Text: "A", Done: true}}}
	s.EditChecklist(ctx, c, &c.Tasks[0], t0, time.Minute)
	if r, _ := s.RunGC(ctx, t0.Add(31*24*time.Hour)); r.Checklists != 0 {
		t.Fatalf("gc pruned a checklist with a pending batch: %+v", r)
	}
	if b, ok, _ := s.NextChecklistBatch(ctx); !ok || b.ID != "b1" {
		t.Fatalf("pending batch after gc: %+v %v", b, ok)
	}
}

func TestMigratesAV1DatabaseToCardButtons(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "v1.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at INTEGER NOT NULL) STRICT`); err != nil {
		t.Fatal(err)
	}
	if err := apply(ctx, db, migrations[0], t0); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO cards (message_id, card_id, kind, conversation_id, state, created_at, updated_at)
		VALUES (7, 'ask:b:1', 'ask', '42', 'open', 0, 0); INSERT INTO topics (thread_id, name, kind, crew, created_at, updated_at)
		VALUES (5, 'Отчёты', 'configured', 'old', 0, 1), (6, 'отчёты', 'configured', 'new', 0, 2)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	s := openAt(t, path)
	c, ok, err := s.CardByMessage(ctx, 7)
	if err != nil || !ok || c.Guard != "" || c.CardID != "ask:b:1" {
		t.Fatalf("v1 card after v2: %+v %v %v", c, ok, err)
	}
	if got, _, _ := s.ConfiguredTopic(ctx, "ОТЧЁТЫ"); got.ThreadID != 6 {
		t.Fatalf("v4 kept not the newer of two Unicode-folded topics: %+v", got)
	}
	if err := s.PutCardButtons(ctx, 7, []CardButton{{Token: "tttttttttttttttttttttt", ChatID: 42, MessageID: 7, CardID: "ask:b:1", Verb: "pick"}}, t0); err != nil {
		t.Fatal(err)
	}
}

func TestCardButtons(t *testing.T) {
	s, path := open(t)
	ctx := context.Background()
	tok := func(c byte) string { return strings.Repeat(string(c), 22) }
	card := Card{MessageID: 10, CardID: "ask:b:1", Kind: "ask", ConversationID: "42", Guard: "open/t1"}
	bs := []CardButton{
		{Token: tok('a'), ChatID: 42, MessageID: 10, CardID: "ask:b:1", Guard: "open/t1", Verb: "pick", Choice: 2},
		{Token: tok('b'), ChatID: 42, MessageID: 10, CardID: "ask:b:1", Guard: "open/t1", Verb: "refresh"},
	}
	if err := s.BindCard(ctx, card, bs, t0); err != nil {
		t.Fatal(err)
	}
	b, ok, err := s.CardButtonByToken(ctx, tok('a'))
	if err != nil || !ok || b.MessageID != 10 || b.Verb != "pick" || b.Choice != 2 || b.Guard != "open/t1" || b.ChatID != 42 {
		t.Fatalf("button %+v %v %v", b, ok, err)
	}
	if c, _, _ := s.CardByMessage(ctx, 10); c.Guard != "open/t1" {
		t.Fatalf("guard %q", c.Guard)
	}
	// A redraw replaces every button of the message.
	card.Guard = "open/t2"
	if err := s.BindCard(ctx, card, []CardButton{{Token: tok('c'), ChatID: 42, MessageID: 10, CardID: "ask:b:1", Guard: "open/t2", Verb: "pick"}}, t0); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.CardButtonByToken(ctx, tok('a')); ok {
		t.Fatal("old button kept")
	}
	if got, _ := s.CardButtons(ctx, 10); len(got) != 1 || got[0].Token != tok('c') {
		t.Fatalf("buttons %+v", got)
	}
	// A button bound to another message, a short token, or no verb is refused.
	for _, bad := range []CardButton{
		{Token: tok('d'), MessageID: 11, Verb: "pick"},
		{Token: "short", MessageID: 10, Verb: "pick"},
		{Token: tok('e'), MessageID: 10},
	} {
		if err := s.PutCardButtons(ctx, 10, []CardButton{bad}, t0); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	replacement := card
	replacement.MessageID = 11
	if err := s.BindCard(ctx, replacement, bs, t0, card.MessageID); err == nil {
		t.Fatal("replacement accepted buttons bound to the old message")
	}
	if got, _ := s.CardButtons(ctx, 10); len(got) != 1 || got[0].Token != tok('c') {
		t.Fatalf("a failed write changed the buttons: %+v", got)
	}
	open, _ := s.OpenCards(ctx)
	if len(open) != 1 || open[0].MessageID != 10 {
		t.Fatalf("open %+v", open)
	}
	// Closing keeps only the buttons named.
	closed, err := s.CloseCardMessage(ctx, 10, []CardButton{{Token: tok('f'), ChatID: 42, MessageID: 10, Verb: "page"}}, t0)
	if err != nil || !closed {
		t.Fatalf("close %v %v", closed, err)
	}
	if again, _ := s.CloseCardMessage(ctx, 10, nil, t0); again {
		t.Fatal("closed twice")
	}
	if got, _ := s.CardButtons(ctx, 10); len(got) != 0 {
		t.Fatalf("buttons after second close %+v", got)
	}
	if open, _ := s.OpenCards(ctx); len(open) != 0 {
		t.Fatalf("open after close %+v", open)
	}
	// GC drops a button of no open message once it is as old as a closed card.
	s.PutCardButtons(ctx, 99, []CardButton{{Token: tok('g'), MessageID: 99, Verb: "page"}}, t0)
	s.BindCard(ctx, Card{MessageID: 12, CardID: "x", Kind: "ask", ConversationID: "42"},
		[]CardButton{{Token: tok('h'), MessageID: 12, Verb: "pick"}}, t0)
	r, err := s.RunGC(ctx, t0.Add(ClosedCardTTL+time.Hour))
	if err != nil || r.Buttons != 1 {
		t.Fatalf("gc %+v %v", r, err)
	}
	if _, ok, _ := s.CardButtonByToken(ctx, tok('h')); !ok {
		t.Fatal("gc dropped an open card's button")
	}
	_, _, _ = s.ReserveDelivery(ctx, "card:k1", "fp", t0)
	bad := Card{MessageID: 15, CardID: "ask:b:2", Kind: "ask", ConversationID: "42", Guard: "open/t1"}
	errBad := s.BindCardDelivery(ctx, "card:k1", bad, []CardButton{{Token: "short", MessageID: 15, Verb: "pick"}}, t0)
	if d, _, _ := s.Delivery(ctx, "card:k1"); errBad == nil || d.Status != DeliveryPending ||
		s.BindCardDelivery(ctx, "card:k1", bad, []CardButton{{Token: tok('z'), ChatID: 42, MessageID: 15, CardID: "ask:b:2", Guard: "open/t1", Verb: "pick"}}, t0) != nil {
		t.Fatalf("BindCardDelivery rollback/commit: err=%v d=%+v", errBad, d)
	}
	s2 := reopen(t, s, path)
	d, dok, _ := s2.Delivery(ctx, "card:k1")
	if b, bok, _ := s2.CardButtonByToken(ctx, tok('z')); !dok || d.Status != DeliverySent || d.Receipt != "15" || !bok || b.MessageID != 15 {
		t.Fatalf("reopen atomic bind: d=%+v b=%+v", d, b)
	}
}
