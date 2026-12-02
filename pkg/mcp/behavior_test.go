package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"gopkg.in/yaml.v3"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/generator"
	"github.com/signalbreak-labs/eidos/pkg/pipeline"
)

const petConfig = "provider: {name: pets, version: 0.1.0}\n"

// aliasSpec shares a response through a YAML alias. The second operation of
// line 24 has an unsupported key, to check diagnostic positions.
const aliasSpec = `openapi: 3.0.3
info: {title: Pets, version: "1"}
x-common:
  petResp: &petResp
    description: ok
    content: {application/json: {schema: {$ref: '#/components/schemas/PetOut'}}}
paths:
  /pets:
    post:
      operationId: createPet
      requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/Pet'}}}}
      responses: {"201": *petResp}
  /pets/{id}:
    parameters: [{name: id, in: path, required: true, schema: {type: string}}]
    get:
      operationId: getPet
      responses: {"200": *petResp}
    delete:
      operationId: deletePet
      bogus: 1
      responses: {"204": {description: gone}}
components:
  schemas:
    Pet: {type: object, properties: {name: {type: string}, born: {type: string, example: 2024-01-01}, size: {type: integer, maximum: 9223372036854775807}}}
    PetOut: {type: object, properties: {id: {type: string}, name: {type: string}, created_at: {type: string, readOnly: true}}}
`

func writeFile(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("create directory: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

func filesBelow(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		files[filepath.ToSlash(rel)] = string(data)
		return err
	})
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	return files
}

// The config must not change how the spec is read: aliases, numbers and
// timestamps survive, and diagnostics keep their real positions. The written
// files must be the ones the CLI writes for the same input.
func TestHandleGenerate_ConfigLeavesSpecUntouched(t *testing.T) {
	dir := t.TempDir()
	spec := writeFile(t, filepath.Join(dir, "spec.yaml"), aliasSpec)
	withConfig := filepath.Join(dir, "mcp")
	_, out, err := HandleGenerate(t.Context(), nil, GenerateArgs{Spec: spec, Config: petConfig, Output: withConfig})
	if err != nil {
		t.Fatalf("HandleGenerate: %v", err)
	}
	if !out.Valid || out.FileCount == 0 {
		t.Fatalf("generation failed: %+v", out.Diagnostics)
	}
	located := false
	for _, d := range out.Diagnostics {
		if strings.Contains(d.Summary, "unexpected type") {
			t.Errorf("an alias was lost: %+v", d)
		}
		located = located || d.SourceLocation != nil && d.SourceLocation.File == spec && d.SourceLocation.Line == 20
	}
	if !located {
		t.Errorf("no diagnostic points at the unsupported key on line 20: %+v", out.Diagnostics)
	}

	cfg, err := config.LoadBytes([]byte(petConfig))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	provider, _, _, err := pipeline.BuildProviderIRContext(t.Context(), pipeline.Source{Data: []byte(aliasSpec), Name: spec}, cfg)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	direct := filepath.Join(dir, "direct")
	if _, err := generator.Run(provider, generator.Options{
		Mode: generator.ModeWrite, OutputDir: direct, CollectOptions: generateCollectOptions(cfg),
	}); err != nil {
		t.Fatalf("generate: %v", err)
	}
	got, want := filesBelow(t, withConfig), filesBelow(t, direct)
	if !reflect.DeepEqual(got, want) {
		t.Error("the MCP server and the pipeline wrote different files")
	}
	if resource := got["internal/provider/resource_pet.go"]; !strings.Contains(resource, `tfsdk:"created_at"`) {
		t.Error("the attribute that only the aliased response declares is missing")
	}
}

func TestHandleGenerate_RefusedWriteChangesNothing(t *testing.T) {
	out := t.TempDir()
	writeFile(t, filepath.Join(out, "README.md"), "mine")
	res, result, err := HandleGenerate(t.Context(), nil, GenerateArgs{Spec: petStoreSpec, Output: out})
	if err != nil {
		t.Fatalf("HandleGenerate: %v", err)
	}
	if !res.IsError || result.FileCount != 0 {
		t.Errorf("isError = %v, file_count = %d, want true and 0", res.IsError, result.FileCount)
	}
	if got := filesBelow(t, out); len(got) != 1 || got["README.md"] != "mine" {
		t.Errorf("files after the refused write: %v", got)
	}
}

