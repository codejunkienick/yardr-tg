package relay

import (
	"testing"

	"yardr-tg/internal/yard"
)

// handoff_notices = false silences the Telegram notice while crew_started
// still advances the cursor, so re-enabling never replays old handoffs.
func TestHandoffNotices(t *testing.T) {
	yes, no := true, false
	for _, tc := range []struct {
		name  string
		set   *bool
		sends int
	}{
		{"omitted", nil, 1},
		{"true", &yes, 1},
		{"false", &no, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr, ctx := newTestRelay(t, false), t.Context()
			tr.r.cfg.Yardr.HandoffNotices = tc.set
			if err := tr.r.handoff(ctx, yard.Event{Seq: 5, Kind: "handoff", Actor: "c"}, crewEvent{Crew: "c"}); err != nil {
				t.Fatal(err)
			}
			if got := len(tr.tg.Called("sendMessage")); got != tc.sends {
				t.Fatalf("sendMessage calls %d, want %d", got, tc.sends)
			}
			if err := tr.r.handoff(ctx, yard.Event{Seq: 6, Kind: "crew_started"}, crewEvent{Crew: "c"}); err != nil {
				t.Fatal(err)
			}
			if started, _, err := tr.st.Cursor(ctx, CrewHandoffKeyPrefix+"c"); err != nil || started != 6 {
				t.Fatalf("cursor %d, %v, want 6", started, err)
			}
		})
	}
}
