package mini

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"yardr-tg/internal/yard"
)

// inboxSectionSent is Mine's read of the operator's sent and already-read
// mail (the mail event window), which only adds context to topics.
const inboxSectionSent = "sent"

// inboxTopic is one read-only conversation between two exact mail
// endpoints in the scope's window, its messages oldest first.
type inboxTopic struct {
	A        string              `json:"a"`
	B        string              `json:"b"`
	Count    int                 `json:"count"`
	Clipped  bool                `json:"clipped,omitempty"`
	SentGone bool                `json:"sent_unavailable,omitempty"`
	Messages []inboxTopicMessage `json:"messages"`
}

// inboxTopicMessage is one projected mail of a topic. ReplyTo names a
// message of the same topic only; an answer to anything else (out of the
// window, pruned, another pair's) is ReplyGone and carries no quote.
type inboxTopicMessage struct {
	Pages     []keptPage `json:"pages,omitempty"`
	Seq       string     `json:"seq"`
	At        time.Time  `json:"at"`
	From      string     `json:"from,omitempty"`
	To        string     `json:"to,omitempty"`
	FromA     bool       `json:"from_a"`
	Origin    string     `json:"origin"`
	As        string     `json:"as,omitempty"`
	Excerpt   string     `json:"excerpt,omitempty"`
	Hidden    bool       `json:"hidden,omitempty"`
	ReplyTo   string     `json:"reply_to,omitempty"`
	ReplyGone bool       `json:"reply_unavailable,omitempty"`
}

// mailParty is one exact endpoint: a local crew member or user (one
// namespace in the yard) or the stable member of one peer link, never a
// display spelling, an alias or the user a peer is trusted as. peer is the
// link's name today and link its identity across renames.
type mailParty struct {
	peer, link, name string
	user             bool // the receiving side was marked to_user
}

func (p mailParty) id() string {
	if p.peer == "" {
		return "l:" + p.name
	}
	return "p:" + p.link + "/" + p.name
}

// peerLinks are the yard's links as Peers lists them, asked which one a
// peer name in mail of seq meant (native store peerrename.go): a renamed
// link is still itself, and a yard added later under a freed name is
// another. Without them (a failed read) no peer end is verified.
type peerLinks []yard.Peer

// at is the link the mail event seq called name, nil when it is none of
// today's links: removed, replaced or never one.
func (ps peerLinks) at(name string, seq uint64) *yard.Peer {
	for i, p := range ps {
		from := p.Since
		for _, w := range p.Was {
			if w.Name == name && seq > from && seq < w.Until {
				return ps.known(i)
			}
			from = w.Until
		}
		if p.Name == name && seq > from {
			return ps.known(i)
		}
	}
	return nil
}

// named is the link called name today that mail of seq came by: a letter
// of UserInbox already carries the name its link has now.
func (ps peerLinks) named(name string, seq uint64) *yard.Peer {
	for i, p := range ps {
		if p.Name == name && seq > p.Since {
			return ps.known(i)
		}
	}
	return nil
}

func (ps peerLinks) known(i int) *yard.Peer {
	if ps[i].Key == "" {
		return nil
	}
	return &ps[i]
}

func peerParty(p *yard.Peer, member string) mailParty {
	return mailParty{peer: p.Name, link: strconv.FormatUint(p.Since, 10) + "/" + p.Key, name: member}
}

func (p mailParty) label() string {
	if p.peer == "" {
		return p.name
	}
	return p.name + "@" + p.peer
}

// mailEnds are the exact endpoints of one mail that may join a topic, with
// the recipient as the mail spells it.
type mailEnds struct {
	from, to mailParty
	toLabel  string
	answered uint64
}

func (e *mailEnds) check(hasSecret func(string) bool) *mailEnds {
	for _, s := range []string{e.from.name, e.from.peer, e.to.name, e.to.peer} {
		if s != "" && (!localActorRE.MatchString(s) || isSuspectText(s, hasSecret)) {
			return nil
		}
	}
	if e.from.name == "" || e.to.name == "" || e.from.id() == e.to.id() || (e.from.peer != "" && e.to.peer != "") {
		return nil
	}
	return e
}

