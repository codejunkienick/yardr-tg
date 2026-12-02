package tg

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MarkdownError is a Markdown source refused before rendering; Reason
// matches yardr-telegram's markdown.py.
type MarkdownError struct{ Reason string }

func (e *MarkdownError) Error() string { return e.Reason }

// maxNesting bounds quote, list and emphasis depth.
const maxNesting = 32

var (
	headingRE  = regexp.MustCompile(`^ {0,3}(#{1,6})(?:[ \t]+(.*?))?(?:[ \t]+#+)?[ \t]*$`)
	setextRE   = regexp.MustCompile(`^ {0,3}(=+|-+)[ \t]*$`)
	fenceRE    = regexp.MustCompile("^( {0,3})(`{3,}|~{3,})(.*)$")
	listRE     = regexp.MustCompile(`^( {0,3})([-+*]|[0-9]{1,9}[.)])([ \t]+|$)`)
	quoteRE    = regexp.MustCompile(`^ {0,3}> ?`)
	languageRE = regexp.MustCompile(`^[A-Za-z0-9_+-]{1,32}$`)
	autolinkRE = regexp.MustCompile(`^<([A-Za-z][A-Za-z0-9+.-]{1,31}:[^<>\s]*)>`)
)

// Markdown renders a CommonMark subset as Telegram HTML the way
// yardr-telegram's markdown.py does: **bold**, *italic*, ~~strike~~, `code`,
// fenced and indented code (language kept as a class), links, headings as
// bold lines, quotes as "&gt; " lines, lists as "• " and "N. " lines,
// blocks a blank line apart. Raw HTML is text. The result is checked with
// ValidateHTML, so it is valid Telegram HTML or an error.
func Markdown(source string) (string, error) {
	if !utf8.ValidString(source) || strings.ContainsRune(source, 0) {
		return "", &MarkdownError{"markdown_source_invalid_unicode"}
	}
	if UTF16Len(source) > HTMLSourceMaxUnits {
		return "", &MarkdownError{"markdown_source_too_long"}
	}
	source = strings.ReplaceAll(strings.ReplaceAll(source, "\r\n", "\n"), "\r", "\n")
	blocks, err := mdBlocks(strings.Split(source, "\n"), 0)
	if err != nil {
		return "", err
	}
	out := strings.Join(blocks, "\n\n")
	if err := ValidateHTML(out); err != nil {
		return "", err
	}
	return out, nil
}

func blank(line string) bool { return strings.TrimSpace(line) == "" }

func isRule(line string) bool {
	s := strings.NewReplacer(" ", "", "\t", "").Replace(line)
	if len(s) < 3 || len(line)-len(strings.TrimLeft(line, " ")) > 3 {
		return false
	}
	return strings.Count(s, s[:1]) == len(s) && strings.ContainsAny(s[:1], "-*_")
}

// startsBlock reports a line that ends a paragraph.
func startsBlock(line string) bool {
	if m := listRE.FindStringSubmatch(line); m != nil {
		n, err := strconv.Atoi(strings.TrimRight(m[2], ".)"))
		return m[3] != "" && (err != nil || n == 1)
	}
	return headingRE.MatchString(line) || fenceRE.MatchString(line) || quoteRE.MatchString(line) || isRule(line)
}

func indentOf(line string) int {
	n := 0
	for _, r := range line {
		switch r {
		case ' ':
			n++
		case '\t':
			n += 4 - n%4
		default:
			return n
		}
	}
	return n
}

// dedent removes up to n columns of leading spaces.
func dedent(line string, n int) string {
	i := 0
	for i < len(line) && i < n && line[i] == ' ' {
		i++
	}
	if i < n && i < len(line) && line[i] == '\t' {
		i++
	}
	return line[i:]
}

