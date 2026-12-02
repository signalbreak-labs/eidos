package transformer

import (
	"testing"
)

func TestCloneOperation(t *testing.T) {
	original := &Operation{
		Method:          MethodGet,
		Path:            "/pets",
		Parameters:      []Parameter{{Name: "page", In: "query"}},
		ResponseHeaders: []string{"Link"},
		Extensions:      map[string]any{"x-pagination": "offset"},
		ResponseSchema:  &SchemaSpec{Type: "object"},
	}

	cloned := cloneOperation(original)
	if cloned == original {
		t.Fatal("cloneOperation returned the same pointer")
	}

	// The clone must preserve the original's values, not just isolate
	// mutation: a copy that drops Extensions silently breaks downstream
	// detection (e.g. pagination style from x-pagination).
	if cloned.Parameters[0].Name != "page" {
		t.Errorf("clone lost Parameters: got %q, want %q", cloned.Parameters[0].Name, "page")
	}
	if cloned.ResponseHeaders[0] != "Link" {
		t.Errorf("clone lost ResponseHeaders: got %q, want %q", cloned.ResponseHeaders[0], "Link")
	}
	if cloned.Extensions["x-pagination"] != "offset" {
		t.Errorf("clone lost Extensions: got %v, want %v", cloned.Extensions["x-pagination"], "offset")
	}

	cloned.Parameters[0].Name = "cursor"
	cloned.ResponseHeaders[0] = "X-Total"
	cloned.Extensions["x-pagination"] = "cursor"

	if original.Parameters[0].Name != "page" {
		t.Errorf("mutating clone Parameters affected original: got %q, want %q", original.Parameters[0].Name, "page")
	}
	if original.ResponseHeaders[0] != "Link" {
		t.Errorf("mutating clone ResponseHeaders affected original: got %q, want %q", original.ResponseHeaders[0], "Link")
	}
	if original.Extensions["x-pagination"] != "offset" {
		t.Errorf("mutating clone Extensions affected original: got %v, want %v", original.Extensions["x-pagination"], "offset")
	}

	// ResponseSchema is a shared pointer by design.
	cloned.ResponseSchema.Type = "array"
	if original.ResponseSchema.Type != "array" {
		t.Errorf("expected ResponseSchema pointer to be shared, original type = %q", original.ResponseSchema.Type)
	}
}