func (e *mailEnds) mine(actor string) bool {
	return (e.from.peer == "" && e.from.name == actor) || (e.to.peer == "" && e.to.user && e.to.name == actor)
}

// crew reports whether a current crew member is one end. Mail to a user
// joins only when that user is the paired operator: another user's inbox
// stays theirs.
func (e *mailEnds) crew(roster map[string]bool, actor string) bool {
	if e.to.user && e.to.name != actor {
		return false
	}
	return (e.from.peer == "" && roster[e.from.name]) || (e.to.peer == "" && !e.to.user && roster[e.to.name])
}

// mailEventData is a mail event's own fields (yardr store sendMail,
// mailPeer and deliverMail); unknown fields are passed over.
type mailEventData struct {
	Files      []yard.BlobRef `json:"files,omitempty"`
	To         string         `json:"to"`
	ToPeer     *string        `json:"to_peer"`
	ToMember   string         `json:"to_member"`
	ToUser     bool           `json:"to_user"`
	From       string         `json:"from"`
	FromPeer   string         `json:"from_peer"`
	FromMember string         `json:"from_member"`
	Sender     string         `json:"sender"`
	As         string         `json:"as"`
	Text       string         `json:"text"`
	Timer      string         `json:"timer"`
	Answered   uint64         `json:"answered"`
	// RefusedFrom, Undelivered and NotTaken mark yard-authored peer
	// failure mail (yardr mailRefused, undelivered, ask/note/read
	// given-up); other yard mail carries none of them.
	RefusedFrom string `json:"refused_from"`
	Undelivered string `json:"undelivered"`
	NotTaken    string `json:"not_taken"`
}

// mailEvent decodes one mail event into the letter the inbox projects, its
// inbound stable sender qualified as <member>@<peer> the way the yard's
// MailReplySender is, and its exact ends when it has them. The event keeps
// the peer name it was logged with; links says which link that was.
func mailEvent(e yard.Event, links peerLinks, hasSecret func(string) bool) (yard.Letter, mailEventData, *mailEnds, bool) {
	var d mailEventData
	if e.Seq == 0 || e.At.IsZero() || json.Unmarshal(e.Data, &d) != nil {
		return yard.Letter{}, d, nil, false
	}
	member := cmp.Or(d.Sender, d.FromMember)
	sender := member
	if member != "" && d.FromPeer != "" && !strings.Contains(member, "@") {
		sender = member + "@" + d.FromPeer
	}
	l := yard.Letter{Seq: e.Seq, At: e.At, From: e.Actor, Sender: sender, To: d.To, Text: d.Text, As: d.As, Timer: d.Timer, Answered: d.Answered, Files: d.Files}
	if d.Timer != "" || e.Actor == "yard" {
		return l, d, nil, true
	}
	ends := &mailEnds{to: mailParty{name: d.To, user: d.ToUser}, toLabel: d.To, answered: d.Answered}
	switch {
	case d.FromPeer != "":
		p := links.at(d.FromPeer, e.Seq)
		if p == nil || d.ToPeer != nil || e.Actor != d.From+"@"+d.FromPeer {
			// The from-link is unverified (removed, replaced or never
			// one, like the yard's unlinked events): the arrival
			// mapping is cleared with it, as native MailReplySender
			// and SpeaksAs do, so no trust badge is shown.
			l.Sender, l.As = "", ""
			return l, d, nil, true
		}
		ends.from = peerParty(p, member)
	case d.As != "":
		return l, d, nil, true
	default:
		ends.from = mailParty{name: e.Actor}
	}
	if d.ToPeer != nil {
		p := links.at(*d.ToPeer, e.Seq)
		if p == nil || d.ToUser {
			return l, d, nil, true
		}
		ends.to = peerParty(p, d.ToMember)
		ends.toLabel = d.To + "@" + *d.ToPeer
	}
	return l, d, ends.check(hasSecret), true
}

