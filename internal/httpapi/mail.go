package httpapi

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"yardr-tg/internal/i18n"
	"yardr-tg/internal/relay"
	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// Mail mirrors: whole mail (yardmail:<seq>:<part>) before each tell, on with
// yard RPC unless [yardr.mail] enabled = false opts out, and linked-yard
// crew mail ([yardr.peer_mail], peermail:<seq>:<part>) as the yard's stream
// says it came or went. Each part goes once through the delivery ledger
// under its key, so a replay sends nothing twice.
const (
	mailWindow   = 6 * time.Hour   // the yard tells nothing older
	mailRead     = 3 * time.Second // the inbox read before a tell
	mailStart    = "yardmail_start"
	mailMaxParts = 10
)

// letter is one mail as a mirror shows it.
type letter struct {
	seq          uint64
	header       string // the first line, before the part counter
	replyPreview string
	text         string
	files        []yard.BlobRef
}

// mailParts renders l as HTML parts: the header line (with the part
// counter, the reply preview and files line on the first) and the text as
// a literal quote, each part within Telegram's visible limit.
func mailParts(cat *i18n.Catalog, l letter) []string {
	reply := ""
	if p := strings.TrimSpace(l.replyPreview); p != "" {
		reply = "\n" + cat.T("mail.in_reply_to", map[string]any{"preview": p})
	}
	files := ""
	if len(l.files) > 0 {
		var names []string
		for i, f := range l.files {
			if i == 5 {
				names = append(names[:5], strings.TrimSpace(cat.T("mail.files_more", map[string]any{"rest": len(l.files) - 5})))
				break
			}
			names = append(names, cmp.Or(f.Name, cat.T("mail.file", nil)))
		}
		files = "\n" + cat.T("mail.files", map[string]any{"names": strings.Join(names, ", ")})
	}
	room := max(tg.MaxTextUnits-tg.UTF16Len(l.header+reply+files)-32, 256)
	chunks := splitUnits(l.text, room)
	out := make([]string, len(chunks))
	for i, c := range chunks {
		head := l.header
		if len(chunks) > 1 {
			head += cat.T("mail.part_counter", map[string]any{"index": i + 1, "count": len(chunks)})
		}
		if i == 0 {
			head += reply + files
		}
		out[i] = tg.EscapeHTML(head)
		if strings.TrimSpace(c) != "" {
			out[i] += "\n<blockquote>" + tg.EscapeHTML(c) + "</blockquote>"
		}
	}
	return out
}

// splitUnits cuts text into pieces of at most room UTF-16 units, at a line
// end where one falls in a piece's second half; at most mailMaxParts.
func splitUnits(text string, room int) []string {
	var out []string
	for len(out) < mailMaxParts-1 && tg.UTF16Len(text) > room {
		cut, units := 0, 0
		for i, r := range text {
			units += len(string(r))/4 + 1 // a rune past the BMP is 2 units
			if units > room {
				cut = i
				break
			}
		}
		if nl := strings.LastIndexByte(text[:cut], '\n'); nl > cut/2 {
			cut = nl + 1
		}
		out, text = append(out, text[:cut]), text[cut:]
	}
	if tg.UTF16Len(text) > room { // past the last part: what fits, marked cut
		text = string([]rune(text)[:room/2]) + "…"
	}
	return append(out, text)
}

// sendParts sends a letter's parts on rt under prefix<seq>:<i>; the first
// part's message id, and the receipt of the part not sent (Delivered: every
// part is sent).
func (s *Server) sendParts(ctx context.Context, rt relay.Route, prefix string, parts []string, seq uint64) (int64, receipt) {
	var first int64
	for i, p := range parts {
		key := prefix + strconv.FormatUint(seq, 10) + ":" + strconv.Itoa(i)
		r := s.send(ctx, outbound{route: rt, key: key, text: p, format: "html", textOptions: true, silent: i > 0, mirror: true})
		if !r.Delivered {
			s.log.Warn("httpapi: mail part not sent", "key", key, "reason", r.Reason)
			return first, r
		}
		if i == 0 {
			first, _ = strconv.ParseInt(r.MessageID, 10, 64)
		}
	}
	return first, receipt{Delivered: true}
}

// mailOn reports whether whole mail mirrors: the yard answers RPC with an
// operator inbox to read, unless [yardr.mail] enabled = false opts out.
func (s *Server) mailOn() bool {
	return s.yard != nil && s.cfg.Yardr.Operator != "" && s.cfg.Yardr.MailEnabled()
}

