package transformer

import (
	"sort"
)

// sortedKeys returns the keys of m in lexicographic order. It is the
// deterministic replacement for unguarded `for k := range m` iteration, which
// yields keys in random order per run and makes downstream "sorted by name"
// output depend on map iteration seed.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
