// Package config loads one yard's bridge settings: the owner-only TOML file
// yardr-telegram already uses, plus the v2 [http] and [topics] tables.
// Unknown keys never fail a load (a newer file must still start an older
// binary); they are listed in Config.Unknown for the daemon to warn about.
// Malformed values do fail, with an error naming the key, never its value.
package config

import (
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // IANA zones in a static binary on a host without zoneinfo
	"unicode"
	"unicode/utf8"

	"github.com/BurntSushi/toml"
)

// EnvSettings names the settings file when no --settings flag does.
const EnvSettings = "TELEGRAM_BRIDGE_SETTINGS"

// MaxBytes caps the settings file.
const MaxBytes = 64 * 1024

var (
	nameRE        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	operatorRE    = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	commandRE     = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)
	unitRE        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9@._-]{0,120}\.service$`)
	modelFileRE   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,79}$`)
	safePathRE    = regexp.MustCompile(`^/[A-Za-z0-9/._@+-]*$`)
	handlerURLRE  = regexp.MustCompile(`^http://(127\.0\.0\.1|\[::1\]):([0-9]{1,5})(/[A-Za-z0-9._~/-]{0,200})$`)
	hookPathRE    = regexp.MustCompile(`^/hooks/[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	prefixRE      = regexp.MustCompile(`^[\x21-\x7e]{1,64}$`)
	langCodeRE    = regexp.MustCompile(`^(?:auto|[a-z]{2,3})$`)
	cpuListRE     = regexp.MustCompile(`^[0-9]{1,4}(?:-[0-9]{1,4})?(?:,[0-9]{1,4}(?:-[0-9]{1,4})?)*$`)
	pickIDRE      = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	switchCrewRE  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$`)
	modelIDRE     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@+\[\]-]{0,127}$`)
	utcOffsetRE   = regexp.MustCompile(`^([+-])([0-9]{2}):([0-9]{2})$`)
	englishOnlyRE = regexp.MustCompile(`\.en(?:-|$)`)
)

// ChecklistCallbackPrefix marks bridge-owned checklist buttons.
const ChecklistCallbackPrefix = "cl1:"

// CarouselCallbackPrefix marks bridge-owned carousel buttons.
const CarouselCallbackPrefix = "car:"

// NudgeHeldCallbackPrefix marks bridge-owned held-nudge buttons.
const NudgeHeldCallbackPrefix = "nh:"

// A [[command]] prefix may not overlap a bridge-owned prefix.
var reservedPrefixes = []string{"ask:", "act:", "runask:", "askcard:", "siding:", "cb1:", "rs1:", ChecklistCallbackPrefix, CarouselCallbackPrefix, NudgeHeldCallbackPrefix}

// Config is one yard's validated settings. Paths are absolute with ~ expanded.
type Config struct {
	Path string `toml:"-"`

	Yard               string   `toml:"yard"`
	StateDir           string   `toml:"state_dir"`
	Port               int      `toml:"port"`
	Python             string   `toml:"python"`
	TokenFile          string   `toml:"token_file"`
	CallbackSecretFile string   `toml:"callback_secret_file"`
	LockDir            string   `toml:"lock_dir"`
	Unit               string   `toml:"unit"`
	UserDisplayName    string   `toml:"user_display_name"`
	TimezoneName       string   `toml:"timezone"`
	Language           string   `toml:"language"`
	HealthFile         string   `toml:"health_file"`
	PairingUpdateID    int64    `toml:"pairing_update_id"`
	Crew               string   `toml:"crew"`
	HandlerWritePaths  []string `toml:"handler_write_paths"`

	Bot        Bot         `toml:"bot"`
	Telegram   Telegram    `toml:"telegram"`
	Yardr      Yardr       `toml:"yardr"`
	HTTP       HTTP        `toml:"http"`
	Mini       Mini        `toml:"mini"`
	Topics     Topics      `toml:"topics"`
	AutoTopics *AutoTopics `toml:"auto_topics"`
	Menu       []MenuEntry `toml:"menu"`
	Commands   []Command   `toml:"command"`
	Reactions  *Reactions  `toml:"reactions"`
	Typing     *Typing     `toml:"typing"`
	Topic      []Topic     `toml:"topic"`
	Transcribe Transcribe  `toml:"transcribe"`

	// Timezone is TimezoneName resolved; UTC when unset.
	Timezone *time.Location `toml:"-"`
	// Unknown lists keys this binary does not read, sorted, without the
	// deprecated [yardr.pinned_bar] table.
	Unknown []string `toml:"-"`

	meta toml.MetaData
}

// Bot is the paired bot and its private chat.
type Bot struct {
	BotID     int64  `toml:"bot_id"`
	UserID    int64  `toml:"user_id"`
	ChatID    int64  `toml:"chat_id"`
	AccountID string `toml:"account_id"`
}

// Telegram is [telegram]: how the bridge speaks in the chat itself.
type Telegram struct {
	// SystemPrefix leads the bridge's own plain notices, setting them apart
	// from agents' messages; "" sends them bare.
	SystemPrefix string `toml:"system_prefix"`
	// ChecklistDebounceSeconds is the quiet window after the latest tap.
	ChecklistDebounceSeconds int `toml:"checklist_debounce_seconds"`
}

// DefaultSystemPrefix is [telegram] system_prefix when the file gives none.
const DefaultSystemPrefix = "\u2699\ufe0f Yard:"

// DefaultChecklistDebounceSeconds applies when the file gives no quiet window.
const DefaultChecklistDebounceSeconds = 20

// Notice is a bridge notice in plain text, led by prefix where one is set.
func Notice(prefix, text string) string {
	if prefix == "" {
		return text
	}
	return prefix + " " + text
}

// Yardr is the yard this bridge relays to.
type Yardr struct {
	HookURL        string       `toml:"hook_url"`
	HookSecretFile string       `toml:"hook_secret_file"`
	Source         string       `toml:"source"`
	Home           string       `toml:"home"`
	Operator       string       `toml:"operator"`
	Cards          *bool        `toml:"cards"`
	CardsPush      bool         `toml:"cards_push"`
	CardsPushTopic string       `toml:"cards_push_topic"`
	CardsPushKinds []string     `toml:"cards_push_kinds"`
	Bin            string       `toml:"bin"`
	Quota          *Quota       `toml:"quota"`
	SwitchModel    *SwitchModel `toml:"switch_model"`
	SwitchCrews    []SwitchCrew `toml:"switch_crews"`
	Mail           *Mail        `toml:"mail"`
	PeerMail       *PeerMail    `toml:"peer_mail"`
	HandoffNotices *bool        `toml:"handoff_notices"`
	Socket         string       `toml:"-"`

	CardFilter
}

// OperatorActs reports whether the bridge acts as the yard's operator.
func (y Yardr) OperatorActs() bool { return y.Home != "" && y.Operator != "" }

// OwnsCards reports whether this bridge owns the yard's native cards.
func (y Yardr) OwnsCards() bool { return y.Cards != nil && *y.Cards }

// SendHandoffNotices reports whether crew handoff notices go to Telegram;
// true unless handoff_notices = false opts a clean-chat bridge out.
func (y Yardr) SendHandoffNotices() bool { return y.HandoffNotices == nil || *y.HandoffNotices }

// MailEnabled reports whether whole mail mirrors the operator's unread mail;
// on unless [yardr.mail] enabled = false opts out.
func (y Yardr) MailEnabled() bool { return y.Mail == nil || y.Mail.Enabled == nil || *y.Mail.Enabled }

// Mail is [yardr.mail].
type Mail struct {
	Enabled *bool `toml:"enabled"`
}

// CardFilter selects native cards by depot or asker. A nil list is unset.
type CardFilter struct {
	CardsDepots        []string `toml:"cards_depots"`
	CardsAskers        []string `toml:"cards_askers"`
	CardsExcludeDepots []string `toml:"cards_exclude_depots"`
	CardsExcludeAskers []string `toml:"cards_exclude_askers"`
}

// Active reports whether the bridge has a card ownership filter.
func (f CardFilter) Active() bool {
	return f.CardsDepots != nil || f.CardsAskers != nil || f.CardsExcludeDepots != nil || f.CardsExcludeAskers != nil
}

// Quota is [yardr.quota].
type Quota struct {
	Timeout       int      `toml:"timeout"`
	Groups        []string `toml:"groups"`
	MachineLogin  bool     `toml:"machine_login"`
	Machine       bool     `toml:"machine"`
	AlertPct      int      `toml:"alert_pct"`
	AlertInterval int      `toml:"alert_interval"`
}

// SwitchModel is [yardr.switch_model].
type SwitchModel struct {
	Crew    string       `toml:"crew"`
	Timeout int          `toml:"timeout"`
	Picks   []SwitchPick `toml:"picks"`
}

// SwitchCrew is one [[yardr.switch_crews]] entry.
type SwitchCrew struct {
	Crew    string       `toml:"crew"`
	Label   string       `toml:"label"`
	Timeout int          `toml:"timeout"`
	Picks   []SwitchPick `toml:"picks"`
}

// SwitchPick is one model a crew can switch to.
type SwitchPick struct {
	ID      string   `toml:"id"`
	Label   string   `toml:"label"`
	Kind    string   `toml:"kind"`
	Model   string   `toml:"model"`
	Args    []string `toml:"args"`
	EnvFile string   `toml:"env_file"`
}

// PeerMail is [yardr.peer_mail].
type PeerMail struct {
	Crew  []string `toml:"crew"`
	Topic string   `toml:"topic"`
}

// HTTP is the v2 loopback API listener; the legacy top-level port fills it.
type HTTP struct {
	Listen string `toml:"listen"`
}

// DefaultMiniBasePath serves the Mini App when [mini] sets no base_path.
const DefaultMiniBasePath = "/mini"

// Mini configures the Telegram Mini App.
type Mini struct {
	Enabled       bool   `toml:"enabled"`
	BasePath      string `toml:"base_path"`
	PublicURL     string `toml:"public_url"`
	LocalReadURL  string `toml:"local_read_url"`
	MaxAgeSeconds int    `toml:"max_age_seconds"`
	ForgeBaseURL  string `toml:"forge_base_url"`
}

// Topics is the v2 [topics] table: auto serves topics the user creates;
// sidebar turns on the bot's topic sidebar (setMySettings) at startup.
type Topics struct {
	Auto    *bool `toml:"auto"`
	Sidebar bool  `toml:"sidebar"`
}

// AutoTopics is the legacy [auto_topics] table, folded into Topics.Auto.
type AutoTopics struct {
	Enabled bool `toml:"enabled"`
}

// MenuEntry is one [[menu]] line of the chat's "/" menu.
type MenuEntry struct {
	Command     string `toml:"command"`
	Description string `toml:"description"`
}

// Command is one [[command]] a handler of the user's own answers.
type Command struct {
	Name           string `toml:"name"`
	Description    string `toml:"description"`
	Handler        string `toml:"handler"`
	URL            string `toml:"url"`
	Menu           *bool  `toml:"menu"`
	CallbackPrefix string `toml:"callback_prefix"`
	Timeout        int    `toml:"timeout"`
}

// Reactions is [reactions]. Automatic status reactions were removed:
// on_accept is parsed and ignored; seen and done alias /v1/react's words
// (and done marks a tracked message done), while read and nudge_after
// drive unread tracking and nudge offers.
type Reactions struct {
	OnAccept   bool   `toml:"on_accept"`
	Seen       string `toml:"seen"`
	Done       string `toml:"done"`
	Read       string `toml:"read"`
	NudgeAfter int    `toml:"nudge_after"`
}

// Typing is [typing].
type Typing struct {
	Seconds int `toml:"seconds"`
}

// Topic is one configured [[topic]] of the paired chat.
type Topic struct {
	Name string `toml:"name"`
	Crew string `toml:"crew"`
}

// Transcribe is [transcribe].
type Transcribe struct {
	Enabled          bool   `toml:"enabled"`
	WhisperCLI       string `toml:"whisper_cli"`
	ModelsDir        string `toml:"models_dir"`
	Model            string `toml:"model"`
	VADModel         string `toml:"vad_model"`
	Threads          int    `toml:"threads"`
	CPUs             string `toml:"cpus"`
	Timeout          int    `toml:"timeout"`
	TimeoutPerMinute int    `toml:"timeout_per_minute"`
	GPUMinFreeMB     int    `toml:"gpu_min_free_mb"`
	Method           string `toml:"method"`
	GPUCheck         string `toml:"gpu_check"`
	Language         string `toml:"language"`
}

// Error is a settings refusal; its text names the key, never the value.
type Error struct{ msg string }

func (e *Error) Error() string { return "settings: " + e.msg }

func fail(format string, args ...any) error { return &Error{fmt.Sprintf(format, args...)} }

// SettingsPath is the explicit path, else $TELEGRAM_BRIDGE_SETTINGS.
func SettingsPath(explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	if p := os.Getenv(EnvSettings); p != "" {
		return p, nil
	}
	return "", fail("no settings file: pass --settings or set %s", EnvSettings)
}

// Load reads and validates the owner-only settings file at path; home is
// the directory ~ expands to.
func Load(path, home string) (*Config, error) {
	raw, err := readPrivate(path)
	if err != nil {
		return nil, err
	}
	return Parse(raw, path, home)
}

func readPrivate(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fail("settings file not found: %s", path)
	} else if err != nil {
		return nil, fail("settings file is unreadable: %s", path)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, fail("settings file is unreadable: %s", path)
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !st.Mode().IsRegular() || st.Mode().Perm()&0o077 != 0 || !ok || int(sys.Uid) != os.Getuid() {
		return nil, fail("settings file must be an owner-only regular file (mode 0600): %s", path)
	}
	raw, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil {
		return nil, fail("settings file is unreadable: %s", path)
	}
	if len(raw) > MaxBytes {
		return nil, fail("settings file is larger than %d bytes: %s", MaxBytes, path)
	}
	return raw, nil
}

// Parse decodes and validates settings already read from path.
func Parse(raw []byte, path, home string) (*Config, error) {
	if !utf8.Valid(raw) {
		return nil, fail("settings file is not valid TOML: %s (not UTF-8)", path)
	}
	c := defaults(path)
	md, err := toml.Decode(string(raw), c)
	if err != nil {
		return nil, decodeError(path, err)
	}
	c.meta = md
	for _, key := range md.Undecoded() {
		k := key.String()
		if k == "yardr.pinned_bar" || strings.HasPrefix(k, "yardr.pinned_bar.") {
			continue // buried in v2: the explicit /v1/pin stays
		}
		c.Unknown = append(c.Unknown, k)
	}
	slices.Sort(c.Unknown)
	c.applyArrayDefaults(raw)
	if err := c.validate(home); err != nil {
		return nil, err
	}
	return c, nil
}

// applyArrayDefaults fills omitted timeouts inside TOML arrays of tables so
// an explicit timeout = 0 is still rejected by validate.
func (c *Config) applyArrayDefaults(raw []byte) {
	if len(c.Yardr.SwitchCrews) == 0 && len(c.Commands) == 0 {
		return
	}
	var opt struct {
		Yardr struct {
			SwitchCrews []struct {
				Timeout *int `toml:"timeout"`
			} `toml:"switch_crews"`
		} `toml:"yardr"`
		Commands []struct {
			Timeout *int `toml:"timeout"`
		} `toml:"command"`
	}
	_, _ = toml.Decode(string(raw), &opt)
	for i := range c.Yardr.SwitchCrews {
		if i < len(opt.Yardr.SwitchCrews) && opt.Yardr.SwitchCrews[i].Timeout == nil {
			c.Yardr.SwitchCrews[i].Timeout = 60
		}
	}
	for i := range c.Commands {
		if i < len(opt.Commands) && opt.Commands[i].Timeout == nil {
			c.Commands[i].Timeout = 10
		}
	}
}

// defaults pre-fills every optional scalar outside a table array, so an
// explicit zero or empty value is still range-checked rather than defaulted.
func defaults(path string) *Config {
	return &Config{
		Path:            path,
		Python:          "/usr/bin/python3",
		UserDisplayName: "User",
		TimezoneName:    "UTC",
		Language:        "en",
		Crew:            "yardmaster",
		PairingUpdateID: -1,
		Yardr:           Yardr{Source: "tgbridge"},
		Mini:            Mini{BasePath: DefaultMiniBasePath, LocalReadURL: "http://127.0.0.1:8793", MaxAgeSeconds: 3600},
		Telegram:        Telegram{SystemPrefix: DefaultSystemPrefix, ChecklistDebounceSeconds: DefaultChecklistDebounceSeconds},
		Transcribe: Transcribe{
			WhisperCLI: "~/work/whisper.cpp/build/bin/whisper-cli", ModelsDir: "~/work/whisper.cpp/models",
			Model: "large-v3-turbo-q5_0", VADModel: "silero-v6.2.0", Threads: 4, Timeout: 120,
			TimeoutPerMinute: 120, GPUMinFreeMB: 2048, Method: "cpu", Language: "en",
		},
	}
}

// set reports whether the file gave the key, so a table's default applies
// only to a missing key. IsDefined is case-sensitive but the TOML decoder
// matches tables and keys case-insensitively, so a missed lookup falls back
// to a case-folded scan of the keys the file actually gave.
func (c *Config) set(key ...string) bool {
	if c.meta.IsDefined(key...) {
		return true
	}
outer:
	for _, k := range c.meta.Keys() {
		if len(k) != len(key) {
			continue
		}
		for i := range k {
			if !strings.EqualFold(k[i], key[i]) {
				continue outer
			}
		}
		return true
	}
	return false
}

// decodeError names where the file broke, never the text it read there.
func decodeError(path string, err error) error {
	var perr toml.ParseError
	if errors.As(err, &perr) {
		return fail("settings file is not valid TOML: %s (line %d)", path, perr.Position.Line)
	}
	msg := err.Error()
	if i := strings.Index(msg, "(last key "); i >= 0 {
		if j := strings.Index(msg[i:], ")"); j >= 0 {
			return fail("%s: a value has the wrong type %s", path, msg[i:i+j+1])
		}
	}
	return fail("%s: a value has the wrong type", path)
}

func (c *Config) validate(home string) error {
	var err error
	if !nameRE.MatchString(c.Yard) {
		return fail("yard is missing or malformed")
	}
	for _, id := range []struct {
		key string
		v   int64
	}{{"bot_id", c.Bot.BotID}, {"user_id", c.Bot.UserID}, {"chat_id", c.Bot.ChatID}} {
		if id.v < 1 {
			return fail("bot.%s must be an integer from 1 to %d", id.key, int64(math.MaxInt64))
		}
	}
	if c.Bot.ChatID != c.Bot.UserID {
		return fail("bot.chat_id must equal bot.user_id (a private chat with the paired user)")
	}
	if !nameRE.MatchString(c.Bot.AccountID) {
		return fail("bot.account_id is missing or malformed")
	}
	if c.StateDir, err = pathSetting(c.StateDir, "state_dir", home, true); err != nil {
		return err
	}
	if c.TokenFile, err = pathSetting(c.TokenFile, "token_file", home, true); err != nil {
		return err
	}
	if c.CallbackSecretFile, err = pathSetting(c.CallbackSecretFile, "callback_secret_file", home, true); err != nil {
		return err
	}
	if SameFile(c.TokenFile, c.CallbackSecretFile) {
		return fail("token_file and callback_secret_file must name different files")
	}
	if !c.set("lock_dir") {
		c.LockDir = filepath.Dir(c.TokenFile)
	}
	if c.LockDir, err = pathSetting(c.LockDir, "lock_dir", home, true); err != nil {
		return err
	}
	if c.HealthFile, err = pathSetting(c.HealthFile, "health_file", home, false); err != nil {
		return err
	}
	if c.Python, err = pathSetting(c.Python, "python", home, true); err != nil {
		return err
	}
	if !c.set("unit") {
		c.Unit = c.Yard + "-telegram.service"
	}
	if !unitRE.MatchString(c.Unit) {
		return fail("unit is missing or malformed")
	}
	if !textOK(c.UserDisplayName, 64) {
		return fail("user_display_name is missing or malformed")
	}
	if c.Timezone, err = ParseTimezone(c.TimezoneName); err != nil {
		return err
	}
	if c.Language != "en" && c.Language != "ru" {
		return fail(`language must be one of "en", "ru"`)
	}
	if !nameRE.MatchString(c.Crew) {
		return fail("crew is missing or malformed")
	}
	if p := c.Telegram.SystemPrefix; p != "" && (!textOK(p, 32) || p != strings.TrimSpace(p)) {
		return fail("telegram.system_prefix must be at most 32 characters on one line, without control characters or surrounding space")
	}
	if n := c.Telegram.ChecklistDebounceSeconds; n <= 0 || int64(n) > math.MaxInt64/int64(time.Second) {
		return fail("telegram.checklist_debounce_seconds must be a positive duration in seconds")
	}
	if c.PairingUpdateID < -1 {
		return fail("pairing_update_id must be an integer from -1 to %d", int64(math.MaxInt64))
	}
	if err := c.validateHTTP(); err != nil {
		return err
	}
	if err := c.validateMini(); err != nil {
		return err
	}
	if err := c.validateYardr(home); err != nil {
		return err
	}
	if err := c.validateCommands(home); err != nil {
		return err
	}
	if err := c.validateTopics(); err != nil {
		return err
	}
	if err := c.validateReactions(); err != nil {
		return err
	}
	if c.Typing != nil && (c.Typing.Seconds < 0 || c.Typing.Seconds > 900) {
		return fail("typing.seconds must be an integer from 0 to 900")
	}
	if err := c.validateHandlerWritePaths(home); err != nil {
		return err
	}
	return c.validateTranscribe(home)
}

func (c *Config) validateHTTP() error {
	if c.Port != 0 && (c.Port < 1024 || c.Port > 65535) {
		return fail("port must be an integer from 1024 to 65535")
	}
	if c.HTTP.Listen == "" {
		if c.Port == 0 {
			return fail("http.listen (or the legacy port) is required")
		}
		c.HTTP.Listen = net.JoinHostPort("127.0.0.1", strconv.Itoa(c.Port))
	}
	addr, ok := ParseLoopbackAddr(c.HTTP.Listen)
	if !ok || addr.Kind != LoopbackNumeric {
		return fail("http.listen must be <loopback address>:<port>")
	}
	if c.Port != 0 && addr.Port != c.Port {
		return fail("http.listen and the legacy port name different ports")
	}
	c.Port = addr.Port
	return nil
}

// LoopbackKind classifies the host part of a parsed loopback or local bind address.
type LoopbackKind int

const (
	LoopbackNumeric   LoopbackKind = iota // explicit numeric loopback IP (127.0.0.1, ::1, 127.x.y.z)
	LoopbackWildcard                      // bind-all address ("", 0.0.0.0, ::), normalized to 127.0.0.1 or ::1
	LoopbackLocalhost                     // literal "localhost", normalized to 127.0.0.1
)

// LoopbackAddr is a parsed and normalized loopback host:port address.
type LoopbackAddr struct {
	Host      string
	Port      int
	Kind      LoopbackKind
	Canonical bool // true when Host is 127.0.0.1 or ::1
}

// Addr formats the normalized host and port as host:port.
func (a LoopbackAddr) Addr() string { return net.JoinHostPort(a.Host, strconv.Itoa(a.Port)) }

// ParseLoopbackAddr parses a host:port string referring to a loopback or local
// bind address. Wildcard binds ("", "0.0.0.0", "::") and "localhost" are
// normalized to 127.0.0.1 or ::1 and distinguished via Kind.
func ParseLoopbackAddr(raw string) (LoopbackAddr, bool) {
	host, portStr, err := net.SplitHostPort(raw)
	if err != nil {
		return LoopbackAddr{}, false
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return LoopbackAddr{}, false
	}
	switch {
	case strings.EqualFold(host, "localhost"):
		return LoopbackAddr{Host: "127.0.0.1", Port: port, Kind: LoopbackLocalhost, Canonical: true}, true
	case host == "" || host == "0.0.0.0":
		return LoopbackAddr{Host: "127.0.0.1", Port: port, Kind: LoopbackWildcard, Canonical: true}, true
	case host == "::":
		return LoopbackAddr{Host: "::1", Port: port, Kind: LoopbackWildcard, Canonical: true}, true
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return LoopbackAddr{}, false
	}
	switch {
	case ip.Equal(net.IPv4(127, 0, 0, 1)):
		return LoopbackAddr{Host: "127.0.0.1", Port: port, Kind: LoopbackNumeric, Canonical: true}, true
	case ip.Equal(net.IPv6loopback):
		return LoopbackAddr{Host: "::1", Port: port, Kind: LoopbackNumeric, Canonical: true}, true
	default:
		return LoopbackAddr{Host: ip.String(), Port: port, Kind: LoopbackNumeric, Canonical: false}, true
	}
}

// ParseTimezone resolves an IANA zone name or a ±HH:MM offset; a missing
// timezone key defaults to UTC before this is called.
func ParseTimezone(name string) (*time.Location, error) {
	switch name {
	case "":
		return nil, fail("timezone must name a zone or a ±HH:MM offset")
	case "UTC", "Z":
		return time.UTC, nil
	case "Local":
		return nil, fail("timezone must name a zone, not Local")
	}
	if m := utcOffsetRE.FindStringSubmatch(name); m != nil {
		h, _ := strconv.Atoi(m[2])
		mm, _ := strconv.Atoi(m[3])
		if h > 14 || mm > 59 || (h == 14 && mm > 0) {
			return nil, fail("timezone offset must be within ±14:00")
		}
		secs := h*3600 + mm*60
		if m[1] == "-" {
			secs = -secs
		}
		return time.FixedZone(name, secs), nil
	}
	if strings.ContainsAny(name, `\`) || strings.Contains(name, "..") || strings.HasPrefix(name, "/") {
		return nil, fail("timezone is not a known time zone")
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fail("timezone is not a known time zone")
	}
	return loc, nil
}

// ValidHookURL is true for http://<loopback>:<port>/hooks/<name>: the yard's
// hook listener on this machine, never another host and never with a user.
func ValidHookURL(value string) bool {
	if len(value) > 256 || strings.ContainsAny(value, "?#") {
		return false
	}
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return false
	}
	host := u.Hostname()
	if host != "127.0.0.1" && host != "::1" && host != "localhost" {
		return false
	}
	return validPort(u.Port()) && hookPathRE.MatchString(u.EscapedPath())
}

// ValidReaction is one reaction emoji: 1-16 characters, no whitespace,
// control character, or ASCII letter or digit.
func ValidReaction(value string) bool {
	n := utf8.RuneCountInString(value)
	if n < 1 || n > 16 || !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == '\u2028' || r == '\u2029' ||
			(r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r))) {
			return false
		}
	}
	return true
}

func pathSetting(value, what, home string, required bool) (string, error) {
	if value == "" {
		if required {
			return "", fail("%s must be a path", what)
		}
		return "", nil
	}
	p := ExpandHome(value, home)
	if !safePathRE.MatchString(p) || filepath.Clean(p) != p {
		return "", fail("%s must be an absolute, normalized path of letters, digits and ._@+-", what)
	}
	return p, nil
}

func textOK(v string, limit int) bool {
	return strings.TrimSpace(v) != "" && utf8.RuneCountInString(v) <= limit && !hasControl(v)
}

func printable(v string, limit int) bool {
	n := utf8.RuneCountInString(v)
	if n < 1 || n > limit || v != strings.TrimSpace(v) {
		return false
	}
	for _, r := range v {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

func hasControl(v string) bool {
	for _, r := range v {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return true
		}
	}
	return false
}

func distinctNames(names []string, re *regexp.Regexp) bool {
	seen := map[string]bool{}
	for _, n := range names {
		if !re.MatchString(n) || seen[n] {
			return false
		}
		seen[n] = true
	}
	return true
}

func validPort(s string) bool {
	n, err := strconv.Atoi(s)
	return err == nil && n >= 1 && n <= 65535
}

func overlaps(a, b string) bool { return strings.HasPrefix(a, b) || strings.HasPrefix(b, a) }
