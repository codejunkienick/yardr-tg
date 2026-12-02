package tg

import (
	"errors"
	"strings"
	"testing"
)

func TestMarkdownRendersTelegramHTML(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Hello **bold**, *it*, __b__, _i_ and ~~gone~~",
			"Hello <b>bold</b>, <i>it</i>, <b>b</b>, <i>i</i> and <s>gone</s>"},
		{"***both*** **a *b* c** snake_case_word 2*3*4",
			"<b><i>both</i></b> <b>a <i>b</i> c</b> snake_case_word 2<i>3</i>4"},
		{"`x < y && z` and ``a ` b``", "<code>x &lt; y &amp;&amp; z</code> and <code>a ` b</code>"},
		{"[docs](https://a.b/?q=1&r=\"2\") <https://auto.link/x>",
			`<a href="https://a.b/?q=1&amp;r=&quot;2&quot;">docs</a> <a href="https://auto.link/x">https://auto.link/x</a>`},
		{"[**bold** link](tg://user?id=1)", `<a href="tg://user?id=1"><b>bold</b> link</a>`},
		{"![a *pic*](https://i/x.png)", "a pic (https://i/x.png)"},
		{"# Title\n\npara one\nstill one\n\npara two", "<b>Title</b>\n\npara one\nstill one\n\npara two"},
		{"Setext\n===", "<b>Setext</b>"},
		{"```python\nprint(1 < 2)\n```\nafter", "<pre><code class=\"language-python\">print(1 &lt; 2)\n</code></pre>\n\nafter"},
		{"~~~\nno **markdown** here\n~~~", "<pre><code>no **markdown** here\n</code></pre>"},
		{"```c#\nx\n```", "<pre><code>x\n</code></pre>"},
		{"```\nunclosed", "<pre><code>unclosed\n</code></pre>"},
		{"    indented\n    code\n\ntext", "<pre><code>indented\ncode\n</code></pre>\n\ntext"},
		{"- one\n- two\n* other", "• one\n• two\n\n• other"},
		{"3. c\n4. d", "3. c\n4. d"},
		{"1. a\n   more a\n2. b", "1. a\n  more a\n2. b"},
		{"- item\nlazy line\n- b", "• item\n  lazy line\n• b"},
		{"> quoted **text**\n> more", "&gt; quoted <b>text</b>\n&gt; more"},
		{"> ```\n> code\n> ```", "&gt; <pre><code>code\n</code></pre>"},
		{"a\n\n---\n\nb", "a\n\n---\n\nb"},
		{"<b>raw</b> & co", "&lt;b&gt;raw&lt;/b&gt; &amp; co"},
		{`\*not italic\* and a\` + "\nbreak", "*not italic* and a\nbreak"},
		{"**unclosed and *also", "**unclosed and *also"},
		{"**успех** **СССР** **voilà** **😅** *х*", "<b>успех</b> <b>СССР</b> <b>voilà</b> <b>😅</b> <i>х</i>"},
	}
	for _, c := range cases {
		got, err := Markdown(c.in)
		if err != nil {
			t.Errorf("Markdown(%q): %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("Markdown(%q)\n got %q\nwant %q", c.in, got, c.want)
		}
	}
}

func TestMarkdownRefusalsNameTheReason(t *testing.T) {
	cases := map[string]string{
		"\x00":                          "markdown_source_invalid_unicode",
		"bad \xff":                      "markdown_source_invalid_unicode",
		strings.Repeat("x", 16385):      "markdown_source_too_long",
		strings.Repeat(">", 500) + " x": "markdown_nesting_too_deep",
		"[x]()":                         "markdown_link_invalid",
	}
	for in, reason := range cases {
		_, err := Markdown(in)
		var me *MarkdownError
		if !errors.As(err, &me) || me.Reason != reason {
			t.Errorf("Markdown(%.30q) = %v, want %s", in, err, reason)
		}
	}
	for in, rule := range map[string]string{
		"[x](javascript:alert(1))": RuleLinkSchemeNotAllowed,
		"[x](/relative)":           RuleLinkSchemeNotAllowed,
		"[x](mailto:a@b.c)":        RuleLinkSchemeNotAllowed,
	} {
		_, err := Markdown(in)
		var he *HTMLError
		if !errors.As(err, &he) || he.Rule != rule {
			t.Errorf("Markdown(%q) = %v, want %s", in, err, rule)
		}
	}
}

// FuzzMarkdownAlwaysValid: whatever the input, the output is valid Telegram
// HTML or a named refusal; the seeds run as part of go test.
func FuzzMarkdownAlwaysValid(f *testing.F) {
	for _, s := range []string{
		"**a *b** c*", "[a [b](https://c)](https://d)", "`` ` ``", "> - > x\n> - y", "- a\n\n  ```\n  x\n  ```",
		"~~~a~~~", "***", "_a_b_", "[x](<https://a b>)", "1) a\n2) b", "\\", "* * *\n- - -", "#", "*a `*` b*",
		"[t](https://x \"title\")", "<https://x>", "**[x]" + strings.Repeat("&", 4000) + "**", "**[x](https://y)**", "> > > x", "&amp; &", "a  \nb",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		out, err := Markdown(s)
		if err != nil {
			var me *MarkdownError
			var he *HTMLError
			if !errors.As(err, &me) && !errors.As(err, &he) {
				t.Fatalf("Markdown(%q) unnamed error %v", s, err)
			}
			// Escaping can grow the source past the markup cap; that and a
			// link scheme are the only HTML rules rendering may break.
			if he != nil && he.Rule != RuleLinkSchemeNotAllowed && he.Rule != RuleSourceTooLong {
				t.Fatalf("Markdown(%q) produced invalid HTML: %v", s, err)
			}
			return
		}
		if err := ValidateHTML(out); err != nil {
			t.Fatalf("Markdown(%q) = %q invalid: %v", s, out, err)
		}
	})
}
