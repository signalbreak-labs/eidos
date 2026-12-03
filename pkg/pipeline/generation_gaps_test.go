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

// projectChildrenSpec has two children of a project whose paths name the
// project {id}: a member without an id property, and a task whose own id is
// read-only. Both have a projectId property.
const projectChildrenSpec = `openapi: 3.0.3
info: {title: Projects, version: "1.0"}
servers: [{url: "https://api.example.com"}]
paths:
  /v1/projects/{id}/members:
    post:
      operationId: createMember
      parameters: [{in: path, name: id, required: true, schema: {type: string}}]
      requestBody: {required: true, content: {application/json: {schema: {$ref: '#/components/schemas/Member'}}}}
      responses: {'201': {description: created, content: {application/json: {schema: {$ref: '#/components/schemas/Member'}}}}}
  /v1/projects/{id}/members/{userId}:
    parameters:
      - {in: path, name: id, required: true, schema: {type: string}}
      - {in: path, name: userId, required: true, schema: {type: string}}
    get:
      operationId: getMember
      responses: {'200': {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Member'}}}}}
    put:
      operationId: updateMember
      requestBody: {required: true, content: {application/json: {schema: {$ref: '#/components/schemas/Member'}}}}
      responses: {'200': {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Member'}}}}}
    delete:
      operationId: deleteMember
      responses: {'204': {description: deleted}}
  /v1/projects/{id}/tasks:
    post:
      operationId: createTask
      parameters: [{in: path, name: id, required: true, schema: {type: string}}]
      requestBody: {required: true, content: {application/json: {schema: {$ref: '#/components/schemas/Task'}}}}
      responses: {'201': {description: created, content: {application/json: {schema: {$ref: '#/components/schemas/Task'}}}}}
  /v1/projects/{id}/tasks/{taskId}:
    parameters:
      - {in: path, name: id, required: true, schema: {type: string}}
      - {in: path, name: taskId, required: true, schema: {type: string}}
    get:
      operationId: getTask
      responses: {'200': {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Task'}}}}}
    put:
      operationId: updateTask
      requestBody: {required: true, content: {application/json: {schema: {$ref: '#/components/schemas/Task'}}}}
      responses: {'200': {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Task'}}}}}
    delete:
      operationId: deleteTask
      responses: {'204': {description: deleted}}
components:
  schemas:
    Member:
      type: object
      required: [projectId, userId, role]
      properties:
        projectId: {type: string}
        userId: {type: string}
        role: {type: string}
    Task:
      type: object
      required: [projectId, title]
      properties:
        id: {type: string, readOnly: true}
        projectId: {type: string}
        title: {type: string}`

