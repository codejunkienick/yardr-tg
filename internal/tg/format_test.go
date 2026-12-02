package tg

import (
	"errors"
	"strings"
	"testing"
)

func TestUTF16LenCountsSurrogatePairs(t *testing.T) {
	for s, want := range map[string]int{
		"":                        0,
		"abc":                     3,
		"é":                       1,
		"😀":                       2,
		"👩‍💻":                     5,
		"x😀y":                     4,
		strings.Repeat("😀", 2048): 4096,
	} {
		if got := UTF16Len(s); got != want {
			t.Errorf("UTF16Len(%q) = %d, want %d", s, got, want)
		}
	}
}

func TestValidateHTMLAcceptsEveryAllowedTag(t *testing.T) {
	text := `<b>b</b><strong>s</strong><i>i</i><em>e</em><u>u</u><ins>n</ins><s>s</s><strike>k</strike><del>d</del>` +
		`<code>c</code><pre>p</pre><pre><code class="language-python">x = 1</code></pre>` +
		`<a href="https://example.com/a?b=1&amp;c=2">l</a><a href="tg://user?id=1">t</a><a href="HTTP://x.y/?a=1&b=2">h</a>` +
		`<blockquote>q</blockquote><blockquote expandable>q</blockquote><tg-spoiler>sp</tg-spoiler>` +
		`&lt;&gt;&amp;&quot;&#33;&#x41;`
	visible, err := VisibleText(text)
	if err != nil {
		t.Fatal(err)
	}
	if want := `bsieunskdcpx = 1lthqqsp<>&"!A`; visible != want {
		t.Fatalf("visible %q, want %q", visible, want)
	}
}

func TestValidateHTMLRefusalsNameTheRule(t *testing.T) {
	cases := map[string]string{
		`<script>x</script>`:                RuleTagNotAllowed,
		`<span class="tg-spoiler">x</span>`: RuleTagNotAllowed,
		`line<br>break`:                     RuleTagNotAllowed,
		`<B>caps</B>`:                       RuleTagNotAllowed,
		`<b/>`:                              RuleTagNotAllowed,
		`<a href='https://x.y'>single quotes</a>`:      RuleTagNotAllowed,
		`<b class="x">x</b>`:                           RuleAttributeNotAllowed,
		`<a>no href</a>`:                               RuleAttributeNotAllowed,
		`<a href="">empty</a>`:                         RuleAttributeNotAllowed,
		`<a href="https://x.y" href="https://z">x</a>`: RuleAttributeNotAllowed,
		`<a href="https://x.y" title="t">x</a>`:        RuleAttributeNotAllowed,
		`<code class="language-js">inline</code>`:      RuleAttributeNotAllowed,
		`<pre><code class="lang-js">x</code></pre>`:    RuleAttributeNotAllowed,
		`<blockquote expandable="yes">x</blockquote>`:  RuleAttributeNotAllowed,
		`<a href="javascript:alert(1)">x</a>`:          RuleLinkSchemeNotAllowed,
		`<a href="java&#115;cript:alert(1)">x</a>`:     RuleLinkSchemeNotAllowed,
		`<a href="mailto:a@b.c">x</a>`:                 RuleLinkSchemeNotAllowed,
		`<a href="/relative">x</a>`:                    RuleLinkSchemeNotAllowed,
		`<a href=" https://x.y">x</a>`:                 RuleLinkSchemeNotAllowed,
		`<a href="https://[::1">x</a>`:                 RuleLinkSchemeNotAllowed,
		`<a href="http://[">x</a>`:                     RuleLinkSchemeNotAllowed,
		"<a href=\"https://a℀b\">x</a>":                RuleLinkSchemeNotAllowed,
		`1 < 2`:                                        RuleTextNotEscaped,
		`2 > 1`:                                        RuleTextNotEscaped,
		`Tom & Jerry`:                                  RuleTextNotEscaped,
		`&nbsp;`:                                       RuleTextNotEscaped,
		`&amp`:                                         RuleTextNotEscaped,
		`&#xD800;`:                                     RuleTextNotEscaped,
		`&#0;`:                                         RuleTextNotEscaped,
		`&#x110000;`:                                   RuleTextNotEscaped,
		`<b>open`:                                      RuleTagsUnbalanced,
		`</b>close`:                                    RuleTagsUnbalanced,
		`<b><i>x</b></i>`:                              RuleTagsUnbalanced,
		`<code><b>x</b></code>`:                        RuleNestingNotAllowed,
		`<pre><b>x</b></pre>`:                          RuleNestingNotAllowed,
		`<code><pre>x</pre></code>`:                    RuleNestingNotAllowed,
		`<a href="https://x.y"><a href="https://x.y">x</a></a>`: RuleNestingNotAllowed,
		`<blockquote><blockquote>x</blockquote></blockquote>`:   RuleNestingNotAllowed,
		`<pre><pre>x</pre></pre>`:                               RuleNestingNotAllowed,
		"bad \xff byte":                                         RuleInvalidUnicode,
		strings.Repeat("<b></b>", 3000) + "x":                   RuleSourceTooLong,
	}
	for text, rule := range cases {
		err := ValidateHTML(text)
		var he *HTMLError
		if !errors.As(err, &he) || he.Rule != rule {
			t.Errorf("ValidateHTML(%.60q) = %v, want rule %s", text, err, rule)
			continue
		}
		// The refusal names the rule and a position, never the text.
		if strings.Contains(err.Error(), "Jerry") || strings.Contains(err.Error(), "script") {
			t.Errorf("refusal %q echoes the text", err)
		}
	}
}

