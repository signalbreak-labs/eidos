package generator

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// TestResourceAcceptanceTestFile_Render verifies that ResourceAcceptanceTestFile
// emits the expected acceptance test scaffolding.
func TestResourceAcceptanceTestFile_Render(t *testing.T) {
	pir := sampleProviderWithResourceIR()
	r := pir.Resources[0]
	cfg := BuildConfig{ProviderName: pir.Name, Namespace: pir.Name}

	file := ResourceAcceptanceTestFile(pir, r, cfg)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := buf.String()

	wantSubstrings := []string{
		"package provider",
		"func TestAccPetResourceLifecycle",
		"resource.Test(t, testAccPetResourceCase(server))",
		"CheckDestroy: server.checkDestroy",
		"ImportStateVerify: true",
		"func newPetResourceMockServer",
		"func testAccPetResourceConfig",
		"resource.Test",
		"ProtoV6ProviderFactories",
		"ImportState",
		"mycloud_pet",
	}
	for _, want := range wantSubstrings {
		if !strings.Contains(got, want) {
			t.Errorf("generated acceptance test missing %q\ncontent:\n%s", want, got)
		}
	}
}

// TestResourceAcceptanceTestFile_DynamicAttributeScalarPlaceholder verifies that
// the acceptance test config emits a SCALAR placeholder for a DynamicAttribute,
// never a collection literal. A collection whose element is dynamic degrades to a
// DynamicAttribute; configuring it with a list literal ([ null ]) parses as a
// Tuple whose element types the response mapping (dynamicValueFromRaw) cannot
// reliably reproduce, causing "wrong final value type: tuple required" at apply
// (seen on GitLab protected_branch.allowed_to_merge). A Required Dynamic
// (e.g. GitLab application.scopes / Grafana alert_rule.data) needs a non-null
// scalar ("example"); an Optional Dynamic uses null.
func TestResourceAcceptanceTestFile_DynamicAttributeScalarPlaceholder(t *testing.T) {
	r := sampleResourceIR()
	r.Schema.Attributes = append(r.Schema.Attributes,
		// Optional collection-of-dynamic: degrades to DynamicAttribute.
		ir.AttributeIR{Name: "allowed", Optional: true, Schema: ir.SchemaIR{
			Collection: &ir.CollectionType{Kind: ir.List, ElementType: ir.SchemaIR{Type: ir.TypeDynamic}},
		}},
		// Required primitive dynamic.
		ir.AttributeIR{Name: "payload", Required: true, Schema: ir.SchemaIR{Type: ir.TypeDynamic}},
	)
	pir := sampleProviderWithResourceIR()
	pir.Resources = []ir.ResourceIR{r}
	cfg := BuildConfig{ProviderName: pir.Name, Namespace: pir.Name}

	file := ResourceAcceptanceTestFile(pir, r, cfg)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := buf.String()

	// The config is emitted inside a Go fmt.Sprintf string literal, so HCL
	// double-quotes are escaped as \" in the rendered source.
	if !strings.Contains(got, `payload = \"example\"`) {
		t.Errorf("Required Dynamic should render a string scalar placeholder; got:\n%s", got)
	}
	if !strings.Contains(got, "allowed = null") {
		t.Errorf("Optional collection-degraded Dynamic should render null; got:\n%s", got)
	}
	if strings.Contains(got, "allowed = [") {
		t.Errorf("Optional Dynamic must NOT render a collection literal (Tuple mismatch at apply); got:\n%s", got)
	}
}

// TestAcceptanceParamAttribute_RequiredDynamicSkipped verifies a Required
// Dynamic attribute is never selected as the create/update mutation parameter
// (issue #35): acceptanceExampleValue/updatedValue emit the null literal for a
// Dynamic, and Terraform rejects null for a Required attribute at plan time
// ("Missing Configuration for Required Attribute"). writeHCLAcceptanceAttribute
// instead hardcodes a scalar "example" for a Required Dynamic so it round-trips
// without needing a parameter placeholder, so the param selection must skip it
// and pick a different configurable scalar.
func TestAcceptanceParamAttribute_RequiredDynamicSkipped(t *testing.T) {
	reqDynamic := ir.AttributeIR{
		Name:     "metadata",
		Required: true,
		Schema:   ir.SchemaIR{Type: ir.TypeDynamic},
	}
	strAttr := func(name string, required bool) ir.AttributeIR {
		return ir.AttributeIR{Name: name, Required: required, Optional: !required, Schema: ir.SchemaIR{Type: ir.TypeString}}
	}
	cases := []struct {
		name     string
		attrs    []ir.AttributeIR
		wantName string
		wantOK   bool
	}{
		{
			name: "required dynamic alongside required string",
			attrs: []ir.AttributeIR{
				strAttr("id", true),
				reqDynamic,
				strAttr("name", true),
			},
			wantName: "name",
			wantOK:   true,
		},
		{
			name: "required dynamic alongside optional string",
			attrs: []ir.AttributeIR{
				strAttr("id", true),
				reqDynamic,
				strAttr("tag", false),
			},
			wantName: "tag",
			wantOK:   true,
		},
		{
			name: "only required dynamic is not a candidate",
			attrs: []ir.AttributeIR{
				strAttr("id", true),
				reqDynamic,
			},
			wantName: "",
			wantOK:   false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := ir.ResourceIR{Schema: ir.ObjectSchemaIR{Attributes: tc.attrs}}
			gotName, gotCreate, gotUpdated, gotOK := acceptanceParamAttribute(r)
			if gotName != tc.wantName || gotOK != tc.wantOK {
				t.Errorf("acceptanceParamAttribute() = (%q, %q, %q, %v), want name %q, ok %v",
					gotName, gotCreate, gotUpdated, gotOK, tc.wantName, tc.wantOK)
			}
			if gotOK && gotCreate == gotUpdated {
				t.Errorf("acceptanceParamAttribute() create %q == updated %q; the update step must vary the value",
					gotCreate, gotUpdated)
			}
		})
	}
}

