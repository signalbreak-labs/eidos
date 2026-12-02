// Package parser provides a dedicated in-house OpenAPI parser for Eidos.
//
// The lexer loads JSON and YAML documents into a small, generic AST (MapNode,
// SequenceNode, ScalarNode) that keeps the file, line and column of every node.
// Columns are 1-based and count characters. The raw AST is the input for the
// higher-level OpenAPI spec conversion code. This file holds the AST and the
// loaders' shared machinery; json.go parses JSON, yaml.go and flow.go parse
// YAML block and flow style, and scalar.go assigns scalar types.
//
// Security note: same-document JSON Pointers are always supported. Relative
// file $ref values are supported only when the entry document was explicitly
// loaded from a local path; inline and remotely fetched entries have no local
// base and reject them. Reference URLs and absolute paths are never fetched or
// read, and local traversal is bounded by document-count, byte, and depth
// limits in ref_file.go.
//
// JSON is parsed strictly (RFC 8259). YAML is parsed as YAML 1.2 with the core
// schema, restricted to what a JSON-compatible OpenAPI document can express:
//
//   - Both parsers read the input once, front to back, so parse time is linear
//     in the input size. Nesting depth, alias expansion and the memory needed
//     for the AST are checked while the AST grows, not after it is built.
//   - Types come from the YAML 1.2 core schema: only null/true/false (in
//     lower, Title or UPPER case) and "~" are keywords, so yes/no/on/off and
//     dates are strings, and a leading zero does not mean octal. A numeric or
//     boolean scalar keeps its source text in ScalarNode.Raw, which is what a
//     string-valued OpenAPI field reads: `version: 1.10` is "1.10". ".inf" and
//     ".nan" stay strings because JSON has no such numbers.
//   - Mapping keys are always strings ("200:" is the key "200"). A mapping or
//     sequence as a key, and an empty key, are errors.
//   - Anchors and aliases are supported; an alias becomes a copy of the node it
//     names. The YAML 1.1 merge key (<<) is supported because hand-written
//     specs rely on it: explicit keys win over merged ones, and earlier merge
//     sources win over later ones.
//   - The core tags (!!str, !!int, !!float, !!bool, !!null, !!map, !!seq) and
//     !!timestamp (read as a string) are supported. Any other tag is an error,
//     because its meaning is unknown.
//   - A file holds exactly one document; content after its end is an error.
//   - A leading UTF-8 byte order mark is skipped. Input must be valid UTF-8.
package parser

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// maxNestingDepth caps how many levels of objects/arrays (JSON) or block/flow
// collections (YAML) the lexer will recurse into, counting the nesting an alias
// brings in. It prevents a malicious deeply-nested spec from exhausting the
// goroutine stack before the parser can return a recoverable error. The value
// is generous for real OpenAPI specs while staying well below Go's default
// stack limit.
const maxNestingDepth = 1000

// ErrMaxNestingDepth is returned when a document's object/array/block nesting
// exceeds maxNestingDepth. Callers can use errors.Is to detect it.
var ErrMaxNestingDepth = errors.New("document exceeds maximum nesting depth")

// Node is the root type of the raw JSON/YAML AST produced by the lexer.
type Node interface {
	// GetSourceLocation returns where this node was found in the source file.
	GetSourceLocation() SourceLocation
}

// MapNode represents a JSON object or YAML mapping. A duplicated key keeps all
// of its entries so that validation can report it.
type MapNode struct {
	Entries []MapEntry
	SourceLocation
}

// MapEntry is a single key/value pair inside a MapNode. The lexer always sets
// Key, and its Value is always a string.
type MapEntry struct {
	Key   *ScalarNode
	Value Node
}

// SequenceNode represents a JSON array or YAML sequence.
type SequenceNode struct {
	Items []Node
	SourceLocation
}

// ScalarNode represents a literal value such as a string, number, boolean, or null.
type ScalarNode struct {
	// Value is the typed scalar value. It is one of:
	//   - nil, bool or string;
	//   - int64 for an integer literal that fits, else uint64 if that fits;
	//   - float64 (always finite) for a literal with a fraction or an exponent;
	//   - json.Number for a number none of those can hold, such as 1e400 or an
	//     integer above the uint64 range. Its text is a valid JSON number.
	//
	// A float64 is the nearest value to the literal; nodeNumber returns the
	// literal itself.
	Value any
	// Raw is the source text the value was read from: JSON tokens and quoted
	// YAML scalars include their quotes, and a YAML plain or block scalar is
	// its folded text. It is empty for a value that was left out.
	Raw string
	SourceLocation
}

