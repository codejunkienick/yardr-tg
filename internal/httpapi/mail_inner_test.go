package httpapi

import (
	"testing"
	"yardr-tg/internal/yard"
)

func TestPeerReadbackRetry(t *testing.T) {
	refuse := func(code string) error { return &yard.CallError{Method: "EventsSince", Code: code} }
	cases := map[error]bool{refuse("replacing"): true, refuse("forbidden"): false, yard.ErrUnavailable: true}
	for err, want := range cases {
		if got := peerReadbackRetry(err); got != want {
			t.Errorf("%v: %v, want %v", err, got, want)
		}
	}
}
