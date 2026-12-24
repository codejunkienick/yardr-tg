package config

import (
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const home = "/home/alex"

// base is a minimal valid settings file; tests append or replace lines.
const base = `
yard = "example"
state_dir = "~/.local/state/example-telegram"
port = 8941
token_file = "~/.config/example-telegram/telegram-bot-token"
callback_secret_file = "~/.config/example-telegram/callback-secret"

[bot]
bot_id = 1000000001
user_id = 1000000002
chat_id = 1000000002
account_id = "example_yard_bot"
`

func parse(t *testing.T, text string) (*Config, error) {
	t.Helper()
	return Parse([]byte(text), "/home/alex/.config/example-telegram/telegram-bridge.toml", home)
}

func mustParse(t *testing.T, text string) *Config {
	t.Helper()
	c, err := parse(t, text)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return c
}

func refuse(t *testing.T, text, want string) {
	t.Helper()
	_, err := parse(t, text)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error %v, want it to contain %q", err, want)
	}
}

func TestParseFullExampleShape(t *testing.T) {
	c := mustParse(t, `
yard = "example"
state_dir = "~/.local/state/example-telegram"
port = 8941
token_file = "~/.config/example-telegram/telegram-bot-token"
callback_secret_file = "~/.config/example-telegram/callback-secret"
user_display_name = "Alex"
timezone = "Europe/Berlin"
language = "ru"
crew = "secretary"
pairing_update_id = 0
handler_write_paths = ["~/example/var/deploy"]

[yardr]
home = "~/.yardr"
operator = "operator"
cards = true
cards_push = true
cards_push_topic = "ops"
cards_push_kinds = ["decision"]
hook_url = "http://127.0.0.1:8795/hooks/tgbridge"
hook_secret_file = "~/.config/example-telegram/hook-secret"

[yardr.quota]
groups = ["builders"]

[yardr.mail]

[yardr.pinned_bar]
enabled = true
slot = "yard"
interval = 60

[yardr.peer_mail]
crew = ["yardmaster"]
topic = "ops"

[yardr.switch_model]
[[yardr.switch_model.picks]]
id = "sol"
label = "GPT-6.1 Sol high"
kind = "codex"
model = "gpt-6.1-sol"
args = ["-c", "model_reasoning_effort=\"high\""]
env_file = "/home/alex/.yardr/crew-yardmaster.env"

[[yardr.switch_crews]]
crew = "secretary2"
label = "Secretary"
[[yardr.switch_crews.picks]]
id = "opus"
label = "Opus high"
kind = "claude"
model = "opus"
args = ["--effort", "high"]

[bot]
bot_id = 1000000001
user_id = 1000000002
chat_id = 1000000002
account_id = "example_yard_bot"

[[menu]]
command = "brief"
description = "Request a short status brief"

[[command]]
name = "deploy"
description = "Deploy a branch"
url = "http://127.0.0.1:8095/deploy"
menu = false

[reactions]
on_accept = true
read = "👀"
nudge_after = 300

[typing]
seconds = 600

[[topic]]
name = "ops"
crew = "secretary"
[[topic]]
name = "web"

[auto_topics]
enabled = true

[transcribe]
enabled = true
language = "ru"
cpus = "0-3"
method = "auto"
`)
	if c.Yard != "example" || c.StateDir != "/home/alex/.local/state/example-telegram" || c.Port != 8941 {
		t.Fatalf("top level: %+v", c)
	}
	if c.HTTP.Listen != "127.0.0.1:8941" {
		t.Fatalf("listen %q", c.HTTP.Listen)
	}
	if c.LockDir != "/home/alex/.config/example-telegram" || c.Unit != "example-telegram.service" {
		t.Fatalf("defaults: lock %q unit %q", c.LockDir, c.Unit)
	}
	if c.Timezone.String() != "Europe/Berlin" || c.Language != "ru" || c.PairingUpdateID != 0 {
		t.Fatalf("tz %v lang %q pairing %d", c.Timezone, c.Language, c.PairingUpdateID)
	}
	y := c.Yardr
	if !y.OperatorActs() || !y.OwnsCards() || y.Socket != "/home/alex/.yardr/yard.sock" || y.Source != "tgbridge" {
		t.Fatalf("yardr: %+v", y)
	}
	if y.Quota.Timeout != 30 || !y.Quota.MachineLogin || y.Mail == nil || y.PeerMail.Topic != "ops" {
		t.Fatalf("yardr natives: quota %+v mail %v peer %+v", y.Quota, y.Mail, y.PeerMail)
	}
	if y.SwitchModel.Crew != "yardmaster" || y.SwitchModel.Timeout != 60 || y.SwitchCrews[0].Timeout != 60 {
		t.Fatalf("switch: %+v %+v", y.SwitchModel, y.SwitchCrews)
	}
	if len(c.Commands) != 1 || c.Commands[0].CallbackPrefix != "deploy:" || *c.Commands[0].Menu || c.Commands[0].Timeout != 10 {
		t.Fatalf("command: %+v", c.Commands)
	}
	if c.Reactions.Seen != "\U0001F440" || c.Reactions.Done != "\U0001F44C" || c.Typing.Seconds != 600 {
		t.Fatalf("reactions %+v typing %+v", c.Reactions, c.Typing)
	}
	if c.Topic[0].Crew != "secretary" || c.Topic[1].Crew != "secretary" || !*c.Topics.Auto {
		t.Fatalf("topics: %+v auto %v", c.Topic, c.Topics.Auto)
	}
	tr := c.Transcribe
	if !tr.Enabled || tr.WhisperCLI != "/home/alex/work/whisper.cpp/build/bin/whisper-cli" || tr.Threads != 4 ||
		tr.TimeoutPerMinute != 120 || tr.Method != "auto" {
		t.Fatalf("transcribe: %+v", tr)
	}
	if len(c.Unknown) != 0 {
		t.Fatalf("unknown %v: [yardr.pinned_bar] must be dropped silently", c.Unknown)
	}
}

