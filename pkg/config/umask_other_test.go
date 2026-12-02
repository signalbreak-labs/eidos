//go:build !unix

package config

import "testing"

// clearUmask skips the test: file permission bits are not enforced here.
func clearUmask(t *testing.T) {
	t.Helper()
	t.Skip("file permission bits are not enforced on this platform")
}