// Ensure concrete node types satisfy the Node interface.
var (
	_ Node = (*MapNode)(nil)
	_ Node = (*SequenceNode)(nil)
	_ Node = (*ScalarNode)(nil)
)

// GetSourceLocation returns the source location of the map node.
func (m *MapNode) GetSourceLocation() SourceLocation { return m.SourceLocation }

// GetSourceLocation returns the source location of the sequence node.
func (s *SequenceNode) GetSourceLocation() SourceLocation { return s.SourceLocation }

// GetSourceLocation returns the source location of the scalar node.
func (s *ScalarNode) GetSourceLocation() SourceLocation { return s.SourceLocation }

// LoadFile parses a JSON or YAML document from data and returns a generic AST.
// The file extension is used to choose the parser; files ending in ".json" are
// parsed as JSON, everything else as YAML.
func LoadFile(file string, data []byte, opts ...Option) (Node, error) {
	if strings.HasSuffix(strings.ToLower(file), ".json") {
		return loadJSON(file, data, opts...)
	}
	return loadYAML(file, data, opts...)
}

// LoadFileAsJSON parses data as a JSON document, attributing any errors to
// file. Unlike LoadFile it does not inspect the file extension, so callers that
// already know the format (from a Content-Type header or a first-byte sniff)
// can force the JSON parser regardless of the display name.
func LoadFileAsJSON(file string, data []byte, opts ...Option) (Node, error) {
	return loadJSON(file, data, opts...)
}

// LoadFileAsYAML parses data as a YAML document, attributing any errors to
// file. Unlike LoadFile it does not inspect the file extension.
func LoadFileAsYAML(file string, data []byte, opts ...Option) (Node, error) {
	return loadYAML(file, data, opts...)
}

// cursor walks a document from front to back. Both loaders move it only
// forward, which is what keeps them linear in the input size.
type cursor struct {
	file string
	src  string
	pos  int
	line int // 1-based
	col  int // 0-based, in characters

	depth  int
	budget *Budget
}

// newCursor prepares data for reading: it skips a UTF-8 byte order mark and
// rejects input that is not UTF-8. Generated Go source and Markdown must be
// UTF-8, so passing other bytes through would only fail later and without a
// location.
func newCursor(file string, data []byte, opts []Option) (cursor, error) {
	if len(data) >= 2 && (data[0] == 0xFE && data[1] == 0xFF || data[0] == 0xFF && data[1] == 0xFE) {
		return cursor{}, fmt.Errorf("%s: document is encoded as UTF-16; save it as UTF-8", file)
	}
	c := cursor{
		file:   file,
		src:    strings.TrimPrefix(string(data), "\xef\xbb\xbf"),
		line:   1,
		budget: newBudget(opts),
	}
	if !utf8.ValidString(c.src) {
		for i, r := range c.src {
			if _, size := utf8.DecodeRuneInString(c.src[i:]); r == utf8.RuneError && size == 1 {
				c.moveTo(i)
				break
			}
		}
		return cursor{}, c.errorf("invalid UTF-8 encoding")
	}
	return c, nil
}

func (c *cursor) eof() bool { return c.pos >= len(c.src) }

// cur returns the current byte, or 0 at the end of the input.
func (c *cursor) cur() byte { return c.at(0) }

// at returns the byte offset positions ahead, or 0 past the end of the input.
func (c *cursor) at(offset int) byte {
	if c.pos+offset >= len(c.src) {
		return 0
	}
	return c.src[c.pos+offset]
}

// advance moves past one byte, which must not be a line break.
func (c *cursor) advance() {
	// Only the first byte of a UTF-8 sequence starts a new character.
	if c.src[c.pos]&0xC0 != 0x80 {
		c.col++
	}
	c.pos++
}

// advanceTo moves to the byte offset end on the current line.
func (c *cursor) advanceTo(end int) {
	for c.pos < end {
		c.advance()
	}
}

// moveTo moves to the byte offset end on any line.
func (c *cursor) moveTo(end int) {
	for c.pos < end {
		if isBreak(c.cur()) {
			c.skipBreak()
		} else {
			c.advance()
		}
	}
}

// skipBreak moves past one line break (LF, CR LF or CR).
func (c *cursor) skipBreak() {
	if c.cur() == '\r' && c.at(1) == '\n' {
		c.pos++
	}
	c.pos++
	c.line++
	c.col = 0
}

func (c *cursor) loc() SourceLocation {
	return SourceLocation{File: c.file, Line: c.line, Column: c.col + 1}
}

