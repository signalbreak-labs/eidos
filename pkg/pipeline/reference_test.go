package pipeline

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

func buildWithoutProblems(t *testing.T, spec string, cfg *config.Config) (*ir.ProviderIR, diagnostics.Diagnostics) {
	t.Helper()
	provider, _, diags, err := BuildProviderIR([]byte(spec), cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range diags {
		if d.Severity == diagnostics.Error || d.Summary == "Managed resource has no writable attributes" {
			t.Fatalf("unexpected diagnostic: %s", d)
		}
	}
	return provider, diags
}

func attributeNames(attrs []ir.AttributeIR) []string {
	names := make([]string, 0, len(attrs))
	for _, a := range attrs {
		names = append(names, a.Name)
	}
	slices.Sort(names)
	return names
}

// Bundlers refer to the first use of a shared schema by its path through the
// document instead of giving it a component. The decoy is a component named
// like the pointer's last segment.
func TestResourceFromSchemasReferencedByPath(t *testing.T) {
	provider, _ := buildWithoutProblems(t, `
openapi: 3.0.3
info: {title: T, version: "1"}
paths:
  /things:
    get:
      operationId: listThings
      responses:
        "200":
          description: ok
          content:
            application/json:
              schema:
                type: array
                items:
                  type: object
                  required: [name]
                  properties: {id: {type: string, readOnly: true}, name: {type: string}, size: {type: integer}}
    post:
      operationId: createThing
      requestBody:
        content: {application/json: {schema: {$ref: '#/paths/~1things/get/responses/200/content/application~1json/schema/items'}}}
      responses:
        "201": {$ref: '#/paths/~1things~1%7Bid%7D/get/responses/200'}
  /things/{id}:
    get:
      operationId: getThing
      parameters: [{name: id, in: path, required: true, schema: {type: string}}]
      responses:
        "200":
          description: ok
          content: {application/json: {schema: {$ref: '#/paths/~1things/get/responses/200/content/application~1json/schema/items'}}}
    delete:
      operationId: deleteThing
      parameters: [{$ref: '#/paths/~1things~1%7Bid%7D/get/parameters/0'}]
      responses: {"204": {description: gone}}
components:
  schemas:
    items: {type: object, properties: {decoy: {type: string}}}
`, nil)
	if len(provider.Resources) != 1 {
		t.Fatalf("resources = %+v", provider.Resources)
	}
	if got := attributeNames(provider.Resources[0].Schema.Attributes); !slices.Equal(got, []string{"id", "name", "size"}) {
		t.Errorf("attributes = %v", got)
	}
}

func TestResourceFromSwaggerBodyReference(t *testing.T) {
	provider, _ := buildWithoutProblems(t, `
swagger: "2.0"
info: {title: T, version: "1"}
host: api.example.com
schemes: [https]
paths:
  /pets:
    post:
      operationId: createPet
      parameters: [{$ref: '#/parameters/PetBody'}]
      responses: {"201": {description: ok, schema: {$ref: '#/definitions/Pet'}}}
  /pets/{id}:
    parameters: [{name: id, in: path, required: true, type: string}]
    get: {operationId: getPet, responses: {"200": {description: ok, schema: {$ref: '#/definitions/Pet'}}}}
    delete: {operationId: deletePet, responses: {"204": {description: gone}}}
parameters:
  PetBody: {name: body, in: body, required: true, schema: {$ref: '#/definitions/Pet'}}
definitions:
  Pet: {type: object, required: [name], properties: {id: {type: string, readOnly: true}, name: {type: string}}}
`, nil)
	if len(provider.Resources) != 1 {
		t.Fatalf("resources = %+v", provider.Resources)
	}
	for _, a := range provider.Resources[0].Schema.Attributes {
		if a.Name == "name" && !a.Required {
			t.Errorf("name = %+v, want it required from the referenced body", a)
		}
	}
}

const sharedPathItems = `
openapi: 3.1.0
info: {title: T, version: "1"}
paths:
  /a/status: {$ref: '#/components/pathItems/Status'}
  /b/status: {$ref: '#/components/pathItems/Status'}
  /pets: {$ref: '#/components/pathItems/Pets'}
  /pets/{id}: {$ref: '#/components/pathItems/Pet'}
components:
  schemas:
    Pet: {type: object, required: [name], properties: {id: {type: string, readOnly: true}, name: {type: string}}}
  pathItems:
    Status:
      get:
        operationId: getStatus
        responses: {"200": {description: ok, content: {application/json: {schema: {type: object, properties: {up: {type: boolean}}}}}}}
    Pets:
      post:
        operationId: createPet
        requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/Pet'}}}}
        responses: {"201": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Pet'}}}}}
    Pet:
      parameters: [{name: id, in: path, required: true, schema: {type: string}}]
      get:
        operationId: getPet
        responses: {"200": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Pet'}}}}}
      delete: {operationId: deletePet, responses: {"204": {description: gone}}}
`

func TestConstructsFromReferencedPathItems(t *testing.T) {
	provider, diags := buildWithoutProblems(t, sharedPathItems, nil)
	if len(provider.Resources) != 1 || provider.Resources[0].CRUDMapping.Delete.Method != http.MethodDelete {
		t.Errorf("resources = %+v, want one complete resource", provider.Resources)
	}
	paths := map[string]string{}
	for _, d := range provider.DataSources {
		paths[d.ReadMapping.PathTemplate] = d.Name
	}
	if a, b := paths["/a/status"], paths["/b/status"]; a == "" || b == "" || a == b {
		t.Errorf("data sources = %v, want one per path with its own name", paths)
	}
	found := false
	for _, d := range diags {
		found = found || (d.Summary == "Operation shared by several paths" && strings.Contains(d.Detail, `"/b/status" reuses operation "getStatus" of path "/a/status"`))
	}
	if !found {
		t.Errorf("the shared operation is not reported: %v", diags)
	}

	// Filters apply to every path that shares the operation.
	provider, _ = buildWithoutProblems(t, sharedPathItems, &config.Config{SkipOperations: []string{"getStatus"}})
	for _, d := range provider.DataSources {
		if strings.HasSuffix(d.ReadMapping.PathTemplate, "/status") {
			t.Errorf("%s was generated although getStatus is skipped", d.ReadMapping.PathTemplate)
		}
	}
}
