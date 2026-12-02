package yard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"yardr-tg/internal/config"
)

// HookSecretHeader carries the hook's secret (the yard's hook.verify
// scheme secret).
const HookSecretHeader = "X-Tgbridge-Secret"

// Hook delivery defaults: the Python bridge's YARD_HOOK_TIMEOUT, and a few
// tries on a failure the yard's dedupe on id makes safe to repeat.
const (
	HookTimeout = 20 * time.Second
	HookTries   = 3
	HookWait    = 500 * time.Millisecond
)

// Inbound kinds.
const (
	KindMessage    = "message"
	KindTranscript = "transcript"
	KindAnswer     = "answer"
	KindAction     = "action"
)

var (
	// ErrDropped is the yard answering that it does not hear the sender.
	ErrDropped = errors.New("yard hook: delivery dropped: the sender is not heard")
	// ErrUnconfirmed is a 2xx answer with no positive seq.
	ErrUnconfirmed = errors.New("yard hook: delivery not confirmed")
)

// Inbound is one inbound Telegram entry as the yard's hook takes it
// (yardr-telegram YARDR.md, "Inbound"). Every field is sent, null where
// there is none.
type Inbound struct {
	// ID is the dedupe key: DeliveryID(bot, conversation, message).
	ID           string      `json:"id"`
	Kind         string      `json:"kind"`
	Chat         string      `json:"chat"`
	Conversation string      `json:"conversation"`
	Topic        string      `json:"topic"`
	ThreadID     *int64      `json:"thread_id"`
	MessageID    string      `json:"message_id"`
	ReplyTo      *string     `json:"reply_to"`
	From         InboundFrom `json:"from"`
	Text         string      `json:"text"`
	Forwarded    bool        `json:"forwarded"`
	ReceivedAt   time.Time   `json:"received_at"`
}

// InboundFrom is who wrote an inbound entry.
type InboundFrom struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Conversation is the conversation id of a chat, or of a topic thread in
// it when thread is not 0.
func Conversation(chat, thread int64) string {
	c := strconv.FormatInt(chat, 10)
	if thread != 0 {
		c += ":topic:" + strconv.FormatInt(thread, 10)
	}
	return c
}

// DeliveryID is an inbound entry's id: the bot, the conversation and the
// provider message id, so a relay retried is one delivery to the yard.
func DeliveryID(bot int64, conversation, message string) string {
	return strconv.FormatInt(bot, 10) + ":" + conversation + ":" + message
}

// Hook posts inbound entries to the yard's hook listener.
type Hook struct {
	url    string
	secret string
	http   *http.Client
	tries  int
	wait   time.Duration
}

// NewHook is a sender to url, http://<loopback>:<port>/hooks/<name>, with
// the hook's secret.
func NewHook(url, secret string) (*Hook, error) {
	if !config.ValidHookURL(url) {
		return nil, errors.New("yard hook: hook_url must be http://<loopback>:<port>/hooks/<name>")
	}
	if secret == "" {
		return nil, errors.New("yard hook: no secret")
	}
	return &Hook{
		url:    url,
		secret: secret,
		http: &http.Client{
			Timeout:   HookTimeout,
			Transport: &http.Transport{Proxy: nil, MaxResponseHeaderBytes: 64 << 10},
			// A redirect would carry the secret elsewhere: it is an answer.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		tries: HookTries,
		wait:  HookWait,
	}, nil
}

// hookError is an answer that is worth another try.
type hookError struct{ err error }

func (h *hookError) Error() string { return h.err.Error() }
func (h *hookError) Unwrap() error { return h.err }

// Deliver posts m and returns the seq the yard recorded it as, new or the
// earlier delivery of the same id. A network failure or 5xx is tried again
// up to the hook's tries; anything else is answered at once.
func (h *Hook) Deliver(ctx context.Context, m Inbound) (uint64, error) {
	if m.ID == "" {
		return 0, errors.New("yard hook: delivery has no id")
	}
	m.ReceivedAt = m.ReceivedAt.UTC()
	body, err := json.Marshal(m)
	if err != nil {
		return 0, fmt.Errorf("yard hook: %w", err)
	}
	for try := 1; ; try++ {
		seq, err := h.post(ctx, body)
		var again *hookError
		if err == nil || !errors.As(err, &again) || try == h.tries {
			return seq, err
		}
		t := time.NewTimer(h.wait * time.Duration(try))
		select {
		case <-ctx.Done():
			t.Stop()
			return 0, err
		case <-t.C:
		}
	}
}

func (h *Hook) post(ctx context.Context, body []byte) (uint64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.url, bytes.NewReader(body))
	if err != nil {
		return 0, fmt.Errorf("yard hook: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(HookSecretHeader, h.secret)
	resp, err := h.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, &hookError{errors.New("yard hook: no answer")}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	switch {
	case resp.StatusCode >= 500:
		return 0, &hookError{fmt.Errorf("yard hook: HTTP %d", resp.StatusCode)}
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return 0, fmt.Errorf("yard hook: refused, HTTP %d (yardr hook list shows why)", resp.StatusCode)
	case err != nil:
		return 0, &hookError{errors.New("yard hook: answer cut off")}
	}
	var a struct {
		Seq     *json.Number `json:"seq"`
		Dropped bool         `json:"dropped"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return 0, fmt.Errorf("%w (%s)", ErrUnconfirmed, jsonWhere(err))
	}
	if a.Dropped {
		return 0, ErrDropped
	}
	if a.Seq == nil {
		return 0, ErrUnconfirmed
	}
	seq, err := strconv.ParseUint(a.Seq.String(), 10, 64)
	if err != nil || seq == 0 {
		return 0, ErrUnconfirmed
	}
	return seq, nil
}
