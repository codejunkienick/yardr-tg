package tg

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
)

// InputFile is a file to send: exactly one of an existing FileID, a URL
// Telegram fetches itself, or an upload (Name and Open). Open is a function,
// not a reader, so a plain-text fallback can send the file a second time;
// the caller checks the path policy before handing one in.
type InputFile struct {
	FileID string
	URL    string
	Name   string
	Open   func() (io.ReadCloser, error)
}

// FileBytes is an upload of in-memory data.
func FileBytes(name string, data []byte) InputFile {
	return InputFile{Name: name, Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil }}
}

func (f InputFile) check(method, what string) error {
	set := 0
	for _, ok := range []bool{f.FileID != "", f.URL != "", f.Open != nil} {
		if ok {
			set++
		}
	}
	if set != 1 {
		return &ValidationError{Method: method, Reason: what + " needs exactly one of file id, url and upload"}
	}
	if f.Open != nil && (f.Name == "" || strings.ContainsAny(f.Name, "\"\r\n/\\")) {
		return &ValidationError{Method: method, Reason: what + " upload name is empty or holds a quote, newline or slash"}
	}
	return nil
}

// reference is the JSON value naming the file: its id or URL, or the
// attach:// name of a multipart part.
func (f InputFile) reference(attach string) string {
	switch {
	case f.FileID != "":
		return f.FileID
	case f.URL != "":
		return f.URL
	}
	return "attach://" + attach
}

// Media kinds and their methods and fields.
const (
	KindPhoto     = "photo"
	KindVideo     = "video"
	KindDocument  = "document"
	KindVoice     = "voice"
	KindVideoNote = "video_note"
)

var mediaMethods = map[string]string{
	KindPhoto: "sendPhoto", KindVideo: "sendVideo", KindDocument: "sendDocument",
	KindVoice: "sendVoice", KindVideoNote: "sendVideoNote",
}

// SendMediaParams is one sendPhoto/Video/Document/Voice/VideoNote call.
type SendMediaParams struct {
	ChatID              int64
	MessageThreadID     int64
	File                InputFile
	Caption             string // not allowed for a video note
	ParseMode           string
	DisableNotification bool
	HasSpoiler          bool
	ReplyParameters     *ReplyParameters
	ReplyMarkup         *InlineKeyboardMarkup
	// PlainFallback opts in to one resend with the caption's visible text
	// when Telegram refuses its markup.
	PlainFallback bool
}

// SendPhoto sends a picture.
func (c *Client) SendPhoto(ctx context.Context, p SendMediaParams) (*Message, error) {
	return c.sendMedia(ctx, KindPhoto, p)
}

// SendVideo sends a video.
func (c *Client) SendVideo(ctx context.Context, p SendMediaParams) (*Message, error) {
	return c.sendMedia(ctx, KindVideo, p)
}

// SendDocument sends a file as a document.
func (c *Client) SendDocument(ctx context.Context, p SendMediaParams) (*Message, error) {
	return c.sendMedia(ctx, KindDocument, p)
}

// SendVoice sends a voice note.
func (c *Client) SendVoice(ctx context.Context, p SendMediaParams) (*Message, error) {
	return c.sendMedia(ctx, KindVoice, p)
}

// SendVideoNote sends a round video note; it carries no caption.
func (c *Client) SendVideoNote(ctx context.Context, p SendMediaParams) (*Message, error) {
	return c.sendMedia(ctx, KindVideoNote, p)
}

func (c *Client) sendMedia(ctx context.Context, kind string, p SendMediaParams) (*Message, error) {
	method := mediaMethods[kind]
	if err := p.File.check(method, kind); err != nil {
		return nil, err
	}
	if kind == KindVideoNote && p.Caption != "" {
		return nil, &ValidationError{Method: method, Reason: "a video note carries no caption"}
	}
	if p.HasSpoiler && kind != KindPhoto && kind != KindVideo {
		return nil, &ValidationError{Method: method, Reason: "has_spoiler requires photo or video"}
	}
	if err := checkKeyboard(method, p.ReplyMarkup); err != nil {
		return nil, err
	}
	var m Message
	once := func(caption, parseMode string) error {
		m = Message{}
		fields := map[string]any{
			"chat_id":              p.ChatID,
			"message_thread_id":    nonZero(p.MessageThreadID),
			"caption":              nonEmpty(caption),
			"parse_mode":           nonEmpty(parseMode),
			"disable_notification": p.DisableNotification,
			"has_spoiler":          p.HasSpoiler,
			"reply_parameters":     p.ReplyParameters,
			"reply_markup":         p.ReplyMarkup,
		}
		// An upload goes as the form part named for the field itself.
		var files []part
		if p.File.Open != nil {
			files = []part{{field: kind, file: p.File}}
		} else {
			fields[kind] = p.File.reference("")
		}
		return c.sendFields(ctx, method, fields, files, &m)
	}
	reason, err := plainFallback(method, p.PlainFallback, p.ParseMode, p.Caption,
		func() error { return once(p.Caption, p.ParseMode) },
		func(plain string) error { return once(plain, ParseModeNone) })
	if err != nil {
		return nil, err
	}
	m.FormatFallback = reason
	return &m, nil
}

