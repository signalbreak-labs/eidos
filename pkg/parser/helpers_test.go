package parser

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
)

// TestScalarStringMap exercises the shipped v30Converter.scalarStringMap
// helper (which forEachEntry + nodeString underpin) rather than a test-only
// duplicate. The prior test defined its own nodeStringMap and asserted nothing
// about shipped code.
func TestScalarStringMap(t *testing.T) {
	c := &v30Converter{version: Version3_0, budget: NewBudget(DefaultLimits())}
	m := &MapNode{
		Entries: []MapEntry{
			{Key: &ScalarNode{Value: "a"}, Value: &ScalarNode{Value: "one"}},
			// A non-string value must be omitted from the map and emit a warning.
			{Key: &ScalarNode{Value: "b"}, Value: &ScalarNode{Value: 2}},
			// A non-string key (integer) is passed through via its raw source
			// text, matching the v2 keyString behavior.
			{Key: &ScalarNode{Value: 3, Raw: "3"}, Value: &ScalarNode{Value: "three"}},
			// A non-string key with no raw text is skipped.
			{Key: &ScalarNode{Value: 4}, Value: &ScalarNode{Value: "four"}},
		},
	}
	got := c.scalarStringMap(m, "test")
	want := map[string]string{"a": "one", "3": "three"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("scalarStringMap() = %v, want %v", got, want)
	}
	if len(c.diags) == 0 {
		t.Errorf("expected a type-mismatch warning for the non-string value, got none")
	}
}

func TestNumberInt64(t *testing.T) {
	cases := []struct {
		number json.Number
		want   int64
		ok     bool
	}{
		{"9223372036854775807", math.MaxInt64, true},
		{"-9223372036854775808", math.MinInt64, true},
		{"9223372036854775808", 0, false},
		{"9223372036854775807.0", math.MaxInt64, true},
		{"5.0", 5, true},
		{"1.5e1", 15, true},
		{"50e-1", 5, true},
		{"0e999999999999", 0, false},
		{"1e1000000000", 0, false},
		{"2.5", 0, false},
		{"NaN", 0, false},
		{"0x1.8p1", 0, false},
		{"1/2.", 0, false},
	}
	for _, tc := range cases {
		if got, ok := NumberInt64(tc.number); got != tc.want || ok != tc.ok {
			t.Errorf("NumberInt64(%s) = %d, %t, want %d, %t", tc.number, got, ok, tc.want, tc.ok)
		}
	}
}

// convertTestSchema converts schema, which is YAML flow style or JSON, with the
// converter for the given version.
func convertTestSchema(t *testing.T, version Version, schema string) (*Schema, []Diagnostic) {
	t.Helper()
	header, convert := "swagger: '2.0'\ndefinitions:", ConvertV2
	switch version {
	case Version3_0:
		header, convert = "openapi: 3.0.3\ncomponents:\n  schemas:", ConvertV30
	case Version3_1:
		header, convert = "openapi: 3.1.0\ncomponents:\n  schemas:", ConvertV31
	}
	root, err := LoadFileAsYAML("t.yaml", []byte(header+"\n    Test: "+schema+"\ninfo: {title: T, version: 1}\npaths: {}\n"))
	if err != nil {
		t.Fatal(err)
	}
	spec, diags, err := convert(root)
	if err != nil {
		t.Fatal(err)
	}
	return spec.Components.Schemas["Test"], diags
}

func TestNumericConstraints(t *testing.T) {
	for _, version := range []Version{Version2_0, Version3_0, Version3_1} {
		number := func(value string) any {
			t.Helper()
			s, diags := convertTestSchema(t, version, "{maximum: "+value+", minimum: "+value+", multipleOf: "+value+", exclusiveMaximum: "+value+", exclusiveMinimum: "+value+"}")
			if s.Maximum == nil {
				if len(diags) != 5 || s.Minimum != nil || s.MultipleOf != nil || s.ExclusiveMaximum != nil || s.ExclusiveMinimum != nil {
					t.Errorf("%s: %s must be dropped everywhere with 5 warnings, got %v", version, value, diags)
				}
				return nil
			}
			if len(diags) != 0 || *s.Minimum != *s.Maximum || *s.MultipleOf != *s.Maximum || s.ExclusiveMaximum != *s.Maximum || s.ExclusiveMinimum != *s.Maximum {
				t.Errorf("%s: %s is not read the same everywhere: %+v %v", version, value, s, diags)
			}
			return s.Maximum.String()
		}
		for value, want := range map[string]any{
			"9223372036854775807":    "9223372036854775807",
			"18446744073709551615":   "18446744073709551615",
			"-99999999999999999999":  "-99999999999999999999",
			"9007199254740993":       "9007199254740993",
			"0.12345678901234567890": "0.12345678901234567890",
			"100.0":                  "100",
			"1e3":                    "1000",
			"+.5":                    "0.5",
			"0x10":                   "16",
			"1e400":                  "1e400",
			"'5'":                    nil,
			"Infinity":               nil,
			"-.inf":                  nil,
			"NaN":                    nil,
			"[]":                     nil,
		} {
			if got := number(value); got != want {
				t.Errorf("%s: %s = %v, want %v", version, value, got, want)
			}
		}
	}
}

