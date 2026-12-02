package parser

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// yamlReferenceValue converts a yaml.v3 node tree into the value that the in-house
// parser should produce for the same document. yaml.v3 provides the structure
// and the scalar text, with anchors, merge keys and tags; scalar types are
// those of the YAML 1.2 core schema rather than yaml.v3's YAML 1.1 ones. ok is
// false for documents that the in-house parser rejects on purpose.
func yamlReferenceValue(n *yaml.Node, depth int) (value any, ok bool) {
	if depth > 100 {
		return nil, false
	}
	switch n.Kind {
	case yaml.DocumentNode:
		return yamlReferenceValue(n.Content[0], depth)
	case yaml.AliasNode:
		return yamlReferenceValue(n.Alias, depth+1)
	case yaml.SequenceNode:
		if n.Style&yaml.TaggedStyle != 0 && n.Tag != "!!seq" {
			return nil, false
		}
		out := []any{}
		for _, item := range n.Content {
			v, ok := yamlReferenceValue(item, depth+1)
			if !ok {
				return nil, false
			}
			out = append(out, v)
		}
		return out, true
	case yaml.MappingNode:
		if n.Style&yaml.TaggedStyle != 0 && n.Tag != "!!map" {
			return nil, false
		}
		return referenceMapping(n, depth)
	case yaml.ScalarNode:
		return referenceScalar(n)
	}
	return nil, false
}

func referenceMapping(n *yaml.Node, depth int) (any, bool) {
	own, merged := map[string]any{}, map[string]any{}
	for i := 0; i < len(n.Content); i += 2 {
		key := n.Content[i]
		for key.Kind == yaml.AliasNode {
			key = key.Alias
		}
		value, ok := yamlReferenceValue(n.Content[i+1], depth+1)
		if !ok {
			return nil, false
		}
		if n.Content[i].Kind == yaml.ScalarNode && key.Tag == "!!merge" {
			sources, isList := value.([]any)
			if !isList {
				sources = []any{value}
			}
			for _, s := range sources {
				source, ok := s.(map[string]any)
				if !ok {
					return nil, false
				}
				for k, v := range source {
					if _, exists := merged[k]; !exists {
						merged[k] = v
					}
				}
			}
			continue
		}
		// An empty key is only distinguishable from a quoted one by its style.
		if key.Kind != yaml.ScalarNode || key.Value == "" && key.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle) == 0 {
			return nil, false
		}
		own[key.Value] = value
	}
	for k, v := range own {
		merged[k] = v
	}
	return merged, true
}

func referenceScalar(n *yaml.Node) (any, bool) {
	tag := ""
	if n.Style&yaml.TaggedStyle != 0 {
		tag = n.Tag
	} else if n.Style&^yaml.FlowStyle == 0 {
		tag = "plain"
	}
	core := referenceCoreValue(n.Value)
	switch tag {
	case "", "!!str", "!!timestamp":
		return n.Value, true
	case "plain":
		return core, true
	case "!!null":
		return nil, core == nil
	case "!!bool":
		_, ok := core.(bool)
		return core, ok
	}
	return nil, false // !!int and !!float are covered by TestYAMLTags.
}

// referenceCoreValue is a deliberately naive implementation of the YAML 1.2
// core schema, with numbers as exact rationals.
func referenceCoreValue(s string) any {
	switch s {
	case "", "~", "null", "Null", "NULL":
		return nil
	case "true", "True", "TRUE":
		return true
	case "false", "False", "FALSE":
		return false
	}
	if coreHex.MatchString(s) || coreDecimal.MatchString(s) {
		return canonicalNumber(s)
	}
	return s
}

// canonicalNumber returns a comparable form of a number literal: its exact
// value, or its text if that is too large to expand.
func canonicalNumber(s string) any {
	if i := strings.IndexAny(s, "eE"); len(s) > 400 || i >= 0 && !strings.HasPrefix(s, "0x") && len(s)-i > 5 {
		return "large number"
	}
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0o") {
		n, ok := new(big.Int).SetString(s, 0)
		if !ok {
			return s
		}
		if !n.IsUint64() {
			return s
		}
		return "number " + n.String()
	}
	r, ok := new(big.Rat).SetString(strings.TrimPrefix(s, "+"))
	if !ok {
		return "unparsed number " + s
	}
	return "number " + r.RatString()
}

