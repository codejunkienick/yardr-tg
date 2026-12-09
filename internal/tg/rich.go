package tg

import (
	"bytes"
	"context"
	"encoding/json"
)

// SendRichMessageParams is sendRichMessage. RichMessage is the InputRichMessage
// JSON object, passed through as given so every block, entity and media type of
// the Bot API works unchanged.
type SendRichMessageParams struct {
	ChatID              int64           `json:"chat_id"`
	MessageThreadID     int64           `json:"message_thread_id,omitempty"`
	RichMessage         json.RawMessage `json:"rich_message"`
	DisableNotification bool            `json:"disable_notification,omitempty"`
	ProtectContent      bool            `json:"protect_content,omitempty"`
	MessageEffectID     string          `json:"message_effect_id,omitempty"`
	ReplyMarkup         any             `json:"reply_markup,omitempty"`
}

// SendRichMessage sends a rich message; rich_message must be a JSON object.
func (c *Client) SendRichMessage(ctx context.Context, p SendRichMessageParams) (Message, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(bytes.TrimSpace(p.RichMessage), &obj); err != nil || len(obj) == 0 {
		return Message{}, &ValidationError{Method: "sendRichMessage", Reason: "rich_message must be a non-empty JSON object"}
	}
	var m Message
	if err := c.post(ctx, "sendRichMessage", p, &m); err != nil {
		return Message{}, err
	}
	return m, nil
}
