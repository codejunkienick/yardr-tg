// Package yard talks to the yard over its unix socket, yard.sock: the typed
// calls of docs/api.md (POST /call/<Method>), the one event stream (GET
// /events?after=<seq>) the bridge's parts share, the hook the bridge relays
// inbound Telegram messages to, and the locks that keep one bridge per bot
// and coordinate native card ownership per yard.
//
// Every reply is decoded forward-compatibly: a field a later yardr adds is
// passed over, never refused.
package yard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"
)

// ClientName is what the bridge says it is in X-Yardr-Client.
const ClientName = "yardr-tg/2"

// Headers the yard reads (yardr internal/rpc).
const (
	clientHeader     = "X-Yardr-Client"
	connectionHeader = "X-Yardr-Connection"
)

// MaxReply bounds one call's reply and one event line.
const MaxReply = 8 << 20

// Defaults for Options left zero.
const (
	DefaultTimeout    = 10 * time.Second
	DefaultRetryFor   = 30 * time.Second
	DefaultRetryEvery = 100 * time.Millisecond
)

var (
	// ErrUnavailable is a call that never reached the yard: the socket is
	// missing, not the owner's, or refused the connection. It was not run.
	ErrUnavailable = errors.New("yard unavailable")
	// ErrAmbiguous is a call sent whose answer was lost or unreadable: it
	// may have run. A write is never retried on it.
	ErrAmbiguous = errors.New("yard answer uncertain")
	// ErrReplacing is the yard refusing a call while it starts a newer
	// build of itself (503, code replacing). It was not run.
	ErrReplacing = errors.New("yard replacing itself")
	// ErrConflict is a guarded write drawn from a stale read (code
	// conflict, or HTTP 409): read again.
	ErrConflict = errors.New("yard conflict: stale read")
	// ErrNotFound is code not-found.
	ErrNotFound = errors.New("yard: not found")
	// ErrNoMethod is a yard that has no such method: an older build.
	ErrNoMethod = errors.New("yard: no such method")
)

// codes are the error codes docs/api.md names; any other reads as unknown.
var codes = map[string]bool{
	"not-found": true, "conflict": true, "device-taken": true, "taken": true,
	"at-limit": true, "ambiguous": true, "replacing": true, "error": true,
}

// CallError is the yard refusing a call. Error() names the method and code
// alone; Message is the yard's sentence for a person, which may quote the
// call's arguments, so it is for showing and never for a log.
type CallError struct {
	Method  string
	Code    string
	Message string
}

func (e *CallError) Error() string { return fmt.Sprintf("yard %s refused (%s)", e.Method, e.Code) }

// Is matches the sentinel errors by code.
func (e *CallError) Is(target error) bool {
	switch target {
	case ErrConflict:
		return e.Code == "conflict"
	case ErrNotFound:
		return e.Code == "not-found"
	case ErrReplacing:
		return e.Code == "replacing"
	case ErrNoMethod:
		return e.Code == "error" && e.Message == "no such method "+e.Method
	}
	return false
}

// Options configure a Client.
type Options struct {
	// Socket is the path of yard.sock.
	Socket string
	// Source is the bridge's source name, sent as X-Yardr-Connection.
	Source string
	// Actor is the user the bridge acts for: the actor and viewer of the
	// calls that take one.
	Actor string
	// Timeout bounds one attempt of a call; RetryFor all attempts of a call
	// that was not run, RetryEvery the wait between them.
	Timeout    time.Duration
	RetryFor   time.Duration
	RetryEvery time.Duration
}

// Client calls the yard over its socket. It is safe for concurrent use.
type Client struct {
	opts   Options
	calls  *http.Client
	stream *http.Client
}

// NewClient is a client of the yard at opts.Socket.
func NewClient(opts Options) (*Client, error) {
	if opts.Socket == "" {
		return nil, errors.New("yard: no socket path")
	}
	if opts.Timeout <= 0 {
		opts.Timeout = DefaultTimeout
	}
	if opts.RetryFor <= 0 {
		opts.RetryFor = DefaultRetryFor
	}
	if opts.RetryEvery <= 0 {
		opts.RetryEvery = DefaultRetryEvery
	}
	c := &Client{opts: opts}
	// One connection per request, as the Python bridge did: a pooled
	// connection to a server that has since replaced itself would turn a
	// call that was never sent into an uncertain one.
	tr := &http.Transport{DialContext: c.dial, DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10}
	c.calls = &http.Client{Transport: tr}
	c.stream = &http.Client{Transport: tr}
	return c, nil
}

// Actor is the user the client acts for.
func (c *Client) Actor() string { return c.opts.Actor }

// unavailable wraps a dial failure: the request was never written.
type unavailable struct{ err error }

func (u *unavailable) Error() string        { return "yard socket: " + u.err.Error() }
func (u *unavailable) Unwrap() error        { return u.err }
func (u *unavailable) Is(target error) bool { return target == ErrUnavailable }

