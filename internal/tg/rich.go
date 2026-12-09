package tg

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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
	// Attachments are local uploads the rich_message names as attach://<Name>;
	// with any, the call goes as a multipart form.
	Attachments []RichAttachment `json:"-"`
}

// RichAttachment is one uploaded file, sent as the form part Name.
type RichAttachment struct {
	Name string
	File InputFile
}

// SendRichMessage sends a rich message; rich_message must be a JSON object.
func (c *Client) SendRichMessage(ctx context.Context, p SendRichMessageParams) (Message, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(bytes.TrimSpace(p.RichMessage), &obj); err != nil || len(obj) == 0 {
		return Message{}, &ValidationError{Method: "sendRichMessage", Reason: "rich_message must be a non-empty JSON object"}
	}
	var m Message
	var err error
	if len(p.Attachments) == 0 {
		err = c.post(ctx, "sendRichMessage", p, &m)
	} else {
		files := make([]part, len(p.Attachments))
		for i, a := range p.Attachments {
			if a.Name == "" || a.File.Open == nil {
				return Message{}, &ValidationError{Method: "sendRichMessage", Reason: fmt.Sprintf("attachment %d needs a name and an upload", i+1)}
			}
			if err := a.File.check("sendRichMessage", "attachment"); err != nil {
				return Message{}, err
			}
			files[i] = part{field: a.Name, file: a.File}
		}
		err = c.sendFields(ctx, "sendRichMessage", map[string]any{
			"chat_id":              p.ChatID,
			"message_thread_id":    nonZero(p.MessageThreadID),
			"rich_message":         p.RichMessage,
			"disable_notification": p.DisableNotification,
			"protect_content":      p.ProtectContent,
			"message_effect_id":    nonEmpty(p.MessageEffectID),
			"reply_markup":         p.ReplyMarkup,
		}, files, &m)
	}
	if err != nil {
		return Message{}, err
	}
	return m, nil
}

// EditMessageRichMessageParams is editMessageText carrying rich_message.
type EditMessageRichMessageParams struct {
	ChatID      int64           `json:"chat_id"`
	MessageID   int64           `json:"message_id"`
	RichMessage json.RawMessage `json:"rich_message"`
	ReplyMarkup any             `json:"reply_markup,omitempty"`
}

// EditMessageRichMessage replaces a rich message in place; "message is not
// modified" is a NotModified success.
func (c *Client) EditMessageRichMessage(ctx context.Context, p EditMessageRichMessageParams) (*Edited, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(bytes.TrimSpace(p.RichMessage), &obj); err != nil || len(obj) == 0 {
		return nil, &ValidationError{Method: "editMessageText", Reason: "rich_message must be a non-empty JSON object"}
	}
	return c.edit(ctx, "editMessageText", p)
}

// SendRichMessageDraftParams is sendRichMessageDraft: sendMessageDraft with an
// InputRichMessage body, so a draft can carry a collapsible thinking block.
type SendRichMessageDraftParams struct {
	ChatID          int64           `json:"chat_id"`
	DraftID         int64           `json:"draft_id"`
	MessageThreadID int64           `json:"message_thread_id,omitempty"`
	RichMessage     json.RawMessage `json:"rich_message"`
	CanStop         bool            `json:"can_stop"`
}

// SendRichMessageDraft shows or refreshes a rich streaming draft bubble;
// rich_message must be a JSON object.
func (c *Client) SendRichMessageDraft(ctx context.Context, p SendRichMessageDraftParams) error {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(bytes.TrimSpace(p.RichMessage), &obj); err != nil || len(obj) == 0 {
		return &ValidationError{Method: "sendRichMessageDraft", Reason: "rich_message must be a non-empty JSON object"}
	}
	return c.post(ctx, "sendRichMessageDraft", p, nil)
}