func TestParseDefaults(t *testing.T) {
	c := mustParse(t, base)
	if c.Timezone != time.UTC || c.Language != "en" || c.Crew != "yardmaster" || c.UserDisplayName != "User" {
		t.Fatalf("defaults: %+v", c)
	}
	if c.PairingUpdateID != -1 || c.Python != "/usr/bin/python3" || *c.Topics.Auto || c.Yardr.OperatorActs() ||
		c.Telegram.ChecklistDebounceSeconds != 20 {
		t.Fatalf("defaults: %+v", c)
	}
}

func TestMiniSettings(t *testing.T) {
	if got := mustParse(t, base).Mini; got != (Mini{BasePath: "/mini", LocalReadURL: "http://127.0.0.1:8793", MaxAgeSeconds: 3600}) {
		t.Fatal("incorrect mini defaults")
	}
	if (Mini{PublicURL: "https://example.org/mini"}).BeadURL("b1") != "" {
		t.Fatal("disabled Mini App produced a link")
	}
	for _, tc := range []struct{ settings, key string }{
		{"enabled = true", "enabled"},
		{"max_age_seconds = 59", "max_age_seconds"},
		{"max_age_seconds = 86401", "max_age_seconds"},
		{"local_read_url = 'http://127.0.0.1'", "local_read_url"},
		{"local_read_url = 'http://[::1]:8793/a/%2e%2E/b'", "local_read_url"},
		{"local_read_url = 'http://user@localhost:8793/#'", "local_read_url"},
		{"public_url = 'http://host/mini'", "public_url"},
		{"public_url = 'https://user@host/mini'", "public_url"},
		{"public_url = 'https://host/mini?x=1#'", "public_url"},
		{"public_url = 'https://host/mini?x=%zz'", "public_url"},
		{"forge_base_url = 'http://host/a%0A'", "forge_base_url"},
		{"forge_base_url = 'https://host/?'", "forge_base_url"},
		{"base_path = '/'", "base_path"},
		{"base_path = ''", "base_path"},
		{"base_path = 'example'", "base_path"},
		{"base_path = '/example//'", "base_path"},
		{"base_path = '/a/../b'", "base_path"},
		{"base_path = '/mini?x'", "base_path"},
		{"base_path = '/v1'", "base_path"},
		{"base_path = '/v1/api'", "base_path"},
	} {
		refuse(t, set("[mini]\n"+tc.settings), "mini."+tc.key)
	}
	for _, tc := range []struct{ in, want string }{
		{"/example/", "/example"},
		{"/a/b", "/a/b"},
	} {
		if got := mustParse(t, set("[mini]\nbase_path = '"+tc.in+"'")).Mini.BasePath; got != tc.want {
			t.Fatalf("base_path %q parsed as %q", tc.in, got)
		}
	}
	c := mustParse(t, set("[yardr]\nhome = '/y'\noperator = 'op'\ncards = false\n"+
		"[mini]\nenabled = true\nlocal_read_url = 'http://[::1]:8793/read'\nmax_age_seconds = 60\nforge_base_url = 'https://forge.example'\nextra = true"))
	if !c.Mini.Enabled || c.Mini.MaxAgeSeconds != 60 || strings.Join(c.Unknown, ",") != "mini.extra" {
		t.Fatal("incorrect mini settings or unknown-key report")
	}
}

