package transformer

import (
	"slices"
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/parser"
)

const refSiblingsSpec = `
info: {title: T, version: "1"}
paths:
  /pets:
    post:
      operationId: createPet
      requestBody:
        content:
          application/json:
            schema: {$ref: '#/components/schemas/Alias', required: [legs], properties: {extra: {type: string}}}
      responses: {"201": {description: ok}}
  /plain:
    post:
      operationId: createPlain
      requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/Pet'}}}}
      responses: {"201": {description: ok}}
components:
  schemas:
    Alias: {$ref: '#/components/schemas/Pet', description: alias, properties: {name: {readOnly: true}}}
    Name: {type: string, description: target, minLength: 1, maxLength: 10, pattern: '^a', enum: [a, ab, abc]}
    Count: {type: number, minimum: 0, maximum: 5}
    Address: {type: object, required: [street], properties: {street: {type: string}, zip: {type: string}}}
    Tags: {type: array, items: {type: string}}
    Union: {oneOf: [{$ref: '#/components/schemas/Address'}, {type: string}]}
    Pet:
      type: object
      description: pet
      properties:
        owner_id: {$ref: '#/components/schemas/Name', readOnly: true}
        secret: {$ref: '#/components/schemas/Name', writeOnly: true, x-terraform-force-new: true}
        name: {$ref: '#/components/schemas/Name', description: sibling, minLength: 3, maxLength: 20, pattern: '^b', enum: [ab, abc, b]}
        legs: {$ref: '#/components/schemas/Count', type: integer, minimum: 1, maximum: 8, exclusiveMaximum: 4}
        home: {$ref: '#/components/schemas/Address', required: [zip], properties: {zip: {readOnly: true, minLength: 5}, city: {type: string}}}
        tags: {$ref: '#/components/schemas/Tags', uniqueItems: true, maxItems: 3, items: {maxLength: 4}}
        union: {$ref: '#/components/schemas/Union', properties: {x: {type: string}}}
        old: {$ref: '#/components/schemas/Name', deprecated: true}
        parent: {$ref: '#/components/schemas/Pet', description: the parent, readOnly: true}
`

func refSiblingsOps(t *testing.T, version string) (map[string]map[HTTPMethod]Operation, diagnostics.Diagnostics) {
	t.Helper()
	root, err := parser.LoadFile("spec.yaml", []byte("openapi: "+version+refSiblingsSpec))
	if err != nil {
		t.Fatal(err)
	}
	convert := parser.ConvertV30
	if version == "3.1.0" {
		convert = parser.ConvertV31
	}
	spec, _, err := convert(root)
	if err != nil {
		t.Fatal(err)
	}
	return OperationsFromSpecWithDiagnostics(spec)
}

func TestRefSiblingsApplyInOpenAPI31(t *testing.T) {
	ops, diags := refSiblingsOps(t, "3.1.0")
	plain := ops["/plain"][MethodPost].RequestSchema
	p := plain.Properties

	if !p["owner_id"].ReadOnly || !p["secret"].WriteOnly || !p["secret"].ForceNew || p["owner_id"].WriteOnly {
		t.Errorf("owner_id = %+v, secret = %+v", p["owner_id"], p["secret"])
	}
	name := p["name"]
	if name.Description != "sibling" || *name.MinLength != 3 || *name.MaxLength != 10 || name.Pattern != "^a" ||
		!slices.Equal(name.Enum, []any{"ab", "abc"}) || name.RefName != "Name" {
		t.Errorf("name = %+v", name)
	}
	if owner := p["owner_id"]; owner.Description != "target" || *owner.MinLength != 1 || len(owner.Enum) != 3 {
		t.Errorf("owner_id = %+v; siblings of another reference leaked into it", owner)
	}
	if legs := p["legs"]; legs.Type != "integer" || *legs.Minimum != "1" || *legs.Maximum != "5" || *legs.ExclusiveMaximum != "4" {
		t.Errorf("legs = %+v", legs)
	}
	home := p["home"]
	if !slices.Equal(home.Required, []string{"street", "zip"}) || home.Properties["city"].Type != "string" ||
		!home.Properties["zip"].ReadOnly || home.Properties["zip"].Type != "string" || *home.Properties["zip"].MinLength != 5 {
		t.Errorf("home = %+v", home)
	}
	if tags := p["tags"]; !tags.UniqueItems || *tags.MaxItems != 3 || tags.Items.Type != "string" || *tags.Items.MaxLength != 4 {
		t.Errorf("tags = %+v", tags)
	}
	if parent := p["parent"]; !parent.ReadOnly || parent.Description != "the parent" {
		t.Errorf("parent = %+v", parent)
	}

	// Siblings of every reference in a chain apply, and only to that use.
	create := ops["/pets"][MethodPost].RequestSchema
	if create.Description != "alias" || !create.Properties["name"].ReadOnly || create.Properties["extra"].Type != "string" ||
		!slices.Equal(create.Required, []string{"legs"}) || create.RefName != "Alias" {
		t.Errorf("POST /pets = %+v", create)
	}
	if _, leaked := p["extra"]; leaked || p["name"].ReadOnly || len(plain.Required) != 0 {
		t.Errorf("POST /plain = %+v; siblings of POST /pets leaked into it", plain)
	}

	var conflicts []string
	for _, d := range diags {
		if d.Summary == "Keywords next to $ref cannot be combined" {
			conflicts = append(conflicts, d.Detail)
		}
	}
	slices.Sort(conflicts)
	if len(conflicts) != 1 || !strings.HasPrefix(conflicts[0], `pattern next to $ref "#/components/schemas/Name"`) {
		t.Errorf("conflicts = %q", conflicts)
	}
	union := p["union"]
	if len(union.Properties) != 0 || len(union.OneOf) != 2 || union.OneOf[0].Properties["x"].Type != "string" ||
		union.OneOf[0].Properties["zip"].Type != "string" || len(union.OneOf[1].Properties) != 0 {
		t.Errorf("union = %+v", union)
	}
	if old := p["old"]; !old.Deprecated || old.Type != "string" || p["owner_id"].Deprecated {
		t.Errorf("old = %+v, owner_id = %+v", old, p["owner_id"])
	}
}

func TestRefSiblingsAreIgnoredBeforeOpenAPI31(t *testing.T) {
	ops, _ := refSiblingsOps(t, "3.0.3")
	pet := ops["/plain"][MethodPost].RequestSchema
	if owner := pet.Properties["owner_id"]; owner.ReadOnly || owner.Description != "target" {
		t.Errorf("owner_id = %+v", owner)
	}
	if name := pet.Properties["name"]; name.Description != "target" || *name.MinLength != 1 {
		t.Errorf("name = %+v", name)
	}
	if home := pet.Properties["home"]; len(home.Properties) != 2 || home.Properties["zip"].ReadOnly {
		t.Errorf("home = %+v", home)
	}
}
