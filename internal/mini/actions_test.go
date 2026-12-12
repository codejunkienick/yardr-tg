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
