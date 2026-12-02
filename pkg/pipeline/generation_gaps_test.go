package pipeline

import (
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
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

const membersSpec = `openapi: 3.0.3
info: {title: Members, version: "1.0"}
servers: [{url: "https://api.example.com"}]
paths:
  /v1/projects/{id}/members:
    parameters:
      - {name: id, in: path, required: true, schema: {type: string}}
    post:
      operationId: addMember
      requestBody:
        required: true
        content:
          application/json:
            schema: {$ref: '#/components/schemas/MemberInput'}
      responses:
        "201":
          description: created
          content:
            application/json:
              schema: {$ref: '#/components/schemas/Member'}
  /v1/projects/{id}/members/{userId}:
    parameters:
      - {name: id, in: path, required: true, description: The project id., schema: {type: string}}
      - {name: userId, in: path, required: true, schema: {type: string}}
    get:
      operationId: getMember
      responses:
        "200":
          description: ok
          content:
            application/json:
              schema: {$ref: '#/components/schemas/Member'}
    delete:
      operationId: removeMember
      responses:
        "204": {description: deleted}
components:
  schemas:
    MemberInput:
      type: object
      required: [userId]
      properties:
        userId: {type: string}
        role: {type: string}
    Member:
      type: object
      properties:
        id: {type: string, readOnly: true}
        userId: {type: string}
        role: {type: string}`

// TestChildResource_ParentIDPathParamRenamed covers a child resource whose
// parent path parameter is named like the child's own server-assigned id
// (/v1/projects/{id}/members/{userId} with a member `id`): both the resource
// and its data source expose the parent as project_id bound to {id}, the
// member id stays Computed, and the resource imports as
// {project_id}:{user_id} without a computed-only warning.
func TestChildResource_ParentIDPathParamRenamed(t *testing.T) {
	cfg := &config.Config{
		Provider: config.ProviderConfig{Name: "members", Version: "0.1.0"},
		ResourceOverrides: []config.ResourceOverride{{
			Operation: "addMember", GenerateDatasource: boolPtr(true),
		}},
	}
	p, _, diags, err := BuildProviderIR([]byte(membersSpec), cfg)
	if err != nil || diags.HasErrors() {
		t.Fatalf("BuildProviderIR: %v %v", err, diags)
	}
	for _, d := range diags {
		if strings.Contains(d.Summary, "import suppressed") {
			t.Errorf("unexpected import warning: %+v", d)
		}
	}
	member := findResource(t, p, "member")
	check := func(kind string, attrs []ir.AttributeIR) {
		t.Helper()
		parent, ok := attrByName(attrs, "project_id")
		if !ok || !parent.Required || parent.PathPlaceholder != "id" {
			t.Errorf("%s project_id = %+v (found %v), want Required with PathPlaceholder id", kind, parent, ok)
		}
		if id, _ := attrByName(attrs, "id"); !id.ComputedOnly() || id.PathPlaceholder != "" {
			t.Errorf("%s id = %+v, want the Computed-only member id", kind, id)
		}
	}
	check("resource", member.Schema.Attributes)
	if parent, _ := attrByName(member.Schema.Attributes, "project_id"); !parent.ForceNew || !parent.PathParam {
		t.Errorf("resource project_id should force replacement and stay out of the body: %+v", parent)
	}
	if member.ImportIDFormat != "{project_id}:{user_id}" {
		t.Errorf("ImportIDFormat = %q, want {project_id}:{user_id}", member.ImportIDFormat)
	}
	var found bool
	for _, ds := range p.DataSources {
		if ds.Name == "member" {
			found = true
			check("data source", ds.Schema.Attributes)
		}
	}
	if !found {
		t.Fatal("member data source missing")
	}
}

// widgetsSpec has a server-assigned (readOnly) id addressed by {id}, plus a
// required readOnly created_at — both valid OpenAPI that used to warn.
const widgetsSpec = `openapi: 3.0.3
info: {title: Widgets, version: "1.0"}
servers: [{url: "https://api.example.com"}]
paths:
  /widgets:
    post:
      operationId: createWidget
      requestBody:
        required: true
        content:
          application/json:
            schema: {$ref: '#/components/schemas/Widget'}
      responses:
        "201":
          description: created
          content:
            application/json:
              schema: {$ref: '#/components/schemas/Widget'}
  /widgets/{id}:
    parameters:
      - {name: id, in: path, required: true, schema: {type: string}}
    get:
      operationId: getWidget
      responses:
        "200":
          description: ok
          content:
            application/json:
              schema: {$ref: '#/components/schemas/Widget'}
    delete:
      operationId: deleteWidget
      responses:
        "204": {description: deleted}
components:
  schemas:
    Widget:
      type: object
      required: [id, name, created_at]
      properties:
        id: {type: string, readOnly: true}
        created_at: {type: string, readOnly: true}
        name: {type: string}
`

func importWarnings(diags diagnostics.Diagnostics) []diagnostics.Diagnostic {
	var out []diagnostics.Diagnostic
	for _, d := range diags {
		if d.Severity == diagnostics.Warning && strings.Contains(d.Summary, "computed-only") {
			out = append(out, d)
		}
	}
	return out
}

// TestImportComputedID covers importing by a server-assigned identifier: it
// works without any setting and without a warning. allow_computed_import:
// false rules it out, unless import_format asks for it. The required readOnly
// properties do not warn.
func TestImportComputedID(t *testing.T) {
	build := func(ro config.ResourceOverride) (ir.ResourceIR, diagnostics.Diagnostics) {
		t.Helper()
		ro.Operation = "createWidget"
		cfg := &config.Config{
			Provider:          config.ProviderConfig{Name: "widgets", Version: "0.1.0"},
			ResourceOverrides: []config.ResourceOverride{ro},
		}
		p, _, diags, err := BuildProviderIR([]byte(widgetsSpec), cfg)
		if err != nil || diags.HasErrors() {
			t.Fatalf("BuildProviderIR: %v %v", err, diags)
		}
		for _, d := range diags {
			if strings.Contains(strings.ToLower(d.Summary), "readonly") {
				t.Errorf("required readOnly property must not warn: %+v", d)
			}
		}
		return findResource(t, p, "widget"), diags
	}

	r, diags := build(config.ResourceOverride{IDAttribute: "id", ImportFormat: "{id}"})
	if got := importWarnings(diags); len(got) != 0 || !r.Importable {
		t.Errorf("default: want importable without a warning, got importable=%v, %+v", r.Importable, got)
	}

	no := false
	r, diags = build(config.ResourceOverride{IDAttribute: "id", ImportFormat: "{id}", AllowComputedImport: &no})
	if got := importWarnings(diags); len(got) != 1 || !r.Importable || r.AllowComputedImport != &no {
		t.Errorf("a format that contradicts allow_computed_import: false: want importable with 1 warning, got importable=%v, %+v", r.Importable, got)
	}

	r, diags = build(config.ResourceOverride{AllowComputedImport: &no})
	if got := importWarnings(diags); len(got) != 0 || r.Importable || r.ImportIDFormat != "" {
		t.Errorf("allow_computed_import: false: want no import and no warning, got importable=%v format=%q, %+v", r.Importable, r.ImportIDFormat, got)
	}

	r, diags = build(config.ResourceOverride{})
	if got := importWarnings(diags); len(got) != 0 || !r.Importable || r.ImportIDFormat != "{id}" {
		t.Errorf("no setting: want importable by {id}, got importable=%v format=%q, %+v", r.Importable, r.ImportIDFormat, got)
	}
}
