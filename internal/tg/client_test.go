package tg

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"
)

const testToken = "123456:AAH-secret_token-value"

// recorded is one request the fake Bot API saw.
type recorded struct {
	Method string
	JSON   map[string]any
	Fields map[string]string
	Files  map[string]string // part name -> "filename:content"
}

// fakeAPI is a Bot API stand-in: answer picks the reply for each request.
type fakeAPI struct {
	t      *testing.T
	mu     sync.Mutex
	calls  []recorded
	answer func(r recorded, w http.ResponseWriter)
}

func newFake(t *testing.T, answer func(r recorded, w http.ResponseWriter)) (*fakeAPI, *Client) {
	f := &fakeAPI{t: t, answer: answer}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c := New(testToken)
	c.BaseURL = srv.URL
	c.HTTP = srv.Client()
	c.RequestTimeout = 5 * time.Second
	return f, c
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	prefix := "/bot" + testToken + "/"
	if !strings.HasPrefix(req.URL.Path, prefix) {
		f.t.Errorf("path %q lacks the bot prefix", req.URL.Path)
		http.NotFound(w, req)
		return
	}
	r := recorded{Method: strings.TrimPrefix(req.URL.Path, prefix)}
	ct, params, _ := mime.ParseMediaType(req.Header.Get("Content-Type"))
	switch ct {
	case "application/json":
		if err := json.NewDecoder(req.Body).Decode(&r.JSON); err != nil {
			f.t.Errorf("%s body: %v", r.Method, err)
		}
	case "multipart/form-data":
		r.Fields, r.Files = map[string]string{}, map[string]string{}
		mr := multipart.NewReader(req.Body, params["boundary"])
		for {
			p, err := mr.NextPart()
			if err != nil {
				break
			}
			b, _ := io.ReadAll(p)
			if p.FileName() != "" {
				r.Files[p.FormName()] = p.FileName() + ":" + string(b)
			} else {
				r.Fields[p.FormName()] = string(b)
			}
		}
	default:
		f.t.Errorf("%s content type %q", r.Method, ct)
	}
	f.mu.Lock()
	f.calls = append(f.calls, r)
	f.mu.Unlock()
	f.answer(r, w)
}

func (f *fakeAPI) seen() []recorded {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recorded(nil), f.calls...)
}

func reply(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	io.WriteString(w, body)
}

func okMessage(id int) string {
	return fmt.Sprintf(`{"ok":true,"result":{"message_id":%d,"chat":{"id":42,"type":"private"},"date":1,"new_field":{"x":1}}}`, id)
}

func refusal(code int, desc string) string {
	return fmt.Sprintf(`{"ok":false,"error_code":%d,"description":%q}`, code, desc)
}