// wholeMail sends the operator's unread mail of the window whole, before a
// tell. It reports whether the tell may go and whether whole mail covered
// it: mailed is true only with whole mail on and the inbox read. False
// (503: the yard tells again and the ledger resumes) when the yard did not
// answer or a part was not sent for now. A letter that cannot go (already
// mirrored in another conversation, refused, maybe sent) is ended, as in
// v1; a read the yard refuses sends the tell as it came.
func (s *Server) wholeMail(ctx context.Context, rt relay.Route) (proceed, mailed bool) {
	if !s.mailOn() {
		return true, false
	}
	now := s.now()
	start, err := s.st.SetCursorOnce(ctx, mailStart, now.UnixMilli(), now)
	if err != nil {
		return false, false
	}
	rctx, cancel := context.WithTimeout(ctx, mailRead)
	box, err := s.yard.UserInbox(rctx, s.cfg.Yardr.Operator, 0)
	cancel()
	var ce *yard.CallError
	switch {
	case errors.As(err, &ce):
		s.log.Warn("httpapi: whole mail not read; tell sent as it came", "err", err)
		return true, false
	case err != nil:
		return false, false
	}
	floor := now.Add(-mailWindow)
	if t := time.UnixMilli(start); t.After(floor) {
		floor = t // no backfill from before whole mail was first on
	}
	cat := i18n.MustFor(s.cfg.Language)
	for _, m := range box.Mail {
		if m.Read || m.At.Before(floor) {
			continue
		}
		head := cat.T("mail.header", map[string]any{"kind": cat.T("mail.kind.mail", nil), "sender": m.From})
		parts := mailParts(cat, letter{seq: m.Seq, header: head, replyPreview: m.AnsweredPreview, text: m.Text, files: m.Files})
		if _, r := s.sendParts(ctx, rt, "yardmail:", parts, m.Seq); !r.Delivered && r.FailureKind == transient {
			return false, false
		}
	}
	return true, true
}

// mailData is the part of a mail or peer_message_* event the mirror reads.
type mailData struct {
	To       string         `json:"to"`
	ToUser   bool           `json:"to_user"`
	ToPeer   string         `json:"to_peer"`
	FromPeer string         `json:"from_peer"`
	From     string         `json:"from"`
	Text     string         `json:"text"`
	Files    []yard.BlobRef `json:"files"`
	ID       string         `json:"id"`
	Peer     string         `json:"peer"`
	Kind     string         `json:"kind"`
}

// StartMail starts the mirrors. Whole mail's start is set now, so no
// letter that came after this first start is ever skipped as older.
// Linked-yard mail of the [yardr.peer_mail] crew is mirrored from a link to
// a listed crew member when the yard accepts it, and from a listed crew
// member to a link when the yard confirms it went. Mail of a crew member
// from before it was first listed (its floor, the yard's head then, or at
// its first event while the yard did not answer) is never mirrored.
func (s *Server) StartMail(ctx context.Context, stream *yard.Stream) (*yard.Subscription, error) {
	if s.mailOn() {
		if _, err := s.st.SetCursorOnce(ctx, mailStart, s.now().UnixMilli(), s.now()); err != nil {
			s.log.Warn("httpapi: whole mail start not set", "err", err)
		}
	}
	pm := s.cfg.Yardr.PeerMail
	if pm == nil || s.yard == nil || stream == nil {
		return nil, nil
	}
	rt := relay.Route{Conversation: yard.Conversation(s.cfg.Bot.ChatID, 0)}
	if pm.Topic != "" {
		t, ok, err := s.st.ConfiguredTopic(ctx, pm.Topic)
		if err != nil || !ok {
			return nil, errors.New("peer mail paused: [yardr.peer_mail] topic is not a created [[topic]]")
		}
		rt = relay.Route{Conversation: yard.Conversation(s.cfg.Bot.ChatID, t.ThreadID), Thread: t.ThreadID}
	}
	floors := map[string]int64{}
	for _, crew := range pm.Crew {
		s.floor(ctx, floors, crew)
	}
	wake := make(chan struct{}, 1)
	wctx, wcancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		s.runPeerMail(wctx, rt, wake)
	}()
	sub := stream.SubscribeAck("peer mail", func(ctx context.Context, e yard.Event) bool {
		return s.peerEvent(ctx, e, floors, wake)
	})
	sub.OnClose(func() {
		wcancel()
		wg.Wait()
	})
	return sub, nil
}

