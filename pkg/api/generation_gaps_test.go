package api

import (
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// groupsSpec models a resource with a top-level identity `name` and a nested
// `items[].name`: the shape behind the v0.11.0 force_new report.
const groupsSpec = `openapi: 3.0.3
info: {title: Groups, version: "1.0"}
servers: [{url: "https://api.example.com"}]
paths:
  /v1/groups:
    post:
      operationId: createGroup
      requestBody:
        required: true
        content:
          application/json:
            schema: {$ref: '#/components/schemas/Group'}
      responses:
        "201":
          description: created
          content:
            application/json:
              schema: {$ref: '#/components/schemas/Group'}
  /v1/groups/{name}:
    parameters:
      - {name: name, in: path, required: true, schema: {type: string}}
    get:
      operationId: getGroup
      responses:
        "200":
          description: ok
          content:
            application/json:
              schema: {$ref: '#/components/schemas/Group'}
    put:
      operationId: updateGroup
      requestBody:
        required: true
        content:
          application/json:
            schema: {$ref: '#/components/schemas/Group'}
      responses:
        "200":
          description: ok
          content:
            application/json:
              schema: {$ref: '#/components/schemas/Group'}
    delete:
      operationId: deleteGroup
      responses:
        "204": {description: deleted}
components:
  schemas:
    Group:
      type: object
      required: [name]
      properties:
        name: {type: string}
        region:
          type: string
          x-terraform-force-new: true
        items:
          type: array
          items:
            type: object
            properties:
              name: {type: string}
              kind:
                type: string
                x-terraform-force-new: true
`

// TestForceNewExtension_HonoredAtDeclaredDepth verifies x-terraform-force-new
// marks exactly the property it is declared on — top-level or nested — and
// that the nested same-named `items[].name` is never forced.
func TestForceNewExtension_HonoredAtDeclaredDepth(t *testing.T) {
	p, _, diags, err := BuildProviderIR([]byte(groupsSpec), nil)
	if err != nil {
		t.Fatalf("BuildProviderIR: %v", err)
	}
	if diags.HasErrors() {
		t.Fatalf("unexpected errors: %v", diags)
	}
	group := findResource(t, p, "group")
	region, ok := attrByName(group.Schema.Attributes, "region")
	if !ok || !region.ForceNew {
		t.Errorf("region ForceNew = %v (found %v), want true from x-terraform-force-new", region.ForceNew, ok)
	}
	items, ok := attrByName(group.Schema.Attributes, "items")
	if !ok || items.Schema.Collection == nil {
		t.Fatalf("items list attribute missing: %+v", items)
	}
	elem := items.Schema.Collection.ElementType.Attributes
	if kind, _ := attrByName(elem, "kind"); !kind.ForceNew {
		t.Error("items[].kind ForceNew = false, want true from x-terraform-force-new")
	}
	if name, _ := attrByName(elem, "name"); name.ForceNew {
		t.Error("items[].name ForceNew = true, want false")
	}
}

// TestDatasourceDescription_FromReadAndOverrides covers the data source
// description: a generate_datasource data source takes its read operation's
// description, datasource_description replaces it, and datasource_overrides
// can set the description of an inferred data source.
func TestDatasourceDescription_FromReadAndOverrides(t *testing.T) {
	spec := strings.Replace(groupsSpec, "      operationId: getGroup\n",
		"      operationId: getGroup\n      description: Reads a group. Requires the groups:read permission.\n", 1)
	build := func(ro config.ResourceOverride) ir.DataSourceIR {
		t.Helper()
		ro.Operation = "createGroup"
		ro.GenerateDatasource = boolPtr(true)
		cfg := &config.Config{
			Provider:          config.ProviderConfig{Name: "groups", Version: "0.1.0"},
			ResourceOverrides: []config.ResourceOverride{ro},
		}
		p, _, diags, err := BuildProviderIR([]byte(spec), cfg)
		if err != nil || diags.HasErrors() {
			t.Fatalf("BuildProviderIR: %v %v", err, diags)
		}
		for _, ds := range p.DataSources {
			if ds.Name == "group" {
				return ds
			}
		}
		t.Fatalf("no group data source among %+v", p.DataSources)
		return ir.DataSourceIR{}
	}
	if got := build(config.ResourceOverride{}).Description; got != "Reads a group. Requires the groups:read permission." {
		t.Errorf("description = %q, want the read operation's description", got)
	}
	if got := build(config.ResourceOverride{DatasourceDescription: "Custom."}).Description; got != "Custom." {
		t.Errorf("description = %q, want the datasource_description override", got)
	}
}
