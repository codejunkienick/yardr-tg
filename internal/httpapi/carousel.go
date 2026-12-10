package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"yardr-tg/internal/media"
	"yardr-tg/internal/relay"
	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
)

const (
	carouselMinPages   = 2
	carouselMaxPages   = 20
	carouselMaxActions = 4
)

type carouselReceipt struct {
	Delivered    bool   `json:"delivered"`
	MessageID    string `json:"message_id,omitempty"`
	CarouselID   string `json:"carousel_id,omitempty"`
	Pages        int    `json:"pages,omitempty"`
	Conversation string `json:"conversation,omitempty"`
	Reason       string `json:"reason,omitempty"`
	FailureKind  string `json:"failure_kind,omitempty"`
}

func (s *Server) apiCarousel(ctx context.Context, req request, keyHeader string) (any, error) {
	if err := req.only("carousel", "topic", "conversation", "pages", "pick_label", "actions", "format", "silent", "key"); err != nil {
		return nil, err
	}
	key, err := req.str("key")
	if err != nil {
		return nil, err
	}
	if key == "" {
		key = keyHeader
	}
	if key == "" {
		key = randomHex(16)
	}
	if strings.TrimSpace(key) == "" || len(key) > maxKey {
		return nil, refuse("key must be non-blank and at most %d bytes", maxKey)
	}
	if err := reservedKey(key); err != nil {
		return nil, err
	}
	silent, err := req.flag("silent")
	if err != nil {
		return nil, err
	}
	pickLabel, err := req.str("pick_label")
	if err != nil {
		return nil, err
	}
	if pickLabel != "" && (strings.TrimSpace(pickLabel) == "" || breaksLine(pickLabel) || utf8.RuneCountInString(pickLabel) > 64) {
		return nil, refuse("pick_label must be single-line non-blank text of at most 64 characters")
	}
	actions, err := parseCarouselActions(req["actions"])
	if err != nil {
		return nil, err
	}
	rawPages, isMedia, err := parseCarouselPages(req["pages"])
	if err != nil {
		return nil, err
	}
	fmtName, err := req.str("format")
	if err != nil {
		return nil, err
	}
	pages, storedFmt, visible0, err := renderCarouselPages(rawPages, isMedia, fmtName)
	if err != nil {
		return nil, err
	}
	var prepared []media.Outbound
	if isMedia {
		prepared = make([]media.Outbound, len(pages))
		for i, p := range pages {
			ob, err := media.PrepareOutbound(s.cfg, p.Kind, p.Attachment)
			var oe *media.OutboundError
			if errors.As(err, &oe) {
				return nil, refuse("pages[%d]: %s", i, oe.Reason)
			} else if err != nil {
				return nil, refuse("pages[%d]: attachment_file_unreadable", i)
			}
			pages[i].Kind = ob.Kind
			prepared[i] = ob
		}
	}
	rt, err := s.route(ctx, req)
	if err != nil {
		return nil, err
	}
	fp := fingerprint(map[string]any{
		"route": "carousel", "conversation": rt.Conversation, "pages": rawPages,
		"pick_label": pickLabel, "actions": actions, "format": fmtName, "silent": silent,
	})
	// The post holds the thread's draft gate through OutboundPosted below.
	unlock, err := s.relay.LockThreadPost(ctx, rt.Thread)
	if err != nil {
		return carouselReceipt{Conversation: rt.Conversation, Reason: reasonNotSent, FailureKind: transient}, nil
	}
	defer unlock()
	d, reserved, err := s.st.ReserveDeliveryIn(ctx, key, fp, rt.Conversation, s.now())
	if errors.Is(err, store.ErrFingerprintMismatch) {
		return carouselReceipt{Conversation: rt.Conversation, Reason: "idempotency_key_conflict", FailureKind: permanent}, nil
	}
	if err != nil || !reserved {
		r := ledgerReceipt(d, err)
		out := carouselReceipt{
			Delivered: r.Delivered, MessageID: r.MessageID, Conversation: rt.Conversation,
			Reason: r.Reason, FailureKind: r.FailureKind,
		}
		if r.Delivered {
			if mid, perr := strconv.ParseInt(r.MessageID, 10, 64); perr == nil && mid > 0 {
				if saved, ok, serr := s.st.CarouselByMessageID(ctx, mid); serr == nil && ok {
					out.CarouselID = saved.ID
					out.Pages = len(saved.Pages)
				}
			}
		}
		return out, nil
	}

	c := store.Carousel{
		ID:             randomHex(8),
		ConversationID: rt.Conversation,
		ThreadID:       rt.Thread,
		CurrentPage:    0,
		Format:         storedFmt,
		Pages:          pages,
		PickLabel:      pickLabel,
		Actions:        actions,
	}
	kb := relay.CarouselKeyboard(c, 0)
	parse := tg.ParseModeNone
	if storedFmt == "html" {
		parse = tg.ParseModeHTML
	}
	var msg *tg.Message
	if isMedia {
		p := tg.SendMediaParams{
			ChatID: s.cfg.Bot.ChatID, MessageThreadID: rt.Thread, File: prepared[0].File,
			DisableNotification: silent, PlainFallback: true, ReplyMarkup: kb,
		}
		if strings.TrimSpace(pages[0].Text) != "" {
			p.Caption, p.ParseMode = pages[0].Text, parse
		}
		sendFn := map[string]func(context.Context, tg.SendMediaParams) (*tg.Message, error){
			tg.KindPhoto: s.bot.SendPhoto, tg.KindVideo: s.bot.SendVideo, tg.KindDocument: s.bot.SendDocument,
		}[pages[0].Kind]
		msg, err = sendFn(ctx, p)
	} else {
		msg, err = s.bot.SendMessage(ctx, tg.SendMessageParams{
			ChatID: s.cfg.Bot.ChatID, MessageThreadID: rt.Thread, Text: pages[0].Text, ParseMode: parse,
			LinkPreviewOptions: &tg.LinkPreviewOptions{IsDisabled: true}, DisableNotification: silent,
			PlainFallback: true, ReplyMarkup: kb,
		})
	}
	if err == nil && (msg == nil || msg.MessageID <= 0) {
		err = &tg.DeliveryError{Kind: tg.ErrUnconfirmed, Method: "carousel", Err: errors.New("result has no message_id")}
	}
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err != nil {
		if ferr := s.st.FinishDelivery(save, key, statusOf(err), "", s.now()); ferr != nil {
			return nil, ferr
		}
		r := telegramReceipt(err)
		return carouselReceipt{Conversation: rt.Conversation, Reason: r.Reason, FailureKind: r.FailureKind}, nil
	}
	if isMedia {
		c.Pages[0].FileID = relay.ExtractFileID(msg, c.Pages[0].Kind)
	}
	c.MessageID = msg.MessageID
	s.relay.OutboundPosted(rt.Thread, rt.Conversation)
	if err := s.st.AddCarousel(save, c, key, s.now()); err != nil {
		return nil, err
	}
	midStr := strconv.FormatInt(c.MessageID, 10)
	var loggedFiles []file
	if isMedia {
		loggedFiles = []file{{Path: pages[0].Attachment, Kind: pages[0].Kind}}
	}
	s.logSent(save, rt.Conversation, midStr, visible0, loggedFiles, false)
	return carouselReceipt{
		Delivered: true, MessageID: midStr, CarouselID: c.ID, Pages: len(c.Pages), Conversation: rt.Conversation,
	}, nil
}

