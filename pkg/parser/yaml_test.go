package parser

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
)

// yamlDocuments maps YAML documents to the JSON they stand for. They also seed
// FuzzYAMLMatchesReference.
var yamlDocuments = []struct {
	name, doc, want string
}{
	// Comments.
	{"comment after a key with a nested mapping", "paths: # all paths\n  /pets:\n    get: 1\n", `{"paths":{"/pets":{"get":1}}}`},
	{"comment after a key in a sequence item", "- a: # c\n    b: 1\n  c: 2\n", `[{"a":{"b":1},"c":2}]`},
	{"comment after a key without a value", "c: # only comment\n", `{"c":null}`},
	{"comment after a key with a sequence at its column", "a: # c\n- 1 # one\n# between\n- 2\nb: 3\n", `{"a":[1,2],"b":3}`},
	{"comment as a sequence item", "- # comment\n- 1\n", `[null,1]`},
	{"hash inside text", "a: C# and x#y\nb#c: 'it #1' # comment\n", `{"a":"C# and x#y","b#c":"it #1"}`},
	{"less indented comment inside a mapping", "a:\n  b: 1\n# comment\n  c: 2\n", `{"a":{"b":1,"c":2}}`},

	// Keys.
	{"colons in plain keys", "read:pets: ok\n/v1/{name}:cancel:\n  post: 1\nhttp://x.org: y\nurn:a:b:: z\n", `{"read:pets":"ok","/v1/{name}:cancel":{"post":1},"http://x.org":"y","urn:a:b:":"z"}`},
	{"space before the colon", "a : 1\n\"b\"  : 2\n", `{"a":1,"b":2}`},
	{"typed text as keys", "200: a\ntrue: b\nnull: c\n1.0: {404: d, ~: e}\n", `{"200":"a","true":"b","null":"c","1.0":{"404":"d","~":"e"}}`},
	{"empty quoted key", "'': 1\n", `{"":1}`},
	{"apostrophe in a plain key", "it's: 1\n", `{"it's":1}`},
	{"plain scalar with a colon", "a:b\n", `"a:b"`},
	{"indicator characters inside plain text", "a: -1x\nb: ?x\nc: :x\nd: x - y ? z\ne: a]b,c}\n", `{"a":"-1x","b":"?x","c":":x","d":"x - y ? z","e":"a]b,c}"}`},
	{"anchored and tagged keys", "&k key: 1\n!!str 200: 2\nother: *k\n", `{"key":1,"200":2,"other":"key"}`},
	{"alias as a key", "a: &x name\n*x : 1\n", `{"a":"name","name":1}`},

	// Values on the next line.
	{"plain value with a colon on the next line", "a:\n  See https://example.com/docs\nb: 1\n", `{"a":"See https://example.com/docs","b":1}`},
	{"quoted value with a colon on the next line", "a:\n  \"quoted: with colon\"\nb:\n  'x: y' # c\n", `{"a":"quoted: with colon","b":"x: y"}`},
	{"flow collections on the next line", "a:\n  [id, name]\nb:\n  {x: 1, y: 2}\n", `{"a":["id","name"],"b":{"x":1,"y":2}}`},
	{"alias on the next line", "a: &anc\n  b: 1\nc:\n  *anc\n", `{"a":{"b":1},"c":{"b":1}}`},
	{"anchor on its own line", "a:\n  &anc\n  b: 1\nc: *anc\n", `{"a":{"b":1},"c":{"b":1}}`},
	{"folded text on the next lines", "a:\n  Long text that continues\n    on the next line.\n\n  Second.\n", `{"a":"Long text that continues on the next line.\nSecond."}`},
	{"block scalar on the next line", "a:\n  |\n  x\n  y\n", `{"a":"x\ny\n"}`},
	{"continuation of text that looks typed", "a: 1\n  continued\nb: true\n  x\n", `{"a":"1 continued","b":"true x"}`},
	{"continuation line that looks like an item or marker", "a: x\n  - y\n  ---\n", `{"a":"x - y ---"}`},
	{"document marker only counts in the first column", "a:\n  ---\n", `{"a":"---"}`},

	// Flow collections.
	{"trailing commas", "a: [id, name,]\nb: { foo: bar, baz: [1, 2,], }\n", `{"a":["id","name"],"b":{"foo":"bar","baz":[1,2]}}`},
	{"single pairs in a sequence", "a: [x: 1, \"y\":2, ? z : 3, w]\n", `{"a":[{"x":1},{"y":2},{"z":3},"w"]}`},
	{"keys without values", "a: {x, y: , z:, 'w'}\n", `{"a":{"x":null,"y":null,"z":null,"w":null}}`},
	{"flow collection on several lines", "a: [ # first\n  1,\n\n2, # two\n]\nb: {\n    \"x\": 1,\n    \"y\": [\n      {\"z\":\"w\"}\n    ]\n  }\nc: 1\n", `{"a":[1,2],"b":{"x":1,"y":[{"z":"w"}]},"c":1}`},
	{"text on several lines in a flow collection", "a: [one\n  two, \"x\n\n  y\", z]\n", `{"a":["one two","x\ny","z"]}`},
	{"key and value on different lines in a flow mapping", "{a: 1,\nb\n: 2, 'c':\n  3}\n", `{"a":1,"b":2,"c":3}`},
	{"colons in flow text", "{a: http://x.org/y, b:c: d, e: [f:g]}\n", `{"a":"http://x.org/y","b:c":"d","e":["f:g"]}`},
	{"JSON document with tabs", "{\n\t\"a\": [\n\t\t1,\n\t\t{\"b\":null}\n\t]\n}\n", `{"a":[1,{"b":null}]}`},
	{"flow collection as a block key's sibling", "a: []\nb: {}\nc: [[], {}]\n", `{"a":[],"b":{},"c":[[],{}]}`},
	{"anchors in flow collections", "[&a x, *a, &b {k: *a}, *b, &c , *c]\n", `["x","x",{"k":"x"},{"k":"x"},null,null]`},

	// Merge keys.
	{"merge key", "base: &b {x: 1, y: 2}\nd:\n  y: 3\n  <<: *b\n  z: 4\n", `{"base":{"x":1,"y":2},"d":{"y":3,"x":1,"z":4}}`},
	{"merge list, where earlier sources win", "- &a {x: 1}\n- &b {x: 2, y: 2}\n- {<<: [*a, *b], z: 3}\n- <<: [*b, {w: 1}]\n  <<: *a\n", `[{"x":1},{"x":2,"y":2},{"x":1,"y":2,"z":3},{"x":2,"y":2,"w":1}]`},
	{"merge of a merged mapping", "a: &a {x: 1}\nb: &b\n  <<: *a\n  y: 2\nc:\n  <<: *b\n", `{"a":{"x":1},"b":{"x":1,"y":2},"c":{"x":1,"y":2}}`},
	{"quoted merge indicator is a key", "'<<': 1\n", `{"<<":1}`},

	// Explicit keys.
	{"explicit key with a compact mapping", "paths:\n  /x:\n    get: 1\n  ? /a\n  : servers:\n    - url: x\n    description: ''\n  /y: 2\n", `{"paths":{"/x":{"get":1},"/a":{"servers":[{"url":"x"}],"description":""},"/y":2}}`},
	{"explicit key first", "a:\n  ? b\n  : 1\n", `{"a":{"b":1}}`},
	{"explicit key with a compact sequence", "? k\n: - 1\n  - 2\n? l\n:\n- 3\n", `{"k":[1,2],"l":[3]}`},
	{"explicit key with its value on the next line", "? /a\n:\n  get: 1\n? 'b\n\n  c'\n: 2\n? |\n  d\n: 3\n", `{"/a":{"get":1},"b\nc":2,"d\n":3}`},
	{"explicit key without a value", "a: 1\n? orphan\n? other\nb: 2\n", `{"a":1,"orphan":null,"other":null,"b":2}`},

	// Sequences.
	{"nested compact collections", "- - a\n  - - b\n  - c: 1\n    d:\n    - 2\n- e\n", `[["a",["b"],{"c":1,"d":[2]}],"e"]`},
	{"empty items", "a:\n  - \n  -\n  - b\n  -\n    - c\n-d: 1\n", `{"a":[null,null,"b",["c"]],"-d":1}`},

	// Quoted scalars.
	{"quoted folding", "a: \"one \n  two\n\n\n  three\\\n   four\\\n\n  \\ five\\n\"\nb: 'it''s\n  fine'\n", `{"a":"one two\n\nthreefour\n five\n","b":"it's fine"}`},
	{"quoted text at any indentation", "a:\n  b: \"one\ntwo\"\n  c: 1\n", `{"a":{"b":"one two","c":1}}`},

	// Block scalars.
	{"folded blank lines", "a: >\n  one\n  two\n\n\n  three\n", `{"a":"one two\n\nthree\n"}`},
	{"folded more-indented lines", "a: >\n  one\n\n    indented\n\n  two\n  \tthree\n  four\n", `{"a":"one\n\n  indented\n\ntwo\n\tthree\nfour\n"}`},
	{"folded leading blank line", "a: >\n\n  x\n  y\n", `{"a":"\nx y\n"}`},
	{"chomping", "a: |-\n  x\n\nb: |+\n  x\n\nc: |\n  x\n\nd: >+\n\ne: |-\nf: 1\n", `{"a":"x","b":"x\n\n","c":"x\n","d":"\n","e":"","f":1}`},
	{"kept line break at the end of the file", "a: |+\n  line1\n", `{"a":"line1\n"}`},
	{"no line break at the end of the file", "a: |\n  line1", `{"a":"line1"}`},
	{"whitespace-only line in a literal", "a: |\n  x\n    \n \n  y\n", `{"a":"x\n  \n\ny\n"}`},
	{"indentation indicator in a sequence item", "- key: |2\n      deep\n    base\n  other: 1\n", `[{"key":"  deep\nbase\n","other":1}]`},
	{"indentation indicators", "a: |2-\n    x\n   y\nb: >+1 # c\n  z\n\n", `{"a":"  x\n y","b":" z\n\n"}`},
	{"comment after a block scalar", "a:\n  b: |\n    x # kept\n  # dropped\n  c: 1\n", `{"a":{"b":"x # kept\n","c":1}}`},
	{"document root block scalar", "--- |\n x\n  y\n...\n", `"x\n y\n"`},

	// Documents.
	{"comment after the document marker", "--- # comment\na: 1\n... # end\n", `{"a":1}`},
	{"directives", "%YAML 1.2 # comment\n%TAG !e! tag:yaml.org,2002:\n# comment\n---\na: !e!str 1\n", `{"a":"1"}`},
	{"value on the marker line", "--- [a]\n", `["a"]`},
	{"indented document", "  a: 1\n  b: 2\n", `{"a":1,"b":2}`},
	{"CR LF and CR line breaks", "a: |\r\n  x\r\n  y\r\nb: one\r  two\rc: 1", `{"a":"x\ny\n","b":"one two","c":1}`},
	{"tabs where they are not indentation", "a:\t1\t# c\nb: x\ty\t\nc:\n \t\nd:\n-\te\n", `{"a":1,"b":"x\ty","c":null,"d":["e"]}`},

	// Types of the core schema.
	{"keywords", "[null, Null, NULL, ~, true, True, TRUE, false, False, FALSE]", `[null,null,null,null,true,true,true,false,false,false]`},
	{"text that YAML 1.1 or Go would type", "[nUll, tRue, yes, No, on, off, y, 2001-01-01, '1', 1_000, 0b11, 0x1p4, 1:30, 1.2.3, 73..77, .5., +, ., 0x, 0o8, 1e, e1, Infinity, NaN, .inf, -.Inf, .nan]", `["nUll","tRue","yes","No","on","off","y","2001-01-01","1","1_000","0b11","0x1p4","1:30","1.2.3","73..77",".5.","+",".","0x","0o8","1e","e1","Infinity","NaN",".inf","-.Inf",".nan"]`},
	{"integers", "[0, -0, 007, +1, -12, 0x1F, 0o17, 9223372036854775807, -9223372036854775808, 18446744073709551615, 123456789012345678901234567890]", `[0,0,7,1,-12,31,15,9223372036854775807,-9223372036854775808,18446744073709551615,123456789012345678901234567890]`},
	{"floats", "[1.5, .5, 1., -01.50, 1e3, +1.E-2, 1e400]", `[1.5,0.5,1,-1.5,1000,0.01,1e400]`},
	{"supported tags", "- !!str 1.0\n- !!int \"42\"\n- !!float 3\n- !!bool 'true'\n- !!null ''\n- !!str\n- !!timestamp 2001-01-01\n- ! 12\n- !<tag:yaml.org,2002:str> 1\n- !!map {a: !!seq []}\n- !!seq\n  - 1\n- &a !!str 2\n- !!map\n  &k a: 1\n", `["1.0",42,3,true,null,"","2001-01-01","12","1",{"a":[]},[1],"2",{"a":1}]`},
}

