package parser

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
)

// ---------- generic node helpers ----------

// asString returns the string a scalar node stands for where a string is
// expected. A number or boolean is its source text, so an unquoted version such
// as 1.10 is not a float that has lost its last digit. Null is not a string.
func asString(n Node) (string, bool) {
	s, ok := n.(*ScalarNode)
	if !ok {
		return "", false
	}
	switch v := s.Value.(type) {
	case string:
		return v, true
	case nil:
		return "", false
	}
	return s.Raw, s.Raw != ""
}

func nodeString(n Node) (string, bool) {
	return asString(n)
}

func nodeBool(n Node) (bool, bool) {
	s, ok := n.(*ScalarNode)
	if !ok {
		return false, false
	}
	v, ok := s.Value.(bool)
	return v, ok
}

// nodeNumber returns the number n holds as a JSON number literal with exactly
// the value that the source has: unlike a float64, it can carry bounds such as
// 9223372036854775807. An integer that fits in an int64 has no fraction or
// exponent, so 1e3 is "1000". A string is not a number, even if it looks like
// one.
func nodeNumber(n Node) (json.Number, bool) {
	s, ok := n.(*ScalarNode)
	if !ok {
		return "", false
	}
	switch v := s.Value.(type) {
	case int64:
		return json.Number(strconv.FormatInt(v, 10)), true
	case uint64:
		return json.Number(strconv.FormatUint(v, 10)), true
	case json.Number:
		return v, true
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return "", false
		}
		literal, ok := jsonNumberLiteral(s.Raw)
		if !ok {
			literal = strconv.FormatFloat(v, 'g', -1, 64)
		}
		number := json.Number(literal)
		if i, ok := NumberInt64(number); ok {
			number = json.Number(strconv.FormatInt(i, 10))
		}
		return number, true
	}
	return "", false
}

// maxExpandedExponent bounds the exponents NumberInt64 evaluates. An int64 has
// at most 19 digits, and a number with a huge exponent is expensive to expand.
const maxExpandedExponent = 400

// NumberInt64 returns the value of a number literal if it is an integer that
// fits in an int64. The literal may have a fraction or an exponent: JSON Schema
// treats 5.0 and 5e0 as the integer 5.
func NumberInt64(n json.Number) (int64, bool) {
	text := n.String()
	if !strings.ContainsAny(text, ".eE") {
		v, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return 0, false
		}
		return v, true
	}
	if !isValidJSONNumber(text) || len(text) > maxExpandedExponent {
		return 0, false
	}
	if i := strings.IndexAny(text, "eE"); i >= 0 {
		if exp, err := strconv.Atoi(text[i+1:]); err != nil || exp > maxExpandedExponent || exp < -maxExpandedExponent {
			return 0, false
		}
	}
	r, ok := new(big.Rat).SetString(text)
	if !ok || !r.IsInt() || !r.Num().IsInt64() {
		return 0, false
	}
	return r.Num().Int64(), true
}

// nodeSize returns the value of a size keyword such as maxLength or minItems,
// which must be a non-negative integer. Converting anything else would turn it
// into a different constraint: an out-of-range float has no defined integer
// value, and rounding 2.9 allows sizes that the schema forbids.
func nodeSize(n Node) (int, bool) {
	number, ok := nodeNumber(n)
	if !ok {
		return 0, false
	}
	v, ok := NumberInt64(number)
	if !ok || v < 0 || int64(int(v)) != v {
		return 0, false
	}
	return int(v), true
}

// nodeExclusiveBound returns the value of exclusiveMinimum or exclusiveMaximum:
// a boolean in OpenAPI 2.0 and 3.0, and a json.Number in 3.1.
func nodeExclusiveBound(n Node) (any, bool) {
	if b, ok := nodeBool(n); ok {
		return b, true
	}
	number, ok := nodeNumber(n)
	if !ok {
		return nil, false
	}
	return number, true
}

// describeNode describes the kind and value of a node that has the wrong type.
func describeNode(n Node) string {
	switch v := n.(type) {
	case nil:
		return "null"
	case *MapNode:
		return "an object"
	case *SequenceNode:
		return "an array"
	case *ScalarNode:
		switch value := v.Value.(type) {
		case nil:
			return "null"
		case string:
			return fmt.Sprintf("the string %q", abbreviate(value))
		case bool:
			return fmt.Sprintf("the boolean %t", value)
		default:
			if number, ok := nodeNumber(v); ok {
				return "the number " + abbreviate(number.String())
			}
		}
	}
	return fmt.Sprintf("%T", n)
}

// describeKind is describeNode without the value. Reference diagnostics use it
// because the value may come from another file, whose content must not end up
// in logs.
func describeKind(n Node) string {
	switch v := n.(type) {
	case *MapNode, *SequenceNode:
		return describeNode(v)
	case *ScalarNode:
		switch v.Value.(type) {
		case nil:
			return "null"
		case string:
			return "a string"
		case bool:
			return "a boolean"
		default:
			return "a number"
		}
	}
	return "null"
}

