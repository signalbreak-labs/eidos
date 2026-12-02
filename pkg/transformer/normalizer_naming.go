package transformer

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var pathParamRegex = regexp.MustCompile(`\{[^}]*\}`)

// ToSnakeCase sanitizes an identifier into lower-case snake_case. It handles
// camelCase, PascalCase, kebab-case, space-separated phrases, and mixed inputs.
// Identifiers that would begin with a digit (e.g. "2fa" -> "2_fa") are prefixed
// with "x", since neither Go identifiers nor Terraform/HCL identifiers may start
// with a digit; the prefix is idempotent (ToSnakeCase("x2_fa") == "x2_fa").
// DeriveOperationID and NormalizeOperationID inherit this guard because
// they delegate to ToSnakeCase.
//
// A leading sign immediately followed by a digit ("+1", "-1") is preserved as a
// "plus"/"minus" word so that distinct spec property names like GitHub's
// reaction-rollup "+1" and "-1" sanitize to distinct attributes ("plus_1" and
// "minus_1") instead of both collapsing to "x1" and colliding in the generated
// schema map.
//
// The result is ASCII, because Terraform accepts nothing else in the name of an
// attribute: "größe" becomes "grosse", and letters without an ASCII spelling
// are written as their code points ("名前" becomes "u21517_u21069"). It is empty
// when s has no letter and no digit.
func ToSnakeCase(s string) string {
	s = replaceLeadingSign(asciiLetters(s))
	words := splitWords(s)
	if len(words) == 0 {
		return ""
	}
	for i, w := range words {
		words[i] = asciiWord(w)
	}
	result := strings.Join(words, "_")
	if result != "" {
		if r, _ := utf8.DecodeRuneInString(result); unicode.IsDigit(r) {
			result = "x" + result
		}
	}
	return result
}

// replaceLeadingSign rewrites a leading "+" or "-" that is immediately followed
// by a digit into the words "plus" / "minus", so a signed-number property name
// ("+1", "-1") survives sanitization as a distinct, readable identifier instead
// of being reduced to its digits. Signs not followed by a digit (e.g. "-foo")
// are left in place so the normal separator handling applies.
func replaceLeadingSign(s string) string {
	if len(s) < 2 {
		return s
	}
	switch s[0] {
	case '+':
		if s[1] >= '0' && s[1] <= '9' {
			return "plus" + s[1:]
		}
	case '-':
		if s[1] >= '0' && s[1] <= '9' {
			return "minus" + s[1:]
		}
	}
	return s
}

// reservedRootNames are Terraform root attribute/block names that a schema
// attribute may not use (the framework rejects them as reserved). A spec
// property that normalizes to one of these (e.g. SSO provider settings'
// "provider") is suffixed with "_" so the generated schema stays valid.
var reservedRootNames = map[string]bool{
	"provider": true, "provisioner": true, "connection": true,
	"count": true, "depends_on": true, "for_each": true, "lifecycle": true,
}

// SanitizeAttributeName returns a Terraform-valid attribute name for a spec
// property name: snake_case, digit-guarded (via ToSnakeCase), and suffixed with
// "_" when the result is a reserved root name. A name without any letter or
// digit is spelled out as code points ("$" becomes "u36"), so the result is
// never empty.
func SanitizeAttributeName(name string) string {
	snake := ToSnakeCase(name)
	if snake == "" {
		return symbolName(name)
	}
	if reservedRootNames[snake] {
		return snake + "_"
	}
	return snake
}

// ToProviderTypeName sanitizes a free-form string (e.g. a spec title) into a
// Terraform-valid provider type name: lower-case kebab-case using only letters,
// digits, and hyphens, with no leading or trailing hyphen. Terraform rejects
// underscores and dots in provider type names (verified against terraform
// v1.14.7), so this differs from ToSnakeCase, which would produce an unusable
// name for multi-word titles (e.g. "Example Cloud API" -> "example_cloud_api"). A
// leading digit is prefixed with "x" (idempotent), mirroring ToSnakeCase.
func ToProviderTypeName(s string) string {
	words := splitWords(asciiLetters(s))
	if len(words) == 0 {
		return ""
	}
	for i, w := range words {
		words[i] = strings.ReplaceAll(asciiWord(w), "_", "-")
	}
	result := strings.Join(words, "-")
	if result != "" {
		if r, _ := utf8.DecodeRuneInString(result); unicode.IsDigit(r) {
			result = "x" + result
		}
	}
	return result
}

