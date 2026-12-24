package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/i18n"
	"yardr-tg/internal/tg"
)

const (
	defaultInitYard     = "myyard"
	defaultInitListen   = "127.0.0.1:8765"
	defaultInitHookAddr = "127.0.0.1:8790"
	defaultInitHookName = "tgbridge"
	defaultInitLanguage = "en"
	defaultPairTimeout  = 2 * time.Minute
	defaultPollTimeout  = 25
)

var (
	initNameRE     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	initCrewRE     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$`)
	initEnvKeyRE   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	initOperatorRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	initSafePathRE = regexp.MustCompile(`^/[A-Za-z0-9/._@+-]*$`)
)

// initDeps isolates external hooks so tests can drive init against a fake
// Telegram server and temporary home without duplicating harnesses.
type initDeps struct {
	newTG       func(token string) *tg.Client
	homeDir     func() (string, error)
	executable  func() (string, error)
	disableEcho func(*os.File) (func(), bool, error)
	pairCode    func() (string, error)
	now         func() time.Time
	getenv      func(string) string
	goos        string
	pairTimeout time.Duration
	pollTimeout int
}

func defaultInitDeps() initDeps {
	return initDeps{
		newTG:       tg.New,
		homeDir:     os.UserHomeDir,
		executable:  os.Executable,
		disableEcho: disableEcho,
		pairCode:    func() (string, error) { return randomHex(6) },
		now:         time.Now,
		getenv:      os.Getenv,
		goos:        runtime.GOOS,
		pairTimeout: defaultPairTimeout,
		pollTimeout: defaultPollTimeout,
	}
}

type initOptions struct {
	yard      string
	configDir string
	stateDir  string
	listen    string
	yardHome  string
	operator  string
	hookName  string
	userID    int64
	language  string
	timezone  string
	systemd   bool
	launchd   bool
	force     bool
}

type initService struct {
	kind  string
	label string
	path  string
	wrote bool
}

func initServiceFor(opts initOptions, home, goos string) initService {
	useLaunchd := opts.launchd || (!opts.systemd && goos == "darwin")
	if useLaunchd {
		label := "dev.yardr." + opts.yard + "-telegram"
		return initService{
			kind:  "launchd",
			label: label,
			path:  filepath.Join(home, "Library", "LaunchAgents", label+".plist"),
		}
	}
	unit := opts.yard + "-telegram.service"
	return initService{
		kind:  "systemd",
		label: unit,
		path:  filepath.Join(home, ".config", "systemd", "user", unit),
	}
}

func runInit(ctx context.Context, args []string, in io.Reader, out, errs io.Writer, deps initDeps) int {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	opts, err := parseInitFlags(args, errs, deps)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		if _, ok := err.(usageError); ok {
			return exitUsage
		}
		fmt.Fprintln(errs, "yardr-tg:", err)
		return exitFail
	}

	home, err := deps.homeDir()
	if err != nil || !filepath.IsAbs(home) {
		fmt.Fprintln(errs, "yardr-tg: no home directory")
		return exitFail
	}
	if err := opts.resolveAndValidate(home); err != nil {
		fmt.Fprintln(errs, "yardr-tg:", err)
		return exitFail
	}

	settingsPath := filepath.Join(opts.configDir, "telegram-bridge.toml")
	if !opts.force {
		if _, err := os.Lstat(settingsPath); err == nil {
			fmt.Fprintf(errs, "yardr-tg: init: %s already exists (pass --force to overwrite)\n", settingsPath)
			return exitFail
		}
	}

	if err := executeInit(ctx, opts, home, settingsPath, in, out, errs, deps); err != nil {
		fmt.Fprintln(errs, "yardr-tg:", err)
		return exitFor(err)
	}
	return 0
}

type usageError struct{ err error }

func (e usageError) Error() string { return e.err.Error() }

func parseInitFlags(args []string, errs io.Writer, _ initDeps) (initOptions, error) {
	fs := flag.NewFlagSet("yardr-tg init", flag.ContinueOnError)
	fs.SetOutput(errs)
	var opts initOptions
	fs.StringVar(&opts.yard, "yard", defaultInitYard, "yard name")
	fs.StringVar(&opts.configDir, "config-dir", "", "config directory (default ~/.config/<yard>-telegram)")
	fs.StringVar(&opts.stateDir, "state-dir", "", "state directory (default ~/.local/state/<yard>-telegram)")
	fs.StringVar(&opts.listen, "listen", defaultInitListen, "loopback HTTP listen address")
	fs.StringVar(&opts.yardHome, "yard-home", "", "yardr home directory (default ~/.yardr)")
	fs.StringVar(&opts.operator, "operator", "", "yard operator name (default $USER)")
	fs.StringVar(&opts.hookName, "hook-name", defaultInitHookName, "yard hook and source name")
	fs.Int64Var(&opts.userID, "user-id", 0, "paired Telegram user ID (skips interactive /start pairing)")
	fs.StringVar(&opts.language, "language", defaultInitLanguage, "UI language (en or ru)")
	fs.StringVar(&opts.timezone, "timezone", "", "IANA timezone or ±HH:MM offset (default local system timezone)")
	fs.BoolVar(&opts.systemd, "systemd", false, "write ~/.config/systemd/user/<yard>-telegram.service")
	fs.BoolVar(&opts.launchd, "launchd", false, "write ~/Library/LaunchAgents/dev.yardr.<yard>-telegram.plist")
	fs.BoolVar(&opts.force, "force", false, "overwrite existing telegram-bridge.toml")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return opts, flag.ErrHelp
		}
		return opts, usageError{err}
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(errs, "yardr-tg init: unexpected positional arguments")
		return opts, usageError{errors.New("unexpected arguments")}
	}
	return opts, nil
}

func (o *initOptions) resolveAndValidate(home string) error {
	if !initNameRE.MatchString(o.yard) {
		return errors.New("init: --yard is missing or malformed")
	}
	if !initNameRE.MatchString(o.hookName) {
		return errors.New("init: --hook-name is missing or malformed")
	}
	if o.operator == "" {
		o.operator = defaultOperator()
	}
	if !initOperatorRE.MatchString(o.operator) {
		return errors.New("init: --operator must match [a-z0-9][a-z0-9._-]{0,63}")
	}
	if o.language != "en" && o.language != "ru" {
		return errors.New(`init: --language must be "en" or "ru"`)
	}
	if o.timezone == "" {
		o.timezone = detectTimezone()
	}
	if _, err := config.ParseTimezone(o.timezone); err != nil {
		return fmt.Errorf("init: --timezone: %w", err)
	}
	if addr, ok := config.ParseLoopbackAddr(o.listen); !ok || addr.Kind != config.LoopbackNumeric {
		return errors.New("init: --listen must be <loopback address>:<port>")
	}
	if o.systemd && o.launchd {
		return errors.New("init: --systemd and --launchd cannot be used together")
	}
	if o.userID < 0 {
		return errors.New("init: --user-id must be a positive integer")
	}
	if o.configDir == "" {
		o.configDir = filepath.Join(home, ".config", o.yard+"-telegram")
	}
	if o.stateDir == "" {
		o.stateDir = filepath.Join(home, ".local", "state", o.yard+"-telegram")
	}
	if o.yardHome == "" {
		o.yardHome = filepath.Join(home, ".yardr")
	}
	for _, p := range []struct {
		flag string
		val  *string
	}{
		{"--config-dir", &o.configDir},
		{"--state-dir", &o.stateDir},
		{"--yard-home", &o.yardHome},
	} {
		expanded := filepath.Clean(config.ExpandHome(*p.val, home))
		if !initSafePathRE.MatchString(expanded) {
			return fmt.Errorf("init: %s must be an absolute path of letters, digits and ._@+-", p.flag)
		}
		*p.val = expanded
	}
	return nil
}

func defaultOperator() string {
	for _, cand := range []string{os.Getenv("USER"), currentUsername()} {
		c := strings.ToLower(strings.TrimSpace(cand))
		if initOperatorRE.MatchString(c) {
			return c
		}
	}
	return "operator"
}

func currentUsername() string {
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return ""
}

func detectTimezone() string {
	if tz := strings.TrimPrefix(strings.TrimSpace(os.Getenv("TZ")), ":"); tz != "" {
		if _, err := config.ParseTimezone(tz); err == nil {
			return tz
		}
	}
	for _, link := range []string{"/etc/localtime"} {
		if target, err := filepath.EvalSymlinks(link); err == nil {
			if _, zone, ok := strings.Cut(target, "zoneinfo/"); ok && zone != "" {
				if _, err := config.ParseTimezone(zone); err == nil {
					return zone
				}
			}
		}
	}
	if raw, err := os.ReadFile("/etc/timezone"); err == nil {
		if zone := strings.TrimSpace(string(raw)); zone != "" {
			if _, err := config.ParseTimezone(zone); err == nil {
				return zone
			}
		}
	}
	return "UTC"
}

func executeInit(ctx context.Context, opts initOptions, home, settingsPath string, in io.Reader, out, errs io.Writer, deps initDeps) error {
	if deps.disableEcho == nil {
		deps.disableEcho = disableEcho
	}
	if deps.pairCode == nil {
		deps.pairCode = func() (string, error) { return randomHex(6) }
	}
	if deps.now == nil {
		deps.now = time.Now
	}
	if deps.getenv == nil {
		deps.getenv = os.Getenv
	}
	if deps.goos == "" {
		deps.goos = runtime.GOOS
	}
	yardInfo, err := inspectYard(ctx, opts, deps.getenv)
	if err != nil {
		return err
	}
	sourceEnvPath := filepath.Join(opts.configDir, opts.hookName+".env")
	if yardInfo.crewEnvFile != "" && samePathOrFile(config.ExpandHome(yardInfo.crewEnvFile, home), sourceEnvPath) {
		return fmt.Errorf("init: %s is configured as crew %s's env_file (owned by yardr); unset or move the crew's env_file first (`yardr --home %s crew set %s --unset env_file`) and re-run init (other keys in the file are preserved next to the bridge file)",
			sourceEnvPath, yardInfo.crew, opts.yardHome, yardInfo.crew)
	}
	credEnv := sourceCredentialEnv(opts.hookName)
	// Inspect early so a conflicting <hook>.crew.env fails fast, but defer
	// the actual write to Step 3: an aborted Step 1/2 must not orphan it.
	pendingPreserve, err := inspectSharedBridgeEnv(sourceEnvPath, credEnv)
	if err != nil {
		return err
	}
	var preservedCrewEnv string
	reader := bufio.NewReader(in)

	// Step 1: Bot token & getMe (confirm echo suppression before prompting on a TTY).
	token, err := readTokenLine(in, reader, out, deps.disableEcho)
	if err != nil {
		return err
	}
	bot := deps.newTG(token)
	meCtx, cancelMe := context.WithTimeout(ctx, 30*time.Second)
	me, err := bot.GetMe(meCtx)
	cancelMe()
	if err != nil {
		return fmt.Errorf("init: telegram getMe failed: %w", err)
	}
	if me.ID < 1 || !initNameRE.MatchString(me.Username) {
		return errors.New("init: telegram getMe returned an incomplete bot profile")
	}
	fmt.Fprintf(out, "Verified bot @%s (bot_id=%d).\n", me.Username, me.ID)

	// Step 2: Auto-pair user_id / chat_id bound to this setup terminal unless --user-id was given.
	userID := opts.userID
	pairingUpdateID := int64(-1)
	if userID == 0 {
		code, err := deps.pairCode()
		if err != nil || strings.TrimSpace(code) == "" {
			return errors.New("init: failed to generate pairing code")
		}
		offset, err := drainPendingUpdates(ctx, bot)
		if err != nil {
			return err
		}
		startedAt := deps.now().Unix()
		fmt.Fprintf(out, "Step 2/4 — Send /start %s to @%s in Telegram (or open https://t.me/%s?start=%s; waiting up to %s)...\n",
			code, me.Username, me.Username, code, deps.pairTimeout.Round(time.Second))
		userID, pairingUpdateID, err = pairPrivateChat(ctx, bot, me.Username, opts.yard, code, offset, startedAt, errs, deps.pairTimeout, deps.pollTimeout)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Paired with Telegram user_id=%d (private chat).\n", userID)
	} else {
		fmt.Fprintf(out, "Step 2/4 — Using provided --user-id=%d (skipped Telegram pairing).\n", userID)
	}

	// Step 3: Write owner-only directories, secrets, source pack assets and minimal config.
	fmt.Fprintln(out, "Step 3/4 — Writing owner-only secrets and telegram-bridge.toml...")
	exe, err := deps.executable()
	if err != nil || exe == "" {
		return errors.New("init: cannot determine yardr-tg executable path")
	}
	hookSecret, err := randomHex(32)
	if err != nil {
		return errors.New("init: failed to generate hook secret")
	}
	callbackSecret, err := randomHex(32)
	if err != nil {
		return errors.New("init: failed to generate callback secret")
	}
	tokenPath := filepath.Join(opts.configDir, "token")
	hookSecretPath := filepath.Join(opts.configDir, "hook-secret")
	callbackSecretPath := filepath.Join(opts.configDir, "callback-secret")
	sourceYAMLPath := filepath.Join(opts.configDir, opts.hookName+"-source.yaml")
	hookURL := "http://" + yardInfo.hook.addr + "/hooks/" + opts.hookName

	cfgBytes := renderInitConfig(opts, me, userID, pairingUpdateID, tokenPath, callbackSecretPath, hookURL, hookSecretPath)
	if _, err := config.Parse(cfgBytes, settingsPath, home); err != nil {
		return fmt.Errorf("init: generated settings failed validation: %w", err)
	}
	sourceYAML := renderSourceDeclaration(opts, exe)

	for _, dir := range []string{opts.configDir, opts.stateDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("init: cannot create directory %s", dir)
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			return fmt.Errorf("init: cannot set 0700 on %s", dir)
		}
	}

	for _, p := range []string{settingsPath, tokenPath, hookSecretPath, callbackSecretPath, sourceEnvPath, sourceYAMLPath} {
		if st, err := os.Lstat(p); err == nil && st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("init: refusing to write symlink: %s", p)
		}
	}
	if err := writePrivateFile(settingsPath, cfgBytes, opts.force); err != nil {
		return err
	}
	for _, f := range []struct {
		path string
		data []byte
	}{
		{tokenPath, []byte(token + "\n")},
		{hookSecretPath, []byte(hookSecret + "\n")},
		{callbackSecretPath, []byte(callbackSecret + "\n")},
	} {
		if err := writePrivateFile(f.path, f.data, true); err != nil {
			return err
		}
	}
	// Preserve the shared bridge env only now, right before rotating it.
	if pendingPreserve.path != "" {
		if err := writePrivateFile(pendingPreserve.path, pendingPreserve.raw, false); err != nil {
			return fmt.Errorf("init: cannot preserve %s credentials at %s", sourceEnvPath, pendingPreserve.path)
		}
		preservedCrewEnv = pendingPreserve.path
	}
	for _, f := range []struct {
		path string
		data []byte
	}{
		{sourceEnvPath, []byte(credEnv + "=" + callbackSecret + "\n")},
		{sourceYAMLPath, sourceYAML},
	} {
		if err := writePrivateFile(f.path, f.data, true); err != nil {
			return err
		}
	}
	cfg, err := config.Load(settingsPath, home)
	if err != nil {
		return fmt.Errorf("init: written settings failed config.Load: %w", err)
	}
	bundle, err := bundledSkills(cfg.Mini.Enabled)
	if err != nil {
		return err
	}
	if err := bundle.write(filepath.Join(opts.configDir, "skills")); err != nil {
		return err
	}
	fmt.Fprintf(out, "Wrote %s (0600) and secrets in %s (0700).\n", settingsPath, opts.configDir)

	// Step 4: Optional systemd --user unit (Linux) or launchd LaunchAgent (macOS).
	svc := initServiceFor(opts, home, deps.goos)
	writeSvc := opts.systemd || opts.launchd
	if !writeSvc {
		if svc.kind == "launchd" {
			fmt.Fprintf(out, "Step 4/4 — Write launchd LaunchAgent %s? [y/N]: ", svc.path)
		} else {
			fmt.Fprintf(out, "Step 4/4 — Write systemd user unit %s? [y/N]: ", svc.path)
		}
		writeSvc = readYesNo(reader)
	} else if svc.kind == "launchd" {
		fmt.Fprintf(out, "Step 4/4 — Writing launchd LaunchAgent %s...\n", svc.path)
	} else {
		fmt.Fprintf(out, "Step 4/4 — Writing systemd user unit %s...\n", svc.path)
	}
	if writeSvc {
		var err error
		if svc.kind == "launchd" {
			err = writeLaunchdPlist(svc.path, svc.label, settingsPath, opts.stateDir, exe)
		} else {
			err = writeSystemdUnit(svc.path, opts.yard, settingsPath, exe)
		}
		if err != nil {
			return err
		}
		svc.wrote = true
		fmt.Fprintf(out, "Wrote %s.\n", svc.path)
	}

	// Step 5: Complete copy-paste next steps (paths only, never secret values).
	printNextSteps(out, opts, home, exe, userID, settingsPath, hookSecretPath, sourceEnvPath, sourceYAMLPath, bundle, yardInfo, svc, preservedCrewEnv)
	return nil
}

// pendingBridgePreserve is a deferred <hook>.crew.env write: the inspected
// bytes and target path, written in Step 3 right before rotating the bridge
// file. A zero value means there is nothing unrelated to keep.
type pendingBridgePreserve struct {
	path string
	raw  []byte
}

// inspectSharedBridgeEnv checks whether a pre-existing bridge env file holds
// keys unrelated to the bridge (it was the crew's shared env_file before the
// operator unset it). It performs every check but writes nothing; the caller
// copies the returned bytes to the returned path (0600, no-clobber) in Step 3
// right before rotating the bridge file, so an aborted Step 1/2 leaves no
// orphaned <hook>.crew.env behind to block the retry.
func inspectSharedBridgeEnv(sourceEnvPath, credEnv string) (pendingBridgePreserve, error) {
	st, err := os.Lstat(sourceEnvPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return pendingBridgePreserve{}, nil
		}
		return pendingBridgePreserve{}, fmt.Errorf("init: cannot inspect %s", sourceEnvPath)
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return pendingBridgePreserve{}, nil // the write step refuses symlinks with its own error
	}
	if st.Size() > maxHookEnvFileBytes {
		return pendingBridgePreserve{}, fmt.Errorf("init: %s exceeds size limit", sourceEnvPath)
	}
	raw, err := os.ReadFile(sourceEnvPath)
	if err != nil {
		return pendingBridgePreserve{}, fmt.Errorf("init: cannot read %s", sourceEnvPath)
	}
	unrelated := false
	for _, rawLine := range strings.Split(string(raw), "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, _, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(k) != credEnv {
			unrelated = true
			break
		}
	}
	if !unrelated {
		return pendingBridgePreserve{}, nil
	}
	preserved := strings.TrimSuffix(sourceEnvPath, ".env") + ".crew.env"
	if _, err := os.Lstat(preserved); err == nil {
		return pendingBridgePreserve{}, fmt.Errorf("init: %s holds unrelated credentials but %s already exists; move it aside and re-run init", sourceEnvPath, preserved)
	}
	return pendingBridgePreserve{path: preserved, raw: raw}, nil
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func printNextSteps(out io.Writer, opts initOptions, home, exePath string, userID int64, settingsPath, hookSecretPath, sourceEnvPath, sourceYAMLPath string, bundle skillBundle, yardInfo yardInspection, svc initService, preservedCrewEnv string) {
	yardr := "yardr --home " + opts.yardHome
	crew := yardInfo.crew
	if crew == "" {
		crew = "yardmaster"
	}
	credEnv := sourceCredentialEnv(opts.hookName)
	hookInfo := yardInfo.hook
	fmt.Fprintln(out)
	fmt.Fprintln(out, "Next steps — run these commands to finish wiring yardr:")
	fmt.Fprintln(out)
	fmt.Fprintln(out, "# 1. Wire the yardr side (secrets stay in 0600 files):")
	fmt.Fprintf(out, "%s source add %s\n", yardr, sourceYAMLPath)
	fmt.Fprintf(out, "%s source set %s env_file=%s\n", yardr, opts.hookName, sourceEnvPath)
	fmt.Fprintf(out, "%s source grant %s send --crew %s\n", yardr, opts.hookName, crew)
	fmt.Fprintf(out, "%s source grant %s react --crew %s\n", yardr, opts.hookName, crew)
	fmt.Fprintf(out, "%s source grant %s pin --crew %s\n", yardr, opts.hookName, crew)
	fmt.Fprintf(out, "%s source grant %s unpin --crew %s\n", yardr, opts.hookName, crew)
	switch argv, state := buildCrewEnvCommand(yardInfo.crewEnvCommand, home, exePath, sourceEnvPath); state {
	case "set":
		raw, _ := json.Marshal(argv)
		fmt.Fprintf(out, "%s crew set %s %s\n", yardr, crew, shellSingleQuote("env_command="+string(raw)))
	case "already":
		fmt.Fprintf(out, "# %s env_command already reads %s; %s was updated in place (restart the crew session if running).\n", crew, sourceEnvPath, credEnv)
	default:
		fmt.Fprintf(out, "# %s already has a custom env_command; emit %s from %s there so yardr reply and thread show can authenticate.\n", crew, credEnv, sourceEnvPath)
	}
	if preservedCrewEnv != "" {
		fmt.Fprintf(out, "# %s held unrelated credentials; they were preserved at %s (0600). Point the crew there:\n", sourceEnvPath, preservedCrewEnv)
		fmt.Fprintf(out, "%s crew set %s env_file=%s\n", yardr, crew, preservedCrewEnv)
	}
	fmt.Fprintf(out, "%s hook add %s --source %s --secret-file %s\n", yardr, opts.hookName, opts.hookName, hookSecretPath)
	fmt.Fprintf(out, "%s subscribe %s %s --scope all\n", yardr, crew, opts.hookName)
	fmt.Fprintf(out, "%s user identity %s --source %s --id %d\n", yardr, opts.operator, opts.hookName, userID)
	fmt.Fprintln(out, i18n.MustFor(opts.language).T("skills.init", nil))
	fmt.Fprintln(out, bundle.addLoop(filepath.Join(opts.configDir, "skills"), yardr))
	switch hookInfo.mode {
	case hookListenerActive:
		fmt.Fprintf(out, "# Existing yardr hook listener active at %s (%s); keeping it unchanged.\n", hookInfo.raw, hookInfo.source)
		fmt.Fprintf(out, "%s doctor\n", yardr)
	case hookListenerEnv:
		fmt.Fprintf(out, "# Activate %s (%s) on next yardr server start and verify:\n", hookInfo.source, hookInfo.raw)
		fmt.Fprintf(out, "%s server stop || true\n", yardr)
		fmt.Fprintf(out, "%s server start\n", yardr)
		fmt.Fprintf(out, "%s doctor\n", yardr)
	case hookListenerSetting:
		fmt.Fprintf(out, "# Activate existing hook_addr (%s) on next yardr server start and verify:\n", hookInfo.raw)
		fmt.Fprintf(out, "%s server stop || true\n", yardr)
		fmt.Fprintf(out, "%s server start\n", yardr)
		fmt.Fprintf(out, "%s doctor\n", yardr)
	default:
		fmt.Fprintln(out, "# Enable the yardr hook listener, restart the server to activate it, and verify:")
		fmt.Fprintf(out, "%s settings set hook_addr %s\n", yardr, hookInfo.addr)
		fmt.Fprintf(out, "%s server stop || true\n", yardr)
		fmt.Fprintf(out, "%s server start\n", yardr)
		fmt.Fprintf(out, "%s doctor\n", yardr)
	}
	fmt.Fprintln(out)
	switch {
	case svc.wrote && svc.kind == "launchd":
		fmt.Fprintln(out, "# 2. Verify settings, secrets, yard.sock, hook listener and Telegram, then start the launchd LaunchAgent:")
		fmt.Fprintf(out, "yardr-tg check --settings %s && launchctl bootstrap gui/$(id -u) %s && launchctl kickstart -k gui/$(id -u)/%s\n", settingsPath, svc.path, svc.label)
	case svc.wrote:
		fmt.Fprintln(out, "# 2. Verify settings, secrets, yard.sock, hook listener and Telegram, then start the systemd --user bridge service:")
		fmt.Fprintf(out, "yardr-tg check --settings %s && systemctl --user daemon-reload && systemctl --user enable --now %s\n", settingsPath, svc.label)
	default:
		flagHint := "--systemd"
		if svc.kind == "launchd" {
			flagHint = "--launchd"
		}
		fmt.Fprintf(out, "# 2. Verify settings, secrets, yard.sock, hook listener and Telegram, then start the bridge (or re-run init with %s --force):\n", flagHint)
		fmt.Fprintf(out, "yardr-tg check --settings %s && yardr-tg serve --settings %s\n", settingsPath, settingsPath)
	}
}
