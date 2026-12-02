package main

import (
	"fmt"
	"runtime/debug"
	"strings"
	"testing"
)

func TestRootCommand_ExecuteSucceeds(t *testing.T) {
	cmd, out := newTestCommand()
	if err := cmd.Execute(); err != nil {
		t.Fatalf("expected root command to execute without error, got %v", err)
	}

	if cmd.Long == "" {
		t.Fatal("root command has no Long description; assertion would be vacuous")
	}

	output := out.String()
	if !strings.Contains(output, cmd.Long) {
		t.Errorf("expected root help output to contain %q, got:\n%s", cmd.Long, output)
	}
}

func TestRootCommand_VersionFlag(t *testing.T) {
	cmd, out := newTestCommand("--version")
	if err := cmd.Execute(); err != nil {
		t.Fatalf("expected --version to execute without error, got %v", err)
	}

	got := strings.TrimSpace(out.String())
	// cliVersion keeps this independent of -ldflags overrides and of how the
	// test binary was built.
	want := fmt.Sprintf("%s version %s", cmd.Name(), cliVersion())
	if got != want {
		t.Errorf("--version output mismatch: got %q, want %q", got, want)
	}
}

func TestCLIVersion(t *testing.T) {
	if cliVersion() == "" {
		t.Error("the version is empty when the linker does not set it")
	}
	defer func(old string) { version = old }(version)
	version = "1.2.3"
	if got := cliVersion(); got != "1.2.3" {
		t.Errorf("version set by the linker = %q, want 1.2.3", got)
	}

	for moduleVersion, want := range map[string]string{
		"v0.10.1": "0.10.1",
		"v0.10.2-0.20261201000000-abcdef123456+dirty": "0.10.2-0.20261201000000-abcdef123456+dirty",
		"(devel)": "dev",
		"":        "dev",
	} {
		info := &debug.BuildInfo{Main: debug.Module{Version: moduleVersion}}
		if got := versionFromBuildInfo(info, true); got != want {
			t.Errorf("version for module version %q = %q, want %q", moduleVersion, got, want)
		}
	}
	if got := versionFromBuildInfo(nil, false); got != "dev" {
		t.Errorf("version without build info = %q, want dev", got)
	}
}

func TestCommands_RejectPositionalArguments(t *testing.T) {
	for _, name := range []string{"generate", "generate-config", "api", "mcp"} {
		cmd, _ := newTestCommand(name, "--help=false", "stray")
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "stray") {
			t.Errorf("%s: error = %v, want it to reject the argument", name, err)
		}
	}
}