// TestResourceAcceptanceTestFile_StaticImportPathSegment covers a path
// placeholder that is filled from an attribute of another name, because both
// have the same enum: {notifType} and type. The mock and the import ID have to
// use the value of that attribute.
func TestResourceAcceptanceTestFile_StaticImportPathSegment(t *testing.T) {
	typeEnum := []any{"instant", "batch", "trap"}
	r := ir.ResourceIR{
		Name:           "notif_meta_config",
		TypeName:       "mycloud_notif_meta_config",
		IDAttribute:    "task_id",
		Importable:     true,
		ImportIDFormat: "{type}/{task_id}",
		Schema: ir.ObjectSchemaIR{Attributes: []ir.AttributeIR{
			{Name: "type", Required: true, Schema: ir.SchemaIR{Type: ir.TypeString, EnumValues: typeEnum}},
			{Name: "task_id", Required: true, Schema: ir.SchemaIR{Type: ir.TypeString}, WireName: "taskId"},
			{Name: "comment", Optional: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
		}},
		CRUDMapping: ir.CRUDMappingIR{
			Create: ir.OperationMappingIR{Method: "POST", PathTemplate: "/notification/event/notifMetaConfig/{notifType}"},
			Read:   ir.OperationMappingIR{Method: "GET", PathTemplate: "/notification/event/notifMetaConfig/{notifType}/{taskId}"},
			Delete: ir.OperationMappingIR{Method: "DELETE", PathTemplate: "/notification/event/notifMetaConfig/{notifType}/{taskId}"},
		},
	}
	// The path parameter schemas carry the enum the mock substitutes.
	setPathParams := func(op ir.OperationMappingIR) ir.OperationMappingIR {
		op.PathParams = []ir.ParamIR{
			{Name: "notifType", In: "path", Schema: ir.SchemaIR{Type: ir.TypeString, EnumValues: typeEnum}},
			{Name: "taskId", In: "path", Schema: ir.SchemaIR{Type: ir.TypeString}},
		}
		return op
	}
	r.CRUDMapping.Create = setPathParams(r.CRUDMapping.Create)
	r.CRUDMapping.Read = setPathParams(r.CRUDMapping.Read)
	r.CRUDMapping.Delete = setPathParams(r.CRUDMapping.Delete)

	pir := sampleProviderWithResourceIR()
	pir.Resources = []ir.ResourceIR{r}
	cfg := BuildConfig{ProviderName: pir.Name, Namespace: pir.Name}

	file := ResourceAcceptanceTestFile(pir, r, cfg)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := buf.String()

	if !strings.Contains(got, `importID("mycloud_notif_meta_config.example", "/", "type", "task_id")`) {
		t.Errorf("the import ID should have the values in the state; got:\n%s", got)
	}
	if !strings.Contains(got, `path: "/notification/event/notifMetaConfig/{type}/{task_id}"`) {
		t.Errorf("the mock should expect the value of type in the path; got:\n%s", got)
	}
}

// TestResourceAcceptanceTestFile_MockTypedIDAndStatusCodes verifies the mock
// server adapts to the resource ID attribute's primitive type and to the
// spec's declared success codes: the string "example-id" or the conventional
// 201 would make the generated client's response decoding or success check
// fail.
func TestResourceAcceptanceTestFile_MockTypedIDAndStatusCodes(t *testing.T) {
	pir := sampleProviderWithResourceIR()
	r := pir.Resources[0]
	// Switch the ID to an integer and declare non-conventional success codes so
	// the mock must emit the spec's codes rather than its defaults.
	for i := range r.Schema.Attributes {
		if r.Schema.Attributes[i].Name == "id" {
			r.Schema.Attributes[i].Schema.Type = ir.TypeInt
		}
	}
	r.CRUDMapping.Create.SuccessCodes = []int{200}
	r.CRUDMapping.Read.SuccessCodes = []int{200}
	r.CRUDMapping.Update.SuccessCodes = []int{200}
	r.CRUDMapping.Delete.SuccessCodes = []int{200}
	pir.Resources[0] = r
	cfg := BuildConfig{ProviderName: pir.Name, Namespace: pir.Name}

	file := ResourceAcceptanceTestFile(pir, r, cfg)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := buf.String()

	wantSubstrings := []string{
		`server.newIdentifier = 1`,
		`server.kinds = map[string]string{"id": "number"}`,
		`method: "POST", path: "/pets", status: 200`, // spec-declared create code, not the 201 default
		`method: "DELETE", path: "/pets/{id}", status: 200`,
	}
	for _, want := range wantSubstrings {
		if !strings.Contains(got, want) {
			t.Errorf("generated mock missing %q\ncontent:\n%s", want, got)
		}
	}
	for _, absent := range []string{`"example-id"`, `status: 201`, `status: 204`} {
		if strings.Contains(got, absent) {
			t.Errorf("generated mock must not contain %q\ncontent:\n%s", absent, got)
		}
	}
}

// runPetLifecycle runs the generated acceptance test of the sample resource in
// dir. Only tests that are gated on EIDOS_RUN_NETWORK_TESTS=1 may call it: it
// sets TF_ACC, so the test runs Terraform (and downloads it if necessary).
func runPetLifecycle(ctx context.Context, t *testing.T, dir string) {
	t.Helper()
	cmd := exec.CommandContext(ctx, "go", "test", "./internal/provider", "-v", "-run", "TestAccPetResourceLifecycle")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "TF_ACC=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go test failed: %v\n%s", err, out)
	}
	// "PASS" alone is also printed when the test is skipped.
	if !strings.Contains(string(out), "--- PASS: TestAccPetResourceLifecycle") {
		t.Fatalf("expected the acceptance test to run and pass, got:\n%s", out)
	}
}

