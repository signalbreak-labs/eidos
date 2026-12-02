package transformer

import "slices"

// DidYouMean returns " Did you mean %q?" for the candidate that is spelled most
// like name, or "" when none is close. It ends the diagnostics about a name in
// generator.yaml that matches nothing.
func DidYouMean(name string, candidates []string) string {
	want := []rune(normalizeName(name))
	best, bestDistance := "", len(want)/3+1
	sorted := slices.Clone(candidates)
	slices.Sort(sorted)
	for _, candidate := range sorted {
		if d := editDistance(want, []rune(normalizeName(candidate)), bestDistance); candidate != "" && d < bestDistance {
			best, bestDistance = candidate, d
		}
	}
	if best == "" {
		return ""
	}
	return " Did you mean \"" + best + "\"?"
}

// editDistance returns how many characters have to be inserted, deleted,
// replaced or swapped with their neighbor to turn a into b, or limit when it
// takes that many or more.
func editDistance(a, b []rune, limit int) int {
	if len(a)-len(b) >= limit || len(b)-len(a) >= limit {
		return limit
	}
	var previous []int
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(a); i++ {
		next := make([]int, len(b)+1)
		next[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			next[j] = min(row[j]+1, next[j-1]+1, row[j-1]+cost)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				next[j] = min(next[j], previous[j-2]+1)
			}
		}
		previous, row = row, next
	}
	return min(row[len(b)], limit)
}