// floor reads crew's floor into floors: as stored, else the yard's head
// now, stored; false while neither answers.
func (s *Server) floor(ctx context.Context, floors map[string]int64, crew string) bool {
	v, ok, err := s.st.PeerCursor(ctx, store.PeerInbound, crew)
	if err == nil && !ok {
		var head uint64
		if head, err = s.yard.Head(ctx); err == nil {
			v, err = s.st.AdvancePeerCursor(ctx, store.PeerInbound, crew, int64(head), s.now())
		}
	}
	if err != nil {
		s.log.Warn("httpapi: peer mail crew floor not read; read again at its next event", "crew", crew, "err", err)
		return false
	}
	floors[crew] = v
	return true
}

func fileNames(files []yard.BlobRef) []string {
	if len(files) == 0 {
		return nil
	}
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = f.Name
	}
	return out
}

func blobRefs(names []string) []yard.BlobRef {
	if len(names) == 0 {
		return nil
	}
	out := make([]yard.BlobRef, len(names))
	for i, n := range names {
		out[i].Name = n
	}
	return out
}

func (s *Server) peerEvent(ctx context.Context, e yard.Event, floors map[string]int64, wake chan<- struct{}) bool {
	var d mailData
	if len(e.Data) == 0 || json.Unmarshal(e.Data, &d) != nil {
		return true
	}
	listed := func(crew string) (above, ok bool) {
		if !slices.Contains(s.cfg.Yardr.PeerMail.Crew, crew) {
			return false, true
		}
		if _, seen := floors[crew]; !seen && !s.floor(ctx, floors, crew) {
			return false, false
		}
		return int64(e.Seq) > floors[crew], true
	}
	kick := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	switch {
	case e.Kind == "mail" && d.FromPeer != "" && d.ToPeer == "":
		if d.ToUser {
			return true
		}
		above, ok := listed(d.To)
		if !ok {
			return false
		}
		if !above {
			return true
		}
		now := s.now()
		err := s.st.PutPeerMailPending(ctx, store.PeerMailPending{
			Seq: e.Seq, Incoming: true, Peer: d.FromPeer, Crew: d.To, Remote: d.From,
			Text: d.Text, Files: fileNames(d.Files), Ready: true, DueAt: now,
		}, now)
		if err != nil {
			s.log.Warn("httpapi: peer mail pending not recorded", "seq", e.Seq, "err", err)
			return false
		}
		kick()
	case e.Kind == "mail" && d.ToPeer != "":
		if d.ID == "" {
			return true
		}
		above, ok := listed(e.Actor)
		if !ok {
			return false
		}
		if !above {
			return true
		}
		if err := s.st.PutPeerMailOut(ctx, d.ToPeer, d.ID, int64(e.Seq), s.now()); err != nil {
			s.log.Warn("httpapi: peer mail out not recorded", "seq", e.Seq, "err", err)
			return false
		}
	case e.Kind == "peer_message_sent" && d.Kind == "mail" && e.Actor == "yard":
		queued, err := s.st.QueuePeerMailOut(ctx, d.Peer, d.ID, s.now())
		if err != nil {
			s.log.Warn("httpapi: peer mail pending not queued", "peer", d.Peer, "err", err)
			return false
		}
		if queued {
			kick()
		}
	case e.Kind == "peer_message_failed" && d.Kind == "mail" && e.Actor == "yard":
		if err := s.st.DropPeerMailOut(ctx, d.Peer, d.ID); err != nil {
			s.log.Warn("httpapi: peer mail out not dropped", "peer", d.Peer, "err", err)
			return false
		}
	}
	return true
}

func (s *Server) peerRetryDelay(attempts int) time.Duration {
	base := s.sendRetryBackoff
	if base <= 0 {
		base = time.Second
	}
	wait := base
	for range min(attempts, 5) {
		wait = min(wait*2, 30*time.Second)
	}
	return wait
}

