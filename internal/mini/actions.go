package mini

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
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
	"unicode/utf8"

	"yardr-tg/internal/yard"
)

const (
	maxNoteRunes         = 1200
	maxCancelReasonRunes = 300
)

func (s *Server) requireBeadWrite(w http.ResponseWriter, id string) bool {
	if !beadIDRE.MatchString(id) {
		writeError(w, http.StatusBadRequest, "invalid bead id")
		return false
	}
	if s.yard == nil {
		writeError(w, http.StatusServiceUnavailable, "yard unavailable")
		return false
	}
	return true
}

func (s *Server) writeBeadActionError(w http.ResponseWriter, action, id string, err error) {
	switch {
	case errors.Is(err, yard.ErrConflict):
		writeError(w, http.StatusConflict, "bead changed")
	case errors.Is(err, yard.ErrNotFound):
		writeError(w, http.StatusNotFound, "not found")
	default:
		s.log.Warn("mini: bead action failed", "action", action, "bead", id, "err", err)
		writeError(w, http.StatusBadGateway, "bead action failed")
	}
}

func (s *Server) handleBeadAction(w http.ResponseWriter, r *http.Request, id, action string) {
	if !s.requireBeadWrite(w, id) {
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
	if err == nil && bead != nil && bead.ID == id {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	s.writeBeadActionError(w, action, id, err)
}

func (s *Server) handleBeadNote(w http.ResponseWriter, r *http.Request, id string) {
	if !s.requireBeadWrite(w, id) {
		return
	}
	var req struct {
		Text string `json:"text"`
	}
	if !readAction(w, r, &req, false) {
		return
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		writeError(w, http.StatusBadRequest, "text is required")
		return
	}
	if utf8.RuneCountInString(text) > maxNoteRunes {
		writeError(w, http.StatusBadRequest, "text too long")
		return
	}
	note, err := s.yard.AddNotedAs(r.Context(), id, text, nil)
	if err == nil && note != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "seq": note.Seq})
		return
	}
	s.writeBeadActionError(w, "note", id, err)
}

func (s *Server) handleBeadHold(w http.ResponseWriter, r *http.Request, id string) {
	if !s.requireBeadWrite(w, id) {
		return
	}
	var req struct {
		Hold     *bool  `json:"hold"`
		Revision string `json:"revision"`
	}
	if !readAction(w, r, &req, false) {
		return
	}
	rev := strings.TrimSpace(req.Revision)
	if rev == "" {
		writeError(w, http.StatusBadRequest, "revision is required")
		return
	}
	if req.Hold == nil {
		writeError(w, http.StatusBadRequest, "hold is required")
		return
	}
	var (
		bead *yard.Bead
		err  error
	)
	if *req.Hold {
		bead, err = s.yard.HoldBead(r.Context(), id, rev)
	} else {
		bead, err = s.yard.UnholdBead(r.Context(), id, rev)
	}
	if err == nil && bead != nil && bead.ID == id {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "hold": bead.Hold, "revision": bead.Revision})
		return
	}
	s.writeBeadActionError(w, "hold", id, err)
}