// letterEnds are the exact ends of a letter of actor's unread inbox: its
// stable Sender for peer mail, its local author otherwise.
func letterEnds(l yard.Letter, actor string, links peerLinks, hasSecret func(string) bool) *mailEnds {
	if l.Timer != "" || l.From == "yard" || l.To != actor {
		return nil
	}
	ends := &mailEnds{to: mailParty{name: actor, user: true}, toLabel: actor, answered: l.Answered}
	if l.Sender == "" && !strings.Contains(l.From, "@") {
		if l.As != "" {
			return nil
		}
		ends.from = mailParty{name: l.From}
		return ends.check(hasSecret)
	}
	member, peer, ok := strings.Cut(l.Sender, "@")
	_, fromPeer, _ := strings.Cut(l.From, "@")
	p := links.named(peer, l.Seq)
	if !ok || !isPeerAddress(l.From) || fromPeer != peer || p == nil {
		return nil
	}
	ends.from = peerParty(p, member)
	return ends.check(hasSecret)
}

// groupInboxTopics folds every mail item with exact ends into one topic per
// unordered pair of the scope, and leaves every other item standalone.
// first is the party shown first where it takes part (Mine's operator);
// otherwise a local party comes before a peer, then by name.
func groupInboxTopics(items []inboxItem, scope, first string, clipped, sentGone bool) []inboxItem {
	byPair := map[string][]inboxItem{}
	out := make([]inboxItem, 0, len(items))
	for _, it := range items {
		if it.ends == nil {
			out = append(out, it)
			continue
		}
		a, b := it.ends.from.id(), it.ends.to.id()
		if b < a {
			a, b = b, a
		}
		byPair[a+"\x00"+b] = append(byPair[a+"\x00"+b], it)
	}
	for pair, msgs := range byPair {
		out = append(out, topicItem(scope, pair, first, msgs, clipped, sentGone))
	}
	sortInbox(out)
	return out
}

func topicItem(scope, pair, first string, msgs []inboxItem, clipped, sentGone bool) inboxItem {
	slices.SortFunc(msgs, func(x, y inboxItem) int {
		return cmp.Or(x.At.Compare(y.At), cmp.Compare(x.seq, y.seq))
	})
	a, b := msgs[0].ends.from, msgs[0].ends.to
	if b.id() < a.id() {
		a, b = b, a
	}
	if b.peer == "" && b.name == first {
		a, b = b, a
	}
	inTopic := make(map[uint64]bool, len(msgs))
	for _, m := range msgs {
		inTopic[m.seq] = true
	}
	topic := &inboxTopic{A: a.label(), B: b.label(), Count: len(msgs), Clipped: clipped, SentGone: sentGone, Messages: make([]inboxTopicMessage, 0, len(msgs))}
	origin := inboxOriginInternal
	if a.peer != "" || b.peer != "" {
		origin = inboxOriginExternal
	}
	for _, m := range msgs {
		tm := inboxTopicMessage{
			Seq: strconv.FormatUint(m.seq, 10), At: m.At, From: m.Sender, To: m.To, FromA: m.ends.from.id() == a.id(),
			Origin: m.Origin, As: m.As, Excerpt: m.Excerpt, Hidden: m.Hidden, Pages: m.Pages,
		}
		if n := m.ends.answered; n != 0 && inTopic[n] && n != m.seq {
			tm.ReplyTo = strconv.FormatUint(n, 10)
		} else if n != 0 {
			tm.ReplyGone = true
		}
		topic.Messages = append(topic.Messages, tm)
	}
	latest := msgs[len(msgs)-1]
	sum := sha256.Sum256([]byte(scope + "\x00" + pair))
	return inboxItem{
		Key: "topic:" + hex.EncodeToString(sum[:12]), Kind: "topic", Origin: origin, At: latest.At,
		Sender: latest.Sender, Excerpt: latest.Excerpt, Hidden: latest.Hidden, Topic: topic, seq: latest.seq,
	}
}