// nodeValue converts a parsed tree into the form yamlReferenceValue returns.
func nodeValue(t testing.TB, n Node) any {
	t.Helper()
	switch v := n.(type) {
	case *MapNode:
		out := make(map[string]any, len(v.Entries))
		for _, e := range v.Entries {
			key, ok := e.Key.Value.(string)
			if !ok {
				t.Fatalf("mapping key at %d:%d is a %T, not a string", e.Key.Line, e.Key.Column, e.Key.Value)
			}
			out[key] = nodeValue(t, e.Value)
		}
		return out
	case *SequenceNode:
		out := make([]any, 0, len(v.Items))
		for _, item := range v.Items {
			out = append(out, nodeValue(t, item))
		}
		return out
	case *ScalarNode:
		switch value := v.Value.(type) {
		case nil, bool, string:
			return value
		case int64, uint64:
			return canonicalNumber(fmt.Sprint(value))
		case json.Number:
			return canonicalNumber(value.String())
		case float64:
			if math.IsInf(value, 0) || math.IsNaN(value) {
				t.Fatalf("scalar %q has the non-finite value %v", v.Raw, value)
			}
			number, ok := jsonNumberLiteral(v.Raw)
			if !ok {
				t.Fatalf("number %v has the raw text %q", value, v.Raw)
			}
			return canonicalNumber(number)
		default:
			t.Fatalf("unexpected scalar value type %T", value)
		}
	}
	t.Fatalf("unexpected node type %T", n)
	return nil
}

func loadReference(doc []byte) (value any, accepted bool, err error) {
	// yaml.v3 panics on some malformed input.
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	var root yaml.Node
	decoder := yaml.NewDecoder(bytes.NewReader(doc))
	if err := decoder.Decode(&root); err != nil {
		return nil, false, err
	}
	var next yaml.Node
	if root.Kind == 0 || !errors.Is(decoder.Decode(&next), io.EOF) {
		return nil, false, nil
	}
	value, accepted = yamlReferenceValue(&root, 0)
	return value, accepted, nil
}

// knownDifferences match documents that yaml.v3, which implements YAML 1.1,
// reads differently by design or by mistake.
var knownDifferences = []*regexp.Regexp{
	// A ":" directly before a flow indicator is a separator in YAML 1.2.
	regexp.MustCompile(`:[],[{}]`),
	// "?" is always an indicator in yaml.v3's flow collections.
	regexp.MustCompile(`\S\?|\?\S`),
	// The tag "!" makes an empty scalar a string, but yaml.v3 ignores it there.
	regexp.MustCompile(`!(\s|[],}]|$)`),
	// Anchor names are only limited to word characters in YAML 1.1.
	regexp.MustCompile(`[&*][\w-]*[^\w\s\[\]{},-]`),
	// yaml.v3 does not read a block scalar without indentation, which is only
	// possible at the root.
	regexp.MustCompile(`(?m)^(---)?\s*([&!]\S*\s+)*[|>]`),
	// NEL, LS and PS are line breaks in YAML 1.1, and a BOM is white space.
	regexp.MustCompile(`[\x{85}\x{2028}\x{2029}\x{FEFF}]`),
}

func hasKnownDifference(doc string) bool {
	for _, re := range knownDifferences {
		if re.MatchString(doc) {
			return true
		}
	}
	return false
}

func TestYAMLMatchesReferenceOnSpecs(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "test", "specs", "*"))
	if dir := os.Getenv("EIDOS_REFERENCE_SPECS"); dir != "" {
		files, err = filepath.Glob(filepath.Join(dir, "*"))
	}
	if err != nil || len(files) == 0 {
		t.Fatalf("no reference specs found (err: %v)", err)
	}
	for _, file := range files {
		doc, err := os.ReadFile(file) //nolint:gosec // G703: the person who runs the test chooses the directory
		if err != nil {
			continue // a directory
		}
		want, accepted, err := loadReference(doc)
		if err != nil || !accepted {
			t.Errorf("%s: yaml.v3 cannot read it: %v", file, err)
			continue
		}
		node, err := LoadFileAsYAML(file, doc)
		if err != nil {
			t.Errorf("LoadFileAsYAML: %v", err)
			continue
		}
		if got := nodeValue(t, node); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: the parsed document differs from yaml.v3's at %s", file, firstDifference("$", got, want))
		}
	}
}

