package tg

import (
	"fmt"
	"strings"
)

// unit is one indivisible piece of markup for splitting: a character, an
// entity, or a tag. Only characters and entities are visible.
type unit struct {
	raw   string
	width int    // visible UTF-16 units
	open  string // tag opened, raw kept for reopening
	close string // tag closed
	nl    bool   // a visible newline
}

func htmlUnits(text string) ([]unit, error) {
	toks, err := tokenizeHTML(text)
	if err != nil {
		return nil, err
	}
	var out []unit
	for _, t := range toks {
		switch t.kind {
		case 't':
			for _, r := range t.raw {
				out = append(out, unit{raw: string(r), width: runeUnits(r), nl: r == '\n'})
			}
		case 'e':
			out = append(out, unit{raw: t.raw, width: UTF16Len(t.text)})
		case 'o':
			out = append(out, unit{raw: t.raw, open: t.tag})
		case 'c':
			out = append(out, unit{raw: t.raw, close: t.tag})
		}
	}
	return out, nil
}

// SplitHTML cuts valid Telegram HTML into messages of at most limit visible
// UTF-16 units each. It cuts at the last newline that fits (dropping it)
// and else between two characters, never inside a tag, an entity or a
// surrogate pair; tags open at a cut are closed there and reopened, with
// their attributes, at the start of the next part, so every part is valid
// HTML on its own.
func SplitHTML(text string, limit int) ([]string, error) {
	if limit < 2 {
		return nil, fmt.Errorf("tg: split limit %d is under 2 UTF-16 units", limit)
	}
	units, err := htmlUnits(text)
	if err != nil {
		return nil, err
	}
	return splitUnits(units, limit), nil
}

// SplitPlain cuts plain text the same way; it carries no markup.
func SplitPlain(text string, limit int) ([]string, error) {
	if limit < 2 {
		return nil, fmt.Errorf("tg: split limit %d is under 2 UTF-16 units", limit)
	}
	var units []unit
	for _, r := range text {
		units = append(units, unit{raw: string(r), width: runeUnits(r), nl: r == '\n'})
	}
	return splitUnits(units, limit), nil
}

// openTag is an element open at a cut.
type openTag struct{ tag, raw string }

func splitUnits(units []unit, limit int) []string {
	var parts []string
	var stack []openTag
	for start := 0; start < len(units); {
		used, end, next, lastNL := 0, len(units), len(units), -1
		for i := start; i < len(units); i++ {
			u := units[i]
			if used+u.width > limit {
				if lastNL > start {
					end, next = lastNL, lastNL+1
				} else {
					end, next = i, i
				}
				break
			}
			used += u.width
			if u.nl {
				lastNL = i
			}
		}
		// A tag opened right at a cut starts the next part instead.
		for next == end && end > start+1 && units[end-1].open != "" {
			end, next = end-1, next-1
		}
		var b strings.Builder
		for _, o := range stack {
			b.WriteString(o.raw)
		}
		visible := 0
		for _, u := range units[start:end] {
			b.WriteString(u.raw)
			visible += u.width
			switch {
			case u.open != "":
				stack = append(stack, openTag{u.open, u.raw})
			case u.close != "":
				stack = stack[:len(stack)-1]
			}
		}
		// The dropped newline at a cut is visible text but no tag, so the
		// stack is already right for the next part.
		for i := len(stack) - 1; i >= 0; i-- {
			b.WriteString("</" + stack[i].tag + ">")
		}
		if visible > 0 {
			parts = append(parts, b.String())
		}
		start = next
		// Tags closing right after a cut are already closed by this part.
		for start < len(units) && units[start].close != "" {
			stack = stack[:len(stack)-1]
			start++
		}
	}
	return parts
}
