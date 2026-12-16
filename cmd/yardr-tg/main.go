// Command yardr-tg is the yard's Telegram bridge: `init` runs the setup
// wizard; `serve` runs the daemon (store, HTTP API, yard event stream,
// Telegram poll, native cards); `check` and `topics` read without starting
// it; `send`, `pin`, `unpin` and `react` call the running daemon's loopback
// API and write nothing themselves.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"

	"yardr-tg/internal/cards"
	"yardr-tg/internal/config"
	"yardr-tg/internal/httpapi"
	"yardr-tg/internal/hubs"
	"yardr-tg/internal/i18n"
	"yardr-tg/internal/media"
	"yardr-tg/internal/mini"
	"yardr-tg/internal/relay"
	"yardr-tg/internal/store"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// Exit codes: 2 is Telegram's 409 Conflict, which systemd's
// RestartPreventExitStatus=2 does not restart into.
const (
	exitFail     = 1
	exitConflict = 2
	exitUsage    = 64
)

// DBName is the bridge database in the state directory.
const DBName = "yardr-tg.sqlite3"

func usage() string {
	return `usage: yardr-tg <command> [--settings <path>] [flags]

commands:
  init     interactive setup wizard: validate token, pair chat, write config
  serve    run the bridge daemon
  check    validate settings, store, yard.sock and Telegram without polling
  topics   list configured and discovered topics
  send     send a message through the running daemon (text, or - for stdin)
  pin      keep a slot pinned with text through the running daemon
  unpin    unpin a slot through the running daemon
  react    react to a message through the running daemon
` + i18n.MustFor(i18n.English).T("skills.command_summary", nil) + "\n"
}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage())
		return exitUsage
	}
	cmd, rest := args[0], args[1:]
	if cmd == "init" {
		return runInit(context.Background(), rest, stdin, stdout, stderr, defaultInitDeps())
	}
	if cmd == "skills" {
		return runSkills(rest, stdout, stderr)
	}
	if cmd == "hook-normalize" {
		return runHookNormalize(stdin, stdout, stderr)
	}
	if cmd == "hook-thread" {
		return runHookThread(rest, stdin, stdout, stderr, os.Getenv)
	}
	if cmd == "hook-env" {
		return runHookEnv(rest, stdout, stderr)
	}
	log := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	fs := flag.NewFlagSet("yardr-tg "+cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	settings := fs.String("settings", "", "settings file (default $"+config.EnvSettings+")")
	var call func(*config.Config) (int, error)
	switch cmd {
	case "serve":
		call = func(c *config.Config) (int, error) { return serve(c, log) }
	case "check":
		call = func(c *config.Config) (int, error) { return check(c, stdout) }
	case "topics":
		call = func(c *config.Config) (int, error) { return topics(c, stdout) }
	case "send", "pin", "unpin", "react":
		call = clientCall(cmd, fs, stdin, stdout)
	default:
		fmt.Fprint(stderr, usage())
		return exitUsage
	}
	if err := fs.Parse(rest); err != nil {
		return exitUsage
	}
	cfg, err := load(*settings)
	if err == nil {
		var code int
		if code, err = call(cfg); err == nil {
			return code
		}
	}
	fmt.Fprintln(stderr, "yardr-tg:", err)
	return exitFor(err)
}

// exitFor is a failed command's exit code: 2 for Telegram's 409.
func exitFor(err error) int {
	if errors.Is(err, tg.ErrConflict409) {
		return exitConflict
	}
	return exitFail
}

var stdin io.Reader = os.Stdin

func load(explicit string) (*config.Config, error) {
	path, err := config.SettingsPath(explicit)
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, errors.New("no home directory")
	}
	return config.Load(path, home)
}

// daemon is everything serve runs.
type daemon struct {
	cfg    *config.Config
	st     *store.Store
	bot    *tg.Client
	yard   *yard.Client
	stream *yard.Stream
	cards  *cards.Service
	hubs   *hubs.Service
	media  *media.Media
	relay  *relay.Relay
	api    *httpapi.Server
}