func mdBlocks(lines []string, depth int) ([]string, error) {
	if depth > maxNesting {
		return nil, &MarkdownError{"markdown_nesting_too_deep"}
	}
	var out []string
	for i := 0; i < len(lines); {
		line := lines[i]
		switch {
		case blank(line):
			i++
		case fenceRE.MatchString(line):
			m := fenceRE.FindStringSubmatch(line)
			indent, fence, info := len(m[1]), m[2], strings.TrimSpace(m[3])
			if fence[0] == '`' && strings.Contains(info, "`") {
				goto paragraph
			}
			var code strings.Builder
			for i++; i < len(lines); i++ {
				l := strings.TrimRight(lines[i], " \t")
				if t := strings.TrimLeft(l, " "); len(l)-len(t) <= 3 && strings.HasPrefix(t, fence) &&
					strings.Trim(t, fence[:1]) == "" {
					i++
					break
				}
				code.WriteString(dedent(lines[i], indent) + "\n")
			}
			out = append(out, pre(code.String(), info))
		case indentOf(line) >= 4:
			var code []string
			for ; i < len(lines) && (blank(lines[i]) || indentOf(lines[i]) >= 4); i++ {
				code = append(code, dedent(lines[i], 4))
			}
			for len(code) > 0 && blank(code[len(code)-1]) {
				code = code[:len(code)-1]
			}
			out = append(out, pre(strings.Join(code, "\n")+"\n", ""))
		case headingRE.MatchString(line):
			text, err := mdInline(strings.TrimSpace(headingRE.FindStringSubmatch(line)[2]), depth, false)
			if err != nil {
				return nil, err
			}
			out = append(out, "<b>"+text+"</b>")
			i++
		case isRule(line):
			out = append(out, "---")
			i++
		case quoteRE.MatchString(line):
			var inner []string
			for ; i < len(lines) && quoteRE.MatchString(lines[i]); i++ {
				inner = append(inner, quoteRE.ReplaceAllString(lines[i], ""))
			}
			blocks, err := mdBlocks(inner, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, prefixed(strings.Join(blocks, "\n\n"), "&gt; ", "&gt; "))
		case listRE.MatchString(line):
			html, next, err := mdList(lines, i, depth)
			if err != nil {
				return nil, err
			}
			out = append(out, html)
			i = next
		default:
			goto paragraph
		}
		continue
	paragraph:
		html, next, err := mdParagraph(lines, i, depth)
		if err != nil {
			return nil, err
		}
		out = append(out, html)
		i = next
	}
	return out, nil
}