// A dry run may only report files eidos generated, or it would let a caller
// list any directory on the machine.
func TestHandleGenerate_DryRunReportsOnlyGeneratedFiles(t *testing.T) {
	out := t.TempDir()
	if _, result, err := HandleGenerate(t.Context(), nil, GenerateArgs{Spec: petStoreSpec, Output: out}); err != nil || result.FileCount == 0 {
		t.Fatalf("first run: %v, %+v", err, result.Diagnostics)
	}
	writeFile(t, filepath.Join(out, "private", "notes.txt"), "private")
	renamed := strings.NewReplacer("Pet:", "Cat:", "schemas/Pet", "schemas/Cat", "/pets", "/cats", "createPet", "createCat", "getPet", "getCat", "deletePet", "deleteCat").Replace(petStoreSpec)

	_, result, err := HandleGenerate(t.Context(), nil, GenerateArgs{Spec: renamed, Output: out, DryRun: true})
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if !slices.Contains(result.StaleFiles, "internal/provider/resource_pet.go") {
		t.Errorf("stale files = %v, want them to include the old resource", result.StaleFiles)
	}
	for _, f := range result.StaleFiles {
		if strings.Contains(f, "private") {
			t.Errorf("the dry run listed %q, which eidos did not generate", f)
		}
	}

	_, result, err = HandleGenerate(t.Context(), nil, GenerateArgs{Spec: renamed, Output: out, Force: true})
	if err != nil {
		t.Fatalf("forced run: %v", err)
	}
	deleted := false
	for _, d := range result.Diagnostics {
		deleted = deleted || d.Summary == "stale generated files deleted" && strings.Contains(d.Detail, "resource_pet.go")
	}
	if !deleted {
		t.Errorf("the deletion was not reported: %+v", result.Diagnostics)
	}
}

// generation.* filters must shape the result of every tool that takes a config,
// as they do in the CLI.
func TestTools_ApplyConstructFilters(t *testing.T) {
	cfg := petConfig + "generation: {resources: {exclude: [pet]}}\n"
	_, inspected, err := HandleInspect(t.Context(), nil, InspectArgs{Spec: petStoreSpec, Config: cfg})
	if err != nil {
		t.Fatalf("HandleInspect: %v", err)
	}
	_, planned, err := HandleGenerate(t.Context(), nil, GenerateArgs{Spec: petStoreSpec, Config: cfg, DryRun: true})
	if err != nil {
		t.Fatalf("HandleGenerate: %v", err)
	}
	if len(inspected.Resources) != 0 || len(planned.Resources) != 0 {
		t.Errorf("the excluded resource is still there: %v, %v", inspected.Resources, planned.Resources)
	}
}

// wired must describe the generated code, not just the mapping.
func TestHandleInspect_WiredMatchesGeneratedCode(t *testing.T) {
	specs, err := filepath.Glob("../../test/specs/*.yaml")
	if err != nil || len(specs) == 0 {
		t.Fatalf("no reference specs: %v", err)
	}
	const marker = "is not wired to a remote API endpoint"
	checked := map[string]map[bool]int{}
	for _, spec := range specs {
		out := filepath.Join(t.TempDir(), "out")
		_, generated, err := HandleGenerate(t.Context(), nil, GenerateArgs{Spec: spec, Output: out})
		if err != nil {
			t.Fatalf("%s: %v", spec, err)
		}
		if generated.FileCount == 0 {
			continue // not a spec that generates
		}
		_, inspected, err := HandleInspect(t.Context(), nil, InspectArgs{Spec: spec})
		if err != nil {
			t.Fatalf("%s: %v", spec, err)
		}
		files := filesBelow(t, out)
		check := func(prefix, name string, wired bool) {
			code, ok := files["internal/provider/"+prefix+"_"+name+".go"]
			if !ok {
				return // file name differs from the construct name
			}
			if got := !strings.Contains(code, marker); got != wired {
				// A wired construct can still have an unwired optional method.
				if wired && strings.Contains(code, "r.client") {
					return
				}
				t.Errorf("%s: %s %s: wired = %v, but the generated code says %v", filepath.Base(spec), prefix, name, wired, got)
			}
			if checked[prefix] == nil {
				checked[prefix] = map[bool]int{}
			}
			checked[prefix][wired]++
		}
		for _, r := range inspected.Resources {
			check("resource", r.Name, r.Wired)
		}
		for prefix, entities := range map[string][]EntitySummary{
			"data_source": inspected.DataSources, "action": inspected.Actions,
			"ephemeral": inspected.Ephemerals, "function": inspected.Functions,
		} {
			for _, e := range entities {
				check(prefix, e.Name, e.Wired)
			}
		}
	}
	if checked["resource"][true] == 0 || checked["data_source"][true] == 0 || checked["function"][false] == 0 {
		t.Errorf("the reference specs did not cover enough constructs: %v", checked)
	}
}

