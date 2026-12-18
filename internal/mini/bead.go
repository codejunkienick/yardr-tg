package mini

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"yardr-tg/internal/cards"
	"yardr-tg/internal/i18n"
	"yardr-tg/internal/yard"
)

var (
	beadIDRE           = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	errRedirectRefused = errors.New("mini: redirects refused")
)

const (
	maxLocalReadBytes = 4 << 20
	maxActionBody     = 4 << 10
	openAskDebounce   = 3 * time.Second
)

type openAskEntry struct {
	at        time.Time
	messageID int64
}

type localBeadPage struct {
	Bead     *yard.Bead      `json:"bead"`
	Working  bool            `json:"working"`
	ETA      *localLine      `json:"eta,omitempty"`
	Late     *localLine      `json:"late,omitempty"`
	Route    []string        `json:"route,omitempty"`
	Terminal []string        `json:"terminal,omitempty"`
	Notes    []yard.BeadNote `json:"notes"`
	Sessions []yard.Session  `json:"sessions"`
	History  []localHistory  `json:"history"`
}

type localLine struct {
	Line string `json:"line"`
}

type localHistory struct {
	Seq   uint64    `json:"seq"`
	At    time.Time `json:"at"`
	Kind  string    `json:"kind"`
	Actor string    `json:"actor"`
	Text  string    `json:"text"`
	Note  string    `json:"note,omitempty"`
	Tone  string    `json:"tone,omitempty"`
}

type beadDetailResponse struct {
	beadActions
	beadChanges
	ID           string         `json:"id"`
	Title        string         `json:"title"`
	Depot        string         `json:"depot,omitempty"`
	Stage        string         `json:"stage"`
	Status       string         `json:"status"`
	Revision     string         `json:"revision,omitempty"`
	Hold         bool           `json:"hold,omitempty"`
	HeldBy       string         `json:"held_by,omitempty"`
	Working      bool           `json:"working,omitempty"`
	State        string         `json:"state"`
	ETA          string         `json:"eta,omitempty"`
	Late         string         `json:"late,omitempty"`
	Fallback     bool           `json:"fallback,omitempty"`
	Asks         []beadAskItem  `json:"asks"`
	Stops        []timelineStop `json:"stops"`
	Pages        []keptPage     `json:"pages,omitempty"`
	Media        []mediaItem    `json:"media"`
	Children     []relatedBead  `json:"children,omitempty"`
	ChildSummary *childSummary  `json:"child_summary,omitempty"`
}

type askOptionItem struct {
	Number      int    `json:"number"`
	Label       string `json:"label"`
	Consequence string `json:"consequence,omitempty"`
	Recommended bool   `json:"recommended,omitempty"`
}

type beadAskItem struct {
	DefaultAt   *time.Time      `json:"default_at,omitempty"`
	AnsweredAt  *time.Time      `json:"answered_at,omitempty"`
	CardID      string          `json:"card_id"`
	Ask         uint64          `json:"ask"`
	Asker       string          `json:"asker,omitempty"`
	Question    string          `json:"question,omitempty"`
	Options     []askOptionItem `json:"options,omitempty"`
	Why         string          `json:"why,omitempty"`
	Weighty     bool            `json:"weighty,omitempty"`
	WeightLines []string        `json:"weight_lines,omitempty"`
	Since       time.Time       `json:"since"`
}

