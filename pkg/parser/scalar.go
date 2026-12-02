package parser

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// yamlText is the text of a YAML scalar before it is given a type.
type yamlText struct {
	value string
	raw   string // the source text; see ScalarNode.Raw
	plain bool   // neither quoted nor a block scalar
	loc   SourceLocation
}

// typed returns the text's value according to tag, or according to the core
// schema if there is no tag.
func (t yamlText) typed(tag string) (any, error) {
	if tag == "" {
		if t.plain {
			return resolvePlain(t.value), nil
		}
		return t.value, nil
	}
	value := resolvePlain(t.value)
	ok := true
	switch tag {
	case "!", yamlTagPrefix + "str", yamlTagPrefix + "timestamp", yamlTagPrefix + "merge":
		return t.value, nil
	case yamlTagPrefix + "null":
		ok = value == nil
	case yamlTagPrefix + "bool":
		_, ok = value.(bool)
	case yamlTagPrefix + "int":
		switch v := value.(type) {
		case int64, uint64:
		case json.Number:
			ok = !strings.ContainsAny(v.String(), ".eE")
		default:
			ok = false
		}
	case yamlTagPrefix + "float":
		switch v := value.(type) {
		case float64, json.Number:
		case int64:
			value = float64(v)
		case uint64:
			value = float64(v)
		default:
			ok = false
		}
	default:
		return nil, unsupportedTagError(tag, t.loc, "a scalar")
	}
	if !ok {
		return nil, errorAt(t.loc, "%q is not a valid value for the tag %s", abbreviate(t.value), shortTag(tag))
	}
	return value, nil
}

// shortTag returns tag the way it is usually written.
func shortTag(tag string) string {
	if rest, ok := strings.CutPrefix(tag, yamlTagPrefix); ok {
		return "!!" + rest
	}
	return tag
}

func unsupportedTagError(tag string, loc SourceLocation, noun string) error {
	return errorAt(loc, "the YAML tag %s is not supported on %s", abbreviate(shortTag(tag)), noun)
}

// abbreviate shortens text that is quoted in an error message.
func abbreviate(text string) string {
	const limit = 60
	if len(text) <= limit {
		return text
	}
	end := limit
	for !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + "..."
}

// ---------- types ----------

// resolvePlain returns the value of a plain scalar in the YAML 1.2 core schema.
// The non-finite numbers .inf and .nan are left as strings: JSON cannot
// represent them, so a later json.Marshal would fail far from the source.
func resolvePlain(text string) any {
	switch text {
	case "", "~", "null", "Null", "NULL":
		return nil
	case "true", "True", "TRUE":
		return true
	case "false", "False", "FALSE":
		return false
	}
	if digits, ok := strings.CutPrefix(text, "0o"); ok {
		return resolveUint(text, digits, 8)
	}
	if digits, ok := strings.CutPrefix(text, "0x"); ok {
		return resolveUint(text, digits, 16)
	}
	if literal, ok := jsonNumberLiteral(text); ok {
		return numberValue(literal)
	}
	return text
}

// resolveUint returns the value of digits in the given base, or text if that
// is not a number of at most 64 bits.
func resolveUint(text, digits string, base int) any {
	n, err := strconv.ParseUint(digits, base, 64)
	switch {
	case err != nil:
		return text
	case n <= math.MaxInt64:
		return int64(n)
	}
	return n
}

// numberValue returns the value of a valid JSON number literal, using the
// types documented on ScalarNode.Value.
func numberValue(literal string) any {
	if !strings.ContainsAny(literal, ".eE") {
		if n, err := strconv.ParseInt(literal, 10, 64); err == nil {
			return n
		}
		if n, err := strconv.ParseUint(literal, 10, 64); err == nil {
			return n
		}
		return json.Number(literal)
	}
	// The error is only ever a range error, for which the result is infinite.
	if f, err := strconv.ParseFloat(literal, 64); err == nil {
		return f
	}
	return json.Number(literal)
}

