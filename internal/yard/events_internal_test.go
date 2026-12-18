package yard

import (
	"strings"
	"testing"
)

func TestParseEventRefusesNamingTheField(t *testing.T) {
	cases := map[string]string{
		`{"seq":0,"kind":"k","actor":"a","at":"2026-12-02T10:00:00Z"}`:                    "seq",
		`{"kind":"k","actor":"a","at":"2026-12-02T10:00:00Z"}`:                            "seq",
		`{"seq":1,"kind":"k","actor":"","at":"2026-12-02T10:00:00Z"}`:                     "actor",
		`{"seq":1,"kind":"k","actor":"a","at":"sekrit"}`:                                  "at",
		`{"seq":1,"kind":"k","actor":"a","at":"2026-12-02T10:00:00Z","bead":""}`:          "bead",
		`{"seq":1,"kind":"k","actor":"a","at":"2026-12-02T10:00:00Z","data":"sekrit"}`:    "data",
		`{"seq":"sekrit","kind":"k","actor":"a","at":"2026-12-02T10:00:00Z"}`:             "seq",
		`{"seq":1,"kind":"k","actor":"a","at":"2026-12-02T10:00:00Z"`:                     "JSON",
		`{"seq":18446744073709551616,"kind":"k","actor":"a","at":"2026-12-02T10:00:00Z"}`: "seq",
		`["sekrit"]`: "JSON",
	}
	for line, field := range cases {
		_, err := parseEvent([]byte(line))
		if err == nil || !strings.Contains(err.Error(), field) || strings.Contains(err.Error(), "sekrit") {
			t.Errorf("%s: err %v, want one naming %s", line, err, field)
		}
	}
	e, err := parseEvent([]byte(`{"seq":7,"kind":"k","actor":"a","at":"2026-12-02T10:00:00.5+05:00","bead":null,"data":null,"new":{}}`))
	if err != nil || e.Seq != 7 || e.Bead != "" || e.Data != nil {
		t.Fatalf("event %+v %v", e, err)
	}
}

func TestRouteEventLabels(t *testing.T) {
	for _, tc := range []struct{ kind, data, want string }{
		{"route_set", `{"was":{"name":"Old"},"is":{"stage":"plan","name":"Intake"}}`, "Intake"},
		{"route_added", `{"stage":"plan","name":"Names","future":true}`, "Names"},
		{"claimed", `{"stage":"plan","group":"crew","route":"r1"}`, "crew"},
		{"quota_wait", `{"stage":"plan","route":"r1"}`, "r1"},
	} {
		if r, ok := (Event{Kind: tc.kind, Data: []byte(tc.data)}).RouteEvent(); !ok || r.Label() != tc.want {
			t.Errorf("%s: missing route label", tc.kind)
		}
	}
}