func TestSystemPrefix(t *testing.T) {
	for _, tc := range []struct{ tbl, want, notice string }{
		{"", "⚙️ Yard:", "⚙️ Yard: hi"},
		{"[telegram]\nsystem_prefix = \"🤖 Bridge\"", "🤖 Bridge", "🤖 Bridge hi"},
		{"[telegram]\nsystem_prefix = \"\"", "", "hi"},
	} {
		c := mustParse(t, set(tc.tbl))
		if got := c.Telegram.SystemPrefix; got != tc.want || Notice(got, "hi") != tc.notice {
			t.Fatalf("%q: prefix %q notice %q", tc.tbl, got, Notice(got, "hi"))
		}
	}
}

func TestCardFilterSettings(t *testing.T) {
	yardr := "[yardr]\nhome = '/y'\noperator = 'op'\n"
	for _, key := range []string{"cards_depots", "cards_askers", "cards_exclude_depots", "cards_exclude_askers"} {
		valid := key + " = ['render-pack']\n"
		c := mustParse(t, set(yardr+"cards = true\n"+valid))
		if !c.Yardr.CardFilter.Active() || len(c.Unknown) != 0 {
			t.Fatalf("%s was not decoded", key)
		}
		for _, cards := range []string{"", "cards = false\n"} {
			refuse(t, set(yardr+cards+valid), key+" needs cards = true")
		}
		for _, list := range []string{"[]", "['']", "['bad name']", "['same', 'same']"} {
			refuse(t, set(yardr+"cards = true\n"+key+" = "+list), key+" must be a non-empty list")
		}
	}
	refuse(t, set(yardr+"cards = true\ncards_depots = ['render']\ncards_exclude_askers = ['secretary']"), "cannot be combined")
	refuse(t, set(yardr+"cards = true\ncards_depots = ['peer/render']"), "cards_depots must be")
	mustParse(t, set(yardr+"cards = true\ncards_askers = ['peer/Secretary']"))
}

func TestCardsPushDefaultsToCards(t *testing.T) {
	for _, tc := range []struct {
		tbl  string
		want bool
	}{
		{"", false},
		{"[yardr]\nhome = \"/y\"\noperator = \"op\"\ncards = true", true},
		{"[yardr]\nhome = \"/y\"\noperator = \"op\"\ncards = true\ncards_push = true", true},
		{"[yardr]\nhome = \"/y\"\noperator = \"op\"\ncards = true\ncards_push = false", false},
		{"[Yardr]\nhome = \"/y\"\noperator = \"op\"\ncards = true\ncards_push = false", false},
		{"[yardr]\nhome = \"/y\"\noperator = \"op\"\ncards = true\nCards_Push = false", false},
		{"[yardr]\nhome = \"/y\"\noperator = \"op\"\ncards = false", false},
	} {
		if got := mustParse(t, set(tc.tbl)).Yardr.CardsPush; got != tc.want {
			t.Fatalf("%q: cards_push %v, want %v", tc.tbl, got, tc.want)
		}
	}
}

func TestHandoffNoticesDefault(t *testing.T) {
	for _, tc := range []struct {
		tbl  string
		want bool
	}{
		{"", true},
		{"[yardr]\nhandoff_notices = true", true},
		{"[yardr]\nhandoff_notices = false", false},
	} {
		c := mustParse(t, set(tc.tbl))
		if got := c.Yardr.SendHandoffNotices(); got != tc.want || len(c.Unknown) != 0 {
			t.Fatalf("%q: SendHandoffNotices %v, want %v (unknown %v)", tc.tbl, got, tc.want, c.Unknown)
		}
	}
}

func TestMailEnabledDefault(t *testing.T) {
	yardr := "[yardr]\nhome = '/y'\noperator = 'op'\ncards = true\n"
	for _, tc := range []struct {
		tbl  string
		want bool
	}{
		{"", true},
		{"[yardr.mail]", true},
		{"[yardr.mail]\nenabled = true", true},
		{"[yardr.mail]\nenabled = false", false},
	} {
		c := mustParse(t, set(yardr+tc.tbl))
		if got := c.Yardr.MailEnabled(); got != tc.want || len(c.Unknown) != 0 {
			t.Fatalf("%q: MailEnabled %v, want %v (unknown %v)", tc.tbl, got, tc.want, c.Unknown)
		}
	}
	if c := mustParse(t, set("[yardr.mail]\nenabled = false")); c.Yardr.MailEnabled() {
		t.Fatal("opt-out must parse without an operator")
	}
	refuse(t, set("[yardr.mail]"), "[yardr.mail] needs")
}

