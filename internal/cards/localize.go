package cards

import (
	"encoding/json"
	"math"
	"strings"

	"yardr-tg/internal/i18n"
	"yardr-tg/internal/yard"
)

// LocalizedCard holds the localized plain-text fields of a yard.Card,
// falling back to the yard's English fields whenever no structured i18n key
// matches or a required parameter is missing or malformed.
type LocalizedCard struct {
	Title   string
	Context []string
	Why     string
}

// LocalizeCard localizes a yard-authored system ask card using its structured
// i18n_key and i18n_params. Unknown keys, missing required parameters, or
// wrong parameter types fall back to c's English text verbatim.
func LocalizeCard(cat *i18n.Catalog, c *yard.Card) LocalizedCard {
	if c == nil {
		return LocalizedCard{}
	}
	fb := LocalizedCard{Title: c.Title, Context: c.Context, Why: c.Why}
	if cat == nil || c.I18nKey == "" {
		return fb
	}
	p := c.I18nParams
	switch c.I18nKey {
	case "ask.crew.blocked_pane":
		return locBlockedPane(cat, c, p, fb)
	case "ask.harness.login_pick":
		args, ok1 := reqStrs(p, "crew", "who", "label")
		hasKey, ok2 := boolParam(p, "has_api_key")
		if !ok1 || !ok2 {
			return fb
		}
		lines := []string{"ask.harness.login_pick.screen", "ask.harness.login_pick.steps", "ask.harness.login_pick.secret"}
		if hasKey {
			lines = []string{"ask.harness.login_pick.screen", "ask.harness.login_pick.steps",
				"ask.harness.login_pick.api_key", "ask.harness.login_pick.secret_key"}
		}
		out := formatCard(cat, fb, "ask.harness.login_pick.title", args, lines...)
		if c.Why != "" {
			out.Why = tryFormat(cat, "ask.harness.login_pick.why", args, fb.Why)
		}
		return out
	case "ask.harness.login_code":
		if args, ok := reqStrs(p, "label", "url"); ok {
			return formatCard(cat, fb, "ask.harness.login_code.title", args,
				"ask.harness.login_page", "ask.harness.login_code.memory")
		}
	case "ask.harness.login_input":
		return locLoginInput(cat, p, fb)
	case "ask.harness.login_confirm":
		if args, ok := reqStrs(p, "label"); ok {
			title, e1 := cat.Format("ask.harness.login_confirm.title", args)
			ended, e2 := cat.Format("ask.harness.login_confirm.ended", args)
			if e1 == nil && e2 == nil {
				ctx := []string{ended}
				if detail, ok := strParam(p, "detail"); ok {
					ctx = append(ctx, detail)
				}
				return LocalizedCard{Title: title, Context: ctx, Why: fb.Why}
			}
		}
	case "ask.harness.login_key":
		if args, ok := reqStrs(p, "label"); ok {
			restart := "ask.harness.login_key.restart_all"
			if crew, ok := strParam(p, "crew"); ok {
				args["crew"], restart = crew, "ask.harness.login_key.restart_crew"
			}
			return formatCard(cat, fb, "ask.harness.login_key.title", args,
				"ask.harness.login_key.reach", "ask.harness.login_key.other_login", restart)
		}
	case "ask.provider.sign_in":
		if args, ok := reqStrs(p, "label"); ok {
			return formatCard(cat, fb, "ask.provider.sign_in.title", args,
				"ask.provider.sign_in.steps", "ask.provider.sign_in.secret")
		}
	case "ask.provider.install":
		if args, ok := reqStrs(p, "label", "version", "goos", "goarch", "path", "requested_by"); ok {
			return formatCard(cat, fb, "ask.provider.install.title", args,
				"ask.provider.install.at", "ask.provider.install.requested_by")
		}
	case "ask.claim.user_key":
		if args, ok := reqStrs(p, "source", "address"); ok {
			tk := "ask.claim.user_key.title"
			if snippet, ok := strParam(p, "snippet"); ok {
				args["snippet"], tk = snippet, "ask.claim.user_key.title_snippet"
			}
			if title, err := cat.Format(tk, args); err == nil {
				ctx := fb.Context
				if extra, ok := reqStrs(p, "field", "env"); ok {
					args["field"], args["env"] = extra["field"], extra["env"]
					if line, err := cat.Format("ask.claim.user_key.context", args); err == nil {
						ctx = []string{line}
					}
				}
				return LocalizedCard{Title: title, Context: ctx, Why: fb.Why}
			}
		}
	case "ask.claim.identity":
		if args, ok := reqStrs(p, "source", "sender"); ok {
			if ch, ok := strParam(p, "channel"); ok {
				args["channel"] = ch
				return formatCard(cat, fb, "ask.claim.identity.title_channel", args, "ask.claim.identity.context_channel")
			}
			return formatCard(cat, fb, "ask.claim.identity.title", args, "ask.claim.identity.context")
		}
	case "ask.daemon.lost":
		if args, ok := reqStrs(p, "last_alive", "recorded_at"); ok {
			return formatCard(cat, fb, "ask.daemon.lost.title", args,
				"ask.daemon.lost.alive", "ask.daemon.lost.recorded")
		}
	case "ask.pairing.confirm":
		return locPairingConfirm(cat, p, fb)
	case "ask.stage.moves":
		return locStageMoves(cat, c, p, fb)
	}
	return fb
}

