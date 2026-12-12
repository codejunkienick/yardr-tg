package mini

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"yardr-tg/internal/yard"
)

func (s *Server) handleBeadAction(w http.ResponseWriter, r *http.Request, id, action string) {
	if !beadIDRE.MatchString(id) {
		writeError(w, http.StatusBadRequest, "invalid bead id")
		return
	}
	if s.yard == nil {
		writeError(w, http.StatusServiceUnavailable, "yard unavailable")
		return
	}
	var req yard.MoveBeadRequest
	if !readAction(w, r, &req, false) {
		return
	}
	if strings.TrimSpace(req.Revision) == "" {
		writeError(w, http.StatusBadRequest, "revision is required")
		return
	}

	var (
		bead *yard.Bead
		err  error
	)
	if action == "move" {
		if (strings.TrimSpace(req.Outcome) == "") == (strings.TrimSpace(req.To) == "") {
			writeError(w, http.StatusBadRequest, "move requires either outcome or destination")
			return
		}
		req.Bead = id
		bead, err = s.yard.MoveBead(r.Context(), req)
	} else {
		bead, err = s.yard.ReleaseBead(r.Context(), id, req.Revision, "Released from Telegram Mini App")
	}
	switch {
	case err == nil && bead != nil && bead.ID == id:
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	case errors.Is(err, yard.ErrConflict):
		writeError(w, http.StatusConflict, "bead changed")
	case errors.Is(err, yard.ErrNotFound):
		writeError(w, http.StatusNotFound, "not found")
	default:
		s.log.Warn("mini: bead action failed", "action", action, "bead", id, "err", err)
		writeError(w, http.StatusBadGateway, "bead action failed")
	}
}

func readAction(w http.ResponseWriter, r *http.Request, dst any, optional bool) bool {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxActionBody+1))
	if err != nil || len(raw) > maxActionBody {
		writeError(w, http.StatusBadRequest, "request body too large")
		return false
	}
	if optional && len(bytes.TrimSpace(raw)) == 0 {
		return true
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		var field *json.UnmarshalTypeError
		if errors.As(err, &field) && field.Field != "" {
			writeError(w, http.StatusBadRequest, "invalid JSON field: "+field.Field)
		} else {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
		}
		return false
	}
	return true
}

type beadActions struct {
	Moves      []yard.Move `json:"moves,omitempty"`
	CanRelease bool        `json:"can_release,omitempty"`
}

func beadActionsFromRow(b *yard.Bead, row *yard.WaitingBead, err error) (beadActions, string) {
	revision := b.Revision
	var actions beadActions
	if b.Status != "open" {
		return actions, revision
	}
	if err == nil && row != nil && row.Bead == b.ID && row.Stage == b.Stage && row.Revision != "" &&
		(revision == "" || revision == row.Revision) {
		actions.Moves = row.Actions
		revision = row.Revision
	}
	actions.CanRelease = b.Revision != "" && (b.Session != nil || b.Group != nil)
	return actions, revision
}

const maxDiffStat = 16 << 10

var gitBaseRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._/-]*$`)

type beadChanges struct {
	DiffStat string `json:"diff_stat,omitempty"`
	ForgeURL string `json:"forge_url,omitempty"`
}

func (s *Server) beadChanges(ctx context.Context, id, depotName string) beadChanges {
	var (
		links []yard.Link
		depot *yard.Depot
		err   error
		wg    sync.WaitGroup
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		links, _ = s.yard.Links(ctx, id)
	}()
	if depotName != "" && beadIDRE.MatchString(id) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			depot, err = s.yard.GetDepot(ctx, depotName)
		}()
	}
	wg.Wait()
	return s.beadChangesResolved(ctx, id, links, depot, err)
}

func (s *Server) beadChangesWithLinks(ctx context.Context, id, depotName string, links []yard.Link) beadChanges {
	var (
		depot *yard.Depot
		err   error
	)
	if depotName != "" && beadIDRE.MatchString(id) {
		depot, err = s.yard.GetDepot(ctx, depotName)
	}
	return s.beadChangesResolved(ctx, id, links, depot, err)
}

func (s *Server) beadChangesResolved(ctx context.Context, id string, links []yard.Link, depot *yard.Depot, depotErr error) beadChanges {
	var result beadChanges
	for _, link := range links {
		if u := forgeURL(link.URL); u != nil {
			result.ForgeURL = u.String()
			break
		}
	}
	if depotErr != nil || depot == nil || depot.Kind == "dir" || !filepath.IsAbs(depot.Path) ||
		s.cfg.IsProtectedPath(depot.Path) || !gitBaseRE.MatchString(depot.Base) || strings.Contains(depot.Base, "..") {
		return result
	}
	gitCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	branch := "yard/" + id
	ref := "refs/heads/" + branch
	if _, err := gitOutput(gitCtx, depot.Path, "rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}"); err != nil {
		return result
	}
	var (
		stat    string
		statErr error
		origin  string
		origErr error
		wg      sync.WaitGroup
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		stat, statErr = gitOutput(gitCtx, depot.Path, "diff", "--stat", "--no-color", "--no-ext-diff", "--no-textconv",
			"--end-of-options", depot.Base+"..."+ref)
	}()
	base := forgeURL(s.cfg.Mini.ForgeBaseURL)
	needOrigin := result.ForgeURL == "" && base == nil
	if needOrigin {
		wg.Add(1)
		go func() {
			defer wg.Done()
			origin, origErr = gitOutput(gitCtx, depot.Path, "config", "--local", "--get", "remote.origin.url")
		}()
	}
	wg.Wait()
	if statErr == nil {
		result.DiffStat = strings.TrimRight(stat, "\n")
	}
	if result.ForgeURL != "" {
		return result
	}
	if needOrigin && origErr == nil {
		if u := forgeURL(strings.TrimSpace(origin)); u != nil && u.Scheme == "https" && u.Path != "" && u.Path != "/" {
			base = u
		}
	}
	if base != nil && base.Fragment == "" {
		base.Path = strings.TrimSuffix(strings.TrimRight(base.Path, "/"), ".git") + "/compare/" + depot.Base + "..." + branch
		base.RawPath = ""
		result.ForgeURL = base.String()
	}
	return result
}

func forgeURL(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "\\") || strings.ContainsFunc(raw, unicode.IsControl) ||
		strings.ContainsFunc(u.Path+u.Host+u.Fragment, unicode.IsControl) {
		return nil
	}
	return u
}

type gitStatOutput struct {
	buf       bytes.Buffer
	truncated bool
}

func (out *gitStatOutput) Write(p []byte) (int, error) {
	remaining := maxDiffStat - out.buf.Len()
	out.truncated = out.truncated || len(p) > remaining
	_, _ = out.buf.Write(p[:min(len(p), remaining)])
	return len(p), nil
}

func gitOutput(ctx context.Context, depot string, argv ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-pager", "-c", "core.fsmonitor=false", "-C", depot}, argv...)...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "GIT_TERMINAL_PROMPT=0",
		"GIT_NO_LAZY_FETCH=1", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}
	cmd.WaitDelay = 100 * time.Millisecond
	var out gitStatOutput
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", err
	}
	raw := out.buf.String()
	if out.truncated {
		const suffix = "\n…"
		return strings.ToValidUTF8(raw[:maxDiffStat-len(suffix)], "") + suffix, nil
	}
	return strings.ToValidUTF8(raw, ""), nil
}
