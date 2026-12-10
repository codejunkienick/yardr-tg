package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"yardr-tg/internal/config"
	"yardr-tg/internal/testutil"
	"yardr-tg/internal/tg"
)

const testPairCode = "a1b2c3d4e5f6"
const testNowUnix = int64(1_700_000_000)

func initTestDeps(t *testing.T, home string) (*testutil.Telegram, initDeps) {
	t.Helper()
	fake, baseClient := testutil.NewTelegram(t)
	fake.Reply = func(w http.ResponseWriter, c testutil.Call) bool {
		if c.Method == "getMe" {
			testutil.JSON(w, 200, map[string]any{
				"ok": true,
				"result": map[string]any{
					"id": 987654321, "is_bot": true, "first_name": "YardBot", "username": "myyard_bot",
				},
			})
			return true
		}
		return false
	}
	deps := initDeps{
		newTG: func(token string) *tg.Client {
			return &tg.Client{BaseURL: baseClient.BaseURL, Token: token, HTTP: baseClient.HTTP, RequestTimeout: 5 * time.Second}
		},
		homeDir:     func() (string, error) { return home, nil },
		executable:  func() (string, error) { return "/usr/local/bin/yardr-tg", nil },
		disableEcho: disableEcho,
		pairCode:    func() (string, error) { return testPairCode, nil },
		now:         func() time.Time { return time.Unix(testNowUnix, 0) },
		getenv:      func(string) string { return "" },
		goos:        "linux",
		pairTimeout: 500 * time.Millisecond,
		pollTimeout: 0,
	}
	return fake, deps
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if got := st.Mode().Perm(); got != want {
		t.Fatalf("%s mode %#o, want %#o", path, got, want)
	}
}

func assertNoSecretLeak(t *testing.T, combined string, secrets ...string) {
	t.Helper()
	for _, s := range secrets {
		if s != "" && strings.Contains(combined, s) {
			t.Fatalf("secret leaked in output")
		}
		if _, half, ok := strings.Cut(s, ":"); ok && half != "" && strings.Contains(combined, half) {
			t.Fatalf("token secret half leaked in output")
		}
	}
}