// runPeerMail drains pending peer letters from SQLite, retrying readbacks and
// transient Telegram failures under each part's existing ledger key.
func (s *Server) runPeerMail(ctx context.Context, rt relay.Route, wake <-chan struct{}) {
	for ctx.Err() == nil {
		var alarm <-chan time.Time
		var timer *time.Timer
		item, ok, err := s.st.NextPeerMailPending(ctx)
		if err == nil && ok && !item.DueAt.After(s.now()) {
			if err = s.processPeerMail(ctx, rt, item); err == nil {
				continue
			}
		}
		if ctx.Err() != nil {
			return
		}
		switch {
		case err != nil:
			s.log.Warn("httpapi: peer mail pending queue", "err", err)
			timer = time.NewTimer(s.peerRetryDelay(0))
		case ok:
			timer = time.NewTimer(item.DueAt.Sub(s.now()))
		}
		if timer != nil {
			alarm = timer.C
		}
		select {
		case <-ctx.Done():
		case <-wake:
		case <-alarm:
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

// peerReadbackRetry reports whether a failed peer-mail read-back may be
// tried again: any failure but the yard's own refusal, which stands —
// except a replacing yard, which answers again once it is back.
func peerReadbackRetry(err error) bool {
	var ce *yard.CallError
	return !errors.As(err, &ce) || errors.Is(err, yard.ErrReplacing)
}

func (s *Server) processPeerMail(ctx context.Context, rt relay.Route, item store.PeerMailPending) error {
	saveCtx := func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	}
	reschedule := func(delay time.Duration) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		now := s.now()
		wait := max(s.peerRetryDelay(item.Attempts), delay)
		save, cancel := saveCtx()
		defer cancel()
		return s.st.ReschedulePeerMailPending(save, item.Seq, item.Attempts+1, now.Add(wait), now)
	}
	drop := func() error {
		save, cancel := saveCtx()
		defer cancel()
		return s.st.DropPeerMailPending(save, item.Seq)
	}
	if !item.Ready {
		evs, err := s.yard.EventsSince(ctx, item.Seq-1, 1)
		var out mailData
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil && peerReadbackRetry(err):
			s.log.Warn("httpapi: peer mail not mirrored for now: its letter was not read back", "seq", item.Seq, "err", err)
			return reschedule(0)
		case err != nil || len(evs) != 1 || evs[0].Seq != item.Seq || evs[0].Kind != "mail" || json.Unmarshal(evs[0].Data, &out) != nil:
			s.log.Warn("httpapi: peer mail not mirrored: its letter was not read back", "seq", item.Seq)
			return drop()
		}
		item.Crew, item.Remote, item.Text, item.Files, item.Ready = evs[0].Actor, out.To, out.Text, fileNames(out.Files), true
		save, cancel := saveCtx()
		if serr := s.st.SavePeerMailPendingBody(save, item.Seq, item.Crew, item.Remote, item.Text, item.Files, s.now()); serr != nil {
			s.log.Warn("httpapi: peer mail body not cached", "seq", item.Seq, "err", serr)
		}
		cancel()
	}
	if pm := s.cfg.Yardr.PeerMail; pm == nil || !slices.Contains(pm.Crew, item.Crew) {
		s.log.Warn("httpapi: peer mail not mirrored: its crew is no longer listed", "seq", item.Seq)
		return drop()
	}
	// The first try renders the parts and keeps them, so a later language
	// change keeps the delivery fingerprint.
	parts := item.Parts
	if len(parts) == 0 {
		cat := i18n.MustFor(s.cfg.Language)
		remote, _, _ := strings.Cut(item.Remote, "@")
		head := cat.T("peer_mail.outgoing", map[string]any{"crew": item.Crew, "peer": remote + "@" + item.Peer})
		if item.Incoming {
			head = cat.T("peer_mail.incoming", map[string]any{"peer": remote + "@" + item.Peer, "crew": item.Crew})
		}
		parts = mailParts(cat, letter{seq: item.Seq, header: head, text: item.Text, files: blobRefs(item.Files)})
		save, cancel := saveCtx()
		if serr := s.st.SavePeerMailPendingParts(save, item.Seq, parts, s.now()); serr != nil {
			s.log.Warn("httpapi: peer mail parts not cached", "seq", item.Seq, "err", serr)
		}
		cancel()
	}
	first, r := s.sendParts(ctx, rt, "peermail:", parts, item.Seq)
	switch {
	case r.Delivered:
		save, cancel := saveCtx()
		defer cancel()
		return s.st.CompletePeerMailPending(save, item.Seq, store.PeerThread{
			Peer: item.Peer, Key: strconv.FormatUint(item.Seq, 10), ThreadID: rt.Thread, MessageID: first,
		}, s.now())
	case ctx.Err() != nil:
		return ctx.Err()
	case r.FailureKind == permanent:
		s.log.Error("httpapi: peer mail part refused; letter left", "seq", item.Seq, "reason", r.Reason)
		return drop()
	default:
		s.log.Warn("httpapi: peer mail part not sent for now; retrying", "seq", item.Seq, "reason", r.Reason)
		return reschedule(r.retryAfter)
	}
}