func (s *Server) handleBead(w http.ResponseWriter, r *http.Request, id string) {
	if !beadIDRE.MatchString(id) {
		writeError(w, http.StatusBadRequest, "invalid bead id")
		return
	}
	if s.yard == nil {
		writeError(w, http.StatusServiceUnavailable, "yard unavailable")
		return
	}
	ctx := r.Context()
	p1Ctx, p1Cancel := context.WithCancel(ctx)
	defer p1Cancel()

	var (
		view          *yard.BeadView
		routes        []yard.RouteEvent
		viewErr       error
		local         *localBeadPage
		localNotFound bool
		links         []yard.Link
		movesRow      *yard.WaitingBead
		movesErr      error
		depot         *yard.Depot
		depotErr      error
		children      []relatedBead
		childSum      *childSummary
		idWG          sync.WaitGroup
		auxWG         sync.WaitGroup
	)
	// Bead identity first: Links, BeadMoves and child beads fly alongside but
	// join later, so the depot read starts once the bead is known instead of
	// waiting them out.
	idWG.Add(3)
	go func() {
		defer idWG.Done()
		routes = s.yard.BeadRoutes(p1Ctx, id)
	}()
	go func() {
		defer idWG.Done()
		view, viewErr = s.yard.Bead(p1Ctx, id)
		if errors.Is(viewErr, yard.ErrNotFound) {
			p1Cancel()
		}
	}()
	go func() {
		defer idWG.Done()
		local, localNotFound = s.fetchLocalBead(p1Ctx, id)
	}()
	auxWG.Add(3)
	go func() {
		defer auxWG.Done()
		links, _ = s.yard.Links(p1Ctx, id)
	}()
	go func() {
		defer auxWG.Done()
		movesRow, movesErr = s.yard.BeadMoves(p1Ctx, id)
	}()
	go func() {
		defer auxWG.Done()
		children, childSum = s.fetchBeadChildren(p1Ctx, id)
	}()
	defer auxWG.Wait()
	idWG.Wait()

	if errors.Is(viewErr, yard.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if localNotFound && viewErr != nil {
		writeError(w, http.StatusNotFound, "not found")
		return
	}

	var (
		bead     *yard.Bead
		sessions []yard.Session
		route    []string
		terminal []string
		notes    []yard.BeadNote
		history  []localHistory
		working  bool
		etaLine  string
		lateLine string
		fallback bool
	)

	if local != nil && local.Bead != nil {
		bead = local.Bead
		sessions = local.Sessions
		route = local.Route
		terminal = local.Terminal
		notes = local.Notes
		history = local.History
		working = local.Working
		if local.ETA != nil {
			etaLine = local.ETA.Line
		}
		if local.Late != nil {
			lateLine = local.Late.Line
		}
	} else {
		fallback = true
		fbCtx, fbCancel := context.WithCancel(ctx)
		defer fbCancel()
		var (
			getBeadErr error
			ns         *yard.NextStages
			nsErr      error
			sessErr    error
			fbWG       sync.WaitGroup
		)
		fbWG.Add(3)
		go func() {
			defer fbWG.Done()
			bead, getBeadErr = s.yard.GetBead(fbCtx, id)
			if getBeadErr != nil {
				fbCancel()
			}
		}()
		go func() {
			defer fbWG.Done()
			sessions, sessErr = s.yard.ListSessions(fbCtx, yard.SessionFilter{All: true, Bead: id})
		}()
		go func() {
			defer fbWG.Done()
			ns, nsErr = s.yard.NextStages(fbCtx, id)
		}()
		fbWG.Wait()

		if errors.Is(getBeadErr, yard.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not found")
			return
		}
		if getBeadErr != nil {
			s.log.Warn("mini: fallback GetBead failed", "bead", id, "err", getBeadErr)
			writeError(w, http.StatusServiceUnavailable, "yard unavailable")
			return
		}
		if sessErr != nil {
			sessions = nil
		}
		if nsErr == nil && ns != nil {
			route = append([]string{bead.Stage}, ns.Stages...)
		}
		working = hasActiveSession(sessions)
	}

	depotName := ""
	if bead.Depot != nil {
		depotName = *bead.Depot
	}
	// The depot read overlaps the Links/BeadMoves tail and the timeline
	// build below; auxWG joins it where the changes need it.
	if depotName != "" {
		auxWG.Add(1)
		go func() {
			defer auxWG.Done()
			depot, depotErr = s.yard.GetDepot(p1Ctx, depotName)
		}()
	}

	now := s.now()
	asks := s.beadAsks(id, view, bead.Status == "open", now)
	blocking := slices.ContainsFunc(asks, func(a beadAskItem) bool {
		return a.DefaultAt == nil && a.AnsweredAt == nil
	})
	var moves []yard.BeadMove
	var attachments []yard.BeadNote
	var pages []keptPage
	if view != nil {
		moves = view.Moves
		if viewErr == nil && view.ID == id {
			attachments = view.Notes
			for _, n := range attachments {
				pages = append(pages, keptPages(n.Files, s.hasSecret)...)
			}
		}
		if view.Notes != nil {
			notes = view.Notes
		}
		if !working && view.Now != nil && view.Now.Session != nil && view.Now.Session.State == "running" {
			working = true
		}
	}

	stops := buildTimeline(bead, route, terminal, moves, sessions, notes, history, routes, blocking, working, now)
	state := currentBeadState(bead, blocking, working, stops)
	var actions beadActions
	var changes beadChanges
	revision := bead.Revision
	auxWG.Wait()
	if viewErr == nil && view != nil && view.ID == id && bead.ID == id {
		actions, revision = beadActionsFromRow(bead, movesRow, movesErr)
		changes = s.beadChangesResolved(ctx, id, links, notes, depot, depotErr)
	}
	writeJSONWithETag(w, r, beadDetailResponse{
		beadActions:  actions,
		beadChanges:  changes,
		ID:           bead.ID,
		Title:        bead.Title,
		Depot:        depotName,
		Stage:        bead.Stage,
		Status:       bead.Status,
		Revision:     revision,
		Hold:         bead.Hold,
		HeldBy:       bead.HeldBy,
		Working:      working,
		State:        state,
		ETA:          etaLine,
		Late:         lateLine,
		Fallback:     fallback,
		Asks:         asks,
		Stops:        stops,
		Media:        beadMedia(attachments),
		Pages:        pages,
		Children:     children,
		ChildSummary: childSum,
	})
}

func (s *Server) fetchLocalBead(ctx context.Context, id string) (*localBeadPage, bool) {
	if s.localReadURL == "" || s.localClient == nil {
		return nil, false
	}
	target := strings.TrimRight(s.localReadURL, "/") + "/beads/" + url.PathEscape(id)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, false
	}
	req.Header.Set("Accept", "application/json")
	resp, err := s.localClient.Do(req)
	if err != nil {
		s.log.Warn("mini: local_read_url fetch failed; using yard.sock fallback", "bead", id, "reason", localReadFailureKind(err))
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, true
	}
	if resp.StatusCode != http.StatusOK {
		s.log.Warn("mini: local_read_url non-200; using yard.sock fallback", "bead", id, "status", resp.StatusCode)
		return nil, false
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxLocalReadBytes))
	if err != nil {
		return nil, false
	}
	var page localBeadPage
	if err := json.Unmarshal(raw, &page); err != nil || page.Bead == nil {
		s.log.Warn("mini: local_read_url decode failed; using yard.sock fallback", "bead", id)
		return nil, false
	}
	return &page, false
}

