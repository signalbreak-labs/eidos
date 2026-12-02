package parser

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestReferencedFilesShareOneMemoryLimit uses files that each fit the limit on
// their own, so it only fails loading if their sizes add up.
func TestReferencedFilesShareOneMemoryLimit(t *testing.T) {
	dir := t.TempDir()
	big := "type: object\ndescription: " + strings.Repeat("x", 60<<10) + "\n"
	for _, name := range []string{"a.yaml", "b.yaml", "c.yaml"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(big), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	entry := filepath.Join(dir, "spec.yaml")
	source := `openapi: 3.0.3
info: {title: t, version: "1"}
paths: {}
components:
  schemas:
    A: {$ref: "a.yaml"}
    B: {$ref: "b.yaml"}
    C: {$ref: "c.yaml"}
`
	if err := os.WriteFile(entry, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}

	load := func(limit int64) string {
		t.Helper()
		opt := WithLimits(Limits{MaxMemoryBytes: limit})
		root, err := LoadFile(entry, []byte(source), opt)
		if err != nil {
			t.Fatal(err)
		}
		spec, _, err := ConvertV30(root, opt)
		if err != nil {
			t.Fatal(err)
		}
		if err := EnableLocalReferences(spec, root, entry, "", Version3_0, opt); err != nil {
			t.Fatal(err)
		}
		var details strings.Builder
		for _, d := range Validate(root, spec, Version3_0) {
			details.WriteString(d.Detail + "\n")
		}
		return details.String()
	}
	if got := load(1 << 20); strings.Contains(got, ErrMemoryBudgetExceeded.Error()) {
		t.Errorf("three files within the limit were rejected: %s", got)
	}
	if got := load(150 << 10); !strings.Contains(got, ErrMemoryBudgetExceeded.Error()) {
		t.Errorf("three files over the limit together were accepted: %q", got)
	}
}
