// Package tg is the bridge's native Telegram Bot API client: one pooled
// net/http client, typed Telegram verdicts, a pre-send/post-send delivery
// classifier, and Telegram HTML measuring, validation, splitting and
// Markdown rendering. It spawns nothing and imports no other internal
// package; path and delivery policy stay with the caller.
package tg

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// DefaultBaseURL is the public Bot API.
const DefaultBaseURL = "https://api.telegram.org"

// MaxResponseBytes caps a Bot API answer read into memory.
const MaxResponseBytes = 16 << 20

// FallbackParseEntities is Message.FormatFallback after a plain resend.
const FallbackParseEntities = "telegram_cannot_parse_entities"

// Client calls the Bot API. Set fields before first use; it is then safe
// for concurrent use.
type Client struct {
	// BaseURL is the API root (DefaultBaseURL, an httptest server, a proxy).
	BaseURL string
	// Token is the bot token. It goes into request paths only: every error
	// this package returns has it removed.
	Token string
	// HTTP sends the requests. It must not set Timeout, which would cut long
	// polls short; deadlines come from the call timeouts and the context.
	HTTP *http.Client
	// RequestTimeout bounds one call; getUpdates adds its long-poll timeout.
	RequestTimeout time.Duration
	// UploadTimeout bounds one multipart upload. Zero uses 90 seconds.
	UploadTimeout time.Duration

	reactions keyedMutex
	posts     keyedMutex
}

// New returns a client for token against the public API with a pooled
// keep-alive HTTP/2 transport.
func New(token string) *Client {
	return &Client{BaseURL: DefaultBaseURL, Token: token, HTTP: NewHTTPClient(), RequestTimeout: 30 * time.Second}
}

// NewHTTPClient is the pooled client New uses: HTTP/2 where offered,
// keep-alive, environment proxies, and no redirects (a redirect would carry
// the token-bearing path to another host).
func NewHTTPClient() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ForceAttemptHTTP2 = true
	t.MaxIdleConns = 16
	t.MaxIdleConnsPerHost = 8
	t.IdleConnTimeout = 90 * time.Second
	t.TLSHandshakeTimeout = 10 * time.Second
	t.ResponseHeaderTimeout = 0 // long polls hold the header back
	t.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	return &http.Client{
		Transport:     t,
		CheckRedirect: refuseRedirect,
	}
}

// readOnly calls never change Telegram state: any failure is safe to retry.
var readOnly = map[string]bool{"getMe": true, "getUpdates": true, "getFile": true, "downloadFile": true}

func (c *Client) endpoint(method string) string {
	return strings.TrimRight(c.BaseURL, "/") + "/bot" + c.Token + "/" + method
}

func (c *Client) timeout() time.Duration {
	if c.RequestTimeout > 0 {
		return c.RequestTimeout
	}
	return 30 * time.Second
}

// noRedirects is httpClient's default when HTTP is nil: never
// http.DefaultClient, which would follow a redirect with the token.
var noRedirects = &http.Client{CheckRedirect: refuseRedirect}

func refuseRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return noRedirects
}

// trackedBody reports once the transport has taken the whole body: from
// then on the complete request may be on the wire.
type trackedBody struct {
	r    io.Reader
	size int64 // -1 when unknown
	n    int64
	done *atomic.Bool
}

func (b *trackedBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	b.n += int64(n)
	if err == io.EOF || (b.size >= 0 && b.n >= b.size) {
		b.done.Store(true)
	}
	return n, err
}

// post sends one Bot API call and decodes its result into out (nil to skip).
func (c *Client) post(ctx context.Context, method string, params any, out any) error {
	body, err := encodeJSON(method, params)
	if err != nil {
		return err
	}
	return c.send(ctx, method, 0, &payload{contentType: "application/json", data: body}, out)
}

// payload is a request body: fixed JSON bytes, or a streamed multipart form.
type payload struct {
	contentType string
	data        []byte
	form        *form
}

func encodeJSON(method string, params any) ([]byte, error) {
	if params == nil {
		return []byte("{}"), nil
	}
	b, err := json.Marshal(params)
	if err != nil {
		return nil, &ValidationError{Method: method, Reason: "parameters do not encode as JSON"}
	}
	return b, nil
}

