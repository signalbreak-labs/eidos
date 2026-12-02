package generator_test

import (
	"context"
	"os/exec"
	"testing"
	"time"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/generator"
	"github.com/signalbreak-labs/eidos/pkg/pipeline"
)

// namesRunSpec covers names that collide and values that share a name but not
// a type, in every kind of construct.
const namesRunSpec = `
openapi: 3.1.0
info: {title: mycloud, version: "1"}
paths:
  /projects/{id}/pets:
    parameters: [{name: id, in: path, required: true, schema: {$ref: '#/components/schemas/Id'}}]
    get:
      operationId: listPets
      parameters:
        - {name: ID, in: query, schema: {type: string}}
        - {name: pageSize, in: query, schema: {$ref: '#/components/schemas/Size'}}
        - {name: page_size, in: query, schema: {type: integer}}
        - {name: tags, in: query, schema: {$ref: '#/components/schemas/Tags'}}
        - {name: filter, in: query, content: {application/json: {schema: {type: object}}}}
      responses: {"200": {description: ok, content: {application/json: {schema: {type: array, items: {$ref: '#/components/schemas/Pet'}}}}}}
    post: &create
      operationId: createPet
      requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/Pet'}}}}
      responses: {"201": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Pet'}}}}}
  /projects/{id}/pets/{petId}:
    parameters:
      - {name: id, in: path, required: true, schema: {type: string}}
      - {name: petId, in: path, required: true, schema: {type: string}}
    get: {operationId: getPet, responses: {"200": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Pet'}}}}}}
    delete: {operationId: deletePet, responses: {"204": {description: gone}}}
  /rulesets:
    post:
      operationId: createRuleset
      requestBody: {content: {application/json: {schema: {type: object, required: [name], properties: {name: {type: string}, ruleData: {type: string}, rules: {type: array, items: {type: string}}}}}}}
      responses: {"201": {description: ok, content: {application/json: {schema: {type: object, properties: {rules: {type: array, items: {type: string}}}}}}}}
  /rulesets/{name}:
    parameters: [{name: name, in: path, required: true, schema: {type: string}}]
    get: {operationId: getRuleset, responses: {"200": {description: ok, content: {application/json: {schema: {type: object, properties: {ruleData: {type: object, properties: {id: {type: string}}}, rules: {type: array, items: {type: string}}}}}}}}}
    delete: {operationId: deleteRuleset, responses: {"204": {description: gone}}}
  /secrets/{name}:
    parameters: [{name: name, in: path, required: true, schema: {type: string}}]
    put: &secret
      operationId: putSecret
      requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/Secret'}}}}
      responses: {"200": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Secret'}}}}}
    get: {operationId: getSecret, responses: {"200": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Secret'}}}}}}
    delete: {operationId: deleteSecret, responses: {"204": {description: gone}}}
  /status/{connector}:
    get:
      operationId: getStatus
      parameters:
        - {name: connector, in: path, required: true, schema: {type: string}}
        - {name: fooBar, in: query, schema: {type: string}}
      responses:
        "200":
          description: ok
          content:
            application/json:
              schema:
                type: object
                properties:
                  state: {type: string}
                  connector: {type: object, properties: {id: {type: string}}}
                  fooBar: {type: string}
                  foo_bar: {type: integer}
                  FooBar: {type: boolean}
                  line1: {type: string}
                  line_1: {type: string}
  /health:
    get:
      operationId: getHealth
      responses: {"200": {description: ok, content: {application/json: {schema: {type: object, properties: {state: {$ref: '#/components/schemas/State'}}}}}}}
  /roles:
    get:
      operationId: listRoles
      parameters: [{name: items, in: query, schema: {type: integer}}]
      responses:
        "200":
          description: ok
          content:
            application/json:
              schema:
                type: array
                items:
                  oneOf: [{$ref: '#/components/schemas/StandardRole'}, {$ref: '#/components/schemas/CustomRole'}]
                  discriminator: {propertyName: type}
  /connect/token/{connector}:
    post:
      operationId: getConnectorToken
      x-terraform-ephemeral: true
      parameters: [{name: connector, in: path, required: true, schema: {type: string}}]
      responses:
        "200":
          description: ok
          content: {application/json: {schema: {type: object, properties: {token: {type: string}, connector: {type: object, properties: {id: {type: string}}}}}}}
  /search/code:
    get:
      operationId: searchCode
      x-terraform-function: true
      parameters:
        - {name: q, in: query, required: true, schema: {type: string}}
        - {name: Q, in: query, schema: {type: string}}
        - {name: sort, in: query, deprecated: true, description: Sort field., schema: {type: string}}
      responses: {"200": {description: ok, content: {application/json: {schema: {type: object, properties: {total: {type: integer}}}}}}}
components:
  schemas:
    Id: {type: string}
    Size: {type: integer, minimum: 1}
    Tags: {type: array, items: {type: string}}
    State: {type: string, enum: [up, down]}
    StandardRole: {type: object, properties: {type: {type: string}, label: {type: string}}}
    CustomRole: {type: object, properties: {type: {type: string}, resource_set: {type: string}}}
    Secret:
      type: object
      required: [data]
      properties:
        data: {type: object, required: [key], properties: {key: {type: string}, value: {type: string, writeOnly: true}}}
    Pet:
      type: object
      required: [name]
      properties:
        petId: {type: string, readOnly: true}
        name: {type: string}
        timeouts: {type: integer}
        old: {type: string, deprecated: true}
        pin: {type: string, writeOnly: true}
        mark: {type: string, x-terraform-sensitive: true}
        line1: {type: string}
        line_1: {type: string}
        meta:
          type: object
          properties: {fooBar: {type: string}, foo_bar: {type: integer}, _id: {type: string}, id: {type: integer}}
`