func TestSendMessagePostsJSONAndDecodesForwardCompatibly(t *testing.T) {
	f, c := newFake(t, func(r recorded, w http.ResponseWriter) { reply(w, 200, okMessage(7)) })
	m, err := c.SendMessage(context.Background(), SendMessageParams{
		ChatID: 42, MessageThreadID: 3, Text: "<b>hi</b>", ParseMode: ParseModeHTML,
		LinkPreviewOptions: &LinkPreviewOptions{IsDisabled: true},
		ReplyMarkup:        &InlineKeyboardMarkup{InlineKeyboard: [][]InlineKeyboardButton{{{Text: "Yes", CallbackData: "ask:1"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if m.MessageID != 7 || m.Chat.ID != 42 || m.FormatFallback != "" || !strings.Contains(string(m.Raw), "new_field") {
		t.Fatalf("message %+v", m)
	}
	got := f.seen()[0]
	if got.Method != "sendMessage" || got.JSON["chat_id"] != 42.0 || got.JSON["message_thread_id"] != 3.0 ||
		got.JSON["parse_mode"] != "HTML" || got.JSON["text"] != "<b>hi</b>" {
		t.Fatalf("request %+v", got)
	}
	kb := got.JSON["reply_markup"].(map[string]any)["inline_keyboard"].([]any)[0].([]any)[0].(map[string]any)
	if kb["callback_data"] != "ask:1" || kb["url"] != nil {
		t.Fatalf("keyboard %+v", kb)
	}
	if _, ok := got.JSON["PlainFallback"]; ok {
		t.Fatal("client-only option leaked into the request")
	}
}

func TestEveryMethodHitsItsEndpoint(t *testing.T) {
	f, c := newFake(t, func(r recorded, w http.ResponseWriter) {
		switch r.Method {
		case "getMe":
			reply(w, 200, `{"ok":true,"result":{"id":9,"is_bot":true,"first_name":"B","has_topics_enabled":true}}`)
		case "getFile":
			reply(w, 200, `{"ok":true,"result":{"file_id":"F","file_unique_id":"U","file_path":"photos/file_1.jpg"}}`)
		case "createForumTopic":
			reply(w, 200, `{"ok":true,"result":{"message_thread_id":55,"name":"ops","icon_color":1}}`)
		case "editMessageReplyMarkup":
			reply(w, 200, okMessage(5))
		default:
			reply(w, 200, `{"ok":true,"result":true}`)
		}
	})
	ctx := context.Background()
	me, err := c.GetMe(ctx)
	if err != nil || me.ID != 9 || !me.HasTopicsEnabled {
		t.Fatalf("getMe %+v %v", me, err)
	}
	file, err := c.GetFile(ctx, "F")
	if err != nil || file.FilePath != "photos/file_1.jpg" {
		t.Fatalf("getFile %+v %v", file, err)
	}
	topic, err := c.CreateForumTopic(ctx, CreateForumTopicParams{ChatID: 42, Name: "ops"})
	if err != nil || topic.MessageThreadID != 55 {
		t.Fatalf("createForumTopic %+v %v", topic, err)
	}
	e, err := c.EditMessageReplyMarkup(ctx, EditMessageReplyMarkupParams{ChatID: 42, MessageID: 5})
	if err != nil || e.Message == nil || e.Message.MessageID != 5 {
		t.Fatalf("editMessageReplyMarkup %+v %v", e, err)
	}
	icon := ""
	for _, err := range []error{
		c.DeleteMessage(ctx, 42, 5),
		c.SetMessageReaction(ctx, 42, 5, EmojiReaction("👀")),
		c.SetMessageReaction(ctx, 42, 6),
		c.PinChatMessage(ctx, 42, 5, true),
		c.UnpinChatMessage(ctx, 42, 5),
		c.SendChatAction(ctx, 42, 3, "typing"),
		c.SendMessageDraft(ctx, SendMessageDraftParams{ChatID: 42, DraftID: 4, MessageThreadID: 3, CanStop: true}),
		c.SendRichMessageDraft(ctx, SendRichMessageDraftParams{ChatID: 42, DraftID: 4, RichMessage: json.RawMessage(`{"blocks":[]}`), CanStop: true}),
		c.AnswerCallbackQuery(ctx, AnswerCallbackQueryParams{CallbackQueryID: "q", Text: "ok"}),
		c.SetMyCommands(ctx, SetMyCommandsParams{Commands: []BotCommand{{Command: "yard", Description: "Yard"}}}),
		c.EditForumTopic(ctx, EditForumTopicParams{ChatID: 42, MessageThreadID: 55, Name: "ops2", IconCustomEmojiID: &icon}),
		c.DeleteForumTopic(ctx, 42, 55),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"getMe", "getFile", "createForumTopic", "editMessageReplyMarkup", "deleteMessage",
		"setMessageReaction", "setMessageReaction", "pinChatMessage", "unpinChatMessage", "sendChatAction", "sendMessageDraft", "sendRichMessageDraft",
		"answerCallbackQuery", "setMyCommands", "editForumTopic", "deleteForumTopic"}
	calls := f.seen()
	for i, m := range want {
		if calls[i].Method != m {
			t.Fatalf("call %d = %s, want %s", i, calls[i].Method, m)
		}
	}
	if r := calls[5].JSON["reaction"].([]any)[0].(map[string]any); r["type"] != "emoji" || r["emoji"] != "👀" {
		t.Fatalf("reaction %+v", r)
	}
	if r, ok := calls[6].JSON["reaction"].([]any); !ok || len(r) != 0 {
		t.Fatalf("clearing reaction sent %+v", calls[6].JSON)
	}
	if calls[7].JSON["disable_notification"] != true || calls[9].JSON["action"] != "typing" {
		t.Fatalf("pin/action %+v %+v", calls[7].JSON, calls[9].JSON)
	}
	if d := calls[10].JSON; d["text"] != "" || d["can_stop"] != true || d["draft_id"] != 4.0 || d["message_thread_id"] != 3.0 {
		t.Fatalf("draft %+v", d) // an empty text is sent, not dropped
	}
	if v, ok := calls[14].JSON["icon_custom_emoji_id"]; !ok || v != "" {
		t.Fatalf("editForumTopic must send an explicit empty icon to clear it: %+v", calls[14].JSON)
	}
	var ve *ValidationError
	if d := calls[11].JSON; d["can_stop"] != true || d["rich_message"] == nil || !errors.As(c.SendRichMessageDraft(ctx, SendRichMessageDraftParams{ChatID: 42}), &ve) {
		t.Fatalf("rich draft %+v", d)
	}
	if d := calls[15].JSON; d["chat_id"] != 42.0 || d["message_thread_id"] != 55.0 {
		t.Fatalf("deleteForumTopic %+v", d)
	}
	if _, ok := calls[3].JSON["reply_markup"]; ok {
		t.Fatalf("removing a keyboard sent one: %+v", calls[3].JSON)
	}
}

func TestZeroClientRefusesRedirects(t *testing.T) { // a redirect would carry the token elsewhere
	if f := (&Client{}).httpClient().CheckRedirect; f == nil || f(nil, nil) != http.ErrUseLastResponse {
		t.Fatal("a Client without HTTP follows redirects")
	}
}

func TestGetUpdatesLongPollOutlastsTheRequestTimeout(t *testing.T) {
	f, c := newFake(t, func(r recorded, w http.ResponseWriter) {
		time.Sleep(300 * time.Millisecond)
		reply(w, 200, `{"ok":true,"result":[{"update_id":10,"message":{"message_id":1,"chat":{"id":42,"type":"private"},"date":1,"text":"hi"}},{"update_id":11,"some_future_kind":{}},{"update_id":12,"message":{"message_id":"s3cr3t"}}]}`)
	})
	c.RequestTimeout = 100 * time.Millisecond
	ups, err := c.GetUpdates(context.Background(), GetUpdatesParams{Offset: 10, Timeout: 1, AllowedUpdates: []string{"message"}})
	must0(t, err)
	if len(ups) != 3 || ups[0].Message.Text != "hi" || ups[1].UpdateID != 11 || !strings.Contains(string(ups[1].Raw), "some_future_kind") {
		t.Fatalf("updates %+v", ups)
	}
	if bad := ups[2]; bad.UpdateID != 12 || bad.DecodeErr == nil || bad.Message != nil || strings.Contains(bad.DecodeErr.Error(), "s3cr3t") {
		t.Fatalf("undecodable update %+v", bad)
	}
	if got := f.seen()[0].JSON; got["offset"] != 10.0 || got["timeout"] != 1.0 {
		t.Fatalf("getUpdates body %+v", got)
	}
	if _, err := c.GetUpdates(context.Background(), GetUpdatesParams{Timeout: -1}); err == nil {
		t.Fatal("negative timeout accepted")
	}
}

func TestMediaUploadsGoMultipartAndReferencesGoJSON(t *testing.T) {
	f, c := newFake(t, func(r recorded, w http.ResponseWriter) { reply(w, 200, okMessage(8)) })
	ctx := context.Background()
	kb := &InlineKeyboardMarkup{InlineKeyboard: [][]InlineKeyboardButton{{{Text: "Open", URL: "https://x.y"}}}}
	if _, err := c.SendPhoto(ctx, SendMediaParams{ChatID: 42, MessageThreadID: 3, File: FileBytes("a.png", []byte("PNG")),
		Caption: "<b>cap</b>", ParseMode: ParseModeHTML, DisableNotification: true, HasSpoiler: true, ReplyMarkup: kb}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SendDocument(ctx, SendMediaParams{ChatID: 42, File: InputFile{FileID: "DOC"}}); err != nil {
		t.Fatal(err)
	}
	for i, send := range []func(context.Context, SendMediaParams) (*Message, error){c.SendVideo, c.SendVoice, c.SendVideoNote} {
		if _, err := send(ctx, SendMediaParams{ChatID: 42, File: InputFile{URL: "https://x.y/f"}, HasSpoiler: i == 0}); err != nil {
			t.Fatal(err)
		}
	}
	calls := f.seen()
	up := calls[0]
	if up.Method != "sendPhoto" || up.Files["photo"] != "a.png:PNG" || up.Fields["chat_id"] != "42" ||
		up.Fields["message_thread_id"] != "3" || up.Fields["caption"] != "<b>cap</b>" || up.Fields["parse_mode"] != "HTML" ||
		up.Fields["disable_notification"] != "true" || up.Fields["has_spoiler"] != "true" ||
		!strings.Contains(up.Fields["reply_markup"], `"url":"https://x.y"`) {
		t.Fatalf("upload %+v", up)
	}
	if _, ok := up.Fields["photo"]; ok {
		t.Fatal("upload also sent a photo reference field")
	}
	if calls[1].JSON["document"] != "DOC" || calls[1].Method != "sendDocument" {
		t.Fatalf("by id %+v", calls[1])
	}
	for i, field := range []string{"video", "voice", "video_note"} {
		if calls[2+i].JSON[field] != "https://x.y/f" {
			t.Fatalf("%s by url %+v", field, calls[2+i])
		}
	}
	if calls[2].JSON["has_spoiler"] != true {
		t.Fatalf("video spoiler %+v", calls[2])
	}
	for _, p := range []SendMediaParams{
		{ChatID: 42, File: InputFile{}},
		{ChatID: 42, File: InputFile{FileID: "A", URL: "https://b"}},
		{ChatID: 42, File: InputFile{Name: "a\"b", Open: FileBytes("x", nil).Open}},
		{ChatID: 42, File: InputFile{Name: "x", Open: func() (io.ReadCloser, error) { return nil, errors.New("gone") }}},
	} {
		var ve *ValidationError
		if _, err := c.SendPhoto(ctx, p); !errors.As(err, &ve) {
			t.Fatalf("bad file %+v: %v", p.File, err)
		}
	}
	var ve *ValidationError
	if _, err := c.SendVideoNote(ctx, SendMediaParams{ChatID: 42, File: InputFile{FileID: "V"}, Caption: "no"}); !errors.As(err, &ve) {
		t.Fatalf("video note caption: %v", err)
	}
	for _, send := range []func(context.Context, SendMediaParams) (*Message, error){c.SendDocument, c.SendVoice, c.SendVideoNote} {
		p := SendMediaParams{ChatID: 42, File: InputFile{FileID: "F"}, HasSpoiler: true}
		if _, err := send(ctx, p); !errors.As(err, &ve) || !strings.Contains(ve.Reason, "has_spoiler") {
			t.Fatalf("unsupported media spoiler: %v", err)
		}
	}
	if n := len(f.seen()); n != 5 {
		t.Fatalf("refused sends reached Telegram: %d calls", n)
	}
}

func TestMediaGroupAttachesUploadsByName(t *testing.T) {
	f, c := newFake(t, func(r recorded, w http.ResponseWriter) {
		reply(w, 200, `{"ok":true,"result":[{"message_id":1,"chat":{"id":42,"type":"private"},"date":1,"media_group_id":"g"},{"message_id":2,"chat":{"id":42,"type":"private"},"date":1,"media_group_id":"g"}]}`)
	})
	msgs, err := c.SendMediaGroup(context.Background(), SendMediaGroupParams{ChatID: 42, MessageThreadID: 3, Media: []InputMedia{
		{Type: KindPhoto, File: FileBytes("1.png", []byte("one")), Caption: "<i>album</i>", ParseMode: ParseModeHTML, HasSpoiler: true},
		{Type: KindVideo, File: InputFile{FileID: "EXISTING"}, HasSpoiler: true},
		{Type: KindDocument, File: FileBytes("3.pdf", []byte("three"))},
	}})
	if err != nil || len(msgs) != 2 || msgs[1].MediaGroupID != "g" {
		t.Fatalf("album %+v %v", msgs, err)
	}
	r := f.seen()[0]
	if r.Method != "sendMediaGroup" || r.Files["file0"] != "1.png:one" || r.Files["file2"] != "3.pdf:three" || len(r.Files) != 2 {
		t.Fatalf("album parts %+v", r.Files)
	}
	var media []map[string]any
	must0(t, json.Unmarshal([]byte(r.Fields["media"]), &media))
	if media[0]["media"] != "attach://file0" || media[1]["media"] != "EXISTING" || media[2]["media"] != "attach://file2" ||
		media[0]["caption"] != "<i>album</i>" || media[2]["type"] != "document" ||
		media[0]["has_spoiler"] != true || media[1]["has_spoiler"] != true || media[2]["has_spoiler"] != nil {
		t.Fatalf("media %+v", media)
	}
	var ve *ValidationError
	if _, err := c.SendMediaGroup(context.Background(), SendMediaGroupParams{ChatID: 42, Media: media1()}); !errors.As(err, &ve) {
		t.Fatalf("one-item album: %v", err)
	}
	bad := append(media1(), InputMedia{Type: "voice", File: InputFile{FileID: "x"}})
	if _, err := c.SendMediaGroup(context.Background(), SendMediaGroupParams{ChatID: 42, Media: bad}); !errors.As(err, &ve) {
		t.Fatalf("voice in album: %v", err)
	}
	bad[0].Type, bad[1].Type, bad[1].HasSpoiler = KindDocument, KindDocument, true
	if _, err := c.SendMediaGroup(context.Background(), SendMediaGroupParams{ChatID: 42, Media: bad}); !errors.As(err, &ve) ||
		!strings.Contains(ve.Reason, "album item 2 has_spoiler") {
		t.Fatalf("document spoiler in album: %v", err)
	}
	if n := len(f.seen()); n != 1 {
		t.Fatalf("refused albums reached Telegram: %d calls", n)
	}
}

func media1() []InputMedia { return []InputMedia{{Type: KindPhoto, File: InputFile{FileID: "a"}}} }

func TestEditMessageMedia(t *testing.T) {
	var nextBody []string
	f, c := newFake(t, func(r recorded, w http.ResponseWriter) {
		body := okMessage(7)
		if len(nextBody) > 0 {
			body, nextBody = nextBody[0], nextBody[1:]
		}
		reply(w, map[bool]int{true: 200, false: 400}[strings.Contains(body, `"ok":true`)], body)
	})
	ctx, kb := context.Background(), &InlineKeyboardMarkup{InlineKeyboard: [][]InlineKeyboardButton{{{Text: "Next", CallbackData: "act:1:n"}}}}
	e, err := c.EditMessageMedia(ctx, EditMessageMediaParams{ChatID: 42, MessageID: 7, ReplyMarkup: kb,
		Media: InputMedia{Type: KindPhoto, File: FileBytes("p.png", []byte("PNG")), Caption: "<b>v2</b>", ParseMode: ParseModeHTML}})
	var media, fb map[string]string
	r := f.seen()[0]
	_ = json.Unmarshal([]byte(r.Fields["media"]), &media)
	if err != nil || e.NotModified || e.Message == nil || e.Message.MessageID != 7 || r.Method != "editMessageMedia" ||
		r.Files["file0"] != "p.png:PNG" || r.Fields["chat_id"] != "42" || r.Fields["message_id"] != "7" ||
		media["type"] != KindPhoto || media["media"] != "attach://file0" || media["caption"] != "<b>v2</b>" || media["parse_mode"] != ParseModeHTML ||
		!strings.Contains(r.Fields["reply_markup"], `"callback_data":"act:1:n"`) {
		t.Fatalf("multipart edit: %+v %v %+v %+v", e, err, r, media)
	}
	if _, err := c.EditMessageMedia(ctx, EditMessageMediaParams{ChatID: 42, MessageID: 7, Media: InputMedia{Type: KindDocument, File: InputFile{FileID: "DOC1"}}}); err != nil || f.seen()[1].JSON["message_id"] != float64(7) || f.seen()[1].JSON["media"].(map[string]any)["media"] != "DOC1" {
		t.Fatalf("json edit: %v %+v", err, f.seen()[1].JSON)
	}
	nextBody = []string{refusal(400, "Bad Request: can't parse entities: bad tag"), okMessage(7), refusal(400, "Bad Request: message is not modified")}
	e, err = c.EditMessageMedia(ctx, EditMessageMediaParams{ChatID: 42, MessageID: 7, PlainFallback: true,
		Media: InputMedia{Type: KindPhoto, File: FileBytes("p.png", []byte("PNG")), Caption: "<b>hi</b>", ParseMode: ParseModeHTML}})
	_ = json.Unmarshal([]byte(f.seen()[3].Fields["media"]), &fb)
	if err != nil || e.Message == nil || e.Message.FormatFallback != FallbackParseEntities || fb["caption"] != "hi" || fb["parse_mode"] != "" || f.seen()[3].Files["file0"] != "p.png:PNG" {
		t.Fatalf("fallback: %+v %v %+v", e, err, fb)
	}
	if e, err := c.EditMessageMedia(ctx, EditMessageMediaParams{ChatID: 42, MessageID: 7, Media: InputMedia{Type: KindVideo, File: InputFile{URL: "https://x.y/v.mp4"}}}); err != nil || !e.NotModified || e.Message != nil {
		t.Fatalf("not modified: %+v %v", e, err)
	}
	for _, kind := range []string{KindPhoto, KindVideo} {
		at := len(f.seen())
		if _, err := c.EditMessageMedia(ctx, EditMessageMediaParams{ChatID: 42, MessageID: 7,
			Media: InputMedia{Type: kind, File: InputFile{FileID: "F"}, HasSpoiler: true}}); err != nil ||
			f.seen()[at].JSON["media"].(map[string]any)["has_spoiler"] != true {
			t.Fatalf("spoiler %s: %v %+v", kind, err, f.seen()[at].JSON)
		}
	}
	before := len(f.seen())
	for _, m := range []InputMedia{{Type: KindVoice, File: InputFile{FileID: "v"}}, {Type: KindVideoNote, File: InputFile{FileID: "v"}}, {Type: KindPhoto}, {Type: KindDocument, File: InputFile{FileID: "d"}, HasSpoiler: true}} {
		var ve *ValidationError
		if _, err := c.EditMessageMedia(ctx, EditMessageMediaParams{ChatID: 42, MessageID: 7, Media: m}); !errors.As(err, &ve) {
			t.Fatalf("refusal %+v: %v", m, err)
		}
	}
	if len(f.seen()) != before {
		t.Fatal("refused editMessageMedia reached Telegram")
	}
}

func TestCallbackDataOver64BytesIsRefusedBeforeSending(t *testing.T) {
	f, c := newFake(t, func(r recorded, w http.ResponseWriter) { reply(w, 200, okMessage(1)) })
	ctx := context.Background()
	kb := func(data string) *InlineKeyboardMarkup {
		return &InlineKeyboardMarkup{InlineKeyboard: [][]InlineKeyboardButton{{{Text: "a", CallbackData: "ok"}}, {{Text: "b", CallbackData: "ok"}, {Text: "c", CallbackData: data}}}}
	}
	if _, err := c.SendMessage(ctx, SendMessageParams{ChatID: 1, Text: "x", ReplyMarkup: kb(strings.Repeat("x", 64))}); err != nil {
		t.Fatalf("64 bytes refused: %v", err)
	}
	secret := strings.Repeat("€", 22) // 22 characters, 66 bytes
	for name, call := range map[string]func() error{
		"sendMessage": func() error {
			_, err := c.SendMessage(ctx, SendMessageParams{ChatID: 1, Text: "x", ReplyMarkup: kb(strings.Repeat("y", 65))})
			return err
		},
		"editMessageText": func() error {
			_, err := c.EditMessageText(ctx, EditMessageTextParams{ChatID: 1, MessageID: 2, Text: "x", ReplyMarkup: kb(secret)})
			return err
		},
		"editMessageReplyMarkup": func() error {
			_, err := c.EditMessageReplyMarkup(ctx, EditMessageReplyMarkupParams{ChatID: 1, MessageID: 2, ReplyMarkup: kb(secret)})
			return err
		},
		"sendPhoto": func() error {
			_, err := c.SendPhoto(ctx, SendMediaParams{ChatID: 1, File: InputFile{FileID: "p"}, ReplyMarkup: kb(secret)})
			return err
		},
	} {
		err := call()
		var ve *ValidationError
		if !errors.As(err, &ve) || ve.Method != name || !strings.Contains(err.Error(), "row 2 column 2") {
			t.Fatalf("%s: %v", name, err)
		}
		if strings.Contains(err.Error(), "€") || strings.Contains(err.Error(), "yyy") {
			t.Fatalf("%s refusal echoes the data: %v", name, err)
		}
	}
	for _, b := range []InlineKeyboardButton{{Text: "", CallbackData: "x"}, {Text: "t"}, {Text: "t", CallbackData: "x", URL: "https://a"},
		{Text: "t", URL: "https://a", WebApp: &WebAppInfo{URL: "https://b"}}} {
		_, err := c.SendMessage(ctx, SendMessageParams{ChatID: 1, Text: "x", ReplyMarkup: &InlineKeyboardMarkup{InlineKeyboard: [][]InlineKeyboardButton{{b}}}})
		if err == nil {
			t.Fatalf("button %+v accepted", b)
		}
	}
	if n := len(f.seen()); n != 1 {
		t.Fatalf("refused keyboards reached Telegram: %d calls", n)
	}
}

func TestConflict409IsTheSentinel(t *testing.T) {
	_, c := newFake(t, func(r recorded, w http.ResponseWriter) {
		reply(w, 409, refusal(409, "Conflict: terminated by other getUpdates request"))
	})
	_, err := c.GetUpdates(context.Background(), GetUpdatesParams{})
	if !errors.Is(err, ErrConflict409) {
		t.Fatalf("got %v", err)
	}
	var a *APIError
	if !errors.As(err, &a) || a.Code != 409 || IsNotSent(err) || IsUnconfirmed(err) {
		t.Fatalf("409 shape %#v", err)
	}
	if errors.Is(&APIError{Code: 400}, ErrConflict409) {
		t.Fatal("400 matched the conflict sentinel")
	}
}

func TestRateLimitParsesRetryAfter(t *testing.T) {
	bodies := []string{
		`{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 7","parameters":{"retry_after":7}}`,
		`{"ok":false,"error_code":429,"description":"Too Many Requests"}`,
		`{"ok":false,"error_code":429,"description":"x","parameters":{"retry_after":"soon"}}`,
		`<html>slow down</html>`,
	}
	var n atomic.Int32
	_, c := newFake(t, func(r recorded, w http.ResponseWriter) { reply(w, 429, bodies[n.Add(1)-1]) })
	for i, want := range []time.Duration{7 * time.Second, time.Second, time.Second, time.Second} {
		_, err := c.SendMessage(context.Background(), SendMessageParams{ChatID: 1, Text: "x"})
		var rl *RateLimitError
		if !errors.As(err, &rl) || rl.RetryAfter != want || rl.Method != "sendMessage" || rl.Description == "" {
			t.Fatalf("body %d: %+v", i, rl)
		}
	}
}

func TestMessageNotModifiedIsANoOpSuccess(t *testing.T) {
	f, c := newFake(t, func(r recorded, w http.ResponseWriter) {
		reply(w, 400, refusal(400, "Bad Request: message is not modified: specified new message content and reply markup are exactly the same"))
	})
	ctx := context.Background()
	e, err := c.EditMessageText(ctx, EditMessageTextParams{ChatID: 1, MessageID: 2, Text: "same"})
	if err != nil || !e.NotModified || e.Message != nil {
		t.Fatalf("editMessageText %+v %v", e, err)
	}
	e, err = c.EditMessageReplyMarkup(ctx, EditMessageReplyMarkupParams{ChatID: 1, MessageID: 2})
	if err != nil || !e.NotModified {
		t.Fatalf("editMessageReplyMarkup %+v %v", e, err)
	}
	// Not an edit: the same words stay an error.
	if _, err := c.SendMessage(ctx, SendMessageParams{ChatID: 1, Text: "x"}); !IsNotModified(err) {
		t.Fatalf("sendMessage %v", err)
	}
	if len(f.seen()) != 3 {
		t.Fatal("not-modified was retried")
	}
}

func TestParseEntitiesFallsBackToPlainOnceWhenOptedIn(t *testing.T) {
	parse := refusal(400, "Bad Request: can't parse entities: Unsupported start tag \"x\" at byte offset 0")
	var (
		mu      sync.Mutex
		pending []string
	)
	queue := func(bodies ...string) { mu.Lock(); pending = bodies; mu.Unlock() }
	f, c := newFake(t, func(r recorded, w http.ResponseWriter) {
		mu.Lock()
		body := pending[0]
		pending = pending[1:]
		mu.Unlock()
		reply(w, map[bool]int{true: 200, false: 400}[strings.Contains(body, `"ok":true`)], body)
	})
	ctx := context.Background()
	html := "<b>Tom &amp; Jerry</b> &lt;3"

	queue(parse, okMessage(9))
	m, err := c.SendMessage(ctx, SendMessageParams{ChatID: 1, Text: html, ParseMode: ParseModeHTML, PlainFallback: true,
		ReplyMarkup: &InlineKeyboardMarkup{InlineKeyboard: [][]InlineKeyboardButton{{{Text: "k", CallbackData: "d"}}}}})
	if err != nil || m.MessageID != 9 || m.FormatFallback != FallbackParseEntities {
		t.Fatalf("fallback %+v %v", m, err)
	}
	calls := f.seen()
	if len(calls) != 2 || calls[1].JSON["text"] != "Tom & Jerry <3" || calls[1].JSON["parse_mode"] != nil ||
		calls[1].JSON["reply_markup"] == nil {
		t.Fatalf("plain resend %+v", calls[1].JSON)
	}

	// Without the opt-in the refusal stands; with it, a second refusal is not retried again.
	queue(parse)
	if _, err := c.SendMessage(ctx, SendMessageParams{ChatID: 1, Text: html, ParseMode: ParseModeHTML}); !IsParseEntities(err) {
		t.Fatalf("no opt-in: %v", err)
	}
	queue(parse, refusal(400, "Bad Request: chat not found"))
	if _, err := c.SendMessage(ctx, SendMessageParams{ChatID: 1, Text: html, ParseMode: ParseModeHTML, PlainFallback: true}); err == nil || IsParseEntities(err) {
		t.Fatalf("second refusal: %v", err)
	}
	if n := len(f.seen()); n != 5 {
		t.Fatalf("calls %d, want 5", n)
	}

	// An edit and a captioned upload fall back the same way; the file goes again.
	queue(parse, okMessage(10), parse, okMessage(11))
	e, err := c.EditMessageText(ctx, EditMessageTextParams{ChatID: 1, MessageID: 10, Text: html, ParseMode: ParseModeHTML, PlainFallback: true})
	if err != nil || e.Message.FormatFallback != FallbackParseEntities {
		t.Fatalf("edit fallback %+v %v", e, err)
	}
	p, err := c.SendPhoto(ctx, SendMediaParams{ChatID: 1, File: FileBytes("a.png", []byte("PNG")), Caption: html, ParseMode: ParseModeHTML, PlainFallback: true})
	if err != nil || p.FormatFallback != FallbackParseEntities {
		t.Fatalf("caption fallback %+v %v", p, err)
	}
	calls = f.seen()
	if last := calls[len(calls)-1]; last.Fields["caption"] != "Tom & Jerry <3" || last.Fields["parse_mode"] != "" || last.Files["photo"] != "a.png:PNG" {
		t.Fatalf("caption resend %+v", last)
	}
	queue(parse, okMessage(12)) // HTML that does not validate falls back with its tags stripped
	if _, err := c.SendMessage(ctx, SendMessageParams{ChatID: 1, Text: "<b>Tom <x>&amp;</b> Jerry", ParseMode: ParseModeHTML, PlainFallback: true}); err != nil || f.seen()[len(f.seen())-1].JSON["text"] != "Tom & Jerry" {
		t.Fatalf("invalid HTML fallback: %v", err)
	}
}

// unreachable is a loopback address nothing listens on.
func unreachable(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must0(t, err)
	addr := l.Addr().String()
	l.Close()
	return "http://" + addr
}

func TestDialFailureIsNotSentAndNeverShowsTheToken(t *testing.T) {
	c := New(testToken)
	c.BaseURL = unreachable(t)
	c.RequestTimeout = 2 * time.Second
	_, err := c.SendMessage(context.Background(), SendMessageParams{ChatID: 1, Text: "x"})
	if !IsNotSent(err) || IsUnconfirmed(err) {
		t.Fatalf("dial failure %v", err)
	}
	var op *net.OpError
	if !errors.As(err, &op) {
		t.Fatalf("cause lost: %#v", err)
	}
	assertNoToken(t, err)
	// A context already done sends nothing either.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.SendMessage(ctx, SendMessageParams{ChatID: 1, Text: "x"}); !IsNotSent(err) || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled %v", err)
	}
}

func assertNoToken(t *testing.T, err error) {
	t.Helper()
	secret := testToken[strings.IndexByte(testToken, ':')+1:]
	for _, s := range []string{err.Error(), fmt.Sprintf("%v", err), fmt.Sprintf("%+v", err), fmt.Sprintf("%q", err)} {
		if strings.Contains(s, secret) || strings.Contains(s, "/bot") {
			t.Fatalf("error shows the token or path: %s", s)
		}
	}
}

// hangingServer serves handler with a short request timeout.
func hangingServer(t *testing.T, handler http.HandlerFunc) *Client {
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c := New(testToken)
	c.BaseURL = srv.URL
	c.HTTP = srv.Client()
	c.RequestTimeout = 300 * time.Millisecond
	return c
}

func TestTimeoutAfterTheRequestWasWrittenIsUnconfirmed(t *testing.T) {
	release := make(chan struct{})
	c := hangingServer(t, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		<-release
	})
	t.Cleanup(func() { close(release) }) // runs before the server's Close
	_, err := c.SendMessage(context.Background(), SendMessageParams{ChatID: 1, Text: "x"})
	if !IsUnconfirmed(err) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("hang after write: %v", err)
	}
	assertNoToken(t, err)
	c.UploadTimeout = c.RequestTimeout
	_, err = c.SendPhoto(context.Background(), SendMediaParams{ChatID: 1, File: FileBytes("a.png", []byte("PNG"))})
	if !IsUnconfirmed(err) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("multipart hang after write: %v", err)
	}
	// A read-only call that times out is always safe to retry.
	if _, err := c.GetMe(context.Background()); !IsNotSent(err) {
		t.Fatalf("getMe hang: %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestMultipartUsesAnIndependentDeadline(t *testing.T) {
	_, c := newFake(t, func(_ recorded, w http.ResponseWriter) { reply(w, 200, okMessage(1)) })
	transport := c.HTTP.Transport
	c.HTTP.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		want := 30 * time.Second
		if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
			want = 90 * time.Second
		}
		deadline, ok := r.Context().Deadline()
		if remaining := time.Until(deadline); !ok || remaining > want || remaining < want-time.Second {
			t.Errorf("%s deadline remaining %v, want about %v", r.Header.Get("Content-Type"), remaining, want)
		}
		return transport.RoundTrip(r)
	})
	c.RequestTimeout = 0 // exercise both defaults
	ctx := context.Background()
	if _, err := c.SendPhoto(ctx, SendMediaParams{ChatID: 1, File: FileBytes("a.png", []byte("PNG"))}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SendPhoto(ctx, SendMediaParams{ChatID: 1, File: InputFile{FileID: "id"}}); err != nil {
		t.Fatal(err)
	}
}

func TestDroppedConnectionAfterTheRequestIsUnconfirmed(t *testing.T) {
	c := hangingServer(t, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			conn.Close()
		}
	})
	err := c.DeleteMessage(context.Background(), 1, 2)
	if !IsUnconfirmed(err) {
		t.Fatalf("dropped after write: %v", err)
	}
	assertNoToken(t, err)
}

func TestServerErrorsAndUnreadableAnswersAreUnconfirmed(t *testing.T) {
	answers := []struct {
		status int
		body   string
	}{
		{500, refusal(500, "Internal Server Error")},
		{502, "<html>bad gateway</html>"},
		{200, "not json at all"},
		{200, `{"ok":true,"result":"not a message"}`},
		{200, `{}`},
	}
	var n atomic.Int32
	_, c := newFake(t, func(r recorded, w http.ResponseWriter) {
		a := answers[n.Add(1)-1]
		reply(w, a.status, a.body)
	})
	for i := range answers {
		_, err := c.SendMessage(context.Background(), SendMessageParams{ChatID: 1, Text: "x"})
		if !IsUnconfirmed(err) {
			t.Fatalf("answer %d: %v", i, err)
		}
		if strings.Contains(err.Error(), "not json") || strings.Contains(err.Error(), "bad gateway") {
			t.Fatalf("answer %d error echoes the body: %v", i, err)
		}
	}
	// Pre-write 503 with unreadable body stays NotSent; unreadable 429 is a RateLimitError.
	badBody := func(code int) *Client {
		cl := New(testToken)
		cl.HTTP = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(iotest.ErrReader(io.ErrUnexpectedEOF))}, nil
		})}
		return cl
	}
	if _, err := badBody(503).SendMessage(context.Background(), SendMessageParams{ChatID: 1, Text: "x"}); !IsNotSent(err) {
		t.Fatalf("pre-write unreadable 503: %v", err)
	}
	var rl *RateLimitError
	if _, err := badBody(429).SendMessage(context.Background(), SendMessageParams{ChatID: 1, Text: "x"}); !errors.As(err, &rl) || rl.RetryAfter != time.Second {
		t.Fatalf("unreadable 429: %v", err)
	}
}

