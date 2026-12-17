package relay

import (
	"context"
	"errors"
	"strconv"
	"time"

	"yardr-tg/internal/commands"
	"yardr-tg/internal/config"
	"yardr-tg/internal/i18n"
	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
)

// runCommand runs a [[command]]'s handler for one command or tap (query
// set) and acts on its answer, each send or edit once under its ledger key.
// A handler that fails, times out or answers what the bridge will not act on
// gets the user a short notice, never its output.
func (r *Relay) runCommand(ctx context.Context, cmd *config.Command, p commands.Payload, q *tg.CallbackQuery, thread int64) {
	r.editMu.Lock()
	r.commandReplacements = make(map[int64]struct{})
	r.editMu.Unlock()
	defer func() {
		r.editMu.Lock()
		r.commandReplacements = nil
		r.editMu.Unlock()
	}()

	p.Command, p.UserDisplayName = cmd.Name, r.cfg.UserDisplayName
	p.ReceivedAt = r.now().UTC().Format(time.RFC3339Nano)
	prefix := "command:" + strconv.FormatInt(p.UpdateID, 10) + ":"
	actions, err := commands.Invoke(ctx, r.cfg, cmd, p)
	if err != nil {
		var f *commands.Failure
		reason := "failed"
		if errors.As(err, &f) {
			reason = f.Reason
		}
		r.log.Warn("relay: command failed", "command", cmd.Name, "update", p.UpdateID, "reason", reason)
		notice := r.notice(i18n.MustFor(r.cfg.Language).T("bridge.command_failed", map[string]any{"name": cmd.Name}))
		actions = []commands.Action{{Type: "send", Text: notice}}
		prefix += "notice:"
	}
	answered := false
	for i, a := range actions {
		if a.Type == "answer_callback" {
			answered = true
			if q != nil {
				r.answer(ctx, q, a.Text, a.Alert)
			}
			continue
		}
		key := prefix + strconv.Itoa(i)
		var err error
		switch a.Type {
		case "edit", "edit_caption":
			err = r.editCommand(ctx, key, a)
		case "send":
			err = r.once(ctx, key, a, func() (string, error) { return r.sendCommand(ctx, a, thread) })
		}
		if err != nil {
			r.log.Warn("relay: command action not delivered", "command", cmd.Name, "update", p.UpdateID, "action", i, "err", err)
		}
	}
	if q != nil && !answered {
		r.answer(ctx, q, "", false)
	}
}

func (r *Relay) answer(ctx context.Context, q *tg.CallbackQuery, text string, alert bool) {
	if err := r.bot.AnswerCallbackQuery(ctx, tg.AnswerCallbackQueryParams{CallbackQueryID: q.ID, Text: text, ShowAlert: alert}); err != nil {
		r.log.Warn("relay: callback not answered", "err", err)
	}
}

// editCommand takes over the target's controls with the same replacement
// transaction as HTTP. The target is only known after the handler runs.
func (r *Relay) editCommand(ctx context.Context, key string, a commands.Action) error {
	mid := a.MessageID
	unlock := r.LockMessageEdit(mid)
	defer unlock()
	_, reserved, err := r.st.ReserveDelivery(ctx, key, fingerprint(a), r.now())
	if err != nil || !reserved {
		return err
	}

	r.editMu.Lock()
	_, replaced := r.commandReplacements[mid]
	r.editMu.Unlock()
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var pending string
	if !replaced {
		pending, err = r.st.PendingReplacement(ctx, mid)
	}
	if replaced || pending != "" {
		// Consume stale actions so a replay cannot apply them later.
		return r.st.FinishDelivery(save, key, store.DeliverySent, "", r.now())
	}
	if err == nil {
		err = r.st.BeginReplacement(ctx, key, mid, nil, r.now())
	}
	if err != nil {
		return errors.Join(err, r.st.FinishDelivery(save, key, store.DeliveryFailed, "", r.now()))
	}

	chat := r.cfg.Bot.ChatID
	if a.Type == "edit_caption" {
		_, err = r.bot.EditMessageCaption(ctx, tg.EditMessageCaptionParams{ChatID: chat, MessageID: mid,
			Caption: a.Text, ParseMode: a.ParseMode, ReplyMarkup: a.Keyboard})
	} else {
		_, err = r.bot.EditMessageText(ctx, tg.EditMessageTextParams{ChatID: chat, MessageID: mid, Text: a.Text,
			ParseMode: a.ParseMode, ReplyMarkup: a.Keyboard, LinkPreviewOptions: &tg.LinkPreviewOptions{IsDisabled: true}, PlainFallback: true})
	}
	// Save the Telegram outcome even if polling was canceled. Start the
	// finalization deadline after the edit, while still holding its lock.
	saved, finish := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer finish()
	switch Outcome(err) {
	case store.DeliverySent:
		return r.st.FinishReplacement(saved, key, mid, nil, r.now())
	case store.DeliveryFailed:
		return errors.Join(err, r.st.FinishDelivery(saved, key, store.DeliveryFailed, "", r.now()))
	default:
		// Leave the target fenced while the replacement is unconfirmed.
		return err
	}
}

func (r *Relay) sendCommand(ctx context.Context, a commands.Action, thread int64) (string, error) {
	m, err := r.bot.SendMessage(ctx, tg.SendMessageParams{ChatID: r.cfg.Bot.ChatID, MessageThreadID: thread, Text: a.Text,
		ParseMode: a.ParseMode, ReplyMarkup: a.Keyboard, LinkPreviewOptions: &tg.LinkPreviewOptions{IsDisabled: true}, PlainFallback: true})
	if err != nil {
		return "", err
	}
	return strconv.FormatInt(m.MessageID, 10), nil
}

// once runs call under ledger key unless the key already holds a send (or
// one that may have landed); what is identifies the request.
func (r *Relay) once(ctx context.Context, key string, what any, call func() (string, error)) error {
	_, reserved, err := r.st.ReserveDelivery(ctx, key, fingerprint(what), r.now())
	if err != nil || !reserved {
		return err
	}
	id, err := call()
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if ferr := r.st.FinishDelivery(save, key, Outcome(err), id, r.now()); ferr != nil && err == nil {
		err = ferr
	}
	return err
}
