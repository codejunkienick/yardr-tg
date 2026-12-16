package relay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// Agent keyboard buttons: ask:<id>:<choice> is answered once, act:<id>:<choice>
// reports every tap. <id> is the first 16 hex of the SHA-256 of the send's
// idempotency key (AskID), so one ask belongs to one send.
const (
	AskPrefix = "ask:"
	ActPrefix = "act:"
)

// AskID is the id the buttons of the send under key carry.
func AskID(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])[:16]
}

// SplitChoice is the id and choice of ask:<id>:<choice> or act:<id>:<choice>
// (the choice may hold colons); ok is false for any other shape.
func SplitChoice(data string) (prefix, id, choice string, ok bool) {
	for _, p := range []string{AskPrefix, ActPrefix} {
		if rest, found := strings.CutPrefix(data, p); found {
			id, choice, ok = strings.Cut(rest, ":")
			return p, id, choice, ok && id != "" && choice != ""
		}
	}
	return "", "", "", false
}

func fingerprint(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// agentTap takes a tap on an agent ask or action. A tap that names no
// recorded ask, another message or no option of it is answered empty and
// reaches nobody. Lookup, bind, completion and hook-relay failures hold the
// cursor so the tap is taken again; nothing is relayed twice (the yard
// dedupes the id), and callback acknowledgement errors stay separate.
func (r *Relay) agentTap(ctx context.Context, update int64, q *tg.CallbackQuery) error {
	prefix, id, choice, ok := SplitChoice(q.Data)
	if !ok {
		r.log.Info("relay: agent tap dropped", "update", update)
		r.answer(ctx, q, "", false)
		return nil
	}
	mid := q.Message.MessageID
	a, label, err := r.tappedAsk(ctx, prefix+id, q.Data, mid)
	if err != nil {
		return err
	}
	if label == "" {
		r.log.Info("relay: agent tap dropped", "update", update)
		r.answer(ctx, q, "", false)
		return nil
	}
	question := a.Question
	if a.Format == "html" {
		question, _ = tg.VisibleText(question)
	}
	if prefix == ActPrefix {
		text := "[action tap | choice: " + label + " | message: " + strconv.FormatInt(mid, 10) + " | data: " + choice + "]\ncontext: " + question
		if err := r.relayTap(ctx, a, "act-"+strconv.FormatInt(update, 10), yard.KindAction, text); err != nil {
			return err
		}
		r.answer(ctx, q, "✓ "+label, false)
		return nil
	}
	if a.Answer != "" && a.Relayed {
		if !a.Superseded {
			r.editAsk(ctx, a, mid)
		}
		r.answer(ctx, q, r.cat.T("bridge.ask_already_answered", nil), false)
		return nil
	}
	if a.Answer == "" {
		won, err := r.st.AnswerAgentAsk(ctx, a.ID, label, r.now())
		if err != nil {
			return fmt.Errorf("answer agent ask: %w", err)
		}
		if !won {
			r.answer(ctx, q, "", false)
			return nil // an earlier tap answered it; its relay is that tap's
		}
		a.Answer = label
	}
	text := "[ask answer | choice: " + a.Answer + " | message: " + strconv.FormatInt(mid, 10) + "]\nquestion: " + question
	if err := r.relayTap(ctx, a, "ask-"+id, yard.KindAnswer, text); err != nil {
		return err
	}
	superseded, err := r.st.MarkAgentAskRelayed(ctx, a.ID, r.now())
	if err != nil {
		return fmt.Errorf("mark agent ask relayed: %w", err)
	}
	r.answer(ctx, q, "", false)
	if !a.Superseded && !superseded {
		r.editAsk(ctx, a, mid)
	}
	return nil
}

// tappedAsk is the ask a tap of data on mid names and its button's label, ""
// when the tap reaches nobody. A replacement of mid in flight settles first,
// and none starts before an unbound ask is bound.
func (r *Relay) tappedAsk(ctx context.Context, id, data string, mid int64) (store.AgentAsk, string, error) {
	unlock := r.LockMessageEdit(mid)
	defer unlock()
	a, found, err := r.askOn(ctx, id, mid)
	if err != nil {
		return a, "", fmt.Errorf("lookup agent ask: %w", err)
	}
	if !found || (a.MessageID != 0 && a.MessageID != mid) || (a.Superseded && a.Answer == "") {
		return a, "", nil
	}
	label := ""
	for _, o := range a.Options {
		if o.Data == data {
			label = o.Text
		}
	}
	if label != "" && a.MessageID == 0 { // its send's receipt was unconfirmed: the first tap binds it
		if err := r.st.BindAgentAsk(ctx, a.ID, mid, r.now()); err != nil {
			return a, "", fmt.Errorf("bind agent ask: %w", err)
		}
		a.MessageID = mid
	}
	return a, label, nil
}

// askOn is the ask of that id as mid shows it: superseded too while the
// outcome of another send's replacement of mid is not recorded. The caller
// holds mid's edit lock.
func (r *Relay) askOn(ctx context.Context, id string, mid int64) (store.AgentAsk, bool, error) {
	a, ok, err := r.st.AgentAskByID(ctx, id)
	if err != nil || !ok {
		return a, ok, err
	}
	key, err := r.st.PendingReplacement(ctx, mid)
	if key != "" && !strings.HasSuffix(id, ":"+AskID(key)) {
		a.Superseded = true
	}
	return a, ok, err
}

func (r *Relay) relayTap(ctx context.Context, a store.AgentAsk, provider, kind, text string) error {
	route, err := r.topics.route(ctx, a.ThreadID)
	if err != nil {
		return err
	}
	_, err = r.deliver(ctx, route, provider, kind, text, nil, false)
	if errors.Is(err, yard.ErrDropped) {
		return nil
	}
	return err
}

// editAsk shows an answered ask's choice under its question and takes its
// buttons off, once (ledger ask:<id>:edit); its outcome holds nothing.
func (r *Relay) editAsk(ctx context.Context, a store.AgentAsk, mid int64) {
	unlock := r.LockMessageEdit(mid)
	defer unlock()
	cur, ok, err := r.askOn(ctx, a.ID, mid)
	if err != nil || !ok || cur.Superseded || (cur.MessageID != 0 && cur.MessageID != mid) {
		return
	}
	text, parse := a.Question+"\n✓ "+a.Answer, tg.ParseModeNone
	if a.Format == "html" {
		text, parse = a.Question+"\n✓ "+tg.EscapeHTML(a.Answer), tg.ParseModeHTML
	}
	err = r.once(ctx, a.ID+":edit", []any{mid, text}, func() (string, error) {
		chat := r.cfg.Bot.ChatID
		if a.Media != "text" {
			_, err := r.bot.EditMessageCaption(ctx, tg.EditMessageCaptionParams{ChatID: chat, MessageID: mid, Caption: text, ParseMode: parse})
			return "", err
		}
		_, err := r.bot.EditMessageText(ctx, tg.EditMessageTextParams{ChatID: chat, MessageID: mid, Text: text, ParseMode: parse,
			LinkPreviewOptions: &tg.LinkPreviewOptions{IsDisabled: true}, PlainFallback: true})
		return "", err
	})
	if err != nil {
		r.log.Warn("relay: ask edit not confirmed", "msg", mid, "err", err)
	}
}