func mdParagraph(lines []string, i, depth int) (string, int, error) {
	para := []string{strings.TrimSpace(lines[i])}
	heading := false
	for i++; i < len(lines) && !blank(lines[i]); i++ {
		if setextRE.MatchString(lines[i]) {
			heading = true
			i++
			break
		}
		if startsBlock(lines[i]) {
			break
		}
		para = append(para, strings.TrimSpace(lines[i]))
	}
	for k := range para {
		// A trailing backslash is a hard break; the line break shows it.
		if k < len(para)-1 && strings.HasSuffix(para[k], `\`) && !strings.HasSuffix(para[k], `\\`) {
			para[k] = para[k][:len(para[k])-1]
		}
	}
	text, err := mdInline(strings.Join(para, "\n"), depth, false)
	if err != nil {
		return "", i, err
	}
	if heading {
		text = "<b>" + text + "</b>"
	}
	return text, i, nil
}

// mdList renders one list starting at lines[i] and returns where it ended.
func mdList(lines []string, i, depth int) (string, int, error) {
	first := listRE.FindStringSubmatch(lines[i])
	kind := first[2][len(first[2])-1:] // the bullet, or the ordered delimiter
	ordered := kind == "." || kind == ")"
	start, _ := strconv.Atoi(strings.TrimRight(first[2], ".)"))
	var items []string
	for i < len(lines) {
		m := listRE.FindStringSubmatch(lines[i])
		if m == nil || m[2][len(m[2])-1:] != kind {
			break
		}
		width := len(m[1]) + len(m[2]) + len(m[3])
		if len(m[3]) > 4 || m[3] == "" {
			width = len(m[1]) + len(m[2]) + 1
		}
		item := []string{strings.TrimLeft(lines[i][len(m[0]):], " \t")}
		if len(m[3]) > 4 {
			item[0] = lines[i][width:]
		}
		for i++; i < len(lines); i++ {
			l := lines[i]
			switch {
			case blank(l):
				item = append(item, "")
				continue
			case indentOf(l) >= width:
				item = append(item, dedent(l, width))
				continue
			case !blank(item[len(item)-1]) && !startsBlock(l) && !listRE.MatchString(l):
				item = append(item, l) // a lazy paragraph continuation
				continue
			}
			break
		}
		blocks, err := mdBlocks(item, depth+1)
		if err != nil {
			return "", i, err
		}
		marker := "• "
		if ordered {
			marker = strconv.Itoa(start+len(items)) + ". "
		}
		items = append(items, prefixed(strings.Join(blocks, "\n\n"), marker, "  "))
	}
	return strings.Join(items, "\n"), i, nil
}

// prefixed puts first before html's first line and rest before each later
// line outside a <pre>, as markdown.py's _prefixed does, so code keeps its
// exact lines.
func prefixed(html, first, rest string) string {
	lines := strings.Split(html, "\n")
	out := []string{first + lines[0]}
	inside := false
	for k := 1; k < len(lines); k++ {
		prev, line := lines[k-1], lines[k]
		opened, closed := strings.LastIndex(prev, "<pre>"), strings.LastIndex(prev, "</pre>")
		if opened != closed {
			inside = opened > closed
		}
		if inside || strings.HasPrefix(line, "<pre>") {
			out = append(out, line)
		} else {
			out = append(out, rest+line)
		}
	}
	return strings.Join(out, "\n")
}

// pre is one code block: content escaped, a language class when the info
// string's first word is a plain language name.
func pre(content, info string) string {
	class := ""
	if f := strings.Fields(info); len(f) > 0 && languageRE.MatchString(f[0]) {
		class = ` class="language-` + f[0] + `"`
	}
	return "<pre><code" + class + ">" + escapeText(content) + "</code></pre>"
}

var (
	textEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	attrEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#x27;")
)

func escapeText(s string) string { return textEscaper.Replace(s) }

// EscapeHTML escapes plain text for Telegram's HTML parse mode.
func EscapeHTML(s string) string { return escapeText(s) }

func isPunct(b byte) bool {
	return b < 0x80 && unicode.IsPunct(rune(b)) || b < 0x80 && unicode.IsSymbol(rune(b))
}

// codeSpanEnd returns the end of the code span opening at s[i] (a backtick
// run), or -1 when the run has no closing run of the same length.
func codeSpanEnd(s string, i int) (n, end int) {
	for n = 0; i+n < len(s) && s[i+n] == '`'; n++ {
	}
	for j := i + n; j < len(s); {
		if s[j] != '`' {
			j++
			continue
		}
		k := j
		for k < len(s) && s[k] == '`' {
			k++
		}
		if k-j == n {
			return n, k
		}
		j = k
	}
	return n, -1
}

// closer finds the closing delimiter run for an emphasis of length k with
// char c, searching s from i; it skips code spans and escapes.
func closer(s string, i, k int, c byte) int {
	for j := i; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
			continue
		case '`':
			if _, end := codeSpanEnd(s, j); end > 0 {
				j = end - 1
			}
			continue
		}
		if s[j] != c {
			continue
		}
		e := j
		for e < len(s) && s[e] == c {
			e++
		}
		run := e - j
		ok := (k == 1 && run == 1) || (k == 2 && run >= 2)
		if ok && j > i && !unicode.IsSpace(lastRune(s[:j])) && (c != '_' || e == len(s) || !isWord(s[e])) {
			return e - k
		}
		j = e - 1
	}
	return -1
}

// firstRune and lastRune decode a whole rune: a lone byte of a multibyte
// one may read as a space (0x85, 0xA0).
func firstRune(s string) rune { r, _ := utf8.DecodeRuneInString(s); return r }
func lastRune(s string) rune  { r, _ := utf8.DecodeLastRuneInString(s); return r }

func isWord(b byte) bool { return b >= 0x80 || unicode.IsLetter(rune(b)) || unicode.IsDigit(rune(b)) }

// mdInline renders inline Markdown; plain drops every tag (image alt text)
// and inLink is set inside a link's text, where links stay text.
func mdInline(s string, depth int, plain bool) (string, error) {
	return inline(s, depth, plain, false)
}

