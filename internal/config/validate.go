package config

import (
	"cmp"
	"fmt"
	"math"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// miniBasePathRE is one or more /-separated segments; ".." is rejected
// separately because the segment class admits dots.
var miniBasePathRE = regexp.MustCompile(`^/[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$`)

func (c *Config) validateMini() error {
	m := c.Mini
	if m.Enabled && !c.Yardr.OperatorActs() {
		return fail("mini.enabled needs yardr.home and yardr.operator")
	}
	base := strings.TrimSuffix(m.BasePath, "/")
	if !miniBasePathRE.MatchString(base) {
		return fail("mini.base_path must be a path like /mini: a leading slash, [A-Za-z0-9._-] segments, no trailing slash")
	}
	for segment := range strings.SplitSeq(base, "/") {
		if segment == ".." {
			return fail("mini.base_path must not contain ..")
		}
	}
	if base == "/v1" || strings.HasPrefix(base, "/v1/") {
		return fail("mini.base_path must not collide with the /v1/* API")
	}
	c.Mini.BasePath = base
	if m.MaxAgeSeconds < 60 || m.MaxAgeSeconds > 86400 {
		return fail("mini.max_age_seconds must be an integer from 60 to 86400")
	}
	local, ok := miniURL(m.LocalReadURL)
	if !ok || !miniLoopback(local) {
		return fail("mini.local_read_url must be a loopback HTTP URL with a port and no traversal, userinfo, query or fragment")
	}
	if m.PublicURL != "" {
		if _, _, ok := miniPublicURL(m.PublicURL); !ok {
			return fail("mini.public_url must be an HTTPS URL without credentials, fragments or control characters")
		}
	}
	if m.ForgeBaseURL != "" {
		if _, ok := miniURL(m.ForgeBaseURL); !ok {
			return fail("mini.forge_base_url must be an HTTP or HTTPS URL without userinfo, query, fragment or control characters")
		}
	}
	return nil
}

// miniPublicURL allows query parameters on the public entry point only.
// ParseQuery reports malformed fields that URL.Query would silently drop.
func miniPublicURL(value string) (*url.URL, url.Values, bool) {
	base, raw, _ := strings.Cut(value, "?")
	u, ok := miniURL(base)
	if !ok || u.Scheme != "https" || strings.ContainsAny(value, " #\\") || hasControl(value) {
		return nil, nil, false
	}
	for segment := range strings.SplitSeq(u.Path, "/") {
		if segment == "." || segment == ".." || strings.Contains(segment, "\\") {
			return nil, nil, false
		}
	}
	query, err := url.ParseQuery(raw)
	decoded, _ := url.QueryUnescape(raw)
	return u, query, err == nil && !hasControl(decoded)
}

// BeadURL builds a link to a validated bead ID on the configured Mini App.
func (m Mini) BeadURL(id string) string {
	if !m.Enabled || m.PublicURL == "" {
		return ""
	}
	u, query, ok := miniPublicURL(m.PublicURL)
	if !ok {
		return ""
	}
	query.Set("bead", id)
	u.RawQuery = query.Encode()
	return u.String()
}

func miniURL(value string) (*url.URL, bool) {
	if hasControl(value) || strings.ContainsAny(value, "?#") {
		return nil, false
	}
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || u.Opaque != "" || hasControl(u.Host) || hasControl(u.Path) {
		return nil, false
	}
	if port := u.Port(); port != "" && !validPort(port) {
		return nil, false
	}
	return u, true
}

func miniLoopback(u *url.URL) bool {
	host, port, err := net.SplitHostPort(u.Host)
	if err != nil || u.Scheme != "http" || !validPort(port) || u.Host != net.JoinHostPort(host, port) {
		return false
	}
	if host != "127.0.0.1" && host != "::1" && host != "localhost" {
		return false
	}
	// Path is already unescaped. Refuse alternate separators and paths
	// that a later decoding pass could reinterpret.
	if strings.ContainsAny(u.Path, "\\%") {
		return false
	}
	for segment := range strings.SplitSeq(u.Path, "/") {
		if segment == ".." {
			return false
		}
	}
	return true
}

func (c *Config) validateYardr(home string) error {
	y := &c.Yardr
	var err error
	if y.HookURL != "" && !ValidHookURL(y.HookURL) {
		return fail("yardr.hook_url must be http://<loopback address>:<port>/hooks/<name>, with no user, query or fragment")
	}
	if y.HookSecretFile, err = pathSetting(y.HookSecretFile, "yardr.hook_secret_file", home, y.HookURL != ""); err != nil {
		return err
	}
	if y.HookSecretFile != "" && (SameFile(y.HookSecretFile, c.TokenFile) || SameFile(y.HookSecretFile, c.CallbackSecretFile)) {
		return fail("yardr.hook_secret_file must differ from token_file and callback_secret_file")
	}
	if !nameRE.MatchString(y.Source) {
		return fail("yardr.source is missing or malformed")
	}
	if y.Operator != "" && y.Home == "" {
		return fail("[yardr] operator needs home")
	}
	if y.Home, err = pathSetting(y.Home, "yardr.home", home, false); err != nil {
		return err
	}
	if y.Home != "" {
		y.Socket = filepath.Join(y.Home, "yard.sock")
	}
	if y.Operator != "" && !operatorRE.MatchString(y.Operator) {
		return fail("yardr.operator is missing or malformed")
	}
	if y.Bin, err = pathSetting(y.Bin, "yardr.bin", home, false); err != nil {
		return err
	}
	acts := y.OperatorActs()
	if err := y.validateCardFilter(); err != nil {
		return err
	}
	if acts && y.Cards == nil {
		return fail("[yardr] cards is required with home and operator: enable it on bridges that own native cards")
	}
	if y.OwnsCards() && !acts {
		return fail("[yardr] cards = true needs home and operator")
	}
	if !c.set("yardr", "cards_push") && y.OwnsCards() {
		y.CardsPush = true // the card-owning bridge pushes asks unless told not to
	}
	if y.CardsPush && !y.OwnsCards() {
		return fail("[yardr] cards_push = true needs [yardr] cards = true")
	}
	if y.CardsPushKinds != nil {
		seen := map[string]bool{}
		for _, k := range y.CardsPushKinds {
			if (k != "decision" && k != "run" && k != "move") || seen[k] {
				return fail(`[yardr] cards_push_kinds must be a non-empty list of distinct "decision", "run", "move"`)
			}
			seen[k] = true
		}
		if len(seen) == 0 {
			return fail(`[yardr] cards_push_kinds must be a non-empty list of distinct "decision", "run", "move"`)
		}
	}
	needsOperator := func(table string) error {
		if !acts {
			return fail("%s needs [yardr] home and operator together", table)
		}
		return nil
	}
	if q := y.Quota; q != nil {
		if err := needsOperator("[yardr.quota]"); err != nil {
			return err
		}
		if !c.set("yardr", "quota", "timeout") {
			q.Timeout = 30
		}
		if !c.set("yardr", "quota", "machine_login") {
			q.MachineLogin = true
		}
		if q.Timeout < 5 || q.Timeout > 120 {
			return fail("[yardr.quota] timeout must be an integer from 5 to 120")
		}
		if len(q.Groups) > 16 || !distinctNames(q.Groups, nameRE) {
			return fail("[yardr.quota] groups must be a list of at most 16 distinct group names")
		}
		if q.AlertPct < 0 || q.AlertPct > 100 {
			return fail("[yardr.quota] alert_pct must be an integer from 0 to 100")
		}
		if !c.set("yardr", "quota", "alert_interval") {
			if q.AlertPct > 0 {
				q.AlertInterval = 300
			}
		} else if q.AlertInterval < 30 || int64(q.AlertInterval) > math.MaxInt64/int64(time.Second) {
			return fail("[yardr.quota] alert_interval must be an integer of at least 30 seconds")
		}
	}
	if s := y.SwitchModel; s != nil {
		if err := needsOperator("[yardr.switch_model]"); err != nil {
			return err
		}
		if !c.set("yardr", "switch_model", "crew") {
			s.Crew = "yardmaster"
		}
		if !c.set("yardr", "switch_model", "timeout") {
			s.Timeout = 60
		}
		if !switchCrewRE.MatchString(s.Crew) {
			return fail("[yardr.switch_model] crew is missing or malformed")
		}
		if s.Timeout < 10 || s.Timeout > 120 {
			return fail("[yardr.switch_model] timeout must be an integer from 10 to 120")
		}
		if err := validatePicks(s.Picks, "[[yardr.switch_model.picks]]"); err != nil {
			return err
		}
	}
	if y.SwitchCrews != nil {
		if err := needsOperator("[[yardr.switch_crews]]"); err != nil {
			return err
		}
		if len(y.SwitchCrews) < 1 || len(y.SwitchCrews) > 8 {
			return fail("[[yardr.switch_crews]] must be 1-8 tables")
		}
		seen := map[string]bool{}
		for i := range y.SwitchCrews {
			sc := &y.SwitchCrews[i]
			entry := fmt.Sprintf("[[yardr.switch_crews]] entry %d", i+1)
			if !switchCrewRE.MatchString(sc.Crew) {
				return fail("%s crew is missing or malformed", entry)
			}
			if seen[sc.Crew] || (y.SwitchModel != nil && y.SwitchModel.Crew == sc.Crew) {
				return fail("%s crew repeats an earlier crew", entry)
			}
			seen[sc.Crew] = true
			if !printable(sc.Label, 32) {
				return fail("%s label must be 1-32 printable characters", entry)
			}
			if sc.Timeout < 10 || sc.Timeout > 120 {
				return fail("%s timeout must be an integer from 10 to 120", entry)
			}
			if err := validatePicks(sc.Picks, entry+" picks"); err != nil {
				return err
			}
		}
	}
	if y.Mail != nil && y.MailEnabled() {
		if err := needsOperator("[yardr.mail]"); err != nil {
			return err
		}
	}
	if p := y.PeerMail; p != nil {
		if err := needsOperator("[yardr.peer_mail]"); err != nil {
			return err
		}
		if len(p.Crew) == 0 || !distinctNames(p.Crew, nameRE) {
			return fail("[yardr.peer_mail] crew needs a non-empty list of unique crew names")
		}
	}
	return nil
}

// Yard actors include imported names such as peer/member.
var cardAskerRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,63}$`)

func (y Yardr) validateCardFilter() error {
	for _, field := range []struct {
		key   string
		names []string
		re    *regexp.Regexp
	}{
		{"cards_depots", y.CardsDepots, operatorRE},
		{"cards_askers", y.CardsAskers, cardAskerRE},
		{"cards_exclude_depots", y.CardsExcludeDepots, operatorRE},
		{"cards_exclude_askers", y.CardsExcludeAskers, cardAskerRE},
	} {
		if field.names == nil {
			continue
		}
		if !y.OwnsCards() {
			return fail("[yardr] %s needs cards = true", field.key)
		}
		if len(field.names) == 0 || !distinctNames(field.names, field.re) {
			return fail("[yardr] %s must be a non-empty list of distinct valid names", field.key)
		}
	}
	if (y.CardsDepots != nil || y.CardsAskers != nil) && (y.CardsExcludeDepots != nil || y.CardsExcludeAskers != nil) {
		return fail("[yardr] cards_depots or cards_askers cannot be combined with cards_exclude_depots or cards_exclude_askers")
	}
	return nil
}

func validatePicks(picks []SwitchPick, what string) error {
	if len(picks) < 1 || len(picks) > 8 {
		return fail("%s must be 1-8 tables", what)
	}
	ids := map[string]bool{}
	for i, p := range picks {
		label := fmt.Sprintf("%s entry %d", what, i+1)
		switch {
		case !pickIDRE.MatchString(p.ID) || ids[p.ID]:
			return fail("%s id must be a distinct [a-z0-9][a-z0-9_-]{0,31} name", label)
		case !printable(p.Label, 32):
			return fail("%s label must be 1-32 printable characters", label)
		case !pickIDRE.MatchString(p.Kind):
			return fail("%s kind must be a harness kind", label)
		case !modelIDRE.MatchString(p.Model):
			return fail("%s model must be a model id", label)
		case p.Args == nil || len(p.Args) > 64:
			return fail("%s args must be a list of at most 64 printable args of 1-1024 characters", label)
		case p.EnvFile != "" && (!filepath.IsAbs(p.EnvFile) || strings.ContainsRune(p.EnvFile, 0)):
			return fail("%s env_file must be an absolute path", label)
		}
		for _, a := range p.Args {
			if !printable(a, 1024) {
				return fail("%s args must be a list of at most 64 printable args of 1-1024 characters", label)
			}
		}
		ids[p.ID] = true
	}
	return nil
}

func (c *Config) validateCommands(home string) error {
	if len(c.Menu) > 100 || len(c.Commands) > 100 {
		return fail("menu and command take at most 100 tables each")
	}
	menu := map[string]bool{}
	for i, m := range c.Menu {
		if !commandRE.MatchString(m.Command) || !textOK(m.Description, 256) {
			return fail("menu entry %d needs a command name and a description", i+1)
		}
		menu[m.Command] = true
	}
	reserved := map[string]bool{"start": true}
	prefixes := append([]string(nil), reservedPrefixes...)
	if c.Yardr.OwnsCards() {
		if menu["decide"] {
			return fail("[[menu]] /decide clashes with the native /decide this bridge owns ([yardr] cards)")
		}
		reserved["decide"], prefixes = true, append(prefixes, "decide:")
	}
	natives := map[string]string{}
	if c.Yardr.Quota != nil {
		natives["quota"] = "quota:"
	}
	if c.Yardr.SwitchModel != nil {
		natives["switch_model"] = "switch-model:"
	}
	if c.Yardr.SwitchModel != nil || c.Yardr.SwitchCrews != nil {
		natives["crew"] = "crew:"
	}
	if c.Yardr.OperatorActs() {
		natives["yard"] = "yard:"
		prefixes = append(prefixes, "hb1:", "nudge:") // the hub buttons' and v1's nudge ones (internal/hubs)
	}
	for name, prefix := range natives {
		if menu[name] {
			return fail("[[menu]] /%s clashes with the native /%s", name, name)
		}
		reserved[name], prefixes = true, append(prefixes, prefix)
	}
	seen := map[string]bool{}
	for i := range c.Commands {
		cmd := &c.Commands[i]
		if !commandRE.MatchString(cmd.Name) {
			return fail("command entry %d name is missing or malformed", i+1)
		}
		label := fmt.Sprintf("command entry %d", i+1)
		if seen[cmd.Name] {
			return fail("%s repeats a command name", label)
		}
		if reserved[cmd.Name] || menu[cmd.Name] {
			return fail("%s clashes with a command the bridge or [[menu]] already has", label)
		}
		seen[cmd.Name] = true
		if !textOK(cmd.Description, 256) {
			return fail("%s description is missing or malformed", label)
		}
		if cmd.Menu == nil {
			t := true
			cmd.Menu = &t
		}
		if cmd.Timeout < 1 || cmd.Timeout > 3600 {
			return fail("%s timeout must be an integer from 1 to 3600", label)
		}
		if (cmd.Handler == "") == (cmd.URL == "") {
			return fail("%s needs exactly one of handler and url", label)
		}
		if cmd.Handler != "" {
			var err error
			if cmd.Handler, err = pathSetting(cmd.Handler, label+" handler", home, true); err != nil {
				return err
			}
		} else if m := handlerURLRE.FindStringSubmatch(cmd.URL); m == nil || !validPort(m[2]) {
			return fail("%s url must be http://127.0.0.1:<port>/<path> or http://[::1]:<port>/<path>", label)
		}
		if cmd.CallbackPrefix = cmp.Or(cmd.CallbackPrefix, cmd.Name+":"); !prefixRE.MatchString(cmd.CallbackPrefix) {
			return fail("%s callback_prefix must be 1-64 printable ASCII characters, no spaces", label)
		}
		for j, other := range c.Commands[:i] {
			if overlaps(cmd.CallbackPrefix, other.CallbackPrefix) {
				return fail("%s callback_prefix overlaps command entry %d", label, j+1)
			}
		}
		for _, owned := range prefixes {
			if overlaps(cmd.CallbackPrefix, owned) {
				return fail("%s callback_prefix overlaps the bridge-owned %s prefix", label, owned)
			}
		}
	}
	return nil
}

// ValidCrewName reports whether a name has the syntax of a routing crew.
func ValidCrewName(name string) bool { return nameRE.MatchString(name) }

func (c *Config) validateTopics() error {
	if len(c.Topic) > 50 {
		return fail("more than 50 [[topic]] tables")
	}
	seen := map[string]int{}
	for i := range c.Topic {
		t := &c.Topic[i]
		n := utf8.RuneCountInString(t.Name)
		if n < 1 || n > 128 {
			return fail("topic entry %d: name must be a string of 1-128 characters", i+1)
		}
		if t.Name != strings.TrimSpace(t.Name) {
			return fail("topic entry %d: name has leading or trailing whitespace", i+1)
		}
		for _, r := range t.Name {
			if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
				return fail("topic entry %d: name has a control or line separator character", i+1)
			}
		}
		if strings.ContainsAny(t.Name, "[]|") {
			return fail("topic entry %d: name has [, ] or |", i+1)
		}
		fold := strings.ToLower(t.Name)
		if prev, dup := seen[fold]; dup {
			return fail("topic entry %d: name repeats topic entry %d (names differ in more than case)", i+1, prev)
		}
		seen[fold] = i + 1
		if t.Crew = cmp.Or(t.Crew, c.Crew); !ValidCrewName(t.Crew) {
			return fail("topic entry %d: crew is missing or malformed", i+1)
		}
	}
	if c.set("yardr", "cards_push_topic") && c.TopicByName(c.Yardr.CardsPushTopic) == nil {
		return fail("[yardr] cards_push_topic must name a configured [[topic]] table")
	}
	// No check of [yardr.peer_mail] topic: a missing one pauses the mirror.
	if c.Topics.Auto == nil {
		auto := c.AutoTopics != nil && c.AutoTopics.Enabled
		c.Topics.Auto = &auto
	}
	return nil
}

// TopicByName is the configured topic of that name, ignoring case, or nil.
func (c *Config) TopicByName(name string) *Topic {
	for i := range c.Topic {
		if strings.EqualFold(c.Topic[i].Name, name) {
			return &c.Topic[i]
		}
	}
	return nil
}

func (c *Config) validateReactions() error {
	r := c.Reactions
	if r == nil {
		return nil
	}
	if !c.set("reactions", "seen") {
		r.Seen = "\U0001F440"
	}
	if !c.set("reactions", "done") {
		r.Done = "\U0001F44C"
	}
	for _, e := range []struct{ key, v string }{{"seen", r.Seen}, {"done", r.Done}, {"read", r.Read}} {
		if (e.key != "read" || c.set("reactions", "read")) && !ValidReaction(e.v) {
			return fail("reactions.%s must be one emoji: at most 16 characters, no space, letter or digit", e.key)
		}
	}
	if r.Read != "" && c.Yardr.Home == "" {
		return fail("reactions.read needs [yardr] home")
	}
	if r.NudgeAfter < 0 || r.NudgeAfter > 3600 {
		return fail("reactions.nudge_after must be an integer from 0 to 3600")
	}
	if r.NudgeAfter > 0 && r.Read == "" {
		return fail("reactions.nudge_after needs reactions.read")
	}
	return nil
}

func (c *Config) validateHandlerWritePaths(home string) error {
	if len(c.HandlerWritePaths) > 256 {
		return fail("handler_write_paths must be a list of at most 256 paths")
	}
	seen := map[string]bool{}
	for i, p := range c.HandlerWritePaths {
		what := fmt.Sprintf("handler_write_paths entry %d", i+1)
		resolved, err := pathSetting(p, what, home, true)
		if err != nil {
			return err
		}
		if resolved == "/" || seen[resolved] {
			return fail("%s must be a distinct directory other than /", what)
		}
		seen[resolved] = true
		c.HandlerWritePaths[i] = resolved
	}
	return nil
}

func (c *Config) validateTranscribe(home string) error {
	t := &c.Transcribe
	var err error
	if t.WhisperCLI, err = pathSetting(t.WhisperCLI, "transcribe.whisper_cli", home, true); err != nil {
		return err
	}
	if t.ModelsDir, err = pathSetting(t.ModelsDir, "transcribe.models_dir", home, true); err != nil {
		return err
	}
	if !modelFileRE.MatchString(t.Model) {
		return fail("transcribe.model is missing or malformed")
	}
	if !modelFileRE.MatchString(t.VADModel) {
		return fail("transcribe.vad_model is missing or malformed")
	}
	if t.Threads < 1 || t.Threads > 64 {
		return fail("transcribe.threads must be an integer from 1 to 64")
	}
	if t.Timeout < 1 || t.Timeout > 3600 {
		return fail("transcribe.timeout must be an integer from 1 to 3600")
	}
	if t.TimeoutPerMinute < 0 || t.TimeoutPerMinute > 3600 {
		return fail("transcribe.timeout_per_minute must be an integer from 0 to 3600")
	}
	if t.CPUs != "" && !cpuListRE.MatchString(t.CPUs) {
		return fail(`transcribe.cpus must be a CPU list such as "0-3"`)
	}
	if t.GPUMinFreeMB < 256 || t.GPUMinFreeMB > 131072 {
		return fail("transcribe.gpu_min_free_mb must be an integer from 256 to 131072")
	}
	if t.Method != "auto" && t.Method != "cpu" && t.Method != "gpu" {
		return fail(`transcribe.method must be one of "auto", "cpu" or "gpu"`)
	}
	if t.GPUCheck != "" && t.Method != "auto" {
		return fail(`transcribe.gpu_check needs method = "auto"`)
	}
	if t.GPUCheck, err = pathSetting(t.GPUCheck, "transcribe.gpu_check", home, false); err != nil {
		return err
	}
	if !langCodeRE.MatchString(t.Language) {
		return fail(`transcribe.language must be a whisper language code (short lowercase letters, such as "en" or "ru") or "auto"`)
	}
	if t.Enabled && t.Language != "en" && englishOnlyRE.MatchString(t.Model) {
		return fail("transcribe.model is English-only and cannot decode transcribe.language; use a multilingual model or set language = \"en\"")
	}
	return nil
}
