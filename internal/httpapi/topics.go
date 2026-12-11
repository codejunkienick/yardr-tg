package httpapi

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"yardr-tg/internal/config"
	"yardr-tg/internal/relay"
	"yardr-tg/internal/tg"
)

// apiTopic is /v1/topic: action picks create, edit, close, reopen or delete,
// each as its /v1/topic-<action> route.
func (s *Server) apiTopic(ctx context.Context, req request, key string) (any, error) {
	action, err := req.str("action")
	if err != nil {
		return nil, err
	}
	switch action {
	case "create":
		return s.apiTopicCreate(ctx, req, key)
	case "edit":
		return s.apiTopicEdit(ctx, req, key)
	case "close":
		return s.apiTopicClose(ctx, req, key)
	case "reopen":
		return s.apiTopicReopen(ctx, req, key)
	case "delete":
		return s.apiTopicDelete(ctx, req, key)
	}
	return nil, refuse("action must be create, edit, close, reopen or delete")
}

func (s *Server) apiTopicCreate(ctx context.Context, req request, _ string) (any, error) {
	name, err := req.str("name")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(name) == "" || utf8.RuneCountInString(name) > 128 {
		return nil, refuse("name must contain 1-128 characters")
	}
	crew, err := req.str("crew")
	if err != nil {
		return nil, err
	}
	if crew != "" && !config.ValidCrewName(crew) {
		return nil, refuse("crew must be a crew name")
	}
	iconColor, err := req.positive("icon_color")
	if err != nil {
		return nil, err
	}
	if iconColor > 0xffffff {
		return nil, refuse("icon_color must be an RGB color")
	}
	iconEmoji, err := req.str("icon_custom_emoji_id")
	if err != nil {
		return nil, err
	}
	rt, err := s.relay.Topics().Create(ctx, tg.CreateForumTopicParams{
		Name: name, IconColor: int(iconColor), IconCustomEmojiID: iconEmoji,
	}, crew)
	if err != nil {
		return nil, err
	}
	return map[string]any{"created": true, "name": rt.Topic, "thread_id": rt.Thread, "conversation": rt.Conversation}, nil
}

func (s *Server) apiTopicDelete(ctx context.Context, req request, _ string) (any, error) {
	topic, conversation, threadID, err := topicSelector(req)
	if err != nil {
		return nil, err
	}
	id, err := s.relay.Topics().Delete(ctx, topic, conversation, threadID)
	switch {
	case errors.Is(err, relay.ErrUnresolved), errors.Is(err, relay.ErrNoTopic), errors.Is(err, relay.ErrNotDynamic):
		return nil, refuse("selector must identify a served dynamic topic")
	case err != nil:
		return nil, err
	default:
		return map[string]any{"deleted": true, "thread_id": id}, nil
	}
}

func (s *Server) apiTopicEdit(ctx context.Context, req request, _ string) (any, error) {
	topic, conversation, threadID, err := topicSelector(req)
	if err != nil {
		return nil, err
	}
	name, err := req.str("name")
	if err != nil {
		return nil, err
	}
	if name != "" && (strings.TrimSpace(name) == "" || utf8.RuneCountInString(name) > 128) {
		return nil, refuse("name must contain 1-128 characters")
	}
	iconEmoji, err := req.str("icon_custom_emoji_id")
	if err != nil {
		return nil, err
	}
	if name == "" && iconEmoji == "" {
		return nil, refuse("provide name or icon_custom_emoji_id")
	}
	rt, err := s.relay.Topics().Edit(ctx, topic, conversation, threadID, name, iconEmoji)
	switch {
	case errors.Is(err, relay.ErrUnresolved), errors.Is(err, relay.ErrNoTopic), errors.Is(err, relay.ErrNotDynamic):
		return nil, refuse("selector must identify a served dynamic topic")
	case err != nil:
		return nil, err
	default:
		return map[string]any{"edited": true, "thread_id": rt.Thread, "name": rt.Topic}, nil
	}
}

// topicSelector reads exactly one of topic, conversation or thread_id.
func topicSelector(req request) (topic, conversation string, threadID int64, err error) {
	if topic, err = req.str("topic"); err != nil {
		return
	}
	if conversation, err = req.str("conversation"); err != nil {
		return
	}
	if threadID, err = req.positive("thread_id"); err != nil {
		return
	}
	selectors := 0
	for _, present := range []bool{topic != "", conversation != "", threadID > 0} {
		if present {
			selectors++
		}
	}
	if selectors != 1 {
		err = refuse("provide exactly one of topic, conversation or thread_id")
	}
	return
}

func (s *Server) apiTopicClose(ctx context.Context, req request, _ string) (any, error) {
	return s.topicSetClosed(ctx, req, true)
}

func (s *Server) apiTopicReopen(ctx context.Context, req request, _ string) (any, error) {
	return s.topicSetClosed(ctx, req, false)
}

func (s *Server) topicSetClosed(ctx context.Context, req request, closed bool) (any, error) {
	topic, conversation, threadID, err := topicSelector(req)
	if err != nil {
		return nil, err
	}
	id, err := s.relay.Topics().SetClosed(ctx, closed, topic, conversation, threadID)
	switch {
	case errors.Is(err, relay.ErrUnresolved), errors.Is(err, relay.ErrNoTopic), errors.Is(err, relay.ErrNotDynamic):
		return nil, refuse("selector must identify a served dynamic topic")
	case err != nil:
		return nil, err
	}
	key := "reopened"
	if closed {
		key = "closed"
	}
	return map[string]any{key: true, "thread_id": id}, nil
}

// apiTopicIcons is GET /v1/topic-icons: Telegram's free topic icon stickers.
func (s *Server) apiTopicIcons(ctx context.Context, _ request, _ string) (any, error) {
	icons, err := s.bot.GetForumTopicIconStickers(ctx)
	if err != nil {
		return nil, errors.New("Telegram topic icons unavailable")
	}
	if icons == nil {
		icons = []tg.TopicIcon{}
	}
	return map[string]any{"icons": icons}, nil
}