const namesRunTest = `package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/function"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

func TestNames(t *testing.T) {
	var query url.Values
	var requestPath string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		query, requestPath = req.URL.Query(), req.URL.Path
		_, _ = w.Write([]byte("{\"state\":\"up\",\"connector\":{\"id\":\"c1\"},\"fooBar\":\"camel\",\"foo_bar\":1,\"FooBar\":true,\"line1\":\"a\",\"line_1\":\"b\"}"))
	}))
	defer api.Close()
	ctx := context.Background()
	server, err := providerserver.NewProtocol6WithError(New("test")())()
	if err != nil {
		t.Fatal(err)
	}
	schemas, err := server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil || len(schemas.Diagnostics) > 0 {
		t.Fatalf("schemas: %v, %v", err, schemas.Diagnostics)
	}
	attributes := func(schema *tfprotov6.Schema) map[string]*tfprotov6.SchemaAttribute {
		out := map[string]*tfprotov6.SchemaAttribute{}
		for _, a := range schema.Block.Attributes {
			out[a.Name] = a
		}
		return out
	}
	object := func(typ tftypes.Type, values map[string]tftypes.Value) *tfprotov6.DynamicValue {
		all := map[string]tftypes.Value{}
		for name, t := range typ.(tftypes.Object).AttributeTypes {
			all[name] = tftypes.NewValue(t, nil)
		}
		for name, value := range values {
			all[name] = value
		}
		value, err := tfprotov6.NewDynamicValue(typ, tftypes.NewValue(typ, all))
		if err != nil {
			t.Fatal(err)
		}
		return &value
	}

	pet := attributes(schemas.ResourceSchemas["mycloud_pet"])
	if a := pet["timeouts"]; a == nil || !a.Type.Equal(tftypes.Number) || len(schemas.ResourceSchemas["mycloud_pet"].Block.BlockTypes) != 0 {
		t.Errorf("timeouts = %+v, blocks = %+v", a, schemas.ResourceSchemas["mycloud_pet"].Block.BlockTypes)
	}
	if !pet["old"].Deprecated || pet["pin"] != nil || pet["pin_wo"] == nil || !pet["pin_wo"].WriteOnly || !pet["mark"].Sensitive || pet["name"].Sensitive || pet["name"].Deprecated {
		t.Errorf("old = %+v, pin_wo = %+v, mark = %+v, name = %+v", pet["old"], pet["pin_wo"], pet["mark"], pet["name"])
	}
	if pet["line_1"] != nil && pet["line1"] != nil {
		t.Error("line_1 and line1 have the same Go name")
	}
	meta := map[string]bool{}
	for _, a := range pet["meta"].NestedType.Attributes {
		meta[a.Name+" "+a.Type.String()] = true
	}
	want := map[string]bool{"foo_bar tftypes.Number": true, "foo_bar_2 tftypes.String": true, "id tftypes.Number": true, "id_2 tftypes.String": true}
	if !reflect.DeepEqual(meta, want) {
		t.Errorf("meta has %v", meta)
	}
	ruleset := attributes(schemas.ResourceSchemas["mycloud_ruleset"])
	if ruleset["name"] == nil || !ruleset["name"].Required || ruleset["rules"] == nil || !ruleset["rules"].Optional {
		t.Errorf("ruleset = %v", ruleset)
	}
	secret := attributes(schemas.ResourceSchemas["mycloud_secret"])
	if secret["data"] == nil || !secret["data"].Required || secret["key"] != nil || secret["value"] != nil {
		t.Errorf("secret = %v", secret)
	}
	if health := attributes(schemas.DataSourceSchemas["mycloud_get_health"]); health["state"] == nil {
		t.Errorf("get_health = %v", health)
	}

	roles := attributes(schemas.DataSourceSchemas["mycloud_list_roles"])
	if roles["items"] == nil || !roles["items"].Computed || roles["items_2"] == nil || !roles["items_2"].Type.Equal(tftypes.Number) {
		t.Errorf("list_roles = %v", roles)
	}

	configType := schemas.Provider.ValueType()
	configured, err := server.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{
		Config: object(configType, map[string]tftypes.Value{"endpoint": tftypes.NewValue(tftypes.String, api.URL)}),
	})
	if err != nil || len(configured.Diagnostics) > 0 {
		t.Fatalf("configure: %v, %v", err, configured.Diagnostics)
	}
	statusType := schemas.DataSourceSchemas["mycloud_get_status"].ValueType()
	read, err := server.ReadDataSource(ctx, &tfprotov6.ReadDataSourceRequest{
		TypeName: "mycloud_get_status",
		Config: object(statusType, map[string]tftypes.Value{
			"connector": tftypes.NewValue(tftypes.String, "c1"), "foo_bar_3": tftypes.NewValue(tftypes.String, "x"),
		}),
	})
	if err != nil || len(read.Diagnostics) > 0 {
		t.Fatalf("read: %v, %v", err, read.Diagnostics)
	}
	if requestPath != "/status/c1" || query.Encode() != "fooBar=x" {
		t.Errorf("sent %s?%s", requestPath, query.Encode())
	}
	state, err := read.State.Unmarshal(statusType)
	if err != nil {
		t.Fatal(err)
	}
	var values map[string]tftypes.Value
	if err := state.As(&values); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]tftypes.Value{
		"connector": tftypes.NewValue(tftypes.String, "c1"), "foo_bar": tftypes.NewValue(tftypes.Number, 1),
		"foo_bar_2": tftypes.NewValue(tftypes.Bool, true), "foo_bar_3": tftypes.NewValue(tftypes.String, "camel"),
		"line1": tftypes.NewValue(tftypes.String, "a"), "line_1_2": tftypes.NewValue(tftypes.String, "b"),
	} {
		if got := values[name]; !got.Equal(want) {
			t.Errorf("%s = %s, want %s", name, got, want)
		}
	}
	if got := values["connector_response"].String(); !strings.Contains(got, "c1") {
		t.Errorf("connector_response = %s", got)
	}

	ephemeral := attributes(schemas.EphemeralResourceSchemas["mycloud_get_connector_token"])
	if a := ephemeral["connector"]; !a.Required || !a.Type.Equal(tftypes.String) || ephemeral["connector_response"] == nil {
		t.Errorf("ephemeral = %v", ephemeral)
	}
	var definition function.DefinitionResponse
	(&SearchCodeFunction{}).Definition(ctx, function.DefinitionRequest{}, &definition)
	if definition.Diagnostics.HasError() || len(definition.Definition.Parameters) != 3 {
		t.Errorf("function: %v, %v", definition.Definition.Parameters, definition.Diagnostics)
	}
	names := map[string]bool{}
	for _, p := range definition.Definition.Parameters {
		names[p.GetName()] = true
		if p.GetName() == "sort" && p.GetDescription() != "Sort field. This parameter is deprecated." {
			t.Errorf("sort: %s", p.GetDescription())
		}
	}
	if len(names) != 3 {
		t.Errorf("function parameters: %v", names)
	}
}
`