// jsonNumberLiteral converts a decimal number of the YAML core schema, which
// also allows forms such as "+1", "007", ".5" and "1.", to the equivalent JSON
// literal with the same digits.
func jsonNumberLiteral(text string) (string, bool) {
	if text == "" || !strings.ContainsRune("+-.0123456789", rune(text[0])) {
		return "", false
	}
	if isValidJSONNumber(text) {
		return text, true
	}
	sign, rest := "", text
	if rest != "" && (rest[0] == '+' || rest[0] == '-') {
		if rest[0] == '-' {
			sign = "-"
		}
		rest = rest[1:]
	}
	integer := rest[:digitsEnd(rest, 0)]
	rest = rest[len(integer):]
	fraction := ""
	if strings.HasPrefix(rest, ".") {
		fraction = rest[:digitsEnd(rest, 1)]
		rest = rest[len(fraction):]
		if fraction == "." {
			if fraction = ""; strings.HasPrefix(rest, ".") {
				return "", false
			}
		}
	}
	if integer == "" && fraction == "" {
		return "", false
	}
	if integer = strings.TrimLeft(integer, "0"); integer == "" {
		integer = "0"
	}
	literal := sign + integer + fraction + rest
	return literal, isValidJSONNumber(literal)
}

// digitsEnd returns the index of the first byte of s at or after start that is
// not a digit.
func digitsEnd(s string, start int) int {
	for start < len(s) && s[start] >= '0' && s[start] <= '9' {
		start++
	}
	return start
}

// isValidJSONNumber reports whether s is a number matching the RFC 8259 grammar:
// an optional leading minus, an integer part (0 or a non-zero digit followed by
// digits), an optional fraction, and an optional exponent. It rejects Go- but
// not JSON-valid forms such as +1, 01, .5, 1., and 1.2.3.
func isValidJSONNumber(s string) bool {
	s = strings.TrimPrefix(s, "-")
	end := digitsEnd(s, 0)
	if end == 0 || end > 1 && s[0] == '0' {
		return false
	}
	if end < len(s) && s[end] == '.' {
		start := end + 1
		if end = digitsEnd(s, start); end == start {
			return false
		}
	}
	if end < len(s) && (s[end] == 'e' || s[end] == 'E') {
		start := end + 1
		if start < len(s) && (s[start] == '+' || s[start] == '-') {
			start++
		}
		if end = digitsEnd(s, start); end == start {
			return false
		}
	}
	return end == len(s)
}

// ---------- anchors, aliases and tags ----------

// scanAnchorName scans the name behind the "&" or "*" at the cursor.
func (p *yamlParser) scanAnchorName() (string, error) {
	indicator := p.cur()
	p.advance()
	start := p.pos
	for !p.separatorAt(0) && !isFlowIndicator(p.cur()) && !p.atIndicator(':') {
		p.advance()
	}
	if p.pos == start {
		return "", p.errorf("expected a name after %q", indicator)
	}
	return p.src[start:p.pos], nil
}

// parseAlias returns a copy of the node named by the alias at the cursor. The
// copy is located at the alias, so that a diagnostic points at its use rather
// than at the definition; the nodes inside it keep their own locations.
func (p *yamlParser) parseAlias() (Node, error) {
	loc := p.loc()
	name, err := p.scanAnchorName()
	if err != nil {
		return nil, err
	}
	anchor, ok := p.anchors[name]
	if !ok {
		return nil, errorAt(loc, "unknown YAML alias *%s (no matching &%s anchor)", abbreviate(name), abbreviate(name))
	}
	if anchor.node == nil {
		return nil, errorAt(loc, "YAML alias *%s refers to the node that contains it", abbreviate(name))
	}
	p.aliasCount++
	if p.aliasCount > maxAliasExpansions {
		return nil, errorAt(loc, "YAML alias expansion limit exceeded: more than %d aliases resolved in one document", maxAliasExpansions)
	}
	node, err := p.cloneNode(anchor.node, loc)
	if err != nil {
		return nil, err
	}
	switch n := node.(type) {
	case *MapNode:
		n.SourceLocation = loc
	case *SequenceNode:
		n.SourceLocation = loc
	case *ScalarNode:
		n.SourceLocation = loc
	}
	return node, nil
}

