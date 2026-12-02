package specsource

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sampleSpec = "openapi: 3.0.0\ninfo:\n  title: T\n  version: 1.0.0\npaths: {}\n"

func writeFile(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return p
}

// fileURL returns the file:// URL of an absolute path on host: on Windows,
// file:///C:/dir/api.yaml rather than file://C:\dir\api.yaml.
func fileURL(host, path string) string {
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Host: host, Path: path}).String()
}

func TestLoadSpec_LocalFile(t *testing.T) {
	p := writeFile(t, "api.yaml", sampleSpec)
	data, ct, err := LoadSpec(context.Background(), p, Options{})
	if err != nil {
		t.Fatalf("LoadSpec local file: %v", err)
	}
	if string(data) != sampleSpec {
		t.Errorf("got data %q", data)
	}
	if ct != "" {
		t.Errorf("local file should have empty content type, got %q", ct)
	}
}

func TestLoadSpec_MissingFile(t *testing.T) {
	// InlineFallback=false (CLI): a bare filename that doesn't exist reads as a
	// file and reports the read error.
	_, _, err := LoadSpec(context.Background(), "/nonexistent/api.yaml", Options{})
	if err == nil || !strings.Contains(err.Error(), "failed to read spec file") {
		t.Fatalf("expected file-read error, got %v", err)
	}
	// InlineFallback=true (MCP): an absolute path is still a file reference.
	_, _, err = LoadSpec(context.Background(), "/nonexistent/api.yaml", Options{InlineFallback: true})
	if err == nil || !strings.Contains(err.Error(), "failed to read spec file") {
		t.Fatalf("expected file-read error with inline fallback, got %v", err)
	}
}

// TestLoadSpec_LocalSizeCap checks that a local spec file larger than MaxBytes
// must fail with a clear error, matching the cap that FetchURL enforces on
// remote responses via io.LimitReader.
func TestLoadSpec_LocalSizeCap(t *testing.T) {
	p := writeFile(t, "big.yaml", strings.Repeat("x", 1024))
	// A tiny MaxBytes rejects the file even though it reads fine.
	_, _, err := LoadSpec(context.Background(), p, Options{MaxBytes: 100})
	if err == nil || !strings.Contains(err.Error(), "exceeds the 100-byte maximum") {
		t.Fatalf("expected size cap error, got %v", err)
	}
	// The default cap accepts it.
	if _, _, err := LoadSpec(context.Background(), p, Options{}); err != nil {
		t.Fatalf("default-cap load: %v", err)
	}
}

func TestLoadSpec_FileURL(t *testing.T) {
	p := writeFile(t, "spec.yaml", sampleSpec)
	data, _, err := LoadSpec(context.Background(), fileURL("", p), Options{})
	if err != nil {
		t.Fatalf("LoadSpec file URL: %v", err)
	}
	if string(data) != sampleSpec {
		t.Errorf("got data %q", data)
	}
}

func TestLoadSpec_BareRelativeExistingFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "api.yaml"), []byte(sampleSpec), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	t.Chdir(dir)
	data, _, err := LoadSpec(context.Background(), "api.yaml", Options{InlineFallback: true})
	if err != nil {
		t.Fatalf("LoadSpec bare relative: %v", err)
	}
	if string(data) != sampleSpec {
		t.Errorf("got data %q", data)
	}
}

func TestLoadSpec_InlineFallbackSentinel(t *testing.T) {
	// With InlineFallback=true, a non-reference string returns the sentinel so
	// the caller treats it as inline content.
	_, _, err := LoadSpec(context.Background(), `{"openapi":"3.0.0"}`, Options{InlineFallback: true})
	if !errors.Is(err, ErrNotASourceRef) {
		t.Fatalf("expected ErrNotASourceRef, got %v", err)
	}
	// Without it (CLI), the string is read as a literal path and errors.
	_, _, err = LoadSpec(context.Background(), `{"openapi":"3.0.0"}`, Options{})
	if err == nil || !strings.Contains(err.Error(), "failed to read spec file") {
		t.Fatalf("expected file-read error without inline fallback, got %v", err)
	}
	// Empty string is never a source reference.
	_, _, err = LoadSpec(context.Background(), "", Options{})
	if !errors.Is(err, ErrNotASourceRef) {
		t.Fatalf("empty string: expected ErrNotASourceRef, got %v", err)
	}
}