func serve(cfg *config.Config, log *slog.Logger) (int, error) {
	for _, k := range cfg.Unknown {
		log.Warn("settings: key not read by this binary", "key", k)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if cfg.Yardr.HookURL == "" {
		return 0, errors.New("settings: [yardr] hook_url is required to serve")
	}
	hookURL, err := resolveYardHookURL(cfg.Yardr.Home, cfg.Yardr.HookURL)
	if err != nil {
		return 0, err
	}
	if notice := skillsNotice(cfg); notice != "" {
		log.Warn(notice)
	}
	token, err := config.ReadSecret(cfg.TokenFile)
	if err != nil {
		return 0, err
	}
	secret, err := config.EnsureSecret(cfg.CallbackSecretFile)
	if err != nil {
		return 0, err
	}
	hookSecret, err := config.ReadSecret(cfg.Yardr.HookSecretFile)
	if err != nil {
		return 0, err
	}
	lock, err := yard.LockBot(cfg.LockDir, cfg.Bot.BotID)
	if err != nil {
		return 0, err
	}
	defer lock.Close()
	d, err := build(ctx, cfg, token, secret, hookSecret, hookURL, log)
	if err != nil {
		return 0, err
	}
	defer d.st.Close()
	ln, err := httpapi.Listen(cfg.HTTP.Listen, false)
	if err != nil {
		return 0, err
	}
	return 0, d.run(ctx, ln, log)
}

func build(ctx context.Context, cfg *config.Config, token, secret, hookSecret, hookURL string, log *slog.Logger) (*daemon, error) {
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return nil, errors.New("state_dir is not writable")
	}
	if err := os.Chmod(cfg.StateDir, 0o700); err != nil {
		return nil, errors.New("state_dir permissions cannot be tightened")
	}
	st, err := store.Open(ctx, filepath.Join(cfg.StateDir, DBName))
	if err != nil {
		return nil, err
	}
	d := &daemon{cfg: cfg, st: st, bot: tg.New(token)}
	fail := func(err error) (*daemon, error) { st.Close(); return nil, err }
	me, err := d.bot.GetMe(ctx)
	if err != nil {
		return fail(fmt.Errorf("telegram getMe: %w", err))
	}
	if me.ID != cfg.Bot.BotID {
		return fail(errors.New("telegram getMe: the token is not bot.bot_id's"))
	}
	hook, err := yard.NewHook(hookURL, hookSecret)
	if err != nil {
		return fail(err)
	}
	if cfg.Yardr.Socket != "" {
		if d.yard, err = yard.NewClient(yard.Options{Socket: cfg.Yardr.Socket, Source: cfg.Yardr.Source,
			Actor: cfg.Yardr.Operator}); err != nil {
			return fail(err)
		}
		if d.stream, err = d.yard.NewStream(yard.StreamOptions{Cursor: st, Log: log}); err != nil {
			return fail(err)
		}
	}
	// Configured topics exist before anything names them.
	if err := relay.NewTopics(cfg, d.bot, st, log).EnsureConfigured(ctx); err != nil {
		return fail(fmt.Errorf("topics: %w", err))
	}
	if cfg.Yardr.OwnsCards() {
		opts := cards.Options{ChatID: cfg.Bot.ChatID, UserID: cfg.Bot.UserID, Lang: cfg.Language,
			TZ: cfg.TimezoneName, Push: cfg.Yardr.CardsPush, PushKinds: cfg.Yardr.CardsPushKinds,
			Filter: cfg.Yardr.CardFilter, SystemPrefix: cfg.Telegram.SystemPrefix, Log: log}
		if name := cfg.Yardr.CardsPushTopic; name != "" {
			t, ok, err := st.ConfiguredTopic(ctx, name)
			if err != nil {
				return fail(err)
			}
			if !ok {
				return fail(errors.New("[yardr] cards_push_topic is not created yet"))
			}
			opts.PushThread = t.ThreadID
		}
		if d.cards, err = cards.New(d.yard, d.bot, st, opts); err != nil {
			return fail(err)
		}
	}
	if d.hubs, err = hubs.New(hubs.Options{Config: cfg, Yard: d.yard, Bot: d.bot, Store: st, Log: log}); err != nil {
		return fail(err)
	}
	d.media = media.New(media.Options{StateDir: cfg.StateDir, Telegram: d.bot, Transcribe: cfg.Transcribe, Log: log,
		Relay: func(ctx context.Context, t media.Transcript) error { return d.relay.RelayTranscript(ctx, t) }})
	if d.relay, err = relay.New(relay.Options{Config: cfg, Bot: d.bot, Store: st, Hook: hook, Yard: d.yard,
		Stream: d.stream, Cards: d.cards, Hubs: d.hubs, Media: d.media, Log: log}); err != nil {
		return fail(err)
	}
	var resurfacer mini.CardResurfacer
	if d.cards != nil {
		resurfacer = d.cards
	}
	bot := d.bot // owns the token; the Mini App matches screens through it without a copy.
	miniApp, err := mini.New(mini.Options{Config: cfg, BotToken: token, BotUsername: me.Username,
		Yard: d.yard, Stream: d.stream, Cards: resurfacer, Log: log,
		HasSecret: func(s string) bool { return config.HasSecret(s, bot.Token) }})
	if err != nil {
		return fail(err)
	}
	if d.api, err = httpapi.New(httpapi.Options{Config: cfg, Secret: secret, Bot: d.bot, Store: st, Relay: d.relay,
		Cards: d.cards, Yard: d.yard, Hubs: d.hubs, Mini: miniApp, Log: log}); err != nil {
		return fail(err)
	}
	d.relay.EnableStatusPin(d.api.PinTopic, d.api.SweepStatusPins)
	return d, nil
}

