package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"yardr-tg/internal/commands"
	"yardr-tg/internal/relay"
	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
)

func (s *Server) apiChecklist(ctx context.Context, req request, keyHeader string) (any, error) {
	if err := req.only("checklist", "title", "tasks", "interactive", "topic", "conversation", "silent", "key"); err != nil {
		return nil, err
	}
	key, err := requestKey(req, keyHeader)
	if err != nil {
		return nil, err
	}
	if key == "" {
		key = randomHex(16)
	}
	silent, err := req.flag("silent")
	if err != nil {
		return nil, err
	}
	rt, err := s.route(ctx, req)
	if err != nil {
		return nil, err
	}
	c := store.Checklist{ConversationID: rt.Conversation, ThreadID: rt.Thread}
	if err := checklistPatch(req, &c); err != nil {
		return nil, err
	}
	body, visible, keyboard := relay.RenderChecklist(c)
	fp := fingerprint(map[string]any{"route": "checklist", "conversation": c.ConversationID,
		"title": c.Title, "tasks": c.Tasks, "interactive": c.Interactive, "silent": silent})
	r, _, err := s.deliverThroughLedger(ctx, ledgerDelivery{
		key:               key,
		fp:                fp,
		route:             rt,
		method:            "sendMessage",
		lockBeforeReserve: true,
		send: func(ctx context.Context) (string, error) {
			msg, err := s.bot.SendMessage(ctx, tg.SendMessageParams{
				ChatID: s.cfg.Bot.ChatID, MessageThreadID: c.ThreadID, Text: body, ParseMode: tg.ParseModeHTML,
				LinkPreviewOptions: &tg.LinkPreviewOptions{IsDisabled: true}, DisableNotification: silent, ReplyMarkup: keyboard,
			})
			if err == nil && msg.MessageID <= 0 {
				err = &tg.DeliveryError{Kind: tg.ErrUnconfirmed, Method: "sendMessage", Err: errors.New("result has no message_id")}
			}
			if err != nil {
				return "", err
			}
			c.MessageID = msg.MessageID
			return strconv.FormatInt(msg.MessageID, 10), nil
		},
		commit: func(save context.Context, _ string) error {
			return s.st.AddChecklist(save, c, key, s.now())
		},
		afterSend: func(save context.Context, mid string) {
			s.logSent(save, c.ConversationID, mid, visible, nil, false)
		},
	})
	if err != nil {
		return nil, err
	}
	return r, nil
}

func (s *Server) apiChecklistEdit(ctx context.Context, req request, _ string) (any, error) {
	if err := req.only("checklist-edit", "message_id", "title", "tasks", "interactive"); err != nil {
		return nil, err
	}
	mid, err := req.positive("message_id")
	if err != nil || mid == 0 {
		return nil, refuse("message_id must be a positive integer")
	}
	if len(req) == 1 {
		return nil, refuse("checklist-edit requires title, tasks or interactive")
	}
	c, err := s.relay.EditChecklist(ctx, mid, func(c *store.Checklist) error { return checklistPatch(req, c) })
	if errors.Is(err, store.ErrNotFound) {
		return nil, refuse("message_id does not name an available checklist")
	}
	if err != nil {
		var api *tg.APIError
		var limit *tg.RateLimitError
		var delivery *tg.DeliveryError
		if errors.As(err, &api) || errors.As(err, &limit) || errors.As(err, &delivery) {
			r := telegramReceipt(err)
			r.Conversation = c.ConversationID
			return r, nil
		}
		return nil, err
	}
	return receipt{Delivered: true, MessageID: strconv.FormatInt(mid, 10), Conversation: c.ConversationID}, nil
}

func checklistPatch(req request, c *store.Checklist) error {
	if v, ok := req["title"]; ok || c.Title == "" {
		title, _ := v.(string)
		if !checklistLine(title) {
			return refuse("title must be non-blank text on one line")
		}
		c.Title = title
	}
	interactive := c.Interactive
	if _, ok := req["interactive"]; ok {
		var err error
		if interactive, err = req.flag("interactive"); err != nil {
			return err
		}
	}
	tasks := c.Tasks
	if v, ok := req["tasks"]; ok || len(tasks) == 0 {
		var err error
		if tasks, err = checklistTasks(v); err != nil {
			return err
		}
	}
	if c.ButtonToken == "" || c.Interactive != interactive || !slices.Equal(c.Tasks, tasks) {
		c.ButtonToken = randomHex(8)
	}
	c.Interactive, c.Tasks = interactive, tasks
	if _, visible, _ := relay.RenderChecklist(*c); tg.UTF16Len(visible) > tg.MaxTextUnits {
		return refuse("checklist title and tasks must fit in %d UTF-16 units", tg.MaxTextUnits)
	}
	return nil
}

func checklistTasks(v any) ([]store.ChecklistTask, error) {
	list, ok := v.([]any)
	if !ok || len(list) == 0 || len(list) > commands.MaxButtons {
		return nil, refuse("tasks must be a list of 1 to %d tasks", commands.MaxButtons)
	}
	tasks := make([]store.ChecklistTask, 0, len(list))
	seen := make(map[string]bool, len(list))
	for i, item := range list {
		obj, ok := item.(map[string]any)
		where := fmt.Sprintf("tasks[%d]", i)
		if !ok {
			return nil, refuse("%s must be an object", where)
		}
		if err := request(obj).only(where, "id", "text", "done"); err != nil {
			return nil, err
		}
		id, _ := obj["id"].(string)
		if n, ok := obj["id"].(json.Number); ok {
			if parsed, err := n.Int64(); err == nil && parsed > 0 {
				id = n.String()
			}
		}
		if !checklistLine(id) || tg.UTF16Len(id) > 64 || seen[id] {
			return nil, refuse("%s.id must be unique non-blank text of at most 64 UTF-16 units or a positive integer", where)
		}
		label, _ := obj["text"].(string)
		if !checklistLine(label) {
			return nil, refuse("%s.text must be non-blank text on one line", where)
		}
		done := false
		if raw, found := obj["done"]; found {
			if done, ok = raw.(bool); !ok {
				return nil, refuse("%s.done must be true or false", where)
			}
		}
		seen[id] = true
		tasks = append(tasks, store.ChecklistTask{ID: id, Text: label, Done: done})
	}
	return tasks, nil
}

func checklistLine(text string) bool {
	return strings.TrimSpace(text) != "" && !strings.ContainsFunc(text, func(r rune) bool {
		return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
	})
}
