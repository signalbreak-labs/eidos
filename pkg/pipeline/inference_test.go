package pipeline

import (
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// build builds the IR of an OpenAPI 3.0 document with the given paths and
// components (YAML at the top level) and generator.yaml content.
func build(t *testing.T, document, cfg string) (*ir.ProviderIR, diagnostics.Diagnostics) {
	t.Helper()
	var parsed *config.Config
	if cfg != "" {
		var err error
		parsed, err = config.LoadBytes([]byte("provider: {name: acme, version: 0.1.0}\n" + cfg))
		if err != nil {
			t.Fatalf("config: %v", err)
		}
	}
	provider, _, diags, err := BuildProviderIR([]byte("openapi: 3.0.3\ninfo: {title: acme, version: '1'}\n"+document), parsed)
	if err != nil {
		t.Fatalf("BuildProviderIR: %v", err)
	}
	return provider, diags
}

// inventory lists every construct as "<kind> <name>", sorted.
func inventory(p *ir.ProviderIR) string {
	out := make([]string, 0, len(p.Resources)+len(p.DataSources))
	for _, r := range p.Resources {
		out = append(out, "resource "+r.Name)
	}
	for _, d := range p.DataSources {
		out = append(out, "data "+d.Name)
	}
	for _, a := range p.Actions {
		out = append(out, "action "+a.Name)
	}
	for _, e := range p.EphemeralResources {
		out = append(out, "ephemeral "+e.Name)
	}
	for _, l := range p.ListResources {
		out = append(out, "list "+l.Name)
	}
	for _, f := range p.Functions {
		out = append(out, "function "+f.Name)
	}
	slices.Sort(out)
	return strings.Join(out, ", ")
}

// wantDiagnostic fails the test unless exactly count diagnostics have this
// severity and contain all the texts.
func wantDiagnostic(t *testing.T, diags diagnostics.Diagnostics, count int, severity diagnostics.Severity, texts ...string) {
	t.Helper()
	found := 0
	for _, d := range diags {
		matches := d.Severity == severity
		for _, text := range texts {
			matches = matches && strings.Contains(d.Summary+"\n"+d.Detail, text)
		}
		if matches {
			found++
		}
	}
	if found != count {
		t.Errorf("%d diagnostics of severity %v contain %q, want %d:\n%v", found, severity, texts, count, diags)
	}
}

func paramNames(params []ir.ParamIR) []string {
	names := make([]string, 0, len(params))
	for _, p := range params {
		names = append(names, p.Name)
	}
	return names
}

func TestMappings_ReferencedAndInheritedParameters(t *testing.T) {
	provider, _ := build(t, `
paths:
  /widgets:
    parameters: [{$ref: '#/components/parameters/Tenant'}]
    post:
      operationId: createWidget
      parameters: [{$ref: '#/components/parameters/DryRun'}]
      requestBody: {$ref: '#/components/requestBodies/Widget'}
      responses: {"201": {$ref: '#/components/responses/Widget'}}
  /widgets/{name}:
    parameters: [{name: name, in: path, required: true, schema: {type: string}}, {$ref: '#/components/parameters/Tenant'}]
    get: {operationId: getWidget, responses: {"200": {$ref: '#/components/responses/Widget'}, "404": {$ref: '#/components/responses/Gone'}}}
    delete: {operationId: deleteWidget, responses: {"204": {description: gone}}}
  /regions:
    parameters: [{$ref: '#/components/parameters/Tenant'}]
    get:
      operationId: listRegions
      parameters: [{$ref: '#/components/parameters/DryRun'}, {name: kind, in: query, schema: {type: string}}]
      responses: {"200": {description: ok, content: {application/json: {schema: {type: object, properties: {total: {type: integer}}}}}}}
  /widgets/{name}/import:
    parameters: [{name: name, in: path, required: true, schema: {type: string}}]
    post:
      operationId: importWidget
      requestBody: {$ref: '#/components/requestBodies/Widget'}
      responses: {"204": {description: done}}
components:
  parameters:
    Tenant: {name: X-Tenant, in: header, required: true, schema: {type: string}}
    DryRun: {name: dry_run, in: query, schema: {type: boolean}}
  requestBodies:
    Widget: {content: {application/json: {schema: {$ref: '#/components/schemas/Widget'}}}}
  responses:
    Widget: {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Widget'}}}}
    Gone: {description: no such widget}
  schemas:
    Widget: {type: object, required: [name], properties: {name: {type: string}, size: {type: integer}}}
`, "")
	if len(provider.Resources) != 1 || len(provider.DataSources) != 1 || len(provider.Actions) != 1 {
		t.Fatalf("constructs: %s", inventory(provider))
	}
	crud := provider.Resources[0].CRUDMapping
	for step, m := range map[string]ir.OperationMappingIR{"create": crud.Create, "read": crud.Read, "delete": crud.Delete} {
		if got := paramNames(m.HeaderParams); !slices.Equal(got, []string{"X-Tenant"}) {
			t.Errorf("%s sends the headers %v, want X-Tenant", step, got)
		}
	}
	if got := paramNames(crud.Create.QueryParams); !slices.Equal(got, []string{"dry_run"}) {
		t.Errorf("create sends the query parameters %v, want dry_run", got)
	}
	if got := crud.Read.ErrorMappings[404].Description; got != "no such widget" {
		t.Errorf("read describes a 404 as %q", got)
	}
	read := provider.DataSources[0].ReadMapping
	if q, h := paramNames(read.QueryParams), paramNames(read.HeaderParams); !slices.Equal(q, []string{"dry_run", "kind"}) || !slices.Equal(h, []string{"X-Tenant"}) {
		t.Errorf("the data source sends the query parameters %v and the headers %v", q, h)
	}
	if provider.Actions[0].InvokeMapping.BodySchema == nil {
		t.Error("the action does not send its referenced request body")
	}
}

func TestMappings_CarryTheRequestMediaType(t *testing.T) {
	provider, diags := build(t, `
paths:
  /servers/{id}/import:
    post:
      operationId: importServer
      parameters: [{name: id, in: path, required: true, schema: {type: string}}]
      requestBody: {content: {application/xml: {schema: {type: object, properties: {payload: {type: string}}}}}}
      responses: {"200": {description: ok}}
  /servers/{id}/rename:
    post:
      operationId: renameServer
      parameters: [{name: id, in: path, required: true, schema: {type: string}}]
      requestBody:
        content:
          application/json: {schema: {type: object, properties: {name: {type: string}}}}
          application/x-www-form-urlencoded: {schema: {type: object, properties: {name: {type: string}}}}
      responses: {"200": {description: ok}}
`, "")
	if len(provider.Actions) != 2 {
		t.Fatalf("constructs: %s", inventory(provider))
	}
	if got := provider.Actions[0].InvokeMapping.MediaType; got != "application/xml" {
		t.Errorf("the XML action has the media type %q", got)
	}
	wantDiagnostic(t, diags, 1, diagnostics.Warning, "is not wired to a remote API endpoint", "POST /servers/{id}/import", "application/xml")
	rename := provider.Actions[1].InvokeMapping
	if rename.MediaType != "application/json" || len(rename.FormDataParams) != 0 {
		t.Errorf("a body with a JSON variant is sent as %q with the form fields %v", rename.MediaType, rename.FormDataParams)
	}
}

// object is a response with a JSON object of schemas.Object, and body a request
// body of it.
const (
	object = `responses: {"200": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Object'}}}}}`
	body   = `requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/Object'}}}}`
	idPath = `parameters: [{name: id, in: path, required: true, schema: {type: string}}]`

	objectSchema = `
components:
  schemas:
    Object: {type: object, required: [name], properties: {id: {type: string, readOnly: true}, name: {type: string}}}
`
)

// crudPaths returns the paths of a collection with create, read and delete.
func crudPaths(collection, createID string) string {
	return `
  ` + collection + `:
    post: {operationId: ` + createID + `, ` + body + `, ` + object + `}
  ` + collection + `/{id}:
    ` + idPath + `
    get: {operationId: get_` + createID + `, ` + object + `}
    delete: {operationId: delete_` + createID + `, responses: {"204": {description: gone}}}
`
}

func TestClassification_StructureBeatsWords(t *testing.T) {
	for path, createID := range map[string]string{
		"/releases": "createRelease", "/tokens": "createToken", "/search": "search", "/jobs": "scheduleJob",
		"/messages": "sendMessage", "/query/lookup": "runQuery",
	} {
		provider, _ := build(t, "paths:"+crudPaths(path, createID)+objectSchema, "")
		if len(provider.Resources) != 1 || len(provider.Actions)+len(provider.DataSources)+len(provider.EphemeralResources)+len(provider.Functions) != 0 {
			t.Errorf("%s (%s): %s, want one resource", path, createID, inventory(provider))
		}
	}

	// A PUT that creates is not judged as if it were a POST.
	for _, id := range []string{"putTicket", "submitTicket"} {
		provider, _ := build(t, `
paths:
  /tickets/{id}:
    `+idPath+`
    get: {operationId: getTicket, `+object+`}
    put: {operationId: `+id+`, `+body+`, `+object+`}
    delete: {operationId: deleteTicket, responses: {"204": {description: gone}}}
`+objectSchema, "")
		if got := inventory(provider); got != "resource ticket" {
			t.Errorf("%s: %s, want a resource", id, got)
		}
	}
}

func TestClassification_WordsOfPaths(t *testing.T) {
	secret := `responses: {"200": {description: ok, content: {application/json: {schema: {type: object, properties: {access_token: {type: string}, expires_in: {type: integer}}}}}}}`
	counted := `responses: {"200": {description: ok, content: {application/json: {schema: {type: object, properties: {input_tokens: {type: integer}}}}}}}`
	provider, diags := build(t, `
paths:
  /oauth/access-tokens: {post: {operationId: issueToken, `+secret+`}}
  /credentials/temporary: {post: {operationId: temporaryCredentials, `+secret+`}}
  /responses/input_tokens: {post: {operationId: countTokens, `+counted+`}}
  /webhooks/{webhook_token}: {post: {operationId: executeWebhook, parameters: [{name: webhook_token, in: path, required: true, schema: {type: string}}], `+secret+`}}
  /releases: {post: {operationId: createRelease, `+secret+`}}
  /sessions: {post: {operationId: openSession, `+object+`}}
  /sessions/close: {delete: {operationId: closeSession, responses: {"204": {description: ok}}}}
  /sessions/revoke: {delete: {operationId: revokeAllSessions, responses: {"204": {description: ok}}}}
  /tickets: {post: {operationId: openTicket, `+secret+`}}
  /tickets/{id}: {`+idPath+`, get: {operationId: getTicket, `+object+`}}
  /images/search: {get: {operationId: searchImages, `+object+`}}
  /usage/file_search_calls: {get: {operationId: usageOfFileSearch, `+object+`}}
  /compute/settings: {get: {operationId: computeSettings, `+object+`}}
`+objectSchema, "")
	want := "action count_tokens, action create_release, action execute_webhook, action open_ticket, action revoke_all_sessions, " +
		"data compute_settings, data get_ticket, data usage_of_file_search, " +
		"ephemeral issue_token, ephemeral open_session, ephemeral temporary_credentials, function search_images"
	if got := inventory(provider); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	wantDiagnostic(t, diags, 3, diagnostics.Info, "is generated as an ephemeral resource", "action_overrides")
	wantDiagnostic(t, diags, 1, diagnostics.Info, "GET /images/search is generated as a function", "datasource_overrides", `"searchImages"`)
}

func TestClassification_OverridesWin(t *testing.T) {
	document := `
paths:
  /images/search: {get: {operationId: searchImages, ` + object + `}}
  /status: {get: {operationId: getStatus, ` + object + `}}
  /sessions: {post: {operationId: openSession, ` + object + `}}
  /sessions/close: {delete: {operationId: closeSession, responses: {"204": {description: ok}}}}
  /login: {post: {operationId: login, ` + object + `}}
` + crudPaths("/pets", "createPet") + objectSchema
	provider, diags := build(t, document, `
datasource_overrides: [{operation: search_images, datasource_name: images}]
action_overrides: [{operation: POST /sessions}, {operation: delete_createPet, name: remove_pet}]
ephemeral_resource_overrides: [{operation: login}]
function_overrides: [{operation: getStatus, name: status}]
`)
	want := "action close_session, action open_session, action remove_pet, data images, ephemeral login, function status, resource pet"
	if got := inventory(provider); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	for _, a := range provider.Actions {
		if a.InvokeMapping.PathTemplate == "" {
			t.Errorf("action %s has no request", a.Name)
		}
	}
	wantDiagnostic(t, diags, 1, diagnostics.Info, "DELETE /pets/{id} is used by two constructs", `"pet"`)
	wantDiagnostic(t, diags, 0, diagnostics.Info, "is generated as")

	// Two overrides that assign the same operation contradict each other.
	provider, diags = build(t, document, `
resource_overrides: [{operation: createPet, delete_operation: delete_createPet}]
action_overrides: [{operation: delete_create_pet}]
`)
	if len(provider.Resources) != 1 || strings.Contains(inventory(provider), "delete") {
		t.Errorf("got %s", inventory(provider))
	}
	wantDiagnostic(t, diags, 1, diagnostics.Warning, "action_overrides[0] (delete_create_pet) matches no action", `the resource "pet"`)
}

func TestOverrides_ThatMatchNothing(t *testing.T) {
	provider, diags := build(t, `
paths:
  /pets/{id}/feed: {post: {operationId: feedPet, `+idPath+`, responses: {"204": {description: ok}}}}
  /status: {get: {operationId: getStatus, `+object+`}}
`+crudPaths("/pets", "createPet")+objectSchema, `
resource_overrides: [{schema: pte}, {operation: createPets}, {operation: feedPet}, {operation: get_createPet}]
datasource_overrides: [{operation: getStatsu, datasource_name: x}, {name: get_staus, datasource_name: x}]
action_overrides: [{operation: "POST /pets/{id}/feeed"}, {operation: fedPet}]
ephemeral_resource_overrides: [{operation: nothingLikeIt}]
list_resource_overrides: [{resource: pett}, {operation: feedPet}, {resource: pet}]
function_overrides: [{operation: getStatuss}]
`)
	if got := inventory(provider); got != "action feed_pet, data get_status, resource pet" {
		t.Errorf("the overrides created constructs: %s", got)
	}
	for _, texts := range [][]string{
		{"entry schema=pte", `Did you mean "pet"?`},
		{"entry operation=createPets", `Did you mean "createPet"?`},
		{"entry operation=feedPet", "read_operation"},
		{"entry operation=get_createPet", "schema: pet"},
		{"datasource_overrides[0] (getStatsu) matches no data source", `Did you mean "getStatus"?`},
		{"datasource_overrides[1] (get_staus) matches no data source", "Did you mean"},
		{"action_overrides[0]", `Did you mean "POST /pets/{id}/feed"?`},
		{"action_overrides[1]", `Did you mean "feedPet"?`},
		{"ephemeral_resource_overrides[0] (nothingLikeIt) matches no ephemeral resource"},
		{`list_resource_overrides[0]: no resource is named "pett"`, `Did you mean "pet"?`},
		{"list_resource_overrides[1] (feedPet) matches no list resource", "is not a GET"},
		{"list_resource_overrides[2] (pet) matches no list resource"},
		{"function_overrides[0] (getStatuss) matches no function", `Did you mean "getStatus"?`},
	} {
		wantDiagnostic(t, diags, 1, diagnostics.Warning, texts...)
	}
}

func TestOverrides_ExplicitOperations(t *testing.T) {
	document := `
paths:
  /pets:
    post: {operationId: createPet, ` + body + `, ` + object + `}
  /pets/{id}:
    ` + idPath + `
    get: {operationId: getPet, ` + object + `}
    put: {operationId: putPet, ` + body + `, ` + object + `}
    patch: {operationId: patchPet, ` + body + `, ` + object + `}
    delete: {operationId: deletePet, responses: {"204": {description: gone}}}
  /dashboards/db: {post: {operationId: createDashboard, ` + body + `, ` + object + `}}
  /dashboards/uid/{id}:
    ` + idPath + `
    get: {operationId: getDashboard, ` + object + `}
    delete: {operationId: deleteDashboard, responses: {"204": {description: gone}}}
` + objectSchema

	for _, match := range []string{"operation: createPet", "schema: pet"} {
		provider, diags := build(t, document, "resource_overrides: [{"+match+", update_operation: 'PATCH /pets/{id}', resource_name: animal}]\n")
		if got := inventory(provider); !strings.Contains(got, "resource animal") || !strings.Contains(got, "action put_pet") || strings.Contains(got, "patch_pet") {
			t.Errorf("%s: %s", match, got)
		}
		if update := provider.Resources[0].CRUDMapping.Update; update == nil || update.Method != http.MethodPatch {
			t.Errorf("%s: update = %+v, want the PATCH", match, update)
		}
		wantDiagnostic(t, diags, 0, diagnostics.Warning, "shadowed")
	}

	// The PATCH next to a PUT is free for an action.
	provider, diags := build(t, document, "action_overrides: [{operation: patchPet}]\n")
	if got := inventory(provider); !strings.Contains(got, "action patch_pet") {
		t.Errorf("got %s", got)
	}
	wantDiagnostic(t, diags, 0, diagnostics.Warning, "shadowed")

	// Misspelled operations of an inferred and of a created resource.
	provider, diags = build(t, document, `
resource_overrides:
  - {operation: createPet, update_operation: pathcPet}
  - {operation: createDashboard, read_operation: getDashbaord, delete_operation: deleteDashboard}
`)
	if got := inventory(provider); got != "action create_dashboard, action delete_dashboard, data get_dashboard, resource pet" {
		t.Errorf("got %s", got)
	}
	if update := provider.Resources[0].CRUDMapping.Update; update == nil || update.Method != http.MethodPut {
		t.Errorf("update = %+v, want the inferred PUT", update)
	}
	wantDiagnostic(t, diags, 1, diagnostics.Warning, `resource_overrides[0]: update_operation "pathcPet"`, `Did you mean "patchPet"?`)
	wantDiagnostic(t, diags, 1, diagnostics.Warning, `resource_overrides[1]: read_operation "getDashbaord"`, `Did you mean "getDashboard"?`, "not generated")
	wantDiagnostic(t, diags, 0, diagnostics.Warning, "did not match any generated resource")

	provider, diags = build(t, document, `
resource_overrides: [{operation: createDashboard, read_operation: getdashboard, delete_operation: delete_dashboard, resource_name: dashboard}]
`)
	if got := inventory(provider); got != "resource dashboard, resource pet" {
		t.Errorf("got %s", got)
	}
	if diags.HasErrors() {
		t.Error(diags)
	}
}

func TestOverrides_SharedOperationID(t *testing.T) {
	document := `
paths:
  /alpha/{id}: {get: {operationId: thing, ` + idPath + `, ` + object + `}}
  /beta/run: {post: {operationId: thing, ` + body + `, ` + object + `}}
  /widgets/{id}:
    ` + idPath + `
    get: {operationId: readWidget, ` + object + `}
    delete: {operationId: deleteWidget, responses: {"204": {description: gone}}}
` + objectSchema
	override := func(ref string) string {
		return "resource_overrides: [{operation: " + ref + ", generate_resource: true, resource_name: widget, read_operation: readWidget, delete_operation: deleteWidget}]\n"
	}
	for range 10 {
		provider, diags := build(t, document, override("thing"))
		if len(provider.Resources) != 0 {
			t.Fatalf("the operationId of two operations selected one: %s", inventory(provider))
		}
		wantDiagnostic(t, diags, 1, diagnostics.Warning, `create_operation "thing" cannot be used`, `"GET /alpha/{id}" or "POST /beta/run"`)
	}
	provider, _ := build(t, document, override("POST /beta/run"))
	if len(provider.Resources) != 1 || provider.Resources[0].Name != "widget" || provider.Resources[0].CRUDMapping.Create.PathTemplate != "/beta/run" {
		t.Errorf("got %s", inventory(provider))
	}
}

func TestOverrides_GenerateDataSource(t *testing.T) {
	document := "paths:" + crudPaths("/pets", "createPet") + "  /status: {get: {operationId: getStatus, " + object + "}}\n" + objectSchema
	provider, diags := build(t, document, "resource_overrides: [{schema: pet, resource_name: animal, generate_datasource: true}]\n")
	if got := inventory(provider); got != "data animal, data get_status, resource animal" {
		t.Errorf("got %s", got)
	}
	wantDiagnostic(t, diags, 0, diagnostics.Warning, "generate_datasource")

	provider, diags = build(t, document, "resource_overrides: [{schema: pet, generate_datasource: true, datasource_name: get_status}]\n")
	if got := inventory(provider); got != "data get_status, resource pet" {
		t.Errorf("got %s", got)
	}
	wantDiagnostic(t, diags, 1, diagnostics.Warning, `there already is a data source "get_status"`, "GET /pets/{id}", "datasource_name")
}

func TestOverrides_ListResource(t *testing.T) {
	list := `responses: {"200": {description: ok, content: {application/json: {schema: {type: array, items: {$ref: '#/components/schemas/Object'}}}}}}`
	document := "paths:" + crudPaths("/pets", "createPet") + crudPaths("/toys", "createToy") +
		"  /pets/all: {get: {operationId: allPets, " + list + "}}\n" + objectSchema
	document = strings.Replace(document, "  /toys:\n", "  /toys:\n    get: {operationId: listToys, "+list+"}\n", 1)

	provider, diags := build(t, document, `
list_resource_overrides:
  - {resource: toy, config_schema: [{name: color, type: string, optional: true}]}
  - {resource: pet, operation: allPets}
`)
	lists := map[string]ir.ListResourceIR{}
	for _, l := range provider.ListResources {
		lists[l.Name] = l
	}
	if len(lists) != 2 || len(provider.ListResources) != 2 {
		t.Fatalf("got %s", inventory(provider))
	}
	toy, pet := lists["toy"], lists["pet"]
	if !toy.Registerable || toy.ListMapping.PathTemplate != "/toys" || len(toy.ConfigSchema.Attributes) != 1 || toy.ConfigSchema.Attributes[0].Name != "color" {
		t.Errorf("toy = %+v", toy)
	}
	if !pet.Registerable || pet.ListMapping.PathTemplate != "/pets/all" {
		t.Errorf("pet = %+v", pet)
	}
	wantDiagnostic(t, diags, 0, diagnostics.Warning, "list")
}

func TestExtensions_WithoutEffect(t *testing.T) {
	provider, diags := build(t, `
paths:
  /a: {get: {operationId: a, x-terraform-action: 1, `+object+`}}
  /b: {get: {operationId: b, x-Terraform_actions: true, `+object+`}}
  /c: {get: {operationId: c, x-terraform-action: true, x-terraform-list: "true", `+object+`}}
  /d: {x-tf-action: true, get: {operationId: d, x-unrelated: 1, x-terraform-action: "FALSE", `+object+`}}
`+objectSchema, "")
	if got := inventory(provider); got != "action c, data a, data b, data d" {
		t.Errorf("got %s", got)
	}
	wantDiagnostic(t, diags, 4, diagnostics.Warning, "x-")
	wantDiagnostic(t, diags, 1, diagnostics.Warning, "x-terraform-action on GET /a has no effect", "true or false")
	wantDiagnostic(t, diags, 1, diagnostics.Warning, "x-Terraform_actions on GET /b", `Did you mean "x-terraform-action"?`)
	wantDiagnostic(t, diags, 1, diagnostics.Warning, "several x-terraform-* extensions on GET /c", "action")
	wantDiagnostic(t, diags, 1, diagnostics.Warning, "x-tf-action on the path /d", "x-terraform-action")

	// A marked operation is not part of a resource.
	marked := strings.Replace("paths:"+crudPaths("/pets", "createPet")+objectSchema, "operationId: get_createPet", "operationId: getPet, x-terraform-function: true", 1)
	provider, diags = build(t, marked, "")
	if got := inventory(provider); got != "action create_pet, action delete_create_pet, function get_pet" {
		t.Errorf("got %s", got)
	}
	wantDiagnostic(t, diags, 1, diagnostics.Warning, "GET /pets/{id} is marked", "no resource pet")
}

func TestExtensions_ForceNewWithoutEffect(t *testing.T) {
	document := "paths:" + crudPaths("/pets", "createPet") + `
components:
  schemas:
    Object:
      type: object
      x-terraform-force-new: true
      properties:
        id: {type: string, readOnly: true}
        good: {type: string, x-terraform-force-new: "true"}
        number: {type: string, x-terraform-force-new: 1}
        spelled: {type: array, items: {type: object, properties: {inner: {type: string, X-Terraform_ForceNew: true}}}}
        short: {type: string, x-force-new: true}
`
	document = strings.Replace(document, "{name: id, in: path,", "{name: id, x-terraform-force-new: true, in: path,", 1)
	_, diags := build(t, document, "")
	for _, texts := range [][]string{
		{"on the schema of the request body of POST /pets", "properties"},
		{`on the parameter "id" of GET /pets/{id}`},
		{`on the property "number"`, "true or false"},
		{`X-Terraform_ForceNew on the property "spelled.inner"`, "Did you mean"},
		{`x-force-new on the property "short"`, "Did you mean"},
	} {
		wantDiagnostic(t, diags, 1, diagnostics.Warning, append(texts, "has no effect")...)
	}
	wantDiagnostic(t, diags, 0, diagnostics.Warning, `"good"`)
}

func TestUnusedMethodsAreReported(t *testing.T) {
	_, diags := build(t, `
paths:
  /ping:
    head: {operationId: headPing, responses: {"200": {description: ok}}}
    options: {operationId: optionsPing, responses: {"200": {description: ok}}}
  /pong: {trace: {operationId: tracePong, responses: {"200": {description: ok}}}}
`, "")
	wantDiagnostic(t, diags, 1, diagnostics.Warning, "3 HEAD, OPTIONS or TRACE", "HEAD /ping, OPTIONS /ping, TRACE /pong")
}

func TestClassification_SingleObjects(t *testing.T) {
	provider, diags := build(t, `
paths:
  /buckets/{id}/policy:
    `+idPath+`
    get: {operationId: getPolicy, `+object+`}
    put: {operationId: putPolicy, `+body+`, `+object+`}
    delete: {operationId: deletePolicy, responses: {"204": {description: gone}}}
  /settings:
    get: {operationId: getSettings, `+object+`}
    put: {operationId: putSettings, `+body+`, `+object+`}
`+objectSchema, "")
	if got := inventory(provider); got != "action put_settings, data get_settings, resource policy" {
		t.Errorf("got %s", got)
	}
	wantDiagnostic(t, diags, 1, diagnostics.Info, "using PUT /buckets/{id}/policy as Create")
	wantDiagnostic(t, diags, 1, diagnostics.Info, "no DELETE", "delete_operation", "/settings")
}

func TestImport_AttributeThatTheReadUses(t *testing.T) {
	for _, param := range []string{"userName", "user_name", "UserName"} {
		provider, diags := build(t, `
paths:
  /users: {post: {operationId: createUser, requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/User'}}}}, responses: {"201": {description: ok}}}}
  /users/{`+param+`}:
    parameters: [{name: `+param+`, in: path, required: true, schema: {type: string}}]
    get: {operationId: getUser, responses: {"200": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/User'}}}}}}
    delete: {operationId: deleteUser, responses: {"204": {description: gone}}}
components:
  schemas:
    User: {type: object, required: [userName], properties: {id: {type: string, readOnly: true}, userName: {type: string}}}
`, "")
		r := provider.Resources[0]
		if !r.Importable || r.ImportIDFormat != "{user_name}" {
			t.Errorf("{%s}: importable = %v by %q, want {user_name}", param, r.Importable, r.ImportIDFormat)
		}
		if param == "UserName" && r.CRUDMapping.Read.PathBindings[param] != "user_name" {
			t.Errorf("{%s} is bound to %v", param, r.CRUDMapping.Read.PathBindings)
		}
		wantDiagnostic(t, diags, 0, diagnostics.Warning, "import")
	}
}

func TestOverrides_IdentifierAndImport(t *testing.T) {
	document := "paths:" + crudPaths("/pets", "createPet") + strings.Replace(objectSchema,
		"name: {type: string}", "name: {type: string}, accessToken: {type: string}, tags: {type: array, items: {type: string}}", 1)
	for _, tt := range []struct{ override, id, format, warning string }{
		{"id_attribute: accessToken", "access_token", "{access_token}", ""},
		{"id_attribute: nam", "", "{id}", `Did you mean "name"?`},
		{"id_attribute: tags", "", "{id}", "not a string"},
		{"import_format: '{Access_Token}:{id}'", "", "{access_token}:{id}", ""},
		{"import_format: '{nam}:{id}'", "", "{id}", `Did you mean "name"?`},
		{"import_format: '{tags}'", "", "{id}", "not a string"},
		{"id_attribute: id, import_format: '{name}'", "id", "{id}", "replaced by id_attribute"},
	} {
		provider, diags := build(t, document, "resource_overrides: [{schema: pet, "+tt.override+"}]\n")
		r := provider.Resources[0]
		if r.IDAttribute != tt.id || r.ImportIDFormat != tt.format || !r.Importable {
			t.Errorf("%s: id %q, format %q, importable %v", tt.override, r.IDAttribute, r.ImportIDFormat, r.Importable)
		}
		if tt.warning == "" {
			wantDiagnostic(t, diags, 0, diagnostics.Warning, "pet")
		} else {
			wantDiagnostic(t, diags, 1, diagnostics.Warning, `resource "pet" is`, tt.warning)
		}
	}

	// The identifier fills the last parameter of a nested path too.
	nested := strings.NewReplacer("/pets/{id}", "/owners/{owner}/pets/{petId}", "/pets:", "/owners/{owner}/pets:",
		idPath, "parameters: [{name: owner, in: path, required: true, schema: {type: string}}, {name: petId, in: path, required: true, schema: {type: string}}]").Replace(document)
	provider, _ := build(t, nested, "resource_overrides: [{schema: pet, id_attribute: accessToken}]\n")
	r := provider.Resources[0]
	if got := r.CRUDMapping.Read.PathBindings["petId"]; got != "access_token" || r.ImportIDFormat != "{owner}:{access_token}" {
		t.Errorf("{petId} is filled from %q, import by %q", got, r.ImportIDFormat)
	}
}

func TestNames_WithoutOperationIDs(t *testing.T) {
	provider, diags := build(t, `
paths:
  /pets: {get: {`+object+`}}
  /pets/{id}: {`+idPath+`, get: {`+object+`}, post: {responses: {"204": {description: ok}}}}
  /pets/{id}/toys: {`+idPath+`, get: {`+object+`}}
  /pets/toys: {get: {`+object+`}}
  /stores: {get: {operationId: getStoresByKey, `+object+`}}
  /stores/{key}: {parameters: [{name: key, in: path, required: true, schema: {type: string}}], get: {`+object+`}}
`+objectSchema, "")
	want := "action post_pets_by_id, data get_pets, data get_pets_by_id, data get_pets_id_toys, data get_pets_toys, data get_stores_by_key, data get_stores_key, list get_pets, list get_stores_by_key"
	if got := inventory(provider); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if diags.HasErrors() {
		t.Error(diags)
	}
}

func TestOverrides_Names(t *testing.T) {
	document := "paths:" + crudPaths("/pets", "createPet") + crudPaths("/toys", "createToy") + objectSchema
	provider, diags := build(t, document, `
naming: {resource_prefix: x_, datasource_prefix: d_}
resource_overrides:
  - {schema: pet, resource_name: "My-Pet Store", generate_datasource: true, sensitive_attributes: [name]}
  - {schema: toy, sensitive_attributes: [name]}
`)
	if got := inventory(provider); got != "data d_my_pet_store, resource my_pet_store, resource x_toy" {
		t.Errorf("got %s", got)
	}
	for _, r := range provider.Resources {
		if r.TypeName != "acme_"+r.Name {
			t.Errorf("%s has the type name %s", r.Name, r.TypeName)
		}
		for _, a := range r.Schema.Attributes {
			if a.Sensitive != (a.Name == "name") {
				t.Errorf("%s.%s: sensitive = %v", r.Name, a.Name, a.Sensitive)
			}
		}
	}
	if got := provider.DataSources[0].TypeName; got != "acme_d_my_pet_store" {
		t.Errorf("data source type name = %s", got)
	}
	wantDiagnostic(t, diags, 1, diagnostics.Info, `resource_name "My-Pet Store" is written as "my_pet_store"`)

	// Names that are the same once they are written out collide.
	_, diags = build(t, document, "resource_overrides: [{schema: pet, resource_name: Toy}]\n")
	wantDiagnostic(t, diags, 1, diagnostics.Error, `duplicate resource name "toy"`)
}

func TestOverrides_AttributesThatMatchNothing(t *testing.T) {
	document := "paths:" + crudPaths("/pets", "createPet") + `
components:
  schemas:
    Object:
      type: object
      required: [name]
      properties:
        id: {type: string, readOnly: true}
        name: {type: string}
        species: {type: string}
        owner: {type: object, properties: {email: {type: string}, id: {type: string}, pin: {type: string}}}
`
	provider, diags := build(t, document, `
resource_overrides:
  - schema: pet
    sensitive_attributes: [speceis, owner.mail, owner.pin]
    computed_attributes: [nam]
    exclude_attributes: [ownr, owner.emial, owner.email, id, name]
    write_only_attributes: [{name: pin, path: owner.pin}, {name: x, path: owner.x}, {name: notes}]
    path_params: {read: {b: x, a: y, c: z}, delete: {d: x}}
    path_param_transforms: {b: slash_to_underscore, a: slash_to_underscore}
`)
	r := provider.Resources[0]
	names := map[string]ir.AttributeIR{}
	for _, a := range r.Schema.Attributes {
		names[a.Name] = a
		for _, n := range a.Schema.Attributes {
			names[a.Name+"."+n.Name] = n
		}
	}
	for _, want := range []string{"id", "species", "owner.id", "owner.pin_wo", "notes_wo"} {
		if _, ok := names[want]; !ok {
			t.Errorf("%s is missing", want)
		}
	}
	for _, unwanted := range []string{"name", "owner.email", "owner.pin", "x_wo", "pin_wo"} {
		if _, ok := names[unwanted]; ok {
			t.Errorf("%s exists", unwanted)
		}
	}
	if owner := names["owner"]; owner.Computed || !owner.Optional || !names["owner.pin_wo"].WriteOnly {
		t.Errorf("owner = %+v", owner)
	}
	wantDiagnostic(t, diags, 1, diagnostics.Info, `"owner" on resource "pet" is no longer computed`)
	if !slices.Equal(r.ExcludedAttributes, []string{"owner.email", "name"}) {
		t.Errorf("excluded = %v", r.ExcludedAttributes)
	}
	for _, texts := range [][]string{
		{`sensitive_attributes entry "speceis"`, `Did you mean "species"?`},
		{`sensitive_attributes entry "owner.mail"`, `no attribute "mail" under "owner"`},
		{`computed_attributes entry "nam"`, `Did you mean "name"?`},
		{`exclude_attributes entry "ownr"`, `Did you mean "owner"?`},
		{`exclude_attributes entry "owner.emial"`, "no attribute"},
		{`exclude_attributes entry "id"`, "URLs"},
		{`exclude_attributes removes "name"`, "requires"},
		{`The path "owner.x" of a write_only_attributes entry`},
	} {
		wantDiagnostic(t, diags, 1, diagnostics.Warning, texts...)
	}
	wantDiagnostic(t, diags, 1, diagnostics.Info, `adds the attribute "notes"`)

	var order []string
	for _, d := range diags {
		if strings.Contains(d.Summary, "path_param") {
			_, rest, _ := strings.Cut(d.Detail, "path_param")
			entry, _, _ := strings.Cut(rest, ":")
			order = append(order, entry)
		}
	}
	if !slices.IsSorted(order[:4]) || len(order) != 6 || !slices.IsSorted(order[4:]) {
		t.Errorf("diagnostics are not in a fixed order: %q", order)
	}
}

func TestOverrides_ResultAndReturnTypes(t *testing.T) {
	provider, _ := build(t, `
paths:
  /credentials: {post: {operationId: issue, responses: {"200": {description: ok, content: {application/json: {schema: {type: object, properties: {sessionName: {type: string}, expiresIn: {type: string}}}}}}}}}
  /lookup: {get: {operationId: lookup, `+object+`}}
`+objectSchema, `
ephemeral_resource_overrides:
  - operation: issue
    result_fields:
      - {name: session_name, type: string, sensitive: true}
      - {name: expires_in, type: integer}
      - {name: regions, type: list(string)}
function_overrides: [{operation: lookup, return_type: string}]
`)
	var got []string
	for _, a := range provider.EphemeralResources[0].ResultSchema.Attributes {
		kind := string(a.Schema.Type)
		if a.Schema.Collection != nil {
			kind = string(a.Schema.Collection.Kind)
		}
		if a.Sensitive {
			kind += " sensitive"
		}
		got = append(got, a.Name+" "+kind)
	}
	if want := []string{"expires_in integer", "regions list", "session_name string sensitive"}; !slices.Equal(got, want) {
		t.Errorf("result = %q, want %q", got, want)
	}
	if got := provider.Functions[0].ReturnType; got.Type != ir.TypeString || len(got.Attributes) != 0 {
		t.Errorf("return type = %+v", got)
	}
}

const petUnion = `
paths:
  /pets:
    post:
      operationId: createPet
      requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/Pet'}}}}
      responses: {"201": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Pet'}}}}}
  /pets/{id}:
    parameters: [{name: id, in: path, required: true, schema: {type: string}}]
    get: {operationId: getPet, responses: {"200": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Pet'}}}}}}
    put:
      operationId: updatePet
      requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/Pet'}}}}
      responses: {"200": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Pet'}}}}}
    delete: {operationId: deletePet, responses: {"204": {description: gone}}}
components:
  schemas:
    Pet: {oneOf: [{$ref: '#/components/schemas/Cat'}, {$ref: '#/components/schemas/Dog'}], discriminator: {propertyName: petType, mapping: {cat: '#/components/schemas/Cat'}}}
    Cat: {type: object, required: [petType, name], properties: {petType: {type: string}, id: {type: string, readOnly: true}, name: {type: string}, meows: {type: boolean}}}
    Dog: {type: object, required: [petType, name], properties: {petType: {type: string}, id: {type: string, readOnly: true}, name: {type: string}, barks: {type: boolean}}}
`

// describeAttributes renders the attributes of a resource as "name" (required),
// "name?" (optional) or "name=" (computed only), and marks sensitive ones with
// "*".
func describeAttributes(r ir.ResourceIR) string {
	out := make([]string, 0, len(r.Schema.Attributes))
	for _, a := range r.Schema.Attributes {
		name := a.Name
		switch {
		case a.Optional:
			name += "?"
		case a.Computed:
			name += "="
		}
		if a.Sensitive {
			name += "*"
		}
		out = append(out, name)
	}
	return strings.Join(out, " ")
}

func TestPolymorphism_SplitsIntoUsableResources(t *testing.T) {
	provider, diags := build(t, petUnion, "")
	if got := inventory(provider); got != "resource cat, resource dog" {
		t.Fatalf("got %s", got)
	}
	cat, dog := provider.Resources[0], provider.Resources[1]
	if got := describeAttributes(cat); got != "id= meows? name" {
		t.Errorf("cat has the attributes %s", got)
	}
	for _, tt := range []struct {
		r     ir.ResourceIR
		value string
	}{{cat, "cat"}, {dog, "Dog"}} {
		m := tt.r.CRUDMapping
		if m.Create.BodyConstants["petType"] != tt.value || m.Update.BodyConstants["petType"] != tt.value || len(m.Read.BodyConstants) != 0 {
			t.Errorf("%s sends %v and %v, want petType: %s", tt.r.Name, m.Create.BodyConstants, m.Update.BodyConstants, tt.value)
		}
		if tt.r.TypeName != "acme_"+tt.r.Name || tt.r.VariantOf != "pet" || !tt.r.Importable {
			t.Errorf("resource = %+v", tt.r)
		}
	}
	wantDiagnostic(t, diags, 1, diagnostics.Info, `resource "pet" is split into cat, dog`, "dynamic_union")
	wantDiagnostic(t, diags, 0, diagnostics.Warning, "no writable attributes")
}

func TestPolymorphism_Configuration(t *testing.T) {
	provider, _ := build(t, petUnion, "polymorphism: {oneOf: [{schema: pet, strategy: dynamic_union}]}\n")
	if got := inventory(provider); got != "resource pet" {
		t.Errorf("strategy for the schema: got %s", got)
	}

	// A discriminator for a spec that has none, and names for the variants.
	plain := strings.Replace(petUnion, ", discriminator: {propertyName: petType, mapping: {cat: '#/components/schemas/Cat'}}", "", 1)
	provider, diags := build(t, plain, `
polymorphism:
  oneOf:
    - schema: Pet
      discriminator: {property_name: petType, mapping: {c: Cat}}
      variants:
        - {schema: Cat, resource_name: house_cat}
        - {schema: Dog, discriminator: {mapping: {d: Dog}}}
    - {schema: Pett}
`)
	if got := inventory(provider); got != "resource dog, resource house_cat" {
		t.Fatalf("got %s", got)
	}
	for _, r := range provider.Resources {
		want := map[string]string{"house_cat": "c", "dog": "d"}[r.Name]
		if got := r.CRUDMapping.Create.BodyConstants["petType"]; got != want {
			t.Errorf("%s sends petType: %q, want %q", r.Name, got, want)
		}
	}
	wantDiagnostic(t, diags, 1, diagnostics.Warning, "polymorphism.oneOf[1] (Pett) matches no schema", `Did you mean "Pet"?`)
}

func TestPolymorphism_DefaultSplit(t *testing.T) {
	// A variant does not take the name of another resource.
	named := strings.Replace(petUnion, "paths:\n", "paths:"+crudPaths("/cats", "createCat"), 1) +
		"    Object: {type: object, properties: {id: {type: string, readOnly: true}, name: {type: string}}}\n"
	provider, _ := build(t, named, "")
	if got := inventory(provider); got != "resource cat, resource dog, resource pet_cat" {
		t.Errorf("got %s", got)
	}

	// The variants cannot be configured on their own, so there is one resource
	// unless the configuration says otherwise.
	batch := strings.Replace(petUnion, "{application/json: {schema: {$ref: '#/components/schemas/Pet'}}}}\n      responses: {\"201\"",
		"{application/json: {schema: {type: object, properties: {pets: {type: array, items: {$ref: '#/components/schemas/Pet'}}}}}}}\n      responses: {\"201\"", 1)
	provider, _ = build(t, batch, "")
	if got := inventory(provider); got != "resource pet" {
		t.Errorf("got %s", got)
	}
}

func TestPolymorphism_OverridesOfVariants(t *testing.T) {
	provider, diags := build(t, petUnion, `
resource_overrides:
  - {schema: cat, sensitive_attributes: [name], id_attribute: name}
  - {schema: pet, description: Custom pet, force_new: [name], timeouts: {create: 5m}, resource_name: animal, update_operation: updatePet, generate_datasource: true}
`)
	if got := inventory(provider); got != "data pet, resource cat, resource dog" {
		t.Fatalf("got %s", got)
	}
	cat, dog := provider.Resources[0], provider.Resources[1]
	if cat.Description != "Custom pet" || dog.Description != "Custom pet" || cat.Timeouts == nil || dog.Timeouts == nil {
		t.Errorf("the override of the union is not applied: %+v, %+v", cat, dog)
	}
	if got := describeAttributes(cat) + " / " + describeAttributes(dog); got != "id= meows? name* / barks? id= name" {
		t.Errorf("attributes: %s", got)
	}
	if cat.IDAttribute != "name" || dog.IDAttribute != "" {
		t.Errorf("identifiers: %q, %q", cat.IDAttribute, dog.IDAttribute)
	}
	wantDiagnostic(t, diags, 0, diagnostics.Warning, "did not match")
	wantDiagnostic(t, diags, 2, diagnostics.Warning, `resource_name "animal" does not rename resource`, "polymorphism.oneOf")
}

func TestFilters_OperationsWithoutOperationID(t *testing.T) {
	document := `
paths:
  /admin/wipe: {post: {responses: {"204": {description: ok}}}}
  /secrets: {get: {` + object + `}}
  /status: {get: {operationId: getStatus, ` + object + `}}
` + objectSchema
	provider, diags := build(t, document, "include_operations: [getStatus, getStatuss]\n")
	if got := inventory(provider); got != "data get_status" {
		t.Errorf("include: got %s", got)
	}
	wantDiagnostic(t, diags, 1, diagnostics.Warning, "include_operations", `"getStatuss" matches no operation. Did you mean "getStatus"?`)

	provider, diags = build(t, document, "include_operations: ['GET /se*']\n")
	if got := inventory(provider); got != "data get_secrets" {
		t.Errorf("include by path: got %s", got)
	}
	wantDiagnostic(t, diags, 0, diagnostics.Warning, "include_operations")

	provider, _ = build(t, document, "skip_operations: ['POST /admin/*', getStatus]\n")
	if got := inventory(provider); got != "data get_secrets" {
		t.Errorf("skip: got %s", got)
	}
}

// TestDiagnostics_OrderIsFixed builds one spec several times whose diagnostics
// come from properties, form fields, allOf conflicts and colliding names.
func TestDiagnostics_OrderIsFixed(t *testing.T) {
	var schemas, fields strings.Builder
	for i := range 6 {
		fmt.Fprintf(&schemas, "t%d: {type: array, items: {anyOf: [{type: string}, {type: object}]}}, userName%d: {type: string}, user_name%d: {type: integer}, ", i, i, i)
		fmt.Fprintf(&fields, "f%d: {type: object, properties: {a: {type: string}}}, ", i)
	}
	members := func(kind string) string {
		var b strings.Builder
		for i := range 6 {
			fmt.Fprintf(&b, "p%d: {type: %s}, ", i, kind)
		}
		return b.String()
	}
	document := `
paths:
  /upload: {post: {operationId: upload, requestBody: {content: {
    multipart/form-data: {schema: {type: object, properties: {` + fields.String() + `}}},
    application/x-www-form-urlencoded: {schema: {type: object, properties: {` + fields.String() + `}}}}}, responses: {"204": {description: ok}}}}
  /send: {post: {operationId: send, ` + body + `, responses: {"204": {description: ok}}}}
` + crudPaths("/pets", "createPet") + `
components:
  schemas:
    A: {type: object, properties: {` + members("string") + `}}
    B: {type: object, properties: {` + members("integer") + `}}
    Object: {type: object, properties: {` + schemas.String() + `id: {type: string, readOnly: true}, merged: {allOf: [{$ref: '#/components/schemas/A'}, {$ref: '#/components/schemas/B'}]}}}
`
	first, firstDiags := build(t, document, "")
	if len(firstDiags) < 12 {
		t.Fatalf("only %d diagnostics: %v", len(firstDiags), firstDiags)
	}
	for range 10 {
		provider, diags := build(t, document, "")
		if !reflect.DeepEqual(diags, firstDiags) {
			t.Fatalf("got  %v\nwant %v", diags, firstDiags)
		}
		if !reflect.DeepEqual(provider, first) {
			t.Fatal("the provider differs between two runs")
		}
	}
}

func TestUnsupportedSecuritySchemes(t *testing.T) {
	document := func(global, status string) string {
		return `
security: [` + global + `]
paths:
  /status: {get: {operationId: getStatus, security: [` + status + `], ` + object + `}}
  /login: {post: {operationId: login, security: [{dsn: []}], responses: {"204": {description: ok}}}}
  /pets: {get: {operationId: getPets, ` + object + `}}
components:
  securitySchemes:
    key: {type: apiKey, in: header, name: X-Key}
    dsn: {type: http, scheme: DSN}
    digest: {type: http, scheme: digest}
` + strings.TrimPrefix(objectSchema, "\ncomponents:\n")
	}

	// Excluded operations and supported alternatives do not need the scheme.
	provider, diags := build(t, document("{key: []}", "{digest: []}, {key: []}"), "skip_operations: [login]\n")
	if diags.HasErrors() {
		t.Error(diags)
	}
	wantDiagnostic(t, diags, 1, diagnostics.Warning, `security scheme "dsn" is not supported`, "unsupported HTTP security scheme")
	wantDiagnostic(t, diags, 1, diagnostics.Warning, `security scheme "digest" is not supported`)
	if s := provider.SecurityIR.Schemes; len(s) != 1 || s[0].Name != "key" {
		t.Errorf("schemes = %+v", s)
	}
	for _, d := range provider.DataSources {
		if got := d.ReadMapping.SecurityRequirements; d.Name == "get_status" && (len(got) != 1 || got[0]["key"] == nil) {
			t.Errorf("%s needs %v, want key", d.Name, got)
		}
	}

	// A request that has no alternative blocks generation, whether the scheme
	// is its own, part of a combination, or the default.
	_, diags = build(t, document("{key: []}", "{key: []}"), "")
	wantDiagnostic(t, diags, 1, diagnostics.Error, `"dsn" is not supported, but requests need it`, "POST /login", "skip_operations")
	_, diags = build(t, document("{key: []}", "{key: [], digest: []}"), "skip_operations: [login]\n")
	wantDiagnostic(t, diags, 1, diagnostics.Error, `"digest" is not supported`, "authenticate: GET /status.")
	_, diags = build(t, document("{digest: []}", "{key: []}"), "skip_operations: [login]\n")
	wantDiagnostic(t, diags, 1, diagnostics.Error, `"digest" is not supported`, "authenticate: GET /pets.")
}