// send runs one request and classifies its outcome. extra lengthens the
// deadline (getUpdates' long poll).
func (c *Client) send(ctx context.Context, method string, extra time.Duration, p *payload, out any) error {
	mutating := !readOnly[method]
	if err := ctx.Err(); err != nil {
		return &DeliveryError{Kind: ErrNotSent, Method: method, Err: c.redact(err)}
	}
	timeout := c.timeout() + extra
	if p.form != nil {
		timeout = c.UploadTimeout
		if timeout <= 0 {
			timeout = 90 * time.Second
		}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var written atomic.Bool
	trace := &httptrace.ClientTrace{WroteRequest: func(info httptrace.WroteRequestInfo) {
		if info.Err == nil {
			written.Store(true)
		}
	}}
	ctx = httptrace.WithClientTrace(ctx, trace)

	var (
		req    *http.Request
		err    error
		finish = func() {}
	)
	if p.form != nil {
		var r io.Reader
		r, finish, err = p.form.stream(method)
		if err != nil {
			return err
		}
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(method), &trackedBody{r: r, size: -1, done: &written})
		if err == nil {
			req.Header.Set("Content-Type", p.form.contentType())
		}
	} else {
		size := int64(len(p.data))
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(method),
			&trackedBody{r: bytes.NewReader(p.data), size: size, done: &written})
		if err == nil {
			req.ContentLength = size
			req.Header.Set("Content-Type", p.contentType)
			// Lets the transport replay on a pooled connection that died before
			// any byte was written; the shared flag keeps a replay conservative.
			req.GetBody = func() (io.ReadCloser, error) {
				return io.NopCloser(&trackedBody{r: bytes.NewReader(p.data), size: size, done: &written}), nil
			}
		}
	}
	if err != nil {
		finish()
		return &DeliveryError{Kind: ErrNotSent, Method: method, Err: c.redact(err)}
	}
	resp, err := c.httpClient().Do(req)
	finish()
	if err != nil {
		de := c.transportError(method, mutating, written.Load(), err)
		de.Transport = true
		return de
	}
	defer resp.Body.Close()
	return c.decode(method, mutating, written.Load(), resp, out)
}

func (c *Client) transportError(method string, mutating, written bool, err error) *DeliveryError {
	kind := ErrNotSent
	if mutating && written {
		kind = ErrUnconfirmed
	}
	return &DeliveryError{Kind: kind, Method: method, Err: c.redact(err)}
}

// gatewayError is a 5xx verdict: unconfirmed like any written request
// without a usable answer, with the status and redacted text kept.
func (c *Client) gatewayError(method string, mutating, written bool, code int, desc string, cause error) error {
	de := c.transportError(method, mutating, written, cause)
	de.Code, de.Description = code, desc
	return de
}

func (c *Client) decode(method string, mutating, written bool, resp *http.Response, out any) error {
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	readFailed := err != nil
	if err == nil && len(raw) > MaxResponseBytes {
		err = errors.New("response larger than the cap")
	}
	if err != nil {
		if resp.StatusCode == http.StatusTooManyRequests {
			return &RateLimitError{Method: method, RetryAfter: time.Second, Description: "unreadable response body"}
		}
		if resp.StatusCode >= 400 && resp.StatusCode < 500 {
			return &APIError{Method: method, Code: resp.StatusCode, Description: "unreadable response body"}
		}
		if resp.StatusCode >= 500 {
			de := c.transportError(method, mutating, written, err)
			de.Transport = readFailed
			de.Code, de.Description = resp.StatusCode, "unreadable response body"
			return de
		}
		// A request answered at all was written; its verdict is lost.
		de := c.transportError(method, mutating, true, err)
		de.Transport = readFailed
		return de
	}
	var env apiResponse
	if jerr := json.Unmarshal(raw, &env); jerr != nil || (!env.OK && env.ErrorCode == 0 && resp.StatusCode < 300) {
		return c.unenveloped(method, mutating, written, resp.StatusCode, len(raw))
	}
	if env.OK {
		if out == nil {
			return nil
		}
		if err := json.Unmarshal(env.Result, out); err != nil {
			// Telegram did it; we cannot say what it made (a message id).
			return c.transportError(method, mutating, true,
				fmt.Errorf("result of %s does not decode as %T", method, out))
		}
		return nil
	}
	code := env.ErrorCode
	if code == 0 {
		code = resp.StatusCode
	}
	desc := bound(c.scrub(env.Description), 200)
	switch {
	case code == http.StatusTooManyRequests:
		return &RateLimitError{Method: method, RetryAfter: retryAfter(env), Description: desc}
	case code >= 500:
		return c.gatewayError(method, mutating, written, code, desc, fmt.Errorf("telegram %d: %s", code, desc))
	}
	return &APIError{Method: method, Code: code, Description: desc}
}