func TestTelegramRefusalsAreAPIErrorsWithTheTokenScrubbed(t *testing.T) {
	_, c := newFake(t, func(r recorded, w http.ResponseWriter) {
		reply(w, 401, refusal(401, "Unauthorized: bad token "+testToken))
	})
	_, err := c.SendMessage(context.Background(), SendMessageParams{ChatID: 1, Text: "x"})
	var a *APIError
	if !errors.As(err, &a) || a.Code != 401 || IsNotSent(err) || IsUnconfirmed(err) {
		t.Fatalf("401 %v", err)
	}
	assertNoToken(t, err)
}

func TestReactionsOnOneMessageAreSerialized(t *testing.T) {
	var (
		mu       sync.Mutex
		inFlight = map[float64]int{}
		maxSeen  = map[float64]int{}
		otherIn  = make(chan struct{})
		once     sync.Once
	)
	_, c := newFake(t, func(r recorded, w http.ResponseWriter) {
		id := r.JSON["message_id"].(float64)
		mu.Lock()
		inFlight[id]++
		if inFlight[id] > maxSeen[id] {
			maxSeen[id] = inFlight[id]
		}
		mu.Unlock()
		if id == 2 {
			once.Do(func() { close(otherIn) })
		}
		if id == 1 {
			// Another message's reaction gets through while this one is held.
			select {
			case <-otherIn:
			case <-time.After(2 * time.Second):
				t.Error("message 2 waited behind message 1")
			}
		}
		time.Sleep(5 * time.Millisecond)
		mu.Lock()
		inFlight[id]--
		mu.Unlock()
		reply(w, 200, `{"ok":true,"result":true}`)
	})
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			msg := int64(1)
			if i%4 == 3 {
				msg = 2
			}
			if err := c.SetMessageReaction(context.Background(), 42, msg, EmojiReaction("👌")); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	if maxSeen[1] != 1 || maxSeen[2] != 1 {
		t.Fatalf("concurrent reactions per message: %v", maxSeen)
	}
	c.reactions.mu.Lock()
	left := len(c.reactions.m)
	c.reactions.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d message locks left behind", left)
	}
}