func TestInitEndToEnd(t *testing.T) {
	const rawToken = "987654321:SUPER_SECRET_BOT_TOKEN_XYZ"
	cases := []struct {
		name        string
		args        []string
		stdin       string
		pushUpdate  bool
		wantYard    string
		wantHook    string
		wantUser    int64
		wantPairID  int64
		wantLang    string
		wantTZ      string
		wantListen  string
		goos        string
		wantUnit    bool
		wantLaunchd bool
	}{
		{
			name:       "interactive_pair_and_systemd_prompt",
			args:       []string{"--operator", "alice", "--timezone", "UTC"},
			stdin:      rawToken + "\ny\n",
			pushUpdate: true,
			wantYard:   "myyard",
			wantHook:   "tgbridge",
			wantUser:   5551234,
			wantPairID: 44,
			wantLang:   "en",
			wantTZ:     "UTC",
			wantListen: "127.0.0.1:8765",
			wantUnit:   true,
		},
		{
			name:       "noninteractive_user_id_and_flags",
			args:       []string{"--yard", "ops", "--user-id", "777888", "--listen", "127.0.0.1:8899", "--operator", "bob", "--hook-name", "tgops", "--language", "ru", "--timezone", "Europe/Berlin", "--systemd"},
			stdin:      rawToken + "\n",
			wantYard:   "ops",
			wantHook:   "tgops",
			wantUser:   777888,
			wantPairID: -1,
			wantLang:   "ru",
			wantTZ:     "Europe/Berlin",
			wantListen: "127.0.0.1:8899",
			wantUnit:   true,
		},
		{
			name:       "decline_systemd_puts_serve_last",
			args:       []string{"--user-id", "4242", "--operator", "alice", "--timezone", "UTC"},
			stdin:      rawToken + "\nn\n",
			wantYard:   "myyard",
			wantHook:   "tgbridge",
			wantUser:   4242,
			wantPairID: -1,
			wantLang:   "en",
			wantTZ:     "UTC",
			wantListen: "127.0.0.1:8765",
			wantUnit:   false,
		},
		{
			name:        "darwin_prompt_writes_launchd",
			args:        []string{"--yard", "mac", "--user-id", "4242", "--operator", "alice", "--timezone", "UTC"},
			stdin:       rawToken + "\ny\n",
			wantYard:    "mac",
			wantHook:    "tgbridge",
			wantUser:    4242,
			wantPairID:  -1,
			wantLang:    "en",
			wantTZ:      "UTC",
			wantListen:  "127.0.0.1:8765",
			goos:        "darwin",
			wantLaunchd: true,
		},
		{
			name:        "launchd_flag_writes_plist",
			args:        []string{"--yard", "ops", "--user-id", "4242", "--operator", "alice", "--timezone", "UTC", "--launchd"},
			stdin:       rawToken + "\n",
			wantYard:    "ops",
			wantHook:    "tgbridge",
			wantUser:    4242,
			wantPairID:  -1,
			wantLang:    "en",
			wantTZ:      "UTC",
			wantListen:  "127.0.0.1:8765",
			wantLaunchd: true,
		},
		{
			name:       "darwin_decline_launchd",
			args:       []string{"--user-id", "4242", "--operator", "alice", "--timezone", "UTC"},
			stdin:      rawToken + "\nn\n",
			wantYard:   "myyard",
			wantHook:   "tgbridge",
			wantUser:   4242,
			wantPairID: -1,
			wantLang:   "en",
			wantTZ:     "UTC",
			wantListen: "127.0.0.1:8765",
			goos:       "darwin",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			fake, deps := initTestDeps(t, home)
			if tc.goos != "" {
				deps.goos = tc.goos
			}
			if tc.pushUpdate {
				// Batch 1: pre-existing private message drained before pairing begins.
				fake.Updates <- []map[string]any{
					{"update_id": 40, "message": map[string]any{"message_id": 1, "date": 1,
						"chat": map[string]any{"id": 888, "type": "private"},
						"from": map[string]any{"id": 888, "is_bot": false, "first_name": "Stale"}, "text": "/start " + testPairCode}},
				}
				// Batch 2: group noise, stranger without code, stale timestamp, then valid paired operator.
				fake.Updates <- []map[string]any{
					{"update_id": 41, "message": map[string]any{"message_id": 2, "date": testNowUnix,
						"chat": map[string]any{"id": -1001, "type": "supergroup"},
						"from": map[string]any{"id": 999, "is_bot": false, "first_name": "Noise"}, "text": "/start " + testPairCode}},
					{"update_id": 42, "message": map[string]any{"message_id": 3, "date": testNowUnix + 1,
						"chat": map[string]any{"id": 777, "type": "private"},
						"from": map[string]any{"id": 777, "is_bot": false, "first_name": "Stranger"}, "text": "/start"}},
					{"update_id": 43, "message": map[string]any{"message_id": 4, "date": 1,
						"chat": map[string]any{"id": 666, "type": "private"},
						"from": map[string]any{"id": 666, "is_bot": false, "first_name": "Old"}, "text": "/start " + testPairCode}},
					{"update_id": 44, "message": map[string]any{"message_id": 5, "date": testNowUnix + 2,
						"chat": map[string]any{"id": tc.wantUser, "type": "private"},
						"from": map[string]any{"id": tc.wantUser, "is_bot": false, "first_name": "Alice"}, "text": "/start " + testPairCode}},
				}
			}
			var out, errs bytes.Buffer
			code := runInit(context.Background(), tc.args, strings.NewReader(tc.stdin), &out, &errs, deps)
			if code != 0 {
				t.Fatalf("runInit exited %d: out=%s err=%s", code, out.String(), errs.String())
			}

			cfgDir := filepath.Join(home, ".config", tc.wantYard+"-telegram")
			stateDir := filepath.Join(home, ".local", "state", tc.wantYard+"-telegram")
			settingsPath := filepath.Join(cfgDir, "telegram-bridge.toml")
			sourceYAML := filepath.Join(cfgDir, tc.wantHook+"-source.yaml")
			sourceEnv := filepath.Join(cfgDir, tc.wantHook+".env")
			skillsDir := filepath.Join(cfgDir, "skills")
			assertMode(t, cfgDir, 0o700)
			assertMode(t, stateDir, 0o700)
			assertMode(t, skillsDir, 0o700)
			for _, p := range []string{
				settingsPath,
				filepath.Join(cfgDir, "token"),
				filepath.Join(cfgDir, "hook-secret"),
				filepath.Join(cfgDir, "callback-secret"),
				sourceEnv,
				sourceYAML,
				filepath.Join(skillsDir, "telegram-formatting", "SKILL.md"),
			} {
				assertMode(t, p, 0o600)
			}

			cfg, err := config.Load(settingsPath, home)
			if err != nil {
				t.Fatalf("config.Load: %v", err)
			}
			if cfg.Yard != tc.wantYard || cfg.Bot.BotID != 987654321 || cfg.Bot.AccountID != "myyard_bot" ||
				cfg.Bot.UserID != tc.wantUser || cfg.Bot.ChatID != tc.wantUser ||
				cfg.PairingUpdateID != tc.wantPairID || cfg.Language != tc.wantLang ||
				cfg.TimezoneName != tc.wantTZ || cfg.HTTP.Listen != tc.wantListen || !cfg.Yardr.OwnsCards() {
				t.Fatalf("loaded config mismatch: %+v", cfg)
			}

			tok, err := config.ReadSecret(cfg.TokenFile)
			if err != nil || tok != rawToken {
				t.Fatalf("token file read err=%v", err)
			}
			hookSec, err := config.ReadSecret(cfg.Yardr.HookSecretFile)
			if err != nil || len(hookSec) != 64 {
				t.Fatalf("hook-secret invalid: err=%v len=%d", err, len(hookSec))
			}
			if _, err := hex.DecodeString(hookSec); err != nil {
				t.Fatalf("hook-secret not hex: %v", err)
			}
			cbSec, err := config.ReadSecret(cfg.CallbackSecretFile)
			if err != nil || len(cbSec) != 64 || cbSec == hookSec {
				t.Fatalf("callback-secret invalid: err=%v len=%d", err, len(cbSec))
			}
			if _, err := hex.DecodeString(cbSec); err != nil {
				t.Fatalf("callback-secret not hex: %v", err)
			}
			credEnv := sourceCredentialEnv(tc.wantHook)
			envBytes, err := os.ReadFile(sourceEnv)
			if err != nil || string(envBytes) != credEnv+"="+cbSec+"\n" {
				t.Fatalf("source env mismatch for %s: err=%v", credEnv, err)
			}
			srcBytes, err := os.ReadFile(sourceYAML)
			if err != nil || !strings.Contains(string(srcBytes), `name: "`+tc.wantHook+`"`) ||
				!strings.Contains(string(srcBytes), `base: "http://`+tc.wantListen+`"`) ||
				!strings.Contains(string(srcBytes), "  env: "+credEnv+"\n") ||
				!strings.Contains(string(srcBytes), "      spoiler: { type: bool, optional: true }\n") ||
				!strings.Contains(string(srcBytes), `        spoiler: "{spoiler}"`) ||
				!strings.Contains(string(srcBytes), `"/usr/local/bin/yardr-tg", "hook-normalize"`) ||
				!strings.Contains(string(srcBytes), `"/usr/local/bin/yardr-tg", "hook-thread", "reply", "--secret-env", "`+credEnv+`"`) ||
				!strings.Contains(string(srcBytes), `"/usr/local/bin/yardr-tg", "hook-thread", "posted", "--secret-env", "`+credEnv+`"`) ||
				!strings.Contains(string(srcBytes), `"/usr/local/bin/yardr-tg", "hook-thread", "read", "--secret-env", "`+credEnv+`"`) ||
				strings.Contains(string(srcBytes), "files: true") {
				t.Fatalf("unexpected source declaration:\n%s", srcBytes)
			}

			if tc.pushUpdate {
				if got := fake.Called("sendMessage"); len(got) != 1 || got[0].Params.ChatID != tc.wantUser {
					t.Fatalf("expected 1 confirmation sendMessage to %d, got %+v", tc.wantUser, got)
				}
			} else if len(fake.Called("getUpdates")) != 0 {
				t.Fatal("--user-id must skip getUpdates")
			}

			unitPath := filepath.Join(home, ".config", "systemd", "user", tc.wantYard+"-telegram.service")
			unitBytes, err := os.ReadFile(unitPath)
			if tc.wantUnit {
				if err != nil || !strings.Contains(string(unitBytes), "ExecStart=/usr/local/bin/yardr-tg serve") ||
					!strings.Contains(string(unitBytes), "TELEGRAM_BRIDGE_SETTINGS="+settingsPath) {
					t.Fatalf("unexpected unit: err=%v\n%s", err, unitBytes)
				}
			} else if err == nil {
				t.Fatal("unit should not be written when declined")
			}

			label := "dev.yardr." + tc.wantYard + "-telegram"
			plistPath := filepath.Join(home, "Library", "LaunchAgents", label+".plist")
			plistBytes, err := os.ReadFile(plistPath)
			if tc.wantLaunchd {
				if err != nil {
					t.Fatalf("plist missing: %v", err)
				}
				dec := xml.NewDecoder(bytes.NewReader(plistBytes))
				for {
					if _, xerr := dec.Token(); errors.Is(xerr, io.EOF) {
						break
					} else if xerr != nil {
						t.Fatalf("invalid plist XML: %v\n%s", xerr, plistBytes)
					}
				}
				stateDir := filepath.Join(home, ".local", "state", tc.wantYard+"-telegram")
				for _, want := range []string{
					"<string>" + label + "</string>",
					"<string>/usr/local/bin/yardr-tg</string>",
					"<string>serve</string>",
					"<key>TELEGRAM_BRIDGE_SETTINGS</key>",
					"<string>" + settingsPath + "</string>",
					"<key>RunAtLoad</key>",
					"<key>SuccessfulExit</key>",
					"<key>ThrottleInterval</key>",
					"<integer>63</integer>",
					filepath.Join(stateDir, "yardr-tg.log"),
					filepath.Join(stateDir, "yardr-tg.err.log"),
				} {
					if !strings.Contains(string(plistBytes), want) {
						t.Fatalf("plist missing %q:\n%s", want, plistBytes)
					}
				}
			} else if err == nil {
				t.Fatal("plist should not be written when not requested")
			}

			stdout := out.String()
			assertNoSecretLeak(t, stdout+"\n"+errs.String(), rawToken, hookSec, cbSec)
			if strings.Contains(stdout, "<tgbridge-source.yaml>") || strings.Contains(stdout, " > ") {
				t.Fatalf("next steps still contain placeholder or shell redirection:\n%s", stdout)
			}
			yardrPrefix := "yardr --home " + filepath.Join(home, ".yardr")
			wantCrewCmd := yardrPrefix + ` crew set yardmaster 'env_command=["/usr/local/bin/yardr-tg","hook-env","--file","` + sourceEnv + `"]'`
			if strings.Contains(stdout, "crew set yardmaster env_file=") {
				t.Fatalf("init must never set crew env_file to bridge env:\n%s", stdout)
			}
			for _, want := range []string{
				"yardr-tg check --settings " + settingsPath,
				yardrPrefix + " source add " + sourceYAML,
				yardrPrefix + " source set " + tc.wantHook + " env_file=" + sourceEnv,
				yardrPrefix + " source grant " + tc.wantHook + " send --crew yardmaster",
				wantCrewCmd,
				yardrPrefix + " hook add " + tc.wantHook + " --source " + tc.wantHook + " --secret-file ",
				yardrPrefix + " subscribe yardmaster " + tc.wantHook + " --scope all",
				yardrPrefix + " user identity ",
				"for s in " + skillsDir + "/telegram-*; do " + yardrPrefix + ` skill add "$s"; done`,
			} {
				if !strings.Contains(stdout, want) {
					t.Fatalf("next steps missing %q:\n%s", want, stdout)
				}
			}
			switch {
			case tc.wantLaunchd:
				wantGate := "yardr-tg check --settings " + settingsPath + " && launchctl bootstrap gui/$(id -u) " + plistPath + " && launchctl kickstart -k gui/$(id -u)/" + label
				gateIdx := strings.Index(stdout, wantGate)
				docIdx := strings.Index(stdout, yardrPrefix+" doctor")
				if gateIdx < 0 || docIdx < 0 || gateIdx < docIdx || strings.Contains(stdout, "systemctl") {
					t.Fatalf("launchd bootstrap must be gated by check after doctor without systemctl:\n%s", stdout)
				}
			case tc.wantUnit:
				wantGate := "yardr-tg check --settings " + settingsPath + " && systemctl --user daemon-reload && systemctl --user enable --now " + tc.wantYard + "-telegram.service"
				gateIdx := strings.Index(stdout, wantGate)
				docIdx := strings.Index(stdout, yardrPrefix+" doctor")
				if gateIdx < 0 || docIdx < 0 || gateIdx < docIdx {
					t.Fatalf("systemd enable must be gated by check after doctor:\n%s", stdout)
				}
			default:
				wantGate := "yardr-tg check --settings " + settingsPath + " && yardr-tg serve --settings " + settingsPath
				serveIdx := strings.Index(stdout, wantGate)
				docIdx := strings.Index(stdout, yardrPrefix+" doctor")
				if serveIdx < 0 || docIdx < 0 || serveIdx < docIdx {
					t.Fatalf("foreground serve must be gated by check after doctor:\n%s", stdout)
				}
				if tc.goos == "darwin" && !strings.Contains(stdout, "--launchd --force") {
					t.Fatalf("darwin decline should hint --launchd --force:\n%s", stdout)
				}
			}
		})
	}
}

