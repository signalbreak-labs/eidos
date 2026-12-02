package parser

import (
	"testing"
)

// TestYAMLDoubleQuotedEscapes covers the escape sequences and the error paths.
func TestYAMLDoubleQuotedEscapes(t *testing.T) {
	good := []struct {
		in   string
		want string
	}{
		{in: `plain`, want: `plain`},
		{in: `a\nb`, want: "a\nb"},
		{in: `a\tb`, want: "a\tb"},
		{in: `a\rb`, want: "a\rb"},
		{in: `a\\b`, want: `a\b`},
		{in: `a\"b`, want: `a"b`},
		// Full YAML 1.2 section 5.7 escape set beyond the original subset.
		{in: `a\0b`, want: "a\x00b"},
		{in: `a\ab`, want: "a\x07b"},
		{in: `a\bb`, want: "a\x08b"},
		{in: `a\vb`, want: "a\x0Bb"},
		{in: `a\fb`, want: "a\x0Cb"},
		{in: `a\eb`, want: "a\x1Bb"},
		{in: `a\ b`, want: "a b"},
		{in: `a\/b`, want: "a/b"},
		{in: `a\Nb`, want: "a\u0085b"},
		{in: `a\_b`, want: "a\u00A0b"},
		{in: `a\Lb`, want: "a\u2028b"},
		{in: `a\Pb`, want: "a\u2029b"},
		{in: `\x41`, want: "A"},
		{in: `\U00000041`, want: "A"},
		{in: `\U0001F600`, want: "\U0001F600"},
		// `\ ` drops the backslash and keeps the space, matching yaml.v3. Real
		// specs (e.g. GitHub rest-api-description) embed "\ " inside
		// double-quoted description strings.
		{in: `a \  b`, want: "a   b"},
		// Unicode escapes: BMP code point, combined surrogate pair, lone
		// surrogates, and a high surrogate not followed by a low surrogate.
		{in: "\\u00e9", want: "é"},
		{in: "\\uD83D\\uDE00", want: "\U0001F600"},
		{in: "\\uD83D", want: "�"},
		{in: "\\uDE00", want: "�"},
		{in: "\\uD83Dx", want: "�x"},
		{in: "\\uD83D\\u00e9", want: "�é"},
	}
	for _, tt := range good {
		node, err := LoadFile("esc.yaml", []byte("\""+tt.in+"\""))
		if err != nil {
			t.Errorf("%q: unexpected error: %v", tt.in, err)
			continue
		}
		if got := node.(*ScalarNode).Value; got != tt.want {
			t.Errorf("%q = %q, want %q", tt.in, got, tt.want)
		}
	}

	bad := []string{
		"trailing\\",     // escape at end
		"\\u00",          // short unicode escape
		"\\uZZZZ",        // invalid hex
		"\\q",            // unknown escape
		"A\\u",           // unicode escape truncated at end
		"\\uD83D\\uZZZZ", // invalid low surrogate hex
	}
	for _, in := range bad {
		if _, err := LoadFile("esc.yaml", []byte("\""+in+"\"")); err == nil {
			t.Errorf("%q: expected error, got nil", in)
		}
	}
}

