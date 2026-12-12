package mini

import (
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/testutil"
	"yardr-tg/internal/yard"
)

// beadGitRepo builds a depot with main and yard/<id> two commits ahead.
func beadGitRepo(t *testing.T, id string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	git := func(argv ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Fixture", "-c", "user.email=f@example.org", "-c", "commit.gpgsign=false"}, argv...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", argv, err, out)
		}
	}
	git("init", "-b", "main")
	git("commit", "--allow-empty", "-m", "base")
	git("checkout", "-b", "yard/"+id)
	for i := range 350 {
		must0(t, os.WriteFile(filepath.Join(dir, strconv.Itoa(i)+"-"+strings.Repeat("path", 12)), []byte("payload line\n"), 0600))
	}
	git("add", ".")
	git("commit", "-m", "first change")
	git("commit", "--allow-empty", "-m", "second change")
	git("remote", "add", "origin", "https://forge.example/project/repo.git")
	headBytes, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	must0(t, err)
	return dir, strings.TrimSpace(string(headBytes))
}

func TestMiniDiffStat(t *testing.T) {
	dir, headSHA := beadGitRepo(t, "yt-one")
	s := Server{cfg: &config.Config{}}
	depot := yard.Depot{Path: dir, Base: "main"}
	notes := []yard.BeadNote{{Seq: 1, Kind: "note", Text: "test: go test ./... @ " + headSHA[:7] + ": pass, 5 ok"},
		{Seq: 2, Kind: "note", Text: "test: go test ./... @ " + headSHA[:7] + ": fail, 1 failed"}}
	got := s.beadChangesResolved(t.Context(), "yt-one", nil, notes, &depot, nil)
	if len(got.DiffStat) != maxDiffStat || !strings.HasSuffix(got.DiffStat, "…") || strings.Contains(got.DiffStat, "payload line") ||
		got.ForgeURL != "https://forge.example/project/repo/compare/main...yard/yt-one" ||
		got.HeadSHA != headSHA || len(got.Commits) != 2 || got.Commits[0].Subject != "second change" ||
		got.Commits[1].Subject != "first change" || got.Gate == nil || !got.Gate.ExactHead || got.Gate.Status != "fail" {
		t.Fatalf("changes=%+v", got)
	}
	links := []yard.Link{
		{Kind: "bad", URL: "javascript:alert(1)"},
		{Kind: "userinfo", URL: "https://u:p@forge.example/repo"},
		{Kind: "ctrl", URL: "https://forge.example/a\nb"},
		{Kind: "pr", Source: "forgejo", URL: "https://forge.example/project/repo/pulls/1"},
		{Kind: "preview", Source: "staging", URL: "http://preview.example/app"},
	}
	wantLinks := []beadLink{
		{Kind: "pr", Source: "forgejo", URL: "https://forge.example/project/repo/pulls/1"},
		{Kind: "preview", Source: "staging", URL: "http://preview.example/app"},
	}
	if got := s.beadChangesResolved(t.Context(), "yt-missing", links, nil, &depot, nil); got.DiffStat != "" ||
		got.ForgeURL != wantLinks[0].URL || !slices.Equal(got.Links, wantLinks) {
		t.Fatalf("missing branch: %+v", got)
	}
	s.cfg.Path = dir
	if got := s.beadChangesResolved(t.Context(), "yt-one", nil, notes, &depot, nil); got.DiffStat != "" || got.HeadSHA != "" || len(got.Commits) != 0 {
		t.Fatalf("protected repo leaked git data: %+v", got)
	}
}

