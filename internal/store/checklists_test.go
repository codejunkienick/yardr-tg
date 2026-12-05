package store

import (
	"reflect"
	"testing"
	"time"
)

func TestChecklistPersistsPendingTap(t *testing.T) {
	s, path := open(t)
	ctx := t.Context()
	key := "checklist-key"
	if _, reserved, err := s.ReserveDelivery(ctx, key, "fingerprint", t0); err != nil || !reserved {
		t.Fatalf("reserve: %v %v", reserved, err)
	}
	c := Checklist{MessageID: 2, ConversationID: "42:topic:7", ThreadID: 7, Title: "Ship", Interactive: true,
		ButtonToken: "revision", Tasks: []ChecklistTask{{ID: "build", Text: "Build"}, {ID: "test", Text: "Test", Done: true}}}
	if err := s.AddChecklist(ctx, c, key, t0); err != nil {
		t.Fatal(err)
	}
	c.LastTap, c.Tasks[0].Done = "q1", true
	quiet := 20 * time.Second
	due := t0.Add(quiet)
	if err := s.EditChecklist(ctx, c, &c.Tasks[0], t0, quiet); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got, err := s.Checklist(ctx, 2); err != nil || !reflect.DeepEqual(got, c) {
		t.Fatalf("checklist after reopen: %+v %v", got, err)
	}
	if d, ok, err := s.Delivery(ctx, key); err != nil || !ok || d.Status != DeliverySent || d.Receipt != "2" {
		t.Fatalf("receipt after reopen: %+v %v %v", d, ok, err)
	}
	batch, ok, err := s.NextChecklistBatch(ctx)
	if err != nil || !ok || batch.ID != "q1" || !batch.Due.Equal(due) || len(batch.Changes) != 1 ||
		batch.Changes[0] != (ChecklistChange{ChecklistTask: c.Tasks[0]}) {
		t.Fatalf("pending after reopen: %+v %v %v", batch, ok, err)
	}
	// A tap after the quiet window starts another batch even if delivery is busy.
	c.LastTap, c.Tasks[0].Done = "q2", false
	if err := s.EditChecklist(ctx, c, &c.Tasks[0], due.Add(time.Second), quiet); err != nil {
		t.Fatal(err)
	}
	if got, _, err := s.NextChecklistBatch(ctx); err != nil || !reflect.DeepEqual(got, batch) {
		t.Fatalf("elapsed batch replaced: %+v %v", got, err)
	}
}