// cloneNode returns a deep copy of n, so that an alias never shares mutable
// state with its anchor. It charges every node before copying it, and counts
// the copied levels as nesting below the alias at loc.
func (p *yamlParser) cloneNode(n Node, loc SourceLocation) (Node, error) {
	switch t := n.(type) {
	case *ScalarNode:
		return p.cloneScalar(t, loc)
	case *SequenceNode:
		if err := p.enterClone(int64(len(t.Items))*sequenceItemBytes, loc); err != nil {
			return nil, err
		}
		defer p.leave()
		c := &SequenceNode{SourceLocation: t.SourceLocation, Items: make([]Node, 0, len(t.Items))}
		for _, item := range t.Items {
			clone, err := p.cloneNode(item, loc)
			if err != nil {
				return nil, err
			}
			c.Items = append(c.Items, clone)
		}
		return c, nil
	case *MapNode:
		if err := p.enterClone(int64(len(t.Entries))*mapEntryBytes, loc); err != nil {
			return nil, err
		}
		defer p.leave()
		c := &MapNode{SourceLocation: t.SourceLocation, Entries: make([]MapEntry, 0, len(t.Entries))}
		for _, e := range t.Entries {
			key, err := p.cloneScalar(e.Key, loc)
			if err != nil {
				return nil, err
			}
			value, err := p.cloneNode(e.Value, loc)
			if err != nil {
				return nil, err
			}
			c.Entries = append(c.Entries, MapEntry{Key: key, Value: value})
		}
		return c, nil
	}
	return n, nil
}

func (p *yamlParser) cloneScalar(s *ScalarNode, loc SourceLocation) (*ScalarNode, error) {
	if err := p.accountClone(scalarNodeCost(s.Raw), loc); err != nil {
		return nil, err
	}
	c := *s
	return &c, nil
}

func (p *yamlParser) enterClone(childBytes int64, loc SourceLocation) error {
	if p.depth >= maxNestingDepth {
		return errorAt(loc, "%w (%d)", ErrMaxNestingDepth, maxNestingDepth)
	}
	if err := p.accountClone(nodeOverheadBytes+childBytes, loc); err != nil {
		return err
	}
	p.depth++
	return nil
}

func (p *yamlParser) accountClone(cost int64, loc SourceLocation) error {
	if p.aliasBytes += cost; p.aliasBytes > maxAliasExpansionBytes {
		return errorAt(loc, "YAML alias expansion limit exceeded: cumulative alias expansion exceeds %d bytes", maxAliasExpansionBytes)
	}
	return p.account(cost)
}

// scanTag scans the tag at the cursor and returns it with its handle resolved.
func (p *yamlParser) scanTag(flow bool) (string, error) {
	loc := p.loc()
	start := p.pos
	for !p.separatorAt(0) && (!flow || !isFlowIndicator(p.cur())) {
		p.advance()
	}
	text := p.src[start:p.pos]
	if text == "!" {
		return text, nil
	}
	if strings.HasPrefix(text, "!<") {
		if !strings.HasSuffix(text, ">") {
			return "", errorAt(loc, "invalid tag %q", abbreviate(text))
		}
		return text[2 : len(text)-1], nil
	}
	handleEnd := strings.IndexByte(text[1:], '!') + 2 // 1 if there is no second "!"
	handle, suffix := text[:handleEnd], text[handleEnd:]
	prefix, ok := p.tagHandles[handle]
	switch {
	case ok:
	case handle == "!":
		prefix = "!"
	case handle == "!!":
		prefix = yamlTagPrefix
	default:
		return "", errorAt(loc, "undefined tag handle %q", abbreviate(handle))
	}
	return prefix + suffix, nil
}

// ---------- plain scalars ----------

// scanPlain scans the part of a plain scalar that is on the current line.
func (p *yamlParser) scanPlain(flow bool) (yamlText, error) {
	if !p.atPlainStart(flow) {
		return yamlText{}, p.plainStartError()
	}
	loc := p.loc()
	text := p.scanPlainLine(flow)
	return yamlText{value: text, raw: text, plain: true, loc: loc}, nil
}