func decodeArrayField(name string, v any) ([]any, error) {
	switch x := v.(type) {
	case nil:
		return nil, nil
	case []any:
		return x, nil
	case string:
		trimmed := strings.TrimSpace(x)
		if trimmed == "" {
			return nil, nil
		}
		var out []any
		if json.Unmarshal([]byte(trimmed), &out) != nil {
			return nil, refuse("%s must be a JSON array", name)
		}
		return out, nil
	default:
		return nil, refuse("%s must be a JSON array", name)
	}
}

func parseCarouselPages(v any) ([]store.CarouselPage, bool, error) {
	list, err := decodeArrayField("pages", v)
	if err != nil {
		return nil, false, err
	}
	if len(list) < carouselMinPages || len(list) > carouselMaxPages {
		return nil, false, refuse("pages must be a list of %d to %d items", carouselMinPages, carouselMaxPages)
	}
	pages := make([]store.CarouselPage, len(list))
	hasMedia, hasTextOnly := false, false
	for i, item := range list {
		where := fmt.Sprintf("pages[%d]", i)
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, false, refuse("%s must be an object", where)
		}
		r := request(obj)
		if err := r.only(where, "attachment", "kind", "text"); err != nil {
			return nil, false, err
		}
		att, err := r.str("attachment")
		if err != nil {
			return nil, false, err
		}
		kind, err := r.str("kind")
		if err != nil {
			return nil, false, err
		}
		text, err := r.str("text")
		if err != nil {
			return nil, false, err
		}
		if att != "" {
			hasMedia = true
			// An extensionless path keeps "": PrepareOutbound sniffs its
			// kind from magic bytes, resolving to photo, video or document.
			if kind == "" && filepath.Ext(att) != "" {
				kind = media.InferKind(att)
			}
			if kind != "" && kind != tg.KindPhoto && kind != tg.KindVideo && kind != tg.KindDocument {
				return nil, false, refuse("%s.kind must be photo, video or document", where)
			}
		} else {
			hasTextOnly = true
			if kind != "" {
				return nil, false, refuse("%s.kind requires attachment", where)
			}
		}
		pages[i] = store.CarouselPage{Attachment: att, Kind: kind, Text: text}
	}
	if hasMedia && hasTextOnly {
		return nil, false, refuse("pages must be either all media or all text")
	}
	return pages, hasMedia, nil
}

