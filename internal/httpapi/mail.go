package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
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
	seq    uint64
	header string // the first line, before the part counter
	text   string
	files  []yard.BlobRef
}

// mailParts renders l as HTML parts: the header line (with the part
// counter, the files line on the first) and the text as a literal quote,
// each part within Telegram's visible limit.
func mailParts(cat *i18n.Catalog, l letter) []string {
	files := ""
	if len(l.files) > 0 {
		var names []string
		for i, f := range l.files {
			if i == 5 {
				names = append(names[:5], strings.TrimSpace(cat.T("mail.files_more", map[string]any{"rest": len(l.files) - 5})))
				break
			}
			names = append(names, cmpOr(f.Name, cat.T("mail.file", nil)))
		}
		files = "\n" + cat.T("mail.files", map[string]any{"names": strings.Join(names, ", ")})
	}
	room := max(tg.MaxTextUnits-tg.UTF16Len(l.header+files)-32, 256)
	chunks := splitUnits(l.text, room)
	out := make([]string, len(chunks))
	for i, c := range chunks {
		head := l.header
		if len(chunks) > 1 {
			head += cat.T("mail.part_counter", map[string]any{"index": i + 1, "count": len(chunks)})
		}
		if i == 0 {
			head += files
		}
		out[i] = tg.EscapeHTML(head)
		if strings.TrimSpace(c) != "" {
			out[i] += "\n<blockquote>" + tg.EscapeHTML(c) + "</blockquote>"
		}
	}
	return out
}

func cmpOr(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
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
		parts := mailParts(cat, letter{seq: m.Seq, header: head, text: m.Text, files: m.Files})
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
	return stream.Subscribe("peer mail", func(ctx context.Context, e yard.Event) { s.peerEvent(ctx, e, floors, rt) }), nil
}

// floor reads crew's floor into floors: as stored, else the yard's head
// now, stored; nothing while neither answers.
func (s *Server) floor(ctx context.Context, floors map[string]int64, crew string) {
	v, ok, err := s.st.PeerCursor(ctx, store.PeerInbound, crew)
	if err == nil && !ok {
		var head uint64
		if head, err = s.yard.Head(ctx); err == nil {
			v, err = s.st.AdvancePeerCursor(ctx, store.PeerInbound, crew, int64(head), s.now())
		}
	}
	if err != nil {
		s.log.Warn("httpapi: peer mail crew floor not read; read again at its next event", "crew", crew, "err", err)
		return
	}
	floors[crew] = v
}

func (s *Server) peerEvent(ctx context.Context, e yard.Event, floors map[string]int64, rt relay.Route) {
	var d mailData
	if len(e.Data) == 0 || json.Unmarshal(e.Data, &d) != nil {
		return
	}
	listed := func(crew string) bool {
		if _, ok := floors[crew]; !ok && slices.Contains(s.cfg.Yardr.PeerMail.Crew, crew) {
			s.floor(ctx, floors, crew)
		}
		f, ok := floors[crew]
		return ok && int64(e.Seq) > f
	}
	switch {
	case e.Kind == "mail" && d.FromPeer != "" && d.ToPeer == "":
		if listed(d.To) && !d.ToUser {
			s.mirror(ctx, rt, e.Seq, d, true, d.To)
		}
	case e.Kind == "mail" && d.ToPeer != "":
		if listed(e.Actor) && d.ID != "" {
			if err := s.st.PutPeerMailOut(ctx, d.ToPeer, d.ID, int64(e.Seq), s.now()); err != nil {
				s.log.Warn("httpapi: peer mail out not recorded", "seq", e.Seq, "err", err)
			}
		}
	case (e.Kind == "peer_message_sent" || e.Kind == "peer_message_failed") && d.Kind == "mail" && e.Actor == "yard":
		// The row goes once the letter is mirrored or never will be; a read
		// or send that may yet work keeps it for the event's replay.
		seq, ok, err := s.st.PeerMailOut(ctx, d.Peer, d.ID)
		if err != nil || !ok {
			return
		}
		if e.Kind == "peer_message_sent" {
			evs, err := s.yard.EventsSince(ctx, uint64(seq)-1, 1)
			var out mailData
			var ce *yard.CallError
			switch {
			case err != nil && !errors.As(err, &ce):
				s.log.Warn("httpapi: peer mail not mirrored for now: its letter was not read back", "seq", seq, "err", err)
				return
			case err != nil || len(evs) != 1 || evs[0].Seq != uint64(seq) || evs[0].Kind != "mail" || json.Unmarshal(evs[0].Data, &out) != nil:
				s.log.Warn("httpapi: peer mail not mirrored: its letter was not read back", "seq", seq)
			default:
				out.FromPeer = d.Peer // the link as it is called now
				if !s.mirror(ctx, rt, uint64(seq), out, false, evs[0].Actor) {
					return
				}
			}
		}
		if err := s.st.DropPeerMailOut(ctx, d.Peer, d.ID); err != nil {
			s.log.Warn("httpapi: peer mail out not dropped", "seq", seq, "err", err)
		}
	}
}

// mirror sends one peer letter, retrying a send Telegram did not take for
// a while; the ledger keeps a part from going twice. It is true once the
// letter is sent or refused for good.
func (s *Server) mirror(ctx context.Context, rt relay.Route, seq uint64, d mailData, incoming bool, crew string) bool {
	cat := i18n.MustFor(s.cfg.Language)
	remote, peer := d.From, d.FromPeer
	if !incoming {
		remote = d.To
	}
	remote, _, _ = strings.Cut(remote, "@")
	head := cat.T("peer_mail.outgoing", map[string]any{"crew": crew, "peer": remote + "@" + peer})
	if incoming {
		head = cat.T("peer_mail.incoming", map[string]any{"peer": remote + "@" + peer, "crew": crew})
	}
	parts := mailParts(cat, letter{seq: seq, header: head, text: d.Text, files: d.Files})
	for wait := time.Second; ; wait = min(wait*2, 30*time.Second) {
		first, r := s.sendParts(ctx, rt, "peermail:", parts, seq)
		switch {
		case r.Delivered:
			_ = s.st.PutPeerThread(ctx, store.PeerThread{Peer: peer, Key: strconv.FormatUint(seq, 10), ThreadID: rt.Thread,
				MessageID: first}, s.now())
			return true
		case r.FailureKind == permanent:
			s.log.Error("httpapi: peer mail part refused; letter left", "seq", seq, "reason", r.Reason)
			return true
		case wait >= 30*time.Second:
			s.log.Error("httpapi: peer mail part not sent; letter left", "seq", seq)
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(wait):
		}
	}
}
