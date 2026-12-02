package generator

import (
	"regexp"
	"slices"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// bodyDescription returns a description rendered as Markdown body text: line
// breaks and markdown syntax are preserved so multi-paragraph or markdown-rich
// provider/resource descriptions (headings, links, code fences) render as
// intended on the Registry. A code fence, an HTML comment or an HTML element
// that the description leaves open is closed, so it cannot swallow the rest of
// the page. Tags that do not format text are shown as text: they are
// placeholders such as <name>, or something that a page must not have.
func bodyDescription(s string) string {
	lines := strings.Split(strings.ReplaceAll(strings.TrimSpace(s), "\r\n", "\n"), "\n")
	fence, comment := "", false
	var open []string // elements
	for i, line := range lines {
		lines[i] = singleLine(line)
		text := strings.TrimLeft(line, " ")
		marker := text[:len(text)-len(strings.TrimLeft(text, "`"))]
		if marker == "" {
			marker = text[:len(text)-len(strings.TrimLeft(text, "~"))]
		}
		switch {
		case !comment && len(marker) >= 3 && len(line)-len(text) <= 3 && fence == "":
			fence = marker
		case fence != "":
			if len(line)-len(text) <= 3 && strings.HasPrefix(marker, fence) && strings.TrimSpace(text) == marker {
				fence = ""
			}
		default:
			lines[i], open, comment = escapeTags(lines[i], open, comment)
		}
	}
	s = strings.Join(lines, "\n")
	if fence != "" {
		s += "\n" + fence
	}
	if comment {
		s += "\n-->"
	}
	for _, name := range slices.Backward(open) {
		s += "\n\n</" + name + ">"
	}
	return s
}

// pageBody returns the description of a page and the link to more information.
func pageBody(description string, docs ir.DocsIR) string {
	body := bodyDescription(description)
	if docs.SeeAlso == nil {
		return body
	}
	text := docs.SeeAlso.Description
	if text == "" {
		text = docs.SeeAlso.URL
	}
	link := strings.NewReplacer("<", "%3C", ">", "%3E", "\\", "%5C").Replace(docs.SeeAlso.URL)
	return strings.TrimLeft(body+"\n\nSee also: ["+escapeDescription(text)+"](<"+link+">)", "\n")
}

// docsSubcategory returns the subcategory of a page as a YAML string.
func docsSubcategory(docs ir.DocsIR) string {
	subcategory, err := yamlString(singleLine(docs.Subcategory))
	if err != nil {
		return `""`
	}
	return subcategory
}

var (
	// htmlPartRe matches what can start or end a tag or a comment, and code
	// spans, in which they have no meaning. The name of a tag is its first or
	// second submatch; "<https://example.com>" is a link and not a tag.
	htmlPartRe = regexp.MustCompile("(?:<!--|-->|```[^`]+```|``[^`]+``|`[^`]+`)|<([A-Za-z][A-Za-z0-9-]*)(?:\\s[^<>]*|/)?(?:>|$)|</([A-Za-z][A-Za-z0-9-]*)")

	// formattingTags are the elements that descriptions can have. The ones that
	// are true end with a tag: until then, they contain the rest of the page.
	formattingTags = map[string]bool{
		"a": true, "abbr": true, "b": true, "blockquote": true, "br": false, "code": true, "dd": false, "del": true,
		"details": true, "div": true, "dl": true, "dt": false, "em": true, "h1": true, "h2": true, "h3": true,
		"h4": true, "h5": true, "h6": true, "hr": false, "i": true, "img": false, "ins": true, "kbd": true,
		"li": false, "ol": true, "p": false, "pre": true, "q": true, "s": true, "samp": true, "small": true,
		"span": true, "strong": true, "sub": true, "summary": true, "sup": true, "table": true, "tbody": false,
		"td": false, "tfoot": false, "th": false, "thead": false, "tr": false, "u": true, "ul": true, "var": true,
	}
)

// escapeTags escapes the tags in a line that are not for formatting. open are
// the elements that are open before the line and comment is whether it starts in
// a comment; both are also returned for the end of the line.
func escapeTags(line string, open []string, comment bool) (escaped string, stillOpen []string, inComment bool) {
	var b strings.Builder
	end := 0
	for _, m := range htmlPartRe.FindAllStringSubmatchIndex(line, -1) {
		part := line[m[0]:m[1]]
		b.WriteString(line[end:m[0]])
		end = m[1]
		switch {
		case comment:
			comment = part != "-->"
		case part == "<!--":
			comment = true
		case m[2] >= 0:
			name := strings.ToLower(line[m[2]:m[3]])
			closes, formats := formattingTags[name]
			switch {
			case !formats:
				b.WriteByte('\\')
			case closes && !strings.HasSuffix(part, "/>"):
				open = append(open, name)
			}
		case m[4] >= 0:
			name := strings.ToLower(line[m[4]:m[5]])
			if _, formats := formattingTags[name]; !formats {
				b.WriteByte('\\')
			} else if i := lastIndex(open, name); i >= 0 {
				open = open[:i]
			}
		}
		b.WriteString(part)
	}
	b.WriteString(line[end:])
	return b.String(), open, comment
}

func lastIndex(values []string, value string) int {
	for i, v := range slices.Backward(values) {
		if v == value {
			return i
		}
	}
	return -1
}