// dial opens the socket after checking it is an owner-held unix socket, and
// that the process serving it runs as this user.
func (c *Client) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	info, err := os.Lstat(c.opts.Socket)
	if err != nil {
		return nil, &unavailable{errors.New("missing")}
	}
	if info.Mode()&os.ModeSocket == 0 {
		return nil, &unavailable{errors.New("not a unix socket")}
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return nil, &unavailable{errors.New("not held by this user")}
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.opts.Socket)
	if err != nil {
		return nil, &unavailable{errors.New("connection refused")}
	}
	if err := checkPeer(conn); err != nil {
		conn.Close()
		return nil, &unavailable{err}
	}
	return conn, nil
}

func (c *Client) header(req *http.Request) {
	req.Header.Set(clientHeader, ClientName)
	if c.opts.Source != "" {
		req.Header.Set(connectionHeader, c.opts.Source)
	}
}

// Call makes the call method with args and decodes its result into out.
// args is a map or struct for a call docs/api.md names (by name), a slice
// for any other (yardr's own, in the method's order), nil for none. out may
// be nil. A call that was not run (ErrUnavailable, ErrReplacing) is made
// again every RetryEvery for up to RetryFor; one that may have run is not.
func (c *Client) Call(ctx context.Context, method string, args, out any) error {
	_, err := c.call(ctx, method, args, out)
	return err
}

func (c *Client) call(ctx context.Context, method string, args, out any) (more bool, err error) {
	body := []byte("{}")
	if args != nil {
		if body, err = json.Marshal(args); err != nil {
			return false, fmt.Errorf("yard %s: arguments: %w", method, err)
		}
	}
	give := time.Now().Add(c.opts.RetryFor)
	for {
		more, err = c.once(ctx, method, body, out)
		if err == nil || !notRun(err) || time.Now().Add(c.opts.RetryEvery).After(give) {
			return more, err
		}
		t := time.NewTimer(c.opts.RetryEvery)
		select {
		case <-ctx.Done():
			t.Stop()
			return false, err
		case <-t.C:
		}
	}
}

// notRun reports whether err says the call was not run, so may be made
// again whatever it writes.
func notRun(err error) bool {
	return errors.Is(err, ErrUnavailable) || errors.Is(err, ErrReplacing)
}

// envelope is a call's reply.
type envelope struct {
	Result json.RawMessage `json:"result"`
	More   bool            `json:"more"`
	Error  *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func (c *Client) once(ctx context.Context, method string, body []byte, out any) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, c.opts.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://yard/call/"+url.PathEscape(method), bytes.NewReader(body))
	if err != nil {
		return false, fmt.Errorf("yard %s: %w", method, err)
	}
	c.header(req)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.calls.Do(req)
	if err != nil {
		if errors.Is(err, ErrUnavailable) {
			return false, fmt.Errorf("yard %s: %w", method, err)
		}
		return false, fmt.Errorf("yard %s: %w", method, ErrAmbiguous)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxReply+1))
	if err != nil {
		return false, fmt.Errorf("yard %s: reply cut off: %w", method, ErrAmbiguous)
	}
	if len(raw) > MaxReply {
		return false, fmt.Errorf("yard %s: reply over %d bytes: %w", method, MaxReply, ErrAmbiguous)
	}
	var env envelope
	decodeErr := json.Unmarshal(raw, &env)
	switch {
	case resp.StatusCode == http.StatusConflict:
		e := &CallError{Method: method, Code: "conflict"}
		if decodeErr == nil && env.Error != nil {
			e.Message = env.Error.Message
		}
		return false, e
	case resp.StatusCode == http.StatusServiceUnavailable:
		// The one 503 the yard answers is replacing: the call was not run.
		if decodeErr == nil && env.Error != nil && env.Error.Code == "replacing" {
			return false, &CallError{Method: method, Code: "replacing", Message: env.Error.Message}
		}
		return false, fmt.Errorf("yard %s: HTTP 503 without replacing: %w", method, ErrAmbiguous)
	case resp.StatusCode != http.StatusOK:
		return false, fmt.Errorf("yard %s: HTTP %d: %w", method, resp.StatusCode, ErrAmbiguous)
	case decodeErr != nil:
		return false, fmt.Errorf("yard %s: reply is no JSON object (%s): %w", method, jsonWhere(decodeErr), ErrAmbiguous)
	}
	if env.Error != nil {
		code := env.Error.Code
		if !codes[code] {
			code = "unknown"
		}
		return false, &CallError{Method: method, Code: code, Message: env.Error.Message}
	}
	if out != nil && len(env.Result) > 0 && !bytes.Equal(env.Result, []byte("null")) {
		if err := json.Unmarshal(env.Result, out); err != nil {
			return false, fmt.Errorf("yard %s: result: %s", method, jsonWhere(err))
		}
	}
	return env.More, nil
}

// jsonWhere says where JSON failed to decode, never what it held.
func jsonWhere(err error) string {
	var syn *json.SyntaxError
	var typ *json.UnmarshalTypeError
	switch {
	case errors.As(err, &syn):
		return fmt.Sprintf("syntax error at byte %d", syn.Offset)
	case errors.As(err, &typ):
		field := typ.Field
		if field == "" {
			field = "(top level)"
		}
		// Value is "number 12345" for a number: only its kind is said.
		kind, _, _ := strings.Cut(typ.Value, " ")
		return fmt.Sprintf("field %s: %s where %s is wanted", field, kind, typ.Type)
	case errors.Is(err, io.ErrUnexpectedEOF):
		return "cut off"
	}
	return "unreadable"
}