func TestReactionWaitHonoursTheContext(t *testing.T) {
	_, c := newFake(t, func(r recorded, w http.ResponseWriter) { reply(w, 200, `{"ok":true,"result":true}`) })
	unlock, err := c.reactions.lock(context.Background(), callKey{42, 1})
	must0(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := c.SetMessageReaction(ctx, 42, 1, EmojiReaction("👀")); !IsNotSent(err) {
		t.Fatalf("waiting reaction: %v", err)
	}
	unlock()
	must0(t, c.SetMessageReaction(context.Background(), 42, 1, EmojiReaction("👀")))
}

func TestDownloadFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/file/bot" + testToken + "/photos/file_1.jpg":
			io.WriteString(w, "JPEGDATA")
		default:
			reply(w, 404, refusal(404, "Not Found"))
		}
	}))
	t.Cleanup(srv.Close)
	c := New(testToken)
	c.BaseURL, c.HTTP = srv.URL, srv.Client()
	var b strings.Builder
	n, err := c.DownloadFile(context.Background(), "photos/file_1.jpg", &b, 100)
	if err != nil || n != 8 || b.String() != "JPEGDATA" {
		t.Fatalf("download %d %q %v", n, b.String(), err)
	}
	var ve *ValidationError
	if _, err := c.DownloadFile(context.Background(), "photos/file_1.jpg", io.Discard, 4); !errors.As(err, &ve) {
		t.Fatalf("over cap: %v", err)
	}
	for _, p := range []string{"", "../x", "a/../../b", "/etc/passwd", "a//b", "a b", "a/./b"} {
		if _, err := c.DownloadFile(context.Background(), p, io.Discard, 100); !errors.As(err, &ve) {
			t.Fatalf("path %q: %v", p, err)
		}
	}
	var a *APIError
	_, err = c.DownloadFile(context.Background(), "photos/missing.jpg", io.Discard, 100)
	if !errors.As(err, &a) || a.Code != 404 {
		t.Fatalf("missing: %v", err)
	}
	assertNoToken(t, err)
	c.BaseURL = unreachable(t)
	if _, err := c.DownloadFile(context.Background(), "photos/file_1.jpg", io.Discard, 100); !IsNotSent(err) {
		t.Fatalf("unreachable download: %v", err)
	}
	assertNoToken(t, err)
}

func TestWidgetPassthroughSizeGuardAndSettings(t *testing.T) {
	f, c := newFake(t, func(r recorded, w http.ResponseWriter) {
		if r.Method == "sendWidget" {
			reply(w, 200, okMessage(8))
			return
		}
		reply(w, 200, `{"ok":true,"result":true}`)
	})
	ctx := context.Background()
	m, err := c.SendWidget(ctx, SendWidgetParams{ChatID: 42, MessageThreadID: 3, HTML: "<b>hi</b>", Width: 300, AllowQueries: true, PublicData: map[string]any{"n": 1}})
	if err != nil || m.MessageID != 8 {
		t.Fatalf("sendWidget %+v %v", m, err)
	}
	must0(t, c.SetMySettings(ctx, true))
	seen := f.seen()
	if j := seen[0].JSON; j["html"] != "<b>hi</b>" || j["message_thread_id"] != 3.0 || j["allow_queries"] != true || j["public_data"].(map[string]any)["n"] != 1.0 {
		t.Fatalf("sendWidget body %v", j)
	}
	if seen[1].Method != "setMySettings" || seen[1].JSON["has_topic_sidebar"] != true {
		t.Fatalf("setMySettings %+v", seen[1])
	}
	noise := make([]byte, 5000) // incompressible: over the zipped limit, under the raw one
	rand.New(rand.NewSource(1)).Read(noise)
	for name, html := range map[string]string{"raw": strings.Repeat("a", MaxWidgetHTML+1), "zipped": string(noise)} {
		var ve *ValidationError
		if _, err := c.SendWidget(ctx, SendWidgetParams{ChatID: 42, HTML: html}); !errors.As(err, &ve) {
			t.Fatalf("%s: oversize html accepted: %v", name, err)
		}
	}
	if len(f.seen()) != 2 {
		t.Fatal("oversize html reached Telegram")
	}
	// Over the zipped limit at default compression, under it at maximum.
	rng, rows := rand.New(rand.NewSource(1)), new(strings.Builder)
	for i := 0; i < 1231; i++ {
		fmt.Fprintf(rows, "<p class='c%d'>row %d</p>", rng.Intn(2), rng.Intn(10000))
	}
	var dflt bytes.Buffer
	zw := zlib.NewWriter(&dflt)
	_, _ = zw.Write([]byte(rows.String()))
	_ = zw.Close()
	if dflt.Len() <= MaxWidgetHTMLZipped || CheckWidgetHTML(rows.String()) != nil {
		t.Fatalf("max-compression boundary: default %d bytes, check %v", dflt.Len(), CheckWidgetHTML(rows.String()))
	}
	var u Update
	if err := json.Unmarshal([]byte(`{"update_id":5,"widget_query":{"id":"w1","from":{"id":7},"data":{"k":1}}}`), &u); err != nil ||
		u.WidgetQuery == nil || u.WidgetQuery.ID != "w1" || u.WidgetQuery.From.ID != 7 {
		t.Fatalf("widget_query decode %+v %v", u.WidgetQuery, err)
	}
}

