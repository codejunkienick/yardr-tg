package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/template"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
	"yardr-tg/skills"
)

// sourceCredentialEnv returns a deterministic, collision-free environment
// variable name for hookName's callback bearer so multiple bridges serving the
// same crew never collide on one variable.
func sourceCredentialEnv(hookName string) string {
	if hookName == defaultInitHookName {
		return "TGBRIDGE_SECRET"
	}
	var b strings.Builder
	needsHash := false
	for i := 0; i < len(hookName); i++ {
		c := hookName[i]
		switch {
		case c >= 'a' && c <= 'z':
			b.WriteByte(c - 'a' + 'A')
		case c >= '0' && c <= '9':
			b.WriteByte(c)
		case c >= 'A' && c <= 'Z':
			b.WriteByte(c)
			needsHash = true
		default:
			b.WriteByte('_')
			needsHash = true
		}
	}
	if needsHash {
		sum := sha256.Sum256([]byte(hookName))
		return fmt.Sprintf("TGBRIDGE_%s_%X_SECRET", b.String(), sum[:3])
	}
	return "TGBRIDGE_" + b.String() + "_SECRET"
}

func parseConfigStringList(v any) []string {
	switch x := v.(type) {
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if s, ok := item.(string); ok {
				out = append(out, s)
			} else {
				out = append(out, fmt.Sprint(item))
			}
		}
		return out
	case []string:
		return append([]string(nil), x...)
	case string:
		return strings.Fields(x)
	default:
		return nil
	}
}

func samePathOrFile(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	return config.SameFile(a, b)
}

// buildCrewEnvCommand computes the crew env_command argv for yardr-tg hook-env.
// It returns state "set" with argv to apply, "already" when sourceEnvPath is
// already wired, or "custom" when an unrelated env_command is configured.
func buildCrewEnvCommand(existing []string, home, exePath, sourceEnvPath string) ([]string, string) {
	if len(existing) == 0 {
		return []string{exePath, "hook-env", "--file", sourceEnvPath}, "set"
	}
	if len(existing) < 2 || existing[1] != "hook-env" {
		return nil, "custom"
	}
	files, err := parseHookEnvArgs(existing[2:])
	if err != nil {
		return nil, "custom"
	}
	for _, f := range files {
		if samePathOrFile(config.ExpandHome(f, home), sourceEnvPath) {
			return nil, "already"
		}
	}
	argv := make([]string, 0, 2+2*(len(files)+1))
	argv = append(argv, existing[0], "hook-env")
	for _, f := range files {
		argv = append(argv, "--file", f)
	}
	argv = append(argv, "--file", sourceEnvPath)
	return argv, "set"
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

//go:embed source_declaration.yaml.tmpl
var sourceDeclarationRaw string

var sourceDeclarationTmpl = template.Must(
	template.New("source").Funcs(template.FuncMap{"quote": strconv.Quote}).Parse(sourceDeclarationRaw),
)

// renderSourceDeclaration builds a complete yardr declared source YAML for the
// selected source name, loopback listen address and yardr-tg binary path.
func renderSourceDeclaration(opts initOptions, exePath string) []byte {
	var b bytes.Buffer
	err := sourceDeclarationTmpl.Execute(&b, struct {
		HookName string
		About    string
		Base     string
		CredEnv  string
		ExePath  string
	}{
		HookName: opts.hookName,
		About:    fmt.Sprintf("Telegram bridge (%s)", opts.yard),
		Base:     "http://" + opts.listen,
		CredEnv:  sourceCredentialEnv(opts.hookName),
		ExePath:  exePath,
	})
	if err != nil {
		panic(err)
	}
	return b.Bytes()
}

// writeEmbeddedSkills materializes bundled skills into <configDir>/skills so
// binary-only installs have real local skill paths to pass to `yardr skill add`.
func writeEmbeddedSkills(configDir string) (string, error) {
	skillsDir := filepath.Join(configDir, "skills")
	if err := os.MkdirAll(skillsDir, 0o700); err != nil {
		return "", fmt.Errorf("init: cannot create skills directory %s", skillsDir)
	}
	if err := os.Chmod(skillsDir, 0o700); err != nil {
		return "", fmt.Errorf("init: cannot set 0700 on %s", skillsDir)
	}
	entries, err := fs.ReadDir(skills.FS, ".")
	if err != nil {
		return "", errors.New("init: cannot read bundled skills")
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), "telegram-") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		data, err := fs.ReadFile(skills.FS, name+"/SKILL.md")
		if err != nil {
			return "", fmt.Errorf("init: cannot read bundled skill %s", name)
		}
		dir := filepath.Join(skillsDir, name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", fmt.Errorf("init: cannot create skill directory %s", dir)
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			return "", fmt.Errorf("init: cannot set 0700 on %s", dir)
		}
		if err := writePrivateFile(filepath.Join(dir, "SKILL.md"), data, true); err != nil {
			return "", err
		}
	}
	return skillsDir, nil
}