func TestVisibleTextCountsAgainstTelegramLimits(t *testing.T) {
	ok := "<b>" + strings.Repeat("x", 4000) + "</b>" + strings.Repeat("&amp;", 96)
	v, err := VisibleText(ok)
	if err != nil || UTF16Len(v) != MaxTextUnits {
		t.Fatalf("visible units %d err %v", UTF16Len(v), err)
	}
	v, _ = VisibleText("<i>" + strings.Repeat("😀", 2049) + "</i>")
	if UTF16Len(v) != 4098 || len([]rune(v)) != 2049 {
		t.Fatalf("astral visible units %d", UTF16Len(v))
	}
}

// checkParts asserts every part is valid HTML within limit and that the
// parts' visible text is the source's, less the newlines dropped at cuts.
func checkParts(t *testing.T, source string, parts []string, limit int) {
	t.Helper()
	whole, err := VisibleText(source)
	if err != nil {
		t.Fatal(err)
	}
	var joined strings.Builder
	for i, p := range parts {
		v, err := VisibleText(p)
		if err != nil {
			t.Fatalf("part %d %q invalid: %v", i, p, err)
		}
		if n := UTF16Len(v); n > limit || n == 0 {
			t.Fatalf("part %d has %d visible units, limit %d", i, n, limit)
		}
		joined.WriteString(v)
	}
	if strip := func(s string) string { return strings.ReplaceAll(s, "\n", "") }; strip(joined.String()) != strip(whole) {
		t.Fatalf("parts lost text:\n%q\n%q", joined.String(), whole)
	}
}

func TestSplitHTMLKeepsTagsBalancedAndPrefersNewlines(t *testing.T) {
	src := `<b>aaaa` + "\n" + `bbbb <i>cccc dddd</i></b> eeee`
	parts, err := SplitHTML(src, 8)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"<b>aaaa</b>", "<b>bbbb <i>ccc</i></b>", "<b><i>c dddd</i></b> e", "eee"}
	if strings.Join(parts, "|") != strings.Join(want, "|") {
		t.Fatalf("parts %q, want %q", parts, want)
	}
	checkParts(t, src, parts, 8)

	// Attributes come back with a reopened tag; a pre block cuts on its lines.
	src = `<pre><code class="language-go">` + strings.Repeat("line\n", 6) + `</code></pre><a href="https://x.y/?a=1&amp;b=2">link text</a>`
	parts, err = SplitHTML(src, 12)
	if err != nil {
		t.Fatal(err)
	}
	checkParts(t, src, parts, 12)
	if !strings.HasPrefix(parts[1], `<pre><code class="language-go">line`) {
		t.Fatalf("reopened pre lost its class: %q", parts[1])
	}
	last := parts[len(parts)-1]
	if !strings.HasPrefix(last, `<a href="https://x.y/?a=1&amp;b=2">`) {
		t.Fatalf("link not reopened with its href: %q", parts)
	}
}

func TestSplitHTMLNeverCutsASurrogatePairOrEntity(t *testing.T) {
	src := "<i>" + strings.Repeat("😀", 5) + "&amp;" + strings.Repeat("😀", 3) + "</i>"
	for limit := 2; limit <= 9; limit++ {
		parts, err := SplitHTML(src, limit)
		if err != nil {
			t.Fatal(err)
		}
		checkParts(t, src, parts, limit)
		for _, p := range parts {
			if strings.ContainsRune(p, '�') || strings.Contains(p, "&am<") {
				t.Fatalf("limit %d cut a character: %q", limit, p)
			}
		}
	}
	// 4096 units of emoji fit one message exactly; one more needs two.
	parts, _ := SplitPlain(strings.Repeat("😀", 2048), MaxTextUnits)
	if len(parts) != 1 {
		t.Fatalf("2048 emoji split into %d", len(parts))
	}
	parts, _ = SplitPlain(strings.Repeat("😀", 2048)+"x", MaxTextUnits)
	if len(parts) != 2 || parts[1] != "x" {
		t.Fatalf("2048 emoji + x split into %q", parts[len(parts)-1])
	}
}

func TestSplitRefusesInvalidHTMLAndTinyLimits(t *testing.T) {
	if _, err := SplitHTML("a < b", 10); err == nil {
		t.Fatal("invalid HTML split")
	}
	if _, err := SplitHTML("ab", 1); err == nil {
		t.Fatal("limit 1 accepted")
	}
	if parts, err := SplitHTML("<b>short</b>", 100); err != nil || len(parts) != 1 || parts[0] != "<b>short</b>" {
		t.Fatalf("short text %q %v", parts, err)
	}
}

func TestSplitPlainPrefersNewlines(t *testing.T) {
	parts, _ := SplitPlain("one two\nthree four five", 12)
	if strings.Join(parts, "|") != "one two|three four f|ive" {
		t.Fatalf("plain parts %q", parts)
	}
}

// FuzzSplitHTML: any valid HTML (rendered from fuzzed Markdown) splits into
// valid parts within the limit that keep every visible character.
func FuzzSplitHTML(f *testing.F) {
	for _, s := range []string{"**a** *b*\n`c` [d](https://e)", "> x\n> y\n\n```\n1\n2\n```", "- 😀 one\n- two", strings.Repeat("ab\n", 40)} {
		f.Add(s, uint8(5))
	}
	f.Fuzz(func(t *testing.T, s string, n uint8) {
		html, err := Markdown(s)
		if err != nil {
			return
		}
		limit := 2 + int(n)%60
		parts, err := SplitHTML(html, limit)
		if err != nil {
			t.Fatal(err)
		}
		checkParts(t, html, parts, limit)
	})
}