// unenveloped handles a body that is not Telegram's JSON envelope (a proxy
// page, a truncated answer), naming only the status and size.
func (c *Client) unenveloped(method string, mutating, written bool, status, size int) error {
	err := fmt.Errorf("status %d with a %d-byte body that is not a Bot API response", status, size)
	switch {
	case status < 300:
		return c.transportError(method, mutating, true, err)
	case status == http.StatusTooManyRequests:
		return &RateLimitError{Method: method, RetryAfter: time.Second, Description: err.Error()}
	case status >= 500:
		return c.gatewayError(method, mutating, written, status, err.Error(), err)
	}
	return &APIError{Method: method, Code: status, Description: err.Error()}
}

// retryAfter reads parameters.retry_after; a missing or unusable value waits
// one second rather than retrying at once.
func retryAfter(env apiResponse) time.Duration {
	if env.Parameters != nil {
		if n, err := strconv.ParseInt(string(env.Parameters.RetryAfter), 10, 64); err == nil && n > 0 && n < 86400 {
			return time.Duration(n) * time.Second
		}
	}
	return time.Second
}

func hasDescription(err error, code int, text string) bool {
	var a *APIError
	return errors.As(err, &a) && a.Code == code && strings.Contains(strings.ToLower(a.Description), text)
}

// IsParseEntities reports Telegram refusing a message's markup.
func IsParseEntities(err error) bool { return hasDescription(err, 400, "can't parse entities") }

// IsNotModified reports an edit to the content the message already has.
func IsNotModified(err error) bool { return hasDescription(err, 400, "message is not modified") }

// MaxCallbackDataBytes is Telegram's callback_data cap; MaxCopyTextRunes is
// its copy_text cap.
const (
	MaxCallbackDataBytes = 64
	MaxCopyTextRunes     = 256
)

// checkKeyboard refuses a keyboard Telegram would reject or truncate, naming
// the button by position, never its data.
func checkKeyboard(method string, m *InlineKeyboardMarkup) error {
	if m == nil {
		return nil
	}
	for r, row := range m.InlineKeyboard {
		for col, b := range row {
			where := fmt.Sprintf("button row %d column %d", r+1, col+1)
			set := 0
			for _, has := range []bool{b.CallbackData != "", b.URL != "", b.CopyText != nil, b.WebApp != nil} {
				if has {
					set++
				}
			}
			switch {
			case b.Text == "":
				return &ValidationError{Method: method, Reason: where + " has no text"}
			case set != 1:
				return &ValidationError{Method: method, Reason: where + " needs exactly one of callback_data, url, copy_text and web_app"}
			case len(b.CallbackData) > MaxCallbackDataBytes:
				return &ValidationError{Method: method,
					Reason: fmt.Sprintf("%s callback_data is %d bytes, over %d", where, len(b.CallbackData), MaxCallbackDataBytes)}
			case b.CopyText != nil && (utf8.RuneCountInString(b.CopyText.Text) < 1 || utf8.RuneCountInString(b.CopyText.Text) > MaxCopyTextRunes):
				return &ValidationError{Method: method,
					Reason: fmt.Sprintf("%s copy_text is %d characters, want 1 to %d", where, utf8.RuneCountInString(b.CopyText.Text), MaxCopyTextRunes)}
			}
		}
	}
	return nil
}

