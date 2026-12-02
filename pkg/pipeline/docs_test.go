package pipeline

import (
	"reflect"
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/ir"
)

func TestDocsFromTagsAndExternalDocs(t *testing.T) {
	provider, _, diags, err := BuildProviderIR([]byte(`
openapi: 3.0.3
info: {title: Docs, version: "1"}
externalDocs: {url: 'https://example.com/docs'}
paths:
  /pets:
    get: {operationId: listPets, tags: [Animals], responses: {"200": {description: ok, content: {application/json: {schema: {type: array, items: {$ref: '#/components/schemas/Pet'}}}}}}}
    post:
      operationId: createPet
      tags: [Pets, Animals]
      requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/Pet'}}}}
      responses: {"201": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Pet'}}}}}
  /pets/{id}:
    parameters: [{name: id, in: path, required: true, schema: {type: string}}]
    get:
      operationId: getPet
      externalDocs: {url: 'https://example.com/pets', description: About pets.}
      responses: {"200": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Pet'}}}}}
    delete: {operationId: deletePet, responses: {"204": {description: gone}}}
  /pets/{id}/groom:
    post:
      operationId: groomPet
      tags: [Care]
      externalDocs: {url: 'javascript:alert(1)'}
      parameters: [{name: id, in: path, required: true, schema: {type: string}}]
      responses: {"204": {description: done}}
  /lookup:
    get:
      operationId: lookupBreed
      tags: [Breeds]
      x-terraform-function: true
      parameters: [{name: q, in: query, required: true, schema: {type: string}}]
      responses: {"200": {description: ok, content: {application/json: {schema: {type: string}}}}}
components:
  schemas:
    Pet: {type: object, properties: {id: {type: string, readOnly: true}, name: {type: string}}}
`), nil)
	if err != nil || diags.HasErrors() {
		t.Fatal(err, diags)
	}
	got := map[string]ir.DocsIR{
		"provider": provider.Docs, "resource": provider.Resources[0].Docs, "action": provider.Actions[0].Docs,
		"function": provider.Functions[0].Docs, "list": provider.ListResources[0].Docs,
	}
	want := map[string]ir.DocsIR{
		"provider": {SeeAlso: &ir.LinkIR{URL: "https://example.com/docs"}},
		"resource": {Subcategory: "Pets", SeeAlso: &ir.LinkIR{URL: "https://example.com/pets", Description: "About pets."}},
		"action":   {Subcategory: "Care"},
		"function": {Subcategory: "Breeds"},
		"list":     {Subcategory: "Animals"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	reported := 0
	for _, d := range diags {
		if d.Summary == "External documentation is not linked" && strings.Contains(d.Detail, "javascript:") {
			reported++
		}
	}
	if reported != 1 {
		t.Errorf("the link that is left out is reported %d times: %v", reported, diags)
	}
}