// TestResourceAcceptanceTestFile_Lifecycle generates a minimal provider module
// with a managed resource and its acceptance test, then runs the generated test
// to confirm it compiles and passes.
func TestResourceAcceptanceTestFile_Lifecycle(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping compile-time acceptance test validation in short mode")
	}
	if os.Getenv("EIDOS_RUN_NETWORK_TESTS") != "1" {
		t.Skip("skipping network-backed acceptance test validation; set EIDOS_RUN_NETWORK_TESTS=1 to run")
	}

	pir := sampleProviderWithResourceIR()
	// The acceptance test passes the mock server URL through the provider's
	// endpoint attribute; the fixture must declare it like the real pipeline
	// (buildIRPreview) does for providers with managed resources.
	pir.ConfigSchema.Attributes = append(pir.ConfigSchema.Attributes, ir.AttributeIR{
		Name:     "endpoint",
		Optional: true,
		Schema:   ir.SchemaIR{Type: ir.TypeString},
	})
	tmp := generateResourceAcceptanceTestModule(t, pir)

	ctx, cancel := contextWithTimeout(t, 5*time.Minute)
	defer cancel()

	tidyCmd := exec.CommandContext(ctx, "go", "mod", "tidy")
	tidyCmd.Dir = tmp
	if out, err := tidyCmd.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy failed: %v\n%s", err, out)
	}

	runPetLifecycle(ctx, t, tmp)
}

// TestResourceAcceptanceTestFile_MalformedImportFormatFailsLoud is the
// regression guard: an importable resource whose ImportIDFormat cannot be
// parsed must surface a generation error from Render rather than silently
// dropping the import test step. Before that, acceptanceTestSteps swallowed the
// parse error and emitted a test with no import step, invisibly losing import
// coverage.
func TestResourceAcceptanceTestFile_MalformedImportFormatFailsLoud(t *testing.T) {
	pir := sampleProviderWithResourceIR()
	r := pir.Resources[0]
	r.Importable = true
	// Inconsistent composite delimiters are rejected by parseImportIDFormat.
	r.ImportIDFormat = "{project_id}:{resource_id}/{other_id}"
	cfg := BuildConfig{ProviderName: pir.Name, Namespace: pir.Name}

	file := ResourceAcceptanceTestFile(pir, r, cfg)
	var buf bytes.Buffer
	err := file.Render(&buf)
	if err == nil {
		t.Fatalf("Render() error = nil, want a generation error for malformed ImportIDFormat; output:\n%s", buf.String())
	}
	if !strings.Contains(err.Error(), "acceptance import step") {
		t.Errorf("error %q does not mention the acceptance import step", err)
	}
	if buf.Len() != 0 {
		t.Errorf("ErrorFile should render no bytes, got %d bytes", buf.Len())
	}
}

