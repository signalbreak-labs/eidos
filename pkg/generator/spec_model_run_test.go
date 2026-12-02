package generator_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/signalbreak-labs/eidos/pkg/generator"
	"github.com/signalbreak-labs/eidos/pkg/pipeline"
)

// swaggerRunSpec covers Swagger 2.0 constructs whose meaning only shows in the
// requests the generated provider sends.
const swaggerRunSpec = `
swagger: "2.0"
info: {title: mycloud, version: "1"}
host: api.example.com
basePath: v1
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
  /totals:
    get:
      operationId: getTotals
      parameters:
        - {name: default, in: query, type: array, items: {type: string}}
        - {name: csv, in: query, type: array, collectionFormat: csv, items: {type: integer}}
        - {name: ssv, in: query, type: array, collectionFormat: ssv, items: {type: string}}
        - {name: tsv, in: query, type: array, collectionFormat: tsv, items: {type: string}}
        - {name: pipes, in: query, required: true, type: array, collectionFormat: pipes, items: {type: boolean}}
        - {name: multi, in: query, type: array, collectionFormat: multi, items: {type: string}}
        - {name: unset, in: query, type: array, items: {type: string}}
      responses: {"200": {description: ok, schema: {type: object, properties: {total: {type: integer}}}}}
parameters:
  PetBody: {name: body, in: body, required: true, schema: {$ref: '#/definitions/Pet'}}
definitions:
  Pet: {type: object, required: [name], properties: {id: {type: string, readOnly: true}, name: {type: string}}}
`

const swaggerRunTest = `package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"MODULE/internal/client"
)

func TestSwaggerRequests(t *testing.T) {
	var query url.Values
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPost {
			raw, _ := io.ReadAll(req.Body)
			body = string(raw)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte("{\"id\": \"p1\", \"name\": \"rex\"}"))
			return
		}
		query = req.URL.Query()
		_, _ = w.Write([]byte("{\"total\": 3}"))
	}))
	defer srv.Close()
	ctx := context.Background()
	c := client.New(client.WithBaseURL(srv.URL))

	created := &resource.CreateResponse{}
	(&PetResource{client: c}).createRemote(ctx, &PetResourceModel{Name: types.StringValue("rex"), Id: types.StringUnknown()}, created)
	var sent map[string]any
	if err := json.Unmarshal([]byte(body), &sent); created.Diagnostics.HasError() || err != nil || sent["name"] != "rex" {
		t.Errorf("create sent %q: %v, %v", body, err, created.Diagnostics)
	}

	d := &GetTotalsDataSource{client: c}
	var schema datasource.SchemaResponse
	d.Schema(ctx, datasource.SchemaRequest{}, &schema)
	object := schema.Schema.Type().TerraformType(ctx).(tftypes.Object)
	values := map[string]tftypes.Value{}
	for name, typ := range object.AttributeTypes {
		values[name] = tftypes.NewValue(typ, nil)
	}
	list := func(name string, element tftypes.Type, items ...any) {
		var elements []tftypes.Value
		for _, item := range items {
			elements = append(elements, tftypes.NewValue(element, item))
		}
		values[name] = tftypes.NewValue(tftypes.List{ElementType: element}, elements)
	}
	list("default", tftypes.String, "a", "b")
	list("csv", tftypes.Number, 1, 2, 3)
	list("ssv", tftypes.String, "a", "b")
	list("tsv", tftypes.String, "a", "b")
	list("pipes", tftypes.Bool, true, false)
	list("multi", tftypes.String, "a", "b")
	read := datasource.ReadResponse{State: tfsdk.State{Schema: schema.Schema}}
	d.Read(ctx, datasource.ReadRequest{Config: tfsdk.Config{Schema: schema.Schema, Raw: tftypes.NewValue(object, values)}}, &read)
	if read.Diagnostics.HasError() {
		t.Fatalf("read: %v", read.Diagnostics)
	}
	want := url.Values{
		"default": {"a,b"}, "csv": {"1,2,3"}, "ssv": {"a b"}, "tsv": {"a\tb"}, "pipes": {"true|false"}, "multi": {"a", "b"},
	}
	if !reflect.DeepEqual(query, want) {
		t.Errorf("query = %v, want %v", query, want)
	}

	source, err := os.ReadFile("../client/client.go")
	if err != nil || !strings.Contains(string(source), "\"https://api.example.com/v1\"") {
		t.Errorf("the client does not default to https://api.example.com/v1 (%v)", err)
	}
}
`

func TestGeneratedSwaggerProviderSendsWhatTheSpecSays(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping the generated-provider test in -short mode")
	}
	provider, _, diags, err := pipeline.BuildProviderIR([]byte(swaggerRunSpec), nil)
	if err != nil || diags.HasErrors() {
		t.Fatalf("BuildProviderIR() error = %v, diagnostics = %v", err, diags)
	}
	dir := t.TempDir()
	if _, err := generator.Run(provider, generator.Options{
		Mode: generator.ModeWrite, OutputDir: dir, CollectOptions: generator.DefaultCollectOptions(),
	}); err != nil {
		t.Fatal(err)
	}
	runGeneratedProviderTest(t, dir, "TestSwaggerRequests", swaggerRunTest)
}

// runGeneratedProviderTest adds source to the generated provider in dir, with
// MODULE replaced by the module path, and runs the named test.
func runGeneratedProviderTest(t *testing.T, dir, name, source string) {
	t.Helper()
	mod, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	firstLine, _, _ := strings.Cut(string(mod), "\n")
	module := strings.TrimPrefix(firstLine, "module ")
	path := filepath.Join(dir, "internal", "provider", "spec_model_run_test.go")
	//nolint:gosec // The path is inside the test's own temporary directory.
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(source, "MODULE", module)), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	for _, args := range [][]string{{"mod", "tidy"}, {"test", "./internal/provider/", "-run", "^" + name + "$"}} {
		cmd := exec.CommandContext(ctx, "go", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %v: %v\n%s", args, err, out)
		}
	}
}