// atPlainStart reports whether a plain scalar can start at the cursor.
func (p *yamlParser) atPlainStart(flow bool) bool {
	switch c := p.cur(); c {
	case '-', '?', ':':
		return !p.separatorAt(1) && (!flow || !isFlowIndicator(p.at(1)))
	case ',', '[', ']', '{', '}', '#', '&', '*', '!', '|', '>', '\'', '"', '%', '@', '`':
		return false
	}
	return true
}

func (p *yamlParser) plainStartError() error {
	switch c := p.cur(); c {
	case '%', '@', '`':
		return p.errorf("a value cannot start with the reserved character %q; quote it", c)
	case '#':
		return p.errorf("a comment must be separated from the preceding text by whitespace")
	default:
		return p.errorf("unexpected %q; quote the value if it is meant as text", c)
	}
}

// scanPlainLine scans plain scalar text up to the end of the line, a comment, a
// ": " or, in flow context, a flow indicator. The cursor ends up there, but
// trailing whitespace is not part of the text.
func (p *yamlParser) scanPlainLine(flow bool) string {
	start, end := p.pos, p.pos
	for !p.eof() {
		c := p.cur()
		if isBreak(c) || c == '#' && p.atComment() {
			break
		}
		if c == ':' && (p.separatorAt(1) || flow && isFlowIndicator(p.at(1))) || flow && isFlowIndicator(c) {
			break
		}
		p.advance()
		if !isBlank(c) {
			end = p.pos
		}
	}
	return p.src[start:end]
}

// foldPlain extends text, a plain scalar that has been scanned up to the end of
// its first line, with its continuation lines. In block context, those are
// indented by at least indent columns.
func (p *yamlParser) foldPlain(text *yamlText, flow bool, indent int) error {
	var sb strings.Builder
	for !p.eof() && isBreak(p.cur()) {
		breaks := 0
		for !p.eof() && (isBreak(p.cur()) || isBlank(p.cur())) {
			if isBreak(p.cur()) {
				p.skipBreak()
				breaks++
			} else {
				p.advance()
			}
		}
		if p.atDocumentEnd() || p.atComment() || !flow && p.col < indent {
			break
		}
		loc := p.loc()
		if !flow {
			if err := p.checkPlainIndent(indent); err != nil {
				return err
			}
		}
		line := p.scanPlainLine(flow)
		if line == "" {
			// A flow indicator or a ":"; the caller knows what it means.
			break
		}
		if !flow && p.atIndicator(':') {
			return errorAt(loc, "wrong indentation in mapping: %q continues the value of line %d; fix its indentation, or quote that value", abbreviate(line+":"), text.loc.Line)
		}
		if sb.Len() == 0 {
			sb.WriteString(text.value)
		}
		writeFold(&sb, breaks)
		sb.WriteString(line)
	}
	if sb.Len() > 0 {
		text.value = sb.String()
		text.raw = text.value
	}
	return nil
}

// checkPlainIndent checks that the indentation required of the continuation
// line at the cursor consists of spaces. Further whitespace may contain tabs.
func (p *yamlParser) checkPlainIndent(indent int) error {
	if _, tab := p.precedingBlanks(); !tab {
		return nil
	}
	for _, c := range []byte(p.src[p.pos-p.col : p.pos-p.col+indent]) {
		if c == '\t' {
			return tabError(p.loc())
		}
	}
	return nil
}

// writeFold writes what breaks consecutive line breaks mean inside a plain or
// quoted scalar: a single one is a space, and otherwise all but the first are
// kept.
func writeFold(sb *strings.Builder, breaks int) {
	if breaks == 1 {
		sb.WriteByte(' ')
		return
	}
	for ; breaks > 1; breaks-- {
		sb.WriteByte('\n')
	}
}

// ---------- quoted scalars ----------

