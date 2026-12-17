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
	// Retrying q1 past q2 keeps q1 ahead of q2 for mid 2 while mid 3 still drains.
	if sealed, err := s.SealChecklistBatch(ctx, "q1"); err != nil || !sealed {
		t.Fatalf("seal q1: %v %v", sealed, err)
	}
	c2 := Checklist{MessageID: 3, ConversationID: "42:topic:7", ThreadID: 7, Title: "Other", Interactive: true,
		ButtonToken: "r2", Tasks: []ChecklistTask{{ID: "a", Text: "A", Done: true}}, LastTap: "q3"}
	_, _, _ = s.ReserveDelivery(ctx, "k2", "fp2", t0)
	if err := s.FinishChecklistBatch(ctx, "q1", due.Add(30*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := s.AddChecklist(ctx, c2, "k2", t0); err != nil {
		t.Fatal(err)
	}
	if err := s.EditChecklist(ctx, c2, &c2.Tasks[0], t0.Add(15*time.Second), quiet); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"q3", "q1", "q2"} {
		if got, ok, err := s.NextChecklistBatch(ctx); err != nil || !ok || got.ID != want || s.FinishChecklistBatch(ctx, got.ID, time.Time{}) != nil {
			t.Fatalf("next batch = %q ok=%v err=%v, want %q", got.ID, ok, err, want)
		}
	}
}
