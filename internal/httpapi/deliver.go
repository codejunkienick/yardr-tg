package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/media"
	"yardr-tg/internal/relay"
	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// Answer reasons and failure kinds, as the Python bridge's receipts.
const (
	permanent        = "permanent"
	transient        = "transient"
	reasonNotSent    = "transport_unavailable_not_sent"
	reasonAmbiguous  = "ambiguous_delivery_requires_manual_reconciliation"
	reasonTooLong    = "text_required_maximum_4096_utf16_units"
	maxRateLimitWait = 10 * time.Second
)

// receipt is a delivery's answer.
type receipt struct {
	Delivered            bool   `json:"delivered"`
	MessageID            string `json:"message_id,omitempty"`
	Conversation         string `json:"conversation,omitempty"`
	DeliveredFormat      string `json:"delivered_format,omitempty"`
	FormatFallbackReason string `json:"format_fallback_reason,omitempty"`
	Reason               string `json:"reason,omitempty"`
	FailureKind          string `json:"failure_kind,omitempty"`
	Changed              *bool  `json:"changed,omitempty"`
	Already              bool   `json:"already,omitempty"`
	Replaced             bool   `json:"replaced,omitempty"`

	retryAfter time.Duration
}

// file is one outbound attachment as the request names it.
type file struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
}

// outbound is one checked /v1/send, /v1/tell or mail mirror.
type outbound struct {
	route            relay.Route
	key              string
	text             string
	format           string // plain, html or markdown
	fallback         string // auto format's reason the text went plain
	silent           bool
	spoiler          bool
	effect           string // a resolved message_effect_id, "" when none
	notice           bool   // a plain /v1/tell, whose prefix is presentation only
	mirror           bool   // a yardmail or peermail part
	textOptions      bool
	replyTo          int64
	replaceMessageID int64
	files            []file
	keyboard         *tg.InlineKeyboardMarkup
	asks             []store.AgentAsk // the ask: and act: ids the keyboard carries
}

// optionLineRE is one lettered option line of the visible text: a bullet,
// one capital A-D, then ':', ')' or a spaced dash.
var optionLineRE = regexp.MustCompile(`^\s*(?:[•\-*]\s*)?([A-D])(?::|\)|\s+[-—])`)

// offersOptions reports whether visible text offers a choice as lettered
// lines: A and B at least. Such a choice needs buttons (a native card),
// unless the sender says text_options.
func offersOptions(visible string) bool {
	seen := map[string]bool{}
	for _, l := range strings.Split(strings.ReplaceAll(visible, "\r\n", "\n"), "\n") {
		if m := optionLineRE.FindStringSubmatch(l); m != nil {
			seen[m[1]] = true
		}
	}
	return seen["A"] && seen["B"]
}