// TestResourceAcceptanceTestFiles_Multiple verifies that ResourceAcceptanceTestFiles
// emits one acceptance test file per wired resource with deterministic paths.
func TestResourceAcceptanceTestFiles_Multiple(t *testing.T) {
	pir := ir.ProviderIR{
		Name:     "mycloud",
		TypeName: "mycloud",
		ConfigSchema: ir.ObjectSchemaIR{
			Attributes: []ir.AttributeIR{
				{Name: "api_key", Required: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
				{Name: "endpoint", Optional: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
			},
		},
		Resources: []ir.ResourceIR{
			sampleResourceIR(),
			func() ir.ResourceIR {
				r := sampleResourceIR()
				r.Name = "owner"
				r.TypeName = "mycloud_owner"
				return r
			}(),
		},
	}
	cfg := BuildConfig{ProviderName: pir.Name, Namespace: pir.Name}

	files := ResourceAcceptanceTestFiles(pir, cfg)
	if len(files) != len(pir.Resources)+1 || files[len(files)-1].Path != mockServerPath {
		t.Fatalf("ResourceAcceptanceTestFiles() returned %d files, want %d and the mock server", len(files), len(pir.Resources))
	}

	if files[0].Path != "internal/provider/resource_pet_acceptance_test.go" {
		t.Errorf("file[0].Path = %q, want %q", files[0].Path, "internal/provider/resource_pet_acceptance_test.go")
	}
	if files[1].Path != "internal/provider/resource_owner_acceptance_test.go" {
		t.Errorf("file[1].Path = %q, want %q", files[1].Path, "internal/provider/resource_owner_acceptance_test.go")
	}
}

// TestResourceAcceptanceTestFiles_SkipsScaffolded verifies that a scaffolded
// (unwired) resource — whose CRUD bodies report "is not wired to a remote API
// endpoint" — gets no acceptance test, so the generated provider's own
// `go test ./...` does not fail on a lifecycle test that could never pass.
func TestResourceAcceptanceTestFiles_SkipsScaffolded(t *testing.T) {
	pir := ir.ProviderIR{
		Name:     "mycloud",
		TypeName: "mycloud",
		ConfigSchema: ir.ObjectSchemaIR{
			Attributes: []ir.AttributeIR{
				{Name: "api_key", Required: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
			},
		},
		Resources: []ir.ResourceIR{
			sampleResourceIR(),
			{Name: "scaffolded", TypeName: "mycloud_scaffolded"},
		},
	}
	cfg := BuildConfig{ProviderName: pir.Name, Namespace: pir.Name}

	files := ResourceAcceptanceTestFiles(pir, cfg)
	if len(files) != 2 || files[1].Path != mockServerPath {
		t.Fatalf("ResourceAcceptanceTestFiles() returned %d files, want the test of the wired resource and the mock server", len(files))
	}
	if files[0].Path != "internal/provider/resource_pet_acceptance_test.go" {
		t.Errorf("file[0].Path = %q, want %q", files[0].Path, "internal/provider/resource_pet_acceptance_test.go")
	}
}

// generateResourceAcceptanceTestModule writes the generated go.mod, provider.go,
// resource file, and resource acceptance test file into a temporary module
// directory and returns the module root.
func generateResourceAcceptanceTestModule(t *testing.T, pir ir.ProviderIR) string {
	t.Helper()
	tmp := t.TempDir()

	cfg := BuildConfig{
		ProviderName: pir.Name,
		Namespace:    pir.Name,
	}

	h := Harness{OutputDir: tmp}
	files := resourceModuleFiles(t, pir, cfg)
	files = append(files, ResourceAcceptanceTestFiles(pir, cfg)...)
	if err := h.Generate(files); err != nil {
		t.Fatalf("Generate() error = %v", err)
	}

	return tmp
}

// TestAcceptanceParamPair covers acceptanceParamPair across the primitive types
// and the constraint shapes that must reject an attribute as a mutation
// target: const and one-member enums pin the value, a two-member enum varies
// across its members, numeric bounds clamp the historical "1"/"2" defaults,
// and a pattern admits at most the candidates on the deterministic list.
func TestAcceptanceParamPair(t *testing.T) {
	strPtr := func(v string) *any {
		x := any(v)
		return &x
	}
	intPtr := func(v int) *int {
		return &v
	}
	floatPtr := func(v float64) *json.Number {
		n := json.Number(strconv.FormatFloat(v, 'f', -1, 64))
		return &n
	}
	cases := []struct {
		name        string
		schema      ir.SchemaIR
		wantCreate  string
		wantUpdated string
		wantOK      bool
	}{
		{
			name:        "unconstrained string",
			schema:      ir.SchemaIR{Type: ir.TypeString},
			wantCreate:  "example",
			wantUpdated: "updated",
			wantOK:      true,
		},
		{
			name:        "unconstrained int",
			schema:      ir.SchemaIR{Type: ir.TypeInt},
			wantCreate:  "1",
			wantUpdated: "2",
			wantOK:      true,
		},
		{
			name:        "unconstrained float",
			schema:      ir.SchemaIR{Type: ir.TypeFloat},
			wantCreate:  "1.0",
			wantUpdated: "2.0",
			wantOK:      true,
		},
		{
			name:        "unconstrained bool",
			schema:      ir.SchemaIR{Type: ir.TypeBool},
			wantCreate:  "true",
			wantUpdated: "false",
			wantOK:      true,
		},
		{
			name:        "string enum with two members",
			schema:      ir.SchemaIR{Type: ir.TypeString, EnumValues: []any{"alpha", "beta", "gamma"}},
			wantCreate:  "alpha",
			wantUpdated: "beta",
			wantOK:      true,
		},
		{
			name:   "string enum with one member is pinned",
			schema: ir.SchemaIR{Type: ir.TypeString, EnumValues: []any{"alpha"}},
			wantOK: false,
		},
		{
			name:   "string const is pinned",
			schema: ir.SchemaIR{Type: ir.TypeString, Const: strPtr("standard")},
			wantOK: false,
		},
		{
			name:        "string length window keeps both values distinct",
			schema:      ir.SchemaIR{Type: ir.TypeString, MinLength: intPtr(3), MaxLength: intPtr(64)},
			wantCreate:  "example",
			wantUpdated: "updated",
			wantOK:      true,
		},
		{
			name:        "string pattern admitting two candidates",
			schema:      ir.SchemaIR{Type: ir.TypeString, Pattern: `^[a-z]+-[0-9]+$`},
			wantCreate:  "example-1",
			wantUpdated: "abc-1",
			wantOK:      true,
		},
		{
			name:        "string pattern with one listed candidate",
			schema:      ir.SchemaIR{Type: ir.TypeString, Pattern: `^[A-Z]{3}-[0-9]+$`},
			wantCreate:  "ABC-1",
			wantUpdated: "AAA-0",
			wantOK:      true,
		},
		{
			name:        "int bounds clamp the defaults",
			schema:      ir.SchemaIR{Type: ir.TypeInt, Minimum: floatPtr(2), Maximum: floatPtr(10)},
			wantCreate:  "2",
			wantUpdated: "3",
			wantOK:      true,
		},
		{
			name:        "int bounds admitting only one value",
			schema:      ir.SchemaIR{Type: ir.TypeInt, Minimum: floatPtr(1), Maximum: floatPtr(1)},
			wantCreate:  "1",
			wantUpdated: "0",
			wantOK:      false,
		},
		{
			name:   "int enum with one member is pinned",
			schema: ir.SchemaIR{Type: ir.TypeInt, EnumValues: []any{float64(3)}},
			wantOK: false,
		},
		{
			name:        "float range without the second default",
			schema:      ir.SchemaIR{Type: ir.TypeFloat, Minimum: floatPtr(0), Maximum: floatPtr(1)},
			wantCreate:  "1.0",
			wantUpdated: "0.0",
			wantOK:      true,
		},
		{
			name:   "bool enum with one member is pinned",
			schema: ir.SchemaIR{Type: ir.TypeBool, EnumValues: []any{true}},
			wantOK: false,
		},
		{
			name:   "null type is not a mutation candidate",
			schema: ir.SchemaIR{Type: ir.TypeNull},
			wantOK: false,
		},
		{
			name:   "dynamic type is not a mutation candidate",
			schema: ir.SchemaIR{Type: ir.TypeDynamic},
			wantOK: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			create, updated, ok := acceptanceParamPair(tc.schema)
			if ok != tc.wantOK {
				t.Fatalf("acceptanceParamPair() ok = %v, want %v (create %q, updated %q)", ok, tc.wantOK, create, updated)
			}
			if !ok {
				return
			}
			if create != tc.wantCreate || updated != tc.wantUpdated {
				t.Errorf("acceptanceParamPair() = (%q, %q), want (%q, %q)",
					create, updated, tc.wantCreate, tc.wantUpdated)
			}
			if create == updated {
				t.Errorf("acceptanceParamPair() create %q == updated %q; the update step must vary the value",
					create, updated)
			}
		})
	}
}

// sampleProviderWithAPIKeyAuthIR returns a provider fixture that declares an
// API-key (header) security scheme alongside the sample wired resource. The
// api_key config attribute is already present on sampleProviderWithResourceIR;
// adding the scheme makes the generated Configure wire client.APIKeyAuth, and
// the generated acceptance config sets api_key = "example" (the string example
// value), so the mock's auth assertion sees X-API-Key: example on the wire.
// The endpoint attribute lets the test point the provider at the mock server.
func sampleProviderWithAPIKeyAuthIR() ir.ProviderIR {
	pir := sampleProviderWithResourceIR()
	pir.ConfigSchema.Attributes = append(pir.ConfigSchema.Attributes, ir.AttributeIR{
		Name:     "endpoint",
		Optional: true,
		Schema:   ir.SchemaIR{Type: ir.TypeString},
	})
	pir.SecurityIR.Schemes = []ir.SecuritySchemeIR{
		{Name: "apiKey", Type: ir.SecuritySchemeAPIKey, In: "header", NameField: "X-API-Key"},
	}
	return pir
}

// TestResourceAcceptanceTestFile_AuthLifecycle generates a provider module whose
// mock server asserts an API-key header and runs the full generated acceptance
// lifecycle (create/update/import/delete) against it. Passing proves the
// level (c) acceptance half end to end: the generated Configure wires
// client.APIKeyAuth from the api_key config attribute, the interceptor attaches
// X-API-Key: example to every request, and the mock accepts the credential. It
// requires the terraform CLI binary (terraform-plugin-testing shells out to
// it), so it is gated on EIDOS_RUN_NETWORK_TESTS=1 like the plain lifecycle
// test.
func TestResourceAcceptanceTestFile_AuthLifecycle(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping compile-time acceptance test validation in short mode")
	}
	if os.Getenv("EIDOS_RUN_NETWORK_TESTS") != "1" {
		t.Skip("skipping network-backed auth acceptance test; set EIDOS_RUN_NETWORK_TESTS=1 to run")
	}

	pir := sampleProviderWithAPIKeyAuthIR()
	tmp := generateResourceAcceptanceTestModule(t, pir)

	ctx, cancel := contextWithTimeout(t, 5*time.Minute)
	defer cancel()

	tidyCmd := exec.CommandContext(ctx, "go", "mod", "tidy")
	tidyCmd.Dir = tmp
	if out, err := tidyCmd.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy failed: %v\n%s", err, out)
	}

	runPetLifecycle(ctx, t, tmp)
}

