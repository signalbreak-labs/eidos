package transformer

import "testing"

// Happy cases leave out headers that cannot be sent, but must check all others,
// including ones with unusual names.
func TestIsHeaderName(t *testing.T) {
	for name, want := range map[string]bool{
		"X-Request-ID":  true,
		"x_tenant.id":   true,
		"!#$%&'*+-^`|~": true,
		"9":             true,
		"":              false,
		"X-`\"\n":       false,
		"X Name":        false,
		"X:Name":        false,
		"Größe":         false,
	} {
		if got := IsHeaderName(name); got != want {
			t.Errorf("IsHeaderName(%q) = %v, want %v", name, got, want)
		}
	}
}