func fingerprint(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// send checks o, reserves its key and records the outcome of the Telegram
// delivery. All attempts share the reservation.
func (s *Server) send(ctx context.Context, o outbound) receipt {
	conv := o.route.Conversation
	fail := func(reason string) receipt {
		return receipt{Conversation: conv, Reason: reason, FailureKind: permanent}
	}
	body, visible, reason := tg.Render(o.text, o.format)
	if reason != "" {
		return fail(reason)
	}
	needsKeyboard := !o.textOptions && o.keyboard == nil && offersOptions(visible)
	if o.notice {
		body = config.Notice(s.cfg.Telegram.SystemPrefix, body)
		visible = body
	}
	caption := len(o.files) > 0
	switch {
	case o.spoiler && !caption:
		return fail("spoiler_requires_photo_or_video")
	case strings.TrimSpace(visible) == "" && !caption, tg.UTF16Len(visible) > tg.MaxTextUnits:
		return fail(reasonTooLong)
	case len(o.files) == 1 && o.files[0].Kind == tg.KindVideoNote && visible != "":
		return fail("video_note_takes_no_caption")
	case caption && tg.UTF16Len(visible) > tg.MaxCaptionUnits:
		return fail("caption_exceeds_1024_utf16_units")
	}
	if r := attachmentRefusal(o.files, o.spoiler); r != "" {
		return fail(r)
	}
	if room := tg.MaxTextUnits; len(o.asks) > 0 {
		if caption {
			room = tg.MaxCaptionUnits
		}
		for _, a := range o.asks { // an answer's "✓ <label>" line must fit
			for _, opt := range a.Options {
				if strings.HasPrefix(a.ID, "ask:") && tg.UTF16Len(visible+"\n✓ "+opt.Text) > room {
					return fail("invalid_keyboard")
				}
			}
		}
	}
	what := map[string]any{"conversation": conv, "text": o.text, "format": o.format, "silent": o.silent,
		"text_options": o.textOptions, "reply_to": o.replyTo, "files": o.files}
	if o.keyboard != nil { // so a key saved before keyboards keeps its fingerprint
		what["keyboard"] = o.keyboard
	}
	if o.replaceMessageID > 0 {
		what["replace_message_id"] = o.replaceMessageID
	}
	if o.effect != "" { // so a key saved before effects keeps its fingerprint
		what["effect"] = o.effect
	}
	if o.spoiler {
		what["spoiler"] = true
	}
	fp := fingerprint(what)
	if needsKeyboard {
		saved, ok, err := s.st.Delivery(ctx, o.key)
		if err != nil || !ok || saved.Fingerprint != fp || saved.Status == store.DeliveryFailed {
			return fail("options_need_keyboard")
		}
	}
	// Every path is checked against the protected-path policy before the
	// ledger is touched; each Open checks it again on the file it opens.
	var files []media.Outbound
	for i, f := range o.files {
		ob, err := media.PrepareOutbound(s.cfg, f.Kind, f.Path)
		var oe *media.OutboundError
		if errors.As(err, &oe) {
			return fail(oe.Reason)
		} else if err != nil {
			return fail("attachment_file_unreadable")
		}
		o.files[i].Kind = ob.Kind
		files = append(files, ob)
	}
	// Extensionless paths resolved their kinds above; re-run the gates
	// that could not judge them. For known kinds this repeats the verdict.
	if r := attachmentRefusal(o.files, o.spoiler); r != "" {
		return fail(r)
	}
	if o.keyboard != nil && !keyboardFits(o) {
		return fail("invalid_keyboard")
	}
	d, reserved, err := s.st.ReserveDeliveryIn(ctx, o.key, fp, conv, s.now())
	if errors.Is(err, store.ErrFingerprintMismatch) {
		return fail("idempotency_key_conflict")
	}
	if err != nil || !reserved {
		r := ledgerReceipt(d, err)
		r.Conversation = conv
		if r.Delivered && o.replaceMessageID > 0 {
			r.Replaced = true
		}
		return r
	}
	if o.replaceMessageID > 0 {
		unlock := s.relay.LockMessageEdit(o.replaceMessageID)
		defer unlock()
	}
	media, format := "text", "plain"
	if len(o.files) == 1 {
		media = o.files[0].Kind
	}
	if o.format != "plain" {
		format = "html"
	}
	for _, a := range o.asks {
		a.ConversationID, a.ThreadID, a.Question, a.Format, a.Media = conv, o.route.Thread, body, format, media
		if err := s.st.PutAgentAsk(ctx, a, s.now()); err != nil {
			_ = s.st.FinishDelivery(ctx, o.key, store.DeliveryFailed, "", s.now())
			return fail(reasonNotSent)
		}
	}
	unlock, err := s.relay.LockThreadPost(ctx, o.route.Thread)
	var ids []string
	var fallback string
	if err != nil {
		err = &tg.DeliveryError{Kind: tg.ErrNotSent, Method: "send", Err: err}
	} else {
		defer unlock()
		ids, fallback, err = s.deliver(ctx, o, body, files)
	}
	// The client can disconnect while Telegram's outcome still needs saving.
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err == nil {
		if o.replaceMessageID > 0 {
			keep := make([]string, len(o.asks))
			for i, a := range o.asks {
				keep[i] = a.ID
			}
			_ = s.st.SupersedeAgentAsks(save, o.replaceMessageID, keep)
			_ = s.st.RetireCarouselByMessageID(save, o.replaceMessageID, s.now())
		}
		for _, a := range o.asks {
			if mid, _ := strconv.ParseInt(ids[0], 10, 64); mid > 0 {
				_ = s.st.BindAgentAsk(save, a.ID, mid, s.now())
			}
		}
	}
	r := telegramReceipt(err)
	r.Conversation = conv
	if ferr := s.st.FinishDelivery(save, o.key, statusOf(err), strings.Join(ids, ","), s.now()); ferr != nil {
		s.log.Error("httpapi: delivery outcome not recorded", "err", ferr)
	}
	if err != nil {
		return r
	}
	r.MessageID = ids[0]
	r.Replaced = o.replaceMessageID > 0
	switch {
	case fallback == tg.FallbackParseEntities:
		r.FormatFallbackReason = "telegram_html_parse_rejected_400"
	case fallback == "":
		r.FormatFallbackReason = o.fallback
	default:
		r.FormatFallbackReason = fallback
	}
	if r.FormatFallbackReason != "" {
		r.DeliveredFormat = "plain"
	}
	if o.notice || o.mirror {
		s.relay.OutboundPosted(o.route.Thread, conv)
	} else {
		s.relay.TurnSent(conv, o.replyTo)
	}
	s.logSent(save, conv, ids[0], visible, o.files, o.replaceMessageID > 0)
	return r
}

func (s *Server) deliver(ctx context.Context, o outbound, body string, files []media.Outbound) ([]string, string, error) {
	for attempt := 0; ; attempt++ {
		ids, fallback, err := s.telegram(ctx, o, body, files)
		if err == nil || attempt == 2 || ctx.Err() != nil {
			return ids, fallback, err
		}
		delay, ok := s.retryDelay(err, attempt)
		if !ok {
			return nil, "", err
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, "", err
		case <-timer.C:
		}
	}
}

// retryDelay reports whether err proves Telegram did not accept the request
// and how long to wait before retrying inside the same ledger reservation.
func (s *Server) retryDelay(err error, attempt int) (time.Duration, bool) {
	backoff := time.Duration(attempt+1) * s.sendRetryBackoff
	var rl *tg.RateLimitError
	if errors.As(err, &rl) {
		if rl.RetryAfter > maxRateLimitWait {
			return 0, false
		}
		return max(rl.RetryAfter, backoff), true
	}
	var de *tg.DeliveryError
	if errors.As(err, &de) && de.Kind == tg.ErrNotSent && (de.Transport || de.Code >= 500) {
		return backoff, true
	}
	return 0, false
}

func attachmentRefusal(fs []file, spoiler bool) string {
	if len(fs) < 2 && !spoiler {
		return ""
	}
	if len(fs) > 10 {
		return "album_needs_2_to_10_files"
	}
	docs, visual := false, false
	for _, f := range fs {
		if spoiler && f.Kind != "" && f.Kind != tg.KindPhoto && f.Kind != tg.KindVideo {
			return "spoiler_requires_photo_or_video"
		}
		switch f.Kind {
		case "":
			// An extensionless path whose kind PrepareOutbound still
			// has to sniff; send re-checks once every kind is resolved.
		case tg.KindDocument:
			docs = true
		case tg.KindPhoto, tg.KindVideo:
			visual = true
		default:
			return "album_kind_not_groupable"
		}
	}
	if docs && visual {
		return "album_mixes_documents"
	}
	return ""
}

// telegram makes one delivery attempt and returns the message ids sent
// and the plain-text fallback's reason, if it was taken.
func (s *Server) telegram(ctx context.Context, o outbound, body string, files []media.Outbound) ([]string, string, error) {
	chat, thread := s.cfg.Bot.ChatID, o.route.Thread
	parse := tg.ParseModeNone
	if o.format != "plain" {
		parse = tg.ParseModeHTML
	}
	if o.replaceMessageID > 0 {
		var (
			e   *tg.Edited
			err error
		)
		if len(files) == 0 {
			e, err = s.bot.EditMessageText(ctx, tg.EditMessageTextParams{
				ChatID:             chat,
				MessageID:          o.replaceMessageID,
				Text:               body,
				ParseMode:          parse,
				LinkPreviewOptions: &tg.LinkPreviewOptions{IsDisabled: true},
				PlainFallback:      true,
				ReplyMarkup:        o.keyboard,
			})
		} else {
			im := tg.InputMedia{Type: files[0].Kind, File: files[0].File}
			if strings.TrimSpace(body) != "" {
				im.Caption, im.ParseMode = body, parse
			}
			e, err = s.bot.EditMessageMedia(ctx, tg.EditMessageMediaParams{
				ChatID:        chat,
				MessageID:     o.replaceMessageID,
				Media:         im,
				PlainFallback: true,
				ReplyMarkup:   o.keyboard,
			})
		}
		if err != nil {
			return nil, "", err
		}
		fallback := ""
		if e != nil && e.Message != nil {
			fallback = e.Message.FormatFallback
		}
		return []string{strconv.FormatInt(o.replaceMessageID, 10)}, fallback, nil
	}
	var reply *tg.ReplyParameters
	if o.replyTo > 0 {
		reply = &tg.ReplyParameters{MessageID: o.replyTo, AllowSendingWithoutReply: true}
	}
	var sent []tg.Message
	switch len(files) {
	case 0:
		m, err := s.bot.SendMessage(ctx, tg.SendMessageParams{ChatID: chat, MessageThreadID: thread, Text: body,
			ParseMode: parse, LinkPreviewOptions: &tg.LinkPreviewOptions{IsDisabled: true},
			DisableNotification: o.silent, ReplyParameters: reply, PlainFallback: true, ReplyMarkup: o.keyboard,
			MessageEffectID: o.effect})
		if err != nil {
			return nil, "", err
		}
		if m != nil {
			sent = []tg.Message{*m}
		}
	case 1:
		p := tg.SendMediaParams{ChatID: chat, MessageThreadID: thread, File: files[0].File,
			DisableNotification: o.silent, HasSpoiler: o.spoiler, ReplyParameters: reply, PlainFallback: true, ReplyMarkup: o.keyboard}
		if strings.TrimSpace(body) != "" {
			p.Caption, p.ParseMode = body, parse
		}
		send := map[string]func(context.Context, tg.SendMediaParams) (*tg.Message, error){
			tg.KindPhoto: s.bot.SendPhoto, tg.KindVideo: s.bot.SendVideo, tg.KindDocument: s.bot.SendDocument,
			tg.KindVoice: s.bot.SendVoice, tg.KindVideoNote: s.bot.SendVideoNote,
		}[files[0].Kind]
		m, err := send(ctx, p)
		if err != nil {
			return nil, "", err
		}
		if m != nil {
			sent = []tg.Message{*m}
		}
	default:
		group := make([]tg.InputMedia, len(files))
		for i, f := range files {
			group[i] = tg.InputMedia{Type: f.Kind, File: f.File, HasSpoiler: o.spoiler}
		}
		if strings.TrimSpace(body) != "" {
			group[0].Caption, group[0].ParseMode = body, parse
		}
		ms, err := s.bot.SendMediaGroup(ctx, tg.SendMediaGroupParams{ChatID: chat, MessageThreadID: thread,
			Media: group, DisableNotification: o.silent, ReplyParameters: reply})
		if err != nil {
			return nil, "", err
		}
		sent = ms
	}
	want := max(1, len(files))
	if len(sent) != want {
		return nil, "", &tg.DeliveryError{Kind: tg.ErrUnconfirmed, Method: "send", Err: errors.New("incomplete message receipt in the answer")}
	}
	ids := make([]string, len(sent))
	for i, m := range sent {
		if m.MessageID <= 0 {
			return nil, "", &tg.DeliveryError{Kind: tg.ErrUnconfirmed, Method: "send", Err: errors.New("non-positive message_id in the answer")}
		}
		ids[i] = strconv.FormatInt(m.MessageID, 10)
	}
	return ids, sent[0].FormatFallback, nil
}

func statusOf(err error) store.DeliveryStatus { return relay.Outcome(err) }

// telegramReceipt is the answer for a Telegram call's error (nil: sent).
func telegramReceipt(err error) receipt {
	var api *tg.APIError
	var rl *tg.RateLimitError
	var ve *tg.ValidationError
	var oe *media.OutboundError
	switch {
	case err == nil:
		return receipt{Delivered: true}
	case errors.As(err, &oe):
		return receipt{Reason: oe.Reason, FailureKind: permanent}
	case errors.As(err, &rl):
		return receipt{Reason: "telegram_rejected_not_sent_429", FailureKind: transient, retryAfter: rl.RetryAfter}
	case errors.As(err, &api):
		return receipt{Reason: "telegram_rejected_not_sent_" + strconv.Itoa(api.Code), FailureKind: permanent}
	case errors.As(err, &ve):
		return receipt{Reason: "telegram_request_refused", FailureKind: permanent}
	case tg.IsNotSent(err), errors.Is(err, yard.ErrUnavailable):
		return receipt{Reason: reasonNotSent, FailureKind: transient}
	}
	return receipt{Reason: reasonAmbiguous, FailureKind: permanent}
}

// ledgerReceipt is the answer for a key already in the ledger.
func ledgerReceipt(d store.Delivery, err error) receipt {
	switch {
	case err != nil:
		return telegramReceipt(err)
	case d.Status == store.DeliverySent:
		id, _, _ := strings.Cut(d.Receipt, ",")
		return receipt{Delivered: true, MessageID: id}
	case d.Status == store.DeliveryFailed:
		return receipt{Reason: reasonNotSent, FailureKind: transient}
	}
	return receipt{Reason: reasonAmbiguous, FailureKind: permanent}
}

// logSent adds a confirmed send to the message log /v1/read serves: its
// visible text, after its files' names.
func (s *Server) logSent(ctx context.Context, conv, id, visible string, fs []file, replaced bool) {
	if len(fs) > 0 {
		names := make([]string, len(fs))
		for i, f := range fs {
			names[i] = filepath.Base(f.Path)
		}
		visible = strings.TrimRight("["+strings.Join(names, ", ")+"]\n"+visible, "\n")
	}
	msg := store.Message{ConversationID: conv, Direction: store.DirectionOut, MessageID: id,
		Sender: s.cfg.Bot.AccountID, Text: visible, At: s.now()}
	var err error
	if replaced {
		err = s.st.ReplaceMessage(ctx, msg)
	} else {
		_, err = s.st.LogMessage(ctx, msg)
	}
	if err != nil {
		s.log.Warn("httpapi: sent message not logged", "msg", id, "err", err)
	}
}

// ---- pins -----------------------------------------------------------------

// pinKey is the store and ledger key of a pin slot: the bare slot at the
// chat root (as before topics), slot@t<thread> in a forum topic.
func pinKey(slot string, thread int64) string {
	if thread <= 0 {
		return slot
	}
	return slot + "@t" + strconv.FormatInt(thread, 10)
}

func (s *Server) slotLock(slot string) *sync.Mutex {
	s.pinMu.Lock()
	defer s.pinMu.Unlock()
	m := s.pins[slot]
	if m == nil {
		m = &sync.Mutex{}
		s.pins[slot] = m
	}
	return m
}

func isNotFound(err error, what string) bool {
	var api *tg.APIError
	return errors.As(err, &api) && api.Code == 400 && strings.Contains(strings.ToLower(api.Description), what)
}

// pin shows text in the slot's one pinned message: with none live, a new
// generation sends it silently once (ledger pin:<slot>:g<n>:message) and
// pins it (pin:<slot>:g<n>:pin, retried until it lands); the same text
// changes nothing; other text edits it in place. A message the user
// deleted ends its generation and the next one starts in the same call.
// thread picks the forum topic the slot lives in (0: the chat root).
func (s *Server) pin(ctx context.Context, slot string, thread int64, text, format string) receipt {
	body, visible, reason := tg.Render(text, format)
	if reason != "" {
		return receipt{Reason: reason, FailureKind: permanent}
	}
	if strings.TrimSpace(visible) == "" || tg.UTF16Len(visible) > tg.MaxTextUnits {
		return receipt{Reason: reasonTooLong, FailureKind: permanent}
	}
	parse := tg.ParseModeNone
	if format != "plain" {
		parse = tg.ParseModeHTML
	}
	hash := fingerprint([]string{text, format})
	slot = pinKey(slot, thread)
	l := s.slotLock(slot)
	l.Lock()
	defer l.Unlock()
	changed := false
	chat := s.cfg.Bot.ChatID
	for range 2 {
		p, _, err := s.st.Pin(ctx, slot)
		if err != nil {
			return telegramReceipt(err)
		}
		p.Generation = max(p.Generation, 1)
		prefix := "pin:" + slot + ":g" + strconv.FormatInt(p.Generation, 10)
		if p.MessageID == 0 {
			key := prefix + ":message"
			d, reserved, err := s.st.ReserveDelivery(ctx, key, "pin-message", s.now())
			if err != nil {
				return telegramReceipt(err)
			}
			if reserved {
				m, err := s.bot.SendMessage(ctx, tg.SendMessageParams{ChatID: chat, MessageThreadID: thread, Text: body, ParseMode: parse,
					DisableNotification: true, LinkPreviewOptions: &tg.LinkPreviewOptions{IsDisabled: true}, PlainFallback: true})
				id := ""
				if err == nil {
					id = strconv.FormatInt(m.MessageID, 10)
				}
				_ = s.st.FinishDelivery(ctx, key, statusOf(err), id, s.now())
				if err != nil {
					if statusOf(err) == store.DeliveryFailed {
						p.Generation++ // definitely not sent: the next call starts afresh
						_ = s.st.PutPin(ctx, p, s.now())
					}
					return telegramReceipt(err)
				}
				d = store.Delivery{Status: store.DeliverySent, Receipt: id}
				changed = true
			}
			id, perr := strconv.ParseInt(d.Receipt, 10, 64)
			if d.Status != store.DeliverySent || perr != nil {
				return ledgerReceipt(d, nil)
			}
			p.MessageID, p.Revision, p.ContentHash = id, 0, ""
			if reserved {
				p.ContentHash = hash
			}
			if err := s.st.PutPin(ctx, p, s.now()); err != nil {
				return telegramReceipt(err)
			}
		}
		mid := strconv.FormatInt(p.MessageID, 10)
		pinned, err := s.pinOnce(ctx, prefix+":pin", p.MessageID)
		changed = changed || pinned
		if isNotFound(err, "not found") {
			p = store.Pin{Slot: slot, Generation: p.Generation + 1}
			_ = s.st.PutPin(ctx, p, s.now())
			changed = true
			continue
		}
		if err != nil {
			r := telegramReceipt(err)
			r.MessageID = mid
			return r
		}
		if p.ContentHash == hash {
			return receipt{Delivered: true, MessageID: mid, Changed: &changed}
		}
		p.Revision++
		p.ContentHash = "" // unknown until the edit lands
		if err := s.st.PutPin(ctx, p, s.now()); err != nil {
			return telegramReceipt(err)
		}
		_, err = s.bot.EditMessageText(ctx, tg.EditMessageTextParams{ChatID: chat, MessageID: p.MessageID, Text: body,
			ParseMode: parse, LinkPreviewOptions: &tg.LinkPreviewOptions{IsDisabled: true}, PlainFallback: true})
		if isNotFound(err, "not found") {
			_ = s.st.PutPin(ctx, store.Pin{Slot: slot, Generation: p.Generation + 1}, s.now())
			changed = true
			continue
		}
		if err != nil {
			r := telegramReceipt(err)
			r.MessageID = mid
			return r
		}
		p.ContentHash = hash
		if err := s.st.PutPin(ctx, p, s.now()); err != nil {
			return telegramReceipt(err)
		}
		changed = true
		return receipt{Delivered: true, MessageID: mid, Changed: &changed}
	}
	return receipt{Reason: "telegram_message_to_pin_not_found", FailureKind: permanent}
}

// pinOnce pins a generation's message unless its ledger row says it is
// pinned; true when Telegram was called.
func (s *Server) pinOnce(ctx context.Context, key string, mid int64) (bool, error) {
	d, ok, err := s.st.Delivery(ctx, key)
	if err != nil {
		return false, err
	}
	if ok && d.Status == store.DeliverySent {
		return false, nil
	}
	if !ok {
		if _, _, err := s.st.ReserveDelivery(ctx, key, "pin", s.now()); err != nil {
			return false, err
		}
	}
	err = s.bot.PinChatMessage(ctx, s.cfg.Bot.ChatID, mid, true)
	_ = s.st.FinishDelivery(ctx, key, statusOf(err), "", s.now())
	return true, err
}

// unpin unpins the slot's live message; the next pin is a new generation.
func (s *Server) unpin(ctx context.Context, slot string, thread int64) receipt {
	slot = pinKey(slot, thread)
	l := s.slotLock(slot)
	l.Lock()
	defer l.Unlock()
	p, ok, err := s.st.Pin(ctx, slot)
	if err != nil {
		return telegramReceipt(err)
	}
	if !ok || p.MessageID == 0 {
		return receipt{Delivered: true}
	}
	err = s.bot.UnpinChatMessage(ctx, s.cfg.Bot.ChatID, p.MessageID)
	mid := strconv.FormatInt(p.MessageID, 10)
	if err != nil && !isNotFound(err, "not found") {
		r := telegramReceipt(err)
		r.MessageID = mid
		return r
	}
	if err := s.st.PutPin(ctx, store.Pin{Slot: slot, Generation: max(p.Generation, 1) + 1}, s.now()); err != nil {
		return telegramReceipt(err)
	}
	return receipt{Delivered: true, MessageID: mid}
}

// PinTopic is the status pin's hand on the ledger-backed pin: text in
// slot's pinned message of a forum topic (0: the chat root), plain.
func (s *Server) PinTopic(ctx context.Context, slot string, thread int64, text string) error {
	r := s.pin(ctx, slot, thread, text, "plain")
	if !r.Delivered {
		return errors.New("httpapi: status pin not delivered: " + r.Reason)
	}
	return nil
}

// SweepStatusPins unpins and forgets the legacy per-topic status pins
// (slot "<slot>@t<thread>"), best effort on the old message itself.
func (s *Server) SweepStatusPins(ctx context.Context, slot string) error {
	pins, err := s.st.PinsWithPrefix(ctx, slot+"@t")
	if err != nil {
		return err
	}
	for _, p := range pins {
		th, err := strconv.ParseInt(strings.TrimPrefix(p.Slot, slot+"@t"), 10, 64)
		if err != nil || th <= 0 {
			continue
		}
		r := s.unpin(ctx, slot, th)
		if !r.Delivered {
			return errors.New("httpapi: legacy status pin not unpinned: " + r.Reason)
		}
		if mid, err := strconv.ParseInt(r.MessageID, 10, 64); err == nil {
			_ = s.bot.DeleteMessage(ctx, s.cfg.Bot.ChatID, mid)
		}
		if err := s.st.DeletePin(ctx, p.Slot); err != nil {
			return err
		}
		s.pinMu.Lock()
		delete(s.pins, p.Slot)
		s.pinMu.Unlock()
	}
	return nil
}