// referenceString reads the value of $ref. Unlike asString it does not accept
// the source text of a number or boolean: such a value is a mistake in the spec,
// not the name of a file.
func referenceString(n Node) (string, bool) {
	s, ok := n.(*ScalarNode)
	if !ok {
		return "", false
	}
	v, ok := s.Value.(string)
	return v, ok
}

// schemaValueToNative converts a value that has to match the given schema: its
// default, enum members, const or examples. It is nodeToNative, except that a
// number or boolean where the schema only allows a string is its source text,
// as in asString. Otherwise `type: string` with `enum: [1.10, 007]` would have
// no string member.
func schemaValueToNative(n, schema Node) any {
	m, ok := schema.(*MapNode)
	if !ok {
		return nodeToNative(n)
	}
	switch v := n.(type) {
	case *ScalarNode:
		if text, ok := asString(v); ok && isStringSchema(m) {
			return text
		}
	case *SequenceNode:
		if items := findEntryValue(m, "items"); items != nil {
			out := make([]any, 0, len(v.Items))
			for _, item := range v.Items {
				out = append(out, schemaValueToNative(item, items))
			}
			return out
		}
	case *MapNode:
		properties, hasProperties := findEntryValue(m, "properties").(*MapNode)
		additional := findEntryValue(m, "additionalProperties")
		if !hasProperties && additional == nil {
			break
		}
		out := make(map[string]any, len(v.Entries))
		forEachEntry(v, func(key string, value Node) {
			schema := additional
			if hasProperties {
				if property := findMapEntry(properties, key); property != nil {
					schema = property.Value
				}
			}
			out[key] = schemaValueToNative(value, schema)
		})
		return out
	}
	return nodeToNative(n)
}

// isStringSchema reports whether the type keyword of schema allows strings and
// no other scalar that could be confused with one.
func isStringSchema(schema *MapNode) bool {
	types := []Node{findEntryValue(schema, "type")}
	if seq, ok := types[0].(*SequenceNode); ok {
		types = seq.Items
	}
	allowsString := false
	for _, n := range types {
		name, _ := schemaTypeString(n)
		canonical, _ := canonicalSchemaType(name)
		switch canonical {
		case "string":
			allowsString = true
		case "null":
		default:
			return false
		}
	}
	return allowsString
}

func nodeToNative(n Node) any {
	if n == nil {
		return nil
	}
	switch v := n.(type) {
	case *ScalarNode:
		return v.Value
	case *MapNode:
		m := make(map[string]any, len(v.Entries))
		forEachEntry(v, func(key string, value Node) {
			m[key] = nodeToNative(value)
		})
		return m
	case *SequenceNode:
		out := make([]any, 0, len(v.Items))
		for _, item := range v.Items {
			out = append(out, nodeToNative(item))
		}
		return out
	}
	return nil
}

// nodeToNativeMap converts a MapNode into map[string]any.
func nodeToNativeMap(n Node) map[string]any {
	m, ok := n.(*MapNode)
	if !ok {
		return nil
	}
	out := make(map[string]any, len(m.Entries))
	forEachEntry(m, func(key string, value Node) {
		out[key] = nodeToNative(value)
	})
	return out
}

// nodeExtensions extracts all `x-*` keys from a MapNode into a map suitable
// for populating the Extensions field on model structs.
func nodeExtensions(n Node) map[string]any {
	m, ok := n.(*MapNode)
	if !ok {
		return nil
	}
	ext := make(map[string]any)
	forEachEntry(m, func(key string, value Node) {
		if strings.HasPrefix(strings.ToLower(key), "x-") {
			ext[key] = nodeToNative(value)
		}
	})
	if len(ext) == 0 {
		return nil
	}
	return ext
}

// forEachEntry iterates over the entries of a MapNode, skipping nil keys and
// invoking fn for each key/value pair. It centralizes the boilerplate repeated
// across the converter methods.
//
// The lexer only produces string keys. In a tree built some other way, another
// scalar key stands for its raw source text, and a key that has none is skipped:
// calling fn with an empty key would silently overwrite any other keyless entry
// under "". forEachEntry has no diagnostics channel, so callers that need
// to surface malformed keys should iterate m.Entries directly.
func forEachEntry(m *MapNode, fn func(key string, value Node)) {
	for _, e := range m.Entries {
		if key, ok := entryKey(e); ok {
			fn(key, e.Value)
		}
	}
}

// entryKey returns the key of a mapping entry. Every lookup and iteration uses
// it, so that they agree on what a document contains.
func entryKey(e MapEntry) (string, bool) {
	if e.Key == nil {
		return "", false
	}
	return asString(e.Key)
}