func TestCardsPushKinds(t *testing.T) {
	yardr := "[yardr]\nhome = '/y'\noperator = 'op'\ncards = true\n"
	c := mustParse(t, set(yardr+`cards_push_kinds = ["move", "decision", "run"]`))
	if strings.Join(c.Yardr.CardsPushKinds, ",") != "move,decision,run" {
		t.Fatalf("kinds %v", c.Yardr.CardsPushKinds)
	}
	for _, list := range []string{`["move", "move"]`, `["bogus"]`, `[]`} {
		refuse(t, set(yardr+"cards_push_kinds = "+list), "cards_push_kinds")
	}
}

func TestQuotaAlertSettings(t *testing.T) {
	yardr := "[yardr]\nhome=\"/y\"\noperator=\"op\"\ncards=false\n[yardr.quota]\n"
	if q := mustParse(t, set(yardr+"alert_pct=98")).Yardr.Quota; q.AlertInterval != 300 {
		t.Fatalf("default interval %d", q.AlertInterval)
	}
	if q := mustParse(t, set(yardr)).Yardr.Quota; q.AlertPct != 0 || q.AlertInterval != 0 {
		t.Fatalf("unset alerts %+v", q)
	}
	for _, bad := range []string{"alert_pct=101", "alert_pct=-1", "alert_pct=98\nalert_interval=29", "alert_interval=29"} {
		refuse(t, set(yardr+bad), "[yardr.quota] alert")
	}
}

func TestUnknownKeysAreListedNotFatal(t *testing.T) {
	c := mustParse(t, set("future_key = 1")+`
[bot2]
x = 1
[yardr]
newer = "x"
[yardr.pinned_bar]
interval = 9999
`)
	want := []string{"bot2", "bot2.x", "future_key", "yardr.newer"}
	if strings.Join(c.Unknown, ",") != strings.Join(want, ",") {
		t.Fatalf("unknown %v, want %v", c.Unknown, want)
	}
}

func TestParseLoopbackAddr(t *testing.T) {
	cases := []struct {
		in        string
		wantOK    bool
		wantAddr  string
		wantKind  LoopbackKind
		wantCanon bool
	}{
		{"127.0.0.1:8765", true, "127.0.0.1:8765", LoopbackNumeric, true},
		{"[::1]:8765", true, "[::1]:8765", LoopbackNumeric, true},
		{"127.0.0.2:8765", true, "127.0.0.2:8765", LoopbackNumeric, false},
		{":8790", true, "127.0.0.1:8790", LoopbackWildcard, true},
		{"0.0.0.0:8790", true, "127.0.0.1:8790", LoopbackWildcard, true},
		{"[::]:8790", true, "[::1]:8790", LoopbackWildcard, true},
		{"LocalHost:8790", true, "127.0.0.1:8790", LoopbackLocalhost, true},
		{"10.0.0.1:8790", false, "", 0, false},
		{"127.0.0.1:0", false, "", 0, false},
		{"127.0.0.1:70000", false, "", 0, false},
		{"example.com:80", false, "", 0, false},
	}
	for _, tc := range cases {
		got, ok := ParseLoopbackAddr(tc.in)
		if ok != tc.wantOK || (ok && (got.Addr() != tc.wantAddr || got.Kind != tc.wantKind || got.Canonical != tc.wantCanon)) {
			t.Errorf("ParseLoopbackAddr(%q) = (%+v, %v), want (%s, %v, %v, %v)",
				tc.in, got, ok, tc.wantAddr, tc.wantKind, tc.wantCanon, tc.wantOK)
		}
	}
}

