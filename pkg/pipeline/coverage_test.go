package pipeline

import (
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/parser"
)

// minimalSpec is a small OpenAPI 3.0 document exercising the parse → IR →
// starter-config paths that the HTTP /validate endpoint also covers. The
// POST + GET + DELETE group is a complete CRUD mapping, so the transformer
// infers a managed resource (not just an action).
const minimalSpec = `openapi: 3.0.1
info:
  title: Pet Store
  version: 1.0.0
paths:
  /pets:
    post:
      operationId: createPet
      responses:
        "201":
          description: created
  /pets/{id}:
    parameters:
      - {name: id, in: path, required: true, schema: {type: string}}
    get:
      operationId: getPet
      responses:
        "200":
          description: ok
    delete:
      operationId: deletePet
      responses:
        "204":
          description: deleted
`

// TestParseSpec_ValidYAML verifies ParseSpec parses a YAML document and
// detects its version.
func TestParseSpec_ValidYAML(t *testing.T) {
	spec, diags, err := Source{Data: []byte(minimalSpec)}.Parse()
	if err != nil {
		t.Fatalf("ParseSpec returned error: %v", err)
	}
	if spec == nil {
		t.Fatal("ParseSpec returned nil spec")
	}
	if len(diags) != 0 {
		t.Errorf("expected no diagnostics, got %d: %v", len(diags), diags)
	}
}

// TestParseSpec_ValidJSON verifies ParseSpec handles a JSON document.
func TestParseSpec_ValidJSON(t *testing.T) {
	body := []byte(`{"openapi":"3.0.1","info":{"title":"Pet Store","version":"1.0.0"},"paths":{}}`)
	spec, _, err := Source{Data: body}.Parse()
	if err != nil {
		t.Fatalf("ParseSpec returned error: %v", err)
	}
	if spec == nil {
		t.Fatal("ParseSpec returned nil spec")
	}
}

// TestParseSpec_InvalidBody verifies ParseSpec surfaces a parse error for a
// multi-document YAML stream (rejected rather than silently merged) and
// attributes it to the display name.
func TestParseSpec_InvalidBody(t *testing.T) {
	_, _, err := Source{Data: []byte("---\na: 1\n---\nb: 2\n"), Name: "spec.yaml"}.Parse()
	if err == nil {
		t.Fatal("expected an error for a multi-document YAML stream")
	}
	if !strings.Contains(err.Error(), "spec.yaml") {
		t.Errorf("error %q does not attribute the failure to the display name", err)
	}
}

// TestBuildProviderIRContext verifies BuildProviderIRContext parses a spec
// and produces a ProviderIR with the expected resource.
func TestBuildProviderIRContext(t *testing.T) {
	provider, version, diags, err := BuildProviderIRContext(t.Context(), Source{Data: []byte(minimalSpec), Name: "spec.yaml"}, nil)
	if err != nil {
		t.Fatalf("BuildProviderIRContext returned error: %v", err)
	}
	if provider == nil {
		t.Fatal("BuildProviderIRContext returned nil provider")
	}
	if version != parser.Version3_0 {
		t.Errorf("expected Version3_0, got %v", version)
	}
	if len(provider.Resources) == 0 {
		t.Errorf("expected at least one resource, got %d", len(provider.Resources))
	}
	_ = diags
}

// TestBuildProviderIRContext_InvalidSpec verifies BuildProviderIRContext
// surfaces a load error for garbage input.
func TestBuildProviderIRContext_InvalidSpec(t *testing.T) {
	_, _, _, err := BuildProviderIRContext(t.Context(), Source{Data: []byte("garbage"), Name: "spec.yaml"}, nil)
	if err == nil {
		t.Fatal("expected an error for invalid spec")
	}
}

// TestGenerateStarterConfig verifies GenerateStarterConfig
// produces a validated generator.yaml config from a spec.
func TestGenerateStarterConfig(t *testing.T) {
	cfg, version, _, err := GenerateStarterConfig(t.Context(), Source{Data: []byte(minimalSpec), Name: "spec.yaml"}, StarterOptions{ProviderName: "petstore"})
	if err != nil {
		t.Fatalf("GenerateStarterConfig returned error: %v", err)
	}
	if cfg == nil {
		t.Fatal("GenerateStarterConfig returned nil config")
	}
	if cfg.Provider.Name != "petstore" {
		t.Errorf("expected provider name petstore, got %q", cfg.Provider.Name)
	}
	if version != parser.Version3_0 {
		t.Errorf("expected Version3_0, got %v", version)
	}
}

// TestLoadRequestBodyWithName_ErrorAttribution verifies LoadNamedDocument
// attributes parse errors to the caller's name rather than the generic
// "request.yaml".
func TestLoadRequestBodyWithName_ErrorAttribution(t *testing.T) {
	_, err := LoadNamedDocument([]byte("---\na: 1\n---\nb: 2\n"), "", "real-spec.yaml")
	if err == nil {
		t.Fatal("expected a parse error for a multi-document YAML stream")
	}
	if !strings.Contains(err.Error(), "real-spec.yaml") {
		t.Errorf("error %q does not attribute the failure to the real name", err)
	}
}

// TestSchemaTypeString verifies schemaTypeString extracts a non-null type from
// a string, []any, or []string schema type.
func TestSchemaTypeString(t *testing.T) {
	if got := schemaTypeString(&parser.Schema{Type: "string"}); got != "string" {
		t.Errorf("string type: got %q", got)
	}
	if got := schemaTypeString(&parser.Schema{Type: []any{"null", "string"}}); got != "string" {
		t.Errorf("[]any type: got %q", got)
	}
	if got := schemaTypeString(&parser.Schema{Type: []string{"null", "integer"}}); got != "integer" {
		t.Errorf("[]string type: got %q", got)
	}
	if got := schemaTypeString(&parser.Schema{Type: []any{"null"}}); got != "" {
		t.Errorf("null-only type: got %q, want empty", got)
	}
	if got := schemaTypeString(&parser.Schema{Type: 42}); got != "" {
		t.Errorf("unsupported type: got %q, want empty", got)
	}
}

func boolPtr(b bool) *bool {
	return &b
}