// errorf returns an error located at the cursor.
func (c *cursor) errorf(format string, args ...any) error {
	return errorAt(c.loc(), format, args...)
}

// errorAt returns an error prefixed with loc in the usual file:line:col form.
func errorAt(loc SourceLocation, format string, args ...any) error {
	return fmt.Errorf("%s:%d:%d: %w", loc.File, loc.Line, loc.Column, fmt.Errorf(format, args...))
}

// enter records the start of a nested collection. Every successful call must
// be paired with leave.
func (c *cursor) enter() error {
	if c.depth >= maxNestingDepth {
		return c.errorf("%w (%d)", ErrMaxNestingDepth, maxNestingDepth)
	}
	c.depth++
	return nil
}

func (c *cursor) leave() { c.depth-- }

// account charges cost bytes of AST to the memory budget. It must be called
// before the memory is allocated, so that a hostile document fails while it is
// still small.
func (c *cursor) account(cost int64) error {
	if err := c.budget.Account(cost); err != nil {
		return c.errorf("%w", err)
	}
	return nil
}

// newScalar returns a scalar node after charging it to the memory budget.
func (c *cursor) newScalar(value any, raw string, loc SourceLocation) (*ScalarNode, error) {
	if err := c.account(scalarNodeCost(raw)); err != nil {
		return nil, err
	}
	return &ScalarNode{Value: value, Raw: raw, SourceLocation: loc}, nil
}

// appendEntry adds an entry to m after charging it to the memory budget.
func (c *cursor) appendEntry(m *MapNode, key *ScalarNode, value Node) error {
	if err := c.account(mapEntryBytes); err != nil {
		return err
	}
	m.Entries = append(m.Entries, MapEntry{Key: key, Value: value})
	return nil
}

// appendItem adds an item to s after charging it to the memory budget.
func (c *cursor) appendItem(s *SequenceNode, item Node) error {
	if err := c.account(sequenceItemBytes); err != nil {
		return err
	}
	s.Items = append(s.Items, item)
	return nil
}

// isBlank reports whether b is YAML/JSON inline whitespace.
func isBlank(b byte) bool { return b == ' ' || b == '\t' }

// isBreak reports whether b starts a line break. YAML 1.2, unlike 1.1, does not
// treat NEL, LS and PS as line breaks.
func isBreak(b byte) bool { return b == '\n' || b == '\r' }

// isUTF16HighSurrogate reports whether code is a UTF-16 high (lead) surrogate.
// UTF-16 encodes code points above the BMP (U+10000..U+10FFFF) as a high
// surrogate followed by a low surrogate; the two must be combined into a
// single rune rather than emitted as two separate replacement characters.
func isUTF16HighSurrogate(code uint32) bool { return code >= 0xD800 && code <= 0xDBFF }

// isUTF16LowSurrogate reports whether code is a UTF-16 low (trail) surrogate.
func isUTF16LowSurrogate(code uint32) bool { return code >= 0xDC00 && code <= 0xDFFF }

// parseHex parses exactly n hexadecimal digits at the start of s.
func parseHex(s string, n int) (uint32, bool) {
	if len(s) < n {
		return 0, false
	}
	var code uint32
	for i := 0; i < n; i++ {
		var v byte
		switch c := s[i]; {
		case c >= '0' && c <= '9':
			v = c - '0'
		case c >= 'a' && c <= 'f':
			v = c - 'a' + 10
		case c >= 'A' && c <= 'F':
			v = c - 'A' + 10
		default:
			return 0, false
		}
		code = code<<4 | uint32(v)
	}
	return code, true
}

// decodeUnicodeEscape decodes the hexadecimal digits of a \u escape at the
// start of s and returns the code point and how many bytes of s it used. A
// surrogate pair written as two \u escapes is one code point; a lone surrogate
// is not a character and decodes to U+FFFD.
func decodeUnicodeEscape(s string) (r rune, size int, ok bool) {
	code, ok := parseHex(s, 4)
	if !ok {
		return 0, 0, false
	}
	if isUTF16HighSurrogate(code) && strings.HasPrefix(s[4:], `\u`) {
		if low, lowOK := parseHex(s[6:], 4); lowOK && isUTF16LowSurrogate(low) {
			return rune(0x10000 + (code-0xD800)<<10 + (low - 0xDC00)), 10, true //nolint:gosec // G115: a surrogate pair is at most U+10FFFF
		}
	}
	if isUTF16HighSurrogate(code) || isUTF16LowSurrogate(code) {
		return utf8.RuneError, 4, true
	}
	return rune(code), 4, true //nolint:gosec // G115: four digits are at most U+FFFF
}