func TestYAMLDocuments(t *testing.T) {
	for _, tc := range yamlDocuments {
		t.Run(tc.name, func(t *testing.T) {
			node, err := LoadFileAsYAML("t.yaml", []byte(tc.doc))
			if err != nil {
				t.Fatalf("%q: %v", tc.doc, err)
			}
			got, err := json.Marshal(nodeToNative(node))
			if err != nil {
				t.Fatal(err)
			}
			want, err := LoadFileAsJSON("want.json", []byte(tc.want))
			if err != nil {
				t.Fatal(err)
			}
			wantJSON, err := json.Marshal(nodeToNative(want))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, wantJSON) {
				t.Errorf("%q:\n got  %s\n want %s", tc.doc, got, wantJSON)
			}
			checkAgainstReference(t, []byte(tc.doc))
		})
	}
}

// checkAgainstReference compares the in-house parser with yaml.v3, if both
// accept the document.
func checkAgainstReference(t *testing.T, doc []byte) {
	t.Helper()
	node, err := LoadFileAsYAML("t.yaml", doc)
	if err != nil || hasKnownDifference(string(doc)) {
		return
	}
	want, accepted, err := loadReference(doc)
	if err != nil || !accepted {
		return
	}
	if got := nodeValue(t, node); !reflect.DeepEqual(got, want) {
		t.Errorf("%q differs from yaml.v3 at %s", doc, firstDifference("$", got, want))
	}
}

