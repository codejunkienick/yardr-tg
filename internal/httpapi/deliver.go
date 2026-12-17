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

// ledgerDelivery configures one ledger-backed send through deliverThroughLedger.
type ledgerDelivery struct {
	key                string
	fp                 string
	route              relay.Route
	method             string
	lockBeforeReserve  bool // acquire LockThreadPost before ReserveDeliveryIn so overlapping retries wait and replay
	skipOutboundPosted bool // suppress default OutboundPosted (when afterSend calls TurnSent)
	prepare            func(ctx context.Context) (cleanup func(), reason string)
	send               func(ctx context.Context) (receiptID string, err error)
	beforeCommit       func(save context.Context, receiptID string)
	commit             func(save context.Context, receiptID string) error
	afterSend          func(save context.Context, receiptID string)
}

// deliverThroughLedger runs the shared ledger-backed send lifecycle:
// ReserveDeliveryIn -> optional prepare -> LockThreadPost -> send ->
// WithoutCancel(5s) finalization -> OutboundPosted -> beforeCommit ->
// commit / afterSend. A store finalization failure after send returns an
// explicit reconciliation receipt retaining any known message id while
// keeping the ledger row pending so automatic retries never resend.
// When lockBeforeReserve is set, LockThreadPost is acquired before
// ReserveDeliveryIn and held through finalization.
func (s *Server) deliverThroughLedger(ctx context.Context, ld ledgerDelivery) (receipt, bool) {
	conv := ld.route.Conversation
	if ld.lockBeforeReserve {
		// Hold the thread's draft gate before reserving so overlapping retries wait and replay.
		unlock, err := s.relay.LockThreadPost(ctx, ld.route.Thread)
		if err != nil {
			return receipt{Conversation: conv, Reason: reasonNotSent, FailureKind: transient}, false
		}
		defer unlock()
	}
	d, reserved, err := s.st.ReserveDeliveryIn(ctx, ld.key, ld.fp, conv, s.now())
	if errors.Is(err, store.ErrFingerprintMismatch) {
		return receipt{Conversation: conv, Reason: "idempotency_key_conflict", FailureKind: permanent}, true
	}
	if err != nil {
		s.log.Warn("httpapi: delivery reservation failed", "method", ld.method, "err", err)
		return receipt{Conversation: conv, Reason: reasonNotSent, FailureKind: transient}, false
	}
	if !reserved {
		r := ledgerReceipt(d, nil)
		r.Conversation = conv
		return r, true
	}
	if ld.prepare != nil {
		cleanup, reason := ld.prepare(ctx)
		if cleanup != nil {
			defer cleanup()
		}
		if reason != "" {
			save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_ = s.st.FinishDelivery(save, ld.key, store.DeliveryFailed, "", s.now())
			return receipt{Conversation: conv, Reason: reason, FailureKind: permanent}, false
		}
	}
	var receiptID string
	if ld.lockBeforeReserve {
		receiptID, err = ld.send(ctx)
	} else {
		// The post holds the thread's draft gate through OutboundPosted / afterSend below.
		var unlock func()
		unlock, err = s.relay.LockThreadPost(ctx, ld.route.Thread)
		if err != nil {
			err = &tg.DeliveryError{Kind: tg.ErrNotSent, Method: ld.method, Err: err}
		} else {
			defer unlock()
			receiptID, err = ld.send(ctx)
		}
	}
	// The client can disconnect while Telegram's outcome still needs saving.
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err != nil {
		if ferr := s.st.FinishDelivery(save, ld.key, statusOf(err), "", s.now()); ferr != nil {
			s.log.Error("httpapi: delivery outcome not recorded", "method", ld.method, "err", ferr)
			return receipt{Conversation: conv, Reason: reasonAmbiguous, FailureKind: permanent}, false
		}
		r := telegramReceipt(err)
		r.Conversation = conv
		return r, false
	}
	firstID, _, _ := strings.Cut(receiptID, ",")
	if !ld.skipOutboundPosted {
		s.relay.OutboundPosted(ld.route.Thread, conv)
	}
	// Writes a replay must already observe land before the receipt does.
	if ld.beforeCommit != nil {
		ld.beforeCommit(save, receiptID)
	}
	var cerr error
	if ld.commit != nil {
		cerr = ld.commit(save, receiptID)
	} else {
		cerr = s.st.FinishDelivery(save, ld.key, store.DeliverySent, receiptID, s.now())
	}
	if cerr != nil {
		s.log.Error("httpapi: delivery outcome not recorded", "method", ld.method, "msg", firstID, "err", cerr)
		return receipt{MessageID: firstID, Conversation: conv, Reason: reasonAmbiguous, FailureKind: permanent}, false
	}
	if ld.afterSend != nil {
		ld.afterSend(save, receiptID)
	}
	return receipt{Delivered: true, MessageID: firstID, Conversation: conv}, false
}

