package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/relay"
	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// check validates what serve needs without polling: settings (already
// loaded), the secrets, the store (read only), yard.sock and getMe.
func check(cfg *config.Config, out io.Writer) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ok := true
	line := func(what string, err error) {
		if err != nil {
			ok = false
			fmt.Fprintf(out, "FAIL %s: %v\n", what, err)
			return
		}
		fmt.Fprintf(out, "ok   %s\n", what)
	}
	line("settings", nil)
	for _, k := range cfg.Unknown {
		fmt.Fprintf(out, "warn settings key not read: %s\n", k)
	}
	if notice := skillsNotice(cfg); notice != "" {
		fmt.Fprintln(out, "warn", notice)
	}
	token, err := config.ReadSecret(cfg.TokenFile)
	line("token_file", err)
	if cfg.Yardr.HookURL == "" {
		line("yardr.hook_url", errors.New("missing: serve needs it"))
	} else {
		_, err = config.ReadSecret(cfg.Yardr.HookSecretFile)
		line("yardr.hook_secret_file", err)
	}
	db := filepath.Join(cfg.StateDir, DBName)
	if _, err := os.Stat(db); errors.Is(err, os.ErrNotExist) {
		line("store", nil)
		fmt.Fprintln(out, "     (no database yet: serve creates it)")
	} else if st, err := store.OpenReadOnly(ctx, db); err != nil {
		line("store", err)
	} else {
		st.Close()
		line("store", nil)
	}
	if cfg.Yardr.Socket != "" {
		yc, err := yard.NewClient(yard.Options{Socket: cfg.Yardr.Socket, Source: cfg.Yardr.Source,
			Actor: cfg.Yardr.Operator, RetryFor: time.Second})
		if err == nil {
			_, err = yc.Head(ctx)
		}
		line("yard.sock", err)
	}
	if cfg.Yardr.Home != "" && cfg.Yardr.HookURL != "" {
		_, err := resolveYardHookURL(cfg.Yardr.Home, cfg.Yardr.HookURL)
		line("yard hook listener", err)
	}
	if token != "" {
		me, err := tg.New(token).GetMe(ctx)
		if err == nil && me.ID != cfg.Bot.BotID {
			err = errors.New("the token is not bot.bot_id's")
		}
		line("telegram getMe", err)
	}
	if !ok {
		return exitFail, nil
	}
	return 0, nil
}

// topics lists the configured topics and those the daemon discovered, from
// the store read only.
func topics(cfg *config.Config, out io.Writer) (int, error) {
	ctx := context.Background()
	recorded := map[string]int64{}
	var served []relay.Route
	db := filepath.Join(cfg.StateDir, DBName)
	if _, err := os.Stat(db); err == nil {
		st, err := store.OpenReadOnly(ctx, db)
		if err != nil {
			return 0, err
		}
		defer st.Close()
		if served, err = relay.NewTopics(cfg, nil, st, nil).Served(ctx); err != nil {
			return 0, err
		}
		for _, rt := range served {
			recorded[strings.ToLower(rt.Topic)] = rt.Thread
		}
	}
	for _, t := range cfg.Topic {
		thread := "-"
		if id, ok := recorded[strings.ToLower(t.Name)]; ok {
			thread = fmt.Sprint(id)
		}
		fmt.Fprintf(out, "configured\t%s\t%s\t%s\n", thread, t.Name, t.Crew)
	}
	for _, rt := range served {
		if cfg.TopicByName(rt.Topic) == nil {
			fmt.Fprintf(out, "auto\t%d\t%s\t%s\n", rt.Thread, rt.Topic, rt.Crew)
		}
	}
	return 0, nil
}

// multi is a repeatable string flag.
type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

// clientCall is a loopback /v1/* call to the running daemon: the CLI
// never writes the store itself.
func clientCall(cmd string, fs *flag.FlagSet, in io.Reader, out io.Writer) func(*config.Config) (int, error) {
	topic := fs.String("topic", "", "topic name")
	conv := fs.String("conversation", "", "conversation id")
	key := fs.String("key", "", "idempotency key (default: a fresh one)")
	var format, slot, reaction, kind, msg, reply *string
	var silent, spoiler, textOptions *bool
	var files multi
	switch cmd {
	case "send":
		format = fs.String("format", "auto", "auto, plain, html or markdown")
		silent = fs.Bool("silent", false, "send without a notification")
		spoiler = fs.Bool("spoiler", false, "blur photo and video attachments until tapped")
		textOptions = fs.Bool("text-options", false, "allow lettered options without buttons")
		reply = fs.String("reply-to", "", "message id to reply to")
		kind = fs.String("kind", "", "attachment kind (photo, video, document, voice, video_note)")
		fs.Var(&files, "attachment", "absolute path of a file to send (repeat for an album)")
	case "pin":
		format = fs.String("format", "auto", "auto, plain, html or markdown")
		slot = fs.String("slot", "", "pin slot")
	case "unpin":
		slot = fs.String("slot", "", "pin slot")
	case "react":
		reaction = fs.String("reaction", "", "seen, done, none or one emoji")
		msg = fs.String("message-id", "", "message id (default: the last accepted)")
	}
	return func(cfg *config.Config) (int, error) {
		text := strings.Join(fs.Args(), " ")
		if text == "-" {
			b, err := io.ReadAll(io.LimitReader(in, 1<<20))
			if err != nil {
				return 0, errors.New("stdin unreadable")
			}
			text = string(b)
		}
		body := map[string]any{}
		set := func(k string, v any) {
			if s, ok := v.(string); !ok || s != "" {
				body[k] = v
			}
		}
		set("topic", *topic)
		set("conversation", *conv)
		path := "/v1/" + cmd
		switch cmd {
		case "send":
			if *key == "" {
				*key = "cli-" + randomKey()
			}
			set("key", *key)
			set("text", text)
			set("format", *format)
			set("silent", *silent)
			set("spoiler", *spoiler)
			set("text_options", *textOptions)
			set("reply_to", *reply)
			set("attachment_kind", *kind)
			switch len(files) {
			case 0:
			case 1:
				body["attachment"] = files[0]
			default:
				body["attachments"] = []string(files)
			}
		case "pin":
			set("slot", *slot)
			set("text", text)
			set("format", *format)
		case "unpin":
			set("slot", *slot)
		case "react":
			set("reaction", *reaction)
			set("message_id", *msg)
			set("key", *key)
		}
		return post(cfg, path, body, out)
	}
}