func TestYAMLErrors(t *testing.T) {
	cases := []struct {
		name, doc, want string
	}{
		{"indented sibling", "a: 1\n  b: 2\n", `t.yaml:2:3: wrong indentation in mapping: "b:" continues the value of line 1`},
		{"indented key after a nested mapping", "a:\n  b: 1\n   c: 2\n", `t.yaml:3:4: wrong indentation in mapping`},
		{"indented key after a quoted value", "a: 'x'\n  b: 1\n", `t.yaml:2:3: wrong indentation in mapping`},
		{"indented item", "- 'a'\n  - b\n", `t.yaml:2:3: wrong indentation in sequence`},
		{"key in an inner sequence", "- - a\n   b: 1\n", `t.yaml:2:4: wrong indentation`},
		{"mapping after a sequence of mappings", "- a: 1\n   - b: 2\n", `t.yaml:2:4: wrong indentation`},
		{"dedent to an unknown level", "a:\n    b: 1\n  c: 2\n", `t.yaml:3:3: wrong indentation in mapping`},
		{"line without a colon", "a: 1\nplain\n", `t.yaml:2:1: invalid mapping entry "plain": expected "key: value"`},
		{"no space after the colon", "a: 1\nb:2\n", `t.yaml:2:1: invalid mapping entry "b:2": expected "key: value" with a space after the colon`},
		{"sequence item among keys", "a: 1\n- b\n", `t.yaml:2:1: invalid mapping entry`},
		{"mapping after a sequence", "- a\nb: 1\n", `t.yaml:2:1: unexpected extra content after document`},
		{"nested mapping on one line", "a: b: c\n", `t.yaml:1:5: mapping values are not allowed here; quote the text`},
		{"sequence on the line of its key", "a: - b\n", `t.yaml:1:4: '-' is not allowed here`},
		{"text before a mapping", "garbage\na: 1\n", `t.yaml:2:1: wrong indentation in mapping: "a:" continues the value of line 1`},
		{"mapping on the marker line", "--- a: 1\n", `t.yaml:1:6: mapping values are not allowed here`},
		{"missing key", ": 1\n", `t.yaml:1:1: missing mapping key`},
		{"missing explicit key", "?\n: 1\n", `t.yaml:1:1: missing mapping key`},
		{"missing flow key", "{: 1}\n", `t.yaml:1:2: unexpected ':'`},
		{"collection as a key", "? [a]\n: 1\n", `t.yaml:1:3: a mapping or sequence cannot be a mapping key`},
		{"flow collection as a key", "{[a]: 1}\n", `t.yaml:1:2: a mapping or sequence cannot be a mapping key`},
		{"key on several lines", "'a\n b': 1\n", `t.yaml:2:4: a mapping key must be on a single line`},
		{"second key on several lines", "x: 1\n'a\n b': 1\n", `t.yaml:3:4: a mapping key must be on a single line`},
		{"tab as indentation", "a:\n\tb: 1\n", `t.yaml:2:2: tab characters cannot be used for indentation`},
		{"tab at the root", "\ta: 1\n", `t.yaml:1:2: tab characters cannot be used for indentation`},
		{"tab in a compact mapping", "-\ta: 1\n", `t.yaml:1:3: tab characters cannot be used for indentation`},
		{"tab before a continuation line", "a: x\n\ty\n", `t.yaml:2:2: tab characters cannot be used for indentation`},
		{"tab before a second key", " a: 1\n\tb: 1\n", `t.yaml:2:2: tab characters cannot be used for indentation`},
		{"tab before block scalar text", "a: |\n\ttabbed\n", `t.yaml:2:1: tab characters cannot be used for indentation`},
		{"content after a quoted value", "a: 'x' 'y'\n", `t.yaml:1:8: unexpected content "'y'" after the value`},
		{"content after a flow value", "a: [a, b]c\n", `t.yaml:1:10: unexpected content "c" after the value`},
		{"unterminated flow mapping", "x: 1\na: {x: 1\n", `t.yaml:2:4: unterminated flow mapping`},
		{"unterminated flow sequence", "a: [x,\n---\n", `t.yaml:1:4: unterminated flow sequence`},
		{"missing comma", "a: [1,\n 2\n b: 3]\n", `t.yaml:3:3: a mapping key must be on a single line`},
		{"missing flow comma", "a: ['x' 'y']\n", `t.yaml:1:9: expected ',' or ']' in the flow sequence that starts on line 1`},
		{"wrong closing bracket", "a: {x: 1]\n", `t.yaml:1:9: expected ',' or '}' in the flow mapping that starts on line 1`},
		{"empty flow entry", "a: [,]\n", `t.yaml:1:5: unexpected ','`},
		{"multi-line key in a flow sequence", "[a\n: b]\n", `t.yaml:2:1: a mapping key must be on a single line`},
		{"block scalar in a flow collection", "[|\n a]\n", `t.yaml:1:2: unexpected '|'`},
		{"invalid escape", "x: 1\npattern: \"^\\d+$\"\n", `t.yaml:2:12: invalid escape sequence \d in a double-quoted string`},
		{"invalid escape in a key", "a:\n- ? \"b\\q\"\n", `t.yaml:2:7: invalid escape sequence \q`},
		{"invalid escape on a later line", "a: \"b\n  c\\q\"\n", `t.yaml:2:4: invalid escape sequence \q`},
		{"invalid hexadecimal escape", "a: \"\\xZZ\"\n", `t.yaml:1:5: invalid \x escape`},
		{"escape above the Unicode range", "a: \"\\UFFFFFFFF\"\n", `t.yaml:1:5: invalid \U escape`},
		{"escaped surrogate", "a: \"\\U0000D800\"\n", `t.yaml:1:5: invalid \U escape`},
		{"escaped closing quote", "x: 1\na: \"abc\\\"\nb: 1\n", `t.yaml:2:4: unterminated double-quoted string`},
		{"unterminated single quote", "a: 'abc\n", `t.yaml:1:4: unterminated single-quoted string`},
		{"quoted string across documents", "a: 'abc\n---\n'\n", `t.yaml:1:4: unterminated single-quoted string`},
		{"two chomping indicators", "a: |+-\n  x\n", `t.yaml:1:6: invalid block scalar header`},
		{"two indentation digits", "a: |12\n  x\n", `t.yaml:1:6: invalid block scalar header`},
		{"zero indentation", "a: |0\n  x\n", `t.yaml:1:5: invalid block scalar header`},
		{"text after the block scalar header", "a: | x\n", `t.yaml:1:6: invalid block scalar header`},
		{"over-indented leading blank line", "a: |\n    \n  x\n", `t.yaml:3:3: a blank line above is indented further`},
		{"missing anchor name", "a: & x\n", `t.yaml:1:5: expected a name after '&'`},
		{"two anchors", "a: &x &y z\n", `t.yaml:1:7: a node cannot have more than one anchor`},
		{"two anchors on two lines", "a: &x\n  &y\n  z\n", `t.yaml:2:3: a node cannot have more than one anchor`},
		{"two tags", "a: !!str !!str z\n", `t.yaml:1:10: a node cannot have more than one tag`},
		{"anchor joined to a collection", "a: &x[1]\n", `t.yaml:1:6: expected whitespace after the anchor`},
		{"alias with an anchor", "a: &x 1\nb: &y *x\n", `t.yaml:2:7: an alias cannot have an anchor or a tag`},
		{"alias with a tag on its own line", "a: &x 1\nb: !!str\n  *x\n", `t.yaml:2:4: an alias cannot have an anchor or a tag`},
		{"content after an alias", "a: &x 1\nb: *x y\n", `t.yaml:2:7: unexpected content "y" after the value`},
		{"unknown alias", "a: 1\nb: [*missing]\n", `t.yaml:2:5: unknown YAML alias *missing (no matching &missing anchor)`},
		{"recursive alias", "a: &a\n  b: *a\n", `t.yaml:2:6: YAML alias *a refers to the node that contains it`},
		{"redefined recursive alias", "- &a 1\n- &a [*a]\n", `t.yaml:2:7: YAML alias *a refers to the node that contains it`},
		{"merge of a scalar", "a:\n  <<: 1\n", `t.yaml:2:7: the value of a merge key (<<) must be a mapping`},
		{"unknown tag", "a: !include x.yaml\n", `t.yaml:1:13: the YAML tag !include is not supported on a scalar`},
		{"unsupported core tag", "a: !!binary aGk=\n", `t.yaml:1:13: the YAML tag !!binary is not supported on a scalar`},
		{"unknown tag on a mapping", "a: !foo\n  b: 1\n", `t.yaml:1:4: the YAML tag !foo is not supported on a mapping`},
		{"unknown tag on a flow sequence", "a: !!set [b]\n", `t.yaml:1:4: the YAML tag !!set is not supported on a sequence`},
		{"tag on the line before a flow mapping", "a: !!seq\n  {b: 1}\n", `t.yaml:1:4: the YAML tag !!seq is not supported on a mapping`},
		{"value that does not match its tag", "a: !!int x\n", `t.yaml:1:10: "x" is not a valid value for the tag !!int`},
		{"undefined tag handle", "a: !e!x y\n", `t.yaml:1:4: undefined tag handle "!e!"`},
		{"duplicate directive", "%YAML 1.2\n%YAML 1.2\n---\na\n", `t.yaml:2:1: duplicate %YAML directive`},
		{"YAML 2 directive", "%YAML 2.0\n---\na\n", `t.yaml:1:1: unsupported YAML version directive`},
		{"directive without a document marker", "%YAML 1.2\na: 1\n", `t.yaml:2:1: expected a document start marker`},
		{"reserved character", "a: @x\n", `t.yaml:1:4: a value cannot start with the reserved character '@'`},
		{"comment joined to a value", "a: 'x'# c\n", `t.yaml:1:7: unexpected content "# c" after the value`},
		{"second document", "a: 1\n---\nb: 2\n", `t.yaml:3:1: unexpected extra content after document`},
		{"content after the document end", "a: 1\n...\nb: 2\n", `t.yaml:3:1: unexpected extra content after document`},
		{"empty document", "# nothing\n---\n...\n", `t.yaml:1:1: empty YAML document`},
		{"control character", "a: 1\nb: é\x01\n", `t.yaml:2:5: control character U+0001 is not allowed`},
		{"invalid UTF-8", "a: 1\nb: é\xff\n", `t.yaml:2:5: invalid UTF-8 encoding`},
		{"UTF-16", "\xff\xfea\x00", `t.yaml: document is encoded as UTF-16; save it as UTF-8`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			node, err := LoadFileAsYAML("t.yaml", []byte(tc.doc))
			if err == nil {
				t.Fatalf("%q was accepted as %v", tc.doc, nodeToNative(node))
			}
			if !strings.HasPrefix(err.Error(), tc.want) {
				t.Errorf("%q:\n got  %s\n want %s", tc.doc, err, tc.want)
			}
		})
	}
}

