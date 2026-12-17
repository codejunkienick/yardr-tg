package relay

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/i18n"
	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

type checklists struct {
	debounce time.Duration
	wake     chan struct{}
}

func (c *checklists) changed() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// RenderChecklist gives the same text and buttons to sends, edits and taps.
func RenderChecklist(c store.Checklist) (body, visible string, keyboard *tg.InlineKeyboardMarkup) {
	var rows [][]tg.InlineKeyboardButton
	var plain strings.Builder
	plain.WriteString(c.Title)
	for i, task := range c.Tasks {
		mark := "☐"
		if task.Done {
			mark = "☑"
		}
		line := mark + " " + task.Text
		plain.WriteByte('\n')
		plain.WriteString(line)
		if c.Interactive {
			label := []rune(line)
			if len(label) > 48 {
				line = string(label[:47]) + "…"
			}
			rows = append(rows, []tg.InlineKeyboardButton{{
				Text: line, CallbackData: config.ChecklistCallbackPrefix + c.ButtonToken + ":" + strconv.Itoa(i),
			}})
		}
	}
	if c.Interactive {
		keyboard = &tg.InlineKeyboardMarkup{InlineKeyboard: rows}
	}
	visible = plain.String()
	body = "<b>" + tg.EscapeHTML(c.Title) + "</b>" + tg.EscapeHTML(visible[len(c.Title):])
	return body, visible, keyboard
}

// liveChecklist is the checklist mid still shows; one a replacement took over,
// or may have, is store.ErrNotFound. The caller holds mid's edit lock.
func (r *Relay) liveChecklist(ctx context.Context, mid int64) (store.Checklist, error) {
	c, err := r.st.Checklist(ctx, mid)
	if err != nil {
		return c, err
	}
	key, err := r.st.PendingReplacement(ctx, mid)
	if err == nil && (key != "" || c.ButtonToken == "") {
		err = store.ErrNotFound
	}
	return c, err
}

// EditChecklist applies an API update to a saved checklist.
func (r *Relay) EditChecklist(ctx context.Context, mid int64, apply func(*store.Checklist) error) (store.Checklist, error) {
	unlock := r.LockMessageEdit(mid)
	defer unlock()
	c, err := r.liveChecklist(ctx, mid)
	if err != nil {
		return c, err
	}
	if c.ConversationID != yard.Conversation(r.cfg.Bot.ChatID, c.ThreadID) {
		return c, store.ErrNotFound
	}
	if err := apply(&c); err != nil {
		return c, err
	}
	return c, r.editChecklist(ctx, c, nil)
}

func (r *Relay) checklistTap(ctx context.Context, q *tg.CallbackQuery) error {
	r.answer(ctx, q, "", false)
	token, index, ok := strings.Cut(strings.TrimPrefix(q.Data, config.ChecklistCallbackPrefix), ":")
	i, err := strconv.Atoi(index)
	if !ok || err != nil || i < 0 || q.ID == "" || q.Message.Date == 0 {
		return nil
	}
	mid := q.Message.MessageID
	unlock := r.LockMessageEdit(mid)
	defer unlock()
	c, err := r.liveChecklist(ctx, mid)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !c.Interactive || c.ButtonToken != token || i >= len(c.Tasks) ||
		c.LastTap == q.ID || c.ThreadID != topicThread(q.Message) {
		return nil
	}
	c.LastTap = q.ID
	c.Tasks[i].Done = !c.Tasks[i].Done
	err = r.editChecklist(ctx, c, &c.Tasks[i])
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	var refused *tg.APIError
	if errors.As(err, &refused) && refused.Code == 400 {
		r.log.Warn("relay: checklist edit refused", "message", mid)
		return nil
	}
	if err == nil {
		r.checklists.changed()
	}
	return err
}

// editChecklist sends the desired state so a retry after a lost response
// can use Telegram's "message is not modified" result.
func (r *Relay) editChecklist(ctx context.Context, c store.Checklist, tap *store.ChecklistTask) error {
	at := r.now()
	body, _, keyboard := RenderChecklist(c)
	_, err := r.bot.EditMessageText(ctx, tg.EditMessageTextParams{
		ChatID: r.cfg.Bot.ChatID, MessageID: c.MessageID, Text: body, ParseMode: tg.ParseModeHTML,
		LinkPreviewOptions: &tg.LinkPreviewOptions{IsDisabled: true}, ReplyMarkup: keyboard,
	})
	var api *tg.APIError
	if errors.As(err, &api) && api.Code == 400 && strings.Contains(strings.ToLower(api.Description), "message to edit not found") {
		save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if rerr := r.st.RetireChecklist(save, c.MessageID, at); rerr != nil {
			return rerr
		}
		return store.ErrNotFound
	}
	if err != nil {
		return err
	}
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return r.st.EditChecklist(save, c, tap, at, r.checklists.debounce)
}

const checklistRetry = 30 * time.Second

// runChecklists resumes pending quiet windows and webhook retries from SQLite.
func (r *Relay) runChecklists(ctx context.Context) {
	for ctx.Err() == nil {
		var alarm <-chan time.Time
		var timer *time.Timer
		batch, ok, err := r.st.NextChecklistBatch(ctx)
		if err == nil && ok && !batch.Due.After(r.now()) {
			err = r.deliverChecklistBatch(ctx, batch)
			if err == nil {
				continue
			}
		}
		switch {
		case err != nil:
			r.log.Warn("relay: checklist batch pending", "err", err)
			timer = time.NewTimer(checklistRetry)
		case ok:
			timer = time.NewTimer(batch.Due.Sub(r.now()))
		}
		if timer != nil {
			alarm = timer.C
		}
		select {
		case <-ctx.Done():
		case <-r.checklists.wake:
		case <-alarm:
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

func (r *Relay) deliverChecklistBatch(ctx context.Context, b store.ChecklistBatch) error {
	unlock := r.LockMessageEdit(b.MessageID)
	sealed, err := r.st.SealChecklistBatch(ctx, b.ID)
	unlock()
	if err != nil || !sealed {
		return err
	}
	rt, err := r.topics.route(ctx, b.ThreadID)
	if err != nil && !errors.Is(err, ErrTopicDeleted) {
		return err
	}
	// A removed topic no longer has an agent destination for this checklist.
	if rt.Conversation != b.ConversationID {
		return r.st.FinishChecklistBatch(ctx, b.ID, time.Time{})
	}
	cat := i18n.MustFor(r.cfg.Language)
	mid := strconv.FormatInt(b.MessageID, 10)
	var summary strings.Builder
	summary.WriteString(cat.T("bridge.checklist_changed", map[string]any{"title": b.Title, "message": mid}))
	for _, change := range b.Changes {
		key := "bridge.checklist_unchecked"
		if change.Done {
			key = "bridge.checklist_checked"
		}
		summary.WriteByte('\n')
		summary.WriteString(cat.T(key, map[string]any{"id": strconv.Quote(change.ID), "text": change.Text}))
	}
	_, err = r.deliver(ctx, rt, fmt.Sprintf("checklist-%s-%s", mid, b.ID), yard.KindAction, summary.String(), &mid, false)
	var retry time.Time
	if err != nil && !errors.Is(err, yard.ErrDropped) {
		r.log.Warn("relay: checklist webhook not confirmed", "message", b.MessageID, "err", err)
		retry = r.now().Add(checklistRetry)
	}
	return r.st.FinishChecklistBatch(ctx, b.ID, retry)
}