func TestHandleOverridePreview_ReportsAppliedOverrides(t *testing.T) {
	cfg := petConfig + `resource_overrides:
  - {schema: pet, resource_name: animal}
  - {schema: pett, skip: true}
`
	_, out, err := HandleOverridePreview(t.Context(), nil, OverridePreviewArgs{Spec: petStoreSpec, Config: cfg})
	if err != nil {
		t.Fatalf("HandleOverridePreview: %v", err)
	}
	if len(out.Resources) != 1 || out.Resources[0].Name != "animal" {
		t.Fatalf("resources = %+v, want the renamed one", out.Resources)
	}
	if len(out.Overrides) != 2 || !out.Overrides[0].Matched || out.Overrides[1].Matched || out.Overrides[1].Note == "" {
		t.Errorf("overrides = %+v, want the rename matched and the typo not", out.Overrides)
	}

	_, out, err = HandleOverridePreview(t.Context(), nil, OverridePreviewArgs{
		Spec: petStoreSpec, Config: petConfig + "resource_overrides: [{schema: pet, skip: true}]\n",
	})
	if err != nil {
		t.Fatalf("HandleOverridePreview: %v", err)
	}
	if len(out.Resources) != 0 || len(out.Overrides) != 1 || !out.Overrides[0].Matched {
		t.Errorf("resources = %+v, overrides = %+v, want no resource and a matched skip", out.Resources, out.Overrides)
	}
}

// Without an IR, the tool must still return the reason.
func TestHandleOverridePreview_UnsupportedVersion(t *testing.T) {
	_, out, err := HandleOverridePreview(t.Context(), nil, OverridePreviewArgs{
		Spec:   "openapi: 4.0.0\ninfo: {title: X, version: '1'}\npaths: {}\n",
		Config: petConfig + "resource_overrides: [{schema: pet, skip: true}]\n",
	})
	if err != nil {
		t.Fatalf("HandleOverridePreview: %v", err)
	}
	found := false
	for _, d := range out.Diagnostics {
		if strings.Contains(d.Summary, "panic") {
			t.Errorf("the tool panicked: %+v", d)
		}
		found = found || strings.Contains(strings.ToLower(d.Summary+d.Detail), "unsupported")
	}
	if out.Valid || !found {
		t.Errorf("valid = %v, diagnostics = %+v, want the unsupported version", out.Valid, out.Diagnostics)
	}
}