// TestYAMLLocations checks node locations in block and flow style. A block
// collection on the lines below its key or "-" is located there.
func TestYAMLLocations(t *testing.T) {
	doc := `# comment
é: {"ключ": [1, x]}
list:
  - a: b
    c:
      d
  -
    - |
      text
null:
base: &b {k: v}
copy: *b
? explicit
: e: f
`
	root, err := LoadFileAsYAML("t.yaml", []byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	var walk func(path string, n Node)
	walk = func(path string, n Node) {
		loc := n.GetSourceLocation()
		got = append(got, fmt.Sprintf("%s %d:%d", path, loc.Line, loc.Column))
		switch v := n.(type) {
		case *MapNode:
			for _, e := range v.Entries {
				key, _ := entryKey(e)
				got = append(got, fmt.Sprintf("%s.%s= %d:%d", path, key, e.Key.Line, e.Key.Column))
				walk(path+"."+key, e.Value)
			}
		case *SequenceNode:
			for i, item := range v.Items {
				walk(fmt.Sprintf("%s[%d]", path, i), item)
			}
		}
	}
	walk("$", root)
	want := []string{
		"$ 2:1",
		"$.é= 2:1", "$.é 2:4", "$.é.ключ= 2:5", "$.é.ключ 2:13", "$.é.ключ[0] 2:14", "$.é.ключ[1] 2:17",
		"$.list= 3:1", "$.list 3:1",
		"$.list[0] 4:5", "$.list[0].a= 4:5", "$.list[0].a 4:8", "$.list[0].c= 5:5", "$.list[0].c 6:7",
		"$.list[1] 7:3", "$.list[1][0] 8:7",
		"$.null= 10:1", "$.null 10:1",
		"$.base= 11:1", "$.base 11:10", "$.base.k= 11:11", "$.base.k 11:14",
		"$.copy= 12:1", "$.copy 12:7", "$.copy.k= 11:11", "$.copy.k 11:14",
		"$.explicit= 13:3", "$.explicit 14:3", "$.explicit.e= 14:3", "$.explicit.e 14:6",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("locations:\n got  %q\n want %q", got, want)
	}
}

func TestScalarValueTypes(t *testing.T) {
	cases := []struct {
		text string
		want any
	}{
		{"9223372036854775807", int64(math.MaxInt64)},
		{"-9223372036854775808", int64(math.MinInt64)},
		{"9223372036854775808", uint64(math.MaxInt64 + 1)},
		{"18446744073709551615", uint64(math.MaxUint64)},
		{"18446744073709551616", json.Number("18446744073709551616")},
		{"-9223372036854775809", json.Number("-9223372036854775809")},
		{"9007199254740993", int64(9007199254740993)},
		{"1.0", float64(1)},
		{"1e400", json.Number("1e400")},
		{"-1E+400", json.Number("-1E+400")},
	}
	for _, tc := range cases {
		for name, load := range map[string]func(string, []byte, ...Option) (Node, error){"JSON": LoadFileAsJSON, "YAML": LoadFileAsYAML} {
			node, err := load("t", []byte(tc.text))
			if err != nil {
				t.Errorf("%s %s: %v", name, tc.text, err)
				continue
			}
			if scalar := node.(*ScalarNode); scalar.Value != tc.want || scalar.Raw != tc.text {
				t.Errorf("%s %s = %T(%v) with raw text %q, want %T(%v)", name, tc.text, scalar.Value, scalar.Value, scalar.Raw, tc.want, tc.want)
			}
		}
	}
}

// TestLoadersAreLinear loads documents that take minutes if any part of them is
// read more than a constant number of times.
func TestLoadersAreLinear(t *testing.T) {
	// With -race, coverage counters are atomic, and the race detector tracks
	// every one of them: the parser's loops then take over a minute although
	// they are linear. Runs without -race (the macOS CI job, local runs) keep
	// the check.
	if testing.CoverMode() == "atomic" {
		t.Skip("the time limit assumes code without atomic coverage counters")
	}
	const n = 200_000
	docs := map[string]string{
		"unterminated quote":   "a: \"x\n" + strings.Repeat("  some ordinary text line\n", n),
		"multi-line quote":     "a: 'x\n" + strings.Repeat("  some ordinary text line\n", n) + "'\n",
		"continued quote":      "a: \"x\\\n" + strings.Repeat("  some ordinary text line\\\n", n) + "\"\n",
		"anchor chain":         "a: " + strings.Repeat("&a ", n) + "x\n",
		"tag chain":            "a: " + strings.Repeat("! ", n) + "x\n",
		"anchor lines":         "a:\n" + strings.Repeat(" &a\n", n) + " x\n",
		"plain continuation":   "a: x\n" + strings.Repeat("  word\n", n),
		"blank lines":          "a: x\n" + strings.Repeat("  \n", n) + "  y\n",
		"block scalar":         "a: >\n" + strings.Repeat(" x\n\n  y\n", n),
		"indented blank lines": "a: |\n" + strings.Repeat("    \n", n) + "     x\n",
		"comments":             strings.Repeat("# comment\n", n) + "a: 1\n" + strings.Repeat("   # comment\n", n),
		"spaces":               "a:" + strings.Repeat(" ", n) + "x\n" + strings.Repeat(" ", n) + "y\n",
		"aliases":              "a: &a [1]\nb:\n" + strings.Repeat("- *a\n", n),
		"flow nesting":         strings.Repeat("[", n),
		"flow pairs":           "[" + strings.Repeat("a: b, ", n) + "]",
		"key indicators":       strings.Repeat("? ", n),
		"long token":           "[" + strings.Repeat("x", 10*n) + "]",
	}
	done := make(chan string)
	go func() {
		for name, doc := range docs {
			done <- name
			for _, load := range []func(string, []byte, ...Option) (Node, error){LoadFileAsYAML, LoadFileAsJSON} {
				_, _ = load("t", []byte(doc))
			}
		}
		close(done)
	}()
	name := ""
	// Everything together takes about a second.
	timeout := time.After(time.Minute)
	for {
		select {
		case next, ok := <-done:
			if !ok {
				return
			}
			name = next
		case <-timeout:
			t.Fatalf("parsing is too slow at the document %q", name)
		}
	}
}

// TestNestingLimit checks that every way to nest collections counts towards the
// limit, that the error is located, and that a nested alias cannot escape it.
func TestNestingLimit(t *testing.T) {
	indented := func(line string, width int) string {
		var sb strings.Builder
		for i := 0; i <= maxNestingDepth; i++ {
			sb.WriteString(strings.Repeat(" ", width*i) + line + "\n")
		}
		return sb.String()
	}
	half := maxNestingDepth/2 + 1
	docs := map[string]string{
		"block mappings":         indented("a:", 1),
		"block sequences":        indented("-", 1),
		"compact mappings":       indented("- a:", 4),
		"compact sequences":      strings.Repeat("- ", maxNestingDepth+1),
		"explicit values":        indented("? a\n:", 0) + strings.Repeat("? ", maxNestingDepth+1),
		"flow sequences":         strings.Repeat("[", maxNestingDepth+1),
		"flow mappings":          strings.Repeat("{a: ", maxNestingDepth+1),
		"flow pairs":             strings.Repeat("[a: ", half),
		"alias below its anchor": "- &a " + strings.Repeat("[", half) + strings.Repeat("]", half) + "\n- " + strings.Repeat("[", half) + "*a",
	}
	for name, doc := range docs {
		_, err := LoadFileAsYAML("t.yaml", []byte(doc))
		if !errors.Is(err, ErrMaxNestingDepth) {
			t.Errorf("%s: got error %v, want ErrMaxNestingDepth", name, err)
			continue
		}
		var line, column int
		if n, _ := fmt.Sscanf(err.Error(), "t.yaml:%d:%d: document exceeds", &line, &column); n != 2 || line == 0 || column == 0 { //nolint:errcheck // n says whether both were found
			t.Errorf("%s: error %q has no location", name, err)
		}
	}
	// The deepest allowed document is accepted.
	for _, load := range []func(string, []byte, ...Option) (Node, error){LoadFileAsYAML, LoadFileAsJSON} {
		if _, err := load("t", []byte(strings.Repeat("[", maxNestingDepth)+strings.Repeat("]", maxNestingDepth))); err != nil {
			t.Errorf("nesting of exactly the limit: %v", err)
		}
	}
}

// TestMemoryLimitWhileLoading checks that the loaders stop at the memory budget
// instead of building the whole tree: a truncated document is reported as too
// large rather than as invalid.
func TestMemoryLimitWhileLoading(t *testing.T) {
	const n = 10_000
	docs := []struct {
		name, doc string
		load      func(string, []byte, ...Option) (Node, error)
	}{
		{"items", strings.Repeat("-\n", n) + "!", LoadFileAsYAML},
		{"keys", strings.Repeat("a:\n", n) + "!", LoadFileAsYAML},
		{"flow items", "[" + strings.Repeat("0,", n), LoadFileAsYAML},
		{"flow keys", "{" + strings.Repeat("a,", n), LoadFileAsYAML},
		{"flow collections", "[" + strings.Repeat("{},[],a: ,", n), LoadFileAsYAML},
		{"anchors", "[" + strings.Repeat("&abc [],", n), LoadFileAsYAML},
		{"aliases", "- &a [1, 2, 3]\n" + strings.Repeat("- *a\n", n/2) + "!", LoadFileAsYAML},
		{"directives", "%TAG !" + strings.Repeat("x", 500*1024) + "! y\n", LoadFileAsYAML},
		{"JSON items", "[" + strings.Repeat("0,", n), LoadFileAsJSON},
		{"JSON arrays", "[" + strings.Repeat("[],", n), LoadFileAsJSON},
		{"JSON objects", "[" + strings.Repeat(`{"a":0},`, n), LoadFileAsJSON},
		{"JSON text", `["` + strings.Repeat("x", 500*1024) + `"`, LoadFileAsJSON},
	}
	limits := DefaultLimits()
	limits.MaxMemoryBytes = 500 * 1024
	for _, tc := range docs {
		_, err := tc.load("t", []byte(tc.doc), WithLimits(limits))
		if !errors.Is(err, ErrMemoryBudgetExceeded) {
			t.Errorf("%s: got error %v, want ErrMemoryBudgetExceeded", tc.name, err)
		} else if !strings.HasPrefix(err.Error(), "t:") {
			t.Errorf("%s: error %q has no location", tc.name, err)
		}
		// Without the limit, the error is the missing end of the document.
		limits := limits
		limits.MaxMemoryBytes = 0
		if _, err := tc.load("t", []byte(tc.doc), WithLimits(limits)); err == nil || errors.Is(err, ErrMemoryBudgetExceeded) {
			t.Errorf("%s: got error %v without a limit, want a syntax error", tc.name, err)
		}
	}
}

func TestByteOrderMark(t *testing.T) {
	for name, load := range map[string]func(string, []byte, ...Option) (Node, error){"JSON": LoadFileAsJSON, "YAML": LoadFileAsYAML} {
		node, err := load("t", []byte("\xef\xbb\xbf{\"a\": 1}"))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if loc := node.GetSourceLocation(); loc.Line != 1 || loc.Column != 1 {
			t.Errorf("%s: the document starts at %d:%d, want 1:1", name, loc.Line, loc.Column)
		}
	}
}
