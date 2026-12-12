package yard

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// Exported for the yard_test files.
var Ctx, SameJSON, Future = ctx, sameJSON, future

// reply is what the hook's fake answers a call: a status and a body.
type reply struct {
	Status int
	Body   string
}

// sameJSON fails unless got and want are the same JSON value.
func sameJSON(t *testing.T, what, got, want string) {
	t.Helper()
	var g, w any
	if json.Unmarshal([]byte(got), &g) != nil || json.Unmarshal([]byte(want), &w) != nil {
		t.Fatalf("%s: not JSON: %s / %s", what, got, want)
	}
	gb, _ := json.Marshal(g)
	wb, _ := json.Marshal(w)
	if string(gb) != string(wb) {
		t.Fatalf("%s:\n got %s\nwant %s", what, gb, wb)
	}
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return c
}

// future adds a field no yardr has today to a JSON object.
func future(obj string) string {
	obj = strings.TrimSpace(obj)
	if obj == "{}" {
		return `{"zz_future":{"a":[1,2]}}`
	}
	return `{"zz_future":{"a":[1,2]},` + obj[1:]
}
