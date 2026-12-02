package specsource

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An endless device must hit the size limit while it is being read. Reading it
// to the end first would exhaust memory.
func TestLoad_EndlessDeviceHitsLimit(t *testing.T) {
	const device = "/dev/zero"
	if _, err := os.Stat(device); err != nil {
		t.Skipf("%s unavailable: %v", device, err)
	}
	ctx := context.Background()
	if _, _, err := LoadSpec(ctx, device, Options{}); err == nil || !strings.Contains(err.Error(), "maximum") {
		t.Errorf("LoadSpec error = %v, want the size limit", err)
	}
	if _, err := LoadConfig(ctx, device, Options{}); err == nil || !strings.Contains(err.Error(), "maximum") {
		t.Errorf("LoadConfig error = %v, want the size limit", err)
	}
	opts := Options{RegularFilesOnly: true, InlineFallback: true}
	if _, _, err := LoadSpec(ctx, device, opts); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("LoadSpec error = %v, want a refusal of the device", err)
	}
	if _, err := LoadConfig(ctx, device, opts); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("LoadConfig error = %v, want a refusal of the device", err)
	}
}

func TestLoadSpec_LocalLimitIsSeparate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "spec.yaml")
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 100)), 0o600); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	if _, _, err := LoadSpec(context.Background(), path, Options{MaxBytes: 10, MaxLocalBytes: 100}); err != nil {
		t.Errorf("file within the local limit: %v", err)
	}
	if _, _, err := LoadSpec(context.Background(), path, Options{MaxLocalBytes: 99}); err == nil || !strings.Contains(err.Error(), "--spec-max-bytes") {
		t.Errorf("error = %v, want the limit and how to raise it", err)
	}
}

func TestLoad_FileURLWithHostIsRejected(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "spec.yaml")
	if err := os.WriteFile(path, []byte(sampleSpec), 0o600); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	ctx := context.Background()
	for _, ref := range []string{"file://specs" + filepath.ToSlash(path), "file://spec.yaml"} {
		if _, _, err := LoadSpec(ctx, ref, Options{}); err == nil || !strings.Contains(err.Error(), "names the host") {
			t.Errorf("LoadSpec(%q) error = %v, want a host error", ref, err)
		}
		if _, err := LoadConfig(ctx, ref, Options{}); err == nil || !strings.Contains(err.Error(), "names the host") {
			t.Errorf("LoadConfig(%q) error = %v, want a host error", ref, err)
		}
		if got, ok := LocalPath(ref); ok {
			t.Errorf("LocalPath(%q) = %q, want none", ref, got)
		}
	}
	if _, _, err := LoadSpec(ctx, "file://localhost"+filepath.ToSlash(path), Options{}); err != nil {
		t.Errorf("file://localhost: %v", err)
	}
}
