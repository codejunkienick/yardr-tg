package mini

import (
	"cmp"
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"yardr-tg/internal/yard"
)

const (
	inboxReadTimeout   = 3 * time.Second
	inboxSectionLimit  = 40
	inboxAskFetchLimit = inboxSectionLimit + 1

	inboxOriginInternal = "internal"
	inboxOriginExternal = "external"

	inboxScopeMine = "mine"
	inboxScopeCrew = "crew"

	inboxSectionMail          = "mail"
	inboxSectionNotifications = "notifications"
	inboxSectionAsks          = "asks"
)

type inboxResponse struct {
	Items       []inboxItem       `json:"items"`
	Sources     []inboxHookSource `json:"sources,omitempty"`
	Unavailable []string          `json:"unavailable"`
	Limited     []string          `json:"limited"`
}

type inboxItem struct {
	Pages           []keptPage      `json:"pages,omitempty"`
	Key             string          `json:"key"`
	Kind            string          `json:"kind"`
	Origin          string          `json:"origin"`
	At              time.Time       `json:"at"`
	Sender          string          `json:"sender,omitempty"`
	Source          string          `json:"source,omitempty"`
	Title           string          `json:"title,omitempty"`
	Excerpt         string          `json:"excerpt,omitempty"`
	ReplyTo         string          `json:"reply_to,omitempty"`
	AnsweredPreview string          `json:"answered_preview,omitempty"`
	As              string          `json:"as,omitempty"`
	Bead            string          `json:"bead,omitempty"`
	CardID          string          `json:"card_id,omitempty"`
	DefaultAt       *time.Time      `json:"default_at,omitempty"`
	Hidden          bool            `json:"hidden,omitempty"`
	Thread          *inboxThread    `json:"thread,omitempty"`
	Deliveries      []inboxDelivery `json:"deliveries,omitempty"`
	ReceiverKey     string          `json:"receiver_key,omitempty"`
	To              string          `json:"to,omitempty"`
	Topic           *inboxTopic     `json:"topic,omitempty"`

	seq       uint64
	blocking  bool
	eventKind string
	ends      *mailEnds
}

func (s *Server) handleInbox(w http.ResponseWriter, r *http.Request) {
	if s.yard == nil || strings.TrimSpace(s.yard.Actor()) == "" {
		writeError(w, http.StatusServiceUnavailable, "yard unavailable")
		return
	}
	actor := s.yard.Actor()
	scope := r.URL.Query().Get("scope")
	if scope != "" && scope != inboxScopeMine && scope != inboxScopeCrew {
		writeError(w, http.StatusBadRequest, "unknown inbox scope")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), inboxReadTimeout)
	defer cancel()

	if scope == inboxScopeCrew {
		s.serveCrewInbox(ctx, w, r)
		return
	}

	var (
		box      *yard.Mailbox
		mailErr  error
		sent     []yard.Event
		sentErr  error
		links    []yard.Peer
		linksErr error
		notes    *yard.NotificationPage
		notesErr error
		rawCards []yard.Card
		asksErr  error
		wg       sync.WaitGroup
	)
	wg.Add(5)
	go func() {
		defer wg.Done()
		box, mailErr = s.yard.UserInbox(ctx, actor, inboxSectionLimit)
	}()
	go func() {
		defer wg.Done()
		sent, sentErr = s.yard.EventsOfKind(ctx, "mail", inboxSectionLimit)
	}()
	go func() {
		defer wg.Done()
		links, linksErr = s.yard.Peers(ctx)
	}()
	go func() {
		defer wg.Done()
		notes, notesErr = s.yard.UserNotifications(ctx, actor, inboxSectionLimit)
	}()
	go func() {
		defer wg.Done()
		rawCards, asksErr = s.yard.Cards(ctx, yard.CardsQuery{
			User:  actor,
			State: yard.CardOpen,
			Kinds: []string{yard.CardKindAsk},
			Limit: inboxAskFetchLimit,
		})
	}()
	wg.Wait()

	if mailErr != nil {
		s.log.Warn("mini: inbox mail read failed", "section", inboxSectionMail)
	}
	if sentErr != nil || linksErr != nil {
		s.log.Warn("mini: inbox sent mail read failed", "section", inboxSectionSent)
		sentErr = cmp.Or(sentErr, linksErr)
	}
	if notesErr != nil {
		s.log.Warn("mini: inbox notifications read failed", "section", inboxSectionNotifications)
	}
	if asksErr != nil {
		s.log.Warn("mini: inbox asks read failed", "section", inboxSectionAsks)
	}

	var hookRes inboxHooksResult
	if notesErr == nil && validNotifications(notes) {
		hookRes = s.fetchInboxHooks(ctx, actor, notes.Notifications)
	}

	resp, allFailed := s.buildInbox(actor, box, mailErr, sent, sentErr, links, notes, notesErr, rawCards, asksErr, hookRes)
	if allFailed {
		writeError(w, http.StatusServiceUnavailable, "yard unavailable")
		return
	}
	writeJSONWithETag(w, r, resp)
}