// replaceThroughLedger is deliverThroughLedger for ld's edit of the existing
// message mid, which takes over the message's controls. The message's edit
// lock is held from before the edit until its outcome is stored. An edit
// Telegram confirmed and the store did not is answered as ambiguous: its key
// stays pending, so a retry never edits again and old taps stay fenced off.
func (s *Server) replaceThroughLedger(ctx context.Context, ld ledgerDelivery, mid int64, asks []store.AgentAsk) (receipt, bool) {
	send := ld.send
	ld.send = func(ctx context.Context) (string, error) {
		id, err := send(ctx)
		if err == nil || tg.IsUnconfirmed(err) {
			s.relay.NoteMessageReplacement(mid)
		}
		return id, err
	}
	ld.prepare = func(ctx context.Context) (func(), string) {
		unlock := s.relay.LockMessageEdit(mid)
		if err := s.st.BeginReplacement(ctx, ld.key, mid, asks, s.now()); err != nil {
			s.log.Warn("httpapi: replacement not recorded", "msg", mid, "err", err)
			return unlock, reasonNotSent
		}
		return unlock, ""
	}
	ld.commit = func(save context.Context, _ string) error {
		return s.st.FinishReplacement(save, ld.key, mid, asks, s.now())
	}
	r, replayed := s.deliverThroughLedger(ctx, ld)
	r.Replaced = r.Delivered
	return r, replayed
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
	var fallback string
	mediaKind, fmtName := "text", "plain"
	if len(o.files) == 1 {
		mediaKind = o.files[0].Kind
	}
	if o.format != "plain" {
		fmtName = "html"
	}
	for i := range o.asks {
		a := &o.asks[i]
		a.ConversationID, a.ThreadID, a.Question, a.Format, a.Media = conv, o.route.Thread, body, fmtName, mediaKind
	}
	ld := ledgerDelivery{
		key:                o.key,
		fp:                 fp,
		route:              o.route,
		method:             "send",
		skipOutboundPosted: !o.notice && !o.mirror,
		send: func(ctx context.Context) (string, error) {
			var ids []string
			var err error
			ids, fallback, err = s.deliver(ctx, o, body, files)
			if err != nil {
				return "", err
			}
			return strings.Join(ids, ","), nil
		},
		afterSend: func(save context.Context, receiptID string) {
			firstID, _, _ := strings.Cut(receiptID, ",")
			if !o.notice && !o.mirror {
				s.relay.TurnSent(conv, o.replyTo)
			}
			s.logSent(save, conv, firstID, visible, o.files, o.replaceMessageID > 0)
		},
	}
	var r receipt
	var replayed bool
	if o.replaceMessageID > 0 {
		r, replayed = s.replaceThroughLedger(ctx, ld, o.replaceMessageID, o.asks)
	} else {
		ld.prepare = func(ctx context.Context) (func(), string) {
			for _, a := range o.asks {
				if err := s.st.PutAgentAsk(ctx, a, s.now()); err != nil {
					return nil, reasonNotSent
				}
			}
			return nil, ""
		}
		// An ask this leaves unbound is bound by its first tap.
		ld.beforeCommit = func(save context.Context, receiptID string) {
			firstID, _, _ := strings.Cut(receiptID, ",")
			for _, a := range o.asks {
				if mid, _ := strconv.ParseInt(firstID, 10, 64); mid > 0 {
					_ = s.st.BindAgentAsk(save, a.ID, mid, s.now())
				}
			}
		}
		r, replayed = s.deliverThroughLedger(ctx, ld)
	}
	if !r.Delivered {
		return r
	}
	if !replayed {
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
	}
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
