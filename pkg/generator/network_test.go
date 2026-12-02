package generator

import (
	"os"
	"strings"
	"testing"
)

// skipIfNetworkRestricted skips network-bound round-trip tests when the local
// Go environment is configured to avoid remote module fetches. The check is a
// best-effort heuristic: it catches the most common offline/vendor modes but
// may not detect firewalled or otherwise restricted networks, in which case
// go mod tidy may still fail with a network error.
func skipIfNetworkRestricted(t *testing.T) {
	t.Helper()
	if goflags := os.Getenv("GOFLAGS"); strings.Contains(goflags, "-mod=vendor") {
		t.Skipf("GOFLAGS=%q contains -mod=vendor; skipping network-bound round-trip test (set GOPROXY or unset -mod=vendor to run)", goflags)
	}
	if proxy := os.Getenv("GOPROXY"); strings.TrimSpace(proxy) == "off" {
		t.Skipf("GOPROXY=%q; skipping network-bound round-trip test (set a reachable proxy to run)", proxy)
	}
}
