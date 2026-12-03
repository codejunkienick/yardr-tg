package tg

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"fmt"
)

// Widget size limits: the raw HTML, and the HTML zlib-compressed at maximum level.
const (
	MaxWidgetHTML       = 32768
	MaxWidgetHTMLZipped = 4096
)

// WidgetQuery is a widget_query update: a widget asked the bot something.
type WidgetQuery struct {
	ID   string          `json:"id"`
	From User            `json:"from"`
	Data json.RawMessage `json:"data,omitempty"`
}

// SendWidgetParams is sendWidget. PublicData, ChatData and ReplyMarkup pass through as given.
type SendWidgetParams struct {
	ChatID              int64  `json:"chat_id"`
	MessageThreadID     int64  `json:"message_thread_id,omitempty"`
	HTML                string `json:"html"`
	Width               int    `json:"width,omitempty"`
	Height              int    `json:"height,omitempty"`
	PublicData          any    `json:"public_data,omitempty"`
	ChatData            any    `json:"chat_data,omitempty"`
	Caption             string `json:"caption,omitempty"`
	ParseMode           string `json:"parse_mode,omitempty"`
	AllowQueries        bool   `json:"allow_queries,omitempty"`
	DisableNotification bool   `json:"disable_notification,omitempty"`
	ProtectContent      bool   `json:"protect_content,omitempty"`
	ReplyMarkup         any    `json:"reply_markup,omitempty"`
}

// EditMessageWidgetDataParams is editMessageWidgetData.
type EditMessageWidgetDataParams struct {
	ChatID     int64 `json:"chat_id"`
	MessageID  int64 `json:"message_id"`
	PublicData any   `json:"public_data,omitempty"`
	ChatData   any   `json:"chat_data,omitempty"`
}

// AnswerWidgetQueryParams is answerWidgetQuery; Data is the answer, if any.
type AnswerWidgetQueryParams struct {
	WidgetQueryID string `json:"widget_query_id"`
	Data          any    `json:"data,omitempty"`
}

// CheckWidgetHTML refuses HTML over the raw or the zlib-compressed limit.
func CheckWidgetHTML(html string) error {
	if len(html) > MaxWidgetHTML {
		return &ValidationError{Method: "sendWidget", Reason: fmt.Sprintf("html is %d bytes, over %d", len(html), MaxWidgetHTML)}
	}
	var b bytes.Buffer
	zw, _ := zlib.NewWriterLevel(&b, zlib.BestCompression)
	_, _ = zw.Write([]byte(html))
	_ = zw.Close()
	if b.Len() > MaxWidgetHTMLZipped {
		return &ValidationError{Method: "sendWidget", Reason: fmt.Sprintf("html compresses to %d bytes, over %d", b.Len(), MaxWidgetHTMLZipped)}
	}
	return nil
}

// SendWidget sends a widget message; the html is checked before sending.
func (c *Client) SendWidget(ctx context.Context, p SendWidgetParams) (*Message, error) {
	if err := CheckWidgetHTML(p.HTML); err != nil {
		return nil, err
	}
	var m Message
	if err := c.post(ctx, "sendWidget", p, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// EditMessageWidgetData replaces a widget message's data.
func (c *Client) EditMessageWidgetData(ctx context.Context, p EditMessageWidgetDataParams) error {
	return c.post(ctx, "editMessageWidgetData", p, nil)
}

// AnswerWidgetQuery answers a widget_query.
func (c *Client) AnswerWidgetQuery(ctx context.Context, p AnswerWidgetQueryParams) error {
	return c.post(ctx, "answerWidgetQuery", p, nil)
}

// SetMySettings is setMySettings; only the topic sidebar is carried.
func (c *Client) SetMySettings(ctx context.Context, hasTopicSidebar bool) error {
	return c.post(ctx, "setMySettings", map[string]bool{"has_topic_sidebar": hasTopicSidebar}, nil)
}