func (s *Server) handleBeadCancel(w http.ResponseWriter, r *http.Request, id string) {
	if !s.requireBeadWrite(w, id) {
		return
	}
	var req struct {
		Revision string `json:"revision"`
		Reason   string `json:"reason"`
	}
	if !readAction(w, r, &req, false) {
		return
	}
	rev := strings.TrimSpace(req.Revision)
	if rev == "" {
		writeError(w, http.StatusBadRequest, "revision is required")
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		writeError(w, http.StatusBadRequest, "reason is required")
		return
	}
	if utf8.RuneCountInString(reason) > maxCancelReasonRunes {
		writeError(w, http.StatusBadRequest, "reason too long")
		return
	}
	bead, err := s.yard.CancelBead(r.Context(), id, rev, reason)
	if err == nil && bead != nil && bead.ID == id {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	s.writeBeadActionError(w, "cancel", id, err)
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

const (
	maxDiffStat      = 16 << 10
	maxBeadCommits   = 10
	maxGateLineRunes = 200
)

var (
	gitBaseRE              = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._/-]*$`)
	beadGateLineRE         = regexp.MustCompile(`(?i)^test:\s+.+?\s+@\s+([0-9a-f]{7,40}):\s*(pass|fail)(?:\b|$)`)
	expertVerdictRE        = regexp.MustCompile(`(?i)^VERDICT:\s+(ACCEPTED|FINDINGS)\s+([0-9a-f]{7,40})(?:\b|$)`)
	expertHeadRE           = regexp.MustCompile(`(?i)^Head:\s+([0-9a-f]{40})(?:\b|$)`)
	assemblyMergedRE       = regexp.MustCompile(`(?i)\bmerged\s+([0-9a-f]{7,40})\b`)
	assemblyTestedWithRE   = regexp.MustCompile(`(?i)\btested\s+with\b`)
	assemblyFailRE         = regexp.MustCompile(`(?i)\b(?:landing\s+test|tests?|gate)\s+failed\b|\btest\s+failure\b`)
	hex40RE                = regexp.MustCompile(`^[0-9a-f]{40}$`)
	forgejoCanonicalPathRE = regexp.MustCompile(`^/[^/]+/[^/]+/(?:pulls|issues)/[0-9]+/?$`)
)

type beadCommit struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
}

type beadLink struct {
	Kind   string `json:"kind,omitempty"`
	Source string `json:"source,omitempty"`
	URL    string `json:"url"`
}

type beadGate struct {
	Status    string `json:"status"`
	SHA       string `json:"sha"`
	Line      string `json:"line"`
	ExactHead bool   `json:"exact_head"`
}

type beadExpertReview struct {
	Status  string `json:"status"`            // "match" | "stale" | "unknown"
	Verdict string `json:"verdict,omitempty"` // "accepted" | "findings"
	SHA     string `json:"sha,omitempty"`
	Author  string `json:"author,omitempty"`
}

type beadLandingTest struct {
	Status string `json:"status"` // "pass" | "fail" | "unknown"
	SHA    string `json:"sha,omitempty"`
	Line   string `json:"line,omitempty"`
}

type beadChanges struct {
	DiffStat     string            `json:"diff_stat,omitempty"`
	ForgeURL     string            `json:"forge_url,omitempty"`
	HeadSHA      string            `json:"head_sha,omitempty"`
	Commits      []beadCommit      `json:"commits,omitempty"`
	Links        []beadLink        `json:"links,omitempty"`
	Gate         *beadGate         `json:"gate,omitempty"`
	ExpertReview *beadExpertReview `json:"expert_review,omitempty"`
	LandingTest  *beadLandingTest  `json:"landing_test,omitempty"`
}

func (s *Server) beadChangesResolved(ctx context.Context, id string, links []yard.Link, notes []yard.BeadNote, depot *yard.Depot, depotErr error) (result beadChanges) {
	landing, mergedSHA := parseBeadLandingTest(notes)
	defer func() {
		result.Gate = parseBeadGate(notes, result.HeadSHA)
		result.LandingTest = landing
		hasContext := result.HeadSHA != "" || result.DiffStat != "" || len(result.Commits) > 0 ||
			len(result.Links) > 0 || result.Gate != nil || result.LandingTest != nil || len(notes) > 0
		result.ExpertReview = parseBeadExpertReview(id, notes, result.HeadSHA, hasContext)
	}()
	var forgeBase *url.URL
	if s.cfg != nil {
		forgeBase = forgeURL(s.cfg.Mini.ForgeBaseURL)
	}
	seen := make(map[string]struct{}, len(links))
	for _, link := range links {
		raw := resolveReachableLink(link, forgeBase)
		if raw == "" {
			continue
		}
		if result.ForgeURL == "" {
			result.ForgeURL = raw
		}
		if _, dup := seen[raw]; dup {
			continue
		}
		seen[raw] = struct{}{}
		result.Links = append(result.Links, beadLink{
			Kind:   strings.TrimSpace(link.Kind),
			Source: strings.TrimSpace(link.Source),
			URL:    raw,
		})
	}
	if depotErr != nil || depot == nil || depot.Kind == "dir" || !filepath.IsAbs(depot.Path) ||
		s.cfg.IsProtectedPath(depot.Path) || !gitBaseRE.MatchString(depot.Base) || strings.Contains(depot.Base, "..") {
		return result
	}
	gitCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	branch := "yard/" + id
	ref := "refs/heads/" + branch
	headOut, err := gitOutput(gitCtx, depot.Path, "rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}")
	if err != nil {
		if mergedSHA != "" {
			if mergedOut, mErr := gitOutput(gitCtx, depot.Path, "rev-parse", "--verify", "--quiet", "--end-of-options", mergedSHA+"^{commit}"); mErr == nil {
				if resolved := strings.ToLower(strings.TrimSpace(mergedOut)); hex40RE.MatchString(resolved) {
					result.HeadSHA = resolved
				}
			}
		}
		return result
	}
	result.HeadSHA = strings.ToLower(strings.TrimSpace(headOut))
	if result.HeadSHA == "" {
		return result
	}
	var (
		stat    string
		statErr error
		logOut  string
		logErr  error
		wg      sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		stat, statErr = gitOutput(gitCtx, depot.Path, "diff", "--stat", "--no-color", "--no-ext-diff", "--no-textconv",
			"--end-of-options", depot.Base+"..."+result.HeadSHA)
	}()
	go func() {
		defer wg.Done()
		logOut, logErr = gitOutput(gitCtx, depot.Path, "log", "--format=%h%x09%s", "-n", "10",
			"--end-of-options", depot.Base+".."+result.HeadSHA)
	}()
	wg.Wait()
	if statErr == nil {
		result.DiffStat = strings.TrimRight(stat, "\n")
	}
	if logErr == nil {
		result.Commits = parseGitLog(logOut)
	}
	return result
}

func parseGitLog(raw string) []beadCommit {
	var commits []beadCommit
	for _, line := range strings.Split(raw, "\n") {
		sha, subject, ok := strings.Cut(line, "\t")
		sha = strings.TrimSpace(sha)
		subject = strings.TrimSpace(subject)
		if !ok || sha == "" || subject == "" {
			continue
		}
		commits = append(commits, beadCommit{SHA: sha, Subject: subject})
		if len(commits) >= maxBeadCommits {
			break
		}
	}
	return commits
}

func parseBeadGate(notes []yard.BeadNote, headSHA string) *beadGate {
	var (
		best    *beadGate
		bestSeq uint64
	)
	for _, n := range notes {
		if (n.Kind != "" && n.Kind != "note") || strings.HasSuffix(n.Author, "-assembly") {
			continue
		}
		if best != nil && n.Seq != 0 && bestSeq != 0 && n.Seq < bestSeq {
			continue
		}
		lines := strings.Split(n.Text, "\n")
		for i := len(lines) - 1; i >= 0; i-- {
			line := strings.TrimSpace(lines[i])
			m := beadGateLineRE.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			sha := strings.ToLower(m[1])
			best = &beadGate{
				Status:    strings.ToLower(m[2]),
				SHA:       sha,
				Line:      truncateRunes(line, maxGateLineRunes),
				ExactHead: shaMatches(headSHA, sha),
			}
			bestSeq = n.Seq
			break
		}
	}
	return best
}

func parseBeadExpertReview(id string, notes []yard.BeadNote, headSHA string, emitUnknown bool) *beadExpertReview {
	wantAuthor := id + "-review-expert"
	pinned := strings.ToLower(strings.TrimSpace(headSHA))
	var (
		best    *beadExpertReview
		bestSeq uint64
	)
	for _, n := range notes {
		if (n.Kind != "" && n.Kind != "note") || n.Author != wantAuthor {
			continue
		}
		if best != nil && n.Seq != 0 && bestSeq != 0 && n.Seq < bestSeq {
			continue
		}
		var headLineSHA, verdict, verdictSHA string
		for _, rawLine := range strings.Split(n.Text, "\n") {
			line := strings.TrimSpace(rawLine)
			if m := expertHeadRE.FindStringSubmatch(line); m != nil {
				headLineSHA = strings.ToLower(m[1])
			}
			if m := expertVerdictRE.FindStringSubmatch(line); m != nil {
				verdict = strings.ToLower(m[1])
				verdictSHA = strings.ToLower(m[2])
			}
		}
		reportSHA := headLineSHA
		exactOnly := true
		if reportSHA == "" {
			reportSHA = verdictSHA
			exactOnly = false
		}
		if reportSHA == "" {
			continue
		}
		status := "unknown"
		if pinned != "" {
			matched := false
			if exactOnly {
				matched = pinned == reportSHA
			} else {
				matched = shaMatches(pinned, reportSHA)
			}
			if matched {
				status = "match"
			} else {
				status = "stale"
			}
		}
		best = &beadExpertReview{
			Status:  status,
			Verdict: verdict,
			SHA:     reportSHA,
			Author:  n.Author,
		}
		bestSeq = n.Seq
	}
	if best != nil {
		return best
	}
	if emitUnknown {
		return &beadExpertReview{Status: "unknown"}
	}
	return nil
}

func parseBeadLandingTest(notes []yard.BeadNote) (*beadLandingTest, string) {
	var (
		best      *beadLandingTest
		bestSeq   uint64
		mergedSHA string
	)
	for _, n := range notes {
		if (n.Kind != "" && n.Kind != "note") || !strings.HasSuffix(n.Author, "-assembly") {
			continue
		}
		if best != nil && n.Seq != 0 && bestSeq != 0 && n.Seq < bestSeq {
			continue
		}
		var (
			candidate *beadLandingTest
			candMerge string
		)
		lines := strings.Split(n.Text, "\n")
		for i := len(lines) - 1; i >= 0; i-- {
			line := strings.TrimSpace(lines[i])
			if line == "" {
				continue
			}
			if m := assemblyMergedRE.FindStringSubmatch(line); m != nil {
				sha := strings.ToLower(m[1])
				status := "unknown"
				switch {
				case assemblyFailRE.MatchString(line) || assemblyFailRE.MatchString(n.Text):
					status = "fail"
				case assemblyTestedWithRE.MatchString(line) || assemblyTestedWithRE.MatchString(n.Text):
					status = "pass"
				}
				candidate = &beadLandingTest{
					Status: status,
					SHA:    sha,
					Line:   truncateRunes(line, maxGateLineRunes),
				}
				candMerge = sha
				break
			}
			if m := beadGateLineRE.FindStringSubmatch(line); m != nil && strings.EqualFold(m[2], "fail") {
				candidate = &beadLandingTest{
					Status: "fail",
					SHA:    strings.ToLower(m[1]),
					Line:   truncateRunes(line, maxGateLineRunes),
				}
				break
			}
			if assemblyFailRE.MatchString(line) {
				candidate = &beadLandingTest{
					Status: "fail",
					Line:   truncateRunes(line, maxGateLineRunes),
				}
				break
			}
		}
		if candidate != nil {
			best = candidate
			bestSeq = n.Seq
			if candMerge != "" {
				mergedSHA = candMerge
			}
		}
	}
	return best, mergedSHA
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if h == "" {
		return false
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func resolveReachableLink(link yard.Link, forgeBase *url.URL) string {
	u := forgeURL(link.URL)
	if u == nil {
		return ""
	}
	if !isLoopbackHost(u.Hostname()) {
		return u.String()
	}
	if !strings.EqualFold(strings.TrimSpace(link.Source), "forgejo") ||
		forgeBase == nil || forgeBase.Fragment != "" || isLoopbackHost(forgeBase.Hostname()) {
		return ""
	}
	if !forgejoCanonicalPathRE.MatchString(u.Path) || strings.Contains(u.Path, "..") {
		return ""
	}
	rewritten := *forgeBase
	rewritten.Path = strings.TrimRight(forgeBase.Path, "/") + u.Path
	rewritten.RawPath = ""
	rewritten.Fragment = u.Fragment
	return rewritten.String()
}

func shaMatches(headSHA, gateSHA string) bool {
	head := strings.ToLower(strings.TrimSpace(headSHA))
	gate := strings.ToLower(strings.TrimSpace(gateSHA))
	if len(head) < 7 || len(gate) < 7 {
		return false
	}
	return strings.HasPrefix(head, gate) || strings.HasPrefix(gate, head)
}

func truncateRunes(s string, limit int) string {
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	i := 0
	for n := range s {
		if i == limit-1 {
			return s[:n] + "…"
		}
		i++
	}
	return s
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
