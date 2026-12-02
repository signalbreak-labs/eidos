package main

import (
	"io"
	"os"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/signalbreak-labs/eidos/pkg/config"
)

// TestMustMarkFlagRequired covers the registered-flag happy path and the
// unregistered-flag panic.
func TestMustMarkFlagRequired(t *testing.T) {
	cmd := &cobra.Command{Use: "demo"}
	cmd.Flags().String("name", "", "the name")
	mustMarkFlagRequired(cmd, "name") // must not panic

	func() {
		defer func() {
			if recover() == nil {
				t.Error("mustMarkFlagRequired on an unregistered flag should panic")
			}
		}()
		mustMarkFlagRequired(cmd, "missing")
	}()
}

// TestRemoteSpecFlags_Options covers the nil config, no-scheme, config
// inheritance, and flag-overrides-config branches of the flag/config merge.
func TestRemoteSpecFlags_Options(t *testing.T) {
	// No config: flags only, auth populated from the flags.
	f := remoteSpecFlags{allowHTTP: true, authScheme: "bearer", tokenEnv: "T"}
	opts := f.options(nil)
	if !opts.allowHTTP || opts.auth == nil || opts.auth.Scheme != "bearer" || opts.auth.TokenEnv != "T" {
		t.Errorf("nil-config options = %+v", opts)
	}

	// A config without an auth section and no flags yields no auth.
	empty := remoteSpecFlags{}
	if opts := empty.options(&config.Config{}); opts.auth != nil {
		t.Errorf("scheme-less options should leave auth nil, got %+v", opts.auth)
	}

	// Empty flags inherit every field from the config's auth section.
	cfg := &config.Config{Spec: config.SpecConfig{Auth: &config.SpecAuthConfig{
		Scheme:      "basic",
		UsernameEnv: "U",
		PasswordEnv: "P",
		TokenURL:    "https://auth/token",
	}}}
	opts = empty.options(cfg)
	if opts.auth == nil || opts.auth.Scheme != "basic" || opts.auth.UsernameEnv != "U" ||
		opts.auth.PasswordEnv != "P" || opts.auth.TokenURL != "https://auth/token" {
		t.Errorf("inherited options = %+v", opts.auth)
	}

	// Non-empty flags win over the config.
	f = remoteSpecFlags{authScheme: "bearer", tokenEnv: "T"}
	cfg.Spec.Auth.Scheme = "basic"
	opts = f.options(cfg)
	if opts.auth == nil || opts.auth.Scheme != "bearer" || opts.auth.TokenEnv != "T" {
		t.Errorf("flag-override options = %+v", opts.auth)
	}
}

// TestNewMCPCmd_RunE_ReturnsOnEOF drives the mcp command's RunE closure by
// feeding the stdio server an immediately-EOF stdin. The server must return
// promptly rather than block forever.
func TestNewMCPCmd_RunE_ReturnsOnEOF(t *testing.T) {
	oldStdin, oldStdout := os.Stdin, os.Stdout
	defer func() { os.Stdin, os.Stdout = oldStdin, oldStdout }()

	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	defer pr.Close() //nolint:errcheck // test cleanup: closing the pipe read end is non-actionable
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open %s: %v", os.DevNull, err)
	}
	defer devnull.Close() //nolint:errcheck // test cleanup: closing /dev/null is non-actionable

	os.Stdin = pr
	os.Stdout = devnull
	if err := pw.Close(); err != nil {
		t.Fatalf("close stdin pipe writer: %v", err)
	}

	cmd := newMCPCmd()
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	done := make(chan error, 1)
	go func() { done <- cmd.Execute() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("mcp RunE did not return after stdin EOF")
	}
}