// isError tells a client that a call failed. A spec with problems is a normal
// result for the tools that report on specs.
func TestTools_IsError(t *testing.T) {
	ctx := t.Context()
	const missing = "/nonexistent/spec.yaml"
	const invalid = "openapi: 4.0.0\ninfo: {title: X, version: '1'}\npaths: {}\n"
	call := func(res *sdkmcp.CallToolResult, err error) bool {
		t.Helper()
		if err != nil {
			t.Fatalf("protocol error: %v", err)
		}
		return res.IsError
	}
	for name, tc := range map[string]struct {
		call func() (*sdkmcp.CallToolResult, error)
		want bool
	}{
		"inspect, missing file": {func() (*sdkmcp.CallToolResult, error) {
			r, _, err := HandleInspect(ctx, nil, InspectArgs{Spec: missing})
			return r, err
		}, true},
		"inspect, invalid spec": {func() (*sdkmcp.CallToolResult, error) {
			r, _, err := HandleInspect(ctx, nil, InspectArgs{Spec: invalid})
			return r, err
		}, false},
		"inspect, device as spec": {func() (*sdkmcp.CallToolResult, error) {
			r, _, err := HandleInspect(ctx, nil, InspectArgs{Spec: "/dev/zero"})
			return r, err
		}, true},
		"inspect, valid spec": {func() (*sdkmcp.CallToolResult, error) {
			r, _, err := HandleInspect(ctx, nil, InspectArgs{Spec: petStoreSpec})
			return r, err
		}, false},
		"generate, invalid spec": {func() (*sdkmcp.CallToolResult, error) {
			r, _, err := HandleGenerate(ctx, nil, GenerateArgs{Spec: invalid, DryRun: true})
			return r, err
		}, true},
		"generate, no destination": {func() (*sdkmcp.CallToolResult, error) {
			r, _, err := HandleGenerate(ctx, nil, GenerateArgs{Spec: petStoreSpec})
			return r, err
		}, true},
		"config, invalid spec": {func() (*sdkmcp.CallToolResult, error) {
			r, _, err := HandleGenerateConfig(ctx, nil, GenerateConfigArgs{Spec: invalid})
			return r, err
		}, true},
		"config, valid spec": {func() (*sdkmcp.CallToolResult, error) {
			r, _, err := HandleGenerateConfig(ctx, nil, GenerateConfigArgs{Spec: petStoreSpec})
			return r, err
		}, false},
		"schemas, missing file": {func() (*sdkmcp.CallToolResult, error) {
			r, _, err := HandleValidateSchemas(ctx, nil, ValidateSchemasArgs{Spec: missing})
			return r, err
		}, true},
		"override, bad config": {func() (*sdkmcp.CallToolResult, error) {
			r, _, err := HandleOverridePreview(ctx, nil, OverridePreviewArgs{Spec: petStoreSpec, Config: "bogus: 1\n"})
			return r, err
		}, true},
		"lookup, no question": {func() (*sdkmcp.CallToolResult, error) {
			r, _, err := HandleLookup(ctx, nil, LookupArgs{Spec: petStoreSpec})
			return r, err
		}, true},
		"lookup, unknown name": {func() (*sdkmcp.CallToolResult, error) {
			r, _, err := HandleLookup(ctx, nil, LookupArgs{Spec: petStoreSpec, Schema: "Nope"})
			return r, err
		}, false},
		"suggest, missing file": {func() (*sdkmcp.CallToolResult, error) {
			r, _, err := HandleSuggestResources(ctx, nil, SuggestResourcesArgs{Spec: missing})
			return r, err
		}, true},
	} {
		if got := call(tc.call()); got != tc.want {
			t.Errorf("%s: isError = %v, want %v", name, got, tc.want)
		}
	}
}

