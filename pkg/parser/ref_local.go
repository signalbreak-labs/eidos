package parser

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// pointerLookup finds the value of a mapping key while a JSON Pointer is
// followed.
type pointerLookup func(m *MapNode, key string) (Node, bool)

// resolveLocalRef resolves a same-document "#/..." reference against the raw
// document root. It returns the node the pointer targets together with the
// pointer's decoded tokens; the node is nil when resolution fails, and the
// diagnostic then carries the location of the reference (refLoc).
//
// It resolves exactly the pointer given and does not follow a $ref met along
// the way or at the target. Callers that walk resolved subtrees must guard
// against cyclic references themselves. Token positions reported in
// "Unresolvable $ref" diagnostics are 1-based.
func resolveLocalRef(root Node, ref string, refLoc SourceLocation, lookup pointerLookup) (Node, []string, []Diagnostic) {
	if root == nil {
		return nil, nil, referenceDiagnostic(refLoc, "Unresolvable $ref", "Cannot resolve $ref against nil document.")
	}
	if !strings.HasPrefix(ref, "#") {
		return nil, nil, referenceDiagnostic(refLoc, "Non-local $ref",
			fmt.Sprintf("Only local JSON Pointer $ref values are supported, got %q.", ref))
	}
	tokens, err := parseFragmentPointer(ref[1:])
	if err != nil {
		return nil, nil, referenceDiagnostic(refLoc, "Invalid JSON Pointer", err.Error())
	}
	unresolvable := func(format string, args ...any) (Node, []string, []Diagnostic) {
		return nil, tokens, referenceDiagnostic(refLoc, "Unresolvable $ref", fmt.Sprintf(format, args...))
	}
	node := root
	for i, token := range tokens {
		switch n := node.(type) {
		case *MapNode:
			next, ok := lookup(n, token)
			if !ok {
				return unresolvable("Could not resolve token %q at position %d in %q.", token, i+1, ref)
			}
			node = next
		case *SequenceNode:
			idx, ok := pointerIndex(token)
			if !ok {
				return unresolvable("Expected array index at position %d in %q, got %q.", i+1, ref, token)
			}
			if idx >= len(n.Items) {
				return unresolvable("Array index %d out of bounds at position %d in %q.", idx, i+1, ref)
			}
			node = n.Items[idx]
		default:
			return unresolvable("Cannot traverse into %s at token %q (position %d) in %q.", describeKind(node), token, i+1, ref)
		}
	}
	return node, tokens, nil
}

// lookupMapEntry is the pointerLookup that scans the mapping's entries.
func lookupMapEntry(m *MapNode, key string) (Node, bool) {
	e := mapEntry(m, key)
	if e == nil {
		return nil, false
	}
	return e.Value, true
}

// pointerIndex parses an RFC 6901 array index: "0", or digits without a
// leading zero.
func pointerIndex(token string) (int, bool) {
	if token == "" || (len(token) > 1 && token[0] == '0') || strings.Trim(token, "0123456789") != "" {
		return 0, false
	}
	idx, err := strconv.Atoi(token)
	return idx, err == nil
}

// mapEntry returns the entry for key, matching the converters' view of the
// mapping: the last duplicate wins, and a non-string YAML key (an unquoted 200
// response code) is known by its source text.
func mapEntry(m *MapNode, key string) *MapEntry {
	for i := len(m.Entries) - 1; i >= 0; i-- {
		if m.Entries[i].Key != nil && keyString(m.Entries[i].Key) == key {
			return &m.Entries[i]
		}
	}
	return nil
}

// parseFragmentPointer parses a $ref's URI fragment (without the '#') as a JSON
// Pointer. A fragment is percent-encoded (RFC 6901 section 6), so escapes such
// as %20 or %7B are decoded before the pointer is split. A '%' that does not
// start a valid escape is kept as written: such documents use the literal key.
func parseFragmentPointer(fragment string) ([]string, error) {
	pointer := fragment
	if decoded, err := url.PathUnescape(fragment); err == nil {
		pointer = decoded
	}
	if pointer != "" && pointer[0] != '/' {
		return nil, fmt.Errorf("%q names an anchor; $anchor references are not supported, use a JSON Pointer such as \"#/components/schemas/Name\" instead", "#"+fragment)
	}
	return parsePointerTokens(pointer)
}

// encodePointer renders decoded tokens as a canonical "#/..." pointer, so two
// spellings of the same location compare equal.
func encodePointer(tokens []string) string {
	var sb strings.Builder
	sb.WriteByte('#')
	for _, token := range tokens {
		sb.WriteByte('/')
		sb.WriteString(strings.ReplaceAll(strings.ReplaceAll(token, "~", "~0"), "/", "~1"))
	}
	return sb.String()
}

// parsePointerTokens splits a JSON Pointer (without the leading '#') into its
// decoded tokens. Per RFC 6901, '~' is encoded as '~0' and '/' as '~1'. An
// empty pointer returns nil tokens (the whole document). A non-empty pointer
// must start with '/'.
func parsePointerTokens(pointer string) ([]string, error) {
	if pointer == "" {
		return nil, nil
	}
	if pointer[0] != '/' {
		return nil, fmt.Errorf("JSON Pointer must be empty or start with '/', got %q", pointer)
	}

	raw := strings.Split(pointer[1:], "/")
	tokens := make([]string, len(raw))
	for i, r := range raw {
		decoded, err := decodePointerToken(r)
		if err != nil {
			return nil, err
		}
		tokens[i] = decoded
	}
	return tokens, nil
}

// decodePointerToken unescapes a single JSON Pointer token. It rejects
// malformed '~' escapes.
func decodePointerToken(token string) (string, error) {
	var sb strings.Builder
	for i := 0; i < len(token); i++ {
		if token[i] != '~' {
			sb.WriteByte(token[i])
			continue
		}
		if i+1 >= len(token) {
			return "", fmt.Errorf("invalid JSON Pointer escape at end of token %q", token)
		}
		switch token[i+1] {
		case '0':
			sb.WriteByte('~')
		case '1':
			sb.WriteByte('/')
		default:
			return "", fmt.Errorf("invalid JSON Pointer escape %q in token %q", "~"+string(token[i+1]), token)
		}
		i++
	}
	return sb.String(), nil
}