type hookListenerMode int

const (
	hookListenerDefault hookListenerMode = iota
	hookListenerActive
	hookListenerEnv
	hookListenerSetting
)

type hookListener struct {
	addr   string
	raw    string
	source string
	mode   hookListenerMode
}

type yardInspection struct {
	hook           hookListener
	crew           string
	crewEnvFile    string
	crewEnvCommand []string
}

func yardExists(yardHome string) bool {
	for _, name := range []string{"yard.db", "yard.sock"} {
		if _, err := os.Lstat(filepath.Join(yardHome, name)); err == nil {
			return true
		}
	}
	return false
}

// inspectYard verifies the target yard's hook listener, settings, and existing
// source/hook names so init never targets a failed listener, never overwrites
// hook_addr on an unreachable existing yard, and never silently clobbers an
// existing source or hook of the same name.
func inspectYard(ctx context.Context, opts initOptions, getenv func(string) string) (yardInspection, error) {
	res := yardInspection{crew: "yardmaster"}
	if !yardExists(opts.yardHome) {
		if envAddr := strings.TrimSpace(getenv("YARDR_HOOK_ADDR")); envAddr != "" {
			norm, ambiguous, ok := parseConcreteLoopback(envAddr)
			if ambiguous {
				return yardInspection{}, errors.New("init: YARDR_HOOK_ADDR uses ambiguous hostname localhost; set a numeric loopback address (e.g. 127.0.0.1 or [::1])")
			}
			if !ok {
				return yardInspection{}, errors.New("init: YARDR_HOOK_ADDR is not a loopback-reachable host:port")
			}
			res.hook = hookListener{addr: norm, raw: envAddr, source: "YARDR_HOOK_ADDR", mode: hookListenerEnv}
			return res, nil
		}
		res.hook = hookListener{addr: defaultInitHookAddr, raw: defaultInitHookAddr, source: "hook_addr", mode: hookListenerDefault}
		return res, nil
	}

	sock := filepath.Join(opts.yardHome, "yard.sock")
	yc, err := yard.NewClient(yard.Options{
		Socket:     sock,
		Timeout:    2 * time.Second,
		RetryFor:   100 * time.Millisecond,
		RetryEvery: 20 * time.Millisecond,
	})
	if err != nil {
		return yardInspection{}, fmt.Errorf("init: existing yard at %s cannot be inspected; start it with `yardr --home %s server start` and re-run init", opts.yardHome, opts.yardHome)
	}
	settings, err := yc.Settings(ctx)
	if err != nil {
		return yardInspection{}, fmt.Errorf("init: existing yard at %s is not running or cannot read settings; start it with `yardr --home %s server start` and re-run init", opts.yardHome, opts.yardHome)
	}
	if ym := strings.TrimSpace(settings["yardmaster"]); ym != "" {
		if !initCrewRE.MatchString(ym) {
			return yardInspection{}, fmt.Errorf("init: yardmaster setting on yard %s is malformed", opts.yardHome)
		}
		res.crew = ym
	}
	if cm, err := yc.GetCrew(ctx, res.crew); err == nil && cm != nil && cm.Config != nil {
		if v, _ := cm.Config["env_file"].(string); strings.TrimSpace(v) != "" {
			res.crewEnvFile = strings.TrimSpace(v)
		}
		res.crewEnvCommand = parseConfigStringList(cm.Config["env_command"])
	}

	if !opts.force {
		sources, err := yc.Sources(ctx)
		if err != nil {
			return yardInspection{}, fmt.Errorf("init: cannot list existing sources on yard %s (%w)", opts.yardHome, err)
		}
		hooks, err := yc.Hooks(ctx)
		if err != nil {
			return yardInspection{}, fmt.Errorf("init: cannot list existing hooks on yard %s (%w)", opts.yardHome, err)
		}
		var hasSource, hasHook bool
		for _, s := range sources {
			if s.Name == opts.hookName {
				hasSource = true
				break
			}
		}
		for _, h := range hooks {
			if h.Name == opts.hookName || h.Source == opts.hookName {
				hasHook = true
				break
			}
		}
		if hasSource || hasHook {
			what := "hook"
			if hasSource && hasHook {
				what = "source and hook"
			} else if hasSource {
				what = "source"
			}
			return yardInspection{}, fmt.Errorf("init: yard %s already has a %s named %q (pass a distinct --hook-name, or --force to replace)", opts.yardHome, what, opts.hookName)
		}
	}

	if active, ok, err := readActiveHooksState(opts.yardHome, true); err != nil {
		return yardInspection{}, err
	} else if ok {
		res.hook = active
		return res, nil
	}

	if envAddr := strings.TrimSpace(getenv("YARDR_HOOK_ADDR")); envAddr != "" {
		norm, ambiguous, ok := parseConcreteLoopback(envAddr)
		if ambiguous {
			return yardInspection{}, errors.New("init: YARDR_HOOK_ADDR uses ambiguous hostname localhost; set a numeric loopback address (e.g. 127.0.0.1 or [::1])")
		}
		if !ok {
			return yardInspection{}, errors.New("init: YARDR_HOOK_ADDR is not a loopback-reachable host:port")
		}
		res.hook = hookListener{addr: norm, raw: envAddr, source: "YARDR_HOOK_ADDR", mode: hookListenerEnv}
		return res, nil
	}

	if setAddr := strings.TrimSpace(settings["hook_addr"]); setAddr != "" {
		norm, ambiguous, ok := parseConcreteLoopback(setAddr)
		if ambiguous {
			return yardInspection{}, errors.New("init: yard hook_addr setting uses ambiguous hostname localhost; set a numeric loopback address (e.g. 127.0.0.1 or [::1])")
		}
		if !ok {
			return yardInspection{}, errors.New("init: yard hook_addr setting is not a loopback-reachable host:port")
		}
		res.hook = hookListener{addr: norm, raw: setAddr, source: "hook_addr", mode: hookListenerSetting}
		return res, nil
	}

	res.hook = hookListener{addr: defaultInitHookAddr, raw: defaultInitHookAddr, source: "hook_addr", mode: hookListenerDefault}
	return res, nil
}