// connect returns a client session to a server that logs to logs.
func connect(t *testing.T, logs io.Writer) *sdkmcp.ClientSession {
	t.Helper()
	server := NewServer("test", slog.New(slog.NewTextHandler(logs, nil)))
	serverTransport, clientTransport := sdkmcp.NewInMemoryTransports()
	if _, err := server.Connect(t.Context(), serverTransport, nil); err != nil {
		t.Fatalf("connect server: %v", err)
	}
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), clientTransport, nil)
	if err != nil {
		t.Fatalf("connect client: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() }) //nolint:errcheck // test cleanup
	return session
}

// Hosts may reject tools whose names the SDK considers invalid. The SDK only
// reports such names to its logger.
func TestServer_ToolNamesAreValid(t *testing.T) {
	var logs bytes.Buffer
	session := connect(t, &logs)
	tools, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	got := make([]string, 0, len(tools.Tools))
	for _, tool := range tools.Tools {
		got = append(got, tool.Name)
	}
	slices.Sort(got)
	want := []string{
		"eidos_generate", "eidos_generate_config", "eidos_inspect", "eidos_lookup",
		"eidos_override_preview", "eidos_suggest_resources", "eidos_validate_schemas",
	}
	if !slices.Equal(got, want) {
		t.Errorf("tools = %v, want %v", got, want)
	}
	if strings.Contains(logs.String(), "invalid tool name") {
		t.Errorf("the SDK rejected a name: %s", logs.String())
	}
}

// LLM clients often pass the spec as a JSON object.
func TestServer_EveryToolAcceptsSpecObject(t *testing.T) {
	session := connect(t, io.Discard)
	var spec map[string]any
	if err := yaml.Unmarshal([]byte(petStoreSpec), &spec); err != nil {
		t.Fatalf("decode spec: %v", err)
	}
	for tool, args := range map[string]map[string]any{
		"eidos_generate":          {"dry_run": true},
		"eidos_generate_config":   {},
		"eidos_inspect":           {},
		"eidos_lookup":            {"operation_id": "createPet"},
		"eidos_override_preview":  {"config": petConfig},
		"eidos_suggest_resources": {},
		"eidos_validate_schemas":  {},
	} {
		args["spec"] = spec
		res, err := session.CallTool(t.Context(), &sdkmcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			t.Errorf("%s: %v", tool, err)
			continue
		}
		if res.IsError {
			data, err := json.Marshal(res.Content)
			t.Errorf("%s: the call failed: %s (%v)", tool, data, err)
		}
	}
}

// Two pipeline runs at once could use too much memory, and a waiting call must
// not outlive its request.
func TestTools_RunOneAtATime(t *testing.T) {
	release, err := acquirePipeline(t.Context())
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	defer release()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	res, out, err := HandleInspect(ctx, nil, InspectArgs{Spec: petStoreSpec})
	if err != nil {
		t.Fatalf("HandleInspect: %v", err)
	}
	if !res.IsError || out.Valid || !strings.Contains(out.Diagnostics[0].Summary, "canceled") {
		t.Errorf("isError = %v, result = %+v, want a canceled call", res.IsError, out)
	}

	release()
	release() // a second call must not free a slot someone else holds
	if res, _, err = HandleInspect(t.Context(), nil, InspectArgs{Spec: petStoreSpec}); err != nil || res.IsError {
		t.Errorf("a call after the slot was released failed: %v, %+v", err, res)
	}
}

// The returned config must match the filters it contains.
func TestHandleGenerateConfig_FiltersOverrides(t *testing.T) {
	_, out, err := HandleGenerateConfig(t.Context(), nil, GenerateConfigArgs{
		Spec: petStoreSpec, IncludeOperations: []string{"getPet"}, SkipOperations: []string{"deletePet"},
	})
	if err != nil {
		t.Fatalf("HandleGenerateConfig: %v", err)
	}
	cfg, err := config.LoadBytes([]byte(out.Config))
	if err != nil {
		t.Fatalf("the config does not load: %v\n%s", err, out.Config)
	}
	if !slices.Equal(cfg.IncludeOperations, []string{"getPet"}) || !slices.Equal(cfg.SkipOperations, []string{"deletePet"}) {
		t.Errorf("filters = %v / %v", cfg.IncludeOperations, cfg.SkipOperations)
	}
	for _, name := range []string{"createPet", "operation: deletePet"} {
		if strings.Contains(out.Config, name) {
			t.Errorf("the config still has an override for %s:\n%s", name, out.Config)
		}
	}
	if !strings.Contains(out.Config, "operation: getPet") {
		t.Errorf("the config has no override for the included operation:\n%s", out.Config)
	}
}

// All entry points must produce the same starter config.
func TestHandleGenerateConfig_MatchesStarterConfig(t *testing.T) {
	_, out, err := HandleGenerateConfig(t.Context(), nil, GenerateConfigArgs{Spec: petStoreSpec})
	if err != nil {
		t.Fatalf("HandleGenerateConfig: %v", err)
	}
	cfg, _, _, err := pipeline.GenerateStarterConfig(t.Context(), pipeline.Source{Data: []byte(petStoreSpec)}, pipeline.StarterOptions{})
	if err != nil {
		t.Fatalf("GenerateStarterConfig: %v", err)
	}
	want, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if out.Config != string(want) {
		t.Errorf("config:\n%s\nwant:\n%s", out.Config, want)
	}
}

const nestedLookupSpec = `openapi: 3.0.3
info: {title: Pets, version: "1"}
paths:
  /pets:
    get:
      operationId: listPets
      responses: {"200": {description: ok, content: {application/json: {schema: {type: array, items: {$ref: '#/components/schemas/Pet'}}}}}}
    post:
      operationId: createPet
      requestBody: {$ref: '#/components/requestBodies/PetBody'}
      responses: {"201": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Pet'}}}}}
  /envelope:
    get:
      operationId: getEnvelope
      responses: {"200": {$ref: '#/components/responses/Envelope'}}
  /composed:
    get:
      operationId: getComposed
      responses: {default: {description: ok, content: {application/json: {schema: {allOf: [{$ref: '#/components/schemas/Pet'}, {type: object}]}}}}}
  /errors:
    get:
      operationId: getOnlyErrors
      responses:
        "200": {description: ok}
        "404": {description: no, content: {application/json: {schema: {$ref: '#/components/schemas/Pet'}}}}
components:
  requestBodies:
    PetBody: {content: {application/json: {schema: {$ref: '#/components/schemas/Pet'}}}}
  responses:
    Envelope: {description: ok, content: {application/json: {schema: {type: object, properties: {data: {$ref: '#/components/schemas/Pet'}}}}}}
  schemas:
    Pet: {type: object, properties: {name: {type: string}, parent: {$ref: '#/components/schemas/Pet'}}}
    Unused: {type: object}
`

func TestHandleLookup_FindsNestedUses(t *testing.T) {
	_, out, err := HandleLookup(t.Context(), nil, LookupArgs{Spec: nestedLookupSpec, Schema: "Pet"})
	if err != nil {
		t.Fatalf("HandleLookup: %v", err)
	}
	got := make([]string, 0, len(out.SchemaUsage))
	for _, u := range out.SchemaUsage {
		use := u.OperationID + " " + u.Role
		if u.Direct {
			use += " direct"
		}
		got = append(got, use)
	}
	want := []string{"getComposed response", "getEnvelope response", "listPets response", "createPet request direct", "createPet response direct"}
	if !slices.Equal(got, want) {
		t.Errorf("uses = %q, want %q", got, want)
	}

	for name, wantWarning := range map[string]bool{"Unused": false, "NoSuchSchema": true} {
		_, out, err := HandleLookup(t.Context(), nil, LookupArgs{Spec: nestedLookupSpec, Schema: name})
		if err != nil {
			t.Fatalf("HandleLookup: %v", err)
		}
		warned := false
		for _, d := range out.Diagnostics {
			warned = warned || strings.Contains(d.Summary, `schema "`+name+`" not found`)
		}
		if warned != wantWarning || len(out.SchemaUsage) != 0 {
			t.Errorf("%s: warned = %v, uses = %v; want %v and none", name, warned, out.SchemaUsage, wantWarning)
		}
	}
}

func shipSpec(createID, readID, extra string) string {
	quote := func(s string) string {
		data, err := json.Marshal(s)
		if err != nil {
			panic(err)
		}
		return string(data)
	}
	id := func(s string) string {
		if s == "" {
			return ""
		}
		return "operationId: " + quote(s) + ", "
	}
	return `openapi: 3.0.3
info: {title: Ships, version: "1", bogusField: 1}
paths:
  /ships:
    post: {` + id(createID) + `requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/Ship'}}}}, responses: {"201": {description: ok}}}
  /ships/{id}:
    get: {` + id(readID) + `parameters: [{name: id, in: path, required: true, schema: {type: string}}], responses: {"200": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Ship'}}}}}}
` + extra + `components:
  schemas:
    Ship: {type: object, properties: {id: {type: string}, name: {type: string}}}
`
}

// Operation IDs come from the spec and must not become YAML structure in a
// snippet that is meant to be pasted.
func TestHandleSuggestResources_QuotesOperationIDs(t *testing.T) {
	const createID, readID = "createShip\n    skip: true\n  - operation: other #", "get: ship"
	_, out, err := HandleSuggestResources(t.Context(), nil, SuggestResourcesArgs{Spec: shipSpec(createID, readID, "")})
	if err != nil {
		t.Fatalf("HandleSuggestResources: %v", err)
	}
	if len(out.Suggestions) != 1 {
		t.Fatalf("suggestions = %+v, want 1", out.Suggestions)
	}
	cfg, err := config.LoadBytes([]byte(petConfig + out.Suggestions[0].OverrideYAML))
	if err != nil {
		t.Fatalf("the suggestion does not load: %v\n%s", err, out.Suggestions[0].OverrideYAML)
	}
	if len(cfg.ResourceOverrides) != 1 {
		t.Fatalf("overrides = %+v, want 1", cfg.ResourceOverrides)
	}
	if ro := cfg.ResourceOverrides[0]; ro.Operation != createID || ro.ReadOperation != readID || ro.Skip != nil {
		t.Errorf("override = %+v, want the operation IDs unchanged and no skip", ro)
	}
}

// Operations that have no operationId, or share one, are named by their method
// and path, so the suggestion works as it is.
func TestHandleSuggestResources_OperationsWithoutUniqueIDs(t *testing.T) {
	const scrap = "  /ships/{id}/scrap:\n    post: {parameters: [{name: id, in: path, required: true, schema: {type: string}}], responses: {\"204\": {description: ok}}}\n"
	for _, id := range []string{"", "ship"} {
		spec := shipSpec(id, id, scrap)
		_, out, err := HandleSuggestResources(t.Context(), nil, SuggestResourcesArgs{Spec: spec})
		if err != nil {
			t.Fatalf("HandleSuggestResources: %v", err)
		}
		if len(out.Suggestions) != 1 {
			t.Fatalf("suggestions = %+v, want 1", out.Suggestions)
		}
		_, inspected, err := HandleInspect(t.Context(), nil, InspectArgs{Spec: spec, Config: petConfig + out.Suggestions[0].OverrideYAML})
		if err != nil {
			t.Fatalf("HandleInspect: %v", err)
		}
		if len(inspected.Resources) != 1 || !inspected.Resources[0].Wired {
			t.Errorf("with operationId %q and this override, resources = %+v, want a wired one:\n%s", id, inspected.Resources, out.Suggestions[0].OverrideYAML)
		}
	}
}

func TestHandleSuggestResources_IgnoresDeletesOfOtherObjects(t *testing.T) {
	cargo := "  /ships/{id}/cargo:\n    delete: {operationId: removeCargo, parameters: [{name: id, in: path, required: true, schema: {type: string}}], responses: {\"204\": {description: ok}}}\n"
	_, out, err := HandleSuggestResources(t.Context(), nil, SuggestResourcesArgs{Spec: shipSpec("createShip", "getShip", cargo)})
	if err != nil {
		t.Fatalf("HandleSuggestResources: %v", err)
	}
	if len(out.Suggestions) != 1 || out.Suggestions[0].DeleteOperation != "" {
		t.Errorf("suggestions = %+v, want one without a delete operation", out.Suggestions)
	}
}

func TestHandleSuggestResources_ReportsDiagnosticsOnce(t *testing.T) {
	_, out, err := HandleSuggestResources(t.Context(), nil, SuggestResourcesArgs{Spec: shipSpec("createShip", "getShip", "")})
	if err != nil {
		t.Fatalf("HandleSuggestResources: %v", err)
	}
	count := 0
	for _, d := range out.Diagnostics {
		if strings.Contains(d.Detail, "bogusField") {
			count++
		}
	}
	if count != 1 {
		t.Errorf("the unsupported key was reported %d times, want once: %+v", count, out.Diagnostics)
	}
}
