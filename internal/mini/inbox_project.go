package mini

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"yardr-tg/internal/cards"
	"yardr-tg/internal/config"
	"yardr-tg/internal/i18n"
	"yardr-tg/internal/yard"
)

const (
	inboxMaxTitle   = 120
	inboxMaxExcerpt = 300
	inboxMaxQuote   = 60
)

// localActorRE matches yardr's peerMailName grammar (internal/store/peermail.go):
// local actors, crew members and peer segments never contain '@' or whitespace.
var localActorRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,63}$`)

// settingsLikeRE matches actual secret material that must be withheld even
// without a generic secret assignment match: PEM/OpenSSH private keys and
// OpenPGP private key armor, whitespace-separated netrc credentials, URL
// userinfo credentials (scheme://user:password@host), and secret assignments
// with values (bot_token=..., callback_secret=..., hook_secret=...).
// Ordinary credential-free URLs, filesystem paths and config filenames are NOT
// withheld: the inbox serves the paired operator's own mail on their own
// device, and hiding them concealed most Crew and operator mail without
// protecting any secret value.
var settingsLikeRE = regexp.MustCompile(
	`(?i)-----BEGIN [A-Z ]*(?:PRIVATE|SECRET) KEY(?: BLOCK)?-----` +
		`|(?:^|[\s;,])(?:machine\s+\S+(?:\s+\S+)*\s+(?:login|password|account)|default\s+(?:login|password)|login\s+\S+\s+password)\s+\S+` +
		`|\b(?:bot_token|callback_secret|hook_secret)\b\s*[:=]\s*\S` +
		`|(?:[a-z][a-z0-9+.-]*:|(?:^|[\s(<\[{"'\x60]))//[^\s/@:]*:[^\s/@]+@[^\s/]+`,
)

func (s *Server) buildInbox(
	actor string,
	box *yard.Mailbox, mailErr error,
	sent []yard.Event, sentErr error, links peerLinks,
	notes *yard.NotificationPage, notesErr error,
	rawCards []yard.Card, asksErr error,
	hooks inboxHooksResult,
) (inboxResponse, bool) {
	unavailable := []string{}
	limited := []string{}
	coreUnavailable := 0
	var collected []inboxItem
	var sources []inboxHookSource
	topicsClipped := false

	hasSecret := s.hasSecret
	if hasSecret == nil {
		hasSecret = func(str string) bool { return config.HasSecret(str, "") }
	}

	if mailErr != nil || !validMailbox(box) {
		unavailable = append(unavailable, inboxSectionMail)
		coreUnavailable++
	} else {
		letters := box.Mail
		if len(letters) >= inboxSectionLimit || box.Unread > len(letters) {
			limited = append(limited, inboxSectionMail)
		}
		if len(letters) > inboxSectionLimit {
			letters = letters[:inboxSectionLimit]
		}
		seen := make(map[uint64]bool, len(letters))
		for _, l := range letters {
			if item, ok := projectLetter(l, actor, hasSecret); ok {
				if item.ends = letterEnds(l, actor, links, hasSecret); item.ends != nil {
					item.To = l.To
				}
				collected = append(collected, item)
				seen[l.Seq] = true
			}
		}
		// The operator's sent and already-read mail only joins topics: the
		// letter of the unread window wins where both carry a seq.
		if sentErr != nil {
			unavailable = append(unavailable, inboxSectionSent)
		}
		for _, e := range sent {
			if l, _, ends, ok := mailEvent(e, links, hasSecret); ok && !seen[e.Seq] && ends != nil && ends.mine(actor) {
				item := projectMail(l, hasSecret)
				to, withheld := sanitizeInboxText(ends.toLabel, inboxMaxTitle, false, hasSecret)
				item.ends, item.To, item.Hidden = ends, to, item.Hidden || withheld
				collected = append(collected, item)
				seen[e.Seq] = true
			}
		}
		topicsClipped = len(letters) >= inboxSectionLimit || box.Unread > len(letters) || len(sent) >= inboxSectionLimit
	}

	if notesErr != nil || !validNotifications(notes) {
		unavailable = append(unavailable, inboxSectionNotifications)
		coreUnavailable++
	} else {
		list := notes.Notifications
		if len(list) >= inboxSectionLimit || notes.Unread > len(list) {
			limited = append(limited, inboxSectionNotifications)
		}
		if len(list) > inboxSectionLimit {
			list = list[:inboxSectionLimit]
		}
		proj, hookSources := projectNotificationsWithHooks(list, hooks, hasSecret)
		collected = append(collected, proj...)
		sources = hookSources
	}

	if asksErr != nil || !validCards(rawCards) {
		unavailable = append(unavailable, inboxSectionAsks)
		coreUnavailable++
	} else {
		asksLimited := len(rawCards) > inboxSectionLimit
		kept := 0
		for _, c := range rawCards {
			item, ok := projectAsk(c, actor, s.cardFilter, s.cat, hasSecret)
			if !ok {
				continue
			}
			if kept >= inboxSectionLimit {
				asksLimited = true
				break
			}
			collected = append(collected, item)
			kept++
		}
		if asksLimited {
			limited = append(limited, inboxSectionAsks)
		}
	}

	if coreUnavailable == 3 {
		return inboxResponse{}, true
	}

	if hooks.unavailable {
		unavailable = append(unavailable, inboxSectionHooks)
	}
	if hooks.limited {
		limited = append(limited, inboxSectionHooks)
	}

	items := groupInboxTopics(dedupAndSortInbox(collected), inboxScopeMine, actor, topicsClipped, sentErr != nil)
	return inboxResponse{
		Items:       items,
		Sources:     sources,
		Unavailable: unavailable,
		Limited:     limited,
	}, false
}

func validMailbox(box *yard.Mailbox) bool {
	if box == nil || box.Unread < 0 {
		return false
	}
	for _, l := range box.Mail {
		if l.Seq == 0 || l.At.IsZero() {
			return false
		}
	}
	return true
}

func validNotifications(page *yard.NotificationPage) bool {
	if page == nil || page.Unread < 0 {
		return false
	}
	for _, n := range page.Notifications {
		if n.Seq == 0 || n.At.IsZero() {
			return false
		}
	}
	return true
}

func validCards(list []yard.Card) bool {
	for _, c := range list {
		if c.ID == "" || c.Kind == "" {
			return false
		}
	}
	return true
}

func isPeerAddress(addr string) bool {
	name, peer, ok := strings.Cut(addr, "@")
	return ok && localActorRE.MatchString(name) && localActorRE.MatchString(peer)
}

func projectLetter(l yard.Letter, actor string, hasSecret func(string) bool) (inboxItem, bool) {
	if l.To != actor {
		return inboxItem{}, false
	}
	return projectMail(l, hasSecret), true
}

// projectMail applies the inbox redaction and origin rules to one letter,
// whoever it is addressed to.
func projectMail(l yard.Letter, hasSecret func(string) bool) inboxItem {
	fromIntactPeer := isPeerAddress(l.From)
	senderIntactPeer := isPeerAddress(l.Sender)
	fromCleanLocal := localActorRE.MatchString(l.From)
	external := l.Sender != "" || l.As != "" || strings.Contains(l.From, "@") || !fromCleanLocal

	item := inboxItem{
		Key: "mail:" + strconv.FormatUint(l.Seq, 10),
		At:  l.At.UTC(),
		seq: l.Seq,
	}

	var rawSender string
	if external {
		item.Origin = inboxOriginExternal
		item.Kind = "peer"
		switch {
		case fromIntactPeer:
			rawSender = l.From
		case senderIntactPeer:
			rawSender = l.Sender
		default:
			rawSender = l.From
		}
		if fromIntactPeer && (l.Sender == "" || senderIntactPeer) &&
			l.As != "" && localActorRE.MatchString(l.As) && !isSuspectText(l.As, hasSecret) {
			item.As = l.As
		}
	} else {
		item.Origin = inboxOriginInternal
		rawSender = l.From
		switch {
		case l.Timer != "":
			item.Kind = "timer"
		case l.Answered > 0:
			item.Kind = "reply"
		default:
			item.Kind = "mail"
		}
	}

	sender, senderWithheld := sanitizeInboxText(rawSender, inboxMaxTitle, false, hasSecret)
	if !senderWithheld {
		item.Sender = sender
	}
	excerpt, excerptWithheld := sanitizeInboxText(l.Text, inboxMaxExcerpt, false, hasSecret)
	if !excerptWithheld {
		item.Excerpt = excerpt
	}
	if l.Answered > 0 {
		item.ReplyTo = strconv.FormatUint(l.Answered, 10)
		if l.AnsweredPreview != "" {
			quote, quoteWithheld := sanitizeInboxText(l.AnsweredPreview, inboxMaxQuote, true, hasSecret)
			if !quoteWithheld && quote != "" {
				item.AnsweredPreview = quote
			}
		}
	}
	item.Hidden = senderWithheld || excerptWithheld
	if !item.Hidden {
		item.Pages = keptPages(l.Files, hasSecret)
	}
	return item
}

func projectNotification(n yard.Notification, hasSecret func(string) bool) inboxItem {
	item := inboxItem{
		Key:       "notice:" + strconv.FormatUint(n.Seq, 10),
		At:        n.At.UTC(),
		seq:       n.Seq,
		eventKind: n.Kind,
	}
	if n.Kind == "hook" || (n.Source != "" && n.Source != "yardr") {
		item.Kind = "hook"
		item.Origin = inboxOriginExternal
		src, withheld := sanitizeInboxText(n.Source, inboxMaxTitle, false, hasSecret)
		if withheld {
			item.Hidden = true
		} else {
			item.Source = src
		}
		return item
	}
	item.Origin = inboxOriginInternal
	if n.Reason == "mentioned" {
		item.Kind = "mention"
	} else {
		item.Kind = "note"
	}
	if beadIDRE.MatchString(n.Bead) {
		item.Bead = n.Bead
	}
	title, withheld := sanitizeInboxText(n.Title, inboxMaxTitle, false, hasSecret)
	if withheld {
		item.Hidden = true
	} else {
		item.Title = title
	}
	return item
}

func projectAsk(c yard.Card, actor string, filter config.CardFilter, cat *i18n.Catalog, hasSecret func(string) bool) (inboxItem, bool) {
	if c.State != yard.CardOpen || c.To != actor || !c.Matches(filter) {
		return inboxItem{}, false
	}
	if c.Kind == yard.CardKindMove || c.Kind == yard.CardKindPreview || c.Transport == yard.TransportLocalOnly {
		return inboxItem{}, false
	}
	if !beadIDRE.MatchString(c.Bead) || c.Ask == 0 || c.ID != cards.AskCardID(c.Bead, c.Ask) {
		return inboxItem{}, false
	}
	if strings.Contains(c.Asker, "@") || (c.Asker != "" && !localActorRE.MatchString(c.Asker)) {
		return inboxItem{}, false
	}

	defaulted := len(c.Default) > 0 && c.DefaultAt != nil
	item := inboxItem{
		Key:      c.ID,
		Kind:     yard.CardKindAsk,
		Origin:   inboxOriginInternal,
		At:       c.Since.UTC(),
		Bead:     c.Bead,
		CardID:   c.ID,
		seq:      c.Ask,
		blocking: !defaulted,
	}
	if defaulted {
		dt := c.DefaultAt.UTC()
		item.DefaultAt = &dt
	}
	if c.Asker != "" && !isSuspectText(c.Asker, hasSecret) {
		item.Sender = c.Asker
	}

	if isSensitiveAsk(c) {
		item.Title = sensitiveAskLabel(cat)
		item.Hidden = true
		return item, true
	}

	loc := cards.LocalizeCard(cat, &c)
	title, withheld := sanitizeInboxText(loc.Title, inboxMaxTitle, false, hasSecret)
	if _, rawWithheld := sanitizeInboxText(c.Title, inboxMaxTitle, false, hasSecret); withheld || rawWithheld {
		item.Title = sensitiveAskLabel(cat)
		item.Hidden = true
	} else {
		item.Title = title
	}
	return item, true
}

func isSensitiveAsk(c yard.Card) bool {
	if c.Kind != yard.CardKindAsk {
		return true
	}
	if c.Secret != nil || c.Run != nil || c.Setup != nil || c.DepotPush != nil || c.Identity != nil {
		return true
	}
	if (c.Concealed != nil && *c.Concealed) || c.Weighty || c.Strong || len(c.Weight) > 0 {
		return true
	}
	for _, f := range c.Fields {
		if f.Concealed || !f.Optional {
			return true
		}
	}
	for _, a := range c.Actions {
		if a.RequiresWeighed || a.Action == "give_secret" || a.Action == "approve" {
			return true
		}
		for _, f := range a.Fields {
			if f.Concealed || !f.Optional {
				return true
			}
		}
	}
	return false
}

func sensitiveAskLabel(cat *i18n.Catalog) string {
	if cat != nil {
		return cat.T("mini.inbox_ask_sensitive", nil)
	}
	return "Sensitive ask — open in Telegram chat"
}

func dedupPriority(kind string) int {
	switch kind {
	case yard.CardKindAsk:
		return 3
	case "mail", "reply", "timer", "peer":
		return 2
	default:
		return 1
	}
}

func dedupAndSortInbox(in []inboxItem) []inboxItem {
	asksByKey := make(map[string]inboxItem)
	askSeqs := make(map[uint64]struct{})
	askBeadAt := make(map[string]struct{})
	mailBySeq := make(map[uint64]inboxItem)
	var notices []inboxItem

	for _, item := range in {
		switch dedupPriority(item.Kind) {
		case 3:
			if _, exists := asksByKey[item.Key]; !exists {
				asksByKey[item.Key] = item
			}
			askSeqs[item.seq] = struct{}{}
			if item.Bead != "" {
				askBeadAt[item.Bead+"|"+item.At.Format("2006-01-02T15:04:05.999999999Z")] = struct{}{}
			}
		case 2:
			if prev, exists := mailBySeq[item.seq]; !exists || item.Key < prev.Key {
				mailBySeq[item.seq] = item
			}
		default:
			notices = append(notices, item)
		}
	}

	noticeBySeq := make(map[uint64]inboxItem, len(notices))
	for _, n := range notices {
		if _, dupMail := mailBySeq[n.seq]; dupMail {
			continue
		}
		if n.eventKind == "ask" || n.eventKind == "asked" {
			if _, dupAsk := askSeqs[n.seq]; dupAsk {
				continue
			}
			if n.Bead != "" {
				if _, dupBeadAt := askBeadAt[n.Bead+"|"+n.At.Format("2006-01-02T15:04:05.999999999Z")]; dupBeadAt {
					continue
				}
			}
		}
		if prev, exists := noticeBySeq[n.seq]; !exists || n.Key < prev.Key {
			noticeBySeq[n.seq] = n
		}
	}

	items := make([]inboxItem, 0, len(asksByKey)+len(mailBySeq)+len(noticeBySeq))
	for _, item := range asksByKey {
		items = append(items, item)
	}
	for _, item := range mailBySeq {
		items = append(items, item)
	}
	for _, item := range noticeBySeq {
		items = append(items, item)
	}
	sortInbox(items)
	return items
}

// sortInbox puts blocking asks first, then the newest, then by key.
func sortInbox(items []inboxItem) {
	slices.SortFunc(items, func(a, b inboxItem) int {
		if a.blocking != b.blocking {
			if a.blocking {
				return -1
			}
			return 1
		}
		if c := b.At.Compare(a.At); c != 0 {
			return c
		}
		return cmp.Compare(a.Key, b.Key)
	})
}

func isSuspectText(s string, hasSecret func(string) bool) bool {
	if s == "" {
		return false
	}
	if hasSecret(s) {
		return true
	}
	plain := config.StripANSI(s)
	return settingsLikeRE.MatchString(s) || settingsLikeRE.MatchString(plain)
}

// sanitizeInboxText strips ANSI escapes, control characters, and Unicode format/
// bidi spoofing characters. Secret and settings checks run on both the full
// original string and the full normalized string before any truncation.
// When quoteMode is true, text exceeding maxRunes is clipped to maxRunes runes
// plus an ellipsis; otherwise total output is bounded to maxRunes runes.
func sanitizeInboxText(raw string, maxRunes int, quoteMode bool, hasSecret func(string) bool) (string, bool) {
	if raw == "" {
		return "", false
	}
	if isSuspectText(raw, hasSecret) {
		return "", true
	}
	norm := normalizeInboxString(raw)
	if norm == "" {
		return "", false
	}
	if isSuspectText(norm, hasSecret) {
		return "", true
	}
	runes := []rune(norm)
	if len(runes) <= maxRunes {
		return norm, false
	}
	if quoteMode {
		return strings.TrimRight(string(runes[:maxRunes]), " ") + "…", false
	}
	if maxRunes <= 1 {
		return "…", false
	}
	return strings.TrimRight(string(runes[:maxRunes-1]), " ") + "…", false
}

func normalizeInboxString(raw string) string {
	stripped := config.StripANSI(raw)
	var b strings.Builder
	b.Grow(len(stripped))
	pendingSpace := false
	for i := 0; i < len(stripped); {
		r, size := utf8.DecodeRuneInString(stripped[i:])
		i += size
		if r == utf8.RuneError && size == 1 {
			continue
		}
		if unicode.IsSpace(r) {
			if b.Len() > 0 {
				pendingSpace = true
			}
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		if pendingSpace {
			b.WriteByte(' ')
			pendingSpace = false
		}
		b.WriteRune(r)
	}
	return b.String()
}