// An absolute path is a file reference even when the file is missing: with
// InlineFallback, it must not be parsed as inline content. On Windows, this
// covers paths like C:\dir\missing.yaml, which also parse as URLs.
func TestLoad_MissingAbsolutePathIsAFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.yaml")
	opts := Options{InlineFallback: true}
	if _, _, err := LoadSpec(context.Background(), missing, opts); err == nil || errors.Is(err, ErrNotASourceRef) {
		t.Errorf("LoadSpec(%q) error = %v, want a file error", missing, err)
	}
	if _, err := LoadConfig(context.Background(), missing, opts); err == nil || errors.Is(err, ErrNotASourceRef) {
		t.Errorf("LoadConfig(%q) error = %v, want a file error", missing, err)
	}
	if IsURL(missing) {
		t.Errorf("IsURL(%q) = true, want false", missing)
	}
}

func TestLoadConfig_FileAndURL(t *testing.T) {
	p := writeFile(t, "generator.yaml", "provider:\n  name: x\n")
	data, err := LoadConfig(context.Background(), p, Options{InlineFallback: true})
	if err != nil {
		t.Fatalf("LoadConfig path: %v", err)
	}
	if !strings.Contains(string(data), "name: x") {
		t.Errorf("got config %q", data)
	}
	data, err = LoadConfig(context.Background(), fileURL("", p), Options{InlineFallback: true})
	if err != nil {
		t.Fatalf("LoadConfig file URL: %v", err)
	}
	if !strings.Contains(string(data), "name: x") {
		t.Errorf("got config %q", data)
	}
}

func TestLoadConfig_InlineSentinel(t *testing.T) {
	_, err := LoadConfig(context.Background(), "not a path at all", Options{InlineFallback: true})
	if !errors.Is(err, ErrNotASourceRef) {
		t.Fatalf("expected ErrNotASourceRef, got %v", err)
	}
	_, err = LoadConfig(context.Background(), "", Options{InlineFallback: true})
	if !errors.Is(err, ErrNotASourceRef) {
		t.Fatalf("empty: expected ErrNotASourceRef, got %v", err)
	}
}

func TestIsURL(t *testing.T) {
	for _, tc := range []struct {
		arg  string
		want bool
	}{
		{"https://example.com/api.yaml", true},
		{"http://example.com/api.json", true},
		{"HTTPS://example.com/api.yaml", true},
		{"api.yaml", false},
		{"./specs/api.yaml", false},
		{"/abs/path/api.yaml", false},
		{"file:///etc/spec.yaml", false},
		{"ftp://example.com/api.yaml", false},
		{"", false},
	} {
		if got := IsURL(tc.arg); got != tc.want {
			t.Errorf("IsURL(%q) = %v, want %v", tc.arg, got, tc.want)
		}
	}
}

func TestLocalPath(t *testing.T) {
	path := writeFile(t, "api.yaml", sampleSpec)
	want, err := filepath.Abs(path)
	if err != nil {
		t.Fatalf("absolute path: %v", err)
	}
	for _, ref := range []string{path, "  " + path + "  ", fileURL("", path), fileURL("localhost", path)} {
		if got, ok := LocalPath(ref); !ok || got != want {
			t.Errorf("LocalPath(%q) = %q, %v; want %q, true", ref, got, ok, want)
		}
	}
	for _, ref := range []string{"", "https://example.com/api.yaml", "ftp://example.com/api.yaml", filepath.Dir(path), filepath.Join(filepath.Dir(path), "missing.yaml"), "%"} {
		if got, ok := LocalPath(ref); ok {
			t.Errorf("LocalPath(%q) = %q, true; want false", ref, got)
		}
	}
}

// testFetchOptions returns Options that can reach an httptest server on
// 127.0.0.1 (which the SSRF guard rejects): http and private hosts allowed.
func testFetchOptions() Options {
	return Options{AllowHTTP: true, AllowPrivate: true}
}

