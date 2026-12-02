package generator

import (
	"regexp/syntax"
	"strings"
	"unicode"

	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// maxPatternExample is the length up to which strings are built from a pattern.
const maxPatternExample = 4096

// patternExamples returns up to n different strings that match the pattern of s
// and have a suitable length. It builds them from the parsed pattern, with more
// and more repetitions, and with other choices where the pattern has any. It
// checks them, because conditions such as \b are ignored when building them.
func patternExamples(s ir.SchemaIR, n int) []string {
	parsed, err := syntax.Parse(s.Pattern, syntax.Perl)
	if err != nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	repetitions := make([]int, 0, 66)
	for i := range 65 {
		repetitions = append(repetitions, i)
	}
	if s.MinLength != nil && *s.MinLength > 65 {
		repetitions = append(repetitions, *s.MinLength)
	}
	for _, repeat := range repetitions {
		for choice := range 4 * (n + 1) {
			g := patternExample{repeat: repeat, choice: choice}
			if !g.write(parsed) {
				continue
			}
			// A pattern that is not anchored also matches in a longer string.
			for _, v := range []string{g.text.String(), adjustStringLength(g.text.String(), s.MinLength, s.MaxLength)} {
				if len(out) < n && !seen[v] && stringAllowed(s, v) {
					out = append(out, v)
				}
				seen[v] = true
			}
			if len(out) == n {
				return out
			}
		}
	}
	return out
}

// patternExample is a string that is being built from a pattern.
type patternExample struct {
	text strings.Builder
	// repeat is the number of optional repetitions.
	repeat int
	// choice has the decisions to make: the next one is its remainder.
	choice int
}

// next decides between n options.
func (g *patternExample) next(n int) int {
	i := g.choice % n
	g.choice /= n
	return i
}

// write appends a string that matches re. It reports false if there is none, or
// if it is too long.
func (g *patternExample) write(re *syntax.Regexp) bool {
	if g.text.Len() > maxPatternExample {
		return false
	}
	switch re.Op {
	case syntax.OpNoMatch:
		return false
	case syntax.OpLiteral:
		for _, r := range re.Rune {
			g.text.WriteRune(r)
		}
	case syntax.OpCharClass:
		options := readableRunes(re.Rune)
		if len(options) == 0 {
			return false
		}
		g.text.WriteRune(options[g.next(len(options))])
	case syntax.OpAnyChar, syntax.OpAnyCharNotNL:
		g.text.WriteByte("abcdefghijklmnopqrstuvwxyz"[g.next(26)])
	case syntax.OpCapture:
		return g.write(re.Sub[0])
	case syntax.OpConcat:
		for _, sub := range re.Sub {
			if !g.write(sub) {
				return false
			}
		}
	case syntax.OpAlternate:
		return g.write(re.Sub[g.next(len(re.Sub))])
	case syntax.OpStar:
		return g.times(re.Sub[0], g.repeat)
	case syntax.OpPlus:
		return g.times(re.Sub[0], 1+g.repeat)
	case syntax.OpQuest:
		return g.times(re.Sub[0], min(g.repeat, 1))
	case syntax.OpRepeat:
		count := re.Min + g.repeat
		if re.Max >= 0 {
			count = min(count, re.Max)
		}
		return g.times(re.Sub[0], count)
	default:
		// Positions, such as ^ and \b, have no text.
	}
	return true
}

func (g *patternExample) times(re *syntax.Regexp, count int) bool {
	for range count {
		if !g.write(re) {
			return false
		}
	}
	return true
}

// readableRunes returns some characters of a class, which is a list of ranges:
// its letters and digits, or else its first printable ones.
func readableRunes(ranges []rune) []rune {
	const limit = 26
	var out []rune
	add := func(lo, hi rune) {
		for i := 0; i+1 < len(ranges); i += 2 {
			for r := max(lo, ranges[i]); r <= min(hi, ranges[i+1]) && len(out) < limit; r++ {
				if unicode.IsPrint(r) {
					out = append(out, r)
				}
			}
		}
	}
	add('a', 'z')
	add('A', 'Z')
	add('0', '9')
	if len(out) == 0 {
		add(' ', unicode.MaxRune)
	}
	return out
}
