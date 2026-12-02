//go:build !unix

package parser

import "testing"

func makeFIFO(t *testing.T, _ string) {
	t.Helper()
	t.Skip("FIFOs are not available on this platform")
}