func TestFetchURL_Success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/yaml")
		_, _ = fmt.Fprint(w, sampleSpec) //nolint:errcheck // test handler
	}))
	defer srv.Close()

	data, ct, err := FetchURL(context.Background(), srv.URL, testFetchOptions())
	if err != nil {
		t.Fatalf("FetchURL: %v", err)
	}
	if !strings.Contains(string(data), "T") {
		t.Errorf("unexpected body: %q", data)
	}
	if !strings.Contains(ct, "yaml") {
		t.Errorf("expected yaml content type, got %q", ct)
	}
}

func TestFetchURL_Non2xx(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "nope", http.StatusNotFound)
	}))
	defer srv.Close()

	_, _, err := FetchURL(context.Background(), srv.URL, testFetchOptions())
	if err == nil || !strings.Contains(err.Error(), "server returned 404") {
		t.Fatalf("expected 404 error, got %v", err)
	}
}

func TestFetchURL_HTTPSRequired(t *testing.T) {
	_, _, err := FetchURL(context.Background(), "http://example.com/api.yaml", Options{AllowPrivate: true})
	if err == nil || !strings.Contains(err.Error(), "https is required") {
		t.Fatalf("expected scheme error, got %v", err)
	}
}

func TestFetchURL_UserinfoRejected(t *testing.T) {
	_, _, err := FetchURL(context.Background(), "https://user:pass@127.0.0.1/api.yaml", Options{AllowPrivate: true})
	if err == nil || !strings.Contains(err.Error(), "must not embed credentials") {
		t.Fatalf("expected userinfo error, got %v", err)
	}
}

func TestFetchURL_SSRFGuardBlocksLiteralPrivateIP(t *testing.T) {
	t.Setenv("EIDOS_SPEC_ALLOW_PRIVATE", "")
	_, _, err := FetchURL(context.Background(), "https://127.0.0.1/api.yaml", Options{})
	if err == nil || !strings.Contains(err.Error(), "SSRF guard") {
		t.Fatalf("expected SSRF guard error, got %v", err)
	}
	_, _, err = FetchURL(context.Background(), "https://169.254.169.254/latest/meta-data", Options{})
	if err == nil || !strings.Contains(err.Error(), "SSRF guard") {
		t.Fatalf("expected SSRF guard error for metadata IP, got %v", err)
	}
}

func TestFetchURL_RedirectToPrivateBlocked(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:9/internal", http.StatusFound)
	}))
	defer srv.Close()

	_, _, err := FetchURL(context.Background(), srv.URL, testFetchOptions())
	if err == nil || !strings.Contains(err.Error(), "SSRF guard") {
		t.Fatalf("expected redirect SSRF guard error, got %v", err)
	}
}

func TestFetchURL_SizeCap(t *testing.T) {
	big := strings.Repeat("x", DefaultMaxBytes+1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, big) //nolint:errcheck // test handler
	}))
	defer srv.Close()

	_, _, err := FetchURL(context.Background(), srv.URL, testFetchOptions())
	if err == nil || !strings.Contains(err.Error(), "maximum") {
		t.Fatalf("expected size cap error, got %v", err)
	}
}

// TestFetchURL_Cancellation checks that an already-canceled context aborts the
// fetch before it connects, instead of being bounded only by the client timeout.
func TestFetchURL_Cancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, sampleSpec) //nolint:errcheck // test handler
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := FetchURL(ctx, srv.URL, testFetchOptions())
	if err == nil || !strings.Contains(err.Error(), "canceled") {
		t.Fatalf("expected cancellation error, got %v", err)
	}
}

// TestExpandHome covers the ~/ expansion and pass-through branches of
// expandHome.
func TestExpandHome(t *testing.T) {
	// No ~/ prefix: returned unchanged.
	if got := expandHome("/etc/hosts"); got != "/etc/hosts" {
		t.Errorf("expandHome(/etc/hosts) = %q", got)
	}
	// ~/ prefix: expanded to the home directory.
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("os.UserHomeDir() error = %v", err)
	}
	got := expandHome("~/spec.yaml")
	want := filepath.Join(home, "spec.yaml")
	if got != want {
		t.Errorf("expandHome(~/spec.yaml) = %q, want %q", got, want)
	}
	// Bare ~ (no slash) is left alone.
	if got := expandHome("~"); got != "~" {
		t.Errorf("expandHome(~) = %q, want ~", got)
	}
}