func inline(s string, depth int, plain, inLink bool) (string, error) {
	if depth > maxNesting {
		return "", &MarkdownError{"markdown_nesting_too_deep"}
	}
	var b strings.Builder
	wrap := func(tag, inner string) {
		if plain {
			b.WriteString(inner)
		} else {
			b.WriteString("<" + tag + ">" + inner + "</" + tag + ">")
		}
	}
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s) && s[i+1] == '\n':
			b.WriteString("\n")
			i += 2
			continue
		case c == '\\' && i+1 < len(s) && isPunct(s[i+1]):
			b.WriteString(escapeText(s[i+1 : i+2]))
			i += 2
			continue
		case c == '`':
			n, end := codeSpanEnd(s, i)
			if end < 0 {
				b.WriteString(s[i : i+n])
				i += n
				continue
			}
			code := strings.ReplaceAll(s[i+n:end-n], "\n", " ")
			if len(code) > 1 && code[0] == ' ' && code[len(code)-1] == ' ' && strings.Trim(code, " ") != "" {
				code = code[1 : len(code)-1]
			}
			wrap("code", escapeText(code))
			i = end
			continue
		case c == '<':
			if m := autolinkRE.FindStringSubmatch(s[i:]); m != nil && !inLink {
				if plain {
					b.WriteString(escapeText(m[1]))
				} else {
					b.WriteString(`<a href="` + attrEscaper.Replace(m[1]) + `">` + escapeText(m[1]) + "</a>")
				}
				i += len(m[0])
				continue
			}
		case c == '[' || (c == '!' && i+1 < len(s) && s[i+1] == '['):
			image := c == '!'
			open := i
			if image {
				open++
			}
			if text, dest, end, ok := parseLink(s, open); ok {
				if dest == "" && !image {
					return "", &MarkdownError{"markdown_link_invalid"}
				}
				switch {
				case image:
					alt, err := inline(text, depth+1, true, true)
					if err != nil {
						return "", err
					}
					b.WriteString(alt + " (" + escapeText(dest) + ")")
				case inLink || plain:
					inner, err := inline(text, depth+1, plain, true)
					if err != nil {
						return "", err
					}
					b.WriteString(inner)
				default:
					inner, err := inline(text, depth+1, false, true)
					if err != nil {
						return "", err
					}
					b.WriteString(`<a href="` + attrEscaper.Replace(dest) + `">` + inner + "</a>")
				}
				i = end
				continue
			}
		case c == '*' || c == '_' || c == '~':
			run := 0
			for i+run < len(s) && s[i+run] == c {
				run++
			}
			k, tag := 1, "i"
			if c == '~' {
				k, tag = 2, "s"
			} else if run >= 2 {
				k, tag = 2, "b"
			}
			opens := run >= k && i+k < len(s) && !unicode.IsSpace(firstRune(s[i+k:])) &&
				(c != '_' || i == 0 || !isWord(s[i-1]))
			if opens && (c != '~' || run == 2) {
				if end := closer(s, i+k, k, c); end > 0 {
					inner, err := inline(s[i+k:end], depth+1, plain, inLink)
					if err != nil {
						return "", err
					}
					wrap(tag, inner)
					i = end + k
					continue
				}
			}
			b.WriteString(s[i : i+run])
			i += run
			continue
		}
		_, size := utf8.DecodeRuneInString(s[i:])
		b.WriteString(escapeText(s[i : i+size]))
		i += size
	}
	return b.String(), nil
}

// parseLink reads [text](destination "title") at s[i]; ok is false when it
// is not a complete inline link.
func parseLink(s string, i int) (text, dest string, end int, ok bool) {
	depth, j := 0, i
	for ; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
			continue
		case '`':
			if _, e := codeSpanEnd(s, j); e > 0 {
				j = e - 1
			}
			continue
		case '[':
			depth++
		case ']':
			depth--
		}
		if depth == 0 {
			break
		}
	}
	if j >= len(s) || j+1 >= len(s) || s[j+1] != '(' {
		return "", "", 0, false
	}
	text = s[i+1 : j]
	k := j + 2
	for k < len(s) && (s[k] == ' ' || s[k] == '\n') {
		k++
	}
	var raw strings.Builder
	if k < len(s) && s[k] == '<' {
		e := strings.IndexAny(s[k+1:], ">\n")
		if e < 0 || s[k+1+e] != '>' {
			return "", "", 0, false
		}
		raw.WriteString(s[k+1 : k+1+e])
		k += e + 2
	} else {
		parens := 0
		for ; k < len(s) && s[k] > ' '; k++ {
			if s[k] == '\\' && k+1 < len(s) && isPunct(s[k+1]) {
				k++
			} else if s[k] == '(' {
				parens++
			} else if s[k] == ')' {
				if parens == 0 {
					break
				}
				parens--
			}
			raw.WriteByte(s[k])
		}
	}
	for k < len(s) && (s[k] == ' ' || s[k] == '\n') {
		k++
	}
	if k < len(s) && (s[k] == '"' || s[k] == '\'') {
		e := strings.IndexByte(s[k+1:], s[k])
		if e < 0 {
			return "", "", 0, false
		}
		k += e + 2
		for k < len(s) && (s[k] == ' ' || s[k] == '\n') {
			k++
		}
	}
	if k >= len(s) || s[k] != ')' {
		return "", "", 0, false
	}
	return text, raw.String(), k + 1, true
}