// LocalizeOption localizes a system ask option or you_decide option.
// Unknown keys or missing/wrong-type parameters fall back verbatim.
func LocalizeOption(cat *i18n.Catalog, ai yard.AskI18n, kind, asker, fallbackLabel, fallbackConsequence string) (string, string) {
	if cat == nil {
		return fallbackLabel, fallbackConsequence
	}
	if ai.I18nKey == "" {
		if kind != "you_decide" {
			return fallbackLabel, fallbackConsequence
		}
		lbl := tryFormat(cat, "decide.you_decide.label", nil, fallbackLabel)
		if asker == "" {
			return lbl, fallbackConsequence
		}
		return lbl, tryFormat(cat, "decide.you_decide.consequence", map[string]any{"asker": asker}, fallbackConsequence)
	}
	p := ai.I18nParams
	switch ai.I18nKey {
	case "ask.crew.blocked_pane.option.press":
		if args, ok := reqStrs(p, "key", "crew"); ok {
			k := ai.I18nKey + ".consequence"
			if user, ok := strParam(p, "user"); ok {
				args["user"], k = user, k+"_user"
			}
			return fallbackLabel, tryFormat(cat, k, args, fallbackConsequence)
		}
	case "ask.crew.blocked_pane.option.restart":
		if args, ok := reqStrs(p, "asked", "restart_cmd", "handoff_grace"); ok {
			return tryFormat(cat, ai.I18nKey+".label", args, fallbackLabel),
				tryFormat(cat, ai.I18nKey+".consequence", args, fallbackConsequence)
		}
	case "ask.harness.login_pick.option.login", "ask.harness.login_pick.option.api_key":
		args, ok1 := reqStrs(p, "label", "crew")
		sw, ok2 := boolParam(p, "switch_kind")
		if ok1 && ok2 {
			lbl := fallbackLabel
			if ai.I18nKey == "ask.harness.login_pick.option.api_key" {
				lbl = tryFormat(cat, ai.I18nKey+".label", args, fallbackLabel)
			}
			k := ai.I18nKey + ".consequence"
			if sw {
				k += "_switch"
			}
			return lbl, tryFormat(cat, k, args, fallbackConsequence)
		}
	case "ask.harness.login_code.option.done",
		"ask.harness.login_confirm.option.check",
		"ask.harness.login_confirm.option.skip",
		"ask.claim.identity.option.someone_new":
		return tryFormat(cat, ai.I18nKey+".label", nil, fallbackLabel),
			tryFormat(cat, ai.I18nKey+".consequence", nil, fallbackConsequence)
	case "ask.provider.sign_in.option.login":
		if args, ok := reqStrs(p, "label"); ok {
			return fallbackLabel, tryFormat(cat, ai.I18nKey+".consequence", args, fallbackConsequence)
		}
	case "ask.provider.sign_in.option.api_key":
		if args, ok := reqStrs(p, "label"); ok {
			return tryFormat(cat, ai.I18nKey+".label", nil, fallbackLabel),
				tryFormat(cat, ai.I18nKey+".consequence", args, fallbackConsequence)
		}
	case "ask.claim.identity.option.let_in":
		if args, ok := reqStrs(p, "sender", "speaker"); ok {
			return tryFormat(cat, ai.I18nKey+".label", nil, fallbackLabel),
				tryFormat(cat, ai.I18nKey+".consequence", args, fallbackConsequence)
		}
	case "ask.claim.identity.option.nobody":
		if args, ok := reqStrs(p, "sender", "source"); ok {
			return tryFormat(cat, ai.I18nKey+".label", nil, fallbackLabel),
				tryFormat(cat, ai.I18nKey+".consequence", args, fallbackConsequence)
		}
	case "ask.stage.moves.option.move",
		"ask.stage.moves.option.answer",
		"ask.stage.moves.option.retry":
		if args, ok := reqStrs(p, "destination"); ok {
			return fallbackLabel, tryFormat(cat, ai.I18nKey+".consequence", args, fallbackConsequence)
		}
	}
	return fallbackLabel, fallbackConsequence
}

