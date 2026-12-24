package tg

import "encoding/json"

// The Bot API types the bridge reads. encoding/json ignores keys it does not
// know, so a newer Telegram field never fails a decode.

// User is a Telegram user or bot.
type User struct {
	ID               int64  `json:"id"`
	IsBot            bool   `json:"is_bot"`
	FirstName        string `json:"first_name"`
	LastName         string `json:"last_name,omitempty"`
	Username         string `json:"username,omitempty"`
	LanguageCode     string `json:"language_code,omitempty"`
	HasTopicsEnabled bool   `json:"has_topics_enabled,omitempty"`
}

// Chat is the chat a message belongs to.
type Chat struct {
	ID      int64  `json:"id"`
	Type    string `json:"type"`
	Title   string `json:"title,omitempty"`
	IsForum bool   `json:"is_forum,omitempty"`
}

// MessageEntity is one formatting span, in UTF-16 units.
type MessageEntity struct {
	Type   string `json:"type"`
	Offset int    `json:"offset"`
	Length int    `json:"length"`
	URL    string `json:"url,omitempty"`
}

// PhotoSize is one size of a photo.
type PhotoSize struct {
	FileID       string `json:"file_id"`
	FileUniqueID string `json:"file_unique_id"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	FileSize     int64  `json:"file_size,omitempty"`
}

// Media is the common shape of document, video, voice, audio and video note.
type Media struct {
	FileID       string `json:"file_id"`
	FileUniqueID string `json:"file_unique_id"`
	FileName     string `json:"file_name,omitempty"`
	MimeType     string `json:"mime_type,omitempty"`
	FileSize     int64  `json:"file_size,omitempty"`
	Duration     int    `json:"duration,omitempty"`
}

// Message is a Telegram message.
type Message struct {
	MessageID       int64           `json:"message_id"`
	MessageThreadID int64           `json:"message_thread_id,omitempty"`
	IsTopicMessage  bool            `json:"is_topic_message,omitempty"`
	From            *User           `json:"from,omitempty"`
	Chat            Chat            `json:"chat"`
	Date            int64           `json:"date"`
	MediaGroupID    string          `json:"media_group_id,omitempty"`
	ReplyToMessage  *Message        `json:"reply_to_message,omitempty"`
	Text            string          `json:"text,omitempty"`
	Entities        []MessageEntity `json:"entities,omitempty"`
	Caption         string          `json:"caption,omitempty"`
	CaptionEntities []MessageEntity `json:"caption_entities,omitempty"`
	Photo           []PhotoSize     `json:"photo,omitempty"`
	Document        *Media          `json:"document,omitempty"`
	Video           *Media          `json:"video,omitempty"`
	Voice           *Media          `json:"voice,omitempty"`
	Audio           *Media          `json:"audio,omitempty"`
	VideoNote       *Media          `json:"video_note,omitempty"`
	// Raw keeps fields this type does not model (forward_origin, quote, ...).
	Raw json.RawMessage `json:"-"`

	// FormatFallback is set by the client, never by Telegram: the reason the
	// message went out as plain text after Telegram refused its markup.
	FormatFallback string `json:"-"`
}

// UnmarshalJSON keeps the raw object beside the decoded fields.
func (m *Message) UnmarshalJSON(b []byte) error {
	type plain Message
	if err := json.Unmarshal(b, (*plain)(m)); err != nil {
		return err
	}
	m.Raw = append(json.RawMessage(nil), b...)
	return nil
}

// CallbackQuery is a tap on an inline button.
type CallbackQuery struct {
	ID              string   `json:"id"`
	From            User     `json:"from"`
	Message         *Message `json:"message,omitempty"`
	InlineMessageID string   `json:"inline_message_id,omitempty"`
	Data            string   `json:"data,omitempty"`
}

// MessageReactionUpdated is a reaction change on a message.
type MessageReactionUpdated struct {
	Chat        Chat           `json:"chat"`
	MessageID   int64          `json:"message_id"`
	User        *User          `json:"user,omitempty"`
	Date        int64          `json:"date"`
	OldReaction []ReactionType `json:"old_reaction"`
	NewReaction []ReactionType `json:"new_reaction"`
}

// MessageGenerationStopped is the tap on a draft's stop button. Telegram
// names no user in it: the chat is the authority.
type MessageGenerationStopped struct {
	Chat            Chat  `json:"chat"`
	MessageThreadID int64 `json:"message_thread_id,omitempty"`
	DraftID         int64 `json:"draft_id"`
}

// SendMessageDraftParams is sendMessageDraft. Text may be empty (Telegram
// shows its own "Thinking…").
type SendMessageDraftParams struct {
	ChatID          int64  `json:"chat_id"`
	DraftID         int64  `json:"draft_id"`
	MessageThreadID int64  `json:"message_thread_id,omitempty"`
	Text            string `json:"text"`
	ParseMode       string `json:"parse_mode,omitempty"`
	CanStop         bool   `json:"can_stop"`
	KeepOnStop      bool   `json:"keep_on_stop,omitempty"`
}

// Update is one getUpdates result. Raw keeps the whole object so a caller
// can read kinds this type does not model.
type Update struct {
	UpdateID          int64                     `json:"update_id"`
	Message           *Message                  `json:"message,omitempty"`
	EditedMessage     *Message                  `json:"edited_message,omitempty"`
	CallbackQuery     *CallbackQuery            `json:"callback_query,omitempty"`
	WidgetQuery       *WidgetQuery              `json:"widget_query,omitempty"`
	MessageReaction   *MessageReactionUpdated   `json:"message_reaction,omitempty"`
	GenerationStopped *MessageGenerationStopped `json:"stopped_message_generation,omitempty"`
	Raw               json.RawMessage           `json:"-"`
	// DecodeErr is set, with only UpdateID and Raw, on an update getUpdates
	// could not decode.
	DecodeErr error `json:"-"`
}

// UnmarshalJSON keeps the raw object beside the decoded fields.
func (u *Update) UnmarshalJSON(b []byte) error {
	type plain Update
	if err := json.Unmarshal(b, (*plain)(u)); err != nil {
		return err
	}
	u.Raw = append(json.RawMessage(nil), b...)
	return nil
}

// File is getFile's answer; FilePath feeds DownloadFile.
type File struct {
	FileID       string `json:"file_id"`
	FileUniqueID string `json:"file_unique_id"`
	FileSize     int64  `json:"file_size,omitempty"`
	FilePath     string `json:"file_path,omitempty"`
}

// ForumTopic is a created forum topic.
type ForumTopic struct {
	MessageThreadID   int64  `json:"message_thread_id"`
	Name              string `json:"name"`
	IconColor         int    `json:"icon_color"`
	IconCustomEmojiID string `json:"icon_custom_emoji_id,omitempty"`
}

// InlineKeyboardButton is one inline button: exactly one of CallbackData,
// URL, CopyText and WebApp.
type InlineKeyboardButton struct {
	Text         string          `json:"text"`
	CallbackData string          `json:"callback_data,omitempty"`
	URL          string          `json:"url,omitempty"`
	CopyText     *CopyTextButton `json:"copy_text,omitempty"`
	WebApp       *WebAppInfo     `json:"web_app,omitempty"`
}

// WebAppInfo launches a Mini App at an HTTPS URL.
type WebAppInfo struct {
	URL string `json:"url"`
}

// CopyTextButton is a tap-to-copy button's payload (Bot API 7.11+).
type CopyTextButton struct {
	Text string `json:"text"`
}

// InlineKeyboardMarkup is an inline keyboard, row by row.
type InlineKeyboardMarkup struct {
	InlineKeyboard [][]InlineKeyboardButton `json:"inline_keyboard"`
}

// ReactionType is one reaction; the bridge sets emoji reactions only.
type ReactionType struct {
	Type          string `json:"type"`
	Emoji         string `json:"emoji,omitempty"`
	CustomEmojiID string `json:"custom_emoji_id,omitempty"`
}

// EmojiReaction is the reaction for one emoji.
func EmojiReaction(emoji string) ReactionType { return ReactionType{Type: "emoji", Emoji: emoji} }

// BotCommand is one slash-menu entry.
type BotCommand struct {
	Command     string `json:"command"`
	Description string `json:"description"`
}

// BotCommandScope picks which chats a command list applies to.
type BotCommandScope struct {
	Type   string `json:"type"`
	ChatID int64  `json:"chat_id,omitempty"`
}

// LinkPreviewOptions controls the link preview; the bridge turns it off.
type LinkPreviewOptions struct {
	IsDisabled bool `json:"is_disabled,omitempty"`
}

// ReplyParameters makes a message a reply.
type ReplyParameters struct {
	MessageID                int64 `json:"message_id"`
	AllowSendingWithoutReply bool  `json:"allow_sending_without_reply,omitempty"`
}

// Parse modes.
const (
	ParseModeHTML = "HTML"
	ParseModeNone = ""
)

// SendMessageParams is sendMessage.
type SendMessageParams struct {
	ChatID              int64                 `json:"chat_id"`
	MessageThreadID     int64                 `json:"message_thread_id,omitempty"`
	Text                string                `json:"text"`
	ParseMode           string                `json:"parse_mode,omitempty"`
	LinkPreviewOptions  *LinkPreviewOptions   `json:"link_preview_options,omitempty"`
	DisableNotification bool                  `json:"disable_notification,omitempty"`
	ReplyParameters     *ReplyParameters      `json:"reply_parameters,omitempty"`
	ReplyMarkup         *InlineKeyboardMarkup `json:"reply_markup,omitempty"`
	MessageEffectID     string                `json:"message_effect_id,omitempty"`
	// PlainFallback opts in to one plain-text resend of the visible text when
	// Telegram refuses the markup ("can't parse entities").
	PlainFallback bool `json:"-"`
}

// EditMessageTextParams is editMessageText.
type EditMessageTextParams struct {
	ChatID             int64                 `json:"chat_id"`
	MessageID          int64                 `json:"message_id"`
	Text               string                `json:"text"`
	ParseMode          string                `json:"parse_mode,omitempty"`
	Entities           []MessageEntity       `json:"entities,omitempty"`
	LinkPreviewOptions *LinkPreviewOptions   `json:"link_preview_options,omitempty"`
	ReplyMarkup        *InlineKeyboardMarkup `json:"reply_markup,omitempty"`
	PlainFallback      bool                  `json:"-"`
}

// EditMessageCaptionParams is editMessageCaption.
type EditMessageCaptionParams struct {
	ChatID      int64                 `json:"chat_id"`
	MessageID   int64                 `json:"message_id"`
	Caption     string                `json:"caption"`
	ParseMode   string                `json:"parse_mode,omitempty"`
	ReplyMarkup *InlineKeyboardMarkup `json:"reply_markup,omitempty"`
}

// EditMessageReplyMarkupParams is editMessageReplyMarkup; a nil ReplyMarkup
// removes the keyboard.
type EditMessageReplyMarkupParams struct {
	ChatID      int64                 `json:"chat_id"`
	MessageID   int64                 `json:"message_id"`
	ReplyMarkup *InlineKeyboardMarkup `json:"reply_markup,omitempty"`
}

// Edited is an edit's outcome. NotModified means Telegram already showed
// exactly this content: a no-op success. Message is nil when NotModified.
type Edited struct {
	Message     *Message
	NotModified bool
}

// GetUpdatesParams is getUpdates; Timeout is the long-poll wait in seconds.
type GetUpdatesParams struct {
	Offset         int64    `json:"offset,omitempty"`
	Limit          int      `json:"limit,omitempty"`
	Timeout        int      `json:"timeout,omitempty"`
	AllowedUpdates []string `json:"allowed_updates,omitempty"`
}

// AnswerCallbackQueryParams is answerCallbackQuery.
type AnswerCallbackQueryParams struct {
	CallbackQueryID string `json:"callback_query_id"`
	Text            string `json:"text,omitempty"`
	ShowAlert       bool   `json:"show_alert,omitempty"`
}

// SetMyCommandsParams is setMyCommands.
type SetMyCommandsParams struct {
	Commands     []BotCommand     `json:"commands"`
	Scope        *BotCommandScope `json:"scope,omitempty"`
	LanguageCode string           `json:"language_code,omitempty"`
}

// CreateForumTopicParams is createForumTopic.
type CreateForumTopicParams struct {
	ChatID            int64  `json:"chat_id"`
	Name              string `json:"name"`
	IconColor         int    `json:"icon_color,omitempty"`
	IconCustomEmojiID string `json:"icon_custom_emoji_id,omitempty"`
}

// EditForumTopicParams is editForumTopic.
type EditForumTopicParams struct {
	ChatID            int64   `json:"chat_id"`
	MessageThreadID   int64   `json:"message_thread_id"`
	Name              string  `json:"name,omitempty"`
	IconCustomEmojiID *string `json:"icon_custom_emoji_id,omitempty"`
}

// TopicIcon is one of Telegram's free forum topic icon stickers.
type TopicIcon struct {
	Emoji         string `json:"emoji"`
	CustomEmojiID string `json:"custom_emoji_id"`
}

// apiResponse is Telegram's envelope.
type apiResponse struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	ErrorCode   int             `json:"error_code"`
	Description string          `json:"description"`
	Parameters  *struct {
		RetryAfter      json.Number `json:"retry_after"`
		MigrateToChatID int64       `json:"migrate_to_chat_id"`
	} `json:"parameters"`
}
