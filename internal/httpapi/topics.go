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
	topic, err := req.str("topic")
	if err != nil {
		return nil, err
	}
	conversation, err := req.str("conversation")
	if err != nil {
		return nil, err
	}
	threadID, err := req.positive("thread_id")
	if err != nil {
		return nil, err
	}
	selectors := 0
	for _, present := range []bool{topic != "", conversation != "", threadID > 0} {
		if present {
			selectors++
		}
	}
	if selectors != 1 {
		return nil, refuse("provide exactly one of topic, conversation or thread_id")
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
	topic, err := req.str("topic")
	if err != nil {
		return nil, err
	}
	conversation, err := req.str("conversation")
	if err != nil {
		return nil, err
	}
	threadID, err := req.positive("thread_id")
	if err != nil {
		return nil, err
	}
	selectors := 0
	for _, present := range []bool{topic != "", conversation != "", threadID > 0} {
		if present {
			selectors++
		}
	}
	if selectors != 1 {
		return nil, refuse("provide exactly one of topic, conversation or thread_id")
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