func locBlockedPane(cat *i18n.Catalog, c *yard.Card, p map[string]any, fb LocalizedCard) LocalizedCard {
	asked, ok1 := strParam(p, "asked")
	state, ok2 := strParam(p, "pane_state")
	if !ok1 || !ok2 || (state != "shown" && state != "empty" && state != "unreadable") {
		return fb
	}
	title, err := cat.Format("ask.crew.blocked_pane.title", map[string]any{"asked": asked})
	if err != nil {
		return fb
	}
	var ctx []string
	if pq, ok := strParam(p, "pane_question"); ok {
		s, err := cat.Format("ask.crew.blocked_pane.pane_asks", map[string]any{"pane_question": pq})
		if err != nil {
			return fb
		}
		ctx = append(ctx, s)
	}
	for _, line := range c.Context {
		if strings.HasPrefix(line, "│ ") || line == "│" {
			ctx = append(ctx, line)
		}
	}
	if state != "shown" {
		s, err := cat.Format("ask.crew.blocked_pane."+state, nil)
		if err != nil {
			return fb
		}
		ctx = append(ctx, s)
	}
	if _, hasSeq := p["waiting_mail_seq"]; hasSeq {
		seq, okSeq := intParam(p, "waiting_mail_seq")
		from, okFrom := strParam(p, "waiting_mail_from")
		if !okSeq || !okFrom {
			return fb
		}
		k, args := "ask.crew.blocked_pane.waiting_mail", map[string]any{"seq": seq, "from": from}
		if _, hasMore := p["waiting_mail_more"]; hasMore {
			more, okMore := intParam(p, "waiting_mail_more")
			if !okMore {
				return fb
			}
			k, args["more"] = "ask.crew.blocked_pane.waiting_mail_more", more
		}
		s, err := cat.Format(k, args)
		if err != nil {
			return fb
		}
		ctx = append(ctx, s)
	}
	return LocalizedCard{Title: title, Context: ctx, Why: fb.Why}
}

func locLoginInput(cat *i18n.Catalog, p map[string]any, fb LocalizedCard) LocalizedCard {
	args, ok := reqStrs(p, "label", "prompt")
	if !ok {
		return fb
	}
	var urls []string
	if _, has := p["urls"]; has {
		if urls, ok = strSliceParam(p, "urls"); !ok {
			return fb
		}
	}
	title, e1 := cat.Format("ask.harness.login_input.title", args)
	waits, e2 := cat.Format("ask.harness.login_input.waits", args)
	mem, e3 := cat.Format("ask.harness.login_input.memory", args)
	if e1 != nil || e2 != nil || e3 != nil {
		return fb
	}
	ctx := make([]string, 0, len(urls)+2)
	for _, u := range urls {
		s, err := cat.Format("ask.harness.login_page", map[string]any{"url": u})
		if err != nil {
			return fb
		}
		ctx = append(ctx, s)
	}
	return LocalizedCard{Title: title, Context: append(ctx, waits, mem), Why: fb.Why}
}