func TestSizeConstraints(t *testing.T) {
	for version, keywords := range map[Version][]string{
		Version2_0: {"maxLength", "minLength", "maxItems", "minItems", "maxProperties", "minProperties"},
		Version3_1: {"maxLength", "minLength", "maxItems", "minItems", "maxProperties", "minProperties", "maxContains", "minContains"},
	} {
		for value, want := range map[string]int{
			"0": 0, "5.0": 5, "9223372036854775807": math.MaxInt64,
			"1e30": -1, "18446744073709551615": -1, "2.9": -1, "-1": -1, "'5'": -1, "Inf": -1, "true": -1, "null": -1,
		} {
			members := make([]string, 0, len(keywords))
			for _, keyword := range keywords {
				members = append(members, keyword+": "+value)
			}
			s, diags := convertTestSchema(t, version, "{"+strings.Join(members, ", ")+"}")
			wantDiags := 0
			if want < 0 {
				wantDiags = len(keywords)
			}
			if len(diags) != wantDiags {
				t.Errorf("%s: %s: got diagnostics %v, want %d", version, value, diags, wantDiags)
			}
			got := []*int{s.MaxLength, s.MinLength, s.MaxItems, s.MinItems, s.MaxProperties, s.MinProperties, s.MaxContains, s.MinContains}
			for i, bound := range got[:len(keywords)] {
				if (bound == nil) != (want < 0) || bound != nil && *bound != want {
					t.Errorf("%s: %s: %s has a wrong value", version, keywords[i], value)
				}
			}
		}
	}
}

// TestUnquotedStrings checks that a number or boolean in a string position is
// its source text, in YAML and in JSON.
func TestUnquotedStrings(t *testing.T) {
	for _, doc := range []string{
		"openapi: 3.0\ninfo: {title: 2024, version: 1.10, description: true}\npaths:\n  /x:\n    get: {operationId: 007, tags: [1e3], responses: {200: {description: 0x1F}}}\n",
		`{"openapi": 3.0, "info": {"title": 2024, "version": 1.10, "description": true}, "paths": {"/x": {"get": {"operationId": 7, "tags": [1e3], "responses": {"200": {"description": "0x1F"}}}}}}`,
	} {
		root, err := LoadFileAsYAML("t.yaml", []byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		version, diags := DetectVersion(root)
		spec, convertDiags, err := ConvertV30(root)
		if err != nil {
			t.Fatal(err)
		}
		diags = append(append(diags, convertDiags...), Validate(root, spec, version)...)
		if version != Version3_0 || len(diags) != 0 {
			t.Errorf("got version %q and diagnostics %v", version, diags)
		}
		op := spec.Paths["/x"].Get
		got := []string{spec.OpenAPI, spec.Info.Title, spec.Info.Version, spec.Info.Description, strings.TrimLeft(op.OperationID, "0"), op.Tags[0], op.Responses["200"].Description}
		if want := []string{"3.0", "2024", "1.10", "true", "7", "1e3", "0x1F"}; !reflect.DeepEqual(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestStringSchemaValues(t *testing.T) {
	for _, version := range []Version{Version2_0, Version3_0, Version3_1} {
		s, diags := convertTestSchema(t, version, "{type: string, enum: [1.10, 007, 1e3, off, 0x1F, true, null, v2], default: 1.10, const: 2, example: 3.0}")
		if len(diags) != 0 {
			t.Errorf("%s: unexpected diagnostics %v", version, diags)
		}
		got := []any{s.Enum, s.Default, s.Const, s.Example}
		want := []any{[]any{"1.10", "007", "1e3", "off", "0x1F", "true", nil, "v2"}, "1.10", "2", "3.0"}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %#v, want %#v", version, got, want)
		}

		s, _ = convertTestSchema(t, version, "{type: integer, enum: [1, 18446744073709551615], default: 9007199254740993}")
		got = []any{s.Enum, s.Default}
		want = []any{[]any{int64(1), uint64(math.MaxUint64)}, int64(9007199254740993)}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %#v, want %#v", version, got, want)
		}
	}

	s, _ := convertTestSchema(t, Version3_1, `{type: object, properties: {a: {type: [string, "null"]}, b: {type: [string, number]}, c: {type: array, items: {type: string}}}, additionalProperties: {type: string}, default: {a: 1.0, b: 1.0, c: [1.0], d: 1.0, e: null}}`)
	want := map[string]any{"a": "1.0", "b": 1.0, "c": []any{"1.0"}, "d": "1.0", "e": nil}
	if !reflect.DeepEqual(s.Default, want) {
		t.Errorf("got %#v, want %#v", s.Default, want)
	}
}

// TestProgrammaticNodes checks trees that the lexer does not produce: a missing
// key is skipped, and every lookup agrees on keys that are not strings.
func TestProgrammaticNodes(t *testing.T) {
	ok := &MapNode{Entries: []MapEntry{{Key: &ScalarNode{Value: "description"}, Value: &ScalarNode{Value: "OK"}}}}
	node := &MapNode{Entries: []MapEntry{
		{Key: nil, Value: ok},
		{Key: &ScalarNode{Value: int64(200), Raw: "200"}, Value: ok},
	}}
	if findMapEntry(node, "200") == nil || findEntryValue(node, "200") == nil {
		t.Error("a numeric key is not found by its text")
	}
	var keys []string
	forEachEntry(node, func(key string, _ Node) { keys = append(keys, key) })
	if !reflect.DeepEqual(keys, []string{"200"}) {
		t.Errorf("iterating yields the keys %q", keys)
	}
	for _, convert := range []func(Node, ...ConvertOption) (*Spec, []Diagnostic, error){ConvertV2, ConvertV30, ConvertV31} {
		if _, _, err := convert(node); err != nil {
			t.Errorf("converting a tree with a missing key: %v", err)
		}
	}
}