func TestTimezone(t *testing.T) {
	for in, offset := range map[string]int{"+05:00": 5 * 3600, "-03:30": -(3*3600 + 30*60), "UTC": 0, "+00:00": 0, "-14:00": -14 * 3600} {
		loc, err := ParseTimezone(in)
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		if _, off := time.Date(2026, 1, 1, 0, 0, 0, 0, loc).Zone(); off != offset {
			t.Fatalf("%s: offset %d, want %d", in, off, offset)
		}
	}
	loc, err := ParseTimezone("Asia/Yekaterinburg")
	if err != nil || loc.String() != "Asia/Yekaterinburg" {
		t.Fatalf("iana: %v %v", loc, err)
	}
	for _, bad := range []string{"", "Local", "Mars/Olympus", "+15:00", "+14:01", "-14:59", "+05:60", "05:00", "../../etc/passwd", "+5:00"} {
		if _, err := ParseTimezone(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if c := mustParse(t, set(`timezone = "-08:00"`)); c.Timezone.String() != "-08:00" {
		t.Fatalf("tz %v", c.Timezone)
	}
	refuse(t, set(`timezone = ""`), "timezone")
}

// set inserts top-level lines before the [bot] table.
func set(lines string) string {
	return strings.Replace(base, "\n[bot]", "\n"+lines+"\n[bot]", 1)
}

func TestRefusals(t *testing.T) {
	cases := []struct{ text, want string }{
		{strings.Replace(base, `yard = "example"`, `yard = "-bad"`, 1), "yard is missing"},
		{strings.Replace(base, "chat_id = 1000000002", "chat_id = 5", 1), "bot.chat_id must equal bot.user_id"},
		{strings.Replace(base, "bot_id = 1000000001", "bot_id = 0", 1), "bot.bot_id must be an integer"},
		{strings.Replace(base, `account_id = "example_yard_bot"`, `account_id = ""`, 1), "bot.account_id"},
		{strings.Replace(base, `"~/.config/example-telegram/callback-secret"`, `"~/.config/example-telegram/telegram-bot-token"`, 1), "must name different files"},
		{strings.Replace(base, `state_dir = "~/.local/state/example-telegram"`, `state_dir = "relative/dir"`, 1), "state_dir must be an absolute"},
		{strings.Replace(base, `state_dir = "~/.local/state/example-telegram"`, `state_dir = "/a/../b"`, 1), "state_dir must be an absolute"},
		{strings.Replace(base, "port = 8941", "", 1), "http.listen (or the legacy port) is required"},
		{strings.Replace(base, "port = 8941", "port = 80", 1), "port must be"},
		{set(`language = "de"`), "language must be"},
		{set(`pairing_update_id = -2`), "pairing_update_id"},
		{set("[telegram]\nsystem_prefix = \"a\\nb\""), "telegram.system_prefix"},
		{set("[telegram]\nsystem_prefix = \" pad\""), "telegram.system_prefix"},
		{set("[telegram]\nchecklist_debounce_seconds = 0"), "telegram.checklist_debounce_seconds"},
		{set("[telegram]\nsystem_prefix = \"" + strings.Repeat("x", 33) + "\""), "telegram.system_prefix"},
		{set(`[http]
listen = "0.0.0.0:8941"`), "http.listen must be <loopback"},
		{set(`[http]
listen = "127.0.0.1:9000"`), "name different ports"},
		{set(`[yardr]
hook_url = "https://127.0.0.1:8795/hooks/x"
hook_secret_file = "/s/h"`), "yardr.hook_url"},
		{set(`[yardr]
hook_url = "http://user@127.0.0.1:8795/hooks/x"
hook_secret_file = "/s/h"`), "yardr.hook_url"},
		{set(`[yardr]
hook_url = "http://10.0.0.1:8795/hooks/x"
hook_secret_file = "/s/h"`), "yardr.hook_url"},
		{set(`[yardr]
hook_url = "http://127.0.0.1:8795/hooks/x"`), "yardr.hook_secret_file must be a path"},
		{set(`[yardr]
operator = "op"`), "operator needs home"},
		{set(`[yardr]
home = "/y"
operator = "op"`), "[yardr] cards is required"},
		{set(`[yardr]
cards = true`), "cards = true needs home and operator"},
		{set(`[yardr]
home = "/y"
operator = "op"
cards = false
cards_push = true`), "cards_push = true needs"},
		{set(`[yardr]
home = "/y"
operator = "op"
cards = true
cards_push_kinds = []`), "cards_push_kinds"},
		{set(`[yardr]
home = "/y"
operator = "op"
cards = true
cards_push_topic = "nope"`), "cards_push_topic must name a configured"},
		{set(`[yardr.quota]`), "[yardr.quota] needs [yardr] home and operator"},
		{set(`[yardr]
home = "/y"
operator = "op"
cards = false
[yardr.quota]
timeout = 0`), "[yardr.quota] timeout"},
		{set(`[yardr]
home = "/y"
operator = "op"
cards = false
[yardr.switch_model]
[[yardr.switch_model.picks]]
id = "a"
label = "A"
kind = "k"
model = "m"
args = []
[[yardr.switch_model.picks]]
id = "a"
label = "B"
kind = "k"
model = "n"
args = []`), "id must be a distinct"},
		{set(`[yardr]
home = "/y"
operator = "op"
cards = false
[[yardr.switch_crews]]
crew = "builder"
label = "Builder"
timeout = 0
[[yardr.switch_crews.picks]]
id = "a"
label = "A"
kind = "k"
model = "m"
args = []`), "[[yardr.switch_crews]] entry 1 timeout"},
		{set(`[[command]]
name = "go"
description = "x"
url = "http://127.0.0.1:1/x"
timeout = 0`), "command entry 1 timeout"},
		{set(`[[command]]
name = "start"
description = "x"
url = "http://127.0.0.1:1/x"`), "command entry 1 clashes with a command"},
		{set(`[[command]]
name = "go"
description = "x"
url = "http://example.com:1/x"`), "url must be http://127.0.0.1"},
		{set(`[[command]]
name = "go"
description = "x"`), "needs exactly one of handler and url"},
		{set(`[[command]]
name = "go"
description = "x"
url = "http://127.0.0.1:1/x"
callback_prefix = "ask"`), "overlaps the bridge-owned ask: prefix"},
		{set(`[[command]]
name = "go"
description = "x"
url = "http://127.0.0.1:1/x"
callback_prefix = "cb1:"`), "overlaps the bridge-owned cb1: prefix"},
		{set(`[[command]]
name = "go"
description = "x"
url = "http://127.0.0.1:1/x"
callback_prefix = "cl1:"`), "overlaps the bridge-owned cl1: prefix"},
		{set(`[[command]]
name = "go"
description = "x"
url = "http://127.0.0.1:1/x"
callback_prefix = "nh:"`), "overlaps the bridge-owned nh: prefix"},
		{set(`[yardr]
home = "/y"
operator = "op"
cards = false
[[command]]
name = "go"
description = "x"
url = "http://127.0.0.1:1/x"
callback_prefix = "hb1:x"`), "overlaps the bridge-owned hb1: prefix"},
		{set(`[[command]]
name = "go"
description = "x"
url = "http://127.0.0.1:1/x"
[[command]]
name = "gone"
description = "y"
url = "http://127.0.0.1:1/y"
callback_prefix = "go:x"`), "command entry 2 callback_prefix overlaps command entry 1"},
		{set(`[[topic]]
name = "Ops"
[[topic]]
name = "ops"`), "repeats topic entry 1"},
		{set(`[[topic]]
name = "a|b"`), "has [, ] or |"},
		{set(`[[topic]]
name = " ops"`), "leading or trailing whitespace"},
		{set(`[reactions]
seen = "ok"`), "reactions.seen must be one emoji"},
		{set(`[reactions]
read = ""`), "reactions.read must be one emoji"},
		{set(`[reactions]
read = "👀"`), "reactions.read needs [yardr] home"},
		{set(`[reactions]
nudge_after = 30`), "nudge_after needs reactions.read"},
		{set(`[typing]
seconds = 901`), "typing.seconds"},
		{set(`[transcribe]
timeout = 0`), "transcribe.timeout must be"},
		{set(`[transcribe]
method = "tpu"`), "transcribe.method"},
		{set(`[transcribe]
gpu_check = "/x"`), "gpu_check needs method"},
		{set(`[transcribe]
enabled = true
model = "base.en"
language = "ru"`), "English-only"},
		{set(`handler_write_paths = ["/"]`), "distinct directory other than /"},
	}
	for i, tc := range cases {
		_, err := parse(t, tc.text)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("case %d: error %v, want %q", i, err, tc.want)
		}
	}
}

func TestHTTPListenAndTopicsTables(t *testing.T) {
	c := mustParse(t, strings.Replace(base, "port = 8941", "", 1)+`
[http]
listen = "[::1]:9001"
[topics]
auto = true
sidebar = true
[auto_topics]
enabled = false
`)
	if c.Port != 9001 || c.HTTP.Listen != "[::1]:9001" || !*c.Topics.Auto || !c.Topics.Sidebar {
		t.Fatalf("port %d listen %q auto %v", c.Port, c.HTTP.Listen, *c.Topics.Auto)
	}
}

func TestErrorsNeverEchoValues(t *testing.T) {
	for _, text := range []string{
		base + "\nbroken = \"SENSITIVE-VALUE\n",
		set("broken = SENSITIVE-VALUE"),
		strings.Replace(base, "bot_id = 1000000001", `bot_id = "SENSITIVE-VALUE"`, 1),
		base + "\n[yardr]\nhook_url = \"http://SENSITIVE-VALUE@127.0.0.1:1/hooks/x\"\nhook_secret_file = \"/x\"\n",
		set(`timezone = "SENSITIVE-VALUE"`),
		set("[[command]]\nname = \"sensitive_cmd\"\ndescription = \"x\""),
		base + "\x00SENSITIVE-VALUE",
	} {
		_, err := parse(t, text)
		if err == nil {
			t.Fatalf("accepted %q", text)
		}
		if strings.Contains(strings.ToLower(err.Error()), "sensitive") {
			t.Fatalf("error echoes the value: %v", err)
		}
	}
	_, err := parse(t, strings.Replace(base, "bot_id = 1000000001", `bot_id = "x"`, 1))
	if err == nil || !strings.Contains(err.Error(), "bot.bot_id") {
		t.Fatalf("type error should name the key: %v", err)
	}
	_, err = parse(t, "\xff")
	if err == nil || !strings.Contains(err.Error(), "not UTF-8") {
		t.Fatalf("utf8: %v", err)
	}
}

func TestLoadFileChecks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "telegram-bridge.toml")
	must0(t, os.WriteFile(path, []byte(base), 0o600))
	if _, err := Load(path, home); err != nil {
		t.Fatalf("load: %v", err)
	}
	must0(t, os.Chmod(path, 0o640))
	if _, err := Load(path, home); err == nil || !strings.Contains(err.Error(), "owner-only") {
		t.Fatalf("group-readable accepted: %v", err)
	}
	if _, err := Load(dir, home); err == nil || !strings.Contains(err.Error(), "owner-only") {
		t.Fatalf("directory accepted: %v", err)
	}
	if _, err := Load(filepath.Join(dir, "missing"), home); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("missing: %v", err)
	}
	big := filepath.Join(dir, "big.toml")
	must0(t, os.WriteFile(big, []byte(base+"#"+strings.Repeat("x", MaxBytes)), 0o600))
	if _, err := Load(big, home); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("big: %v", err)
	}
}