// InputMedia is one album or editMessageMedia item: photo, video or document.
type InputMedia struct {
	Type       string
	File       InputFile
	Caption    string
	ParseMode  string
	HasSpoiler bool `json:"has_spoiler,omitempty"` // photo and video album items only
}

type inputMediaJSON struct {
	Type       string `json:"type"`
	Media      string `json:"media"`
	Caption    string `json:"caption,omitempty"`
	ParseMode  string `json:"parse_mode,omitempty"`
	HasSpoiler bool   `json:"has_spoiler,omitempty"`
}

// EditMessageMediaParams is editMessageMedia.
type EditMessageMediaParams struct {
	ChatID        int64
	MessageID     int64
	Media         InputMedia
	PlainFallback bool
	ReplyMarkup   *InlineKeyboardMarkup
}

// EditMessageMedia replaces a message's media, caption and keyboard; "message
// is not modified" is a NotModified success.
func (c *Client) EditMessageMedia(ctx context.Context, p EditMessageMediaParams) (*Edited, error) {
	const method = "editMessageMedia"
	if p.Media.Type != KindPhoto && p.Media.Type != KindVideo && p.Media.Type != KindDocument {
		return nil, &ValidationError{Method: method, Reason: "media type is not photo, video or document"}
	}
	if p.Media.HasSpoiler && p.Media.Type != KindPhoto && p.Media.Type != KindVideo {
		return nil, &ValidationError{Method: method, Reason: "has_spoiler requires photo or video"}
	}
	if err := p.Media.File.check(method, "media"); err != nil {
		return nil, err
	}
	if err := checkKeyboard(method, p.ReplyMarkup); err != nil {
		return nil, err
	}
	var e *Edited
	once := func(caption, parseMode string) error {
		const attach = "file0"
		item := inputMediaJSON{
			Type:       p.Media.Type,
			Media:      p.Media.File.reference(attach),
			Caption:    caption,
			ParseMode:  parseMode,
			HasSpoiler: p.Media.HasSpoiler,
		}
		fields := map[string]any{
			"chat_id":      p.ChatID,
			"message_id":   p.MessageID,
			"media":        item,
			"reply_markup": p.ReplyMarkup,
		}
		var files []part
		if p.Media.File.Open != nil {
			files = []part{{field: attach, file: p.Media.File}}
		}
		var raw json.RawMessage
		err := c.sendFields(ctx, method, fields, files, &raw)
		e, err = c.decodeEdit(method, raw, err)
		return err
	}
	reason, err := plainFallback(method, p.PlainFallback, p.Media.ParseMode, p.Media.Caption,
		func() error { return once(p.Media.Caption, p.Media.ParseMode) },
		func(plain string) error { return once(plain, ParseModeNone) })
	if err != nil {
		return nil, err
	}
	if reason != "" && e.Message != nil {
		e.Message.FormatFallback = reason
	}
	return e, nil
}

// SendMediaGroupParams is sendMediaGroup: 2-10 items.
type SendMediaGroupParams struct {
	ChatID              int64
	MessageThreadID     int64
	Media               []InputMedia
	DisableNotification bool
	ReplyParameters     *ReplyParameters
}

