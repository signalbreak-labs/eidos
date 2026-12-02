package transformer

import (
	"fmt"
	"slices"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/parser"
)

// FilterResult holds the outcome of applying a ResourceGenerationConfig to a
// set of construct names.
type FilterResult struct {
	// Included is the ordered list of names that passed the filter.
	Included []string
	// Packages maps each included name to its target sub-package. An empty
	// string means the root internal/provider package.
	Packages map[string]string
}

// specOperation is an operation of a spec, in the place that holds it.
type specOperation struct {
	path, method string
	slot         **parser.Operation
}

// names returns the names that skip and include patterns are matched against:
// the operationId, if there is one, and "METHOD /path".
func (o specOperation) names() []string {
	names := []string{o.method + " " + o.path}
	if id := strings.TrimSpace((*o.slot).OperationID); id != "" {
		names = append(names, id)
	}
	return names
}

func (o specOperation) matches(pattern string) bool {
	return slices.ContainsFunc(o.names(), func(name string) bool { return MatchName(pattern, name) })
}

// operationsOf returns the operations of a spec, sorted by path.
func operationsOf(spec *parser.Spec) []specOperation {
	var out []specOperation
	for _, path := range sortedKeys(spec.Paths) {
		pi := spec.Paths[path]
		if pi == nil {
			continue
		}
		for _, op := range []specOperation{
			{path, "GET", &pi.Get}, {path, "PUT", &pi.Put}, {path, "POST", &pi.Post},
			{path, "DELETE", &pi.Delete}, {path, "PATCH", &pi.Patch},
			{path, "OPTIONS", &pi.Options}, {path, "HEAD", &pi.Head}, {path, "TRACE", &pi.Trace},
		} {
			if *op.slot != nil {
				out = append(out, op)
			}
		}
	}
	return out
}

// FilterSpecOperations removes the operations that match a skip pattern, and,
// if there are include patterns, those that match none of them. A pattern
// matches an operation by its operationId or as "METHOD /path", so operations
// without an operationId are filtered like all others. Paths left with no
// operations are removed. The spec is mutated in place; callers must compute
// the path-operation map after filtering so CRUD grouping and the per-operation
// pass both see the filtered set. Returns the number of operations dropped.
func FilterSpecOperations(spec *parser.Spec, skip, include []string) int {
	if spec == nil || (len(skip) == 0 && len(include) == 0) {
		return 0
	}
	// Several paths can share one path item, but are filtered on their own.
	for path, pi := range spec.Paths {
		if pi != nil {
			own := *pi
			spec.Paths[path] = &own
		}
	}
	operations := operationsOf(spec)
	kept := make(map[string]bool, len(spec.Paths))
	dropped := 0
	for _, op := range operations {
		excluded := slices.ContainsFunc(skip, op.matches) || len(include) > 0 && !slices.ContainsFunc(include, op.matches)
		if excluded {
			dropped++
			*op.slot = nil
			continue
		}
		kept[op.path] = true
	}
	for path, pi := range spec.Paths {
		if pi != nil && !kept[path] {
			delete(spec.Paths, path)
		}
	}
	return dropped
}

// UnmatchedPatterns returns the patterns that match no operation of the spec,
// each followed by a hint at the operation that it probably means.
func UnmatchedPatterns(spec *parser.Spec, patterns []string) []string {
	if spec == nil || len(patterns) == 0 {
		return nil
	}
	operations := operationsOf(spec)
	var names []string
	for _, op := range operations {
		names = append(names, op.names()...)
	}
	var unmatched []string
	for _, pattern := range patterns {
		if !slices.ContainsFunc(operations, func(op specOperation) bool { return op.matches(pattern) }) {
			unmatched = append(unmatched, fmt.Sprintf("%q matches no operation.%s", pattern, DidYouMean(pattern, names)))
		}
	}
	return unmatched
}

// MatchName reports whether name matches pattern using glob-style wildcards.
// It supports '*' (zero or more characters) and '?' (exactly one character).
// All other characters are matched literally and the comparison is
// case-sensitive.
func MatchName(pattern, name string) bool {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return name == ""
	}
	return matchRunes([]rune(pattern), []rune(name))
}

// matchRunes implements glob matching with '*' (any run, including empty) and
// '?' (single rune). It uses the iterative star-backtracking algorithm
// (O(len(pattern)*len(name)) time, O(1) space) rather than the recursive
// backtracking approach, which is exponential on pathological patterns such as
// "*a*a*a*a*a*b" against a long non-matching name. Patterns come from
// the user's own generator.yaml, so this is self-DoS only, but the iterative
// form avoids the worst case without changing matching semantics.
func matchRunes(pattern, name []rune) bool {
	pi, ni := 0, 0
	star, match := -1, 0
	for ni < len(name) {
		switch {
		case pi < len(pattern) && (pattern[pi] == '?' || pattern[pi] == name[ni]):
			pi++
			ni++
		case pi < len(pattern) && pattern[pi] == '*':
			star = pi
			match = ni
			pi++
		case star != -1:
			// Backtrack: let the most recent '*' consume one more rune and retry.
			pi = star + 1
			match++
			ni = match
		default:
			return false
		}
	}
	// Consume any trailing '*' that can match the empty tail of the name.
	for pi < len(pattern) && pattern[pi] == '*' {
		pi++
	}
	return pi == len(pattern)
}
