//go:build unix

package main

import (
	"syscall"
	"testing"
)

// clearUmask makes file modes in the test independent of the caller's umask.
func clearUmask(t *testing.T) {
	t.Helper()
	old := syscall.Umask(0)
	t.Cleanup(func() { syscall.Umask(old) })
}