func TestMiniRevisionActions(t *testing.T) {
	y := testutil.NewYard(t)
	now := time.Now()
	hdr := signInitData(now, 0, `{"id":7}`, "")
	s := &Server{base: config.DefaultMiniBasePath, yard: y.Client(t, "nick"), now: func() time.Time { return now },
		key: deriveKey(testToken), userID: 7, maxAge: time.Hour, log: slog.New(slog.DiscardHandler)}
	for _, tc := range []struct {
		name, path, rpc, body, bad, args, resp string
	}{
		{"move", "move", "MoveBead", `"outcome":"ship","note":"ready","revision":"r2"`, `{"outcome":"ship","revision":" "}`,
			`{"actor":"nick","bead":"yt-one","note":"ready","outcome":"ship","revision":"r2","to":""}`, `{"id":"yt-one","stage":"review"}`},
		{"release", "release", "Release", `"revision":"r2"`, `{"revision":" "}`,
			`["yt-one","Released from Telegram Mini App",{"revision":"r2"},"nick"]`, `{"id":"yt-one","stage":"review"}`},
		{"hold", "hold", "SetHold", `"hold":true,"revision":"r2"`, `{"revision":"r2"}`,
			`["yt-one",true,{"revision":"r2"},"nick"]`, `{"id":"yt-one","hold":true,"revision":"r3"}`},
		{"unhold", "hold", "SetHold", `"hold":false,"revision":"r3"`, `{"hold":false,"revision":" "}`,
			`["yt-one",false,{"revision":"r3"},"nick"]`, `{"id":"yt-one","hold":false,"revision":"r4"}`},
		{"cancel", "cancel", "CloseBead", `"revision":"r2","reason":" dup "`, `{"revision":"r2","reason":"   "}`,
			`["yt-one","dup",{"revision":"r2"},"nick"]`, `{"id":"yt-one","status":"closed"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := len(y.Called(tc.rpc))
			for _, status := range []int{403, 400, 409, 200} {
				body, auth := "{"+tc.body+"}", hdr
				switch status {
				case 403:
					auth = ""
				case 400:
					body = tc.bad
				case 409:
					y.Refuse(tc.rpc, "conflict")
				case 200:
					y.Result(tc.rpc, tc.resp)
				}
				if w := miniReq(s, "POST", "/mini/api/beads/yt-one/"+tc.path, auth, body); w.Code != status ||
					(status == 200 && tc.name == "hold" && !strings.Contains(w.Body.String(), `"revision":"r3"`)) {
					t.Fatalf("status=%d want %d: %s", w.Code, status, w.Body)
				}
			}
			got := y.Called(tc.rpc)[before:]
			if len(got) != 2 || got[0].Raw != tc.args || got[1].Raw != tc.args {
				t.Fatalf("calls=%+v", got)
			}
		})
	}
	// Note endpoint + security/validation bounds (no raw payload echoes).
	for _, tc := range []struct {
		name, path, auth, body string
		status                 int
	}{
		{"note_unauth", "/mini/api/beads/yt-one/note", "", `{"text":"hi"}`, 403},
		{"note_bad_id", "/mini/api/beads/-bad/note", hdr, `{"text":"hi"}`, 400},
		{"hold_bad_id", "/mini/api/beads/a%2Fb/hold", hdr, `{"hold":true,"revision":"r1"}`, 400},
		{"cancel_bad_id", "/mini/api/beads/-bad/cancel", hdr, `{"revision":"r1","reason":"x"}`, 400},
		{"note_empty", "/mini/api/beads/yt-one/note", hdr, `{"text":"  "}`, 400},
		{"note_too_long", "/mini/api/beads/yt-one/note", hdr, `{"text":"` + strings.Repeat("a", maxNoteRunes+1) + `"}`, 400},
		{"cancel_too_long", "/mini/api/beads/yt-one/cancel", hdr, `{"revision":"r1","reason":"` + strings.Repeat("b", maxCancelReasonRunes+1) + `"}`, 400},
		{"oversize_body", "/mini/api/beads/yt-one/note", hdr, `{"text":"` + strings.Repeat("z", maxActionBody+1) + `"}`, 400},
		{"bad_json_no_echo", "/mini/api/beads/yt-one/note", hdr, `{"text":secret-raw-token`, 400},
	} {
		if w := miniReq(s, "POST", tc.path, tc.auth, tc.body); w.Code != tc.status || strings.Contains(w.Body.String(), "secret-raw-token") {
			t.Fatalf("%s: status=%d want %d body=%s", tc.name, w.Code, tc.status, w.Body)
		}
	}
	y.Refuse("AddNotedAs", "not-found")
	if w := miniReq(s, "POST", "/mini/api/beads/yt-one/note", hdr, `{"text":"check"}`); w.Code != 404 {
		t.Fatalf("note 404: %d %s", w.Code, w.Body)
	}
	y.Result("AddNotedAs", `{"seq":9,"text":"hello"}`)
	if w := miniReq(s, "POST", "/mini/api/beads/yt-one/note", hdr, `{"text":" hello "}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"seq":9`) {
		t.Fatalf("note 200: %d %s", w.Code, w.Body)
	}
	if got := y.Called("AddNotedAs"); len(got) != 2 || got[1].Raw != `["yt-one","hello","nick","",null]` {
		t.Fatalf("AddNotedAs calls=%+v", got)
	}
}