func randomKey() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// post sends one call to the daemon and prints its answer; a delivered
// false answer exits 1.
func post(cfg *config.Config, path string, body map[string]any, out io.Writer) (int, error) {
	secret, err := config.ReadSecret(cfg.CallbackSecretFile)
	if err != nil {
		return 0, err
	}
	raw, _ := json.Marshal(body)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+cfg.HTTP.Listen+path, bytes.NewReader(raw))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+secret)
	client := &http.Client{
		Transport: &http.Transport{Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, errors.New("the daemon did not answer: is yardr-tg serve running?")
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return 0, fmt.Errorf("the daemon returned an unexpected redirect (HTTP %d)", resp.StatusCode)
	}
	answer, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, errors.New("the daemon response could not be read")
	}
	fmt.Fprintln(out, strings.TrimSpace(string(answer)))
	var a struct {
		Delivered *bool `json:"delivered"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(answer, &a) != nil || (a.Delivered != nil && !*a.Delivered) {
		return exitFail, nil
	}
	return 0, nil
}

// resolveYardHookURL verifies that the live yardr server at yardHome is
// actively listening for webhooks on a concrete loopback address matching
// hookURL, and returns a concrete numeric hook URL pinned to that endpoint so
// dual-stack hostname resolution (e.g. localhost -> ::1) can never deliver hook
// secrets to another listener on the same port.
func resolveYardHookURL(yardHome, hookURL string) (string, error) {
	if yardHome == "" || hookURL == "" {
		return hookURL, nil
	}
	u, err := url.Parse(hookURL)
	if err != nil {
		return "", errors.New("yard hook_url is invalid")
	}
	want, ok := config.ParseLoopbackAddr(strings.TrimSpace(u.Host))
	if !ok || want.Kind == config.LoopbackWildcard || !want.Canonical {
		return "", errors.New("yard hook_url is not loopback-reachable")
	}
	pidRaw, err := os.ReadFile(filepath.Join(yardHome, "server.pid"))
	if err != nil {
		return "", fmt.Errorf("yard server is not running in %s (missing server.pid)", yardHome)
	}
	serverPID, err := strconv.Atoi(strings.TrimSpace(string(pidRaw)))
	if err != nil || serverPID <= 0 {
		return "", fmt.Errorf("yard server pid file is invalid in %s", yardHome)
	}
	if !pidAlive(serverPID) {
		return "", fmt.Errorf("yard server in %s is not running", yardHome)
	}
	raw, err := os.ReadFile(filepath.Join(yardHome, "hooks.state"))
	if err != nil {
		return "", fmt.Errorf("yard hook listener state is missing in %s/hooks.state; enable hook_addr and restart the yard server", yardHome)
	}
	var st struct {
		Addr  string `json:"addr"`
		Error string `json:"error"`
		PID   int    `json:"pid"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return "", fmt.Errorf("hooks.state is invalid JSON (%s)", hookJSONWhere(err))
	}
	if st.PID != serverPID {
		return "", fmt.Errorf("yard hook listener state in %s/hooks.state is stale (server pid mismatch)", yardHome)
	}
	if strings.TrimSpace(st.Error) != "" {
		return "", fmt.Errorf("yard hook listener failed to bind in %s/hooks.state; run `yardr --home %s doctor`, free the port or update hook_addr, and restart the yard server", yardHome, yardHome)
	}
	if strings.TrimSpace(st.Addr) == "" {
		return "", fmt.Errorf("yard hook listener is disabled in %s/hooks.state; set hook_addr and restart the yard server", yardHome)
	}
	got, ok := config.ParseLoopbackAddr(strings.TrimSpace(st.Addr))
	if ok && got.Kind == config.LoopbackLocalhost {
		return "", fmt.Errorf("yard hook listener in %s/hooks.state uses ambiguous hostname localhost; set a numeric loopback hook_addr (e.g. 127.0.0.1 or [::1]) and restart the yard server", yardHome)
	}
	if !ok || !got.Canonical {
		return "", fmt.Errorf("yard hook listener in %s/hooks.state is not loopback-reachable", yardHome)
	}
	if want.Port != got.Port || (want.Kind != config.LoopbackLocalhost && want.Host != got.Host) {
		return "", fmt.Errorf("yard hook listener address in %s/hooks.state does not match [yardr] hook_url", yardHome)
	}
	pinned := *u
	pinned.Host = got.Addr()
	return pinned.String(), nil
}