func locPairingConfirm(cat *i18n.Catalog, p map[string]any, fb LocalizedCard) LocalizedCard {
	args, ok := reqStrs(p, "side", "calls", "peer", "key", "shown", "word", "expires")
	if !ok {
		return fb
	}
	switch args["side"] {
	case "host":
		if reopen, ok := strParam(p, "reopen"); ok {
			args["reopen"] = reopen
			return formatCard(cat, fb, "ask.pairing.confirm.host.title", args,
				"ask.pairing.confirm.host.digits", "ask.pairing.confirm.host.peer",
				"ask.pairing.confirm.expires", "ask.pairing.confirm.decline", "ask.pairing.confirm.host.reopen")
		}
	case "call":
		if url, ok := strParam(p, "url"); ok {
			args["url"] = url
			return formatCard(cat, fb, "ask.pairing.confirm.call.title", args,
				"ask.pairing.confirm.call.digits", "ask.pairing.confirm.call.peer",
				"ask.pairing.confirm.expires", "ask.pairing.confirm.decline", "ask.pairing.confirm.call.reopen")
		}
	}
	return fb
}

func locStageMoves(cat *i18n.Catalog, c *yard.Card, p map[string]any, fb LocalizedCard) LocalizedCard {
	out := fb
	customQ, _ := strParam(p, "custom_question")
	asking, hasAsking := strParam(p, "asking_stage")
	failed, hasFailed := strParam(p, "failed_stage")
	if customQ == "" {
		if args, ok := reqStrs(p, "bead", "title"); ok {
			if hasAsking {
				args["asking_stage"] = asking
				out.Title = tryFormat(cat, "ask.stage.moves.title_asking", args, fb.Title)
			} else if hasFailed {
				args["failed_stage"] = failed
				out.Title = tryFormat(cat, "ask.stage.moves.title_failed", args, fb.Title)
			}
		}
	}
	if hasAsking && c.Why != "" {
		out.Why = tryFormat(cat, "ask.stage.moves.why_asking", map[string]any{"asking_stage": asking}, fb.Why)
	}
	return out
}

func formatCard(cat *i18n.Catalog, fb LocalizedCard, titleKey string, args map[string]any, lineKeys ...string) LocalizedCard {
	title, err := cat.Format(titleKey, args)
	if err != nil {
		return fb
	}
	ctx := make([]string, 0, len(lineKeys))
	for _, k := range lineKeys {
		s, err := cat.Format(k, args)
		if err != nil {
			return fb
		}
		ctx = append(ctx, s)
	}
	return LocalizedCard{Title: title, Context: ctx, Why: fb.Why}
}

func tryFormat(cat *i18n.Catalog, key string, args map[string]any, fallback string) string {
	if s, err := cat.Format(key, args); err == nil {
		return s
	}
	return fallback
}

func reqStrs(p map[string]any, keys ...string) (map[string]any, bool) {
	out := make(map[string]any, len(keys))
	for _, k := range keys {
		s, ok := strParam(p, k)
		if !ok {
			return nil, false
		}
		out[k] = s
	}
	return out, true
}

func strParam(p map[string]any, key string) (string, bool) {
	s, ok := p[key].(string)
	return s, ok && s != ""
}

func intParam(p map[string]any, key string) (int64, bool) {
	switch n := p[key].(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case uint64:
		if n > math.MaxInt64 {
			return 0, false
		}
		return int64(n), true
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n || n < -9223372036854775808.0 || n >= 9223372036854775808.0 {
			return 0, false
		}
		return int64(n), true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	default:
		return 0, false
	}
}

func boolParam(p map[string]any, key string) (bool, bool) {
	b, ok := p[key].(bool)
	return b, ok
}

func strSliceParam(p map[string]any, key string) ([]string, bool) {
	switch xs := p[key].(type) {
	case []string:
		return xs, true
	case []any:
		out := make([]string, 0, len(xs))
		for _, item := range xs {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			if s != "" {
				out = append(out, s)
			}
		}
		return out, true
	default:
		return nil, false
	}
}