// DeriveOperationID generates a snake_case operationId from the HTTP method and
// path when the spec does not provide one. Path parameters are left out, except
// at the end of the path, where they distinguish an instance from its
// collection: GET /pets is get_pets, and GET /pets/{id} is get_pets_by_id.
func DeriveOperationID(method, path string) string {
	method = strings.ToLower(strings.TrimSpace(method))
	path = strings.TrimSpace(path)

	parts := make([]string, 0)
	if method != "" {
		parts = append(parts, method)
	}

	if path != "" {
		path = strings.Trim(path, "/")
		own := DetectIDFromPath(path).OwnParameters
		path = pathParamRegex.ReplaceAllString(path, "")
		path = collapseSlashes(path)
		for _, seg := range strings.Split(path, "/") {
			seg = strings.TrimSpace(seg)
			if seg != "" {
				parts = append(parts, seg)
			}
		}
		if len(own) > 0 {
			parts = append(parts, "by")
			parts = append(parts, own...)
		}
	}

	if len(parts) == 0 {
		return ""
	}

	return ToSnakeCase(strings.Join(parts, "_"))
}

// NormalizeOperationID sanitizes an explicit operationId to snake_case. If the
// explicit id is empty or sanitizes to an empty string, it derives one from
// method and path so the result is always a usable identifier.
func NormalizeOperationID(operationID, method, path string) string {
	if strings.TrimSpace(operationID) != "" {
		if sanitized := ToSnakeCase(operationID); sanitized != "" {
			return sanitized
		}
	}
	return DeriveOperationID(method, path)
}

// splitWords breaks an identifier into words using case transitions and
// non-alphanumeric separators. Digits are kept attached to the preceding word
// (e.g. "v2" stays "v2") unless they appear at the start of a word. A letter
// that immediately follows a digit starts a new word segment (e.g. "v2alpha"
// splits into "v2" and "alpha"). An acronym keeps a plural "s" ("userIDs" is
// "user" and "IDs") and a version ("IPv4Address" is "IPv4" and "Address").
func splitWords(s string) []string {
	s = strings.NewReplacer("OAuth", "Oauth", "oAuth", "oauth").Replace(s)
	runes := []rune(s)
	var words []string
	var current []rune

	for i, r := range runes {
		prev := rune(0)
		if i > 0 {
			prev = runes[i-1]
		}
		next := rune(0)
		if i+1 < len(runes) {
			next = runes[i+1]
		}

		if !isWordRune(r) {
			if len(current) > 0 {
				words = append(words, string(current))
				current = nil
			}
			continue
		}

		newWord := false
		switch {
		case len(current) == 0:
			newWord = true
		case !isWordRune(prev):
			newWord = true
		case unicode.IsUpper(r) && (unicode.IsLower(prev) || (unicode.IsUpper(prev) && unicode.IsLower(next) && !isAcronymSuffix(runes[i+1:]))):
			newWord = true
		case unicode.IsLetter(r) && unicode.IsDigit(prev):
			newWord = true
		}

		if newWord && len(current) > 0 {
			words = append(words, string(current))
			current = nil
		}
		current = append(current, r)
	}

	if len(current) > 0 {
		words = append(words, string(current))
	}

	return words
}

// isAcronymSuffix reports whether the runes after a capital letter still belong
// to the acronym it ends: a plural "s", or "v" and a version number.
func isAcronymSuffix(rest []rune) bool {
	if len(rest) == 1 {
		return rest[0] == 's'
	}
	switch rest[0] {
	case 's':
		return !unicode.IsLower(rest[1]) && !unicode.IsDigit(rest[1])
	case 'v':
		return unicode.IsDigit(rest[1])
	}
	return false
}

// isWordRune reports whether a rune is a letter or digit.
func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

// collapseSlashes removes leading and trailing slashes and collapses multiple
// consecutive slashes into a single slash.
func collapseSlashes(s string) string {
	s = strings.Trim(s, "/")
	var b strings.Builder
	b.Grow(len(s))
	lastSlash := false
	for _, r := range s {
		if r == '/' {
			if !lastSlash {
				b.WriteRune(r)
			}
			lastSlash = true
			continue
		}
		lastSlash = false
		b.WriteRune(r)
	}
	return strings.TrimSuffix(b.String(), "/")
}