func TestSettingsPath(t *testing.T) {
	t.Setenv(EnvSettings, "/env/path.toml")
	if p, _ := SettingsPath("/flag.toml"); p != "/flag.toml" {
		t.Fatalf("flag: %q", p)
	}
	if p, _ := SettingsPath(""); p != "/env/path.toml" {
		t.Fatalf("env: %q", p)
	}
	t.Setenv(EnvSettings, "")
	if _, err := SettingsPath(""); err == nil {
		t.Fatal("no path accepted")
	}
}

func TestEqualSecret(t *testing.T) {
	if !EqualSecret("abc", "abc") || EqualSecret("abc", "abd") || EqualSecret("abc", "abcd") || EqualSecret("", "") {
		t.Fatal("EqualSecret")
	}
}

func TestIsProtectedPath(t *testing.T) {
	h := t.TempDir()
	t.Setenv("HOME", h)
	write := func(rel string) string {
		p := filepath.Join(h, rel)
		must0(t, os.MkdirAll(filepath.Dir(p), 0o700))
		must0(t, os.WriteFile(p, []byte("x"), 0o600))
		return p
	}
	plain := write("work/report.pdf")
	key := write(".ssh/id_ed25519")
	link := filepath.Join(h, "work/innocent.txt")
	must0(t, os.Symlink(key, link))
	dirLink := filepath.Join(h, "work/dotssh")
	must0(t, os.Symlink(filepath.Join(h, ".ssh"), dirLink))
	dangling := filepath.Join(h, "work/dangling")
	must0(t, os.Symlink(filepath.Join(h, "nowhere"), dangling))
	hard := filepath.Join(h, "work/copy.txt")
	must0(t, os.Link(write("work/orig.txt"), hard))

	allowed := []string{plain, filepath.Dir(plain)}
	for _, p := range allowed {
		if IsProtectedPath(p) {
			t.Errorf("%s protected", p)
		}
	}
	protected := []string{
		"", "relative/file", filepath.Join(h, "work/not-yet-written.pdf"), h + "/work/../work/report.pdf", key, link,
		filepath.Join(dirLink, "config"), filepath.Join(dirLink, "future-file"), dangling, hard,
		filepath.Join(h, ".ssh"), filepath.Join(h, ".gnupg/x"), filepath.Join(h, ".netrc"),
		filepath.Join(h, ".config/example-telegram/anything"), filepath.Join(h, ".config/yardr-tg/x"),
		"/proc/self/environ", "/etc/shadow", "/tmp/x/bot-token", "/tmp/x/hook-secret", "/tmp/x/state.db",
		"/tmp/x/state.db-wal", "/tmp/x/telegram-bridge.toml", "/tmp/x/server.pem", "/tmp/x/.env",
		"/tmp/x/CREDENTIALS.json", "/tmp/x/a\x00b",
	}
	for _, p := range protected {
		if !IsProtectedPath(p) {
			t.Errorf("%q not protected", p)
		}
	}
	for _, home := range []string{"", "rel/home"} { // without an absolute HOME the passwd home is still guarded
		t.Setenv("HOME", home)
		if u, err := user.Current(); err == nil && !IsProtectedPath(filepath.Join(u.HomeDir, ".ssh/absent")) {
			t.Errorf("home .ssh not protected with HOME=%q", home)
		}
	}
}

