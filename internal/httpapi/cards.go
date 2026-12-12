package httpapi

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"yardr-tg/internal/cards"
	"yardr-tg/internal/hubs"
	"yardr-tg/internal/store"
	"yardr-tg/internal/yard"
)

var (
	beadRE    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,199}$`)
	cardKeyRE = regexp.MustCompile(`^[A-Za-z0-9._:@-]{1,200}$`)
	cardIDRE  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@/-]{0,255}$`)
)

// cardsPushDecisions reports whether ask cards reach Telegram on their own:
// the bridge owns cards and pushes decision kinds (all kinds when
// cards_push_kinds is unset). Only then is an ask tell a duplicate.
func (s *Server) cardsPushDecisions() bool {
	if s.cards == nil || !s.cfg.Yardr.CardsPush {
		return false
	}
	for _, k := range s.cfg.Yardr.CardsPushKinds {
		if k == "decision" {
			return true
		}
	}
	return len(s.cfg.Yardr.CardsPushKinds) == 0
}

// apiAskClose is /v1/ask-close: draw a decided card's outcome on its
// messages and take their buttons off, by message_id or ask_key (the
// card's id). The card's own outcome is drawn; decision is the caller's
// word for it and is required.
func (s *Server) apiAskClose(ctx context.Context, req request, _ string) (any, error) {
	decision, err := req.str("decision")
	if err != nil || strings.TrimSpace(decision) == "" {
		return nil, refuse("decision is required")
	}
	mid, err := req.positive("message_id")
	if err != nil {
		return nil, err
	}
	askKey, err := req.str("ask_key")
	if err != nil {
		return nil, refuse("ask_key must be a string")
	}
	if (mid == 0) == (askKey == "") {
		return nil, refuse("one of message_id and ask_key is required")
	}
	if s.cards == nil {
		return receipt{Reason: "cards_not_owned", FailureKind: permanent}, nil
	}
	if mid > 0 {
		err = s.cards.CloseMessage(ctx, mid)
	} else {
		err = s.cards.Close(ctx, askKey)
	}
	r := cardReceipt(err)
	if mid > 0 && r.Delivered {
		r.MessageID = strconv.FormatInt(mid, 10)
	}
	return r, nil
}

// apiCard is /v1/card: show one of the yard's cards, by its id.
func (s *Server) apiCard(ctx context.Context, req request, keyHeader string) (any, error) {
	if err := req.only("card", "card", "topic", "conversation", "silent", "key"); err != nil {
		return nil, err
	}
	id, _ := req.str("card")
	if !cardIDRE.MatchString(id) {
		return nil, refuse("card requires a card id")
	}
	return s.publish(ctx, req, keyHeader, "card", id)
}

// apiAskCard is /v1/run-ask and /v1/ask-card: a bead's ask as its card.
func (s *Server) apiAskCard(ctx context.Context, req request, keyHeader string) (any, error) {
	if err := req.only("ask-card", "bead", "ask", "topic", "conversation", "silent", "key"); err != nil {
		return nil, err
	}
	bead, _ := req.str("bead")
	if !beadRE.MatchString(bead) {
		return nil, refuse("ask-card requires a bead id")
	}
	n, err := req.positive("ask")
	if err != nil || n == 0 {
		return nil, refuse("ask-card requires a positive ask number")
	}
	return s.publish(ctx, req, keyHeader, "ask-card", cards.AskCardID(bead, uint64(n)))
}