func readActiveHooksState(yardHome string, serverRunning bool) (hookListener, bool, error) {
	raw, err := os.ReadFile(filepath.Join(yardHome, "hooks.state"))
	if err != nil {
		return hookListener{}, false, nil
	}
	var st struct {
		Addr  string `json:"addr"`
		From  string `json:"from"`
		Error string `json:"error"`
		PID   int    `json:"pid"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return hookListener{}, false, nil
	}
	if !serverRunning {
		if st.PID <= 0 || !sameServerPID(yardHome, st.PID) || !pidAlive(st.PID) {
			return hookListener{}, false, nil
		}
	} else if st.PID > 0 && !sameServerPID(yardHome, st.PID) {
		return hookListener{}, false, nil
	}
	if strings.TrimSpace(st.Error) != "" {
		return hookListener{}, false, errors.New("init: yard hook listener failed to start (hooks.state reports a listener error); inspect yardr doctor, free the port or update hook_addr, and restart the yard server")
	}
	if strings.TrimSpace(st.Addr) == "" {
		return hookListener{}, false, nil
	}
	norm, ambiguous, ok := parseConcreteLoopback(st.Addr)
	if ambiguous {
		return hookListener{}, false, errors.New("init: active yard hook listener uses ambiguous hostname localhost; set a numeric loopback hook_addr (e.g. 127.0.0.1 or [::1]) and restart the yard server")
	}
	if !ok {
		return hookListener{}, false, errors.New("init: active yard hook listener is not loopback-reachable")
	}
	src := strings.TrimSpace(st.From)
	if src == "" {
		src = "hook_addr"
	}
	return hookListener{addr: norm, raw: strings.TrimSpace(st.Addr), source: src, mode: hookListenerActive}, true, nil
}

func sameServerPID(yardHome string, want int) bool {
	b, err := os.ReadFile(filepath.Join(yardHome, "server.pid"))
	if err != nil {
		return true
	}
	got, err := strconv.Atoi(strings.TrimSpace(string(b)))
	return err == nil && got == want
}

// parseConcreteLoopback resolves a yard listener bind address into an
// unambiguous canonical loopback address (127.0.0.1 or ::1). A literal
// localhost bind is reported as ambiguous because Go's net.Listen picks one
// address family without recording which one in hooks.state.
func parseConcreteLoopback(raw string) (addr string, ambiguous, ok bool) {
	a, parsed := config.ParseLoopbackAddr(strings.TrimSpace(raw))
	if !parsed {
		return "", false, false
	}
	if a.Kind == config.LoopbackLocalhost {
		return "", true, false
	}
	if !a.Canonical {
		return "", false, false
	}
	return a.Addr(), false, true
}

func writePrivateFile(path string, data []byte, force bool) error {
	if st, err := os.Lstat(path); err == nil {
		if st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("init: refusing to write symlink: %s", path)
		}
		if !force {
			return fmt.Errorf("init: %s already exists (pass --force to overwrite)", path)
		}
	}
	if !force {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			if errors.Is(err, os.ErrExist) {
				return fmt.Errorf("init: %s already exists (pass --force to overwrite)", path)
			}
			return fmt.Errorf("init: cannot write %s", path)
		}
		werr := f.Chmod(0o600)
		if werr == nil {
			_, werr = f.Write(data)
		}
		if werr == nil {
			werr = f.Sync()
		}
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			return fmt.Errorf("init: cannot write %s", path)
		}
		return nil
	}
	// Replace atomically via a fresh 0600 temp file so secrets are never written
	// into a pre-existing file with wider permissions.
	tmp, err := os.CreateTemp(filepath.Dir(path), ".yardr-tg-init-*")
	if err != nil {
		return fmt.Errorf("init: cannot write %s", path)
	}
	tmpPath := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }
	werr := tmp.Chmod(0o600)
	if werr == nil {
		_, werr = tmp.Write(data)
	}
	if werr == nil {
		werr = tmp.Sync()
	}
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		cleanup()
		return fmt.Errorf("init: cannot write %s", path)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		cleanup()
		return fmt.Errorf("init: cannot write %s", path)
	}
	return nil
}

func renderInitConfig(opts initOptions, me *tg.User, userID, pairingUpdateID int64, tokenPath, callbackSecretPath, hookURL, hookSecretPath string) []byte {
	var b bytes.Buffer
	fmt.Fprintln(&b, "# Generated by yardr-tg init")
	fmt.Fprintf(&b, "yard = %s\n", strconv.Quote(opts.yard))
	fmt.Fprintf(&b, "state_dir = %s\n", strconv.Quote(opts.stateDir))
	fmt.Fprintf(&b, "token_file = %s\n", strconv.Quote(tokenPath))
	fmt.Fprintf(&b, "callback_secret_file = %s\n", strconv.Quote(callbackSecretPath))
	fmt.Fprintf(&b, "language = %s\n", strconv.Quote(opts.language))
	fmt.Fprintf(&b, "timezone = %s\n", strconv.Quote(opts.timezone))
	if pairingUpdateID >= 0 {
		fmt.Fprintf(&b, "pairing_update_id = %d\n", pairingUpdateID)
	}
	fmt.Fprintln(&b)
	fmt.Fprintln(&b, "[bot]")
	fmt.Fprintf(&b, "bot_id = %d\n", me.ID)
	fmt.Fprintf(&b, "user_id = %d\n", userID)
	fmt.Fprintf(&b, "chat_id = %d\n", userID)
	fmt.Fprintf(&b, "account_id = %s\n", strconv.Quote(me.Username))
	fmt.Fprintln(&b)
	fmt.Fprintln(&b, "[http]")
	fmt.Fprintf(&b, "listen = %s\n", strconv.Quote(opts.listen))
	fmt.Fprintln(&b)
	fmt.Fprintln(&b, "[yardr]")
	fmt.Fprintf(&b, "hook_url = %s\n", strconv.Quote(hookURL))
	fmt.Fprintf(&b, "hook_secret_file = %s\n", strconv.Quote(hookSecretPath))
	fmt.Fprintf(&b, "source = %s\n", strconv.Quote(opts.hookName))
	fmt.Fprintf(&b, "home = %s\n", strconv.Quote(opts.yardHome))
	fmt.Fprintf(&b, "operator = %s\n", strconv.Quote(opts.operator))
	fmt.Fprintln(&b, "cards = true")
	fmt.Fprintln(&b)
	fmt.Fprintln(&b, "[topics]")
	fmt.Fprintln(&b, "auto = true")
	fmt.Fprintln(&b)
	fmt.Fprintln(&b, "[reactions]")
	fmt.Fprintln(&b, `seen = "👀"`)
	fmt.Fprintln(&b, `done = "👌"`)
	return b.Bytes()
}

func writeSystemdUnit(unitPath, yard, settingsPath, exePath string) error {
	if err := os.MkdirAll(filepath.Dir(unitPath), 0o700); err != nil {
		return fmt.Errorf("init: cannot create systemd user directory for %s", unitPath)
	}
	if st, err := os.Lstat(unitPath); err == nil && st.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("init: refusing to write symlink: %s", unitPath)
	}
	unit := fmt.Sprintf(`[Unit]
Description=yardr-tg Telegram bridge (%s)
After=network-online.target
Wants=network-online.target

[Service]
Type=exec
Environment=TELEGRAM_BRIDGE_SETTINGS=%s
ExecStart=%s serve
Restart=on-failure
RestartSec=5
# Exit 2 is Telegram's 409 Conflict (another poller has this bot): do not loop.
RestartPreventExitStatus=2
UMask=0077
NoNewPrivileges=yes
LockPersonality=yes
RestrictRealtime=yes
RestrictSUIDSGID=yes
SystemCallArchitectures=native

[Install]
WantedBy=default.target
`, yard, settingsPath, exePath)
	if err := os.WriteFile(unitPath, []byte(unit), 0o644); err != nil {
		return fmt.Errorf("init: cannot write %s", unitPath)
	}
	return nil
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func writeLaunchdPlist(plistPath, label, settingsPath, stateDir, exePath string) error {
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o700); err != nil {
		return fmt.Errorf("init: cannot create LaunchAgents directory for %s", plistPath)
	}
	if st, err := os.Lstat(plistPath); err == nil && st.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("init: refusing to write symlink: %s", plistPath)
	}
	stdoutLog := filepath.Join(stateDir, "yardr-tg.log")
	stderrLog := filepath.Join(stateDir, "yardr-tg.err.log")
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string>
		<string>serve</string>
	</array>
	<key>EnvironmentVariables</key>
	<dict>
		<key>TELEGRAM_BRIDGE_SETTINGS</key>
		<string>%s</string>
	</dict>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<!-- launchd cannot exclude exit 2 (Telegram 409 Conflict); ThrottleInterval bounds restarts. -->
	<key>ThrottleInterval</key>
	<integer>10</integer>
	<key>Umask</key>
	<integer>63</integer>
	<key>StandardOutPath</key>
	<string>%s</string>
	<key>StandardErrorPath</key>
	<string>%s</string>
</dict>
</plist>
`, xmlEscape(label), xmlEscape(exePath), xmlEscape(settingsPath), xmlEscape(stdoutLog), xmlEscape(stderrLog))
	if err := os.WriteFile(plistPath, []byte(plist), 0o644); err != nil {
		return fmt.Errorf("init: cannot write %s", plistPath)
	}
	return nil
}