// TestJSONStringEscapeCoverage drives the jsonParser.parseString escape cases
// and unicode-error paths that the existing lexer tests do not reach.
func TestJSONStringEscapeCoverage(t *testing.T) {
	node, err := LoadFile("esc.json", []byte(`{"a": "\"\\\/\b\f\n\r\tA😀"}`))
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	a := findKey(node.(*MapNode), "a").(*ScalarNode)
	want := `"\/` + "\b\f\n\r\t" + "A😀"
	if a.Value != want {
		t.Errorf("escaped string = %q, want %q", a.Value, want)
	}

	bad := []string{
		`{"a": "\x"}`,       // invalid escape
		`{"a": "\u00"}`,     // truncated unicode escape
		`{"a": "\uZZZZ"}`,   // invalid unicode hex
		`{"a": "bad\`,       // unterminated escape
		"{\"a\": \"\x01\"}", // control character
	}
	for _, in := range bad {
		if _, err := LoadFile("bad.json", []byte(in)); err == nil {
			t.Errorf("expected error for %q", in)
		}
	}
}

// TestParseSequenceBlockItem covers the sequence item whose value is an
// indented block on the following line (the empty-inline-value path).
func TestParseSequenceBlockItem(t *testing.T) {
	data := []byte("-\n  key: value\n  nested:\n    - 1\n")
	node, err := LoadFile("seqblock.yaml", data)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	seq, ok := node.(*SequenceNode)
	if !ok {
		t.Fatalf("expected *SequenceNode, got %T", node)
	}
	if len(seq.Items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(seq.Items))
	}
	m, ok := seq.Items[0].(*MapNode)
	if !ok {
		t.Fatalf("expected item to be a *MapNode, got %T", seq.Items[0])
	}
	if v := findKey(m, "key"); v == nil {
		t.Fatal("missing key")
	}
}

// TestParseSequenceBlockItem_NullValue covers the null-value returns of
// parseSequenceBlockItem: end of input and a following line at the same or a
// lower indent.
func TestParseSequenceBlockItem_NullValue(t *testing.T) {
	// Item with no following indented block and EOF.
	node, err := LoadFile("eof.yaml", []byte("-\n"))
	if err != nil {
		t.Fatalf("EOF case: %v", err)
	}
	if seq := node.(*SequenceNode); len(seq.Items) != 1 {
		t.Fatalf("expected 1 item at EOF, got %d", len(seq.Items))
	}

	// A bare `-` in the middle of a nested sequence is followed by a line at the
	// same indent, hitting the next.indent <= baseIndent null return.
	node, err = LoadFile("nested.yaml", []byte("items:\n  - a\n  - \n  - b\n"))
	if err != nil {
		t.Fatalf("same-indent case: %v", err)
	}
	root := node.(*MapNode)
	items := findKey(root, "items").(*SequenceNode)
	if len(items.Items) != 3 {
		t.Fatalf("expected 3 items, got %d", len(items.Items))
	}
	if s, ok := items.Items[1].(*ScalarNode); !ok || s.Value != nil {
		t.Errorf("expected middle null scalar item, got %#v", items.Items[1])
	}

	// Item followed by a document start marker is treated as null and the
	// multi-document stream is rejected.
	if _, err := LoadFile("marker.yaml", []byte("-\n---\nfoo: bar\n")); err == nil {
		t.Fatal("expected multi-document stream error after sequence null item")
	}
}

// TestKeyString covers keyString's three branches: nil key, string-valued key,
// and the Raw fallback for non-string scalar keys (e.g. numeric YAML keys).
func TestKeyString(t *testing.T) {
	if got := keyString(nil); got != "" {
		t.Errorf("keyString(nil) = %q, want empty", got)
	}
	if got := keyString(&ScalarNode{Value: "name"}); got != "name" {
		t.Errorf("keyString(string) = %q, want name", got)
	}
	if got := keyString(&ScalarNode{Value: int64(200), Raw: "200"}); got != "200" {
		t.Errorf("keyString(numeric) = %q, want 200", got)
	}
}

// TestJSONUnicodeEscapeBranches drives appendUnicodeEscape through the JSON
// parser: a full surrogate pair (combine branch), a high surrogate followed by
// a \u escape that is not a low surrogate, a lone low surrogate, and a BMP
// code point. All emoji/accents are written as JSON \u escapes so the
// appendUnicodeEscape code path (not the raw-rune path) executes.
func TestJSONUnicodeEscapeBranches(t *testing.T) {
	data := []byte(`{"a": "\uD83D\uDE00", "b": "\uD83Dé", "c": "\uDE00", "d": "é"}`)
	node, err := LoadFile("uni.json", data)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	want := map[string]string{
		"a": "\U0001F600", // surrogate pair combined
		"b": "�é",         // high surrogate + non-low \u escape
		"c": "�",          // lone low surrogate
		"d": "é",          // BMP code point
	}
	for k, w := range want {
		v := findKey(node.(*MapNode), k).(*ScalarNode)
		if v.Value != w {
			t.Errorf("%s = %q, want %q", k, v.Value, w)
		}
	}
}
