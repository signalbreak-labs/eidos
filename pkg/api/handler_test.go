package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/pipeline"
)

func TestValidate_ValidOpenAPI3JSON(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Pet Store", "version": "1.0.0"},
		"paths": {
			"/pets": {
				"post": {
					"operationId": "createPet",
					"responses": {"201": {"description": "created"}}
				}
			},
			"/pets/{id}": {
				"get": {
					"operationId": "getPet",
					"responses": {"200": {"description": "ok"}}
				}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if resp.Detected.Version != "3.0.1" {
		t.Errorf("expected version 3.0.1, got %q", resp.Detected.Version)
	}
	if resp.Detected.Operations != 2 {
		t.Errorf("expected 2 operations, got %d", resp.Detected.Operations)
	}
	if resp.IRPreview == nil {
		t.Fatal("expected IR preview")
	}
	if resp.IRPreview.Name != "pet-store" {
		t.Errorf("expected provider name pet-store, got %q", resp.IRPreview.Name)
	}
	if len(resp.IRPreview.DataSources) != 1 {
		t.Errorf("expected 1 data source, got %d", len(resp.IRPreview.DataSources))
	}
	// The spec has a create (POST /pets) and a read (GET /pets/{id}) but no
	// delete, so the group is not full CRUD: the create is reclassified as an
	// action rather than scaffolded as an empty resource.
	if len(resp.IRPreview.Resources) != 0 {
		t.Errorf("expected 0 resources, got %d", len(resp.IRPreview.Resources))
	}
	if len(resp.IRPreview.Actions) != 1 {
		t.Errorf("expected 1 action, got %d", len(resp.IRPreview.Actions))
	}
	if !strings.Contains(resp.SuggestedConfig, "name: pet-store") {
		t.Errorf("expected suggested config to contain provider name, got:\n%s", resp.SuggestedConfig)
	}
}

func TestValidate_ValidOpenAPI2YAML(t *testing.T) {
	body := []byte(`swagger: "2.0"
info:
  title: Widget API
  version: "1.0"
paths:
  /widgets:
    get:
      operationId: listWidgets
      responses:
        "200":
          description: ok
`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if resp.Detected.Version != "2.0" {
		t.Errorf("expected version 2.0, got %q", resp.Detected.Version)
	}
	if resp.Detected.DataSources != 1 {
		t.Errorf("expected 1 data source, got %d", resp.Detected.DataSources)
	}
}

func TestValidate_EmptyBody(t *testing.T) {
	resp := Validate([]byte{})
	if resp.Valid {
		t.Error("expected empty body to be invalid")
	}
	if len(resp.Diagnostics) == 0 {
		t.Fatal("expected diagnostics for empty body")
	}
	if resp.Diagnostics[0].Severity != diagnostics.Error.String() {
		t.Errorf("expected error severity, got %q", resp.Diagnostics[0].Severity)
	}
}

func TestValidate_MissingVersion(t *testing.T) {
	body := []byte(`{"info": {"title": "No Version"}}`)

	resp := Validate(body)
	if resp.Valid {
		t.Error("expected missing version to be invalid")
	}
	found := false
	for _, d := range resp.Diagnostics {
		if d.Summary == "Missing OpenAPI version" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected missing version diagnostic, got: %+v", resp.Diagnostics)
	}
}

func TestValidate_WithConfig(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Override API", "version": "1.0.0"},
		"config": "provider:\n  name: override-provider\n  version: \"2.0.0\"\n",
		"paths": {
			"/items": {
				"get": {
					"operationId": "listItems",
					"responses": {"200": {"description": "ok"}}
				}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if resp.IRPreview == nil || resp.IRPreview.Name != "override-provider" {
		t.Errorf("expected provider name override-provider, got %+v", resp.IRPreview)
	}
	if !strings.Contains(resp.SuggestedConfig, "name: override-provider") {
		t.Errorf("expected suggested config to use override name, got:\n%s", resp.SuggestedConfig)
	}
}

func TestValidate_ContentTypeRouting(t *testing.T) {
	yamlBody := []byte(`openapi: 3.0.0
info:
  title: YAML API
  version: "1.0.0"
paths:
  /items:
    get:
      operationId: listItems
      responses:
        "200":
          description: ok
`)
	jsonBody := []byte(`{"openapi": "3.0.0", "info": {"title": "JSON API", "version": "1.0.0"}, "paths": {"/items": {"get": {"operationId": "listItems", "responses": {"200": {"description": "ok"}}}}}}`)

	yamlResp := ValidateWithContentType(yamlBody, "application/yaml")
	if !yamlResp.Valid {
		t.Fatalf("expected YAML Content-Type to parse, got diagnostics: %+v", yamlResp.Diagnostics)
	}
	if yamlResp.Detected.Version != "3.0.0" {
		t.Errorf("expected version 3.0.0, got %q", yamlResp.Detected.Version)
	}

	jsonResp := ValidateWithContentType(jsonBody, "application/json")
	if !jsonResp.Valid {
		t.Fatalf("expected JSON Content-Type to parse, got diagnostics: %+v", jsonResp.Diagnostics)
	}
	if jsonResp.Detected.Version != "3.0.0" {
		t.Errorf("expected version 3.0.0, got %q", jsonResp.Detected.Version)
	}

	// A flow-style YAML document that starts with '{' should be routed to the YAML
	// parser when the caller declares an application/yaml media type. The scenario
	// is confirmed by the absence of any request.json error: either the document
	// parses (valid) or it fails inside the YAML parser with a request.yaml error.
	// Both prove YAML routing; only a request.json error would mean JSON routing.
	// Previously the valid case returned early and asserted nothing.
	flowYAML := []byte(`{openapi: "3.0.0", info: {title: Flow, version: "1.0.0"}, paths: {}}`)
	flowResp := ValidateWithContentType(flowYAML, "application/yaml")
	for _, d := range flowResp.Diagnostics {
		if d.Summary == "Failed to parse request body" && strings.Contains(d.Detail, "request.json") {
			t.Errorf("flow-style YAML with application/yaml Content-Type was routed to JSON parser: %s", d.Detail)
		}
	}
}

func TestValidate_OpenAPI31_SchemaAndSecurityFeatures(t *testing.T) {
	body := []byte(`{
		"openapi": "3.1.0",
		"info": {"title": "Schema Feature API", "version": "1.0.0"},
		"paths": {
			"/pets/{id}": {
				"get": {
					"operationId": "getPet",
					"responses": {"200": {"description": "ok"}}
				}
			}
		},
		"components": {
			"schemas": {
				"Pet": {
					"oneOf": [
						{"$ref": "#/components/schemas/Cat"},
						{"$ref": "#/components/schemas/Dog"}
					],
					"discriminator": {"propertyName": "petType"}
				},
				"Cat": {
					"allOf": [{"$ref": "#/components/schemas/PetBase"}],
					"properties": {"name": {"type": "string"}}
				},
				"Dog": {
					"anyOf": [{"$ref": "#/components/schemas/PetBase"}],
					"properties": {"breed": {"type": "string"}}
				},
				"PetBase": {
					"type": "object",
					"properties": {
						"secret": {"type": "string", "writeOnly": true},
						"id": {"type": "string", "readOnly": true},
						"nickname": {"type": ["string", "null"], "nullable": true}
					}
				}
			},
			"securitySchemes": {
				"apiKey": {"type": "apiKey", "in": "header", "name": "X-API-Key"},
				"oauth2": {
					"type": "oauth2",
					"flows": {
						"clientCredentials": {"tokenUrl": "https://example.com/token", "scopes": {"read": "read access"}}
					}
				}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if resp.Detected.Version != "3.1.0" {
		t.Errorf("expected version 3.1.0, got %q", resp.Detected.Version)
	}
	if resp.Detected.Operations != 1 {
		t.Errorf("expected 1 operation, got %d", resp.Detected.Operations)
	}
	if resp.Detected.DataSources != 1 {
		t.Errorf("expected 1 data source, got %d", resp.Detected.DataSources)
	}
	if resp.Detected.Schemas != 4 {
		t.Errorf("expected 4 schemas, got %d", resp.Detected.Schemas)
	}
	if resp.Detected.SchemasWithOneOf != 1 {
		t.Errorf("expected 1 schema with oneOf, got %d", resp.Detected.SchemasWithOneOf)
	}
	if resp.Detected.SchemasWithAllOf != 1 {
		t.Errorf("expected 1 schema with allOf, got %d", resp.Detected.SchemasWithAllOf)
	}
	if resp.Detected.SchemasWithAnyOf != 1 {
		t.Errorf("expected 1 schema with anyOf, got %d", resp.Detected.SchemasWithAnyOf)
	}
	if resp.Detected.WriteOnlyAttributes != 1 {
		t.Errorf("expected 1 write-only attribute, got %d", resp.Detected.WriteOnlyAttributes)
	}
	if resp.Detected.ReadOnlyAttributes != 1 {
		t.Errorf("expected 1 read-only attribute, got %d", resp.Detected.ReadOnlyAttributes)
	}
	if resp.Detected.NullableAttributes != 1 {
		t.Errorf("expected 1 nullable attribute, got %d", resp.Detected.NullableAttributes)
	}
	if resp.Detected.SecuritySchemes != 2 {
		t.Errorf("expected 2 security schemes, got %d", resp.Detected.SecuritySchemes)
	}
	if resp.Detected.PolymorphismStrategy != "dynamic_union" {
		t.Errorf("expected polymorphism strategy dynamic_union, got %q", resp.Detected.PolymorphismStrategy)
	}
	if resp.IRPreview == nil {
		t.Fatal("expected IR preview")
	}
	if len(resp.IRPreview.SecurityIR.Schemes) != 2 {
		t.Errorf("expected 2 security schemes in IR preview, got %d", len(resp.IRPreview.SecurityIR.Schemes))
	}
	if len(resp.IRPreview.SecurityIR.Schemes) == 2 {
		if resp.IRPreview.SecurityIR.Schemes[0].Name != "apiKey" {
			t.Errorf("expected first scheme apiKey, got %q", resp.IRPreview.SecurityIR.Schemes[0].Name)
		}
		if resp.IRPreview.SecurityIR.Schemes[1].Name != "oauth2" {
			t.Errorf("expected second scheme oauth2, got %q", resp.IRPreview.SecurityIR.Schemes[1].Name)
		}
	}
}

func TestValidate_OptInConstructsAndProviderSettings(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Opt-In API", "version": "1.0.0"},
		"config": "provider:\n  name: optin-provider\n  version: \"2.0.0\"\npagination:\n  style: offset\n  page_param: page\nlogging:\n  enabled: true\ngenerate_terraform_tests: true\nresource_overrides:\n  - schema: Pet\n    import_format: \"{id}\"\n    state_upgrades:\n      - from: 0\n        renames:\n          old_name: name\naction_overrides:\n  - operation: adoptPet\n    name: adopt\nephemeral_resource_overrides:\n  - operation: getToken\n    name: api_token\nlist_resource_overrides:\n  - resource: Pet\n    operation: listPets\nfunction_overrides:\n  - operation: lookupPet\n    name: lookup\n    arguments:\n      - name: pet_id\n        type: string\n",
		"paths": {
			"/pets": {
				"get": {"operationId": "listPets", "responses": {"200": {"description": "ok", "content": {"application/json": {"schema": {"type": "array", "items": {"$ref": "#/components/schemas/Pet"}}}}}}},
				"post": {"operationId": "createPet", "requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/Pet"}}}}, "responses": {"201": {"description": "ok"}}}
			},
			"/pets/{id}": {
				"parameters": [{"name": "id", "in": "path", "required": true, "schema": {"type": "string"}}],
				"get": {"operationId": "getPet", "responses": {"200": {"description": "ok", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/Pet"}}}}}},
				"delete": {"operationId": "deletePet", "responses": {"204": {"description": "ok"}}}
			},
			"/pets/{id}/adopt": {
				"parameters": [{"name": "id", "in": "path", "required": true, "schema": {"type": "string"}}],
				"post": {"operationId": "adoptPet", "responses": {"204": {"description": "ok"}}}
			},
			"/auth": {"post": {"operationId": "getToken", "responses": {"200": {"description": "ok"}}}},
			"/pet-names": {"get": {"operationId": "lookupPet", "responses": {"200": {"description": "ok"}}}}
		},
		"components": {"schemas": {"Pet": {"type": "object", "required": ["name"], "properties": {"id": {"type": "string"}, "name": {"type": "string"}}}}}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if resp.IRPreview == nil || resp.IRPreview.Name != "optin-provider" {
		t.Errorf("expected provider name optin-provider, got %+v", resp.IRPreview)
	}
	if resp.Detected.Actions != 1 {
		t.Errorf("expected 1 action, got %d", resp.Detected.Actions)
	}
	if resp.Detected.EphemeralResources != 1 {
		t.Errorf("expected 1 ephemeral resource, got %d", resp.Detected.EphemeralResources)
	}
	if resp.Detected.ListResources != 1 {
		t.Errorf("expected 1 list resource, got %d", resp.Detected.ListResources)
	}
	if resp.Detected.Functions != 1 {
		t.Errorf("expected 1 function, got %d", resp.Detected.Functions)
	}
	if resp.Detected.StateUpgraders != 1 {
		t.Errorf("expected 1 state upgrader, got %d", resp.Detected.StateUpgraders)
	}
	if resp.Detected.PaginationStyle != "offset" {
		t.Errorf("expected pagination style offset, got %q", resp.Detected.PaginationStyle)
	}
	if resp.Detected.ImportableResources != 1 {
		t.Errorf("expected the pet resource to be importable, got %d importable resources", resp.Detected.ImportableResources)
	}
	if !resp.Detected.GenerateTerraformTests {
		t.Error("expected generate_terraform_tests to be true")
	}
	if !resp.Detected.LoggingEnabled {
		t.Error("expected logging_enabled to be true")
	}
	if len(resp.IRPreview.Actions) != 1 || resp.IRPreview.Actions[0].Name != "adopt" {
		t.Errorf("expected action preview adopt, got %+v", resp.IRPreview.Actions)
	}
	if len(resp.IRPreview.EphemeralResources) != 1 || resp.IRPreview.EphemeralResources[0].Name != "api_token" {
		t.Errorf("expected ephemeral resource preview api_token, got %+v", resp.IRPreview.EphemeralResources)
	}
	if len(resp.IRPreview.ListResources) != 1 || resp.IRPreview.ListResources[0].Name != "pet" {
		t.Errorf("expected list resource preview pet, got %+v", resp.IRPreview.ListResources)
	}
	if len(resp.IRPreview.Functions) != 1 || resp.IRPreview.Functions[0].Name != "lookup" {
		t.Errorf("expected function preview lookup, got %+v", resp.IRPreview.Functions)
	}
	if len(resp.IRPreview.Functions[0].Arguments) != 1 || resp.IRPreview.Functions[0].Arguments[0].Name != "pet_id" {
		t.Errorf("expected function argument pet_id, got %+v", resp.IRPreview.Functions[0].Arguments)
	}
	if resp.IRPreview.Functions[0].Arguments[0].Schema.Type != "string" {
		t.Errorf("expected function argument type string, got %q", resp.IRPreview.Functions[0].Arguments[0].Schema.Type)
	}
}

// TestValidate_DuplicateOperationIdFailsLoud verifies that two operations
// sharing an operationId (which normalize to the same construct name) produce
// an error diagnostic instead of a confusing "duplicate output path" error from
// the generator.
func TestValidate_DuplicateOperationIdFailsLoud(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Dup API", "version": "1.0.0"},
		"paths": {
			"/snmp/throttle": {
				"put": {
					"operationId": "redefineSnmpThrottleConfig",
					"responses": {"200": {"description": "ok"}}
				}
			},
			"/system/snmp/throttle": {
				"put": {
					"operationId": "redefineSnmpThrottleConfig",
					"responses": {"200": {"description": "ok"}}
				}
			}
		}
	}`)

	resp := Validate(body)
	if resp.Valid {
		t.Fatalf("expected invalid response for duplicate operationId, got valid: %+v", resp.Diagnostics)
	}
	found := false
	for _, d := range resp.Diagnostics {
		if d.Severity == diagnostics.Error.String() && strings.Contains(d.Summary, "duplicate action name") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected duplicate action name error diagnostic, got %+v", resp.Diagnostics)
	}
}

// TestValidate_DuplicateOperationIdResolvedByMethodPathOverride verifies that a
// generator.yaml action override matching by "METHOD /path" renames one of two
// colliding operations (which share an operationId) so the duplicate diagnostic
// clears and both actions are emitted with distinct names.
func TestValidate_DuplicateOperationIdResolvedByMethodPathOverride(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Dup API", "version": "1.0.0"},
		"config": "provider:\n  name: dup-provider\n  version: \"1.0.0\"\naction_overrides:\n  - operation: \"PUT /system/snmp/throttle\"\n    name: redefine_system_snmp_throttle_config\n",
		"paths": {
			"/snmp/throttle": {
				"put": {
					"operationId": "redefineSnmpThrottleConfig",
					"responses": {"200": {"description": "ok"}}
				}
			},
			"/system/snmp/throttle": {
				"put": {
					"operationId": "redefineSnmpThrottleConfig",
					"responses": {"200": {"description": "ok"}}
				}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if len(resp.IRPreview.Actions) != 2 {
		t.Fatalf("expected 2 actions, got %d", len(resp.IRPreview.Actions))
	}
	names := make(map[string]bool, 2)
	for _, a := range resp.IRPreview.Actions {
		names[a.Name] = true
	}
	if !names["redefine_snmp_throttle_config"] || !names["redefine_system_snmp_throttle_config"] {
		t.Errorf("expected both disambiguated action names, got %v", names)
	}
}

func TestValidate_ResourceOverridesAreApplied(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Override API", "version": "1.0.0"},
		"config": "provider:\n  name: override-api\n  version: \"1.0.0\"\nresource_overrides:\n  - operation: createPet\n    id_attribute: pet_id\n    import_format: \"{petId}\"\n",
		"paths": {
			"/pets": {
				"post": {
					"operationId": "createPet",
					"responses": {"201": {"description": "created"}}
				}
			},
			"/pets/{id}": {
				"get": {
					"operationId": "getPet",
					"responses": {"200": {"description": "ok", "content": {"application/json": {"schema": {"type": "object", "properties": {"id": {"type": "string"}, "petId": {"type": "string"}}}}}}}
				},
				"delete": {
					"operationId": "deletePet",
					"responses": {"204": {"description": "deleted"}}
				}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if resp.IRPreview == nil {
		t.Fatal("expected IR preview")
	}
	// The spec is full CRUD (create + read + delete), so the resource is
	// inferred and the id_attribute/import_format overrides apply to it.
	if len(resp.IRPreview.Resources) != 1 {
		t.Fatalf("expected 1 resource, got %d", len(resp.IRPreview.Resources))
	}
	res := resp.IRPreview.Resources[0]
	if res.IDAttribute != "pet_id" {
		t.Errorf("expected id_attribute override pet_id, got %q", res.IDAttribute)
	}
	if res.ImportIDFormat != "{pet_id}" {
		t.Errorf("expected import_format override {pet_id}, got %q", res.ImportIDFormat)
	}
}

// TestValidate_WebhooksNotMappedToProviderOperations verifies the fix:
// OpenAPI 3.1 webhook operations describe callbacks the API provider makes to
// the client, not endpoints the server exposes, so they must not classify as
// provider-side operations (a webhook POST would otherwise become a wired
// action calling a path the server does not host). Each webhook is surfaced
// with a fail-loud warning instead.
func TestValidate_WebhooksNotMappedToProviderOperations(t *testing.T) {
	body := []byte(`{
		"openapi": "3.1.0",
		"info": {"title": "Webhooks API", "version": "1.0.0"},
		"webhooks": {
			"newPet": {
				"post": {
					"operationId": "receiveNewPet",
					"responses": {"200": {"description": "received"}}
				}
			}
		},
		"paths": {
			"/pets": {
				"get": {
					"operationId": "listPets",
					"responses": {"200": {"description": "ok"}}
				}
			}
		}
	}`)

	resp := Validate(body)
	// A warning is non-blocking: the provider is still generated.
	if !resp.Valid {
		t.Fatalf("expected valid response (warning, not error), got diagnostics: %+v", resp.Diagnostics)
	}
	if resp.IRPreview == nil {
		t.Fatal("expected an IR preview")
	}
	// The webhook POST must not become a provider-side action.
	if len(resp.IRPreview.Actions) != 0 {
		t.Errorf("expected 0 actions (a webhook POST is not a provider endpoint), got %d", len(resp.IRPreview.Actions))
	}
	for _, a := range resp.IRPreview.Actions {
		if a.SourceOperation == "receiveNewPet" {
			t.Errorf("webhook operation receiveNewPet was classified as a provider-side action")
		}
	}
	// The real path still classifies normally.
	if len(resp.IRPreview.DataSources) != 1 {
		t.Errorf("expected 1 data source from the real path, got %d", len(resp.IRPreview.DataSources))
	}
	// A fail-loud warning names the webhook.
	var sawWebhookWarning bool
	for _, d := range resp.Diagnostics {
		if d.Severity == diagnostics.Warning.String() && strings.Contains(d.Summary, "webhook") && strings.Contains(d.Summary, "newPet") {
			sawWebhookWarning = true
		}
	}
	if !sawWebhookWarning {
		t.Errorf("expected a warning naming webhook newPet, got diagnostics: %+v", resp.Diagnostics)
	}
}

// TestValidate_ActionOverrideUnclaimedStillEmitted asserts that an action
// override for an operation no resource consumes still appends an action (the
// override is a legitimate declaration, not a double-claim).
func TestValidate_ActionOverrideUnclaimedStillEmitted(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Unclaimed Action API", "version": "1.0.0"},
		"config": "provider:\n  name: unclaimed-action-api\n  version: \"1.0.0\"\naction_overrides:\n  - operation: resetPet\n    name: reset_pet\n",
		"paths": {
			"/pets": {
				"post": {
					"operationId": "createPet",
					"responses": {"201": {"description": "created"}}
				}
			},
			"/pets/{id}": {
				"get": {
					"operationId": "getPet",
					"responses": {"200": {"description": "ok"}}
				},
				"delete": {
					"operationId": "deletePet",
					"responses": {"204": {"description": "deleted"}}
				}
			},
			"/pets/{id}:reset": {
				"post": {
					"operationId": "resetPet",
					"responses": {"200": {"description": "ok"}}
				}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if resp.IRPreview == nil {
		t.Fatal("expected an IR preview")
	}
	for _, d := range resp.Diagnostics {
		if strings.Contains(d.Summary, "already claimed by a resource") {
			t.Fatalf("an unclaimed operation must not trigger the double-claim warning, got: %+v", d)
		}
	}
	var sawReset bool
	for _, a := range resp.IRPreview.Actions {
		if a.SourceOperation == "resetPet" {
			sawReset = true
		}
	}
	if !sawReset {
		t.Errorf("expected an action for unclaimed operation resetPet, got actions: %+v", resp.IRPreview.Actions)
	}
}

// TestValidate_MultiBearerSchemesQualifyAuthAttributes asserts that a spec
// declaring several HTTP bearer schemes yields distinct, scheme-qualified
// provider-config attributes (e.g. account_token + agent_token) instead of
// collapsing onto a single bearer_token. This is the SpaceTraders auth fix: two
// bearer schemes map to two attributes so per-scheme tokens are set
// independently and per-operation WithSchemes selection is meaningful.
func TestValidate_MultiBearerSchemesQualifyAuthAttributes(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Multi Bearer API", "version": "1.0.0"},
		"paths": {
			"/me": {
				"get": {
					"operationId": "getMe",
					"security": [{"AccountToken": []}],
					"responses": {"200": {"description": "ok"}}
				}
			}
		},
		"components": {
			"securitySchemes": {
				"AccountToken": {"type": "http", "scheme": "bearer"},
				"AgentToken": {"type": "http", "scheme": "bearer"}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if resp.IRPreview == nil {
		t.Fatal("expected an IR preview")
	}

	var sawAccount, sawAgent bool
	for _, a := range resp.IRPreview.ConfigSchema.Attributes {
		switch a.Name {
		case "account_token":
			sawAccount = true
			if !a.Sensitive {
				t.Error("account_token must be a sensitive attribute")
			}
		case "agent_token":
			sawAgent = true
			if !a.Sensitive {
				t.Error("agent_token must be a sensitive attribute")
			}
		case "bearer_token":
			t.Error("multi-bearer spec must not expose a generic bearer_token attribute")
		}
	}
	if !sawAccount || !sawAgent {
		t.Errorf("expected both account_token and agent_token config attributes, got: %+v", resp.IRPreview.ConfigSchema.Attributes)
	}
}

// TestValidate_DetectedMatchesIRPreviewConstructCounts asserts that the
// `detected` construct counts and the `ir_preview` construct slices report the
// same numbers for a spec whose operations classify into resources, data
// sources, actions, ephemeral resources, and functions — the consistency
// regression.
func TestValidate_DetectedMatchesIRPreviewConstructCounts(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Mixed API", "version": "1.0.0"},
		"paths": {
			"/pets": {
				"get": {"operationId": "listPets", "responses": {"200": {"description": "ok"}}},
				"post": {"operationId": "createPet", "responses": {"201": {"description": "ok"}}}
			},
			"/pets/{id}": {
				"get": {"operationId": "getPet", "responses": {"200": {"description": "ok"}}}
			},
			"/pets/{id}:adopt": {
				"post": {"operationId": "adoptPet", "responses": {"200": {"description": "ok"}}}
			},
			"/pets/search": {
				"get": {"operationId": "searchPets", "responses": {"200": {"description": "ok"}}}
			},
			"/tokens": {
				"post": {"operationId": "createToken", "responses": {"201": {"description": "ok"}}}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if resp.IRPreview == nil {
		t.Fatal("expected IR preview")
	}
	if resp.Detected.Resources != len(resp.IRPreview.Resources) {
		t.Errorf("detected.Resources=%d != ir_preview.Resources=%d", resp.Detected.Resources, len(resp.IRPreview.Resources))
	}
	if resp.Detected.DataSources != len(resp.IRPreview.DataSources) {
		t.Errorf("detected.DataSources=%d != ir_preview.DataSources=%d", resp.Detected.DataSources, len(resp.IRPreview.DataSources))
	}
	if resp.Detected.Actions != len(resp.IRPreview.Actions) {
		t.Errorf("detected.Actions=%d != ir_preview.Actions=%d", resp.Detected.Actions, len(resp.IRPreview.Actions))
	}
	if resp.Detected.EphemeralResources != len(resp.IRPreview.EphemeralResources) {
		t.Errorf("detected.Ephemeral=%d != ir_preview.Ephemeral=%d", resp.Detected.EphemeralResources, len(resp.IRPreview.EphemeralResources))
	}
	if resp.Detected.Functions != len(resp.IRPreview.Functions) {
		t.Errorf("detected.Functions=%d != ir_preview.Functions=%d", resp.Detected.Functions, len(resp.IRPreview.Functions))
	}
	// Sanity: the spec must actually exercise the non-resource kinds, else the
	// test above passes vacuously.
	if len(resp.IRPreview.Functions) == 0 && len(resp.IRPreview.EphemeralResources) == 0 && len(resp.IRPreview.Actions) == 0 {
		t.Fatal("spec failed to produce any action/ephemeral/function constructs; test is vacuous")
	}
}

// A canceled context stops the pipeline.
func TestValidateSpec_CanceledAborts(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	body := []byte(`{"openapi":"3.0.1","info":{"title":"X","version":"1"},"paths":{}}`)
	resp := ValidateSpec(ctx, pipeline.Source{Data: body}, nil)

	if resp.Valid {
		t.Fatal("expected canceled context to produce an invalid response")
	}
	found := false
	for _, d := range resp.Diagnostics {
		if d.Summary == "Request canceled" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected a Request canceled diagnostic, got %+v", resp.Diagnostics)
	}
}

// TestValidate_YAMLMislabeledAsJSONFallsBack checks that a YAML spec body
// sent with Content-Type: application/json (a mislabeled HTTP response, or a
// client that always tags bodies as JSON) would previously be rejected by the
// JSON parser. The JSON-first attempt must fall back to YAML for a document
// that the YAML parser recognizes as an OpenAPI root. Genuine JSON is
// unaffected (the YAML parser is a JSON superset, so the fallback can never
// mis-parse a document that was really JSON).
func TestValidate_YAMLMislabeledAsJSONFallsBack(t *testing.T) {
	// Block-style YAML spec, deliberately tagged as JSON by the caller.
	body := []byte("openapi: 3.0.1\ninfo:\n  title: X\n  version: '1'\npaths: {}\n")
	resp := ValidateWithContentType(body, "application/json")
	if !resp.Valid {
		t.Fatalf("expected YAML fallback to validate, diagnostics = %+v", resp.Diagnostics)
	}

	// Genuine JSON must still parse on the JSON path (no fallback triggered).
	jsonBody := []byte(`{"openapi":"3.0.1","info":{"title":"X","version":"1"},"paths":{}}`)
	resp = ValidateWithContentType(jsonBody, "application/json")
	if !resp.Valid {
		t.Fatalf("expected genuine JSON to validate, diagnostics = %+v", resp.Diagnostics)
	}
}

func TestValidate_InvalidConfig(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Bad Config", "version": "1.0.0"},
		"config": "provider:\n  version: \"1.0.0\"\n",
		"paths": {
			"/items": {
				"get": {
					"operationId": "listItems",
					"responses": {"200": {"description": "ok"}}
				}
			}
		}
	}`)

	resp := Validate(body)
	if resp.Valid {
		t.Error("expected invalid config to make response invalid")
	}
	found := false
	for _, d := range resp.Diagnostics {
		if d.Summary == "Invalid generator.yaml config" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected invalid config diagnostic, got: %+v", resp.Diagnostics)
	}
}

func TestValidate_ConfigTypeMismatch(t *testing.T) {
	tests := []struct {
		name   string
		config string
		want   string
	}{
		{"object config", `{"provider": {"name": "x"}}`, "mapping/object"},
		{"array config", `[]`, "array"},
		{"number config", `42`, "non-string scalar"},
		{"boolean config", `true`, "non-string scalar"},
		{"null config", `null`, "non-string scalar"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := []byte(fmt.Sprintf(`{
				"openapi": "3.0.1",
				"info": {"title": "Type Mismatch", "version": "1.0.0"},
				"config": %s,
				"paths": {
					"/items": {
						"get": {"operationId": "listItems", "responses": {"200": {"description": "ok"}}}
					}
				}
			}`, tt.config))

			resp := Validate(body)
			if resp.Valid {
				t.Error("expected non-string config to make response invalid")
			}
			found := false
			for _, d := range resp.Diagnostics {
				if d.Summary == "Invalid config field type" && strings.Contains(d.Detail, tt.want) {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("expected config type mismatch diagnostic for %s, got: %+v", tt.want, resp.Diagnostics)
			}
		})
	}

	t.Run("string scalar with null byte", func(t *testing.T) {
		// json.Marshal encodes a NUL byte as the escaped JSON \u0000 sequence,
		// keeping the illegal source byte out of the test file while still
		// sending a control character through the validate pipeline.
		configValue, err := json.Marshal("\x00")
		if err != nil {
			t.Fatalf("failed to marshal control-char config value: %v", err)
		}
		body := []byte(fmt.Sprintf(`{
			"openapi": "3.0.1",
			"info": {"title": "Control Char", "version": "1.0.0"},
			"config": %s,
			"paths": {
				"/items": {
					"get": {"operationId": "listItems", "responses": {"200": {"description": "ok"}}}
				}
			}
		}`, configValue))

		resp := Validate(body)
		if resp.Valid {
			t.Error("expected control-character config to make response invalid")
		}
		found := false
		for _, d := range resp.Diagnostics {
			if d.Summary == "Invalid generator.yaml config" {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected invalid config diagnostic for control-character string, got: %+v", resp.Diagnostics)
		}
	})
}

func TestValidate_CRUDMappingByMethod(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "CRUD API", "version": "1.0.0"},
		"paths": {
			"/pets": {
				"post": {"operationId": "createPet", "responses": {"201": {"description": "created"}}}
			},
			"/pets/{id}": {
				"get": {"operationId": "getPet", "responses": {"200": {"description": "ok"}}},
				"put": {"operationId": "updatePet", "responses": {"200": {"description": "ok"}}},
				"patch": {"operationId": "patchPet", "responses": {"200": {"description": "ok"}}},
				"delete": {"operationId": "deletePet", "responses": {"204": {"description": "deleted"}}}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	// A full CRUD group (create + read + update + delete) becomes a single
	// grouped resource whose CRUD mapping binds each lifecycle method to the
	// right HTTP verb.
	if len(resp.IRPreview.Resources) != 1 {
		t.Fatalf("expected 1 grouped resource, got %d", len(resp.IRPreview.Resources))
	}
	r := resp.IRPreview.Resources[0]
	if r.CRUDMapping.Create.Method != http.MethodPost {
		t.Errorf("expected POST create mapping, got %+v", r.CRUDMapping.Create)
	}
	if r.CRUDMapping.Read.Method != http.MethodGet {
		t.Errorf("expected GET read mapping, got %+v", r.CRUDMapping.Read)
	}
	if r.CRUDMapping.Update == nil || r.CRUDMapping.Update.Method != http.MethodPut {
		t.Errorf("expected PUT update mapping, got %+v", r.CRUDMapping.Update)
	}
	if r.CRUDMapping.Delete.Method != http.MethodDelete {
		t.Errorf("expected DELETE delete mapping, got %+v", r.CRUDMapping.Delete)
	}
	// The PATCH is the partial update; with a PUT present it is subsumed by the
	// grouped resource's Update and consumed, so it is not double-emitted as a
	// separate action or scaffolded as an empty resource.
	if len(resp.IRPreview.Actions) != 0 {
		t.Fatalf("expected 0 actions, got %d", len(resp.IRPreview.Actions))
	}
	// The consumed PATCH is the only silent operation drop left in the pipeline,
	// so it must surface as a Warning naming the operation (AGENTS.md "fail
	// loud, never silently") instead of vanishing without a trace.
	var patchWarned bool
	for _, d := range resp.Diagnostics {
		if d.Severity == diagnostics.Warning.String() &&
			strings.Contains(d.Summary, "shadowed by the sibling PUT") &&
			strings.Contains(d.Summary, "patchPet") {
			patchWarned = true
		}
	}
	if !patchWarned {
		t.Errorf("expected a Warning that patchPet is shadowed by the sibling PUT, got: %+v", resp.Diagnostics)
	}
}

// TestValidate_DeprecatedOperationSurfacesOnResource checks that a full CRUD
// group whose create operation declares deprecated: true produces a managed
// resource carrying a DeprecationMessage, so the flag reaches the generated
// schema.
func TestValidate_DeprecatedOperationSurfacesOnResource(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "CRUD API", "version": "1.0.0"},
		"paths": {
			"/pets": {
				"post": {"operationId": "createPet", "deprecated": true, "responses": {"201": {"description": "created"}}}
			},
			"/pets/{id}": {
				"get": {"operationId": "getPet", "responses": {"200": {"description": "ok"}}},
				"delete": {"operationId": "deletePet", "responses": {"204": {"description": "deleted"}}}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if len(resp.IRPreview.Resources) != 1 {
		t.Fatalf("expected 1 grouped resource, got %d", len(resp.IRPreview.Resources))
	}
	r := resp.IRPreview.Resources[0]
	if r.DeprecationMessage == "" {
		t.Errorf("expected resource DeprecationMessage, got empty")
	}
}

// TestValidate_DeprecatedOperationSurfacesOnDataSource checks that a GET
// operation declared deprecated: true produces a data source carrying a
// DeprecationMessage.
func TestValidate_DeprecatedOperationSurfacesOnDataSource(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Read API", "version": "1.0.0"},
		"paths": {
			"/pets/{id}": {
				"get": {"operationId": "getPet", "deprecated": true, "responses": {"200": {"description": "ok"}}}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if len(resp.IRPreview.DataSources) != 1 {
		t.Fatalf("expected 1 data source, got %d", len(resp.IRPreview.DataSources))
	}
	ds := resp.IRPreview.DataSources[0]
	if ds.DeprecationMessage == "" {
		t.Errorf("expected data source DeprecationMessage, got empty")
	}
}

// TestValidate_DeprecatedParameterSurfacesOnDataSource checks that a data
// source whose query parameter declares deprecated: true exposes the parameter
// as a deprecated input attribute.
func TestValidate_DeprecatedParameterSurfacesOnDataSource(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Read API", "version": "1.0.0"},
		"paths": {
			"/pets": {
				"get": {
					"operationId": "listPets",
					"parameters": [
						{"name": "limit", "in": "query", "deprecated": true, "schema": {"type": "integer"}}
					],
					"responses": {"200": {"description": "ok", "content": {"application/json": {"schema": {"type": "array", "items": {"type": "string"}}}}}}
				}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if len(resp.IRPreview.DataSources) != 1 {
		t.Fatalf("expected 1 data source, got %d", len(resp.IRPreview.DataSources))
	}
	ds := resp.IRPreview.DataSources[0]
	var limit *ir.AttributeIR
	for i := range ds.Schema.Attributes {
		if ds.Schema.Attributes[i].Name == "limit" {
			limit = &ds.Schema.Attributes[i]
		}
	}
	if limit == nil {
		t.Fatalf("expected a limit attribute, got %+v", ds.Schema.Attributes)
	}
	if !limit.Deprecated {
		t.Errorf("expected limit attribute to be Deprecated")
	}
	if limit.DeprecationMessage == "" {
		t.Errorf("expected limit attribute to carry a DeprecationMessage")
	}
}

// TestValidate_PutAsCreate exercises the default-on PUT-as-create inference: a
// CRUD group with an instance PUT+GET+DELETE and no collection POST becomes a
// wired managed resource whose Create is the PUT (upsert), the identifier
// attribute is Required, and an Info diagnostic surfaces the inference. The
// kill-switch (use_put_as_create: false) reverts to legacy behavior: the group
// is not emitted as a resource and no Info diagnostic is produced.
func TestValidate_PutAsCreate(t *testing.T) {
	spec := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Upsert API", "version": "1.0.0"},
		"paths": {
			"/alarms/{alarmId}": {
				"get": {
					"operationId": "getAlarm",
					"parameters": [{"name": "alarmId", "in": "path", "required": true, "schema": {"type": "string"}}],
					"responses": {"200": {"description": "ok", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/Alarm"}}}}}
				},
				"put": {
					"operationId": "upsertAlarm",
					"parameters": [{"name": "alarmId", "in": "path", "required": true, "schema": {"type": "string"}}],
					"requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/AlarmInput"}}}},
					"responses": {"200": {"description": "ok", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/Alarm"}}}}}
				},
				"delete": {
					"operationId": "deleteAlarm",
					"parameters": [{"name": "alarmId", "in": "path", "required": true, "schema": {"type": "string"}}],
					"responses": {"204": {"description": "deleted"}}
				}
			}
		},
		"components": {
			"schemas": {
				"Alarm": {"type": "object", "required": ["id", "name"], "properties": {"id": {"type": "string"}, "name": {"type": "string"}}},
				"AlarmInput": {"type": "object", "required": ["name"], "properties": {"name": {"type": "string"}}}
			}
		}
	}`)

	t.Run("default-on wires PUT as create", func(t *testing.T) {
		resp := Validate(spec)
		if !resp.Valid {
			t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
		}
		if len(resp.IRPreview.Resources) != 1 {
			t.Fatalf("expected 1 grouped resource, got %d", len(resp.IRPreview.Resources))
		}
		r := resp.IRPreview.Resources[0]
		if r.CRUDMapping.Create.Method != http.MethodPut {
			t.Errorf("expected PUT create mapping, got %+v", r.CRUDMapping.Create)
		}
		if r.CRUDMapping.Create.PathTemplate != "/alarms/{alarmId}" {
			t.Errorf("expected create path /alarms/{alarmId}, got %q", r.CRUDMapping.Create.PathTemplate)
		}
		// The identifier attribute is Required so the wired Create body fills the
		// path placeholder with a practitioner-supplied value (not a null Computed id).
		var idAttr *ir.AttributeIR
		for i := range r.Schema.Attributes {
			if r.Schema.Attributes[i].Name == "id" {
				idAttr = &r.Schema.Attributes[i]
				break
			}
		}
		if idAttr == nil {
			t.Fatalf("no id attribute in schema: %+v", r.Schema.Attributes)
		}
		if !idAttr.Required || idAttr.Computed {
			t.Errorf("PUT-as-create id must be Required (not Computed): got Required=%v Computed=%v", idAttr.Required, idAttr.Computed)
		}
		// An Info diagnostic surfaces the inference (fail-loud, never silent).
		var info *DiagnosticJSON
		for i := range resp.Diagnostics {
			if resp.Diagnostics[i].Severity == diagnostics.Info.String() && strings.Contains(resp.Diagnostics[i].Summary, "using PUT /alarms/{alarmId} as Create") {
				info = &resp.Diagnostics[i]
				break
			}
		}
		if info == nil {
			t.Fatalf("expected an Info diagnostic naming the PUT create path, got: %+v", resp.Diagnostics)
		}
		if !strings.Contains(info.Detail, "use_put_as_create: false") || !strings.Contains(info.Detail, "skip: true") {
			t.Errorf("Info diagnostic detail should name both escape hatches, got: %q", info.Detail)
		}
	})

	t.Run("kill-switch reverts to legacy scaffold", func(t *testing.T) {
		body := []byte(`{
			"openapi": "3.0.1",
			"info": {"title": "Upsert API", "version": "1.0.0"},
			"config": "provider:\n  name: upsert-api\n  version: \"1.0.0\"\nuse_put_as_create: false\n",
			"paths": {
				"/alarms/{alarmId}": {
					"get": {"operationId": "getAlarm", "parameters": [{"name": "alarmId", "in": "path", "required": true, "schema": {"type": "string"}}], "responses": {"200": {"description": "ok"}}},
					"put": {"operationId": "upsertAlarm", "parameters": [{"name": "alarmId", "in": "path", "required": true, "schema": {"type": "string"}}], "responses": {"200": {"description": "ok"}}},
					"delete": {"operationId": "deleteAlarm", "parameters": [{"name": "alarmId", "in": "path", "required": true, "schema": {"type": "string"}}], "responses": {"204": {"description": "deleted"}}}
				}
			}
		}`)
		resp := Validate(body)
		if !resp.Valid {
			t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
		}
		// With the kill-switch the group has no Create, so buildGroupedResources
		// skips it; the per-operation pass classifies the PUT/DELETE as actions and
		// the GET as a data source (legacy behavior). No managed resource is emitted.
		if len(resp.IRPreview.Resources) != 0 {
			t.Fatalf("expected 0 resources with kill-switch, got %d: %+v", len(resp.IRPreview.Resources), resp.IRPreview.Resources)
		}
		for _, d := range resp.Diagnostics {
			if d.Severity == diagnostics.Info.String() && strings.Contains(d.Summary, "using PUT") {
				t.Errorf("expected no PUT-as-create Info diagnostic with kill-switch, got: %+v", d)
			}
		}
	})

	t.Run("skip:true drops the resource (per-resource opt-out)", func(t *testing.T) {
		body := []byte(`{
			"openapi": "3.0.1",
			"info": {"title": "Upsert API", "version": "1.0.0"},
			"config": "provider:\n  name: upsert-api\n  version: \"1.0.0\"\nresource_overrides:\n  - operation: \"PUT /alarms/{alarmId}\"\n    skip: true\n",
			"paths": {
				"/alarms/{alarmId}": {
					"get": {"operationId": "getAlarm", "parameters": [{"name": "alarmId", "in": "path", "required": true, "schema": {"type": "string"}}], "responses": {"200": {"description": "ok"}}},
					"put": {"operationId": "upsertAlarm", "parameters": [{"name": "alarmId", "in": "path", "required": true, "schema": {"type": "string"}}], "responses": {"200": {"description": "ok"}}},
					"delete": {"operationId": "deleteAlarm", "parameters": [{"name": "alarmId", "in": "path", "required": true, "schema": {"type": "string"}}], "responses": {"204": {"description": "deleted"}}}
				}
			}
		}`)
		resp := Validate(body)
		if !resp.Valid {
			t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
		}
		// skip:true is the honest per-resource opt-out: the PUT-as-create resource
		// is dropped entirely (no managed resource remains).
		for _, r := range resp.IRPreview.Resources {
			if r.CRUDMapping.Create.Method == http.MethodPut {
				t.Errorf("skip:true should drop the PUT-as-create resource, found: %+v", r.CRUDMapping.Create)
			}
		}
		// The Info diagnostic is emitted after overrides, so a skipped resource
		// must not surface one — otherwise the hint it carries ("set skip: true")
		// would advise an action the practitioner already took.
		for _, d := range resp.Diagnostics {
			if d.Severity == diagnostics.Info.String() && strings.Contains(d.Summary, "using PUT") {
				t.Errorf("skip:true should suppress the PUT-as-create Info diagnostic for the dropped resource, got: %+v", d)
			}
		}
	})

	t.Run("generate_resource:false is a no-op (not an opt-out)", func(t *testing.T) {
		body := []byte(`{
			"openapi": "3.0.1",
			"info": {"title": "Upsert API", "version": "1.0.0"},
			"config": "provider:\n  name: upsert-api\n  version: \"1.0.0\"\nresource_overrides:\n  - operation: \"PUT /alarms/{alarmId}\"\n    generate_resource: false\n",
			"paths": {
				"/alarms/{alarmId}": {
					"get": {"operationId": "getAlarm", "parameters": [{"name": "alarmId", "in": "path", "required": true, "schema": {"type": "string"}}], "responses": {"200": {"description": "ok"}}},
					"put": {"operationId": "upsertAlarm", "parameters": [{"name": "alarmId", "in": "path", "required": true, "schema": {"type": "string"}}], "responses": {"200": {"description": "ok"}}},
					"delete": {"operationId": "deleteAlarm", "parameters": [{"name": "alarmId", "in": "path", "required": true, "schema": {"type": "string"}}], "responses": {"204": {"description": "deleted"}}}
				}
			}
		}`)
		resp := Validate(body)
		if !resp.Valid {
			t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
		}
		// generate_resource is opt-in only: false is silently ignored, so the
		// PUT-as-create resource is still wired (regression guard for the opt-out
		// correction — use skip:true to drop a resource).
		var found bool
		for _, r := range resp.IRPreview.Resources {
			if r.CRUDMapping.Create.Method == http.MethodPut && r.CRUDMapping.Create.PathTemplate == "/alarms/{alarmId}" {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("generate_resource:false must NOT drop the resource (it is opt-in only); expected the PUT-as-create resource to remain wired, got: %+v", resp.IRPreview.Resources)
		}
	})

	// Composite-identity PUT-as-create: an instance path with multiple path
	// parameters (e.g. /notifMetaConfig/{notifType}/{taskId}) and no collection
	// POST. Every path-parameter identifier must be Required so the wired Create
	// body fills each placeholder with a practitioner-supplied value; a single
	// forced id would leave the other slot null (dishonest body). This mirrors the
	// Gigamon /notification/event/notifMetaConfig/{notifType}/{taskId} case the
	// plan's verification step 2 expects to wire.
	t.Run("composite-id wires every path-param identifier as Required", func(t *testing.T) {
		spec := []byte(`{"openapi": "3.0.1", "info": {"title": "Composite Upsert API", "version": "1.0.0"}, "paths": {"/notification/event/notifMetaConfig/{notifType}/{taskId}": {"get": {"operationId": "getNotifMeta", "parameters": [{"name": "notifType", "in": "path", "required": true, "schema": {"type": "string"}}, {"name": "taskId", "in": "path", "required": true, "schema": {"type": "string"}}], "responses": {"200": {"description": "ok", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/NotifMeta"}}}}}}, "put": {"operationId": "upsertNotifMeta", "parameters": [{"name": "notifType", "in": "path", "required": true, "schema": {"type": "string"}}, {"name": "taskId", "in": "path", "required": true, "schema": {"type": "string"}}], "requestBody": {"content": {"application/json": {"schema": {"$ref": "#/components/schemas/NotifMetaInput"}}}}, "responses": {"200": {"description": "ok", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/NotifMeta"}}}}}}, "delete": {"operationId": "deleteNotifMeta", "parameters": [{"name": "notifType", "in": "path", "required": true, "schema": {"type": "string"}}, {"name": "taskId", "in": "path", "required": true, "schema": {"type": "string"}}], "responses": {"204": {"description": "deleted"}}}}}, "components": {"schemas": {"NotifMeta": {"type": "object", "required": ["notifType", "taskId", "enabled"], "properties": {"notifType": {"type": "string"}, "taskId": {"type": "string"}, "enabled": {"type": "boolean"}}}, "NotifMetaInput": {"type": "object", "required": ["enabled"], "properties": {"enabled": {"type": "boolean"}}}}}}`)
		resp := Validate(spec)
		if !resp.Valid {
			t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
		}
		if len(resp.IRPreview.Resources) != 1 {
			t.Fatalf("expected 1 grouped resource, got %d: %+v", len(resp.IRPreview.Resources), resp.IRPreview.Resources)
		}
		r := resp.IRPreview.Resources[0]
		if r.CRUDMapping.Create.Method != http.MethodPut {
			t.Errorf("expected PUT create mapping, got %+v", r.CRUDMapping.Create)
		}
		if r.CRUDMapping.Create.PathTemplate != "/notification/event/notifMetaConfig/{notifType}/{taskId}" {
			t.Errorf("expected composite create path, got %q", r.CRUDMapping.Create.PathTemplate)
		}
		// Both composite path-param identifiers must be Required.
		want := map[string]bool{"notif_type": true, "task_id": true}
		for _, a := range r.Schema.Attributes {
			if _, ok := want[a.Name]; ok {
				if !a.Required || a.Computed {
					t.Errorf("composite id attr %s must be Required (not Computed): got Required=%v Computed=%v", a.Name, a.Required, a.Computed)
				}
				want[a.Name] = false // mark seen
			}
		}
		for name, unseen := range want {
			if unseen {
				t.Errorf("expected a Required %q identifier attribute, not found in schema", name)
			}
		}
	})
}

func TestValidate_DetectedSummaryOmitsEmptyOptInFields(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Simple API", "version": "1.0.0"},
		"paths": {
			"/items": {
				"get": {"operationId": "listItems", "responses": {"200": {"description": "ok"}}}
			}
		}
	}`)

	resp := Validate(body)
	data, err := json.Marshal(resp.Detected)
	if err != nil {
		t.Fatalf("failed to marshal detected summary: %v", err)
	}
	for _, field := range []string{"actions", "ephemeral_resources", "list_resources", "functions"} {
		if strings.Contains(string(data), fmt.Sprintf("%q", field)) {
			t.Errorf("expected %q to be omitted, got %s", field, data)
		}
	}
}

func TestNewValidateHandler_MethodNotAllowed(t *testing.T) {
	handler := NewValidateHandler(HandlerOptions{})
	server := httptest.NewServer(handler)
	defer server.Close()

	methods := []string{http.MethodGet, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead}
	for _, method := range methods {
		t.Run(method, func(t *testing.T) {
			req, err := http.NewRequestWithContext(context.Background(), method, server.URL+"/api/v1/validate", http.NoBody)
			if err != nil {
				t.Fatalf("failed to create request: %v", err)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("failed to reach server: %v", err)
			}
			defer resp.Body.Close() //nolint:errcheck // test cleanup: response body close error is non-actionable

			if resp.StatusCode != http.StatusMethodNotAllowed {
				t.Errorf("expected 405, got %d", resp.StatusCode)
			}
			if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
				t.Errorf("expected application/json error, got %q", ct)
			}
			// HEAD responses have no body by convention; only the status code and
			// content type need to be asserted.
			if method == http.MethodHead {
				return
			}
			body, readErr := io.ReadAll(resp.Body)
			if readErr != nil {
				t.Fatalf("failed to read error response body: %v", readErr)
			}
			var errBody errorBody
			if err := json.Unmarshal(body, &errBody); err != nil {
				t.Fatalf("expected JSON error body, got %s: %v", body, err)
			}
			if errBody.Error == "" {
				t.Errorf("expected non-empty error field in body, got %+v", errBody)
			}
			if errBody.Code != http.StatusText(http.StatusMethodNotAllowed) {
				t.Errorf("expected code %q, got %q", http.StatusText(http.StatusMethodNotAllowed), errBody.Code)
			}
		})
	}
}

func TestNewValidateHandler_EmptyBody(t *testing.T) {
	handler := NewValidateHandler(HandlerOptions{})
	server := httptest.NewServer(handler)
	defer server.Close()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, server.URL+"/api/v1/validate", bytes.NewReader(nil))
	if err != nil {
		t.Fatalf("failed to create request: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("failed to reach server: %v", err)
	}
	defer resp.Body.Close() //nolint:errcheck // test cleanup: response body close error is non-actionable

	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
		t.Errorf("expected application/json response, got %q", ct)
	}
	body, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		t.Fatalf("failed to read response body: %v", readErr)
	}
	var vr ValidateResponse
	if err := json.Unmarshal(body, &vr); err != nil {
		t.Fatalf("expected JSON response, got %s: %v", body, err)
	}
	if vr.Valid {
		t.Error("expected empty body to be invalid")
	}
}

func TestValidate_SuggestedConfigAuthAndPagination(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Secure Paginated API", "version": "1.0.0"},
		"paths": {
			"/items": {
				"get": {
					"operationId": "listItems",
					"parameters": [
						{"name": "page", "in": "query", "schema": {"type": "integer"}},
						{"name": "limit", "in": "query", "schema": {"type": "integer"}}
					],
					"responses": {"200": {"description": "ok"}}
				}
			}
		},
		"components": {
			"securitySchemes": {
				"apiKey": {"type": "apiKey", "in": "header", "name": "X-API-Key"},
				"bearer": {"type": "http", "scheme": "bearer"}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if !strings.Contains(resp.SuggestedConfig, "auth:") {
		t.Errorf("expected suggested config to contain auth section, got:\n%s", resp.SuggestedConfig)
	}
	if !strings.Contains(resp.SuggestedConfig, "pagination:") {
		t.Errorf("expected suggested config to contain pagination section, got:\n%s", resp.SuggestedConfig)
	}
	if !strings.Contains(resp.SuggestedConfig, "page_param: page") {
		t.Errorf("expected pagination page_param, got:\n%s", resp.SuggestedConfig)
	}
	if !strings.Contains(resp.SuggestedConfig, "per_page_param: limit") {
		t.Errorf("expected pagination per_page_param, got:\n%s", resp.SuggestedConfig)
	}
}

func TestValidate_SuggestedConfigNoAuthWhenMissing(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Simple API", "version": "1.0.0"},
		"paths": {
			"/items": {
				"get": {
					"operationId": "listItems",
					"responses": {"200": {"description": "ok"}}
				}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if strings.Contains(resp.SuggestedConfig, "auth:") {
		t.Errorf("expected no auth section when no security schemes, got:\n%s", resp.SuggestedConfig)
	}
	if strings.Contains(resp.SuggestedConfig, "pagination:") {
		t.Errorf("expected no pagination section when no pagination params, got:\n%s", resp.SuggestedConfig)
	}
}

// TestValidate_ORSecurityRequirementsModeled asserts that a spec declaring more
// than one global security requirement (OR semantics — any one suffices) is
// carried into SecurityIR.DefaultRequirements as alternatives and no longer
// warns: the generated client resolves the alternatives at request time
// (client.WithDefaultSecurity) instead of applying every scheme.
func TestValidate_ORSecurityRequirementsModeled(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "OR Auth API", "version": "1.0.0"},
		"paths": {
			"/items": {
				"get": {
					"operationId": "listItems",
					"responses": {"200": {"description": "ok"}}
				}
			}
		},
		"security": [
			{"apiKey": []},
			{"bearer": []}
		],
		"components": {
			"securitySchemes": {
				"apiKey": {"type": "apiKey", "in": "header", "name": "X-API-Key"},
				"bearer": {"type": "http", "scheme": "bearer"}
			}
		}
	}`)

	resp := Validate(body)
	// A warning is non-blocking: the spec is still valid.
	if !resp.Valid {
		t.Fatalf("expected valid response (warning, not error), got diagnostics: %+v", resp.Diagnostics)
	}

	for _, d := range resp.Diagnostics {
		if strings.Contains(d.Summary, "security-requirement") {
			t.Errorf("OR security requirements are modeled and must not warn, got: %+v", d)
		}
	}

	// The two global requirements must be carried into the IR, not dropped.
	if resp.IRPreview == nil {
		t.Fatalf("expected an IR preview, got nil")
	}
	if got := len(resp.IRPreview.SecurityIR.DefaultRequirements); got != 2 {
		t.Errorf("expected 2 DefaultRequirements (one per OR alternative), got %d", got)
	}
}

// TestValidate_SingleSecurityRequirementNoORWarning asserts that a single global
// security requirement (AND-of-one, the common case) does NOT trigger the OR
// warning — eidos applying all declared schemes matches that semantics, so
// there is nothing to warn about. The requirement is still carried into
// DefaultRequirements.
func TestValidate_SingleSecurityRequirementNoORWarning(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Single Auth API", "version": "1.0.0"},
		"paths": {
			"/items": {
				"get": {
					"operationId": "listItems",
					"responses": {"200": {"description": "ok"}}
				}
			}
		},
		"security": [
			{"apiKey": []}
		],
		"components": {
			"securitySchemes": {
				"apiKey": {"type": "apiKey", "in": "header", "name": "X-API-Key"}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	for _, d := range resp.Diagnostics {
		if strings.Contains(d.Summary, "OR security-requirement resolution not modeled") {
			t.Errorf("a single security requirement must not trigger the OR warning, got: %+v", d)
		}
	}
	if resp.IRPreview == nil {
		t.Fatalf("expected an IR preview, got nil")
	}
	if got := len(resp.IRPreview.SecurityIR.DefaultRequirements); got != 1 {
		t.Errorf("expected 1 DefaultRequirement, got %d", got)
	}
}

// TestValidate_UndeclaredSecuritySchemeWarns asserts that a global security
// requirement referencing a scheme that is not declared in
// components.securitySchemes surfaces a Warning (fail-loud) instead of being
// silently dropped — the generated client can only apply schemes it knows
// about, so an undeclared reference would otherwise vanish with no trace.
func TestValidate_UndeclaredSecuritySchemeWarns(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Undeclared Scheme API", "version": "1.0.0"},
		"paths": {
			"/items": {
				"get": {
					"operationId": "listItems",
					"responses": {"200": {"description": "ok"}}
				}
			}
		},
		"security": [
			{"apiKey": []}
		],
		"components": {
			"securitySchemes": {
				"bearer": {"type": "http", "scheme": "bearer"}
			}
		}
	}`)

	resp := Validate(body)
	// A warning is non-blocking: the spec is still valid.
	if !resp.Valid {
		t.Fatalf("expected valid response (warning, not error), got diagnostics: %+v", resp.Diagnostics)
	}

	var sawUndeclared bool
	for _, d := range resp.Diagnostics {
		if d.Severity == diagnostics.Warning.String() && strings.Contains(d.Summary, "references undeclared scheme") {
			sawUndeclared = true
			if !strings.Contains(d.Detail, "apiKey") {
				t.Errorf("expected warning detail to name the undeclared scheme, got: %s", d.Detail)
			}
		}
	}
	if !sawUndeclared {
		t.Errorf("expected an undeclared-scheme warning, got diagnostics: %+v", resp.Diagnostics)
	}

	// Nothing could ever meet the requirement, so it is dropped.
	if resp.IRPreview == nil {
		t.Fatalf("expected an IR preview, got nil")
	}
	if got := len(resp.IRPreview.SecurityIR.DefaultRequirements); got != 0 {
		t.Errorf("expected no DefaultRequirement, got %d", got)
	}
}

// TestValidate_DeclaredSecuritySchemeNoWarning asserts that a global security
// requirement referencing a declared scheme produces no undeclared-scheme
// warning — the common, well-formed case.
func TestValidate_DeclaredSecuritySchemeNoWarning(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Declared Scheme API", "version": "1.0.0"},
		"paths": {
			"/items": {
				"get": {
					"operationId": "listItems",
					"responses": {"200": {"description": "ok"}}
				}
			}
		},
		"security": [
			{"apiKey": []}
		],
		"components": {
			"securitySchemes": {
				"apiKey": {"type": "apiKey", "in": "header", "name": "X-API-Key"}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	for _, d := range resp.Diagnostics {
		if strings.Contains(d.Summary, "references undeclared scheme") {
			t.Errorf("a declared scheme must not trigger the undeclared-scheme warning, got: %+v", d)
		}
	}
}

// TestValidate_SelectedSchemeSkipsOtherRequirements asserts that when
// generator.yaml selects a single scheme, global requirements naming other
// (even undeclared) schemes are intentionally not applied and produce no
// undeclared-scheme warning, while a selected-but-undeclared scheme still
// warns.
func TestValidate_SelectedSchemeSkipsOtherRequirements(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Selected Scheme API", "version": "1.0.0"},
		"config": "provider:\n  name: selected-provider\n  version: \"1.0.0\"\nsecurity:\n  scheme: apiKey\n",
		"paths": {
			"/items": {
				"get": {
					"operationId": "listItems",
					"responses": {"200": {"description": "ok"}}
				}
			}
		},
		"security": [
			{"apiKey": []},
			{"ghost": []}
		],
		"components": {
			"securitySchemes": {
				"apiKey": {"type": "apiKey", "in": "header", "name": "X-API-Key"}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	for _, d := range resp.Diagnostics {
		if strings.Contains(d.Summary, "references undeclared scheme") {
			t.Errorf("a non-selected requirement must not trigger the undeclared-scheme warning, got: %+v", d)
		}
	}
}

// TestValidate_EmptySecurityRequirementPreserved asserts that an empty global
// security requirement object {} — OpenAPI's marker for "unauthenticated access
// allowed" — is preserved as an empty DefaultRequirement and triggers neither the
// OR warning nor the undeclared-scheme warning (no scheme names are referenced).
func TestValidate_EmptySecurityRequirementPreserved(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Open Auth API", "version": "1.0.0"},
		"paths": {
			"/items": {
				"get": {
					"operationId": "listItems",
					"responses": {"200": {"description": "ok"}}
				}
			}
		},
		"security": [
			{}
		]
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	for _, d := range resp.Diagnostics {
		if strings.Contains(d.Summary, "OR security-requirement resolution not modeled") ||
			strings.Contains(d.Summary, "references undeclared scheme") {
			t.Errorf("an empty requirement must not trigger security warnings, got: %+v", d)
		}
	}
	if resp.IRPreview == nil {
		t.Fatalf("expected an IR preview, got nil")
	}
	if got := len(resp.IRPreview.SecurityIR.DefaultRequirements); got != 1 {
		t.Fatalf("expected 1 DefaultRequirement, got %d", got)
	}
	if got := resp.IRPreview.SecurityIR.DefaultRequirements[0]; len(got) != 0 {
		t.Errorf("expected the empty requirement to be preserved as an empty map, got %v", got)
	}
}

// TestValidate_PerOpORSecurityRequirements_OperationLevel declares a spec
// whose operation carries two security requirements (operation-level OR) and
// asserts no warning is emitted: the generated body passes them to
// client.WithSecurityAlternatives, which applies one alternative.
func TestValidate_PerOpORSecurityRequirements_OperationLevel(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Per-Op OR API", "version": "1.0.0"},
		"paths": {
			"/items/{id}": {
				"delete": {
					"operationId": "deleteItem",
					"security": [
						{"apiKey": []},
						{"bearer": []}
					],
					"responses": {"204": {"description": "no content"}}
				}
			}
		},
		"components": {
			"securitySchemes": {
				"apiKey": {"type": "apiKey", "in": "header", "name": "X-API-Key"},
				"bearer": {"type": "http", "scheme": "bearer"}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response (warning, not error), got diagnostics: %+v", resp.Diagnostics)
	}
	for _, d := range resp.Diagnostics {
		if strings.Contains(d.Summary, "security-requirement") {
			t.Errorf("per-operation OR security is modeled and must not warn, got: %+v", d)
		}
	}
}

// TestValidate_PerOpSingleSecurityRequirementNoORWarning asserts that an
// operation declaring a single security requirement (per-op AND-of-one, which
// eidos wires exactly via client.WithSchemes) does NOT trigger the per-op OR
// warning, and the requirement is carried into the operation's
// SecurityRequirements in the IR.
func TestValidate_PerOpSingleSecurityRequirementNoORWarning(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Per-Op Single API", "version": "1.0.0"},
		"paths": {
			"/items/{id}": {
				"delete": {
					"operationId": "deleteItem",
					"security": [
						{"apiKey": []}
					],
					"responses": {"204": {"description": "no content"}}
				}
			}
		},
		"components": {
			"securitySchemes": {
				"apiKey": {"type": "apiKey", "in": "header", "name": "X-API-Key"}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	for _, d := range resp.Diagnostics {
		if strings.Contains(d.Summary, "OR security-requirement resolution not modeled") {
			t.Errorf("a single per-operation security requirement must not trigger the OR warning, got: %+v", d)
		}
	}
}

// TestValidate_SuggestedAuthAlwaysValidates asserts that suggested auth
// configuration round-trips through config.LoadBytes + config.Validate for
// shapes that previously produced invalid starter config: an apiKey scheme
// whose map key is not the literal "apiKey" and whose location is "query",
// and an oauth2 scheme declaring only the implicit flow, which has no
// token URL.
func TestValidate_SuggestedAuthAlwaysValidates(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Mixed Auth API", "version": "1.0.0"},
		"paths": {},
		"components": {
			"securitySchemes": {
				"MyKey": {"type": "apiKey", "in": "query", "name": "api_key"},
				"cc": {
					"type": "oauth2",
					"flows": {
						"clientCredentials": {"tokenUrl": "https://example.com/token"}
					}
				},
				"implicitOnly": {
					"type": "oauth2",
					"flows": {
						"implicit": {"authorizationUrl": "https://example.com/auth"}
					}
				}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if !strings.Contains(resp.SuggestedConfig, "auth:") {
		t.Fatalf("expected an auth section, got:\n%s", resp.SuggestedConfig)
	}

	// The suggested config must parse and pass eidos's own validation.
	cfg, err := config.LoadBytes([]byte(resp.SuggestedConfig))
	if err != nil {
		t.Fatalf("suggested config did not parse: %v\n%s", err, resp.SuggestedConfig)
	}
	if err := config.Validate(cfg); err != nil {
		t.Fatalf("suggested config failed validation: %v\n%s", err, resp.SuggestedConfig)
	}

	// The name and not the type of an entry says which scheme it is for, and
	// nothing is made up, such as environment variables.
	want := []config.AuthConfig{
		{Name: "MyKey", Scheme: "apiKey"},
		{Name: "cc", Scheme: "oauth2", TokenURL: "https://example.com/token"},
		{Name: "implicitOnly", Scheme: "oauth2"},
	}
	if !reflect.DeepEqual(cfg.Auth, want) {
		t.Errorf("auth = %+v, want %+v", cfg.Auth, want)
	}
}

// failingResponseWriter is an http.ResponseWriter whose Write always returns an
// error. It is used to exercise the error-handling paths in WriteJSONError.
type failingResponseWriter struct {
	headers  http.Header
	status   int
	writeErr error
}

func newFailingResponseWriter(err error) *failingResponseWriter {
	return &failingResponseWriter{headers: make(http.Header), writeErr: err}
}

func (f *failingResponseWriter) Header() http.Header { return f.headers }

func (f *failingResponseWriter) WriteHeader(status int) { f.status = status }

func (f *failingResponseWriter) Write(p []byte) (int, error) { return 0, f.writeErr }

func TestWriteJSONError_Success(t *testing.T) {
	rec := httptest.NewRecorder()
	if err := WriteJSONError(rec, http.StatusBadRequest, "bad request"); err != nil {
		t.Fatalf("WriteJSONError success path returned error: %v", err)
	}
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("content-type = %q, want application/json", ct)
	}
	var body errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to unmarshal error body: %v", err)
	}
	if body.Error != "bad request" {
		t.Errorf("error = %q, want bad request", body.Error)
	}
	if body.Code != http.StatusText(http.StatusBadRequest) {
		t.Errorf("code = %q, want %q", body.Code, http.StatusText(http.StatusBadRequest))
	}
}

func TestWriteJSONError_WriteError(t *testing.T) {
	wantErr := fmt.Errorf("simulated write failure")
	w := newFailingResponseWriter(wantErr)
	err := WriteJSONError(w, http.StatusBadRequest, "bad request")
	if err == nil {
		t.Fatal("expected error from failing writer")
	}
	if !strings.Contains(err.Error(), wantErr.Error()) {
		t.Errorf("error = %q, want containing %q", err.Error(), wantErr.Error())
	}
}

// TestListResource_UniqueItemsWarnsAndFallsBack checks that a list resource
// whose list endpoint response is an array with uniqueItems: true cannot be
// honored — the experimental list/schema package has no Set types, so the
// generator downgrades to List. The transformer surfaces this semantic loss as
// a fail-loud Warning (not an error, so the spec stays Valid), and the list
// resource is still built. A list endpoint whose response array does NOT set
// uniqueItems emits no such warning.
func TestListResource_UniqueItemsWarnsAndFallsBack(t *testing.T) {
	t.Run("uniqueItems true warns", func(t *testing.T) {
		body := []byte(`{
			"openapi": "3.0.1",
			"info": {"title": "List Unique API", "version": "1.0.0"},
			"paths": {
				"/items": {
					"get": {
						"operationId": "listItems",
						"x-terraform-list": true,
						"responses": {
							"200": {
								"description": "ok",
								"content": {
									"application/json": {
										"schema": {
											"type": "array",
											"uniqueItems": true,
											"items": {"type": "string"}
										}
									}
								}
							}
						}
					}
				}
			}
		}`)

		resp := Validate(body)
		if !resp.Valid {
			t.Fatalf("expected valid response (warning, not error), got diagnostics: %+v", resp.Diagnostics)
		}
		if resp.IRPreview == nil || len(resp.IRPreview.ListResources) != 1 {
			t.Fatalf("expected exactly one list resource in the IR preview, got %+v", resp.IRPreview)
		}

		var sawUniqueItemsWarning bool
		for _, d := range resp.Diagnostics {
			if d.Severity == diagnostics.Warning.String() &&
				strings.Contains(d.Summary, "uniqueItems on a list resource is not supported by the list/schema API; falling back to List") {
				sawUniqueItemsWarning = true
				if !strings.Contains(d.Detail, "list/schema") || !strings.Contains(d.Detail, "GET /items") {
					t.Errorf("warning detail should name list/schema and the endpoint, got: %s", d.Detail)
				}
			}
		}
		if !sawUniqueItemsWarning {
			t.Errorf("expected a uniqueItems list-resource warning, got diagnostics: %+v", resp.Diagnostics)
		}
	})

	t.Run("no uniqueItems does not warn", func(t *testing.T) {
		body := []byte(`{
			"openapi": "3.0.1",
			"info": {"title": "List API", "version": "1.0.0"},
			"paths": {
				"/items": {
					"get": {
						"operationId": "listItems",
						"x-terraform-list": true,
						"responses": {
							"200": {
								"description": "ok",
								"content": {
									"application/json": {
										"schema": {
											"type": "array",
											"items": {"type": "string"}
										}
									}
								}
							}
						}
					}
				}
			}
		}`)

		resp := Validate(body)
		for _, d := range resp.Diagnostics {
			if strings.Contains(d.Summary, "uniqueItems on a list resource") {
				t.Errorf("did not expect a uniqueItems warning without uniqueItems, got: %+v", d)
			}
		}
		if resp.IRPreview == nil || len(resp.IRPreview.ListResources) != 1 {
			t.Fatalf("expected exactly one list resource, got %+v", resp.IRPreview)
		}
	})
}

// TestMultipartFormData_MediaTypePlumbedEndToEnd asserts that a Swagger 2.0 spec
// declaring a binary file formData parameter (type: file) surfaces on the
// managed resource's Create mapping as the multipart/form-data media type — the
// transformer plumbing (parser → RequestMediaType → OperationMappingIR.
// MediaType) that the generator dispatches to the multipart body builder.
//
// The generator's multipart body builder is exercised at the IR level by
// TestWiredMultipartFileUpload_* in pkg/generator.
func TestMultipartFormData_MediaTypePlumbedEndToEnd(t *testing.T) {
	body := []byte(`{
		"swagger": "2.0",
		"info": {"title": "Upload API", "version": "1.0.0"},
		"paths": {
			"/uploads": {
				"post": {
					"operationId": "createUpload",
					"consumes": ["multipart/form-data"],
					"parameters": [
						{"name": "label", "in": "formData", "required": true, "type": "string"},
						{"name": "file", "in": "formData", "required": true, "type": "file"}
					],
					"responses": {"201": {"description": "created",
						"schema": {"type": "object", "properties": {"id": {"type": "string"}}}
					}}
				},
				"get": {"operationId": "listUploads", "responses": {"200": {"description": "ok"}}}
			},
			"/uploads/{id}": {
				"get": {"operationId": "getUpload",
					"responses": {"200": {"description": "ok",
						"schema": {"type": "object", "properties": {"id": {"type": "string"}}}
				}}},
				"delete": {"operationId": "deleteUpload", "responses": {"204": {"description": "ok"}}}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if resp.IRPreview == nil || len(resp.IRPreview.Resources) != 1 {
		t.Fatalf("expected exactly one managed resource, got %+v", resp.IRPreview)
	}
	res := resp.IRPreview.Resources[0]
	if res.CRUDMapping.Create.MediaType != "multipart/form-data" {
		t.Fatalf("Create.MediaType = %q, want %q (media-type plumbing)", res.CRUDMapping.Create.MediaType, "multipart/form-data")
	}
}

func TestValidate_HeuristicAutoDetection(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Heuristic API", "version": "1.0.0"},
		"paths": {
			"/pets": {
				"get": {"operationId": "listPets", "responses": {"200": {"description": "ok"}}},
				"post": {"operationId": "createPet", "responses": {"201": {"description": "created"}}}
			},
			"/pets/{id}/reboot": {
				"post": {"operationId": "rebootPet", "responses": {"200": {"description": "ok"}}}
			},
			"/credentials/temporary": {
				"post": {"operationId": "createCredentials", "responses": {"200": {"description": "ok", "content": {"application/json": {"schema": {"type": "object", "properties": {"secret": {"type": "string"}, "expires_at": {"type": "string"}}}}}}}}
			},
			"/search": {
				"get": {"operationId": "search", "responses": {"200": {"description": "ok"}}}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if len(resp.IRPreview.ListResources) != 0 {
		t.Errorf("expected 0 list resources, got %d", len(resp.IRPreview.ListResources))
	}
	if len(resp.IRPreview.DataSources) != 1 {
		t.Errorf("expected 1 data source, got %d", len(resp.IRPreview.DataSources))
	}
	// createPet (POST /pets) has no paired delete, so the group is not full CRUD
	// and the create is reclassified as an action rather than scaffolded as an
	// empty resource.
	if len(resp.IRPreview.Resources) != 0 {
		t.Errorf("expected 0 resources, got %d", len(resp.IRPreview.Resources))
	}
	if len(resp.IRPreview.Actions) != 2 {
		t.Errorf("expected 2 actions, got %d", len(resp.IRPreview.Actions))
	}
	if len(resp.IRPreview.EphemeralResources) != 1 {
		t.Errorf("expected 1 ephemeral resource, got %d", len(resp.IRPreview.EphemeralResources))
	}
	if len(resp.IRPreview.Functions) != 1 {
		t.Errorf("expected 1 function, got %d", len(resp.IRPreview.Functions))
	}
}

// TestActionFromOperation_RequestBodySurfacesConfigSchema locks in that a
// body-bearing action's config schema includes the request-body properties, so
// a scaffolded action (the client cannot send its body) still presents its
// intended inputs to the practitioner instead of an empty schema. The register
// action on the SpaceTraders spec is the motivating case: without this, it
// would expose no symbol/faction inputs at all.
func TestActionFromOperation_RequestBodySurfacesConfigSchema(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Register API", "version": "1.0.0"},
		"components": {
			"schemas": {
				"FactionSymbol": {"type": "string", "enum": ["COSMIC", "VOID"]}
			}
		},
		"paths": {
			"/register": {
				"post": {
					"operationId": "register",
					"requestBody": {
						"required": true,
						"content": {
							"application/json": {
								"schema": {
									"type": "object",
									"required": ["symbol", "faction"],
									"properties": {
										"symbol": {"type": "string", "minLength": 3, "maxLength": 14},
										"faction": {"$ref": "#/components/schemas/FactionSymbol"}
									}
								}
							}
						}
					},
					"responses": {"201": {"description": "created"}}
				}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if len(resp.IRPreview.Actions) != 1 {
		t.Fatalf("expected 1 action, got %d", len(resp.IRPreview.Actions))
	}
	action := resp.IRPreview.Actions[0]
	if action.Name != "register" {
		t.Errorf("expected action register, got %q", action.Name)
	}
	attrs := make(map[string]ir.AttributeIR, len(action.ConfigSchema.Attributes))
	for _, a := range action.ConfigSchema.Attributes {
		attrs[a.Name] = a
	}
	for _, want := range []struct {
		name     string
		typ      ir.PrimitiveType
		required bool
	}{
		{"symbol", ir.TypeString, true},
		{"faction", ir.TypeString, true},
	} {
		a, ok := attrs[want.name]
		if !ok {
			t.Errorf("expected config attribute %q, got %v", want.name, attrs)
			continue
		}
		if a.Schema.Type != want.typ {
			t.Errorf("attribute %q type = %q, want %q", want.name, a.Schema.Type, want.typ)
		}
		if a.Required != want.required {
			t.Errorf("attribute %q Required = %v, want %v", want.name, a.Required, want.required)
		}
	}
}

// TestEphemeralFromOperation_RenewCloseFromPath locks in the G unification: an
// ephemeral resource's Renew/Close mappings point at the sibling lifecycle
// operations the spec declares (POST <path>/renew, DELETE <path>/close), never
// at the open operation as a keyword-guessed placeholder.
func TestEphemeralFromOperation_RenewCloseFromPath(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Lease API", "version": "1.0.0"},
		"paths": {
			"/sessions": {
				"post": {"operationId": "openSession", "responses": {"201": {"description": "opened"}}}
			},
			"/sessions/renew": {
				"post": {"operationId": "renewSession", "responses": {"200": {"description": "renewed"}}}
			},
			"/sessions/close": {
				"delete": {"operationId": "closeSession", "responses": {"204": {"description": "closed"}}}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if len(resp.IRPreview.EphemeralResources) != 1 {
		t.Fatalf("expected 1 ephemeral resource, got %d", len(resp.IRPreview.EphemeralResources))
	}
	er := resp.IRPreview.EphemeralResources[0]
	if !er.HasRenew || er.RenewMapping == nil {
		t.Fatal("expected Renew mapping from /sessions/renew")
	}
	if er.RenewMapping.Method != http.MethodPost || er.RenewMapping.PathTemplate != "/sessions/renew" {
		t.Errorf("RenewMapping = %+v, want POST /sessions/renew", er.RenewMapping)
	}
	if !er.HasClose || er.CloseMapping == nil {
		t.Fatal("expected Close mapping from /sessions/close")
	}
	if er.CloseMapping.Method != http.MethodDelete || er.CloseMapping.PathTemplate != "/sessions/close" {
		t.Errorf("CloseMapping = %+v, want DELETE /sessions/close", er.CloseMapping)
	}
}

// TestEphemeralFromOperation_NoLifecycleOpsLeavesMappingsUnset asserts the
// counterpart: without sibling renew/close operations the mappings stay unset
// rather than pointing at the open operation.
func TestEphemeralFromOperation_NoLifecycleOpsLeavesMappingsUnset(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Token API", "version": "1.0.0"},
		"paths": {
			"/tokens": {
				"post": {"operationId": "createToken", "responses": {"201": {"description": "ok", "content": {"application/json": {"schema": {"type": "object", "properties": {"secret": {"type": "string"}, "expires_at": {"type": "string"}}}}}}}}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if len(resp.IRPreview.EphemeralResources) != 1 {
		t.Fatalf("expected 1 ephemeral resource, got %d", len(resp.IRPreview.EphemeralResources))
	}
	er := resp.IRPreview.EphemeralResources[0]
	if er.HasRenew || er.RenewMapping != nil {
		t.Errorf("expected no Renew mapping without /tokens/renew, got %+v", er.RenewMapping)
	}
	if er.HasClose || er.CloseMapping != nil {
		t.Errorf("expected no Close mapping without /tokens/close, got %+v", er.CloseMapping)
	}
}

// TestInferListResources_PromotesCollectionGet locks in the G promotion: a
// collection GET paired with an instance Read keeps its data source (additive,
// existing wiring is not broken) and additionally yields a list resource.
func TestInferListResources_PromotesCollectionGet(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Widget API", "version": "1.0.0"},
		"paths": {
			"/widgets": {
				"get": {
					"operationId": "listWidgets",
					"responses": {"200": {"description": "ok", "content": {"application/json": {"schema": {"type": "array", "items": {"type": "object", "properties": {"id": {"type": "string"}}}}}}}}
				}
			},
			"/widgets/{id}": {
				"get": {"operationId": "getWidget", "responses": {"200": {"description": "ok"}}}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if len(resp.IRPreview.ListResources) != 1 {
		t.Fatalf("expected 1 promoted list resource, got %d", len(resp.IRPreview.ListResources))
	}
	lr := resp.IRPreview.ListResources[0]
	if lr.ListMapping.Method != http.MethodGet || lr.ListMapping.PathTemplate != "/widgets" {
		t.Errorf("ListMapping = %+v, want GET /widgets", lr.ListMapping)
	}
	// Additive: the collection GET keeps its data source form as well.
	var foundDataSource bool
	for _, ds := range resp.IRPreview.DataSources {
		if ds.ReadMapping.Method == http.MethodGet && ds.ReadMapping.PathTemplate == "/widgets" {
			foundDataSource = true
		}
	}
	if !foundDataSource {
		t.Errorf("expected the collection GET data source to be kept (additive promotion), got %+v", resp.IRPreview.DataSources)
	}
}

// TestListResourceIdentity_DerivesItemWireName confirms that a list resource
// promoted from a CRUD group carries, on its identity attribute, the wire name
// of the item object's identifier property (e.g. {shipSymbol} → item "symbol"),
// so the wired List body probes the item's actual JSON key.
func TestListResourceIdentity_DerivesItemWireName(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Ship API", "version": "1.0.0"},
		"paths": {
			"/my/ships": {
				"get": {
					"operationId": "get-my-ships",
					"responses": {"200": {"description": "ok", "content": {"application/json": {"schema": {"type": "array", "items": {"type": "object", "properties": {"symbol": {"type": "string"}}}}}}}}
				}
			},
			"/my/ships/{shipSymbol}": {
				"get": {"operationId": "get-my-ship", "responses": {"200": {"description": "ok"}}}
			}
		}
	}`)
	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if len(resp.IRPreview.ListResources) != 1 {
		t.Fatalf("expected 1 list resource, got %d", len(resp.IRPreview.ListResources))
	}
	lr := resp.IRPreview.ListResources[0]
	if len(lr.IdentitySchema.Attributes) != 1 {
		t.Fatalf("expected 1 identity attribute, got %+v", lr.IdentitySchema.Attributes)
	}
	attr := lr.IdentitySchema.Attributes[0]
	if attr.Name != "ship_symbol" {
		t.Errorf("identity attribute name = %q, want \"ship_symbol\"", attr.Name)
	}
	if attr.WireName != "symbol" {
		t.Errorf("identity attribute wire name = %q, want \"symbol\" (item JSON key)", attr.WireName)
	}
}

// TestFunctionFromOperation_InfersSignature locks in the G function-signature
// inference: arguments come from the operation's parameters and the return
// type from the response schema (flat object of primitives here).
func TestFunctionFromOperation_InfersSignature(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Search API", "version": "1.0.0"},
		"paths": {
			"/search": {
				"get": {
					"operationId": "searchRecords",
					"parameters": [
						{"name": "q", "in": "query", "required": true, "schema": {"type": "string"}},
						{"name": "limit", "in": "query", "schema": {"type": "integer"}}
					],
					"responses": {
						"200": {
							"description": "ok",
							"content": {"application/json": {"schema": {
								"type": "object",
								"properties": {
									"answer": {"type": "string"},
									"score": {"type": "number"}
								}
							}}}
						}
					}
				}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if len(resp.IRPreview.Functions) != 1 {
		t.Fatalf("expected 1 function, got %d", len(resp.IRPreview.Functions))
	}
	fn := resp.IRPreview.Functions[0]
	if len(fn.Arguments) != 2 {
		t.Fatalf("expected 2 inferred arguments, got %+v", fn.Arguments)
	}
	if fn.Arguments[0].Name != "q" || fn.Arguments[0].Schema.Type != ir.TypeString {
		t.Errorf("argument[0] = %+v, want q (string)", fn.Arguments[0])
	}
	if fn.Arguments[1].Name != "limit" || fn.Arguments[1].Schema.Type != ir.TypeInt {
		t.Errorf("argument[1] = %+v, want limit (int)", fn.Arguments[1])
	}
	if len(fn.ReturnType.Attributes) != 2 {
		t.Fatalf("expected 2 return attributes, got %+v", fn.ReturnType)
	}
	got := map[string]ir.PrimitiveType{}
	for _, a := range fn.ReturnType.Attributes {
		got[a.Name] = a.Schema.Type
	}
	if got["answer"] != ir.TypeString || got["score"] != ir.TypeFloat {
		t.Errorf("return attributes = %v, want answer:string score:float", got)
	}
}

// TestFunctionFromOperation_ComplexResponseFallsBackDynamic asserts a response
// shape the function generator cannot express (array of objects) yields a
// Dynamic return type rather than a guessed one.
func TestFunctionFromOperation_ComplexResponseFallsBackDynamic(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Search API", "version": "1.0.0"},
		"paths": {
			"/search": {
				"get": {
					"operationId": "searchRecords",
					"responses": {
						"200": {
							"description": "ok",
							"content": {"application/json": {"schema": {
								"type": "array",
								"items": {"type": "object", "properties": {"id": {"type": "string"}}}
							}}}
						}
					}
				}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if len(resp.IRPreview.Functions) != 1 {
		t.Fatalf("expected 1 function, got %d", len(resp.IRPreview.Functions))
	}
	if got := resp.IRPreview.Functions[0].ReturnType.Type; got != ir.TypeDynamic {
		t.Errorf("ReturnType.Type = %q, want %q for an unmappable response shape", got, ir.TypeDynamic)
	}
}

// TestFunctionOverride_MergesArgumentsByName asserts that a function_override
// whose declared arguments redeclare an inferred function's parameters MERGES
// by name instead of appending duplicates. A redeclared argument replaces the
// inferred type (and preserves the inferred description/wire name); an
// argument with no inferred counterpart is appended. Blindly appending would
// duplicate the signature and surface "Parameter names must be unique" errors
// at provider load.
func TestFunctionOverride_MergesArgumentsByName(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Search API", "version": "1.0.0"},
		"config": "provider:\n  name: search-provider\n  version: \"1.0.0\"\nfunction_overrides:\n  - operation: searchRecords\n    name: search\n    arguments:\n      - name: q\n        type: string\n      - name: limit\n        type: string\n      - name: extra\n        type: boolean\n",
		"paths": {
			"/search": {
				"get": {
					"operationId": "searchRecords",
					"parameters": [
						{"name": "q", "in": "query", "required": true, "description": "The search query.", "schema": {"type": "string"}},
						{"name": "limit", "in": "query", "description": "Max results.", "schema": {"type": "integer"}}
					],
					"responses": {"200": {"description": "ok"}}
				}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if len(resp.IRPreview.Functions) != 1 {
		t.Fatalf("expected 1 function, got %d", len(resp.IRPreview.Functions))
	}
	fn := resp.IRPreview.Functions[0]
	if fn.Name != "search" {
		t.Errorf("function name = %q, want %q (override rename)", fn.Name, "search")
	}
	// Two inferred args (q, limit) plus one override-only arg (extra) => 3, not 5.
	if len(fn.Arguments) != 3 {
		t.Fatalf("expected 3 merged arguments (no duplicates), got %d: %+v", len(fn.Arguments), fn.Arguments)
	}
	byName := map[string]ir.AttributeIR{}
	for _, a := range fn.Arguments {
		if _, dup := byName[a.Name]; dup {
			t.Errorf("duplicate argument name %q in merged signature: %+v", a.Name, fn.Arguments)
		}
		byName[a.Name] = a
	}
	// The redeclared "limit" argument takes the override's type (string), not the
	// inferred integer — the override corrects the type.
	if byName["limit"].Schema.Type != ir.TypeString {
		t.Errorf("limit type = %q, want %q (override replaces inferred type)", byName["limit"].Schema.Type, ir.TypeString)
	}
	// The inferred description is preserved for a redeclared argument (the
	// override carries no description).
	if byName["q"].Description != "The search query." {
		t.Errorf("q description = %q, want inferred description preserved", byName["q"].Description)
	}
	// The override-only argument is appended with the declared type.
	if byName["extra"].Schema.Type != ir.TypeBool {
		t.Errorf("extra type = %q, want %q (override-only argument appended)", byName["extra"].Schema.Type, ir.TypeBool)
	}
}

// TestNestedOneOf_TypedVariants locks in the nested-union shape: a
// non-discriminated oneOf nested inside an object property becomes a typed
// variant object (one attribute per alternative) instead of a Dynamic
// attribute, and no "composition not modeled" warning is emitted.
func TestNestedOneOf_TypedVariants(t *testing.T) {
	body := []byte(`{
		"openapi": "3.1.0",
		"info": {"title": "Nested Poly API", "version": "1.0.0"},
		"paths": {
			"/owners/{id}": {
				"get": {
					"operationId": "getOwner",
					"responses": {"200": {"description": "ok", "content": {"application/json": {"schema": {
						"type": "object",
						"properties": {
							"name": {"type": "string"},
							"pet": {"oneOf": [
								{"type": "object", "properties": {"lives": {"type": "integer"}}},
								{"type": "object", "properties": {"bark": {"type": "integer"}}}
							]}
						}
					}}}}}
				}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response (warning, not error), got diagnostics: %+v", resp.Diagnostics)
	}
	for _, d := range resp.Diagnostics {
		if strings.Contains(d.Summary, "composition not modeled") {
			t.Errorf("nested oneOf is modeled and must not warn, got %+v", d)
		}
	}
	if resp.IRPreview == nil || len(resp.IRPreview.DataSources) == 0 {
		t.Fatalf("expected a data source in the IR preview")
	}
	var pet *ir.AttributeIR
	for i, a := range resp.IRPreview.DataSources[0].Schema.Attributes {
		if a.Name == "pet" {
			pet = &resp.IRPreview.DataSources[0].Schema.Attributes[i]
		}
	}
	if pet == nil || !pet.Schema.VariantUnion || len(pet.Schema.Attributes) != 2 {
		t.Fatalf("pet = %+v, want a VariantUnion with two alternatives", pet)
	}
	if pet.Schema.Attributes[0].Name != "object" || pet.Schema.Attributes[1].Name != "object_2" {
		t.Errorf("alternative names = %q, %q; want object, object_2", pet.Schema.Attributes[0].Name, pet.Schema.Attributes[1].Name)
	}
}

// TestTopLevelOneOf_NoWarning asserts the counterpart: a top-level oneOf
// response is captured as a union (no warning) and surfaces as a Computed
// wrapper attribute named for the referenced schema.
func TestTopLevelOneOf_NoWarning(t *testing.T) {
	body := []byte(`{
		"openapi": "3.1.0",
		"info": {"title": "Poly API", "version": "1.0.0"},
		"paths": {
			"/pets/{id}": {
				"get": {
					"operationId": "getPet",
					"responses": {"200": {"description": "ok", "content": {"application/json": {"schema": {
						"$ref": "#/components/schemas/Pet"
					}}}}}
				}
			}
		},
		"components": {"schemas": {
			"Pet": {
				"oneOf": [
					{"type": "object", "properties": {"lives": {"type": "integer"}}},
					{"type": "object", "properties": {"bark": {"type": "integer"}}}
				],
				"discriminator": {"propertyName": "petType"}
			}
		}}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	for _, d := range resp.Diagnostics {
		if strings.Contains(d.Summary, "composition not modeled") {
			t.Errorf("top-level oneOf must not warn (it is wired as a union), got: %+v", d)
		}
	}
	if len(resp.IRPreview.DataSources) != 1 {
		t.Fatalf("expected 1 data source, got %d", len(resp.IRPreview.DataSources))
	}
	ds := resp.IRPreview.DataSources[0]
	var wrapper *ir.AttributeIR
	for i := range ds.Schema.Attributes {
		if ds.Schema.Attributes[i].Name == "pet" {
			wrapper = &ds.Schema.Attributes[i]
		}
	}
	if wrapper == nil {
		t.Fatalf("expected a 'pet' wrapper attribute (named for the $ref), got %+v", ds.Schema.Attributes)
	}
	if wrapper.Schema.Union == nil || wrapper.Schema.Union.Discriminator == nil {
		t.Errorf("wrapper must carry the union + discriminator, got %+v", wrapper.Schema)
	}
	if !wrapper.Computed {
		t.Errorf("wrapper must be Computed (output shape)")
	}
}

// TestValidate_ResourceOverrideCreatesResourceFromAction checks that a
// resource_override with generate_resource and explicit CRUD operations
// promotes an action (whose create path differs from its read/delete path) to a
// managed resource, and the action is consumed (not double-emitted).
func TestValidate_ResourceOverrideCreatesResourceFromAction(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Dash API", "version": "1.0.0"},
		"config": "provider:\n  name: dash\n  version: \"1.0.0\"\nresource_overrides:\n  - operation: postDashboard\n    resource_name: dashboard\n    id_attribute: uid\n    generate_resource: true\n    create_operation: postDashboard\n    read_operation: getDashboardByUID\n    delete_operation: deleteDashboardByUID\n",
		"paths": {
			"/dashboards/db": {
				"post": {
					"operationId": "postDashboard",
					"requestBody": {"content": {"application/json": {"schema": {"type": "object", "properties": {"dashboard": {"type": "object"}, "overwrite": {"type": "boolean"}}}}}},
					"responses": {"200": {"description": "ok", "content": {"application/json": {"schema": {"type": "object", "properties": {"uid": {"type": "string"}}}}}}}
				}
			},
			"/dashboards/uid/{uid}": {
				"get": {
					"operationId": "getDashboardByUID",
					"parameters": [{"name": "uid", "in": "path", "required": true, "schema": {"type": "string"}}],
					"responses": {"200": {"description": "ok", "content": {"application/json": {"schema": {"type": "object", "properties": {"uid": {"type": "string"}, "title": {"type": "string"}}}}}}}
				},
				"delete": {
					"operationId": "deleteDashboardByUID",
					"parameters": [{"name": "uid", "in": "path", "required": true, "schema": {"type": "string"}}],
					"responses": {"200": {"description": "ok"}}
				}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if resp.IRPreview == nil {
		t.Fatal("no IR preview")
	}

	var dash *ir.ResourceIR
	for i := range resp.IRPreview.Resources {
		if resp.IRPreview.Resources[i].Name == "dashboard" {
			dash = &resp.IRPreview.Resources[i]
			break
		}
	}
	if dash == nil {
		t.Fatalf("expected a dashboard resource, got %+v", resp.IRPreview.Resources)
	}
	if dash.CRUDMapping.Create.PathTemplate != "/dashboards/db" {
		t.Errorf("expected create POST /dashboards/db, got %+v", dash.CRUDMapping.Create)
	}
	if dash.CRUDMapping.Read.PathTemplate != "/dashboards/uid/{uid}" {
		t.Errorf("expected read GET /dashboards/uid/{uid}, got %+v", dash.CRUDMapping.Read)
	}
	if dash.CRUDMapping.Delete.PathTemplate != "/dashboards/uid/{uid}" {
		t.Errorf("expected delete DELETE /dashboards/uid/{uid}, got %+v", dash.CRUDMapping.Delete)
	}

	// The postDashboard action must be consumed (not emitted as an action).
	for _, a := range resp.IRPreview.Actions {
		if a.Name == "post_dashboard" {
			t.Errorf("postDashboard should be consumed by the override-created resource, but an action was emitted")
		}
	}
}

// TestValidate_ResourceOverrideGenerateDatasource checks that a
// resource_overrides entry with generate_datasource: true emits a data source
// mirroring the matched managed resource. The resource's read operation is
// consumed by its CRUD group (no standalone data source is inferred for it), so
// the opt-in re-emits the read as a data source. The data source is read-shaped
// (path params as inputs, response properties as Computed) and carries the
// resource's SourceOperation as its round-trip marker.
func TestValidate_ResourceOverrideGenerateDatasource(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Pet API", "version": "1.0.0"},
		"config": "provider:\n  name: pet\n  version: \"1.0.0\"\nresource_overrides:\n  - operation: createPet\n    generate_datasource: true\n",
		"paths": {
			"/pets": {
				"post": {
					"operationId": "createPet",
					"requestBody": {"content": {"application/json": {"schema": {"type": "object", "properties": {"name": {"type": "string"}}}}}},
					"responses": {"200": {"description": "ok", "content": {"application/json": {"schema": {"type": "object", "properties": {"id": {"type": "integer"}, "name": {"type": "string"}}}}}}}
				}
			},
			"/pets/{id}": {
				"get": {
					"operationId": "getPet",
					"parameters": [{"name": "id", "in": "path", "required": true, "schema": {"type": "integer"}}],
					"responses": {"200": {"description": "ok", "content": {"application/json": {"schema": {"type": "object", "properties": {"id": {"type": "integer"}, "name": {"type": "string"}}}}}}}
				},
				"delete": {
					"operationId": "deletePet",
					"parameters": [{"name": "id", "in": "path", "required": true, "schema": {"type": "integer"}}],
					"responses": {"200": {"description": "ok"}}
				}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if resp.IRPreview == nil {
		t.Fatal("no IR preview")
	}

	// The resource is inferred from the CRUD group (create POST /pets, read+delete
	// on /pets/{id}), with the read operation consumed.
	var pet *ir.ResourceIR
	for i := range resp.IRPreview.Resources {
		if resp.IRPreview.Resources[i].Name == "pet" {
			pet = &resp.IRPreview.Resources[i]
			break
		}
	}
	if pet == nil {
		t.Fatalf("expected a pet resource, got %+v", resp.IRPreview.Resources)
	}

	// generate_datasource must emit a matching data source.
	var ds *ir.DataSourceIR
	for i := range resp.IRPreview.DataSources {
		if resp.IRPreview.DataSources[i].Name == "pet" {
			ds = &resp.IRPreview.DataSources[i]
			break
		}
	}
	if ds == nil {
		t.Fatalf("expected a pet data source from generate_datasource, got %+v", resp.IRPreview.DataSources)
	}
	if ds.ReadMapping.PathTemplate != "/pets/{id}" || ds.ReadMapping.Method != http.MethodGet {
		t.Errorf("data source read mapping = %s %s, want GET /pets/{id}", ds.ReadMapping.Method, ds.ReadMapping.PathTemplate)
	}
	// The data source must carry the resource's SourceOperation as its round-trip
	// marker (create op), not the read operation's id.
	if ds.SourceOperation != "createPet" {
		t.Errorf("data source SourceOperation = %q, want createPet (resource marker)", ds.SourceOperation)
	}
	// Read-shaped schema: the path param is a Required input, the response-only
	// property is a Computed output.
	foundID, foundName := false, false
	for _, a := range ds.Schema.Attributes {
		switch a.Name {
		case "id":
			foundID = true
			if !a.Required {
				t.Errorf("data source id must be Required (path-param input)")
			}
		case "name":
			foundName = true
			if !a.Computed {
				t.Errorf("data source name must be Computed (response output)")
			}
		}
	}
	if !foundID || !foundName {
		t.Errorf("data source schema missing path-param input or response output; got %+v", ds.Schema.Attributes)
	}
}

// TestValidate_GenerateDatasourceNoMatchWarns verifies the fail-loud path: a
// generate_datasource: true entry whose operation matches no resource emits a
// warning instead of silently producing nothing.
func TestValidate_GenerateDatasourceNoMatchWarns(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Pet API", "version": "1.0.0"},
		"config": "provider:\n  name: pet\n  version: \"1.0.0\"\nresource_overrides:\n  - operation: noSuchOp\n    generate_datasource: true\n",
		"paths": {
			"/pets": {
				"post": {
					"operationId": "createPet",
					"responses": {"200": {"description": "ok"}}
				}
			},
			"/pets/{id}": {
				"get": {
					"operationId": "getPet",
					"parameters": [{"name": "id", "in": "path", "required": true, "schema": {"type": "string"}}],
					"responses": {"200": {"description": "ok"}}
				},
				"delete": {
					"operationId": "deletePet",
					"responses": {"200": {"description": "ok"}}
				}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	warned := false
	for _, d := range resp.Diagnostics {
		if d.Severity == diagnostics.Warning.String() && strings.Contains(d.Summary, "did not match any generated resource") {
			warned = true
		}
	}
	if !warned {
		t.Errorf("expected a no-match warning, got diagnostics: %+v", resp.Diagnostics)
	}
}

// TestValidate_ResourceOverrideNoMatchWarns checks that a resource_overrides
// entry that matches no resource (a typo'd operation or schema name) surfaces a
// warning in the generate/validate path instead of being silently ignored. The
// MCP override-preview tool already reported per-entry matches; this closes the
// gap for the CLI generate path.
func TestValidate_ResourceOverrideNoMatchWarns(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Pet API", "version": "1.0.0"},
		"config": "provider:\n  name: pet\n  version: \"1.0.0\"\nresource_overrides:\n  - operation: creatPett\n    resource_name: renamed\n",
		"paths": {
			"/pets": {
				"post": {
					"operationId": "createPet",
					"responses": {"200": {"description": "ok"}}
				}
			},
			"/pets/{id}": {
				"get": {
					"operationId": "getPet",
					"responses": {"200": {"description": "ok"}}
				},
				"delete": {
					"operationId": "deletePet",
					"responses": {"200": {"description": "ok"}}
				}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	warned := false
	for _, d := range resp.Diagnostics {
		if d.Severity == diagnostics.Warning.String() && strings.Contains(d.Summary, "did not match any generated resource") {
			warned = true
			if !strings.Contains(d.Detail, "creatPett") {
				t.Errorf("warning detail should name the offending override; got %q", d.Detail)
			}
		}
	}
	if !warned {
		t.Errorf("expected a resource-override no-match warning, got diagnostics: %+v", resp.Diagnostics)
	}
}

// TestValidate_ResourceOverrideNoMatch_SkipDoesNotWarn verifies the guard: a
// resource_overrides entry that legitimately matches a resource (here a skip
// opt-out) must not be flagged as a no-match.
func TestValidate_ResourceOverrideNoMatch_SkipDoesNotWarn(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Pet API", "version": "1.0.0"},
		"config": "provider:\n  name: pet\n  version: \"1.0.0\"\nresource_overrides:\n  - operation: createPet\n    skip: true\n",
		"paths": {
			"/pets": {
				"post": {
					"operationId": "createPet",
					"responses": {"200": {"description": "ok"}}
				}
			},
			"/pets/{id}": {
				"get": {
					"operationId": "getPet",
					"responses": {"200": {"description": "ok"}}
				},
				"delete": {
					"operationId": "deletePet",
					"responses": {"200": {"description": "ok"}}
				}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	for _, d := range resp.Diagnostics {
		if strings.Contains(d.Summary, "did not match any generated resource") {
			t.Errorf("skip override matched its resource and must not warn: %+v", d)
		}
	}
	// The skip must still have removed the resource.
	for _, r := range resp.IRPreview.Resources {
		if r.Name == "pet" {
			t.Errorf("pet should be skipped by the override")
		}
	}
}

// TestValidate_SecuritySchemeSelection checks that setting generator.yaml
// `security.scheme` restricts the provider to that scheme (suppressing the OR
// warning and dropping the other scheme's auth attributes).
func TestValidate_SecuritySchemeSelection(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Sec API", "version": "1.0.0"},
		"config": "provider:\n  name: sec\n  version: \"1.0.0\"\nsecurity:\n  scheme: basic\n",
		"components": {
			"securitySchemes": {
				"basic": {"type": "http", "scheme": "basic"},
				"api_key": {"type": "apiKey", "name": "Authorization", "in": "header"}
			}
		},
		"security": [{"basic": []}, {"api_key": []}],
		"paths": {
			"/pets": {
				"get": {"operationId": "listPets", "responses": {"200": {"description": "ok"}}}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if resp.IRPreview == nil {
		t.Fatal("no IR preview")
	}
	// Only the basic scheme should remain.
	if len(resp.IRPreview.SecurityIR.Schemes) != 1 || resp.IRPreview.SecurityIR.Schemes[0].Name != "basic" {
		t.Errorf("expected only the basic scheme, got %+v", resp.IRPreview.SecurityIR.Schemes)
	}
	// The OR warning must be suppressed.
	for _, d := range resp.Diagnostics {
		if strings.Contains(d.Summary, "OR security") {
			t.Errorf("expected OR security warning to be suppressed when a scheme is selected, got %+v", d)
		}
	}
}

// TestValidate_AuthSectionConsumed checks that generator.yaml `auth:`
// entries are read by the transform pipeline and override the auto-derived
// security scheme configuration. Before the fix the auth section was validated
// and round-tripped but never consumed, so header_name, token_url, and the
// env-var hints had no effect on the IR (and therefore on the generated
// provider).
func TestValidate_AuthSectionConsumed(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Auth API", "version": "1.0.0"},
		"config": "provider:\n  name: auth\n  version: \"1.0.0\"\nauth:\n  - scheme: apiKey\n    header_name: X-Custom-Key\n    env_var: MY_CUSTOM_KEY\n",
		"components": {
			"securitySchemes": {
				"api_key": {"type": "apiKey", "name": "X-API-Key", "in": "header"}
			}
		},
		"security": [{"api_key": []}],
		"paths": {
			"/pets": {
				"get": {"operationId": "listPets", "responses": {"200": {"description": "ok"}}}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if resp.IRPreview == nil {
		t.Fatal("no IR preview")
	}
	if len(resp.IRPreview.SecurityIR.Schemes) != 1 {
		t.Fatalf("expected 1 scheme, got %+v", resp.IRPreview.SecurityIR.Schemes)
	}
	scheme := resp.IRPreview.SecurityIR.Schemes[0]
	if scheme.NameField != "X-Custom-Key" {
		t.Errorf("NameField = %q, want %q (auth header_name override)", scheme.NameField, "X-Custom-Key")
	}
	if scheme.EnvVar != "MY_CUSTOM_KEY" {
		t.Errorf("EnvVar = %q, want %q (auth env_var preserved)", scheme.EnvVar, "MY_CUSTOM_KEY")
	}
}

// TestValidate_AuthSectionOAuth2TokenURLOverride locks in the fix for the
// OAuth2 token_url override: the auth entry's token_url replaces the spec's
// token endpoint on the flow the generated provider will use.
func TestValidate_AuthSectionOAuth2TokenURLOverride(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "OAuth API", "version": "1.0.0"},
		"config": "provider:\n  name: oauth\n  version: \"1.0.0\"\nauth:\n  - scheme: oauth2\n    flow: client_credentials\n    token_url: https://override.example/token\n    client_id_env: MY_CLIENT_ID\n    client_secret_env: MY_CLIENT_SECRET\n",
		"components": {
			"securitySchemes": {
				"oauth2": {
					"type": "oauth2",
					"flows": {
						"clientCredentials": {"tokenUrl": "https://spec.example/token", "scopes": {}}
					}
				}
			}
		},
		"security": [{"oauth2": []}],
		"paths": {
			"/pets": {
				"get": {"operationId": "listPets", "responses": {"200": {"description": "ok"}}}
			}
		}
	}`)

	resp := Validate(body)
	if !resp.Valid {
		t.Fatalf("expected valid response, got diagnostics: %+v", resp.Diagnostics)
	}
	if resp.IRPreview == nil {
		t.Fatal("no IR preview")
	}
	if len(resp.IRPreview.SecurityIR.Schemes) != 1 {
		t.Fatalf("expected 1 scheme, got %+v", resp.IRPreview.SecurityIR.Schemes)
	}
	scheme := resp.IRPreview.SecurityIR.Schemes[0]
	if scheme.Flows == nil || scheme.Flows.ClientCredentials == nil {
		t.Fatalf("expected client_credentials flow, got %+v", scheme.Flows)
	}
	if scheme.Flows.ClientCredentials.TokenURL != "https://override.example/token" {
		t.Errorf("client_credentials TokenURL = %q, want %q (auth token_url override)", scheme.Flows.ClientCredentials.TokenURL, "https://override.example/token")
	}
	if scheme.ClientIDEnv != "MY_CLIENT_ID" || scheme.ClientSecretEnv != "MY_CLIENT_SECRET" {
		t.Errorf("env hints = %q/%q, want MY_CLIENT_ID/MY_CLIENT_SECRET", scheme.ClientIDEnv, scheme.ClientSecretEnv)
	}
}

// TestValidate_ConstructOrderDeterministic guards the hard determinism rule
// (identical spec + config → byte-identical output). addPathOperations iterates
// a path's methods via a fixed ordered slice (GET, POST, PUT, PATCH, DELETE)
// rather than ranging the method map, because Go randomizes map iteration order
// per process — an unsorted range made the relative order of same-path
// constructs (e.g. a POST action and a DELETE action on one path) vary across
// runs, surfacing as flaky golden tests and nondeterministic docs/index.md,
// provider.go, and generator.yaml. This spec puts two operations that both
// classify as actions on a single collection path with no instance subpath.
// Their operationIds are chosen to sort OPPOSITE to the fixed method order, so
// a name-sorted or map-ordered build would order them differently: asserting
// the POST-derived action precedes the DELETE-derived action proves the order
// is the fixed method order, not map iteration or name sort.
func TestValidate_ConstructOrderDeterministic(t *testing.T) {
	body := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Batch API", "version": "1.0.0"},
		"paths": {
			"/batch": {
				"post": {
					"operationId": "zzzRunBatch",
					"responses": {"200": {"description": "ok"}}
				},
				"delete": {
					"operationId": "aaaClearBatch",
					"responses": {"200": {"description": "ok"}}
				}
			}
		}
	}`)

	wantOrder := []string{"zzz_run_batch", "aaa_clear_batch"}
	for iter := 0; iter < 20; iter++ {
		resp := Validate(body)
		if !resp.Valid {
			t.Fatalf("iter %d: expected valid response, got diagnostics: %+v", iter, resp.Diagnostics)
		}
		if resp.IRPreview == nil {
			t.Fatalf("iter %d: expected IR preview", iter)
		}
		if len(resp.IRPreview.Actions) != 2 {
			t.Fatalf("iter %d: expected 2 actions, got %d: %+v", iter, len(resp.IRPreview.Actions), resp.IRPreview.Actions)
		}
		gotOrder := []string{resp.IRPreview.Actions[0].Name, resp.IRPreview.Actions[1].Name}
		if gotOrder[0] != wantOrder[0] || gotOrder[1] != wantOrder[1] {
			t.Fatalf("iter %d: action order = %v, want %v (fixed method order POST before DELETE, not name sort)", iter, gotOrder, wantOrder)
		}
	}
}
