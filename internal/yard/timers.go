package yard

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Timer is the read view of one live native timer (yardr store.Timer):
// who set it, who is told, when it fires next, and what drops it first.
// Fired and set-at bookkeeping are not read.
type Timer struct {
	ID     string    `json:"id"`
	By     string    `json:"by"`
	To     string    `json:"to"`
	ToUser bool      `json:"to_user"`
	Reason string    `json:"reason"`
	Due    time.Time `json:"due"`
	// Every is the native period spelling ("1h", "1d"), "" for a one-shot;
	// Ends is when a recurring timer stops.
	Every  string       `json:"every"`
	Ends   *time.Time   `json:"ends"`
	Unless *TimerUnless `json:"unless"`
}

// TimerUnless drops a timer when its bead closes or, with a stage, when the
// bead reaches or passes that stage.
type TimerUnless struct {
	Bead  string `json:"bead"`
	Stage string `json:"stage"`
}

// decodeTimer reads one row. Errors name the field, never its value.
func decodeTimer(raw json.RawMessage) (Timer, error) {
	type plain Timer
	// Due and Ends here shadow plain's, so a bad time is named by field.
	var w struct {
		plain
		Due  *string `json:"due"`
		Ends *string `json:"ends"`
	}
	if err := json.Unmarshal(raw, &w); err != nil {
		return Timer{}, errors.New(jsonWhere(err))
	}
	t := Timer(w.plain)
	if w.Due == nil {
		return Timer{}, errors.New("field due: missing")
	}
	var err error
	if t.Due, err = time.Parse(time.RFC3339Nano, *w.Due); err != nil {
		return Timer{}, errors.New("field due: not a time")
	}
	if w.Ends != nil {
		ends, err := time.Parse(time.RFC3339Nano, *w.Ends)
		if err != nil {
			return Timer{}, errors.New("field ends: not a time")
		}
		t.Ends = &ends
	}
	return t, nil
}

// decodeTimers reads the Timers result: a list, each row whole. A null or
// absent result is not an empty list.
func decodeTimers(rows []json.RawMessage) ([]Timer, error) {
	if rows == nil {
		return nil, errors.New("yard Timers: result: no list")
	}
	out := make([]Timer, len(rows))
	for i, raw := range rows {
		t, err := decodeTimer(raw)
		if err != nil {
			return nil, fmt.Errorf("yard Timers: row %d: %w", i, err)
		}
		out[i] = t
	}
	return out, nil
}