// sampleProviderWithOAuth2ClientCredentialsIR returns a provider fixture that
// declares an OAuth2 client_credentials security scheme (no spec tokenUrl, so
// the token_url config attribute is the sole token source) alongside the
// sample wired resource. The client_id/client_secret/token_url config
// attributes mirror what transformer.applySecurityConfigAttributes would emit
// for such a scheme, and the endpoint attribute lets the test point the
// provider at the mock server. No HTTP bearer scheme is declared, so the mock
// asserts the OAuth2 bearer token on the resource path without the
// Authorization-header conflict that arises when both are present.
func sampleProviderWithOAuth2ClientCredentialsIR() ir.ProviderIR {
	pir := sampleProviderWithResourceIR()
	pir.ConfigSchema.Attributes = append(pir.ConfigSchema.Attributes,
		ir.AttributeIR{Name: "endpoint", Optional: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
		ir.AttributeIR{Name: "client_id", Optional: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
		ir.AttributeIR{Name: "client_secret", Optional: true, Sensitive: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
		ir.AttributeIR{Name: "token_url", Optional: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
	)
	pir.SecurityIR.Schemes = []ir.SecuritySchemeIR{
		{
			Name: "oauth2",
			Type: ir.SecuritySchemeOAuth2,
			Flows: &ir.OAuthFlowsIR{
				ClientCredentials: &ir.OAuthFlowIR{TokenURL: ""},
			},
		},
	}
	return pir
}

// TestResourceAcceptanceTestFile_OAuth2AuthChecks verifies the generated mock
// server stubs the OAuth2 token endpoint and asserts the resulting bearer
// token on the resource path (level (c) for OAuth2
// client_credentials). The mock registers /oauth/token returning a fixed
// token, and the resource handler rejects requests missing
// "Authorization: Bearer example-token" with 401. The acceptance config
// injects the mock token URL into the token_url attribute via a fmt
// placeholder, so the generated client's OAuth2ClientCredentials interceptor
// fetches the token from the mock during the lifecycle.
func TestResourceAcceptanceTestFile_OAuth2AuthChecks(t *testing.T) {
	pir := sampleProviderWithOAuth2ClientCredentialsIR()
	r := pir.Resources[0]
	cfg := BuildConfig{ProviderName: pir.Name, Namespace: pir.Name}

	file := ResourceAcceptanceTestFile(pir, r, cfg)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := buf.String()

	wantSubstrings := []string{
		`security: [][]string{{"oauth2"}}`,
		`server.credentials = map[string]credentialCheck{"oauth2": bearerCheck(mockToken)}`,
		`token_url = \"%s\"`,
		`server.URL+"/oauth/token"`,
	}
	for _, want := range wantSubstrings {
		if !strings.Contains(got, want) {
			t.Errorf("generated OAuth2 mock/config missing %q\ncontent:\n%s", want, got)
		}
	}
}

// TestResourceAcceptanceTestFile_OAuth2PasswordAuthChecks verifies the mock
// server and acceptance config for an OAuth2 password flow: the mock stubs
// /oauth/token (the same stub serves every grant, including password), the
// resource handler asserts "Authorization: Bearer example-token", and the
// acceptance config injects the mock token URL into the token_url attribute so
// the generated client's OAuth2Password interceptor fetches from the mock.
func TestResourceAcceptanceTestFile_OAuth2PasswordAuthChecks(t *testing.T) {
	pir := sampleProviderWithResourceIR()
	pir.ConfigSchema.Attributes = append(pir.ConfigSchema.Attributes,
		ir.AttributeIR{Name: "endpoint", Optional: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
		ir.AttributeIR{Name: "username", Optional: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
		ir.AttributeIR{Name: "password", Optional: true, Sensitive: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
		ir.AttributeIR{Name: "client_id", Optional: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
		ir.AttributeIR{Name: "client_secret", Optional: true, Sensitive: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
		ir.AttributeIR{Name: "token_url", Optional: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
	)
	pir.SecurityIR.Schemes = []ir.SecuritySchemeIR{
		{
			Name: "oauth2",
			Type: ir.SecuritySchemeOAuth2,
			Flows: &ir.OAuthFlowsIR{
				Password: &ir.OAuthFlowIR{TokenURL: ""},
			},
		},
	}
	r := pir.Resources[0]
	cfg := BuildConfig{ProviderName: pir.Name, Namespace: pir.Name}

	file := ResourceAcceptanceTestFile(pir, r, cfg)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := buf.String()

	wantSubstrings := []string{
		`security: [][]string{{"oauth2"}}`,
		`server.credentials = map[string]credentialCheck{"oauth2": bearerCheck(mockToken)}`,
		`token_url = \"%s\"`,
		`server.URL+"/oauth/token"`,
	}
	for _, want := range wantSubstrings {
		if !strings.Contains(got, want) {
			t.Errorf("generated OAuth2 password mock/config missing %q\ncontent:\n%s", want, got)
		}
	}
}

// TestResourceAcceptanceTestFile_OpenIDConnectAuthChecks verifies the mock
// server and acceptance config for an OpenID Connect scheme: the mock stubs
// /oauth/token, the resource handler asserts "Authorization: Bearer
// example-token", and the acceptance config injects the mock token URL into
// the oidc_token_url attribute. The override skips discovery (the spec's
// discovery URL is baked into the provider and unreachable in tests), so no
// discovery endpoint is stubbed.
func TestResourceAcceptanceTestFile_OpenIDConnectAuthChecks(t *testing.T) {
	pir := sampleProviderWithResourceIR()
	pir.ConfigSchema.Attributes = append(pir.ConfigSchema.Attributes,
		ir.AttributeIR{Name: "endpoint", Optional: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
		ir.AttributeIR{Name: "oidc_token_url", Optional: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
		ir.AttributeIR{Name: "client_id", Optional: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
		ir.AttributeIR{Name: "client_secret", Optional: true, Sensitive: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
	)
	pir.SecurityIR.Schemes = []ir.SecuritySchemeIR{
		{
			Name:             "oidc",
			Type:             ir.SecuritySchemeOpenIDConnect,
			OpenIDConnectURL: "https://api.example.com/.well-known/openid-configuration",
		},
	}
	r := pir.Resources[0]
	cfg := BuildConfig{ProviderName: pir.Name, Namespace: pir.Name}

	file := ResourceAcceptanceTestFile(pir, r, cfg)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := buf.String()

	wantSubstrings := []string{
		`server.credentials = map[string]credentialCheck{"oidc": bearerCheck(mockToken)}`,
		`oidc_token_url = \"%s\"`,
		`server.URL+"/oauth/token"`,
	}
	for _, want := range wantSubstrings {
		if !strings.Contains(got, want) {
			t.Errorf("generated OIDC mock/config missing %q\ncontent:\n%s", want, got)
		}
	}
}

// TestResourceAcceptanceTestFile_OAuth2Lifecycle generates a provider module
// whose mock server stubs the OAuth2 token endpoint and asserts the resulting
// bearer token, then runs the full generated acceptance lifecycle
// (create/update/import/delete) against it. Passing proves the level (c)
// OAuth2 client_credentials coverage end to end: the generated Configure wires
// client.OAuth2ClientCredentials from the client_id/client_secret/token_url
// config attributes, the interceptor fetches a token from the mock's
// /oauth/token endpoint, attaches it as "Authorization: Bearer example-token"
// to every resource request, and the mock accepts the credential. It requires
// the terraform CLI binary, so it is gated on EIDOS_RUN_NETWORK_TESTS=1 like
// the other lifecycle tests.
func TestResourceAcceptanceTestFile_OAuth2Lifecycle(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping compile-time acceptance test validation in short mode")
	}
	if os.Getenv("EIDOS_RUN_NETWORK_TESTS") != "1" {
		t.Skip("skipping network-backed OAuth2 acceptance test; set EIDOS_RUN_NETWORK_TESTS=1 to run")
	}

	pir := sampleProviderWithOAuth2ClientCredentialsIR()
	tmp := generateResourceAcceptanceTestModule(t, pir)

	ctx, cancel := contextWithTimeout(t, 5*time.Minute)
	defer cancel()

	tidyCmd := exec.CommandContext(ctx, "go", "mod", "tidy")
	tidyCmd.Dir = tmp
	if out, err := tidyCmd.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy failed: %v\n%s", err, out)
	}

	runPetLifecycle(ctx, t, tmp)
}

// TestResourceAcceptanceTestFile_NonIDAttrAndPOSTDelete verifies the mock server
// adapts to a resource whose ID attribute is not named "id" and whose delete is
// a non-DELETE method on a nested path. The mock must echo the ID back
// under the actual ID attribute name (body["symbol"], not body["id"]) so the
// create response decodes into the resource's ID attribute; the create status
// must stay the spec's 201 rather than being overwritten by the nested-path
// delete's 200; and the POST handler must dispatch nested-path requests (id
// containing '/') to the delete branch. A resource with no update mapping must
// also skip the update step, since its scaffold Update reports a diagnostic and
// the step could never pass.
func TestResourceAcceptanceTestFile_NonIDAttrAndPOSTDelete(t *testing.T) {
	r := ir.ResourceIR{
		Name:        "ship",
		TypeName:    "mycloud_ship",
		Description: "A ship resource.",
		IDAttribute: "symbol",
		Schema: ir.ObjectSchemaIR{
			Attributes: []ir.AttributeIR{
				{Name: "symbol", Computed: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
				{Name: "name", Required: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
			},
		},
		CRUDMapping: ir.CRUDMappingIR{
			Create: ir.OperationMappingIR{Method: "POST", PathTemplate: "/ships", SuccessCodes: []int{201}},
			Read:   ir.OperationMappingIR{Method: "GET", PathTemplate: "/ships/{id}", SuccessCodes: []int{200}},
			// No Update mapping: the Update method stays a scaffold, so the
			// lifecycle test must not emit an update step.
			Delete: ir.OperationMappingIR{Method: "POST", PathTemplate: "/ships/{id}/scrap", SuccessCodes: []int{200}},
		},
		Importable: true,
	}
	pir := sampleProviderWithResourceIR()
	pir.Resources[0] = r
	cfg := BuildConfig{ProviderName: pir.Name, Namespace: pir.Name}

	file := ResourceAcceptanceTestFile(pir, r, cfg)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := buf.String()

	wantSubstrings := []string{
		`server.identifier = []string{"symbol"}`,
		`server.create = mockOperation{method: "POST", path: "/ships", status: 201}`,
		`server.remove = mockOperation{method: "POST", path: "/ships/{symbol}/scrap", status: 200}`,
	}
	for _, want := range wantSubstrings {
		if !strings.Contains(got, want) {
			t.Errorf("generated mock missing %q\ncontent:\n%s", want, got)
		}
	}
	for _, absent := range []string{
		`server.update`,
		`Config: testAccShipResourceConfig(server.URL, "updated")`, // no update step for a scaffold Update
	} {
		if strings.Contains(got, absent) {
			t.Errorf("generated acceptance test must not contain %q\ncontent:\n%s", absent, got)
		}
	}
}

// TestResourceAcceptanceTestFile_PutAsCreateDispatch verifies the mock server
// for a PUT-as-create (upsert) resource, whose create and update are the same
// operation. The update step must mutate a non-identifier attribute: changing
// the identifier would rewrite the instance path rather than test an update.
func TestResourceAcceptanceTestFile_PutAsCreateDispatch(t *testing.T) {
	r := ir.ResourceIR{
		Name:        "alarm",
		TypeName:    "mycloud_alarm",
		Description: "An alarm resource.",
		IDAttribute: "alarm_id",
		Schema: ir.ObjectSchemaIR{
			Attributes: []ir.AttributeIR{
				{Name: "alarm_id", Required: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
				{Name: "severity", Required: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
			},
		},
		CRUDMapping: ir.CRUDMappingIR{
			// PUT-as-create: no collection POST; the instance PUT is Create and
			// Update (the same upsert), GET is Read, DELETE is Delete.
			Create: ir.OperationMappingIR{Method: "PUT", PathTemplate: "/alarms/{alarmId}", SuccessCodes: []int{200}},
			Read:   ir.OperationMappingIR{Method: "GET", PathTemplate: "/alarms/{alarmId}", SuccessCodes: []int{200}},
			Update: &ir.OperationMappingIR{Method: "PUT", PathTemplate: "/alarms/{alarmId}", SuccessCodes: []int{200}},
			Delete: ir.OperationMappingIR{Method: "DELETE", PathTemplate: "/alarms/{alarmId}", SuccessCodes: []int{200}},
		},
		Importable: true,
	}
	pir := sampleProviderWithResourceIR()
	pir.Resources[0] = r
	cfg := BuildConfig{ProviderName: pir.Name, Namespace: pir.Name}

	file := ResourceAcceptanceTestFile(pir, r, cfg)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := buf.String()

	for _, operation := range []string{"create", "update"} {
		if want := "server." + operation + ` = mockOperation{method: "PUT", path: "/alarms/{alarm_id}", status: 200}`; !strings.Contains(got, want) {
			t.Errorf("the mock is missing %q\ncontent:\n%s", want, got)
		}
	}
	// The update step must mutate a non-identifier attribute (severity), not the
	// Required alarm_id, so the test exercises a real update rather than an
	// identity/path rewrite.
	if strings.Contains(got, `testAccAlarmResourceConfig(server.URL, "updated")`) {
		// The update step's config call is present; confirm it does not key the
		// mutation off the identifier by checking the param attribute is severity.
		if !strings.Contains(got, `"severity"`) {
			t.Errorf("update step should check the severity attribute, not the identifier\ncontent:\n%s", got)
		}
	}
	// The identifier must not be the acceptance param attribute: the config
	// function's mutated argument must not be alarm_id.
	if strings.Contains(got, `TestCheckResourceAttr("mycloud_alarm.example", "alarm_id", "updated`) {
		t.Errorf("update step must not mutate the identifier attribute alarm_id\ncontent:\n%s", got)
	}
}

// TestResourceAcceptanceTestFile_DiscriminatedUnion verifies that a
// discriminated-union attribute renders as an HCL object literal in the
// acceptance test config (the writeHCLDiscriminatedUnion path), not a scalar
// placeholder — a union attribute with empty Attributes would otherwise fall
// through to primitiveExampleValue and emit a string for an object attribute,
// failing schema validation at plan time.
func TestResourceAcceptanceTestFile_DiscriminatedUnion(t *testing.T) {
	r := sampleResourceIR()
	r.Schema.Attributes = append(r.Schema.Attributes, ir.AttributeIR{
		Name:     "animal",
		Required: true,
		Schema: ir.SchemaIR{
			Union: &ir.UnionType{
				Kind: ir.OneOf,
				Variants: []ir.SchemaIR{
					{
						Name: "cat",
						Attributes: []ir.AttributeIR{
							{Name: "animal_type", Required: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
							{Name: "lives", Optional: true, Schema: ir.SchemaIR{Type: ir.TypeInt}},
						},
					},
					{
						Name: "dog",
						Attributes: []ir.AttributeIR{
							{Name: "animal_type", Required: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
							{Name: "bark_volume", Optional: true, Schema: ir.SchemaIR{Type: ir.TypeInt}},
						},
					},
				},
				Discriminator: &ir.DiscriminatorIR{
					PropertyName: "animalType",
					Mapping:      map[string]string{"cat": "CatVariant", "dog": "DogVariant"},
				},
			},
		},
	})

	pir := sampleProviderWithResourceIR()
	pir.Resources[0] = r
	cfg := BuildConfig{ProviderName: pir.Name, Namespace: pir.Name}

	file := ResourceAcceptanceTestFile(pir, r, cfg)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := buf.String()

	// The union must render as an HCL object literal keyed by the attribute
	// name, with the discriminator and a variant field present.
	if !strings.Contains(got, "animal = {") {
		t.Errorf("union attribute must render as an object literal\ncontent:\n%s", got)
	}
	if !strings.Contains(got, "animal_type = ") {
		t.Errorf("union object literal must include the discriminator field\ncontent:\n%s", got)
	}
	if !strings.Contains(got, "lives = ") {
		t.Errorf("union object literal must include a variant field\ncontent:\n%s", got)
	}
}

// TestResourceAcceptanceTestFile_NestedCollectionRead verifies that the mock of
// a child resource (read_collection_path) returns the object where the generated
// Read looks for it: in an array inside the response of its parent.
func TestResourceAcceptanceTestFile_NestedCollectionRead(t *testing.T) {
	r := ir.ResourceIR{
		Name:     "port_filter_rule",
		TypeName: "gigavuecore_port_filter_rule",
		Schema: ir.ObjectSchemaIR{Attributes: []ir.AttributeIR{
			{Name: "id", Computed: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
			{Name: "port_id", Required: true, WireName: "portId", PathParam: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
			{Name: "action", Required: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
		}},
		CRUDMapping: ir.CRUDMappingIR{
			Create: ir.OperationMappingIR{Method: "POST", PathTemplate: "/ports/{portId}/filters/rules"},
			Read: ir.OperationMappingIR{
				Method: "GET", PathTemplate: "/ports/{portId}/filters",
				ResponseEnvelope: "portFilter", NestedCollectionPath: "rules.*", ResponseIsCollection: true,
			},
			Delete: ir.OperationMappingIR{Method: "DELETE", PathTemplate: "/ports/{portId}/filters/rules/{id}"},
		},
		Importable: true,
	}
	pir := sampleProviderWithResourceIR()
	pir.Resources = []ir.ResourceIR{r}
	cfg := BuildConfig{ProviderName: pir.Name, Namespace: pir.Name}

	file := ResourceAcceptanceTestFile(pir, r, cfg)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := buf.String()

	if want := `wrap: []string{"portFilter", "rules", "items", "[]"}`; !strings.Contains(got, want) {
		t.Errorf("the mock's read response should have the object at %s; content:\n%s", want, got)
	}
	if !strings.Contains(got, "ImportStateVerify: true") {
		t.Errorf("the import is not verified; content:\n%s", got)
	}
}

// TestResourceFile_PathParamOmittedFromRequestBody verifies that attributes
// folded into the schema from operation path parameters (child resources), and
// those that only the API sets, are left out of the request bodies of Create
// and Update: modelToJSONMap reflects the whole model (issue #64).
func TestResourceFile_PathParamOmittedFromRequestBody(t *testing.T) {
	bodySchema := &ir.SchemaIR{Attributes: []ir.AttributeIR{
		{Name: "action", Required: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
	}}
	r := ir.ResourceIR{
		Name:     "port_filter_rule",
		TypeName: "gigavuecore_port_filter_rule",
		Schema: ir.ObjectSchemaIR{Attributes: []ir.AttributeIR{
			{Name: "id", Computed: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
			{Name: "port_id", Required: true, WireName: "portId", PathParam: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
			{Name: "action", Required: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
		}},
		CRUDMapping: ir.CRUDMappingIR{
			Create: ir.OperationMappingIR{Method: "POST", PathTemplate: "/ports/{portId}/filters/rules", BodySchema: bodySchema},
			Read:   ir.OperationMappingIR{Method: "GET", PathTemplate: "/ports/{portId}/filters/rules/{id}"},
			Update: &ir.OperationMappingIR{Method: "PUT", PathTemplate: "/ports/{portId}/filters/rules/{id}", BodySchema: bodySchema},
			Delete: ir.OperationMappingIR{Method: "DELETE", PathTemplate: "/ports/{portId}/filters/rules/{id}"},
		},
	}

	file := ResourceFile(r, testClientImport)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := buf.String()

	if n := strings.Count(got, `omitFromBody(body, []string{"id"}, []string{"portId"})`); n != 2 {
		t.Errorf("create and update must each omit exactly the computed and the path parameter attribute (found %d); content:\n%s", n, got)
	}
}
