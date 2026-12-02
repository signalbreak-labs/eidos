package transformer

import (
	"strconv"
	"strings"
	"unicode"
)

// latinLetters lists the ASCII spelling of the Latin letters with diacritics
// (and a few ligatures) that occur in European languages.
var latinLetters = func() map[rune]string {
	letters := make(map[rune]string)
	for ascii, variants := range map[string]string{
		"a": "àáâãäåāăąǎ", "c": "çćĉċč", "d": "ďđð", "e": "èéêëēĕėęěẽ", "g": "ĝğġģ", "h": "ĥħ",
		"i": "ìíîïĩīĭįıǐ", "j": "ĵ", "k": "ķ", "l": "ĺļľŀł", "n": "ñńņňŋ", "o": "òóôõöøōŏőǒ", "r": "ŕŗř",
		"s": "śŝşšș", "t": "ţťŧț", "u": "ùúûüũūŭůűųǔ", "w": "ŵ", "y": "ýÿŷ", "z": "źżž",
		"ss": "ß", "ae": "æ", "oe": "œ", "th": "þ",
	} {
		for _, r := range variants {
			letters[r] = ascii
			if upper := unicode.ToUpper(r); upper != r && letters[upper] == "" && upper > unicode.MaxASCII {
				letters[upper] = strings.ToUpper(ascii[:1]) + ascii[1:]
			}
		}
	}
	letters['İ'] = "I"
	letters['ẞ'] = "Ss"
	return letters
}()

// asciiLetters rewrites the letters of s that have an ASCII spelling: Latin
// letters with diacritics, written as one code point or with combining marks,
// and fullwidth forms. Everything else is left for asciiWord.
func asciiLetters(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r <= unicode.MaxASCII:
			b.WriteRune(r)
		case r >= '̀' && r <= 'ͯ': // combining diacritical marks
		case r >= '！' && r <= '～': // fullwidth forms, in ASCII order
			b.WriteRune(r - '！' + '!')
		case latinLetters[r] != "":
			b.WriteString(latinLetters[r])
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// asciiWord lower-cases word and writes each letter or digit that is not ASCII
// as "u" and its code point, separated by underscores ("名" is "u21517"), so
// that names in other scripts stay valid and distinct. The code point is
// decimal because splitWords would split a hexadecimal one between its digits.
func asciiWord(word string) string {
	var parts []string
	current := ""
	for _, r := range strings.ToLower(word) {
		switch {
		case r <= unicode.MaxASCII:
			current += string(r)
		case isWordRune(r):
			if current != "" {
				parts = append(parts, current)
				current = ""
			}
			parts = append(parts, "u"+strconv.Itoa(int(r)))
		}
	}
	if current != "" {
		parts = append(parts, current)
	}
	return strings.Join(parts, "_")
}

// symbolName names a property or parameter whose name has no letter and no
// digit, such as "$" ("u36"), in the same way.
func symbolName(name string) string {
	parts := make([]string, 0, len(name))
	for _, r := range name {
		parts = append(parts, "u"+strconv.Itoa(int(r)))
	}
	if len(parts) == 0 {
		return "empty"
	}
	return strings.Join(parts, "_")
}
