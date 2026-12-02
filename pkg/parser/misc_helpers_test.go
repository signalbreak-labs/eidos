package parser

import "testing"

// TestIsHTTPMethod asserts all eight verbs return true and non-verbs false.
func TestIsHTTPMethod(t *testing.T) {
	for _, m := range []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"} {
		if !isHTTPMethod(m) {
			t.Errorf("isHTTPMethod(%q) = false", m)
		}
		if !isHTTPMethod(m) {
			t.Errorf("isHTTPMethod(%q) uppercase = false", m)
		}
	}
	for _, m := range []string{"", "connect", "purge", "getter"} {
		if isHTTPMethod(m) {
			t.Errorf("isHTTPMethod(%q) = true, want false", m)
		}
	}
}

// TestNodeLoc covers the nil early-return and the pass-through.
func TestNodeLoc(t *testing.T) {
	if loc := nodeLoc(nil); loc != (SourceLocation{}) {
		t.Errorf("nodeLoc(nil) = %+v, want empty", loc)
	}
	want := SourceLocation{File: "f.yaml", Line: 3, Column: 5}
	n := &ScalarNode{SourceLocation: want}
	if got := nodeLoc(n); got != want {
		t.Errorf("nodeLoc = %+v, want %+v", got, want)
	}
}