// SendMediaGroup sends an album; uploads go as attach://fileN parts.
func (c *Client) SendMediaGroup(ctx context.Context, p SendMediaGroupParams) ([]Message, error) {
	const method = "sendMediaGroup"
	if n := len(p.Media); n < 2 || n > 10 {
		return nil, &ValidationError{Method: method, Reason: fmt.Sprintf("an album holds 2 to 10 items, not %d", n)}
	}
	items := make([]inputMediaJSON, len(p.Media))
	var files []part
	for i, m := range p.Media {
		what := fmt.Sprintf("album item %d", i+1)
		if m.HasSpoiler && m.Type != KindPhoto && m.Type != KindVideo {
			return nil, &ValidationError{Method: method, Reason: what + " has_spoiler requires photo or video"}
		}
		if m.Type != KindPhoto && m.Type != KindVideo && m.Type != KindDocument {
			return nil, &ValidationError{Method: method, Reason: what + " type is not photo, video or document"}
		}
		if err := m.File.check(method, what); err != nil {
			return nil, err
		}
		attach := fmt.Sprintf("file%d", i)
		items[i] = inputMediaJSON{Type: m.Type, Media: m.File.reference(attach), Caption: m.Caption, ParseMode: m.ParseMode, HasSpoiler: m.HasSpoiler}
		if m.File.Open != nil {
			files = append(files, part{field: attach, file: m.File})
		}
	}
	fields := map[string]any{
		"chat_id":              p.ChatID,
		"message_thread_id":    nonZero(p.MessageThreadID),
		"media":                items,
		"disable_notification": p.DisableNotification,
		"reply_parameters":     p.ReplyParameters,
	}
	var out []Message
	if err := c.sendFields(ctx, method, fields, files, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// nonZero and nonEmpty turn a zero value into nil so it is left out.
func nonZero(n int64) any {
	if n == 0 {
		return nil
	}
	return n
}

func nonEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// sendFields posts fields as JSON, or as a multipart form when files holds
// uploads. Nil and false fields are left out.
func (c *Client) sendFields(ctx context.Context, method string, fields map[string]any, files []part, out any) error {
	clean := map[string]any{}
	for k, v := range fields {
		if isAbsent(v) {
			continue
		}
		clean[k] = v
	}
	if len(files) == 0 {
		return c.post(ctx, method, clean, out)
	}
	f := &form{files: files, fields: map[string]string{}}
	for k, v := range clean {
		if s, ok := v.(string); ok {
			f.fields[k] = s
			continue
		}
		b, err := json.Marshal(v)
		if err != nil {
			return &ValidationError{Method: method, Reason: "field " + k + " does not encode as JSON"}
		}
		f.fields[k] = string(b)
	}
	return c.send(ctx, method, 0, &payload{form: f}, out)
}

func isAbsent(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case bool:
		return !x
	case *ReplyParameters:
		return x == nil
	case *InlineKeyboardMarkup:
		return x == nil
	}
	return false
}

// part is one uploaded file in a multipart form.
type part struct {
	field string
	file  InputFile
}

// form is a multipart body streamed from its files as the transport reads.
type form struct {
	fields   map[string]string
	files    []part
	boundary string
}

func (f *form) contentType() string { return "multipart/form-data; boundary=" + f.boundary }

// stream opens every file first (an unreadable file fails before anything
// is sent), then writes the form through a pipe. finish stops the writer
// and closes the files once the request is over.
func (f *form) stream(method string) (io.Reader, func(), error) {
	readers := make([]io.ReadCloser, 0, len(f.files))
	closeAll := func() {
		for _, r := range readers {
			r.Close()
		}
	}
	for i, p := range f.files {
		r, err := p.file.Open()
		if err != nil {
			closeAll()
			return nil, nil, &ValidationError{Method: method, Reason: fmt.Sprintf("upload %d could not be opened", i+1)}
		}
		readers = append(readers, r)
	}
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	f.boundary = mw.Boundary()
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := f.write(mw, readers)
		if err == nil {
			err = mw.Close()
		}
		pw.CloseWithError(err)
	}()
	var finished atomic.Bool
	finish := func() {
		if finished.Swap(true) {
			return
		}
		pr.CloseWithError(errors.New("request finished"))
		<-done
		closeAll()
	}
	return pr, finish, nil
}

func (f *form) write(mw *multipart.Writer, readers []io.ReadCloser) error {
	keys := make([]string, 0, len(f.fields))
	for k := range f.fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if err := mw.WriteField(k, f.fields[k]); err != nil {
			return err
		}
	}
	for i, p := range f.files {
		w, err := mw.CreateFormFile(p.field, p.file.Name)
		if err != nil {
			return err
		}
		if _, err := io.Copy(w, readers[i]); err != nil {
			return err
		}
	}
	return nil
}

var filePathRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.-]+)*$`)

// DownloadFile copies the file at a getFile path into w, refusing more than
// maxBytes. It returns the bytes written.
func (c *Client) DownloadFile(ctx context.Context, filePath string, w io.Writer, maxBytes int64) (int64, error) {
	const method = "downloadFile"
	if !filePathRE.MatchString(filePath) || path.Clean(filePath) != filePath || strings.HasPrefix(filePath, "..") {
		return 0, &ValidationError{Method: method, Reason: "file_path is not a plain relative Telegram path"}
	}
	if maxBytes <= 0 {
		return 0, &ValidationError{Method: method, Reason: "size cap must be positive"}
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	url := strings.TrimRight(c.BaseURL, "/") + "/file/bot" + c.Token + "/" + filePath
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, &DeliveryError{Kind: ErrNotSent, Method: method, Err: c.redact(err)}
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return 0, &DeliveryError{Kind: ErrNotSent, Method: method, Err: c.redact(err)}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, c.decode(method, false, true, resp, nil)
	}
	if resp.ContentLength > maxBytes {
		return 0, &ValidationError{Method: method, Reason: fmt.Sprintf("file is %d bytes, over the %d cap", resp.ContentLength, maxBytes)}
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, maxBytes+1))
	if n > maxBytes {
		return n, &ValidationError{Method: method, Reason: fmt.Sprintf("file is over the %d-byte cap", maxBytes)}
	}
	if err != nil {
		return n, &DeliveryError{Kind: ErrNotSent, Method: method, Err: c.redact(err)}
	}
	return n, nil
}
