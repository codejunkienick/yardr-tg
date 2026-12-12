package cards

import (
	"strconv"
	"strings"
	"time"

	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

// cardUnits bounds a card's visible text, in UTF-16 units, below
// Telegram's 4096 so an added confirm line always fits.
const cardUnits = 3500

// buttonUnits bounds one button's text.
const buttonUnits = 40

// button is one drawn button: what a tap on it does. cardID is set where
// it is not the drawn card's (a /decide entry).
type button struct {
	text   string
	verb   string
	choice int
	cardID string
}

// Local verbs: a button's verb that is no card action.
const (
	verbConfirm = "confirm"
	verbCancel  = "cancel"
	verbReport  = "report"
	verbRefresh = "refresh"
	verbOpen    = "open"
	verbPage    = "page"
)

// drawing is a card as Telegram shows it: its HTML text and its buttons.
type drawing struct {
	text string
	rows [][]button
}

// caps bound each part of a card's text, in UTF-16 units; a card over
// cardUnits is drawn again with every cap halved.
type caps struct {
	title, line, context, option, preview, lines int
}

var startCaps = caps{title: 600, line: 600, context: 700, option: 300, preview: 1500, lines: 16}

func (k caps) halved() caps {
	return caps{k.title / 2, k.line / 2, k.context / 2, k.option / 2, k.preview / 2, max(k.lines/2, 1)}
}

// shellCommandFits reports whether a shell card's full command and warnings
// render whole within cardUnits (for both normal and confirm states) without
// truncating the command.
func (s *Service) shellCommandFits(c *yard.Card) bool {
	if !isShellCard(c) {
		return true
	}
	for _, p := range []*pending{nil, {ask: c.Ask}} {
		text, _ := s.renderText(c, p, startCaps, true)
		vis, err := tg.VisibleText(text)
		if err != nil || tg.UTF16Len(vis) > cardUnits {
			return false
		}
	}
	return true
}

// draw is the card c, with the second step p armed on it (nil for none).
func (s *Service) draw(c *yard.Card, p *pending) drawing {
	shellFits := s.shellCommandFits(c)
	k := startCaps
	for range 6 {
		text, inlined := s.renderText(c, p, k, shellFits)
		if vis, err := tg.VisibleText(text); err == nil && tg.UTF16Len(vis) <= cardUnits {
			return drawing{text: text, rows: s.buttons(c, p, inlined, shellFits)}
		}
		k = k.halved()
	}
	// Nothing but the heading and a cut title fits: the rest is a report.
	loc := LocalizeCard(s.cat, c)
	text := "<b>" + tg.EscapeHTML(clamp(s.heading(c), 200)) + "</b>\n<b>" + tg.EscapeHTML(clamp(loc.Title, 1000)) + "</b>"
	return drawing{text: text, rows: s.buttons(c, p, false, false)}
}

// heading is the card's first line: its kind, bead and ask.
func (s *Service) heading(c *yard.Card) string {
	kind := c.Kind
	if isShellCard(c) {
		kind = "shell"
	}
	parts := []string{s.kindLabel(kind)}
	if c.Bead != "" {
		parts = append(parts, c.Bead)
	}
	if c.Ask > 0 {
		parts = append(parts, s.cat.T("cards.ask_number", map[string]any{"n": c.Ask}))
	}
	return strings.Join(parts, " · ")
}

// kindLabel is a kind's name in the catalog, or the yard's word for a kind
// this bridge has no name for.
func (s *Service) kindLabel(kind string) string {
	if key := "cards.kind." + kind; s.cat.Has(key) {
		return s.cat.T(key, nil)
	}
	return kind
}

// stateLabel is a state's line in the catalog, or the yard's word.
func (s *Service) stateLabel(state string) string {
	if key := "cards.state." + strings.ReplaceAll(state, " ", "_"); s.cat.Has(key) {
		return s.cat.T(key, nil)
	}
	return s.cat.T("cards.state.other", map[string]any{"state": state})
}

// renderText is the card's HTML within caps k, and whether its preview was put
// inline.
func (s *Service) renderText(c *yard.Card, p *pending, k caps, shellFits bool) (string, bool) {
	esc, t := tg.EscapeHTML, s.cat.T
	loc := LocalizeCard(s.cat, c)
	var blocks []string
	add := func(lines ...string) {
		if len(lines) > 0 {
			blocks = append(blocks, strings.Join(lines, "\n"))
		}
	}
	showRun := c.Run != nil && (isShellCard(c) || c.Preview == nil || c.Preview.Markdown == "")
	summary := c.Summary
	if showRun && summary == c.Run.Command {
		summary = "" // c.Run.Command is rendered in <code> below
	}
	if summary != "" && len(c.Context) > 0 && c.Context[0] == summary && (len(loc.Context) == 0 || loc.Context[0] != summary) {
		summary = "" // localized context replaces the yard's English summary line
	}
	head := []string{"<b>" + esc(clamp(s.heading(c), k.title)) + "</b>"}
	if loc.Title != "" {
		head = append(head, "<b>"+esc(clamp(loc.Title, k.title))+"</b>")
	}
	if summary != "" && summary != c.Title && summary != loc.Title {
		head = append(head, esc(clamp(summary, k.line)))
	}
	add(head...)

	var context []string
	lines := loc.Context
	if summary != "" && len(lines) > 0 && lines[0] == summary {
		lines = lines[1:] // the yard's summary is its first line already
	}
	for i, line := range lines {
		if i == k.lines {
			context = append(context, "…")
			break
		}
		context = append(context, esc(clamp(line, k.context)))
	}
	add(context...)

	if showRun {
		var runLines []string
		if c.Run.Command != "" {
			cmd := c.Run.Command
			if !isShellCard(c) || !shellFits {
				cmd = clamp(cmd, k.context)
			}
			runLines = append(runLines, "<code>"+esc(cmd)+"</code>")
		}
		if desc := c.Run.Description; desc != "" && desc != c.Title && desc != loc.Title && desc != c.Run.Command {
			runLines = append(runLines, esc(clamp(desc, k.line)))
		}
		for i, line := range c.Run.Does {
			if i == k.lines {
				runLines = append(runLines, "…")
				break
			}
			runLines = append(runLines, esc(clamp(line, k.line)))
		}
		if c.Run.Back != "" {
			back := c.Run.Back
			if c.Run.BackBy != "" {
				back += " (" + c.Run.BackBy + ")"
			}
			runLines = append(runLines, esc(t("cards.run.back", map[string]any{"cmd": clamp(back, k.line)})))
		}
		add(runLines...)
	}

	var weight []string
	for _, w := range c.Weight {
		weight = append(weight, "⚠ <b>"+esc(clamp(w.Class, 40))+"</b>: "+esc(clamp(w.Line, k.line)))
	}
	add(weight...)

	if names := s.fieldNames(c.Fields); names != "" {
		add(esc(t("cards.fields", map[string]any{"names": clamp(names, k.line)})))
	}

	var choices []string
	for i, o := range c.Options {
		label, cons := LocalizeOption(s.cat, o.AskI18n, o.Kind, c.Asker, o.Label, o.Consequence)
		line := strconv.Itoa(i+1) + ". " + clamp(label, k.option)
		if cons != "" {
			line += " — " + clamp(cons, k.option)
		}
		if c.Recommend == i+1 {
			line += " ★"
		}
		choices = append(choices, esc(line))
	}
	for i, m := range c.Moves {
		choices = append(choices, esc(strconv.Itoa(i+1)+". "+clamp(m.Label, k.option)))
	}
	add(choices...)

	var why []string
	if c.Recommend >= 1 && c.Recommend <= len(c.Options) {
		o := c.Options[c.Recommend-1]
		recLabel, _ := LocalizeOption(s.cat, o.AskI18n, o.Kind, c.Asker, o.Label, o.Consequence)
		why = append(why, esc(t("decide.card.recommended", map[string]any{"n": c.Recommend, "label": clamp(recLabel, k.option)})))
	}
	if loc.Why != "" {
		why = append(why, esc(t("decide.card.why", map[string]any{"why": clamp(loc.Why, k.line)})))
	}
	add(why...)

	inlined := false
	if c.Preview != nil && c.Preview.Markdown != "" {
		if html, err := tg.Markdown(c.Preview.Markdown); err == nil && !strings.Contains(html, "<blockquote") {
			if vis, err := tg.VisibleText(html); err == nil && tg.UTF16Len(vis) <= k.preview {
				add("<blockquote expandable>" + html + "</blockquote>")
				inlined = true
			}
		}
	}

	if live(c) {
		if c.State == stateAside {
			add(s.outcome(c)...) // put aside, and until when
		}
		add(s.hints(c, p, shellFits)...)
	} else {
		add(s.outcome(c)...)
		if s.canReviseDefault(c) {
			add(s.hints(c, p, shellFits)...)
		}
	}
	return strings.Join(blocks, "\n\n"), inlined
}

// fieldNames lists the inputs a card's approval takes, never a value.
func (s *Service) fieldNames(fields []yard.CardField) string {
	var names []string
	for _, f := range fields {
		switch {
		case f.Concealed:
			names = append(names, s.cat.T("cards.field_hidden", map[string]any{"name": f.Name}))
		case f.Optional:
			names = append(names, s.cat.T("cards.field_optional", map[string]any{"name": f.Name}))
		default:
			names = append(names, f.Name)
		}
	}
	return strings.Join(names, ", ")
}

// hints are a live card's last lines: how to answer it here, or where.
func (s *Service) hints(c *yard.Card, p *pending, shellFits bool) []string {
	esc, t := tg.EscapeHTML, s.cat.T
	if p != nil {
		secs := int(s.opts.ConfirmFor / time.Second)
		if p.ask > 0 {
			return []string{"<b>" + esc(t("cards.confirm.line", map[string]any{"n": p.ask, "s": secs})) + "</b>"}
		}
		return []string{"<b>" + esc(t("cards.confirm.line_plain", map[string]any{"s": secs})) + "</b>"}
	}
	acts := s.actionsFor(c, shellFits)
	tooLong := isShellCard(c) && !shellFits && c.Transport != yard.TransportLocalOnly
	if len(acts) == 0 {
		if tooLong {
			return []string{"<i>" + esc(t("cards.run.command_too_long", nil)) + "</i>"}
		}
		return []string{"<i>" + esc(t("cards.local_only", nil)) + "</i>"}
	}
	var out []string
	if tooLong {
		out = append(out, "<i>"+esc(t("cards.run.command_too_long", nil))+"</i>")
	} else if len(acts) < len(c.Actions) {
		out = append(out, "<i>"+esc(t("cards.local_some", nil))+"</i>")
	}
	if ways := s.replyWays(acts); len(ways) > 0 {
		out = append(out, "<i>"+esc(t("cards.hint.reply", map[string]any{"ways": strings.Join(ways, " · ")}))+"</i>")
	}
	return out
}

// replyWays are the replies a card's executable actions take. A reply is
// named only where a button cannot do it all: a choice that takes words
// beside it, and the answers that are words.
func (s *Service) replyWays(acts []yard.CardActionSpec) []string {
	t := s.cat.T
	var ways []string
	for _, a := range acts {
		switch {
		case len(a.Options) > 0 && takes(a.Action, "words"), len(a.Moves) > 0:
			ways = append(ways, t("cards.hint.choose", nil))
		case !a.RequiresWords:
		case a.Action == "words":
			ways = append(ways, t("cards.hint.words", nil))
		case a.Action == "decline":
			ways = append(ways, t("cards.hint.decline", nil))
		case a.Action == "take_back":
			ways = append(ways, t("cards.hint.take_back", nil))
		}
	}
	return ways
}

// outcome is a decided card's last lines: its state and what was decided.
// Words are shown only as a decline's or take-back's reason: an answer's
// words may be a check's digits.
func (s *Service) outcome(c *yard.Card) []string {
	esc, t := tg.EscapeHTML, s.cat.T
	out := []string{"<b>" + esc(s.stateLabel(c.State)) + "</b>"}
	d := c.Decision
	if d == nil {
		return out
	}
	if d.OptionLabel != "" {
		optLabel := d.OptionLabel
		if d.Option >= 1 && d.Option <= len(c.Options) {
			o := c.Options[d.Option-1]
			optLabel, _ = LocalizeOption(s.cat, o.AskI18n, o.Kind, c.Asker, d.OptionLabel, o.Consequence)
		}
		out = append(out, esc(t("cards.decided_option", map[string]any{"n": d.Option, "label": clamp(optLabel, 300)})))
	}
	if d.Words != "" && (c.State == stateDeclined || c.State == stateTaken) {
		out = append(out, esc(t("cards.decided_words", map[string]any{"words": clamp(d.Words, 600)})))
	}
	if d.ReturnAt != nil {
		out = append(out, esc(t("cards.decided_until", map[string]any{"at": s.when(*d.ReturnAt)})))
	}
	if d.By != "" {
		out = append(out, esc(t("cards.decided_by", map[string]any{"by": d.By})))
	}
	return out
}

func (s *Service) when(at time.Time) string {
	return at.In(s.loc).Format("2006-01-02 15:04 MST")
}

// buttons are a card's rows: the second step's, else one row per option
// or move and the plain actions two to a row, then Report and Refresh. A
// recent default answer can still offer a new pick.
func (s *Service) buttons(c *yard.Card, p *pending, inlined, shellFits bool) [][]button {
	t := s.cat.T
	if !live(c) && !s.canReviseDefault(c) {
		return nil
	}
	if p != nil {
		// Cancel takes the first row, so a reflex tap where the action
		// stood cancels; Confirm stands alone below it.
		confirm := t("cards.button.confirm", nil)
		if p.ask > 0 {
			confirm = t("cards.button.confirm_ask", map[string]any{"n": p.ask})
		}
		return [][]button{{{text: t("cards.button.cancel", nil), verb: verbCancel}}, {{text: confirm, verb: verbConfirm}}}
	}
	var rows [][]button
	var plain []button
	for _, a := range s.actionsFor(c, shellFits) {
		switch {
		case len(a.Options) > 0:
			for _, o := range a.Options {
				optLabel, _ := LocalizeOption(s.cat, o.AskI18n, o.Kind, c.Asker, o.Label, o.Consequence)
				label := strconv.Itoa(o.Number) + ". " + optLabel
				if o.Recommended {
					label += " ★"
				}
				rows = append(rows, []button{{text: clamp(label, buttonUnits), verb: a.Action, choice: o.Number}})
			}
		case len(a.Moves) > 0:
			for i, m := range a.Moves {
				rows = append(rows, []button{{text: clamp(strconv.Itoa(i+1)+". "+m.Label, buttonUnits), verb: a.Action, choice: i + 1}})
			}
		case a.RequiresWords:
			// Answered by a reply: the card's hint says how.
		default:
			label := a.Label
			if key := "cards.button." + a.Action; s.cat.Has(key) {
				label = t(key, nil)
			}
			plain = append(plain, button{text: clamp(label, buttonUnits), verb: a.Action})
		}
	}
	for i := 0; i < len(plain); i += 2 {
		rows = append(rows, plain[i:min(i+2, len(plain))])
	}
	tail := []button{{text: t("decide.button.refresh", nil), verb: verbRefresh}}
	if c.Preview != nil && c.Preview.Markdown != "" && !inlined {
		tail = append([]button{{text: t("decide.button.report", nil), verb: verbReport}}, tail...)
	}
	return append(rows, tail)
}

// clamp cuts plain text to n UTF-16 units, marking a cut with an ellipsis.
func clamp(s string, n int) string {
	if tg.UTF16Len(s) <= n {
		return s
	}
	if n <= 1 {
		return "…"
	}
	units := 0
	for i, r := range s {
		u := 1
		if r >= 0x10000 {
			u = 2
		}
		if units+u > n-1 {
			return s[:i] + "…"
		}
		units += u
	}
	return s
}