func TestConfigIsProtectedPathCoversConfiguredFiles(t *testing.T) {
	h := t.TempDir()
	t.Setenv("HOME", h)
	dir := filepath.Join(h, "creds")
	must0(t, os.MkdirAll(dir, 0o700))
	bot := filepath.Join(dir, "tg-a")
	alias := filepath.Join(h, "alias")
	must0(t, os.Symlink(bot, alias))
	c := &Config{Path: filepath.Join(h, "settings.conf"), TokenFile: bot, CallbackSecretFile: filepath.Join(dir, "cb"),
		Yardr: Yardr{SwitchModel: &SwitchModel{Picks: []SwitchPick{{EnvFile: filepath.Join(h, "crew.vars")}}}}}
	for _, p := range []string{bot, alias, c.Path, c.CallbackSecretFile, filepath.Join(h, "crew.vars")} {
		must0(t, os.WriteFile(p, nil, 0o600))
		if IsProtectedPath(p) {
			t.Fatalf("%s already generically protected; pick a neutral name", p)
		}
		if !c.IsProtectedPath(p) {
			t.Errorf("%s not protected by the config", p)
		}
	}
	other := filepath.Join(h, "other.txt")
	must0(t, os.WriteFile(other, nil, 0o600))
	if c.IsProtectedPath(other) {
		t.Fatal("unrelated file protected")
	}
}

