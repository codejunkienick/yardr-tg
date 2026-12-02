package tg

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Telegram's limits on visible text, in UTF-16 code units.
const (
	MaxTextUnits    = 4096
	MaxCaptionUnits = 1024
	// HTMLSourceMaxUnits bounds the raw markup handed to the validator; the
	// visible text Telegram counts is checked against the limits above.
	HTMLSourceMaxUnits = 16384
)

// UTF16Len is the length of s in UTF-16 code units, as Telegram counts it:
// a character outside the Basic Multilingual Plane (most emoji) is two.
func UTF16Len(s string) int {
	n := 0
	for _, r := range s {
		n += runeUnits(r)
	}
	return n
}

func runeUnits(r rune) int {
	if r >= 0x10000 {
		return 2
	}
	return 1
}

// HTML refusal rules; the names match yardr-telegram's receipts.
const (
	RuleSourceTooLong        = "html_source_too_long"
	RuleTextNotEscaped       = "html_text_not_escaped"
	RuleTagsUnbalanced       = "html_tags_unbalanced"
	RuleTagNotAllowed        = "html_tag_not_allowed"
	RuleNestingNotAllowed    = "html_nesting_not_allowed"
	RuleAttributeNotAllowed  = "html_attribute_not_allowed"
	RuleLinkSchemeNotAllowed = "html_link_scheme_not_allowed"
	RuleInvalidUnicode       = "html_invalid_unicode"
)

// HTMLError is a refusal of Telegram HTML: the rule it broke and the byte
// offset of the token that broke it, never the text itself.
type HTMLError struct {
	Rule   string
	Offset int
}

func (e *HTMLError) Error() string { return fmt.Sprintf("%s at byte %d", e.Rule, e.Offset) }

// HTMLTags are the tags Telegram's HTML parse mode takes.
var HTMLTags = map[string]bool{
	"b": true, "strong": true, "i": true, "em": true, "u": true, "ins": true,
	"s": true, "strike": true, "del": true, "code": true, "pre": true, "a": true,
	"blockquote": true, "tg-spoiler": true,
}

// HTMLLinkSchemes are the href schemes allowed in <a>.
var HTMLLinkSchemes = map[string]bool{"http": true, "https": true, "tg": true}

var (
	htmlTokenRE   = regexp.MustCompile(`<[^<>]*>|&[^&;<>\s]*;?|[<>]`)
	htmlTagRE     = regexp.MustCompile(`<[^<>]*>`)
	htmlOpenRE    = regexp.MustCompile(`^<([a-z][a-z-]*)((?:\s+[a-z]+(?:="[^"<>]*")?)*)\s*>$`)
	htmlCloseRE   = regexp.MustCompile(`^</([a-z][a-z-]*)\s*>$`)
	htmlAttrRE    = regexp.MustCompile(`\s+([a-z]+)(?:="([^"<>]*)")?`)
	htmlEntityRE  = regexp.MustCompile(`^&(?:lt|gt|amp|quot|#[0-9]{1,7}|#x[0-9a-fA-F]{1,6});$`)
	codeClassRE   = regexp.MustCompile(`^language-[A-Za-z0-9_+-]{1,32}$`)
	urlSchemeRE   = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9+.-]*):`)
	namedEntities = map[string]string{"&lt;": "<", "&gt;": ">", "&amp;": "&", "&quot;": `"`}
)

// htmlToken is one piece of validated markup.
type htmlToken struct {
	kind  byte   // 't' text, 'e' entity, 'o' open tag, 'c' close tag
	raw   string // as written
	text  string // visible text: the text itself or the decoded entity
	tag   string // for 'o' and 'c'
	start int    // byte offset in the source
}

// ValidateHTML checks text against Telegram's HTML subset as yardr-telegram
// does, returning nil or the *HTMLError naming the broken rule.
func ValidateHTML(text string) error {
	_, err := tokenizeHTML(text)
	return err
}

// VisibleText validates text and returns what Telegram shows and counts:
// tags removed, the allowed entities decoded.
func VisibleText(text string) (string, error) {
	toks, err := tokenizeHTML(text)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, t := range toks {
		b.WriteString(t.text)
	}
	return b.String(), nil
}

func tokenizeHTML(text string) ([]htmlToken, error) {
	if !utf8.ValidString(text) {
		return nil, &HTMLError{Rule: RuleInvalidUnicode}
	}
	if UTF16Len(text) > HTMLSourceMaxUnits {
		return nil, &HTMLError{Rule: RuleSourceTooLong}
	}
	var (
		toks  []htmlToken
		stack []string
		pos   int
	)
	for _, m := range htmlTokenRE.FindAllStringIndex(text, -1) {
		if m[0] > pos {
			toks = append(toks, htmlToken{kind: 't', raw: text[pos:m[0]], text: text[pos:m[0]], start: pos})
		}
		pos = m[1]
		tok := text[m[0]:m[1]]
		fail := func(rule string) ([]htmlToken, error) { return nil, &HTMLError{Rule: rule, Offset: m[0]} }
		if tok == "<" || tok == ">" {
			return fail(RuleTextNotEscaped)
		}
		if tok[0] == '&' {
			decoded, ok := decodeEntity(tok)
			if !ok {
				return fail(RuleTextNotEscaped)
			}
			toks = append(toks, htmlToken{kind: 'e', raw: tok, text: decoded, start: m[0]})
			continue
		}
		if c := htmlCloseRE.FindStringSubmatch(tok); c != nil {
			if len(stack) == 0 || stack[len(stack)-1] != c[1] {
				return fail(RuleTagsUnbalanced)
			}
			stack = stack[:len(stack)-1]
			toks = append(toks, htmlToken{kind: 'c', raw: tok, tag: c[1], start: m[0]})
			continue
		}
		o := htmlOpenRE.FindStringSubmatch(tok)
		if o == nil || !HTMLTags[o[1]] {
			return fail(RuleTagNotAllowed)
		}
		tag, parent := o[1], ""
		if len(stack) > 0 {
			parent = stack[len(stack)-1]
		}
		if parent == "code" || (parent == "pre" && tag != "code") ||
			((tag == "pre" || tag == "blockquote" || tag == "a") && contains(stack, tag)) ||
			(tag == "pre" && contains(stack, "code")) {
			return fail(RuleNestingNotAllowed)
		}
		if rule := checkAttributes(tag, o[2], parent); rule != "" {
			return fail(rule)
		}
		stack = append(stack, tag)
		toks = append(toks, htmlToken{kind: 'o', raw: tok, tag: tag, start: m[0]})
	}
	if len(stack) > 0 {
		return nil, &HTMLError{Rule: RuleTagsUnbalanced, Offset: len(text)}
	}
	if pos < len(text) {
		toks = append(toks, htmlToken{kind: 't', raw: text[pos:], text: text[pos:], start: pos})
	}
	return toks, nil
}