func TestInitNoClobberAndForce(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".config", "myyard-telegram")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(cfgDir, "telegram-bridge.toml")
	if err := os.WriteFile(settingsPath, []byte("# existing\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Pre-existing shared env file in configDir: the bridge file is rotated to
	// 0600 on --force while unrelated keys are preserved next to it.
	envPath := filepath.Join(cfgDir, "tgbridge.env")
	if err := os.WriteFile(envPath, []byte("OLD=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	fake, deps := initTestDeps(t, home)
	var out, errs bytes.Buffer
	code := runInit(context.Background(), []string{"--user-id", "123", "--operator", "alice", "--timezone", "UTC"},
		strings.NewReader("987654321:TOK\n\n"), &out, &errs, deps)
	if code == 0 || !strings.Contains(errs.String(), "--force") || fake.Len() != 0 {
		t.Fatalf("expected early --force refusal before Telegram calls; code=%d err=%q calls=%d", code, errs.String(), fake.Len())
	}
	if got, _ := os.ReadFile(settingsPath); string(got) != "# existing\n" {
		t.Fatalf("existing settings file was modified: %q", got)
	}

	out.Reset()
	errs.Reset()
	code = runInit(context.Background(), []string{"--user-id", "123", "--operator", "alice", "--timezone", "UTC", "--force"},
		strings.NewReader("987654321:TOK\n\n"), &out, &errs, deps)
	if code != 0 {
		t.Fatalf("--force failed (%d): %s", code, errs.String())
	}
	assertMode(t, envPath, 0o600)
	if _, err := config.Load(settingsPath, home); err != nil {
		t.Fatalf("overwritten settings failed config.Load: %v", err)
	}
	cb1, err := config.ReadSecret(filepath.Join(cfgDir, "callback-secret"))
	if err != nil {
		t.Fatalf("read callback-secret: %v", err)
	}
	gotEnv, _ := os.ReadFile(envPath)
	if string(gotEnv) != "TGBRIDGE_SECRET="+cb1+"\n" {
		t.Fatalf("bridge source env mismatch for TGBRIDGE_SECRET after --force")
	}
	preserved := filepath.Join(cfgDir, "tgbridge.crew.env")
	assertMode(t, preserved, 0o600)
	if got, _ := os.ReadFile(preserved); string(got) != "OLD=1\n" {
		t.Fatalf("unrelated keys were not preserved at %s: %q", preserved, got)
	}
	if stdout := out.String(); !strings.Contains(stdout, "crew set yardmaster env_file="+preserved) {
		t.Fatalf("next steps do not point the crew at the preserved file:\n%s", stdout)
	}
	// Separate yardr-owned crew env_file must remain untouched across init --force.
	crewEnvPath := filepath.Join(home, ".yardr", "crew", "yardmaster.env")
	if err := os.MkdirAll(filepath.Dir(crewEnvPath), 0o700); err != nil {
		t.Fatal(err)
	}
	const otherSecret = "LINEAR_SECRET_DO_NOT_WIPE"
	if err := os.WriteFile(crewEnvPath, []byte("LINEAR_API_KEY="+otherSecret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errs.Reset()
	code = runInit(context.Background(), []string{"--user-id", "123", "--operator", "alice", "--timezone", "UTC", "--force"},
		strings.NewReader("987654321:TOK\n\n"), &out, &errs, deps)
	if code != 0 {
		t.Fatalf("second --force failed (%d): %s", code, errs.String())
	}
	assertMode(t, envPath, 0o600)
	cb2, err := config.ReadSecret(filepath.Join(cfgDir, "callback-secret"))
	if err != nil || cb2 == cb1 {
		t.Fatalf("callback-secret did not rotate: err=%v", err)
	}
	if gotEnv2, _ := os.ReadFile(envPath); string(gotEnv2) != "TGBRIDGE_SECRET="+cb2+"\n" {
		t.Fatalf("bridge source env did not rotate cleanly for TGBRIDGE_SECRET")
	}
	if got, _ := os.ReadFile(preserved); string(got) != "OLD=1\n" {
		t.Fatalf("preserved crew file changed on second --force: %q", got)
	}
	if gotCrew, _ := os.ReadFile(crewEnvPath); string(gotCrew) != "LINEAR_API_KEY="+otherSecret+"\n" {
		t.Fatalf("yardr-owned crew env_file was modified")
	}
	assertNoSecretLeak(t, out.String()+"\n"+errs.String(), otherSecret, cb1, cb2)
}

func TestInitDefersCrewEnvUntilStep3(t *testing.T) {
	const badToken = "99999:DO_NOT_LEAK_THIS_TOKEN"
	cases := []struct {
		name  string
		stdin string
		reply func(http.ResponseWriter, testutil.Call) bool
	}{
		{name: "empty_token", stdin: "   \n"},
		{
			name:  "getMe_401",
			stdin: badToken + "\n",
			reply: func(w http.ResponseWriter, c testutil.Call) bool {
				testutil.JSON(w, 401, map[string]any{"ok": false, "error_code": 401, "description": "Unauthorized"})
				return true
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			cfgDir := filepath.Join(home, ".config", "myyard-telegram")
			if err := os.MkdirAll(cfgDir, 0o700); err != nil {
				t.Fatal(err)
			}
			envPath := filepath.Join(cfgDir, "tgbridge.env")
			if err := os.WriteFile(envPath, []byte("OLD=1\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			preserved := filepath.Join(cfgDir, "tgbridge.crew.env")
			args := []string{"--user-id", "123", "--operator", "alice", "--timezone", "UTC"}

			fake, deps := initTestDeps(t, home)
			if tc.reply != nil {
				fake.Reply = tc.reply
			}
			var out, errs bytes.Buffer
			if code := runInit(context.Background(), args, strings.NewReader(tc.stdin), &out, &errs, deps); code == 0 {
				t.Fatalf("expected Step 1 failure, got success: %s", out.String())
			}
			if _, err := os.Lstat(preserved); !os.IsNotExist(err) {
				t.Fatalf("aborted init orphaned %s (err=%v)", preserved, err)
			}
			if got, _ := os.ReadFile(envPath); string(got) != "OLD=1\n" {
				t.Fatalf("source env rotated before Step 3: %q", got)
			}

			// The immediate retry succeeds without moving anything aside.
			_, deps = initTestDeps(t, home)
			out.Reset()
			errs.Reset()
			if code := runInit(context.Background(), args, strings.NewReader("987654321:TOK\n\n"), &out, &errs, deps); code != 0 {
				t.Fatalf("retry failed (%d): %s", code, errs.String())
			}
			assertMode(t, preserved, 0o600)
			if got, _ := os.ReadFile(preserved); string(got) != "OLD=1\n" {
				t.Fatalf("retry did not preserve unrelated keys: %q", got)
			}
			assertNoSecretLeak(t, out.String()+"\n"+errs.String(), badToken)
		})
	}
}

func TestInitEchoSuppressionAndPipe(t *testing.T) {
	home := t.TempDir()
	fake, deps := initTestDeps(t, home)

	// Failed TTY echo suppression must refuse before prompting or calling Telegram.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	_, _ = w.WriteString("987654321:SHOULD_NOT_BE_READ\n")
	_ = w.Close()

	deps.disableEcho = func(*os.File) (func(), bool, error) {
		return nil, false, errors.New("init: cannot disable terminal echo")
	}
	var out, errs bytes.Buffer
	code := runInit(context.Background(), []string{"--user-id", "1", "--operator", "alice", "--timezone", "UTC"}, r, &out, &errs, deps)
	if code != exitFail || strings.Contains(out.String(), "BotFather token") || !strings.Contains(errs.String(), "echo") || fake.Len() != 0 {
		t.Fatalf("expected refusal before prompt on echo failure: code=%d out=%q err=%q calls=%d", code, out.String(), errs.String(), fake.Len())
	}

	// Redirected non-TTY pipe input works with real disableEcho.
	r2, w2, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Close()
	_, _ = w2.WriteString("987654321:PIPE_TOKEN_OK\nn\n")
	_ = w2.Close()

	deps.disableEcho = disableEcho
	out.Reset()
	errs.Reset()
	code = runInit(context.Background(), []string{"--user-id", "1", "--operator", "alice", "--timezone", "UTC"}, r2, &out, &errs, deps)
	if code != 0 {
		t.Fatalf("redirected pipe failed (%d): %s", code, errs.String())
	}
	assertNoSecretLeak(t, out.String()+"\n"+errs.String(), "987654321:PIPE_TOKEN_OK")
}

func TestInitHookListenerAndYardHomePinning(t *testing.T) {
	cases := []struct {
		name           string
		hooksState     string
		settingAddr    string
		envHookAddr    string
		wantURL        string
		wantSubstrings []string
		forbid         []string
	}{
		{
			name:           "active_listener_preserved",
			hooksState:     `{"addr":"127.0.0.1:9877","from":"YARDR_HOOK_ADDR"}`,
			settingAddr:    "127.0.0.1:9999",
			wantURL:        "http://127.0.0.1:9877/hooks/tgbridge",
			wantSubstrings: []string{"keeping it unchanged", "doctor"},
			forbid:         []string{"settings set hook_addr", "server stop"},
		},
		{
			name:           "existing_setting_activated_without_overwrite",
			hooksState:     `{"pid":1}`,
			settingAddr:    "127.0.0.1:9876",
			wantURL:        "http://127.0.0.1:9876/hooks/tgbridge",
			wantSubstrings: []string{"server stop || true", "server start", "doctor"},
			forbid:         []string{"settings set hook_addr"},
		},
		{
			name:           "env_override_respected",
			hooksState:     `{"pid":1}`,
			envHookAddr:    "127.0.0.1:9878",
			wantURL:        "http://127.0.0.1:9878/hooks/tgbridge",
			wantSubstrings: []string{"YARDR_HOOK_ADDR", "server stop || true", "server start", "doctor"},
			forbid:         []string{"settings set hook_addr"},
		},
		{
			name:           "disabled_enables_default_and_activates",
			hooksState:     `{"pid":1}`,
			wantURL:        "http://127.0.0.1:8790/hooks/tgbridge",
			wantSubstrings: []string{"settings set hook_addr 127.0.0.1:8790", "server stop || true", "server start", "doctor"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("YARDR_HOME", "/tmp/other-yard-must-not-be-targeted")
			home := t.TempDir()
			y := testutil.NewYard(t)
			yardHome := filepath.Dir(y.Socket)
			y.Result("Settings", map[string]string{"hook_addr": tc.settingAddr})
			y.Result("Sources", []any{})
			y.Result("Hooks", []any{})
			if tc.name == "active_listener_preserved" {
				y.Result("GetCrew", map[string]any{"name": "yardmaster", "config": map[string]any{"env_file": "/existing/ym.env"}})
			}
			if tc.hooksState != "" {
				if err := os.WriteFile(filepath.Join(yardHome, "hooks.state"), []byte(tc.hooksState), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			// Pre-existing shared env file in yardHome/sources must remain untouched.
			otherEnv := filepath.Join(yardHome, "sources", "tgbridge.env")
			if err := os.MkdirAll(filepath.Dir(otherEnv), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(otherEnv, []byte("OTHER_KEY=keep\n"), 0o644); err != nil {
				t.Fatal(err)
			}

			_, deps := initTestDeps(t, home)
			deps.getenv = func(k string) string {
				if k == "YARDR_HOOK_ADDR" {
					return tc.envHookAddr
				}
				return ""
			}
			var out, errs bytes.Buffer
			code := runInit(context.Background(), []string{"--yard-home", yardHome, "--user-id", "555", "--operator", "alice", "--timezone", "UTC"},
				strings.NewReader("987654321:TOK\nn\n"), &out, &errs, deps)
			if code != 0 {
				t.Fatalf("runInit failed (%d): %s", code, errs.String())
			}

			cfg, err := config.Load(filepath.Join(home, ".config", "myyard-telegram", "telegram-bridge.toml"), home)
			if err != nil {
				t.Fatalf("config.Load: %v", err)
			}
			if cfg.Yardr.HookURL != tc.wantURL {
				t.Fatalf("hook_url = %q, want %q", cfg.Yardr.HookURL, tc.wantURL)
			}
			stdout := out.String()
			for _, want := range tc.wantSubstrings {
				if !strings.Contains(stdout, want) {
					t.Fatalf("stdout missing %q:\n%s", want, stdout)
				}
			}
			for _, bad := range tc.forbid {
				if strings.Contains(stdout, bad) {
					t.Fatalf("stdout unexpectedly contains %q:\n%s", bad, stdout)
				}
			}
			// Every printed yardr command must be pinned to --home <yardHome>.
			for _, line := range strings.Split(stdout, "\n") {
				line = strings.TrimSpace(line)
				if strings.HasPrefix(line, "yardr ") && !strings.HasPrefix(line, "yardr --home "+yardHome+" ") {
					t.Fatalf("unpinned yardr command: %q", line)
				}
			}
			if got, _ := os.ReadFile(otherEnv); string(got) != "OTHER_KEY=keep\n" {
				t.Fatalf("existing yardHome source env was modified: %q", got)
			}
			if tc.name == "active_listener_preserved" {
				if strings.Contains(stdout, "crew set yardmaster env_file=") {
					t.Fatalf("must never set crew env_file:\n%s", stdout)
				}
				if !strings.Contains(stdout, "crew set yardmaster 'env_command=") {
					t.Fatalf("must compose env_command alongside existing crew env_file:\n%s", stdout)
				}
			}
		})
	}
}

func TestInitYardGuards(t *testing.T) {
	cases := []struct {
		name        string
		stoppedDB   bool
		state       string
		yardmaster  string
		crewEnv     string
		crewEnvSelf bool
		crewEnvCmd  any
		sources     []map[string]string
		hooks       []map[string]string
		args        []string
		wantCode    int
		wantErr     string
		wantOut     []string
		forbidOut   []string
	}{
		{
			name:     "failed_hooks_state_rejected",
			state:    `{"addr":"127.0.0.1:9877","from":"hook_addr","error":"listen tcp 127.0.0.1:9877: bind: address already in use"}`,
			wantCode: exitFail,
			wantErr:  "hooks.state",
		},
		{
			name:     "ambiguous_localhost_hooks_state_rejected",
			state:    `{"addr":"localhost:9877","from":"hook_addr"}`,
			wantCode: exitFail,
			wantErr:  "ambiguous hostname localhost",
		},
		{
			name:      "stopped_existing_yard_rejected",
			stoppedDB: true,
			wantCode:  exitFail,
			wantErr:   "server start",
		},
		{
			name:     "source_name_collision_rejected",
			sources:  []map[string]string{{"name": "tgbridge"}},
			wantCode: exitFail,
			wantErr:  "--hook-name",
		},
		{
			name:     "hook_name_collision_rejected",
			hooks:    []map[string]string{{"name": "tgbridge", "source": "other"}},
			wantCode: exitFail,
			wantErr:  "--hook-name",
		},
		{
			name:       "distinct_hook_name_merges_existing_hook_env_command",
			sources:    []map[string]string{{"name": "tgbridge"}},
			hooks:      []map[string]string{{"name": "tgbridge", "source": "tgbridge"}},
			crewEnv:    "/existing/ym.env",
			crewEnvCmd: []string{"/usr/local/bin/yardr-tg", "hook-env", "--file", "/cfg1/tgbridge.env"},
			args:       []string{"--hook-name", "tgbridge2"},
			wantCode:   0,
			wantOut:    []string{`crew set yardmaster 'env_command=["/usr/local/bin/yardr-tg","hook-env","--file","/cfg1/tgbridge.env","--file",`, "tgbridge2.env"},
			forbidOut:  []string{"crew set yardmaster env_file="},
		},
		{
			name:       "custom_env_command_not_clobbered",
			crewEnvCmd: "vault read yardmaster",
			wantCode:   0,
			wantOut:    []string{"custom env_command", "TGBRIDGE_SECRET"},
			forbidOut:  []string{"crew set yardmaster 'env_command="},
		},
		{
			name:        "shared_crew_env_file_refused",
			crewEnvSelf: true,
			args:        []string{"--force"},
			wantCode:    exitFail,
			wantErr:     "crew yardmaster's env_file",
		},
		{
			name:     "force_allows_replacing_existing_name",
			sources:  []map[string]string{{"name": "tgbridge"}},
			hooks:    []map[string]string{{"name": "tgbridge", "source": "tgbridge"}},
			args:     []string{"--force"},
			wantCode: 0,
		},
		{
			name:       "custom_yardmaster_with_slash_supported",
			yardmaster: "ops/lead",
			wantCode:   0,
			wantOut: []string{
				"source grant tgbridge send --crew ops/lead",
				"crew set ops/lead 'env_command=",
				"subscribe ops/lead tgbridge --scope all",
			},
			forbidOut: []string{"--crew yardmaster", "subscribe yardmaster", "crew set yardmaster", "crew set ops/lead env_file="},
		},
		{
			name:       "malformed_yardmaster_refused_without_echo",
			yardmaster: "bad crew;SECRET_YM_VALUE",
			wantCode:   exitFail,
			wantErr:    "yardmaster",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			var yardHome string
			if tc.stoppedDB {
				yardHome = filepath.Join(home, "stopped-yard")
				if err := os.MkdirAll(yardHome, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(yardHome, "yard.db"), []byte("sqlite"), 0o600); err != nil {
					t.Fatal(err)
				}
			} else {
				y := testutil.NewYard(t)
				yardHome = filepath.Dir(y.Socket)
				settings := map[string]string{"hook_addr": "127.0.0.1:9877"}
				if tc.yardmaster != "" {
					settings["yardmaster"] = tc.yardmaster
				}
				y.Result("Settings", settings)
				y.Result("Sources", tc.sources)
				y.Result("Hooks", tc.hooks)
				crewCfg := map[string]any{}
				if tc.crewEnv != "" {
					crewCfg["env_file"] = tc.crewEnv
				}
				if tc.crewEnvSelf {
					crewCfg["env_file"] = filepath.Join(home, ".config", "myyard-telegram", "tgbridge.env")
				}
				if tc.crewEnvCmd != nil {
					crewCfg["env_command"] = tc.crewEnvCmd
				}
				if len(crewCfg) > 0 {
					crewName := tc.yardmaster
					if crewName == "" {
						crewName = "yardmaster"
					}
					y.Result("GetCrew", map[string]any{"name": crewName, "config": crewCfg})
				}
				if tc.state != "" {
					if err := os.WriteFile(filepath.Join(yardHome, "hooks.state"), []byte(tc.state), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			fake, deps := initTestDeps(t, home)
			args := append([]string{"--yard-home", yardHome, "--user-id", "555", "--operator", "alice", "--timezone", "UTC"}, tc.args...)
			var out, errs bytes.Buffer
			code := runInit(context.Background(), args, strings.NewReader("987654321:TOK\nn\n"), &out, &errs, deps)
			if code != tc.wantCode {
				t.Fatalf("got exit %d, want %d (out=%q err=%q)", code, tc.wantCode, out.String(), errs.String())
			}
			if tc.wantErr != "" {
				if !strings.Contains(errs.String(), tc.wantErr) {
					t.Fatalf("stderr %q missing %q", errs.String(), tc.wantErr)
				}
				if strings.Contains(errs.String(), "SECRET_YM_VALUE") {
					t.Fatalf("stderr leaked raw yardmaster setting: %q", errs.String())
				}
				if fake.Len() != 0 {
					t.Fatalf("guard failed after Telegram calls (%d)", fake.Len())
				}
				if _, err := os.Stat(filepath.Join(home, ".config", "myyard-telegram", "telegram-bridge.toml")); err == nil {
					t.Fatal("settings written despite guard refusal")
				}
			}
			for _, w := range tc.wantOut {
				if !strings.Contains(out.String(), w) {
					t.Fatalf("stdout missing %q:\n%s", w, out.String())
				}
			}
			for _, b := range tc.forbidOut {
				if strings.Contains(out.String(), b) {
					t.Fatalf("stdout unexpectedly contains %q:\n%s", b, out.String())
				}
			}
		})
	}
}

func TestInitErrorsAndZeroLeakage(t *testing.T) {
	const badToken = "99999:DO_NOT_LEAK_THIS_TOKEN"
	cases := []struct {
		name     string
		args     []string
		stdin    string
		reply    func(http.ResponseWriter, testutil.Call) bool
		wantCode int
		wantErr  string
	}{
		{
			name:  "invalid_token_getMe_401",
			args:  []string{"--user-id", "1", "--operator", "alice", "--timezone", "UTC"},
			stdin: badToken + "\n",
			reply: func(w http.ResponseWriter, c testutil.Call) bool {
				testutil.JSON(w, 401, map[string]any{"ok": false, "error_code": 401, "description": "Unauthorized for " + badToken})
				return true
			},
			wantCode: exitFail,
			wantErr:  "getMe",
		},
		{
			name:     "empty_token",
			args:     []string{"--user-id", "1", "--operator", "alice", "--timezone", "UTC"},
			stdin:    "   \n",
			wantCode: exitFail,
			wantErr:  "empty or malformed",
		},
		{
			name:     "bad_language",
			args:     []string{"--language", "fr", "--operator", "alice"},
			wantCode: exitFail,
			wantErr:  "--language",
		},
		{
			name:     "bad_timezone",
			args:     []string{"--timezone", "Mars/Olympus", "--operator", "alice"},
			wantCode: exitFail,
			wantErr:  "--timezone",
		},
		{
			name:     "non_loopback_listen",
			args:     []string{"--listen", "0.0.0.0:8765", "--operator", "alice"},
			wantCode: exitFail,
			wantErr:  "--listen",
		},
		{
			name:     "conflicting_systemd_and_launchd",
			args:     []string{"--systemd", "--launchd", "--operator", "alice"},
			wantCode: exitFail,
			wantErr:  "--launchd",
		},
		{
			name:     "pair_timeout",
			args:     []string{"--operator", "alice", "--timezone", "UTC"},
			stdin:    badToken + "\n",
			wantCode: exitFail,
			wantErr:  "timed out",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			fake, deps := initTestDeps(t, home)
			deps.pairTimeout = 60 * time.Millisecond
			if tc.reply != nil {
				fake.Reply = tc.reply
			}
			var out, errs bytes.Buffer
			code := runInit(context.Background(), tc.args, strings.NewReader(tc.stdin), &out, &errs, deps)
			if code != tc.wantCode {
				t.Fatalf("got exit %d, want %d (err=%q)", code, tc.wantCode, errs.String())
			}
			if !strings.Contains(errs.String(), tc.wantErr) {
				t.Fatalf("stderr %q does not mention %q", errs.String(), tc.wantErr)
			}
			assertNoSecretLeak(t, out.String()+"\n"+errs.String(), badToken)
		})
	}
}