func TestSecrets(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sub", "callback")
	first, err := EnsureSecret(p)
	if err != nil || len(first) < 40 {
		t.Fatalf("ensure: %d %v", len(first), err)
	}
	if again, _ := EnsureSecret(p); again != first {
		t.Fatal("an existing secret was replaced")
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Fatalf("secret mode %v", st.Mode())
	}
	os.Chmod(p, 0o644)
	if _, err := ReadSecret(p); err == nil || strings.Contains(err.Error(), first) {
		t.Fatalf("a group-readable secret was read: %v", err)
	}
	os.WriteFile(p, []byte("two words"), 0o600)
	if _, err := ReadSecret(p); err == nil || strings.Contains(err.Error(), "words") {
		t.Fatalf("a malformed secret: %v", err)
	}
	fifo := filepath.Join(dir, "settings.fifo")
	must0(t, syscall.Mkfifo(fifo, 0o600))
	done := make(chan error, 1)
	go func() { _, err := readPrivate(fifo); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("readPrivate accepted FIFO")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("readPrivate blocked on FIFO")
	}
	if !HasSecret("BOT_\x1b[31mTOKEN\x1b[0m=abc", "") || !HasSecret("Bearer abcdefghij", "") ||
		!HasSecret("https://api.telegram.org/bot123:abc_1/getMe", "") || !HasSecret("s3cr3t", "99:s3cr3t") ||
		!HasSecret("OPENAI_API_\nKEY=sk-live-1", "") || !HasSecret("OPENAI_API_KEY=\nsk-live-1", "") ||
		!HasSecret("99:s3c\nr3t", "99:s3cr3t") || !HasSecret("\x1b]0;x\nBearer abcdefghij", "") ||
		!HasSecret("\x1b]x\r\nBOT_TOKEN=abc", "") || !HasSecret("\x1b[ Bearer abcdefghij", "") ||
		!HasSecret("\x1b]x\n99:s3cr3t", "99:s3cr3t") || HasSecret("clean output", "99:s3cr3t") {
		t.Fatal("HasSecret mismatch")
	}
}

func must0(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
