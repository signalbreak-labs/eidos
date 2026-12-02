package main

import (
	"os"
	"strings"
	"testing"
)

func TestGenerateCommand_SpecSizeLimit(t *testing.T) {
	dir := t.TempDir()
	// Larger than the 10 MiB limit for remote specs.
	padding := "# " + strings.Repeat("x", 1000) + "\n"
	spec := writeSpecFile(t, dir, readOnlyIDSpec+strings.Repeat(padding, 11<<10))

	cmd, out := newTestCommand("generate", "--spec", spec, "--dry-run")
	if err := cmd.Execute(); err != nil {
		t.Errorf("an 11 MiB local spec failed: %v\n%s", err, out.String())
	}

	cmd, _ = newTestCommand("generate", "--spec", spec, "--dry-run", "--spec-max-bytes", "1000")
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "1000-byte maximum") {
		t.Errorf("error with --spec-max-bytes = %v, want the limit", err)
	}

	t.Setenv("EIDOS_SPEC_MAX_BYTES", "2000")
	cmd, _ = newTestCommand("generate-config", "--spec", spec, "--output", dir+"/generator.yaml")
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "2000-byte maximum") {
		t.Errorf("error with EIDOS_SPEC_MAX_BYTES = %v, want the limit", err)
	}
	t.Setenv("EIDOS_SPEC_MAX_BYTES", "10MB")
	cmd, _ = newTestCommand("generate", "--spec", spec, "--dry-run")
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "EIDOS_SPEC_MAX_BYTES") {
		t.Errorf("error = %v, want it to name the invalid variable", err)
	}
}

func TestGenerateCommand_UnboundedConfig(t *testing.T) {
	if _, err := os.Stat("/dev/zero"); err != nil {
		t.Skipf("/dev/zero unavailable: %v", err)
	}
	spec := writeSpecFile(t, t.TempDir(), readOnlyIDSpec)
	cmd, _ := newTestCommand("generate", "--spec", spec, "--config", "/dev/zero", "--dry-run")
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "maximum") {
		t.Errorf("error = %v, want the config size limit", err)
	}
}

func TestGenerateCommand_StdinSpecIsExplained(t *testing.T) {
	cmd, _ := newTestCommand("generate", "--spec", "-", "--dry-run")
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "/dev/stdin") {
		t.Errorf("error = %v, want it to explain how to read from standard input", err)
	}
}