func TestGeneratedNamesAndTypesDoNotCollide(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping the generated-provider test in -short mode")
	}
	timeout := config.Duration(20 * time.Minute)
	provider, _, diags, err := pipeline.BuildProviderIR([]byte(namesRunSpec), &config.Config{
		GlobalTimeouts: &config.TimeoutConfig{Create: &timeout},
	})
	if err != nil || diags.HasErrors() {
		t.Fatalf("BuildProviderIR() error = %v, diagnostics = %v", err, diags)
	}
	reported := map[string]bool{}
	for _, d := range diags {
		reported[d.Summary] = true
	}
	for _, summary := range []string{
		"Attribute names collide", "Parameter and response types conflict", "Configuration and result types conflict",
		"Parameter has a media type", "Timeouts cannot be configured",
	} {
		if !reported[summary] {
			t.Errorf("no diagnostic %q", summary)
		}
	}
	dir := t.TempDir()
	if _, err := generator.Run(provider, generator.Options{
		Mode: generator.ModeWrite, OutputDir: dir, CollectOptions: generator.DefaultCollectOptions(),
	}); err != nil {
		t.Fatal(err)
	}
	runGeneratedProviderTest(t, dir, "TestNames", namesRunTest)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "vet", "./...")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("go vet: %v\n%s", err, out)
	}
}
