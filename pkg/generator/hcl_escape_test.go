package generator

import "testing"

func TestHCLEscape(t *testing.T) {
	for in, want := range map[string]string{
		"${x}":                        "$${x}",
		"$${x}":                       "$$${x}",
		"%{if}":                       "%%{if}",
		"a$":                          "a$",
		"100%":                        "100%",
		"{":                           "{",
		"\"\\\n\r\t":                  `\"\\\n\r\t`,
		"\x00" + string(rune(0x2028)): "\\u0000" + "\\u2028",
		"\U000E0001":                  `\U000e0001`,
		"café 名":                      "café 名",
	} {
		if got := hclEscape(in); got != want {
			t.Errorf("hclEscape(%q) = %s, want %s", in, got, want)
		}
	}
}
