package tg

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// ErrConflict409 is Telegram's 409 Conflict: another getUpdates poller or a
// webhook holds the bot. The daemon exits with code 2 so systemd's
// RestartPreventExitStatus=2 stops it fighting the other instance.
var ErrConflict409 = errors.New("tg: 409 conflict: another poller or webhook holds this bot")

// DeliveryKind says whether a failed request may have reached Telegram.
type DeliveryKind int

const (
	// ErrNotSent: the request never fully left this process (dial, DNS, TLS,
	// a write error or a cancel before the request was written), or the call
	// is read-only. Retrying cannot duplicate anything.
	ErrNotSent DeliveryKind = iota + 1
	// ErrUnconfirmed: the request was written but no usable answer came back
	// (timeout, EOF, reset, a 5xx, an unreadable 2xx). Telegram may have acted
	// on it; the caller decides whether duplicate delivery is acceptable.
	ErrUnconfirmed
)

func (k DeliveryKind) String() string {
	switch k {
	case ErrNotSent:
		return "not_sent"
	case ErrUnconfirmed:
		return "unconfirmed"
	}
	return "unknown"
}

// DeliveryError is a request that got no Telegram verdict.
type DeliveryError struct {
	Kind   DeliveryKind
	Method string
	Err    error // already redacted
	// Transport reports a failure sending the HTTP request or reading its response.
	Transport bool
	// Code and Description carry a 5xx status and redacted text when one
	// arrived, even if its body was unreadable; both stay zero when none did.
	Code        int
	Description string
}

func (e *DeliveryError) Error() string {
	return fmt.Sprintf("tg: %s %s: %v", e.Method, e.Kind, e.Err)
}

func (e *DeliveryError) Unwrap() error { return e.Err }

// IsNotSent reports whether err is a DeliveryError that is safe to retry.
func IsNotSent(err error) bool {
	var d *DeliveryError
	return errors.As(err, &d) && d.Kind == ErrNotSent
}

// IsUnconfirmed reports whether err is a DeliveryError whose request may
// have been acted on.
func IsUnconfirmed(err error) bool {
	var d *DeliveryError
	return errors.As(err, &d) && d.Kind == ErrUnconfirmed
}

// APIError is Telegram's own refusal (ok:false) of a request: it was not
// carried out, so it is never ambiguous.
type APIError struct {
	Method      string
	Code        int
	Description string // Telegram's text, bounded and redacted
}

func (e *APIError) Error() string {
	return fmt.Sprintf("tg: %s rejected %d: %s", e.Method, e.Code, e.Description)
}

// Is matches ErrConflict409 for a 409.
func (e *APIError) Is(target error) bool { return target == ErrConflict409 && e.Code == 409 }

// RateLimitError is a 429: wait RetryAfter before the next request.
type RateLimitError struct {
	Method     string
	RetryAfter time.Duration
	// Description is Telegram's text, bounded and redacted.
	Description string
}

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("tg: %s rate limited: retry after %s", e.Method, e.RetryAfter)
}

// ValidationError is a request refused here before anything was sent.
type ValidationError struct {
	Method string
	Reason string
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("tg: %s refused: %s", e.Method, e.Reason)
}

// redacted carries a cause whose text has had the token removed. Unwrap
// keeps errors.Is/As working on the original (context.DeadlineExceeded,
// net.OpError, io.EOF) without ever printing it.
type redacted struct {
	msg   string
	cause error
}

func (r *redacted) Error() string { return r.msg }
func (r *redacted) Unwrap() error { return r.cause }

// redact strips the request URL (which carries /bot<token>/) from err and
// scrubs the token from whatever text is left.
func (c *Client) redact(err error) error {
	if err == nil {
		return nil
	}
	cause := err
	var ue *url.Error
	if errors.As(err, &ue) {
		cause = ue.Err
	}
	return &redacted{msg: c.scrub(cause.Error()), cause: cause}
}

// scrub removes the token, and anything that looks like a bot path, from s.
func (c *Client) scrub(s string) string {
	if c.Token != "" {
		s = strings.ReplaceAll(s, c.Token, "<token>")
		// The numeric bot id alone is not secret, but the secret half is.
		if i := strings.IndexByte(c.Token, ':'); i > 0 && i+1 < len(c.Token) {
			s = strings.ReplaceAll(s, c.Token[i+1:], "<token>")
		}
	}
	return s
}

// bound trims Telegram's description to keep errors one short line.
func bound(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8Start(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }
