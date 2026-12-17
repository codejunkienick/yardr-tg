package httpapi

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
)

var pinSlotRE = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)

// pinThread is the forum thread a pin call names: an explicit
// message_thread_id, else the thread topic/conversation resolves to.
// Conflicting selectors are refused; none means General.
func (s *Server) pinThread(ctx context.Context, req request) (int64, error) {
	thread, err := req.positive("message_thread_id")
	if err != nil {
		return 0, err
	}
	topic, err := req.str("topic")
	if err != nil {
		return 0, err
	}
	conv, err := req.str("conversation")
	if err != nil {
		return 0, err
	}
	if topic == "" && conv == "" {
		return thread, nil
	}
	rt, err := s.route(ctx, req)
	if err != nil {
		return 0, err
	}
	if conv != "" && rt.Conversation != conv {
		return 0, refuse("topic and conversation do not match")
	}
	if thread > 0 && rt.Thread != thread {
		return 0, refuse("message_thread_id does not match topic or conversation")
	}
	return rt.Thread, nil
}

// apiPin is /v1/pin: keep slot pinned with text, or unpin it; the optional
// message_thread_id, topic or conversation gives the slot of a forum topic.
func (s *Server) apiPin(ctx context.Context, req request, _ string) (any, error) {
	slot, _ := req.str("slot")
	if !pinSlotRE.MatchString(slot) {
		return nil, refuse("slot must be 1-32 lowercase letters, digits, _ or -")
	}
	thread, err := s.pinThread(ctx, req)
	if err != nil {
		return nil, err
	}
	unpin, err := req.flag("unpin")
	if err != nil {
		return nil, err
	}
	if unpin {
		return s.unpin(ctx, slot, thread), nil
	}
	text, err := req.str("text")
	if err != nil || strings.TrimSpace(text) == "" {
		return nil, refuse("text is required to pin")
	}
	f, _, err := format(req, text)
	if err != nil {
		return nil, err
	}
	return s.pin(ctx, slot, thread, text, f), nil
}

// apiUnpin is /v1/unpin, the pin call's unpin as a route of its own.
func (s *Server) apiUnpin(ctx context.Context, req request, _ string) (any, error) {
	slot, _ := req.str("slot")
	if !pinSlotRE.MatchString(slot) {
		return nil, refuse("slot must be 1-32 lowercase letters, digits, _ or -")
	}
	thread, err := s.pinThread(ctx, req)
	if err != nil {
		return nil, err
	}
	return s.unpin(ctx, slot, thread), nil
}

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
				save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				_ = s.st.FinishDelivery(save, key, statusOf(err), id, s.now())
				if err != nil {
					if statusOf(err) == store.DeliveryFailed {
						p.Generation++ // definitely not sent: the next call starts afresh
						_ = s.st.PutPin(save, p, s.now())
					}
					cancel()
					return telegramReceipt(err)
				}
				cancel()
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
			save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			err = s.st.PutPin(save, p, s.now())
			cancel()
			if err != nil {
				return telegramReceipt(err)
			}
		}
		mid := strconv.FormatInt(p.MessageID, 10)
		pinned, err := s.pinOnce(ctx, prefix+":pin", p.MessageID)
		changed = changed || pinned
		if isNotFound(err, "not found") {
			p = store.Pin{Slot: slot, Generation: p.Generation + 1}
			save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			_ = s.st.PutPin(save, p, s.now())
			cancel()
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
		save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		if isNotFound(err, "not found") {
			_ = s.st.PutPin(save, store.Pin{Slot: slot, Generation: p.Generation + 1}, s.now())
			cancel()
			changed = true
			continue
		}
		if err != nil {
			cancel()
			r := telegramReceipt(err)
			r.MessageID = mid
			return r
		}
		p.ContentHash = hash
		err = s.st.PutPin(save, p, s.now())
		cancel()
		if err != nil {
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
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = s.st.FinishDelivery(save, key, statusOf(err), "", s.now())
	return true, err
}

// unpin unpins the slot's live message, or advances an unresolved generation
// after explicit operator reconciliation; the next pin is a new generation.
func (s *Server) unpin(ctx context.Context, slot string, thread int64) receipt {
	slot = pinKey(slot, thread)
	l := s.slotLock(slot)
	l.Lock()
	defer l.Unlock()
	p, ok, err := s.st.Pin(ctx, slot)
	if err != nil {
		return telegramReceipt(err)
	}
	gen := max(p.Generation, 1)
	mid := p.MessageID
	if !ok || mid == 0 {
		key := "pin:" + slot + ":g" + strconv.FormatInt(gen, 10) + ":message"
		d, dok, err := s.st.Delivery(ctx, key)
		if err != nil {
			return telegramReceipt(err)
		}
		if !dok || d.Status == store.DeliveryFailed {
			return receipt{Delivered: true}
		}
		if d.Status == store.DeliverySent {
			if parsed, perr := strconv.ParseInt(d.Receipt, 10, 64); perr == nil && parsed > 0 {
				mid = parsed
			}
		}
	}
	midStr := ""
	if mid > 0 {
		midStr = strconv.FormatInt(mid, 10)
		err = s.bot.UnpinChatMessage(ctx, s.cfg.Bot.ChatID, mid)
		if err != nil && !isNotFound(err, "not found") {
			r := telegramReceipt(err)
			r.MessageID = midStr
			return r
		}
	}
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.st.PutPin(save, store.Pin{Slot: slot, Generation: gen + 1}, s.now()); err != nil {
		return telegramReceipt(err)
	}
	return receipt{Delivered: true, MessageID: midStr}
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