// plainFallback runs send once; when Telegram refuses the HTML markup and
// the caller opted in, it runs resend once with the visible text, or with
// tags stripped from HTML that does not validate.
func plainFallback(method string, optIn bool, parseMode, text string, send func() error, resend func(plain string) error) (string, error) {
	err := send()
	if err == nil || !optIn || parseMode != ParseModeHTML || !IsParseEntities(err) {
		return "", err
	}
	plain, verr := VisibleText(text)
	if verr != nil {
		plain = html.UnescapeString(htmlTagRE.ReplaceAllString(text, ""))
	}
	if strings.TrimSpace(plain) == "" {
		return "", err
	}
	if rerr := resend(plain); rerr != nil {
		return "", rerr
	}
	return FallbackParseEntities, nil
}

// GetMe returns the bot's own user.
func (c *Client) GetMe(ctx context.Context) (*User, error) {
	var u User
	if err := c.post(ctx, "getMe", nil, &u); err != nil {
		return nil, err
	}
	return &u, nil
}

// GetUpdates long-polls for updates; p.Timeout seconds extend the deadline.
func (c *Client) GetUpdates(ctx context.Context, p GetUpdatesParams) ([]Update, error) {
	if p.Timeout < 0 {
		return nil, &ValidationError{Method: "getUpdates", Reason: "timeout is negative"}
	}
	body, err := encodeJSON("getUpdates", p)
	if err != nil {
		return nil, err
	}
	var raws []json.RawMessage
	extra := time.Duration(p.Timeout) * time.Second
	if err := c.send(ctx, "getUpdates", extra, &payload{contentType: "application/json", data: body}, &raws); err != nil {
		return nil, err
	}
	// One update this package cannot decode must not stall the batch:
	// it comes back with its id and DecodeErr, for the caller to skip.
	out := make([]Update, len(raws))
	for i, raw := range raws {
		if err := json.Unmarshal(raw, &out[i]); err != nil {
			var id struct {
				UpdateID *int64 `json:"update_id"`
			}
			if json.Unmarshal(raw, &id) != nil || id.UpdateID == nil {
				return nil, fmt.Errorf("tg: getUpdates: update %d has no readable update_id", i)
			}
			out[i] = Update{UpdateID: *id.UpdateID, Raw: raw,
				DecodeErr: fmt.Errorf("tg: update %d: %s", *id.UpdateID, decodeWhere(err))}
		}
	}
	return out, nil
}

// decodeWhere names where an update failed to decode, never what it held.
func decodeWhere(err error) string {
	var typ *json.UnmarshalTypeError
	if errors.As(err, &typ) && typ.Field != "" {
		return "field " + typ.Field + " is not " + typ.Type.String()
	}
	return "undecodable"
}

// SendMessage sends a text message. With p.PlainFallback and HTML refused by
// Telegram, it resends the visible text once and sets FormatFallback.
func (c *Client) SendMessage(ctx context.Context, p SendMessageParams) (*Message, error) {
	if err := checkKeyboard("sendMessage", p.ReplyMarkup); err != nil {
		return nil, err
	}
	var m Message
	reason, err := plainFallback("sendMessage", p.PlainFallback, p.ParseMode, p.Text,
		func() error { return c.post(ctx, "sendMessage", p, &m) },
		func(plain string) error {
			q := p
			q.Text, q.ParseMode = plain, ParseModeNone
			m = Message{}
			return c.post(ctx, "sendMessage", q, &m)
		})
	if err != nil {
		return nil, err
	}
	m.FormatFallback = reason
	return &m, nil
}

// edit decodes an edit result: a Message, or true for an inline message.
func (c *Client) edit(ctx context.Context, method string, params any) (*Edited, error) {
	var raw json.RawMessage
	err := c.post(ctx, method, params, &raw)
	return c.decodeEdit(method, raw, err)
}

func (c *Client) decodeEdit(method string, raw json.RawMessage, err error) (*Edited, error) {
	if IsNotModified(err) {
		return &Edited{NotModified: true}, nil
	}
	if err != nil {
		return nil, err
	}
	if string(raw) == "true" {
		return &Edited{}, nil
	}
	var m Message
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, c.transportError(method, true, true, fmt.Errorf("result of %s does not decode as a message", method))
	}
	return &Edited{Message: &m}, nil
}

