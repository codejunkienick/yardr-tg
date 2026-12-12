package mini

import (
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"yardr-tg/internal/testutil"
	"yardr-tg/internal/yard"
)

func TestMiniBeadChildren(t *testing.T) {
	now, sess := time.Now(), "s-run"
	y := testutil.NewYard(t)
	y.Result("Bead", yard.BeadView{ID: "epic-1", Title: "Epic", Stage: "new"})
	y.Result("GetBead", yard.Bead{ID: "epic-1", Title: "Epic", Stage: "new", Status: "open", Revision: "r1"})
	many := []yard.Bead{
		{ID: "epic-1", Stage: "new", Status: "open"},
		{ID: "c-done", Title: "Done", Stage: "merged", Status: "closed"},
		{ID: "c-run", Title: "Run", Stage: "new", Status: "open", Session: &sess},
		{ID: "c-hold", Title: "Hold", Stage: "review", Status: "open", Hold: true},
	}
	for i := range 49 {
		many = append(many, yard.Bead{ID: "c-idle-" + strconv.Itoa(i), Stage: "backlog", Status: "open"})
	}
	y.Result("ListBeads", many)
	s := &Server{base: "/mini", yard: y.Client(t, "nick"), now: func() time.Time { return now },
		key: deriveKey(testToken), userID: 7, maxAge: time.Hour, log: slog.New(slog.DiscardHandler)}
	get := func() (out beadDetailResponse) {
		w, r := httptest.NewRecorder(), httptest.NewRequest("GET", "/mini/api/beads/epic-1", nil)
		r.Header.Set(initDataHeader, signInitData(now, 0, `{"id":7}`, ""))
		s.ServeHTTP(w, r)
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		return out
	}
	got := get()
	if calls := y.Called("ListBeads"); len(calls) != 1 || calls[0].Raw != `[{"All":true,"DiscoveredFrom":"epic-1","Limit":50}]` ||
		len(got.Children) != maxRelatedChildren || got.ChildSummary == nil ||
		got.ChildSummary.DoneCount != 1 || got.ChildSummary.TotalCount != maxRelatedChildren ||
		got.Children[0].ID != "c-hold" || got.Children[0].State != "fault" ||
		got.Children[1].ID != "c-run" || got.Children[1].State != "run" ||
		got.Children[maxRelatedChildren-1].ID != "c-done" || got.Children[maxRelatedChildren-1].State != "closed" {
		t.Fatalf("calls=%+v children=%d summary=%+v", calls, len(got.Children), got.ChildSummary)
	}
	y.Refuse("ListBeads", "down")
	if got := get(); got.Children != nil || got.ChildSummary != nil {
		t.Fatalf("degraded children=%+v summary=%+v", got.Children, got.ChildSummary)
	}
}
