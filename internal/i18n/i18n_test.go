package i18n

import (
	"reflect"
	"strings"
	"testing"
)

func mustTables(t *testing.T) (Table, Table) {
	t.Helper()
	all, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	return all[English], all[Russian]
}

func TestCatalogParityKeysAndPlaceholders(t *testing.T) {
	en, ru := mustTables(t)
	if len(en) < 500 {
		t.Fatalf("en.json has %d keys; the bridge text table was not carried over", len(en))
	}
	for key := range en {
		if _, ok := ru[key]; !ok {
			t.Errorf("ru.json lacks key %q", key)
		}
	}
	for key := range ru {
		if _, ok := en[key]; !ok {
			t.Errorf("ru.json has key %q that en.json lacks", key)
		}
	}
	for key, enText := range en {
		ruText, ok := ru[key]
		if !ok {
			continue
		}
		a, errA := Placeholders(enText)
		b, errB := Placeholders(ruText)
		if errA != nil || errB != nil {
			t.Errorf("%s: placeholders unreadable: en %v, ru %v", key, errA, errB)
			continue
		}
		if !reflect.DeepEqual(a, b) {
			t.Errorf("%s: placeholders differ: en %v, ru %v", key, a, b)
		}
		if strings.TrimSpace(ruText) == "" && strings.TrimSpace(enText) != "" {
			t.Errorf("%s: ru text is blank", key)
		}
	}
}

func TestForSelectsLanguageAndFallsBack(t *testing.T) {
	ru := MustFor(Russian)
	if ru.Language() != Russian {
		t.Fatalf("language %q", ru.Language())
	}
	if got := ru.T("decide.button.later", nil); got != "Отложить" {
		t.Fatalf("ru later = %q", got)
	}
	for _, lang := range []string{"", "de", "EN"} {
		c := MustFor(lang)
		if c.Language() != English {
			t.Fatalf("%q -> %q, want en", lang, c.Language())
		}
		if got := c.T("decide.button.later", nil); got != "Later" {
			t.Fatalf("%q later = %q", lang, got)
		}
	}
}

func TestMissingTranslationFallsBackPerKey(t *testing.T) {
	en := Table{"a": "A {x}", "b": "B"}
	c := &Catalog{lang: Russian, table: Table{"a": "А {x}"}, en: en}
	if got := c.T("b", nil); got != "B" {
		t.Fatalf("fallback = %q", got)
	}
	if got := c.T("a", map[string]any{"x": 1}); got != "А 1" {
		t.Fatalf("translated = %q", got)
	}
}

func TestFormatNamedPlaceholders(t *testing.T) {
	c := MustFor(English)
	got, err := c.Format("decide.card.heading", map[string]any{"yard": "odyssey", "bead": "b-1", "n": 3})
	if err != nil || got != "odyssey · b-1 · ask #3" {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := c.Format("no.such.key", nil); err == nil || !strings.Contains(err.Error(), "no.such.key") {
		t.Fatalf("unknown key error = %v", err)
	}
	_, err = c.Format("decide.card.heading", map[string]any{"yard": "y"})
	if err == nil || !strings.Contains(err.Error(), `missing field "bead"`) {
		t.Fatalf("missing field error = %v", err)
	}
	if got := c.T("no.such.key", nil); got != "no.such.key" {
		t.Fatalf("T unknown = %q", got)
	}
	if got := c.T("decide.card.why", nil); got != "Why: {why}" {
		t.Fatalf("T missing field = %q", got)
	}
}

func TestRenderIsSinglePassAndEscapes(t *testing.T) {
	c := &Catalog{lang: English, en: Table{"k": "{{lit}} {a} {b} }}"}, table: Table{}}
	got := c.T("k", map[string]any{"a": "{b}", "b": "B"})
	if got != "{lit} {b} B }" {
		t.Fatalf("got %q", got)
	}
}

func TestParseTableFailsClosed(t *testing.T) {
	cases := map[string]string{
		`[]`:                    "not a JSON object",
		`{"a": 1}`:              `key "a": value is not a string`,
		`{"a": "x", "a": "y"}`:  `key "a" repeats`,
		`{"a": "{unclosed"}`:    `key "a": unclosed {`,
		`{"a": "x}"}`:           `key "a": unmatched }`,
		`{"a": "{0}"}`:          `key "a": placeholder {0}`,
		`{"a": "{x:>3}"}`:       `key "a": placeholder {x:>3}`,
		`{"a": "x"} {"b": "y"}`: "trailing data",
	}
	for raw, want := range cases {
		_, err := ParseTable([]byte(raw))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %v, want %q", raw, err, want)
		}
	}
}

func TestMediaAndHubKeysPresent(t *testing.T) {
	c := MustFor(Russian)
	for _, key := range []string{"media.transcribe.failed", "media.transcribe.error.timeout", "yard.menu",
		"decide.list.empty", "quota.menu", "crew.menu", "mail.header", "peer_mail.incoming"} {
		if !c.Has(key) {
			t.Errorf("missing key %s", key)
		}
	}
	got, err := c.Format("media.transcribe.failed", map[string]any{"reason": "x"})
	if err != nil || got != "расшифровка не удалась: x" {
		t.Fatalf("got %q, %v", got, err)
	}
}