func contains(stack []string, tag string) bool {
	for _, t := range stack {
		if t == tag {
			return true
		}
	}
	return false
}

// decodeEntity decodes one allowed entity; a NUL, a surrogate or a point
// past Unicode is refused rather than quietly turned into U+FFFD.
func decodeEntity(tok string) (string, bool) {
	if !htmlEntityRE.MatchString(tok) {
		return "", false
	}
	if s, ok := namedEntities[tok]; ok {
		return s, true
	}
	digits, base := tok[2:len(tok)-1], 10
	if digits[0] == 'x' {
		digits, base = digits[1:], 16
	}
	n, err := strconv.ParseInt(digits, base, 32)
	if err != nil || n == 0 || (n >= 0xD800 && n <= 0xDFFF) || n > 0x10FFFF {
		return "", false
	}
	return string(rune(n)), true
}

// checkAttributes returns "" when a tag's attributes are allowed, else the rule.
func checkAttributes(tag, raw, parent string) string {
	attrs := map[string]string{}
	for _, m := range htmlAttrRE.FindAllStringSubmatch(raw, -1) {
		if _, dup := attrs[m[1]]; dup {
			return RuleAttributeNotAllowed
		}
		attrs[m[1]] = m[2]
	}
	only := func(name string) bool { _, ok := attrs[name]; return ok && len(attrs) == 1 }
	switch {
	case tag == "a":
		if !only("href") || attrs["href"] == "" {
			return RuleAttributeNotAllowed
		}
		if !HTMLLinkSchemes[linkScheme(attrs["href"])] {
			return RuleLinkSchemeNotAllowed
		}
		return ""
	case tag == "code" && len(attrs) > 0:
		if !only("class") || parent != "pre" || !codeClassRE.MatchString(attrs["class"]) {
			return RuleAttributeNotAllowed
		}
		return ""
	case tag == "blockquote" && len(attrs) > 0:
		if !only("expandable") || attrs["expandable"] != "" {
			return RuleAttributeNotAllowed
		}
		return ""
	case len(attrs) > 0:
		return RuleAttributeNotAllowed
	}
	return ""
}

// linkScheme is the lowercased scheme of an href after entity decoding, or
// "" when it has none or the URL is not one Telegram could open as written
// (a broken IPv6 bracket, a character outside ASCII in the host part).
func linkScheme(href string) string {
	var b strings.Builder
	rest := href
	for rest != "" {
		i := strings.IndexByte(rest, '&')
		if i < 0 {
			b.WriteString(rest)
			break
		}
		b.WriteString(rest[:i])
		rest = rest[i:]
		// A bare & stays itself, as html.unescape leaves it.
		if j := strings.IndexByte(rest, ';'); j > 0 {
			if d, ok := decodeEntity(rest[:j+1]); ok {
				b.WriteString(d)
				rest = rest[j+1:]
				continue
			}
		}
		b.WriteByte('&')
		rest = rest[1:]
	}
	u := b.String()
	m := urlSchemeRE.FindStringSubmatch(u)
	if m == nil {
		return ""
	}
	after := u[len(m[0]):]
	if strings.HasPrefix(after, "//") {
		host := after[2:]
		if k := strings.IndexAny(host, "/?#"); k >= 0 {
			host = host[:k]
		}
		for _, r := range host {
			if r > 0x7e || r <= 0x20 {
				return ""
			}
		}
		if strings.Contains(host, "[") && !strings.Contains(host, "]") {
			return ""
		}
	}
	return strings.ToLower(m[1])
}

// Render is the text Telegram gets (HTML for html and markdown) and the
// visible text it counts; a refusal reason for text it would not take.
func Render(text, format string) (body, visible, reason string) {
	switch format {
	case "markdown":
		html, err := Markdown(text)
		if err != nil {
			var me *MarkdownError
			if errors.As(err, &me) {
				return "", "", me.Reason
			}
			return "", "", "markdown_invalid"
		}
		text = html
		fallthrough
	case "html":
		v, err := VisibleText(text)
		if err != nil {
			var he *HTMLError
			if errors.As(err, &he) {
				return "", "", he.Rule
			}
			return "", "", "invalid_html"
		}
		return text, v, ""
	}
	return text, text, ""
}