func TestSendPollPostsPollJSON(t *testing.T) {
	f, c := newFake(t, func(r recorded, w http.ResponseWriter) { reply(w, 200, okMessage(9)) })
	correct := 1
	m, err := c.SendPoll(context.Background(), SendPollParams{ChatID: 42, Question: "Ship?",
		Options: []InputPollOption{{Text: "Yes"}, {Text: "No"}}, Type: PollQuiz, CorrectOptionID: &correct,
		Explanation: "why", MessageEffectID: "5104841245755180586"})
	r := f.seen()[0]
	opts := r.JSON["options"].([]any)
	if err != nil || m.MessageID != 9 || r.Method != "sendPoll" || r.JSON["question"] != "Ship?" ||
		len(opts) != 2 || opts[1].(map[string]any)["text"] != "No" || r.JSON["type"] != "quiz" ||
		r.JSON["correct_option_id"] != 1.0 || r.JSON["explanation"] != "why" ||
		r.JSON["is_anonymous"] != false || r.JSON["message_effect_id"] != "5104841245755180586" {
		t.Fatalf("sendPoll %+v %v %v", m, err, r.JSON)
	}
}

func TestSendRichMessagePassthroughAndGuard(t *testing.T) {
	f, c := newFake(t, func(r recorded, w http.ResponseWriter) { reply(w, 200, okMessage(9)) })
	rich := json.RawMessage(`{"blocks":[{"type":"table","future":1}]}`)
	m, err := c.SendRichMessage(context.Background(), SendRichMessageParams{ChatID: 42, MessageThreadID: 3, RichMessage: rich, ProtectContent: true})
	j := f.seen()[0].JSON
	if err != nil || m.MessageID != 9 || j["message_thread_id"] != 3.0 || j["protect_content"] != true ||
		j["rich_message"].(map[string]any)["blocks"].([]any)[0].(map[string]any)["future"] != 1.0 {
		t.Fatalf("sendRichMessage %+v %v %v", m, err, j)
	}
	for _, bad := range []string{"", "null", "[]", `"x"`, "{"} {
		var ve *ValidationError
		if _, err := c.SendRichMessage(context.Background(), SendRichMessageParams{ChatID: 42, RichMessage: json.RawMessage(bad)}); !errors.As(err, &ve) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
	if len(f.seen()) != 1 {
		t.Fatal("invalid rich_message reached Telegram")
	}
	// Attachments turn the call into a multipart form with attach:// parts.
	m, err = c.SendRichMessage(context.Background(), SendRichMessageParams{ChatID: 42, MessageThreadID: 3, RichMessage: json.RawMessage(`{"a":"attach://shot"}`),
		DisableNotification: true, MessageEffectID: "E1", Attachments: []RichAttachment{{Name: "shot", File: FileBytes("s.png", []byte("PNG"))}}})
	r := f.seen()[1]
	if err != nil || m.MessageID != 9 || r.Files["shot"] != "s.png:PNG" || r.Fields["chat_id"] != "42" || r.Fields["message_thread_id"] != "3" ||
		r.Fields["rich_message"] != `{"a":"attach://shot"}` || r.Fields["disable_notification"] != "true" || r.Fields["message_effect_id"] != "E1" {
		t.Fatalf("multipart rich %+v %v %+v", m, err, r)
	}
	var ve *ValidationError
	if _, err := c.SendRichMessage(context.Background(), SendRichMessageParams{ChatID: 42, RichMessage: rich, Attachments: []RichAttachment{{Name: "x", File: InputFile{FileID: "f"}}}}); !errors.As(err, &ve) || len(f.seen()) != 2 {
		t.Fatalf("non-upload attachment: %v", err)
	}
}

func must0(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