func (s *Server) beadAsks(beadID string, view *yard.BeadView, open bool, now time.Time) []beadAskItem {
	if view == nil || view.ID != beadID || s.yard == nil {
		return []beadAskItem{}
	}
	actor := s.yard.Actor()
	if actor == "" {
		return []beadAskItem{}
	}
	asks := make([]beadAskItem, 0, len(view.Asks))
	for _, a := range view.Asks {
		recent := open && a.State == "answered" && yard.RecentDefault(a.ByDefault, a.AnsweredAt, now)
		if (a.State != yard.CardOpen && !recent) || a.To != actor {
			continue
		}
		if !(yard.Card{Topic: view.Topic, Asker: a.Asker}).Matches(s.cardFilter) {
			continue
		}
		loc := cards.LocalizeCard(s.cat, &yard.Card{
			AskI18n: a.AskI18n,
			Title:   a.Question,
			Context: a.Context,
			Why:     a.Why,
		})
		item := beadAskItem{
			CardID:      cards.AskCardID(beadID, a.Ask),
			Ask:         a.Ask,
			Asker:       a.Asker,
			Question:    loc.Title,
			Why:         strings.TrimSpace(loc.Why),
			Weighty:     len(a.Weight) > 0,
			WeightLines: safeWeightLines(s.cat, a.Weight),
			Since:       a.Since,
		}
		if len(a.Options) > 0 {
			item.Options = make([]askOptionItem, 0, len(a.Options))
			for i, o := range a.Options {
				lbl, cons := cards.LocalizeOption(s.cat, o.AskI18n, o.Kind, a.Asker, o.Label, o.Consequence)
				item.Options = append(item.Options, askOptionItem{
					Number:      i + 1,
					Label:       lbl,
					Consequence: cons,
					Recommended: a.Recommend == i+1,
				})
			}
		}
		switch {
		case recent:
			item.AnsweredAt = a.AnsweredAt
		case len(a.Default) > 0 && a.DefaultAt != nil:
			item.DefaultAt = a.DefaultAt
		}
		asks = append(asks, item)
	}
	slices.SortFunc(asks, func(a, b beadAskItem) int {
		if c := cmp.Compare(askRank(a), askRank(b)); c != 0 {
			return c
		}
		if !a.Since.IsZero() && !b.Since.IsZero() {
			if c := a.Since.Compare(b.Since); c != 0 {
				return c
			}
		} else if !a.Since.IsZero() {
			return -1
		} else if !b.Since.IsZero() {
			return 1
		}
		return cmp.Compare(a.Ask, b.Ask)
	})
	return asks
}

// weightClassKeys mirrors yardr's WithoutWeightWords: class-level i18n keys
// without per-card particulars that may echo raw general-run argv, proposed
// settings values, setup accounts, or secret env names (including weights
// inherited by option asks from follow-on commands).
var weightClassKeys = map[string]string{
	"credential": "mini.weight_credential",
	"as-user":    "mini.weight_as_user",
	"outside":    "mini.weight_outside",
	"code":       "mini.weight_code",
	"trust":      "mini.weight_trust",
	"reads":      "mini.weight_reads",
}

