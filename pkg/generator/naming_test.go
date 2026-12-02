package generator

import (
	"testing"
	"unicode"

	"github.com/signalbreak-labs/eidos/pkg/generator/internal/naming"
)

// TestGoFieldName_ValidIdentifiers covers this case: goFieldName
// must always return a valid, exportable Go identifier even for hostile or
// empty spec property names. Previously goFieldName was bare pascalCase, so
// "2fa" produced the invalid identifier "2fa" (leading digit) and "---"/" "
// produced an empty name, and go/format printed them without error, so eidos
// exited 0 while emitting a provider that cannot compile.
func TestGoFieldName_ValidIdentifiers(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"name", "Name"},
		{"api_key", "ApiKey"},
		{"fooBar", "FooBar"},
		{"foo_bar", "FooBar"},
		{"2fa", "X2fa"},        // leading digit -> prefixed with X
		{"123", "X123"},        // all digits -> prefixed with X
		{"---", "X"},           // all separators -> empty -> X
		{"", "X"},              // empty -> X
		{" ", "X"},             // whitespace only -> X
		{"$var", "Var"},        // leading non-letter stripped, "var" capitalized
		{"data1", "Data1"},     // single alphanumeric word -> Data1
		{"URLPath", "URLPath"}, // acronym + word kept whole
	}
	for _, tc := range cases {
		got := naming.GoFieldName(tc.in)
		if got != tc.want {
			t.Errorf("naming.GoFieldName(%q) = %q, want %q", tc.in, got, tc.want)
		}
		// Every result must be a valid, exportable Go identifier.
		if got == "" {
			t.Errorf("naming.GoFieldName(%q) returned empty", tc.in)
			continue
		}
		r := []rune(got)
		if !unicode.IsUpper(r[0]) {
			t.Errorf("naming.GoFieldName(%q) = %q must start with an uppercase letter", tc.in, got)
		}
	}
}