// run serves until ctx ends or the poll stops; the poll's error (a 409
// Conflict included) is the daemon's.
func (d *daemon) run(ctx context.Context, ln net.Listener, log *slog.Logger) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	g := &supervisor{ctx: ctx, cancel: cancel, log: log, failed: make(chan error, 1)}
	goRun := g.run
	goRun("http api", func() error { return d.api.Serve(ctx, ln) })
	// Subscribed before the stream runs, so it misses nothing; a mirror that
	// cannot start is paused, not the bridge.
	if sub, err := d.api.StartMail(ctx, d.stream); err != nil {
		log.Error("yardr-tg: mail mirror not started", "err", err)
	} else if sub != nil {
		defer sub.Close()
	}
	if d.stream != nil {
		goRun("yard event stream", func() error { return d.stream.Run(ctx) })
	}
	if d.cards != nil {
		goRun("native cards", func() error { return d.cards.Run(ctx, d.stream, d.cfg.LockDir, d.cfg.Yardr.Home) })
	}
	if d.hubs.QuotaAlertsEnabled() {
		goRun("quota alerts", func() error { d.hubs.RunQuotaAlerts(ctx); return nil })
	}
	d.setMenu(ctx, log)
	if d.cfg.Topics.Sidebar {
		if err := d.bot.SetMySettings(ctx, true); err != nil {
			log.Warn("yardr-tg: topic sidebar not set", "err", err)
		}
	}
	goRun("transcription", func() error { d.media.Run(ctx); return nil })
	if n := d.media.Reconcile(); n > 0 {
		log.Info("yardr-tg: pending transcripts queued", "count", n)
	}
	log.Info("yardr-tg: ready; private allowlist enforced", "listen", d.cfg.HTTP.Listen)
	err := d.relay.Run(ctx)
	cancel()
	return g.wait(err)
}

// supervisor runs the daemon's subsystems; the first one to fail with a
// live context stops the rest and, unless the poll already failed, becomes
// the daemon's error so the service manager restarts it.
type supervisor struct {
	ctx    context.Context
	cancel context.CancelFunc
	log    *slog.Logger
	wg     sync.WaitGroup
	failed chan error
}

func (g *supervisor) run(name string, fn func() error) {
	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		if err := fn(); err != nil && g.ctx.Err() == nil {
			g.log.Error("yardr-tg: "+name+" stopped", "err", err)
			select {
			case g.failed <- fmt.Errorf("%s stopped: %w", name, err):
			default:
			}
			g.cancel()
		}
	}()
}

// wait returns once every subsystem has stopped: the poll's error if any
// (so a 409 Conflict keeps its exit code), else the first subsystem's.
func (g *supervisor) wait(poll error) error {
	g.wg.Wait()
	if poll != nil {
		return poll
	}
	select {
	case err := <-g.failed:
		return err
	default:
		return nil
	}
}

// maxMenu is how many commands Telegram's "/" menu takes.
const maxMenu = 100

// menu is the chat's "/" menu: /decide where this bridge owns the cards,
// the hub commands, then [[menu]] and each [[command]] shown in it.
func (d *daemon) menu() []tg.BotCommand {
	var out []tg.BotCommand
	if d.cards != nil {
		out = append(out, tg.BotCommand{Command: "decide", Description: i18n.MustFor(d.cfg.Language).T("bridge.decide_menu", nil)})
	}
	out = append(out, d.hubs.MenuCommands()...)
	for _, m := range d.cfg.Menu {
		out = append(out, tg.BotCommand{Command: m.Command, Description: m.Description})
	}
	for _, c := range d.cfg.Commands {
		if c.Menu != nil && *c.Menu {
			out = append(out, tg.BotCommand{Command: c.Name, Description: c.Description})
		}
	}
	return out[:min(len(out), maxMenu)]
}

// setMenu publishes the "/" commands this bridge serves, if any.
func (d *daemon) setMenu(ctx context.Context, log *slog.Logger) {
	cmds := d.menu()
	if len(cmds) == 0 {
		return
	}
	if err := d.bot.SetMyCommands(ctx, tg.SetMyCommandsParams{Commands: cmds}); err != nil {
		log.Warn("yardr-tg: menu not set", "err", err)
	}
	if d.cfg.Bot.ChatID != 0 {
		scoped := tg.SetMyCommandsParams{Commands: cmds, Scope: &tg.BotCommandScope{Type: "chat", ChatID: d.cfg.Bot.ChatID}}
		if err := d.bot.SetMyCommands(ctx, scoped); err != nil {
			log.Warn("yardr-tg: chat menu not set", "err", err)
		}
	}
}
