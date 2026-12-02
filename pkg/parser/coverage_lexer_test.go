package parser

import (
	"strings"
	"testing"
)

// TestLoadFileAsJSON_Valid verifies LoadFileAsJSON parses a JSON document
// directly (the explicit-JSON entry point used by the API layer).
func TestLoadFileAsJSON_Valid(t *testing.T) {
	node, err := LoadFileAsJSON("spec.json", []byte(`{"openapi":"3.0.1","paths":{}}`))
	if err != nil {
		t.Fatalf("LoadFileAsJSON: %v", err)
	}
	m, ok := node.(*MapNode)
	if !ok {
		t.Fatalf("expected *MapNode, got %T", node)
	}
	if len(m.Entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(m.Entries))
	}
}

// TestLoadFileAsJSON_Invalid verifies LoadFileAsJSON surfaces a parse error
// attributed to the file name.
func TestLoadFileAsJSON_Invalid(t *testing.T) {
	_, err := LoadFileAsJSON("spec.json", []byte(`{"openapi": `))
	if err == nil {
		t.Fatal("expected a parse error for truncated JSON")
	}
	if !strings.Contains(err.Error(), "spec.json") {
		t.Errorf("error %q does not attribute the failure to the file name", err)
	}
}