// EditMessageText replaces a message's text; "message is not modified" is a
// NotModified success.
func (c *Client) EditMessageText(ctx context.Context, p EditMessageTextParams) (*Edited, error) {
	if err := checkKeyboard("editMessageText", p.ReplyMarkup); err != nil {
		return nil, err
	}
	var e *Edited
	reason, err := plainFallback("editMessageText", p.PlainFallback, p.ParseMode, p.Text,
		func() (err error) { e, err = c.edit(ctx, "editMessageText", p); return err },
		func(plain string) (err error) {
			q := p
			q.Text, q.ParseMode = plain, ParseModeNone
			e, err = c.edit(ctx, "editMessageText", q)
			return err
		})
	if err != nil {
		return nil, err
	}
	if reason != "" && e.Message != nil {
		e.Message.FormatFallback = reason
	}
	return e, nil
}

// EditMessageCaption replaces a media message's caption (and keyboard).
func (c *Client) EditMessageCaption(ctx context.Context, p EditMessageCaptionParams) (*Edited, error) {
	if err := checkKeyboard("editMessageCaption", p.ReplyMarkup); err != nil {
		return nil, err
	}
	return c.edit(ctx, "editMessageCaption", p)
}

// EditMessageReplyMarkup replaces or (nil) removes a message's keyboard.
func (c *Client) EditMessageReplyMarkup(ctx context.Context, p EditMessageReplyMarkupParams) (*Edited, error) {
	if err := checkKeyboard("editMessageReplyMarkup", p.ReplyMarkup); err != nil {
		return nil, err
	}
	return c.edit(ctx, "editMessageReplyMarkup", p)
}

// DeleteMessage deletes one message.
func (c *Client) DeleteMessage(ctx context.Context, chatID, messageID int64) error {
	return c.post(ctx, "deleteMessage", map[string]int64{"chat_id": chatID, "message_id": messageID}, nil)
}

// SetMessageReaction sets (or, with none, clears) the bot's reactions on one
// message. Calls for the same message are serialized in this process, so a
// later reaction never loses a race to an earlier one.
func (c *Client) SetMessageReaction(ctx context.Context, chatID, messageID int64, reactions ...ReactionType) error {
	unlock, err := c.reactions.lock(ctx, callKey{chatID, messageID})
	if err != nil {
		return &DeliveryError{Kind: ErrNotSent, Method: "setMessageReaction", Err: c.redact(err)}
	}
	defer unlock()
	if reactions == nil {
		reactions = []ReactionType{}
	}
	return c.post(ctx, "setMessageReaction", struct {
		ChatID    int64          `json:"chat_id"`
		MessageID int64          `json:"message_id"`
		Reaction  []ReactionType `json:"reaction"`
	}{chatID, messageID, reactions}, nil)
}

// PinChatMessage pins a message.
func (c *Client) PinChatMessage(ctx context.Context, chatID, messageID int64, silent bool) error {
	return c.post(ctx, "pinChatMessage", struct {
		ChatID              int64 `json:"chat_id"`
		MessageID           int64 `json:"message_id"`
		DisableNotification bool  `json:"disable_notification,omitempty"`
	}{chatID, messageID, silent}, nil)
}

// UnpinChatMessage unpins one message.
func (c *Client) UnpinChatMessage(ctx context.Context, chatID, messageID int64) error {
	return c.post(ctx, "unpinChatMessage", map[string]int64{"chat_id": chatID, "message_id": messageID}, nil)
}

// SendChatAction shows a status such as "typing" or "upload_photo".
func (c *Client) SendChatAction(ctx context.Context, chatID, threadID int64, action string) error {
	return c.post(ctx, "sendChatAction", struct {
		ChatID          int64  `json:"chat_id"`
		MessageThreadID int64  `json:"message_thread_id,omitempty"`
		Action          string `json:"action"`
	}{chatID, threadID, action}, nil)
}

// SendMessageDraft shows or refreshes a streaming draft bubble.
func (c *Client) SendMessageDraft(ctx context.Context, p SendMessageDraftParams) error {
	return c.post(ctx, "sendMessageDraft", p, nil)
}

