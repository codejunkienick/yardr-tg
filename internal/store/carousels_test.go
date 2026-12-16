package store

import (
	"testing"
	"time"
)

func TestCarouselsLifecycleAndGC(t *testing.T) {
	ctx := t.Context()
	s, _ := open(t)

	if _, ok, err := s.ReserveDeliveryIn(ctx, "k-car", "fp1", "1001", t0); err != nil || !ok {
		t.Fatalf("reserve: ok=%v err=%v", ok, err)
	}
	c := Carousel{
		ID:             "a1b2c3d4e5f60708",
		ConversationID: "1001",
		ThreadID:       77,
		MessageID:      55,
		CurrentPage:    0,
		Format:         "html",
		Pages: []CarouselPage{
			{Attachment: "/tmp/a.png", Kind: "photo", FileID: "fid-0", Text: "<b>One</b>"},
			{Attachment: "/tmp/b.png", Kind: "photo", Text: "Two"},
		},
		PickLabel: "Pick this",
		Actions:   []CarouselAction{{Text: "Other", Value: "other"}},
	}
	if err := s.AddCarousel(ctx, c, "k-car", t0); err != nil {
		t.Fatalf("add: %v", err)
	}
	got, ok, err := s.CarouselByMessageID(ctx, 55)
	if err != nil || !ok || got.ID != c.ID || len(got.Pages) != 2 || got.Pages[0].FileID != "fid-0" || got.ThreadID != 77 {
		t.Fatalf("by message id: ok=%v err=%v got=%+v", ok, err, got)
	}
	got.Pages[1].FileID = "fid-1"
	if err := s.UpdateCarouselPage(ctx, c.ID, 1, got.Pages, "q1", t0.Add(time.Minute)); err != nil {
		t.Fatalf("update page: %v", err)
	}
	got, ok, err = s.Carousel(ctx, c.ID)
	if err != nil || !ok || got.CurrentPage != 1 || got.Pages[1].FileID != "fid-1" || got.LastCallbackID != "q1" {
		t.Fatalf("after flip: ok=%v err=%v got=%+v", ok, err, got)
	}
	won, err := s.CloseCarousel(ctx, c.ID, "pick", t0.Add(2*time.Minute))
	if err != nil || !won {
		t.Fatalf("first close: won=%v err=%v", won, err)
	}
	if won2, err := s.CloseCarousel(ctx, c.ID, "other", t0.Add(3*time.Minute)); err != nil || won2 {
		t.Fatalf("second close should be noop: won=%v err=%v", won2, err)
	}
	got, _, _ = s.Carousel(ctx, c.ID)
	if !got.Closed || got.PickedValue != "pick" {
		t.Fatalf("closed state: %+v", got)
	}
	res, err := s.RunGC(ctx, t0.Add(DeliveryTTL+time.Hour))
	if err != nil || res.Carousels != 1 {
		t.Fatalf("gc: res=%+v err=%v", res, err)
	}
	if _, ok, err := s.Carousel(ctx, c.ID); err != nil || ok {
		t.Fatalf("expected pruned carousel: ok=%v err=%v", ok, err)
	}
}
