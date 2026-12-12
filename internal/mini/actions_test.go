package mini

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"yardr-tg/internal/config"
	"yardr-tg/internal/testutil"
	"yardr-tg/internal/yard"
)

func TestMiniDiffStat(t *testing.T) {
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
	git("checkout", "-b", "yard/yt-one")
	for i := range 350 {
		must0(t, os.WriteFile(filepath.Join(dir, strconv.Itoa(i)+"-"+strings.Repeat("path", 12)), []byte("payload line\n"), 0600))
	}
	git("add", ".")
	git("commit", "-m", "first change")
	git("commit", "--allow-empty", "-m", "second change")
	git("remote", "add", "origin", "https://forge.example/project/repo.git")
	headBytes, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	must0(t, err)
	headSHA := strings.TrimSpace(string(headBytes))

	y := testutil.NewYard(t)
	s := Server{cfg: &config.Config{}, yard: y.Client(t, "nick")}
	y.Result("GetDepot", yard.Depot{Path: dir, Base: "main"})
	notes := []yard.BeadNote{{Seq: 1, Kind: "note", Text: "done\ntest: go test -race ./... @ " + headSHA[:7] + ": pass, 14 ok, 0 failed"}}
	got := s.beadChanges(t.Context(), "yt-one", "depot", notes)
	if len(got.DiffStat) != maxDiffStat || !strings.HasSuffix(got.DiffStat, "…") ||
		!strings.Contains(got.DiffStat, " | ") || strings.Contains(got.DiffStat, "payload line") ||
		got.ForgeURL != "https://forge.example/project/repo/compare/main...yard/yt-one" ||
		got.HeadSHA != headSHA || len(got.Commits) != 2 || got.Commits[0].Subject != "second change" ||
		got.Commits[1].Subject != "first change" || got.Gate == nil || !got.Gate.ExactHead || got.Gate.Status != "pass" {
		t.Fatalf("changes=%+v", got)
	}
	y.Result("Links", []yard.Link{
		{Kind: "bad", URL: "javascript:alert(1)"},
		{Kind: "userinfo", URL: "https://u:p@forge.example/repo"},
		{Kind: "ctrl", URL: "https://forge.example/a\nb"},
		{Kind: "pr", Source: "forgejo", URL: "https://forge.example/project/repo/pulls/1"},
		{Kind: "dup", Source: "forgejo", URL: "https://forge.example/project/repo/pulls/1"},
		{Kind: "preview", Source: "staging", URL: "http://preview.example/app"},
	})
	s.cfg.Mini.ForgeBaseURL = "https://override.example/repo"
	wantLinks := []beadLink{
		{Kind: "pr", Source: "forgejo", URL: "https://forge.example/project/repo/pulls/1"},
		{Kind: "preview", Source: "staging", URL: "http://preview.example/app"},
	}
	if got := s.beadChanges(t.Context(), "yt-missing", "depot", nil); got.DiffStat != "" ||
		got.ForgeURL != wantLinks[0].URL || !slices.Equal(got.Links, wantLinks) {
		t.Fatalf("missing branch: %+v", got)
	}
	s.cfg.Path = dir
	if got := s.beadChanges(t.Context(), "yt-one", "depot", notes); got.DiffStat != "" || got.HeadSHA != "" || len(got.Commits) != 0 {
		t.Fatalf("protected repo leaked git data: %+v", got)
	}
	for _, tc := range []struct {
		name, head string
		notes      []yard.BeadNote
		wantStatus string
		wantExact  bool
	}{
		{"exact_pass", "abcdef1234567", []yard.BeadNote{{Seq: 1, Kind: "note", Text: "test: go test ./... @ abcdef1: pass, 5 ok"}}, "pass", true},
		{"stale_pass", "9999999abcdef", []yard.BeadNote{{Seq: 1, Kind: "note", Text: "test: go test ./... @ abcdef1: pass"}}, "pass", false},
		{"latest_fail", "abcdef1234567", []yard.BeadNote{
			{Seq: 1, Kind: "note", Text: "test: go test ./... @ abcdef1: pass"},
			{Seq: 2, Kind: "ask", Text: "test: go test ./... @ abcdef1: pass"},
			{Seq: 3, Kind: "note", Text: "test: go test ./... @ abcdef1: fail, 1 failed"},
		}, "fail", true},
		{"no_match", "abcdef1234567", []yard.BeadNote{{Seq: 1, Kind: "note", Text: "test: skipped, no commits over main"}}, "", false},
	} {
		t.Run("gate/"+tc.name, func(t *testing.T) {
			g := parseBeadGate(tc.notes, tc.head)
			if tc.wantStatus == "" {
				if g != nil {
					t.Fatalf("got %+v want nil", g)
				}
				return
			}
			if g == nil || g.Status != tc.wantStatus || g.ExactHead != tc.wantExact {
				t.Fatalf("got %+v want status=%s exact=%v", g, tc.wantStatus, tc.wantExact)
			}
		})
	}
	if got := parseGitLog("a1b2c3d\tfeat: one\nbadline\n\te2\n" + strings.Repeat("d4e5f60\tsubj\n", 12)); len(got) != maxBeadCommits || got[0] != (beadCommit{"a1b2c3d", "feat: one"}) {
		t.Fatalf("parseGitLog=%+v", got)
	}
}