// scanQuoted scans the single- or double-quoted scalar at the cursor.
func (p *yamlParser) scanQuoted() (yamlText, error) {
	quote := p.cur()
	text := yamlText{loc: p.loc()}
	start := p.pos
	p.advance()
	// Ordinary text is copied in runs; a scalar that is a single run shares the
	// document's memory. blanks is where the whitespace that a line break
	// would remove starts.
	var sb strings.Builder
	run, blanks := p.pos, p.pos
	flush := func(end int) {
		if end > run {
			sb.WriteString(p.src[run:end])
		}
	}
	for {
		if p.atDocumentEnd() {
			style := "double"
			if quote == '\'' {
				style = "single"
			}
			return yamlText{}, errorAt(text.loc, "unterminated %s-quoted string (missing closing %c)", style, quote)
		}
		c := p.cur()
		switch {
		case c == quote && quote == '\'' && p.at(1) == '\'':
			flush(p.pos + 1)
			p.advanceTo(p.pos + 2)
			run, blanks = p.pos, p.pos
		case c == quote:
			if sb.Len() == 0 {
				text.value = p.src[run:p.pos]
			} else {
				flush(p.pos)
				text.value = sb.String()
			}
			p.advance()
			text.raw = p.src[start:p.pos]
			return text, nil
		case c == '\\' && quote == '"':
			flush(p.pos)
			if err := p.appendYAMLEscape(&sb); err != nil {
				return yamlText{}, err
			}
			run, blanks = p.pos, p.pos
		case isBreak(c):
			flush(blanks)
			writeFold(&sb, p.skipQuotedBreaks())
			run, blanks = p.pos, p.pos
		default:
			p.advance()
			if !isBlank(c) {
				blanks = p.pos
			}
		}
	}
}

// skipQuotedBreaks skips line breaks and the whitespace around them, and
// returns how many breaks there were. It stops in front of a document marker.
func (p *yamlParser) skipQuotedBreaks() int {
	breaks := 0
	for !p.atDocumentEnd() {
		switch c := p.cur(); {
		case isBreak(c):
			p.skipBreak()
			breaks++
		case isBlank(c):
			p.advance()
		default:
			return breaks
		}
	}
	return breaks
}