// firstDifference returns the path and values of a difference between a and b.
func firstDifference(path string, got, want any) string {
	switch g := got.(type) {
	case map[string]any:
		if w, ok := want.(map[string]any); ok && len(g) == len(w) {
			for k := range g {
				if !reflect.DeepEqual(g[k], w[k]) {
					return firstDifference(path+"."+k, g[k], w[k])
				}
			}
		}
	case []any:
		if w, ok := want.([]any); ok && len(g) == len(w) {
			for i := range g {
				if !reflect.DeepEqual(g[i], w[i]) {
					return firstDifference(fmt.Sprintf("%s[%d]", path, i), g[i], w[i])
				}
			}
		}
	}
	return fmt.Sprintf("%s:\n got  %s\n want %s", path, abbreviate(fmt.Sprintf("%#v", got)), abbreviate(fmt.Sprintf("%#v", want)))
}

var (
	coreHex     = regexp.MustCompile(`^(0o[0-7]+|0x[0-9a-fA-F]+)$`)
	coreDecimal = regexp.MustCompile(`^[-+]?(\.\d+|\d+(\.\d*)?)([eE][-+]?\d+)?$`)
)

// FuzzYAMLMatchesReference checks that the parser never panics, that its nodes
// are well-formed, and that it agrees with yaml.v3 on every document that both
// accept.
func FuzzYAMLMatchesReference(f *testing.F) {
	for _, tc := range yamlDocuments {
		f.Add([]byte(tc.doc))
	}
	files, err := filepath.Glob(filepath.Join("..", "..", "test", "specs", "*.yaml"))
	if err != nil {
		f.Fatal(err)
	}
	for _, file := range files {
		if doc, err := os.ReadFile(file); err == nil && len(doc) < 4096 {
			f.Add(doc)
		}
	}
	f.Fuzz(func(t *testing.T, doc []byte) {
		checkAgainstReference(t, doc)
	})
}

// FuzzJSONMatchesReference checks that the JSON parser never panics, and that
// it accepts exactly the documents that encoding/json accepts, with the same
// result.
func FuzzJSONMatchesReference(f *testing.F) {
	for _, tc := range yamlDocuments {
		f.Add([]byte(tc.want))
	}
	for _, doc := range []string{` [1e400, -0.5E+7, 01] `, `{"a":"\u00e9\ud83d\ude00\ud83d\\","a":{}}`, "[\"\t\"]", "\xef\xbb\xbf1"} {
		f.Add([]byte(doc))
	}
	f.Fuzz(func(t *testing.T, doc []byte) {
		node, err := LoadFileAsJSON("t.json", doc)
		// encoding/json replaces invalid UTF-8 and does not accept a BOM; its
		// nesting limit is higher.
		trimmed := bytes.TrimPrefix(doc, []byte("\xef\xbb\xbf"))
		if !utf8.Valid(doc) || errors.Is(err, ErrMaxNestingDepth) || bytes.HasPrefix(doc, []byte("\xfe\xff")) {
			return
		}
		decoder := json.NewDecoder(bytes.NewReader(trimmed))
		decoder.UseNumber()
		var want any
		valid := json.Valid(trimmed)
		if valid {
			if err := decoder.Decode(&want); err != nil {
				t.Fatalf("encoding/json: %v", err)
			}
		}
		if (err == nil) != valid {
			t.Fatalf("%q: got error %v, but encoding/json says valid = %t", doc, err, valid)
		}
		if err != nil {
			return
		}
		got := nodeValue(t, node)
		if want = canonicalJSON(want); !reflect.DeepEqual(got, want) {
			t.Errorf("%q differs from encoding/json at %s", doc, firstDifference("$", got, want))
		}
	})
}

// canonicalJSON converts the numbers in v, which was decoded by encoding/json,
// into the form that nodeValue returns.
func canonicalJSON(v any) any {
	switch v := v.(type) {
	case json.Number:
		return canonicalNumber(v.String())
	case []any:
		for i := range v {
			v[i] = canonicalJSON(v[i])
		}
	case map[string]any:
		for k := range v {
			v[k] = canonicalJSON(v[k])
		}
	}
	return v
}
