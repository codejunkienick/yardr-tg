// Package i18n holds the bridge's own fixed user-facing text in English and
// Russian. Each language is one flat JSON object of dotted keys to plain-text
// templates with named {field} placeholders; {{ and }} stand for literal
// braces. Escaping and markup stay with the caller.
package i18n

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Languages with a shipped table; English is the source and the fallback.
const (
	English = "en"
	Russian = "ru"
)

//go:embed en.json
var enJSON []byte

//go:embed ru.json
var ruJSON []byte

// Table is one language's key -> template map.
type Table map[string]string

// Catalog renders one language's templates, falling back to English per key.
type Catalog struct {
	lang  string
	table Table
	en    Table
}

var (
	loadOnce sync.Once
	tables   map[string]Table
	loadErr  error
)

// Load parses both embedded tables once; the error names the table and why.
func Load() (map[string]Table, error) {
	loadOnce.Do(func() {
		tables = map[string]Table{}
		for _, src := range []struct {
			lang string
			raw  []byte
		}{{English, enJSON}, {Russian, ruJSON}} {
			t, err := ParseTable(src.raw)
			if err != nil {
				loadErr = fmt.Errorf("i18n: %s.json: %w", src.lang, err)
				return
			}
			tables[src.lang] = t
		}
	})
	return tables, loadErr
}

// ParseTable decodes one flat JSON object of string values. A non-string
// value, a duplicate key or a malformed template is an error naming the key.
func ParseTable(raw []byte) (Table, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil, fmt.Errorf("not a JSON object")
	}
	t := Table{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("malformed JSON: %v", err)
		}
		key := tok.(string)
		var value string
		if err := dec.Decode(&value); err != nil {
			return nil, fmt.Errorf("key %q: value is not a string", key)
		}
		if _, dup := t[key]; dup {
			return nil, fmt.Errorf("key %q repeats", key)
		}
		if _, err := Placeholders(value); err != nil {
			return nil, fmt.Errorf("key %q: %w", key, err)
		}
		t[key] = value
	}
	if _, err := dec.Token(); err != nil {
		return nil, fmt.Errorf("malformed JSON: %v", err)
	}
	if dec.More() {
		return nil, fmt.Errorf("trailing data after the object")
	}
	return t, nil
}

// For returns the catalog of lang; an unknown or empty language is English.
func For(lang string) (*Catalog, error) {
	all, err := Load()
	if err != nil {
		return nil, err
	}
	t, ok := all[lang]
	if !ok {
		lang, t = English, all[English]
	}
	return &Catalog{lang: lang, table: t, en: all[English]}, nil
}

// MustFor is For for program start, where a broken embedded table is a build bug.
func MustFor(lang string) *Catalog {
	c, err := For(lang)
	if err != nil {
		panic(err)
	}
	return c
}

// Language is the code this catalog renders.
func (c *Catalog) Language() string { return c.lang }

// Has reports whether key exists in the English source table.
func (c *Catalog) Has(key string) bool {
	_, ok := c.en[key]
	return ok
}

// Template is the raw template of key in this language, else English.
func (c *Catalog) Template(key string) (string, bool) {
	if v, ok := c.table[key]; ok {
		return v, true
	}
	v, ok := c.en[key]
	return v, ok
}

// Format renders key with args, or an error naming the unknown key or the
// first missing field.
func (c *Catalog) Format(key string, args map[string]any) (string, error) {
	tmpl, ok := c.Template(key)
	if !ok {
		return "", fmt.Errorf("i18n: unknown key %q", key)
	}
	out, missing := render(tmpl, args)
	if missing != "" {
		return "", fmt.Errorf("i18n: key %q: missing field %q", key, missing)
	}
	return out, nil
}

// T renders key with args and never fails: an unknown key renders as the key
// itself, a missing field stays as its {field} placeholder.
func (c *Catalog) T(key string, args map[string]any) string {
	tmpl, ok := c.Template(key)
	if !ok {
		return key
	}
	out, _ := render(tmpl, args)
	return out
}

// Placeholders lists the distinct field names of tmpl, sorted, or an error
// for an unbalanced brace or a field that is not a plain name.
func Placeholders(tmpl string) ([]string, error) {
	seen := map[string]bool{}
	for i := 0; i < len(tmpl); i++ {
		switch tmpl[i] {
		case '{':
			if i+1 < len(tmpl) && tmpl[i+1] == '{' {
				i++
				continue
			}
			end := strings.IndexByte(tmpl[i+1:], '}')
			if end < 0 {
				return nil, fmt.Errorf("unclosed { at byte %d", i)
			}
			name := tmpl[i+1 : i+1+end]
			if !validField(name) {
				return nil, fmt.Errorf("placeholder {%s} is not a plain field name", name)
			}
			seen[name] = true
			i += end + 1
		case '}':
			if i+1 < len(tmpl) && tmpl[i+1] == '}' {
				i++
				continue
			}
			return nil, fmt.Errorf("unmatched } at byte %d", i)
		}
	}
	names := make([]string, 0, len(seen))
	for n := range seen {
		names = append(names, n)
	}
	sort.Strings(names)
	return names, nil
}

func validField(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		letter := r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		if !letter && (i == 0 || r < '0' || r > '9') {
			return false
		}
	}
	return true
}

// render substitutes fields in one pass, so a value is never expanded again;
// it returns the first field args lacks, which stays as written.
func render(tmpl string, args map[string]any) (string, string) {
	var b strings.Builder
	missing := ""
	for i := 0; i < len(tmpl); i++ {
		ch := tmpl[i]
		if (ch == '{' || ch == '}') && i+1 < len(tmpl) && tmpl[i+1] == ch {
			b.WriteByte(ch)
			i++
			continue
		}
		if ch == '{' {
			if end := strings.IndexByte(tmpl[i+1:], '}'); end >= 0 {
				name := tmpl[i+1 : i+1+end]
				if v, ok := args[name]; ok && validField(name) {
					fmt.Fprint(&b, v)
				} else {
					if missing == "" {
						missing = name
					}
					b.WriteString(tmpl[i : i+end+2])
				}
				i += end + 1
				continue
			}
		}
		b.WriteByte(ch)
	}
	return b.String(), missing
}