// TestChildResource_GenericParentPathParam covers a parent's {id} on children
// that do not have an id of their own (member) or have one beside a property
// for the parent (task). The project_id property fills {id} in every request,
// of the resource and of the data source, and no attribute named id stands
// for the project.
func TestChildResource_GenericParentPathParam(t *testing.T) {
	cfg := &config.Config{
		Provider: config.ProviderConfig{Name: "projects", Version: "0.1.0"},
		ResourceOverrides: []config.ResourceOverride{
			{Operation: "createMember", ResourceName: "member", DatasourceName: "member", IDAttribute: "user_id", GenerateDatasource: boolPtr(true)},
			{Operation: "createTask", ResourceName: "task", DatasourceName: "task", IDAttribute: "id", GenerateDatasource: boolPtr(true)},
		},
	}
	p, _, diags, err := BuildProviderIR([]byte(projectChildrenSpec), cfg)
	if err != nil || diags.HasErrors() {
		t.Fatalf("BuildProviderIR: %v %v", err, diags)
	}
	parent := func(kind string, attrs []ir.AttributeIR) {
		t.Helper()
		a, ok := attrByName(attrs, "project_id")
		if !ok || !a.Required || a.PathPlaceholder != "id" || a.WireName != "projectId" {
			t.Errorf("%s project_id = %+v (found %v), want the Required projectId property for {id}", kind, a, ok)
		}
	}
	bindings := func(r ir.ResourceIR, own string) {
		t.Helper()
		create := r.CRUDMapping.Create.PathBindings["id"]
		if create != "project_id" {
			t.Errorf("%s create binds {id} to %q, want project_id", r.Name, create)
		}
		for _, m := range []ir.OperationMappingIR{r.CRUDMapping.Read, *r.CRUDMapping.Update, r.CRUDMapping.Delete} {
			if got := m.PathBindings["id"]; got != "project_id" {
				t.Errorf("%s %s binds {id} to %q, want project_id", r.Name, m.Method, got)
			}
			if got := m.PathBindings[own]; own != "" && got != "id" {
				t.Errorf("%s %s binds {%s} to %q, want id", r.Name, m.Method, own, got)
			}
		}
	}

	member := findResource(t, p, "member")
	parent("member resource", member.Schema.Attributes)
	if a, _ := attrByName(member.Schema.Attributes, "project_id"); !a.ForceNew || a.PathParam || a.ReadPresence != ir.ReadAlways {
		t.Errorf("member project_id = %+v, want it to force replacement, stay in the body and be read", a)
	}
	if a, ok := attrByName(member.Schema.Attributes, "id"); ok {
		t.Errorf("member has an id attribute: %+v", a)
	}
	bindings(member, "")
	if member.ImportIDFormat != "{project_id}:{user_id}" {
		t.Errorf("member ImportIDFormat = %q, want {project_id}:{user_id}", member.ImportIDFormat)
	}

	task := findResource(t, p, "task")
	parent("task resource", task.Schema.Attributes)
	if a, _ := attrByName(task.Schema.Attributes, "project_id"); !a.ForceNew {
		t.Errorf("task project_id = %+v, want it to force replacement", a)
	}
	if a, _ := attrByName(task.Schema.Attributes, "id"); !a.ComputedOnly() || a.PathPlaceholder != "" {
		t.Errorf("task id = %+v, want the Computed-only task id", a)
	}
	bindings(task, "taskId")

	for _, ds := range p.DataSources {
		switch ds.Name {
		case "member":
			parent("member data source", ds.Schema.Attributes)
			if a, ok := attrByName(ds.Schema.Attributes, "id"); ok {
				t.Errorf("member data source has an id attribute: %+v", a)
			}
		case "task":
			parent("task data source", ds.Schema.Attributes)
			if a, _ := attrByName(ds.Schema.Attributes, "id"); !a.ComputedOnly() {
				t.Errorf("task data source id = %+v, want Computed only", a)
			}
		}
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

// rulesSpec has a oneOf in a recursive schema, one of whose alternatives
// recurses on its own (Rule.match), and a oneOf that has only such an
// alternative (Rule.only).
const rulesSpec = `openapi: 3.0.3
info: {title: Rules, version: "1.0"}
servers: [{url: "https://api.example.com"}]
paths:
  /v1/rulesets:
    post:
      operationId: createRuleSet
      requestBody: {required: true, content: {application/json: {schema: {$ref: '#/components/schemas/RuleSet'}}}}
      responses: {'201': {description: created, content: {application/json: {schema: {$ref: '#/components/schemas/RuleSet'}}}}}
  /v1/rulesets/{name}:
    parameters: [{in: path, name: name, required: true, schema: {type: string}}]
    get:
      operationId: getRuleSet
      responses: {'200': {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/RuleSet'}}}}}
    delete:
      operationId: deleteRuleSet
      responses: {'204': {description: deleted}}
components:
  schemas:
    RuleSet:
      type: object
      required: [name]
      properties:
        name: {type: string}
        rules: {type: array, items: {$ref: '#/components/schemas/Rule'}}
    Rule:
      type: object
      properties:
        match: {$ref: '#/components/schemas/Condition'}
        only: {oneOf: [{$ref: '#/components/schemas/ConditionMap'}]}
        rules: {type: array, items: {$ref: '#/components/schemas/Rule'}}
    Condition:
      oneOf:
        - {type: string}
        - {$ref: '#/components/schemas/ConditionMap'}
    ConditionMap:
      type: object
      additionalProperties:
        anyOf:
          - {type: string}
          - {$ref: '#/components/schemas/ConditionMap'}`

// TestRecursionCutUnionAlternative covers a oneOf at the depth where
// max_recursion_depth cuts one of its alternatives: it stays an object with an
// attribute for each other alternative, as at the levels above, and the IR
// says that alternatives are missing. A oneOf whose alternatives are all cut
// is left out, like a property that recurses further.
func TestRecursionCutUnionAlternative(t *testing.T) {
	cfg := &config.Config{Provider: config.ProviderConfig{Name: "rules", Version: "0.1.0"}, MaxRecursionDepth: 3}
	p, _, diags, err := BuildProviderIR([]byte(rulesSpec), cfg)
	if err != nil || diags.HasErrors() {
		t.Fatalf("BuildProviderIR: %v %v", err, diags)
	}
	attrs := findResource(t, p, "ruleset").Schema.Attributes
	for depth := 1; ; depth++ {
		rules, ok := attrByName(attrs, "rules")
		if !ok {
			if depth != 4 {
				t.Fatalf("the rules end at level %d, want 4", depth)
			}
			break
		}
		attrs = rules.Schema.Collection.ElementType.Attributes
		match, _ := attrByName(attrs, "match")
		alternatives := make([]string, 0, len(match.Schema.Attributes))
		for _, a := range match.Schema.Attributes {
			alternatives = append(alternatives, a.Name)
		}
		want, cut := "string condition_map", false
		if depth == 3 {
			want, cut = "string", true
		}
		if !match.Schema.VariantUnion || strings.Join(alternatives, " ") != want || match.Schema.CutAlternatives != cut {
			t.Errorf("match at level %d: alternatives %v, cut %v, want %q, cut %v", depth, alternatives, match.Schema.CutAlternatives, want, cut)
		}
		if _, ok := attrByName(attrs, "only"); ok == (depth == 3) {
			t.Errorf("only at level %d: found %v", depth, ok)
		}
	}
}

// tokenSpec has a writeOnly property that create and update share, but that
// the API only uses on create.
const tokenSpec = `openapi: 3.0.3
info: {title: Tokens, version: "1.0"}
servers: [{url: "https://api.example.com"}]
paths:
  /v1/tokens:
    post:
      operationId: createToken
      requestBody: {required: true, content: {application/json: {schema: {$ref: '#/components/schemas/Token'}}}}
      responses: {'201': {description: created, content: {application/json: {schema: {$ref: '#/components/schemas/Token'}}}}}
  /v1/tokens/{id}:
    parameters: [{in: path, name: id, required: true, schema: {type: string}}]
    get:
      operationId: getToken
      responses: {'200': {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Token'}}}}}
    put:
      operationId: updateToken
      requestBody: {required: true, content: {application/json: {schema: {$ref: '#/components/schemas/Token'}}}}
      responses: {'200': {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Token'}}}}}
    delete:
      operationId: deleteToken
      responses: {'204': {description: deleted}}
components:
  schemas:
    Token:
      type: object
      required: [name]
      properties:
        id: {type: string, readOnly: true}
        name: {type: string}
        ttlDays: {type: integer, writeOnly: true}`

// TestForceNewWriteOnly covers force_new for a write-only property, by each of
// its names: the version of the write-only argument forces replacement, since
// Terraform plans no value for the argument itself.
func TestForceNewWriteOnly(t *testing.T) {
	for _, entry := range []string{"ttl_days", "ttl_days_wo", "ttl_days_wo_version"} {
		cfg := &config.Config{
			Provider:          config.ProviderConfig{Name: "tokens", Version: "0.1.0"},
			ResourceOverrides: []config.ResourceOverride{{Operation: "createToken", ResourceName: "token", ForceNew: []string{entry}}},
		}
		p, _, diags, err := BuildProviderIR([]byte(tokenSpec), cfg)
		if err != nil || diags.HasErrors() {
			t.Fatalf("%s: BuildProviderIR: %v %v", entry, err, diags)
		}
		for _, d := range diags {
			if strings.Contains(d.Summary, "force_new") || strings.Contains(d.Summary, "replacement") {
				t.Errorf("%s: unexpected diagnostic %+v", entry, d)
			}
		}
		attrs := findResource(t, p, "token").Schema.Attributes
		wo, _ := attrByName(attrs, "ttl_days_wo")
		version, _ := attrByName(attrs, "ttl_days_wo_version")
		if !wo.WriteOnly || wo.ForceNew || !version.ForceNew {
			t.Errorf("%s: ttl_days_wo WriteOnly %v ForceNew %v, ttl_days_wo_version ForceNew %v; want only the version to force replacement",
				entry, wo.WriteOnly, wo.ForceNew, version.ForceNew)
		}
	}
}

// TestNotSensitiveExtension covers x-terraform-sensitive: false on properties
// whose names look secret: their attributes are not Sensitive, at any depth and
// in data sources too, while other names still are.
func TestNotSensitiveExtension(t *testing.T) {
	spec := strings.Replace(tokenSpec, "        ttlDays: {type: integer, writeOnly: true}", `        ttlDays: {type: integer, writeOnly: true}
        secretUris: {type: object, additionalProperties: {type: string}, x-terraform-sensitive: false}
        clientSecret: {type: string}
        vault:
          type: object
          properties:
            secretPath: {type: string, x-terraform-sensitive: "false"}
            password: {type: string, format: password, x-terraform-sensitive: false}`, 1)
	cfg := &config.Config{
		Provider:          config.ProviderConfig{Name: "tokens", Version: "0.1.0"},
		ResourceOverrides: []config.ResourceOverride{{Operation: "createToken", ResourceName: "token", GenerateDatasource: boolPtr(true)}},
	}
	p, _, diags, err := BuildProviderIR([]byte(spec), cfg)
	if err != nil || diags.HasErrors() {
		t.Fatalf("BuildProviderIR: %v %v", err, diags)
	}
	check := func(kind string, attrs []ir.AttributeIR) {
		t.Helper()
		uris, _ := attrByName(attrs, "secret_uris")
		secret, _ := attrByName(attrs, "client_secret")
		vault, _ := attrByName(attrs, "vault")
		path, _ := attrByName(vault.Schema.Attributes, "secret_path")
		password, _ := attrByName(vault.Schema.Attributes, "password")
		if uris.Sensitive || !secret.Sensitive || path.Sensitive || password.Sensitive {
			t.Errorf("%s: Sensitive of secret_uris %v, client_secret %v, vault.secret_path %v, vault.password %v; want false, true, false, false",
				kind, uris.Sensitive, secret.Sensitive, path.Sensitive, password.Sensitive)
		}
	}
	check("resource", findResource(t, p, "token").Schema.Attributes)
	found := false
	for _, ds := range p.DataSources {
		if ds.Name == "token" {
			found = true
			check("data source", ds.Schema.Attributes)
		}
	}
	if !found {
		t.Fatal("token data source missing")
	}
}