// apiSidingCard is /v1/siding-card: a card of a depot's sidings, their
// waiting beads and a Fold button where a fold can run, once under key.
func (s *Server) apiSidingCard(ctx context.Context, req request, keyHeader string) (any, error) {
	if err := req.only("siding-card", "depot", "flow", "stage", "group", "topic", "conversation", "silent", "key"); err != nil {
		return nil, err
	}
	var sel [4]string
	for i, name := range []string{"depot", "flow", "stage", "group"} {
		v, err := req.str(name)
		if err != nil || (v != "" || i == 0) && !beadRE.MatchString(v) {
			return nil, refuse("siding-card requires a valid %s", name)
		}
		sel[i] = v
	}
	key, err := requestKey(req, keyHeader)
	if err != nil {
		return nil, err
	}
	if !cardKeyRE.MatchString(key) {
		return nil, refuse("siding-card requires an idempotency key")
	}
	rt, err := s.route(ctx, req)
	if err != nil {
		return nil, err
	}
	silent, err := req.flag("silent")
	if err != nil {
		return nil, err
	}
	if s.hubs == nil {
		return receipt{Conversation: rt.Conversation, Reason: "operator_not_configured", FailureKind: permanent}, nil
	}
	// The post holds the thread's draft gate through OutboundPosted below.
	unlock, err := s.relay.LockThreadPost(ctx, rt.Thread)
	if err != nil {
		return receipt{Conversation: rt.Conversation, Reason: reasonNotSent, FailureKind: transient}, nil
	}
	defer unlock()
	mid, already, err := s.hubs.SidingCard(ctx, hubs.SidingRequest{Depot: sel[0], Flow: sel[1], Stage: sel[2], Group: sel[3],
		Thread: rt.Thread, Silent: silent, Key: key})
	var ce *yard.CallError
	var r receipt
	switch {
	case err == nil:
		r = receipt{Delivered: true, MessageID: strconv.FormatInt(mid, 10), Already: already}
		if mid > 0 && !already {
			s.relay.OutboundPosted(rt.Thread, rt.Conversation)
		}
	case errors.Is(err, hubs.ErrAmbiguous):
		r = receipt{Reason: reasonAmbiguous, FailureKind: permanent}
	case errors.Is(err, store.ErrFingerprintMismatch):
		r = receipt{Reason: "idempotency_key_conflict", FailureKind: permanent}
	case errors.As(err, &ce):
		r = receipt{Reason: "yard_refused", FailureKind: permanent}
	default:
		r = cardReceipt(err)
	}
	r.Conversation = rt.Conversation
	return r, nil
}

func (s *Server) publish(ctx context.Context, req request, keyHeader, what, id string) (any, error) {
	key, err := requestKey(req, keyHeader)
	if err != nil {
		return nil, err
	}
	if !cardKeyRE.MatchString(key) {
		return nil, refuse("%s requires an idempotency key", what)
	}
	rt, err := s.route(ctx, req)
	if err != nil {
		return nil, err
	}
	silent, err := req.flag("silent")
	if err != nil {
		return nil, err
	}
	if s.cards == nil {
		return receipt{Conversation: rt.Conversation, Reason: "cards_not_owned", FailureKind: permanent}, nil
	}
	// The post holds the thread's draft gate through OutboundPosted below.
	unlock, err := s.relay.LockThreadPost(ctx, rt.Thread)
	if err != nil {
		return receipt{Conversation: rt.Conversation, Reason: reasonNotSent, FailureKind: transient}, nil
	}
	defer unlock()
	p, err := s.cards.Publish(ctx, cards.PublishRequest{CardID: id, ThreadID: rt.Thread, Silent: silent, Key: key})
	if p.MessageID > 0 && !p.Already {
		s.relay.OutboundPosted(rt.Thread, rt.Conversation)
	}
	r := cardReceipt(err)
	r.Conversation = rt.Conversation
	if err == nil {
		r.MessageID, r.Already = strconv.FormatInt(p.MessageID, 10), p.Already
	}
	return r, nil
}

// cardReceipt is a card call's answer.
func cardReceipt(err error) receipt {
	switch {
	case err == nil:
		return receipt{Delivered: true}
	case errors.Is(err, cards.ErrNoCard):
		return receipt{Reason: "card_not_found", FailureKind: permanent}
	case errors.Is(err, cards.ErrNotOpen):
		return receipt{Reason: "card_not_open", FailureKind: permanent}
	case errors.Is(err, cards.ErrStillOpen):
		return receipt{Reason: "card_still_open", FailureKind: permanent}
	case errors.Is(err, cards.ErrUnconfirmed):
		return receipt{Reason: reasonAmbiguous, FailureKind: permanent}
	case errors.Is(err, yard.ErrUnavailable), errors.Is(err, yard.ErrReplacing):
		return receipt{Reason: "yard_unavailable", FailureKind: transient}
	}
	return telegramReceipt(err)
}
