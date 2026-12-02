package transformer

import (
	"regexp"
	"testing"
)

func TestSanitizeAttributeNameIsAlwaysValid(t *testing.T) {
	for name, want := range map[string]string{
		"größe": "grosse", "Straße": "strasse", "naïve": "naive", "naïve": "naive", "ÉtatCivil": "etat_civil",
		"Ægir": "aegir", "ŁódźCity": "lodz_city", "İstanbul": "istanbul", "ａｂｃ": "abc", "ＡＢ１": "ab1",
		"名前": "u21517_u21069", "fooБар": "foo_u1073_u1072_u1088", "ΑΒΓ": "u945_u946_u947", "٣x": "u1635_x",
		"$": "u36", "***": "u42_u42_u42", "_": "u95", "-": "u45", "🙂": "u128578", "": "empty",
		"\xff": "u65533", "x`y": "x_y", "a\nb": "a_b", "$ref": "ref", "count": "count_", "2fa": "x2_fa", "+1": "plus1",
	} {
		got := SanitizeAttributeName(name)
		if got != want {
			t.Errorf("SanitizeAttributeName(%q) = %q, want %q", name, got, want)
		}
		if again := SanitizeAttributeName(got); again != got && got != "count_" {
			t.Errorf("SanitizeAttributeName(%q) = %q", got, again)
		}
	}
	for name, want := range map[string]string{"名前": "u21517_u21069", "größe": "grosse", "$": "", "": ""} {
		if got := ToSnakeCase(name); got != want {
			t.Errorf("ToSnakeCase(%q) = %q, want %q", name, got, want)
		}
	}
	if got, want := ToProviderTypeName("Größe 名前 API"), "grosse-u21517-u21069-api"; got != want {
		t.Errorf("ToProviderTypeName() = %q, want %q", got, want)
	}
}

func FuzzSanitizeAttributeName(f *testing.F) {
	valid := regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)
	for _, name := range []string{"", "a", "ǅ", "ß", "İ", "٣", "ⅷ", "\xff"} {
		f.Add(name)
	}
	f.Fuzz(func(t *testing.T, name string) {
		if got := SanitizeAttributeName(name); !valid.MatchString(got) {
			t.Errorf("SanitizeAttributeName(%q) = %q", name, got)
		}
	})
}