// yamlEscapes maps the single-character escapes of a double-quoted scalar.
var yamlEscapes = map[byte]string{
	'0': "\x00", 'a': "\a", 'b': "\b", 't': "\t", '\t': "\t", 'n': "\n",
	'v': "\v", 'f': "\f", 'r': "\r", 'e': "\x1b", ' ': " ", '"': `"`,
	'/': "/", '\\': `\`,
	'N': "\u0085", // next line
	'_': " ",      // no-break space
	'L': " ",      // line separator
	'P': " ",      // paragraph separator
}

// appendYAMLEscape decodes the escape sequence at the cursor, which is on its
// backslash, and moves past it.
func (p *yamlParser) appendYAMLEscape(sb *strings.Builder) error {
	c := p.at(1)
	if text, ok := yamlEscapes[c]; ok {
		sb.WriteString(text)
		p.advanceTo(p.pos + 2)
		return nil
	}
	if p.pos+1 >= len(p.src) {
		return p.errorf("invalid escape at the end of the document")
	}
	digits := p.src[p.pos+2:]
	size := 0
	switch c {
	case 'x':
		size = 2
	case 'U':
		size = 8
	}
	switch {
	case isBreak(c):
		// An escaped line break joins the lines. Blank lines behind it still count.
		p.advance()
		for breaks := p.skipQuotedBreaks(); breaks > 1; breaks-- {
			sb.WriteByte('\n')
		}
		return nil
	case c == 'u':
		if r, n, ok := decodeUnicodeEscape(digits); ok {
			sb.WriteRune(r)
			p.advanceTo(p.pos + 2 + n)
			return nil
		}
	case size > 0:
		if code, ok := parseHex(digits, size); ok && code <= utf8.MaxRune && utf8.ValidRune(rune(code)) {
			sb.WriteRune(rune(code))
			p.advanceTo(p.pos + 2 + size)
			return nil
		}
	default:
		r, _ := utf8.DecodeRuneInString(p.src[p.pos+1:])
		return p.errorf("invalid escape sequence \\%c in a double-quoted string; use single quotes, or \\\\ for a backslash", r)
	}
	return p.errorf("invalid \\%c escape in a double-quoted string", c)
}

// ---------- block scalars ----------

// blockScalarHeader is the first line of a literal (|) or folded (>) scalar.
type blockScalarHeader struct {
	folded bool
	chomp  byte // '-' strips the final line breaks, '+' keeps them, 0 keeps one
	indent int  // the explicit indentation indicator, 0 if there is none
}

func (p *yamlParser) scanBlockScalarHeader() (blockScalarHeader, error) {
	h := blockScalarHeader{folded: p.cur() == '>'}
	p.advance()
	for {
		switch c := p.cur(); {
		case (c == '+' || c == '-') && h.chomp == 0:
			h.chomp = c
		case c >= '1' && c <= '9' && h.indent == 0:
			h.indent = int(c - '0')
		default:
			p.skipBlanks()
			if !p.atLineEnd() {
				return h, p.errorf("invalid block scalar header: only +, - and a digit from 1 to 9 may follow the | or >")
			}
			p.skipToBreak()
			if !p.eof() {
				p.skipBreak()
			}
			return h, nil
		}
		p.advance()
	}
}

// blockScalarText builds the content of a block scalar from its lines.
type blockScalarText struct {
	blockScalarHeader
	sb           strings.Builder
	breaks       int // line breaks not yet written
	hasContent   bool
	moreIndented bool // the last line starts with whitespace, so it is not folded
}

// addLine adds a line that is not empty.
func (t *blockScalarText) addLine(line string) {
	moreBefore := t.moreIndented
	t.moreIndented = isBlank(line[0])
	if t.folded && t.hasContent && !t.moreIndented && !moreBefore {
		writeFold(&t.sb, t.breaks)
	} else {
		t.sb.WriteString(strings.Repeat("\n", t.breaks))
	}
	t.sb.WriteString(line)
	t.hasContent = true
	t.breaks = 0
}

// finish handles the final line breaks and returns the content.
func (t *blockScalarText) finish() string {
	switch {
	case t.chomp == '+':
		t.sb.WriteString(strings.Repeat("\n", t.breaks))
	case t.chomp == 0 && t.hasContent && t.breaks > 0:
		t.sb.WriteByte('\n')
	}
	return t.sb.String()
}

// scanBlockScalar scans the literal or folded scalar at the cursor. Its content
// must be indented more than parent. The cursor ends up behind the indentation
// of the first line that is not part of it.
func (p *yamlParser) scanBlockScalar(parent int) (yamlText, error) {
	loc := p.loc()
	header, err := p.scanBlockScalarHeader()
	if err != nil {
		return yamlText{}, err
	}
	text := blockScalarText{blockScalarHeader: header}
	// Without an indentation indicator, the first content line determines the
	// indentation of the content.
	indent := -1
	if header.indent > 0 {
		indent = max(parent, 0) + header.indent
	}
	blankIndent := 0 // the largest indentation of the leading blank lines
	for {
		for p.cur() == ' ' && (indent < 0 || p.col < indent) {
			p.advance()
		}
		outside := p.col <= parent || p.col < indent
		if isBreak(p.cur()) || outside && p.blankToBreak() {
			p.skipToBreak()
			if p.eof() {
				break
			}
			blankIndent = max(blankIndent, p.col)
			p.skipBreak()
			text.breaks++
			continue
		}
		if outside && p.cur() == '\t' {
			return yamlText{}, tabError(p.loc())
		}
		if outside || p.atDocumentEnd() {
			break
		}
		if indent < 0 {
			if indent = p.col; blankIndent > indent {
				return yamlText{}, p.errorf("a blank line above is indented further than this first line of the block scalar; remove its trailing spaces or add an indentation indicator")
			}
		}
		start := p.pos
		p.skipToBreak()
		text.addLine(p.src[start:p.pos])
		if !p.eof() {
			p.skipBreak()
			text.breaks = 1
		}
	}
	value := text.finish()
	return yamlText{value: value, raw: value, loc: loc}, nil
}

// blankToBreak reports whether only whitespace is left on the current line.
func (p *yamlParser) blankToBreak() bool {
	for i := p.pos; i < len(p.src); i++ {
		if !isBlank(p.src[i]) {
			return isBreak(p.src[i])
		}
	}
	return true
}
