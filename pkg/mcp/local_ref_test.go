package mcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A spec passed inline can never reference files, even when a file with its
// display name exists and the operator has widened file references. A spec
// passed by path can, but only inside its directory tree.
func TestSpecFileReferencesByInputKind(t *testing.T) {
	dir := t.TempDir()
	api := filepath.Join(dir, "api")
	if err := os.Mkdir(api, 0o750); err != nil {
		t.Fatal(err)
	}
	const inline = `{"openapi": "3.0.3", "info": {"title": "T", "version": "1"},
"paths": {"/s": {"get": {"operationId": "getS", "responses": {"200": {"description": "ok",
"content": {"application/json": {"schema": {"$ref": "./secret.yaml#/Secret"}}}}}}}}}`
	escaping := strings.ReplaceAll(inline, "./secret", "../secret")
	for path, content := range map[string]string{
		filepath.Join(dir, "secret.yaml"): "Secret: {type: string, description: hunter2}\n",
		filepath.Join(dir, "spec"):        inline,
		filepath.Join(api, "spec.json"):   escaping,
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)

	var object map[string]any
	if err := json.Unmarshal([]byte(inline), &object); err != nil {
		t.Fatal(err)
	}
	check := func(name string, spec any, want string) {
		t.Helper()
		_, out, err := HandleInspect(context.Background(), nil, InspectArgs{Spec: spec})
		if err != nil {
			t.Fatalf("%s: HandleInspect() error = %v", name, err)
		}
		found := false
		for _, d := range out.Diagnostics {
			found = found || (d.Summary == want && d.Severity == "error")
		}
		if result, marshalErr := json.Marshal(out); marshalErr != nil || strings.Contains(string(result), "hunter2") {
			t.Errorf("%s: the result reveals the file: %s (%v)", name, result, marshalErr)
		}
		if out.Valid || !found {
			t.Errorf("%s: valid = %v, diagnostics = %+v; want %q", name, out.Valid, out.Diagnostics, want)
		}
	}
	check("by path", filepath.Join(api, "spec.json"), "Forbidden $ref path")
	t.Setenv("EIDOS_REF_ROOT", dir)
	check("inline text", inline, "Non-local $ref")
	check("inline object", object, "Non-local $ref")
}