func safeWeightLines(cat *i18n.Catalog, ws []yard.AskWeight) []string {
	if cat == nil {
		cat = i18n.MustFor(i18n.English)
	}
	var lines []string
	for _, w := range ws {
		key, ok := weightClassKeys[strings.ToLower(strings.TrimSpace(w.Class))]
		if !ok {
			continue
		}
		summary := cat.T(key, nil)
		if slices.Contains(lines, summary) {
			continue
		}
		lines = append(lines, summary)
	}
	return lines
}

func askRank(a beadAskItem) int {
	switch {
	case a.DefaultAt == nil && a.AnsweredAt == nil:
		return 0
	case a.DefaultAt != nil:
		return 1
	default:
		return 2
	}
}

func localReadFailureKind(err error) string {
	switch {
	case errors.Is(err, errRedirectRefused):
		return "redirect_refused"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout"
	}
	return "request_failed"
}

func (s *Server) handleOpenAsk(w http.ResponseWriter, r *http.Request, id string) {
	if !beadIDRE.MatchString(id) {
		writeError(w, http.StatusBadRequest, "invalid bead id")
		return
	}
	if s.yard == nil || s.cards == nil {
		writeError(w, http.StatusServiceUnavailable, "cards unavailable")
		return
	}
	var reqBody struct {
		CardID string `json:"card_id"`
	}
	if !readAction(w, r, &reqBody, true) {
		return
	}
	view, err := s.yard.Bead(r.Context(), id)
	if errors.Is(err, yard.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil {
		s.log.Warn("mini: open-ask bead read failed", "bead", id, "err", err)
		writeError(w, http.StatusServiceUnavailable, "yard unavailable")
		return
	}
	var cardID string
	for _, a := range s.beadAsks(id, view, reqBody.CardID != "", s.now()) {
		if reqBody.CardID != "" && reqBody.CardID != a.CardID {
			continue
		}
		if a.AnsweredAt != nil {
			bead, err := s.yard.GetBead(r.Context(), id)
			if err != nil && !errors.Is(err, yard.ErrNotFound) {
				writeError(w, http.StatusServiceUnavailable, "yard unavailable")
				return
			}
			if bead == nil || bead.ID != id || bead.Status != "open" {
				break
			}
		}
		cardID = a.CardID
		break
	}
	if cardID == "" {
		writeError(w, http.StatusNotFound, "no open ask")
		return
	}
	pub, err := s.resurfaceOpenAsk(r.Context(), cardID)
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "card_id": cardID, "message_id": pub.MessageID})
	case errors.Is(err, cards.ErrNoCard), errors.Is(err, cards.ErrNotOpen):
		writeError(w, http.StatusNotFound, "no open ask")
	case errors.Is(err, cards.ErrUnconfirmed):
		writeError(w, http.StatusConflict, "card send unconfirmed")
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusServiceUnavailable, "resurface cancelled")
	default:
		s.log.Warn("mini: resurface card failed", "bead", id, "card", cardID, "err", err)
		writeError(w, http.StatusBadGateway, "resurface failed")
	}
}

// resurfaceOpenAsk resurfaces cardID, coalescing overlapping taps: the first
// POST sends while the rest wait on its call and share the result, so two
// concurrent POSTs send one chat card. A tap within openAskDebounce of a
// recorded success returns the cached message ID without resurfacing.
func (s *Server) resurfaceOpenAsk(ctx context.Context, cardID string) (cards.Published, error) {
	now := s.now()
	s.openAskMu.Lock()
	if entry, ok := s.openAskLast[cardID]; ok && !now.Before(entry.at) && now.Sub(entry.at) < openAskDebounce {
		s.openAskMu.Unlock()
		return cards.Published{MessageID: entry.messageID}, nil
	}
	if call, ok := s.openAskFlight[cardID]; ok {
		s.openAskMu.Unlock()
		select {
		case <-call.done:
			return call.pub, call.err
		case <-ctx.Done():
			return cards.Published{}, ctx.Err()
		}
	}
	call := &openAskCall{done: make(chan struct{})}
	if s.openAskFlight == nil {
		s.openAskFlight = make(map[string]*openAskCall)
	}
	s.openAskFlight[cardID] = call
	s.openAskMu.Unlock()

	pub, err := s.cards.Resurface(ctx, cardID)

	s.openAskMu.Lock()
	delete(s.openAskFlight, cardID)
	if err == nil {
		stamp := s.now()
		if s.openAskLast == nil {
			s.openAskLast = make(map[string]openAskEntry)
		}
		for id, entry := range s.openAskLast {
			if stamp.Before(entry.at) || stamp.Sub(entry.at) >= openAskDebounce {
				delete(s.openAskLast, id)
			}
		}
		s.openAskLast[cardID] = openAskEntry{at: stamp, messageID: pub.MessageID}
	}
	s.openAskMu.Unlock()
	call.pub, call.err = pub, err
	close(call.done)
	return pub, err
}