// AnswerCallbackQuery acknowledges a button tap.
func (c *Client) AnswerCallbackQuery(ctx context.Context, p AnswerCallbackQueryParams) error {
	return c.post(ctx, "answerCallbackQuery", p, nil)
}

// GetFile resolves a file id to a downloadable path.
func (c *Client) GetFile(ctx context.Context, fileID string) (*File, error) {
	var f File
	if err := c.post(ctx, "getFile", map[string]string{"file_id": fileID}, &f); err != nil {
		return nil, err
	}
	return &f, nil
}

// SetMyCommands sets the slash menu.
func (c *Client) SetMyCommands(ctx context.Context, p SetMyCommandsParams) error {
	if p.Commands == nil {
		p.Commands = []BotCommand{}
	}
	return c.post(ctx, "setMyCommands", p, nil)
}

// CreateForumTopic creates a topic in a forum chat.
func (c *Client) CreateForumTopic(ctx context.Context, p CreateForumTopicParams) (*ForumTopic, error) {
	var t ForumTopic
	if err := c.post(ctx, "createForumTopic", p, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

// DeleteForumTopic deletes a topic and its messages.
func (c *Client) DeleteForumTopic(ctx context.Context, chatID, messageThreadID int64) error {
	var deleted bool
	if err := c.post(ctx, "deleteForumTopic", map[string]int64{
		"chat_id": chatID, "message_thread_id": messageThreadID,
	}, &deleted); err != nil {
		return err
	}
	if !deleted {
		return errors.New("deleteForumTopic: result did not confirm deletion")
	}
	return nil
}

// EditForumTopic renames a topic or changes its icon.
func (c *Client) EditForumTopic(ctx context.Context, p EditForumTopicParams) error {
	return c.post(ctx, "editForumTopic", p, nil)
}

// GetForumTopicIconStickers lists the stickers allowed as topic icons.
func (c *Client) GetForumTopicIconStickers(ctx context.Context) ([]TopicIcon, error) {
	var icons []TopicIcon
	if err := c.post(ctx, "getForumTopicIconStickers", struct{}{}, &icons); err != nil {
		return nil, err
	}
	return icons, nil
}

// CloseForumTopic closes a topic; ReopenForumTopic reopens it.
func (c *Client) CloseForumTopic(ctx context.Context, chatID, messageThreadID int64) error {
	return c.post(ctx, "closeForumTopic", map[string]int64{"chat_id": chatID, "message_thread_id": messageThreadID}, nil)
}

func (c *Client) ReopenForumTopic(ctx context.Context, chatID, messageThreadID int64) error {
	return c.post(ctx, "reopenForumTopic", map[string]int64{"chat_id": chatID, "message_thread_id": messageThreadID}, nil)
}

// LockThreadPost serializes draft requests and outbound replies on a thread.
// A reply holds the lock until its turn state has been updated.
func (c *Client) LockThreadPost(ctx context.Context, chat, thread int64) (func(), error) {
	return c.posts.lock(ctx, callKey{chat, thread})
}

type callKey struct{ chat, id int64 }

// keyedMutex is one lock per key, dropped when nobody holds or waits.
type keyedMutex struct {
	mu sync.Mutex
	m  map[callKey]*refLock
}

type refLock struct {
	ch   chan struct{} // capacity 1: a token while held
	refs int
}

func (k *keyedMutex) lock(ctx context.Context, key callKey) (func(), error) {
	k.mu.Lock()
	if k.m == nil {
		k.m = map[callKey]*refLock{}
	}
	l := k.m[key]
	if l == nil {
		l = &refLock{ch: make(chan struct{}, 1)}
		k.m[key] = l
	}
	l.refs++
	k.mu.Unlock()
	release := func() {
		k.mu.Lock()
		if l.refs--; l.refs == 0 {
			delete(k.m, key)
		}
		k.mu.Unlock()
	}
	select {
	case l.ch <- struct{}{}:
		return func() { <-l.ch; release() }, nil
	case <-ctx.Done():
		release()
		return nil, ctx.Err()
	}
}