func parseCarouselActions(v any) ([]store.CarouselAction, error) {
	list, err := decodeArrayField("actions", v)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, nil
	}
	if len(list) > carouselMaxActions {
		return nil, refuse("actions allows at most %d buttons", carouselMaxActions)
	}
	out := make([]store.CarouselAction, len(list))
	for i, item := range list {
		where := fmt.Sprintf("actions[%d]", i)
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, refuse("%s must be an object", where)
		}
		r := request(obj)
		if err := r.only(where, "text", "value"); err != nil {
			return nil, err
		}
		text, err := r.str("text")
		if err != nil {
			return nil, err
		}
		val, err := r.str("value")
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(text) == "" || breaksLine(text) || utf8.RuneCountInString(text) > 64 {
			return nil, refuse("%s.text must be single-line non-blank text of at most 64 characters", where)
		}
		if strings.TrimSpace(val) == "" || breaksLine(val) || utf8.RuneCountInString(val) > 64 {
			return nil, refuse("%s.value must be single-line non-blank text of at most 64 characters", where)
		}
		out[i] = store.CarouselAction{Text: text, Value: val}
	}
	return out, nil
}

func renderCarouselPages(raw []store.CarouselPage, isMedia bool, fmtName string) ([]store.CarouselPage, string, string, error) {
	if fmtName != "" && fmtName != "auto" && fmtName != "plain" && fmtName != "html" && fmtName != "markdown" {
		return nil, "", "", refuse("format must be plain, html, markdown or auto")
	}
	pages := make([]store.CarouselPage, len(raw))
	copy(pages, raw)
	pageFmt := make([]string, len(pages))
	anyHTML := fmtName == "html" || fmtName == "markdown"

	for i, p := range pages {
		f := fmtName
		if f == "" || f == "auto" {
			f = "plain"
			if strings.ContainsAny(p.Text, "<&") {
				if tg.ValidateHTML(p.Text) == nil || allowedTagRE.MatchString(p.Text) {
					f = "html"
				}
			}
		}
		pageFmt[i] = f
		if f == "html" || f == "markdown" {
			anyHTML = true
		}
	}

	storedFmt := "plain"
	if anyHTML {
		storedFmt = "html"
	}
	visible0 := ""
	for i, p := range pages {
		body, visible := p.Text, p.Text
		if p.Text != "" {
			var reason string
			body, visible, reason = tg.Render(p.Text, pageFmt[i])
			if reason != "" {
				return nil, "", "", refuse("pages[%d].text: %s", i, reason)
			}
			if storedFmt == "html" && pageFmt[i] == "plain" {
				body = tg.EscapeHTML(p.Text)
			}
		}
		if isMedia {
			if tg.UTF16Len(visible) > tg.MaxCaptionUnits {
				return nil, "", "", refuse("pages[%d].text exceeds %d UTF-16 units", i, tg.MaxCaptionUnits)
			}
		} else {
			if strings.TrimSpace(visible) == "" || tg.UTF16Len(visible) > tg.MaxTextUnits {
				return nil, "", "", refuse("pages[%d].text must be non-blank and at most %d UTF-16 units", i, tg.MaxTextUnits)
			}
		}
		pages[i].Text = body
		if i == 0 {
			visible0 = visible
		}
	}
	return pages, storedFmt, visible0, nil
}
