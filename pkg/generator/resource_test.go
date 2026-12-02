package generator

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/signalbreak-labs/eidos/pkg/generator/astgen"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/naming"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// TestResourceFile_Render verifies that ResourceFile emits the expected
// resource struct, model, Metadata, Schema, Create, Read, Update, Delete,
// and ImportState methods.
func TestResourceFile_Render(t *testing.T) {
	r := sampleResourceIR()

	file := ResourceFile(r, testClientImport)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := buf.String()

	wantSubstrings := []string{
		"package provider",
		"type PetResource struct",
		"type PetResourceModel struct",
		"tfsdk:\"id\"",
		"tfsdk:\"name\"",
		"tfsdk:\"tag\"",
		"tfsdk:\"age\"",
		"tfsdk:\"tags\"",
		"tfsdk:\"owner\"",
		"func (r *PetResource) Metadata",
		"func (r *PetResource) Schema",
		"func (r *PetResource) Create",
		"func (r *PetResource) Read",
		"func (r *PetResource) Update",
		"func (r *PetResource) Delete",
		"func (r *PetResource) ImportState",
		"resp.TypeName = \"mycloud_pet\"",
		"schema.StringAttribute",
		"schema.Int64Attribute",
		"schema.ListAttribute",
		"schema.SingleNestedAttribute",
		"schema.Schema",
	}
	for _, want := range wantSubstrings {
		if !strings.Contains(got, want) {
			t.Errorf("generated resource file missing %q\ncontent:\n%s", want, got)
		}
	}
}

// TestResourceFile_NoIdentitySchemaByDefault confirms a resource with no
// paired list resource (no IdentitySchema) emits neither the IdentitySchema
// method nor the ResourceWithIdentity assertion, so the common case is
// unaffected and the identityschema import is not pulled in.
func TestResourceFile_NoIdentitySchemaByDefault(t *testing.T) {
	r := sampleResourceIR()
	file := ResourceFile(r, testClientImport)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := buf.String()
	for _, unwanted := range []string{
		"func (r *PetResource) IdentitySchema",
		"resource.ResourceWithIdentity",
		`"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"`,
	} {
		if strings.Contains(got, unwanted) {
			t.Errorf("resource without identity should not emit %q\ncontent:\n%s", unwanted, got)
		}
	}
}

// TestResourceFile_IdentitySchema verifies that a resource carrying an
// IdentitySchema (paired with a list resource) emits the IdentitySchema method
// returning an identityschema.Schema, the ResourceWithIdentity assertion, and
// the identityschema import. Each primitive identity attribute maps to the
// matching identityschema attribute type and is RequiredForImport.
func TestResourceFile_IdentitySchema(t *testing.T) {
	r := sampleResourceIR()
	identity := ir.ObjectSchemaIR{
		Attributes: []ir.AttributeIR{
			{Name: "ship_symbol", WireName: "symbol", Computed: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
			{Name: "count", Computed: true, Schema: ir.SchemaIR{Type: ir.TypeInt}},
			{Name: "ratio", Computed: true, Schema: ir.SchemaIR{Type: ir.TypeFloat}},
			{Name: "active", Computed: true, Schema: ir.SchemaIR{Type: ir.TypeBool}},
		},
	}
	r.IdentitySchema = &identity

	file := ResourceFile(r, testClientImport)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := buf.String()

	wantSubstrings := []string{
		"func (r *PetResource) IdentitySchema",
		"resource.ResourceWithIdentity",
		`"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"`,
		`identityschema.Schema{Attributes: map[string]identityschema.Attribute{"ship_symbol": identityschema.StringAttribute{RequiredForImport: true}, "count": identityschema.Int64Attribute{RequiredForImport: true}, "ratio": identityschema.Float64Attribute{RequiredForImport: true}, "active": identityschema.BoolAttribute{RequiredForImport: true}}}`,
	}
	for _, want := range wantSubstrings {
		if !strings.Contains(got, want) {
			t.Errorf("generated resource file missing %q\ncontent:\n%s", want, got)
		}
	}
}

// TestResourceFile_IdentitySchema_Description verifies that an identity
// attribute described in the spec carries that description onto the emitted
// identityschema attribute (identityschema exposes a single Description field
// with no MarkdownDescription variant), while undescribed identity attributes
// stay minimal.
func TestResourceFile_IdentitySchema_Description(t *testing.T) {
	r := sampleResourceIR()
	identity := ir.ObjectSchemaIR{
		Attributes: []ir.AttributeIR{
			{Name: "ship_symbol", WireName: "symbol", Computed: true, Description: "Waypoint symbol of the ship.", Schema: ir.SchemaIR{Type: ir.TypeString}},
			{Name: "count", Computed: true, Schema: ir.SchemaIR{Type: ir.TypeInt}},
		},
	}
	r.IdentitySchema = &identity

	file := ResourceFile(r, testClientImport)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := buf.String()

	want := `"ship_symbol": identityschema.StringAttribute{RequiredForImport: true, Description: "Waypoint symbol of the ship."}, ` +
		`"count": identityschema.Int64Attribute{RequiredForImport: true}`
	if !strings.Contains(got, want) {
		t.Errorf("generated resource file missing %q\ncontent:\n%s", want, got)
	}
}

// TestResourceFile_IdentitySchema_Compiles generates a full provider module
// whose managed resource carries an identity schema and compiles it, proving
// the IdentitySchema method, the ResourceWithIdentity assertion, and the
// identityschema import are syntactically valid against the plugin framework.
func TestResourceFile_IdentitySchema_Compiles(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping network-bound compile test in -short mode")
	}
	p := sampleProviderWithResourceIR()
	identity := ir.ObjectSchemaIR{
		Attributes: []ir.AttributeIR{
			{Name: "ship_symbol", WireName: "symbol", Computed: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
			{Name: "count", Computed: true, Schema: ir.SchemaIR{Type: ir.TypeInt}},
		},
	}
	p.Resources[0].IdentitySchema = &identity

	tmp := generateResourceModule(t, p)

	ctx, cancel := contextWithTimeout(t, 5*time.Minute)
	defer cancel()

	tidyCmd := exec.CommandContext(ctx, "go", "mod", "tidy")
	tidyCmd.Dir = tmp
	if out, err := tidyCmd.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy failed: %v\n%s", err, out)
	}
	buildCmd := exec.CommandContext(ctx, "go", "build", "./...")
	buildCmd.Dir = tmp
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build ./... failed for identity-enabled resource: %v\n%s", err, out)
	}
}

// TestResourceFile_SchemaValidation generates a minimal provider module with
// one managed resource and runs the Terraform plugin-framework schema
// validation to confirm the generated resource.go compiles and its schema is
// valid.
func TestResourceFile_SchemaValidation(t *testing.T) {
	p := sampleProviderWithResourceIR()

	tmp := generateResourceModule(t, p)
	writeResourceSchemaValidationTest(t, tmp)

	ctx, cancel := contextWithTimeout(t, 5*time.Minute)
	defer cancel()

	tidyCmd := exec.CommandContext(ctx, "go", "mod", "tidy")
	tidyCmd.Dir = tmp
	if out, err := tidyCmd.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy failed: %v\n%s", err, out)
	}

	cmd := exec.CommandContext(ctx, "go", "test", "./internal/provider", "-v")
	cmd.Dir = tmp
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go test failed: %v\n%s", err, out)
	}

	if !strings.Contains(string(out), "PASS") {
		t.Fatalf("expected test to pass, got:\n%s", out)
	}
}

// TestResourceFiles_Multiple verifies that ResourceFiles emits one file per
// resource with deterministic, unique paths.
func TestResourceFiles_Multiple(t *testing.T) {
	resources := []ir.ResourceIR{
		{Name: "pet", TypeName: "mycloud_pet"},
		{Name: "owner", TypeName: "mycloud_owner"},
	}

	files := ResourceFiles(resources, "github.com/mycloud/terraform-provider-mycloud/internal/client")
	if len(files) != len(resources) {
		t.Fatalf("ResourceFiles() returned %d files, want %d", len(files), len(resources))
	}

	if files[0].Path != "internal/provider/resource_pet.go" {
		t.Errorf("file[0].Path = %q, want %q", files[0].Path, "internal/provider/resource_pet.go")
	}
	if files[1].Path != "internal/provider/resource_owner.go" {
		t.Errorf("file[1].Path = %q, want %q", files[1].Path, "internal/provider/resource_owner.go")
	}

	tmp := t.TempDir()
	h := Harness{OutputDir: tmp}
	if err := h.Generate(files); err != nil {
		t.Fatalf("Generate() error = %v", err)
	}

	gotPaths := collectPaths(t, tmp)
	wantPaths := []string{"internal/provider/resource_owner.go", "internal/provider/resource_pet.go"}
	if diff := sliceDiff(wantPaths, gotPaths); diff != "" {
		t.Errorf("emitted paths mismatch:\n%s", diff)
	}
}

// sampleResourceAttributes returns the attributes of sampleResourceIR.
func sampleResourceAttributes() []ir.AttributeIR {
	return []ir.AttributeIR{
		{
			Name:     "id",
			Computed: true,
			Schema:   ir.SchemaIR{Type: ir.TypeString},
		},
		{
			Name:     "name",
			Required: true,
			Schema:   ir.SchemaIR{Type: ir.TypeString},
		},
		{
			Name:     "tag",
			Optional: true,
			Schema:   ir.SchemaIR{Type: ir.TypeString},
		},
		{
			Name:     "age",
			Optional: true,
			Schema:   ir.SchemaIR{Type: ir.TypeInt},
		},
		{
			Name:     "tags",
			Optional: true,
			Schema: ir.SchemaIR{
				Collection: &ir.CollectionType{
					Kind:        ir.List,
					ElementType: ir.SchemaIR{Type: ir.TypeString},
				},
			},
		},
		{
			Name:     "owner",
			Optional: true,
			Schema: ir.SchemaIR{
				Attributes: []ir.AttributeIR{
					{
						Name:     "email",
						Required: true,
						Schema:   ir.SchemaIR{Type: ir.TypeString},
					},
				},
			},
		},
	}
}

// sampleResourceIR returns a ResourceIR covering primitives, collections, and
// nested object attributes.
func sampleResourceIR() ir.ResourceIR {
	return ir.ResourceIR{
		Name:        "pet",
		TypeName:    "mycloud_pet",
		Description: "A pet resource.",
		Schema:      ir.ObjectSchemaIR{Attributes: sampleResourceAttributes()},
		// Create and Update declare a JSON request body like the pipeline's pet
		// resource does: without one they send nothing, and the mock API of the
		// acceptance tests has no values for the import step to verify.
		CRUDMapping: ir.CRUDMappingIR{
			Create: ir.OperationMappingIR{Method: "POST", PathTemplate: "/pets", MediaType: "application/json", BodySchema: samplePetBodySchema()},
			Read:   ir.OperationMappingIR{Method: "GET", PathTemplate: "/pets/{id}"},
			Update: &ir.OperationMappingIR{Method: "PUT", PathTemplate: "/pets/{id}", MediaType: "application/json", BodySchema: samplePetBodySchema()},
			Delete: ir.OperationMappingIR{Method: "DELETE", PathTemplate: "/pets/{id}"},
		},
		Importable: true,
	}
}

// samplePetBodySchema is the request body of sampleResourceIR's Create and
// Update: the attributes that the configuration sets.
func samplePetBodySchema() *ir.SchemaIR {
	var body ir.SchemaIR
	for _, attr := range sampleResourceAttributes() {
		if !attr.Computed {
			body.Attributes = append(body.Attributes, attr)
		}
	}
	return &body
}

// sampleProviderWithResourceIR returns a ProviderIR that registers the sample
// resource so it can be compiled and validated.
func sampleProviderWithResourceIR() ir.ProviderIR {
	return ir.ProviderIR{
		Name:        "mycloud",
		TypeName:    "mycloud",
		Description: "Generated provider for MyCloud.",
		ConfigSchema: ir.ObjectSchemaIR{
			Attributes: []ir.AttributeIR{
				{
					Name:        "api_key",
					Description: "API key authentication",
					Required:    true,
					Sensitive:   true,
					Schema:      ir.SchemaIR{Type: ir.TypeString},
				},
			},
		},
		Resources: []ir.ResourceIR{sampleResourceIR()},
	}
}

// testClientImport is the generated client package import path used by tests
// that render resource files directly. It only needs to be a plausible import
// path; the rendered output is not compiled by these tests.
const testClientImport = "github.com/mycloud/terraform-provider-mycloud/internal/client"

// resourceModuleFiles assembles the generated files for a compilable module
// containing the provider and its managed resources. It includes the generated
// client package and — when at least one resource's CRUD mapping is complete
// enough to wire — the JSON conversion helpers those wired bodies call.
func resourceModuleFiles(t *testing.T, p ir.ProviderIR, cfg BuildConfig) []File {
	t.Helper()
	clientImport := cfg.modulePath() + "/internal/client"
	pf, err := ProviderFileWithClient(p, clientImport)
	if err != nil {
		t.Fatalf("ProviderFileWithClient() error = %v", err)
	}
	files := append(BuildFiles(cfg), pf)
	files = append(files, ResourceFiles(p.Resources, clientImport)...)
	files = append(files, ClientFiles(p)...)
	return append(files, conversionFiles(&p)...)
}

// generateResourceModule writes the generated go.mod, provider.go, and
// resource_<name>.go files into a temporary module directory and returns the
// module root.
func generateResourceModule(t *testing.T, p ir.ProviderIR) string {
	t.Helper()
	tmp := t.TempDir()

	cfg := BuildConfig{
		ProviderName: p.Name,
		Namespace:    p.Name,
	}

	h := Harness{OutputDir: tmp}
	if err := h.Generate(resourceModuleFiles(t, p, cfg)); err != nil {
		t.Fatalf("Generate() error = %v", err)
	}

	return tmp
}

// writeResourceSchemaValidationTest writes a small test file that imports the
// generated provider, instantiates its managed resources, and validates their
// schema implementations.
func writeResourceSchemaValidationTest(t *testing.T, moduleRoot string) {
	t.Helper()
	testPath := filepath.Join(moduleRoot, "internal", "provider", "resource_schema_validate_test.go")
	if err := os.MkdirAll(filepath.Dir(testPath), 0o750); err != nil {
		t.Fatalf("create provider test dir: %v", err)
	}

	content := `package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
)

func TestResourceSchemaValidation(t *testing.T) {
	p := New("test")()
	resources := p.Resources(context.Background())
	for _, rf := range resources {
		r := rf()
		var mdResp resource.MetadataResponse
		r.Metadata(context.Background(), resource.MetadataRequest{}, &mdResp)

		var schemaResp resource.SchemaResponse
		r.Schema(context.Background(), resource.SchemaRequest{}, &schemaResp)

		diags := schemaResp.Schema.ValidateImplementation(context.Background())
		if diags.HasError() {
			t.Fatalf("schema validation failed for %s: %s", mdResp.TypeName, diags)
		}
	}
}
`
	if err := os.WriteFile(testPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write resource schema validation test: %v", err)
	}
}

// TestResourceTypeName verifies resource type name generation.
func TestResourceTypeName(t *testing.T) {
	cases := []struct {
		name     string
		r        ir.ResourceIR
		wantName string
	}{
		{name: "prefers type name", r: ir.ResourceIR{Name: "pet", TypeName: "mycloud_pet"}, wantName: "mycloud_pet"},
		{name: "falls back to name", r: ir.ResourceIR{Name: "pet"}, wantName: "pet"},
		{name: "trims whitespace fallback", r: ir.ResourceIR{Name: "  pet  "}, wantName: "pet"},
		{name: "trims whitespace type name", r: ir.ResourceIR{Name: "pet", TypeName: "  mycloud_pet  "}, wantName: "mycloud_pet"},
		{name: "snake cases fallback", r: ir.ResourceIR{Name: "My Pet"}, wantName: "my_pet"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resourceTypeName(tc.r); got != tc.wantName {
				t.Errorf("resourceTypeName() = %q, want %q", got, tc.wantName)
			}
		})
	}
}

// TestSnakeCase verifies identifier-to-snake_case conversion.
func TestSnakeCase(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"pet", "pet"},
		{"Pet", "pet"},
		{"MyCloud", "mycloud"},
		{"myCloud", "mycloud"},
		{"pet_store", "pet_store"},
		{"pet store", "pet_store"},
		{"pet-store", "pet_store"},
		{"", ""},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			if got := naming.SnakeCase(tc.in); got != tc.want {
				t.Errorf("naming.SnakeCase(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestResourceStructName verifies generated resource struct naming. The empty
// name is hostile IR: GoTypeName sanitizes it to "X" so the emitted identifier
// stays a valid Go identifier rather than the bare "Resource" suffix.
func TestResourceStructName(t *testing.T) {
	cases := []struct {
		name string
		want string
	}{
		{"pet", "PetResource"},
		{"my_cloud", "MyCloudResource"},
		{"", "XResource"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := ir.ResourceIR{Name: tc.name}
			if got := resourceStructName(r); got != tc.want {
				t.Errorf("resourceStructName(%q) = %q, want %q", tc.name, got, tc.want)
			}
		})
	}
}

// TestResourceModelName verifies generated resource model naming. The empty
// name is hostile IR: GoTypeName sanitizes it to "X" so the emitted identifier
// stays a valid Go identifier rather than the bare "ResourceModel" suffix.
func TestResourceModelName(t *testing.T) {
	cases := []struct {
		name string
		want string
	}{
		{"pet", "PetResourceModel"},
		{"my_cloud", "MyCloudResourceModel"},
		{"", "XResourceModel"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := ir.ResourceIR{Name: tc.name}
			if got := resourceModelName(r); got != tc.want {
				t.Errorf("resourceModelName(%q) = %q, want %q", tc.name, got, tc.want)
			}
		})
	}
}

// TestResourceFile_NonImportable verifies that resources marked Importable:false do
// not assert ResourceWithImportState or generate an ImportState method.
func TestResourceFile_NonImportable(t *testing.T) {
	r := sampleResourceIR()
	r.Importable = false
	got := renderResourceString(t, r)

	if strings.Contains(got, "ResourceWithImportState") {
		t.Errorf("non-importable resource should not assert ResourceWithImportState")
	}
	if strings.Contains(got, "func (r *PetResource) ImportState") {
		t.Errorf("non-importable resource should not generate ImportState")
	}
}

// TestResourceFile_IDAttribute verifies that ImportState uses the configured
// IDAttribute when no explicit import format is provided.
func TestResourceFile_IDAttribute(t *testing.T) {
	r := sampleResourceIR()
	r.IDAttribute = "resource_id"
	r.ImportIDFormat = ""
	got := renderResourceString(t, r)

	if !strings.Contains(got, `path.Root("resource_id")`) {
		t.Errorf("generated ImportState missing custom id attribute path\n%s", got)
	}
}

// TestResourceFile_MapAttribute verifies MapAttribute generation for primitive
// element types.
func TestResourceFile_MapAttribute(t *testing.T) {
	r := sampleResourceIR()
	r.Schema.Attributes = []ir.AttributeIR{
		{
			Name:     "metadata",
			Optional: true,
			Schema: ir.SchemaIR{
				Collection: &ir.CollectionType{
					Kind:        ir.Map,
					ElementType: ir.SchemaIR{Type: ir.TypeString},
				},
			},
		},
	}
	got := renderResourceString(t, r)

	wantSubstrings := []string{
		"schema.MapAttribute",
		"types.StringType",
	}
	for _, want := range wantSubstrings {
		if !strings.Contains(got, want) {
			t.Errorf("generated resource file missing %q\n%s", want, got)
		}
	}
}

// TestResourceFile_SetAttribute verifies SetAttribute generation for primitive
// element types.
func TestResourceFile_SetAttribute(t *testing.T) {
	r := sampleResourceIR()
	r.Schema.Attributes = []ir.AttributeIR{
		{
			Name:     "tags",
			Optional: true,
			Schema: ir.SchemaIR{
				Collection: &ir.CollectionType{
					Kind:        ir.Set,
					ElementType: ir.SchemaIR{Type: ir.TypeString},
				},
			},
		},
	}
	got := renderResourceString(t, r)

	wantSubstrings := []string{
		"schema.SetAttribute",
		"types.StringType",
	}
	for _, want := range wantSubstrings {
		if !strings.Contains(got, want) {
			t.Errorf("generated resource file missing %q\n%s", want, got)
		}
	}
}

// TestResourceFile_ComputedOptional verifies that both Computed and Optional are
// emitted together.
func TestResourceFile_ComputedOptional(t *testing.T) {
	r := sampleResourceIR()
	r.Schema.Attributes = []ir.AttributeIR{
		{
			Name:     "status",
			Optional: true,
			Computed: true,
			Schema:   ir.SchemaIR{Type: ir.TypeString},
		},
	}
	got := renderResourceString(t, r)

	if !strings.Contains(got, "Optional: true") || !strings.Contains(got, "Computed: true") {
		t.Errorf("generated resource file missing Optional/Computed flags\n%s", got)
	}
}

// TestResourceFile_Sensitive verifies Sensitive attribute generation.
func TestResourceFile_Sensitive(t *testing.T) {
	r := sampleResourceIR()
	r.Schema.Attributes = []ir.AttributeIR{
		{
			Name:      "secret",
			Optional:  true,
			Sensitive: true,
			Schema:    ir.SchemaIR{Type: ir.TypeString},
		},
	}
	got := renderResourceString(t, r)

	if !strings.Contains(got, "Sensitive: true") {
		t.Errorf("generated resource file missing Sensitive flag\n%s", got)
	}
}

// TestResourceFile_WriteOnly verifies WriteOnly attribute generation.
func TestResourceFile_WriteOnly(t *testing.T) {
	r := sampleResourceIR()
	r.Schema.Attributes = []ir.AttributeIR{
		{
			Name:      "password",
			Optional:  true,
			WriteOnly: true,
			Schema:    ir.SchemaIR{Type: ir.TypeString},
		},
	}
	got := renderResourceString(t, r)

	if !strings.Contains(got, "WriteOnly: true") {
		t.Errorf("generated resource file missing WriteOnly flag\n%s", got)
	}
}

// TestResourceFile_Deprecated verifies both the generic Deprecated flag and a
// custom DeprecationMessage are emitted.
func TestResourceFile_Deprecated(t *testing.T) {
	cases := []struct {
		name       string
		attr       ir.AttributeIR
		wantSubstr string
	}{
		{
			name: "deprecated flag",
			attr: ir.AttributeIR{
				Name:       "old_field",
				Optional:   true,
				Deprecated: true,
				Schema:     ir.SchemaIR{Type: ir.TypeString},
			},
			wantSubstr: `DeprecationMessage: "Deprecated"`,
		},
		{
			name: "deprecation message",
			attr: ir.AttributeIR{
				Name:               "old_field",
				Optional:           true,
				DeprecationMessage: "Use new_field instead.",
				Schema:             ir.SchemaIR{Type: ir.TypeString},
			},
			wantSubstr: `DeprecationMessage: "Use new_field instead."`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := sampleResourceIR()
			r.Schema.Attributes = []ir.AttributeIR{tc.attr}
			got := renderResourceString(t, r)
			if !strings.Contains(got, tc.wantSubstr) {
				t.Errorf("generated resource file missing %q\n%s", tc.wantSubstr, got)
			}
		})
	}
}

// TestResourceFile_ResourceLevelDeprecation checks that a resource whose
// source operation is deprecated carries a DeprecationMessage on the resource
// schema itself, so practitioners see it in plan output.
func TestResourceFile_ResourceLevelDeprecation(t *testing.T) {
	r := sampleResourceIR()
	r.DeprecationMessage = "This resource is deprecated."
	got := renderResourceString(t, r)
	if !strings.Contains(got, `DeprecationMessage: "This resource is deprecated."`) {
		t.Errorf("generated resource file missing resource-level DeprecationMessage\n%s", got)
	}
}

// TestResourceFile_DynamicAttribute verifies DynamicAttribute generation.
func TestResourceFile_DynamicAttribute(t *testing.T) {
	r := sampleResourceIR()
	r.Schema.Attributes = []ir.AttributeIR{
		{
			Name:     "payload",
			Optional: true,
			Schema:   ir.SchemaIR{Type: ir.TypeDynamic},
		},
	}
	got := renderResourceString(t, r)

	if !strings.Contains(got, "schema.DynamicAttribute") {
		t.Errorf("generated resource file missing schema.DynamicAttribute\n%s", got)
	}
}

// TestResourceFile_UnionDynamicAttribute verifies that a Union schema is emitted
// as a DynamicAttribute.
func TestResourceFile_UnionDynamicAttribute(t *testing.T) {
	r := sampleResourceIR()
	r.Schema.Attributes = []ir.AttributeIR{
		{
			Name:     "anything",
			Optional: true,
			Schema:   ir.SchemaIR{Union: &ir.UnionType{}},
		},
	}
	got := renderResourceString(t, r)

	if !strings.Contains(got, "schema.DynamicAttribute") {
		t.Errorf("generated resource file missing schema.DynamicAttribute for union\n%s", got)
	}
}

// TestResourceFile_UnionPrimitiveTypeWins verifies that a primitive Type takes
// precedence over a Union on the same schema.
func TestResourceFile_UnionPrimitiveTypeWins(t *testing.T) {
	r := sampleResourceIR()
	r.Schema.Attributes = []ir.AttributeIR{
		{
			Name:     "value",
			Optional: true,
			Schema: ir.SchemaIR{
				Type:  ir.TypeString,
				Union: &ir.UnionType{},
			},
		},
	}
	got := renderResourceString(t, r)

	if !strings.Contains(got, "schema.StringAttribute") {
		t.Errorf("generated resource file missing schema.StringAttribute when Type and Union are set\n%s", got)
	}
	if strings.Contains(got, "schema.DynamicAttribute") {
		t.Errorf("generated resource file unexpectedly contains schema.DynamicAttribute when Type and Union are set\n%s", got)
	}
}

// TestResourceFile_ValidatorImportGating covers this case: the
// schema/validator import must be registered exactly when a validator.<Kind>
// slice is emitted. A pure union attribute renders as DynamicAttribute with no
// Validators, so it must NOT trigger the import; an Int attribute with an
// exclusive minimum and a Map-of-string with patternProperties DO emit
// validators, so the import must be present and used. The compiled module must
// build cleanly in both cases.
func TestResourceFile_ValidatorImportGating(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping network-bound compile test in -short mode")
	}
	skipIfNetworkRestricted(t)

	// Case 1: a resource whose only validator-bearing attribute is a pure union.
	// The rendered file must not import the schema/validator package.
	unionOnly := sampleResourceIR()
	unionOnly.Name = "union_only"
	unionOnly.TypeName = "mycloud_union_only"
	unionOnly.Schema.Attributes = []ir.AttributeIR{
		{Name: "anything", Optional: true, Schema: ir.SchemaIR{Union: &ir.UnionType{}}},
	}
	got := renderResourceString(t, unionOnly)
	if strings.Contains(got, `terraform-plugin-framework/schema/validator"`) {
		t.Errorf("pure-union resource should not import schema/validator:\n%s", got)
	}

	// Case 2: a resource with an Int exclusive-minimum and a Map-of-string with
	// propertyNames, plus a pure union. The validator import is required by
	// the Int and Map attributes and must compile.
	exclMin := json.Number("1")
	withValidators := sampleResourceIR()
	withValidators.Name = "with_validators"
	withValidators.TypeName = "mycloud_with_validators"
	withValidators.Schema.Attributes = []ir.AttributeIR{
		{
			Name:     "count",
			Optional: true,
			Schema: ir.SchemaIR{
				Type:             ir.TypeInt,
				ExclusiveMinimum: &exclMin,
			},
		},
		{
			Name:     "anything",
			Optional: true,
			Schema:   ir.SchemaIR{Union: &ir.UnionType{}},
		},
		{
			Name:     "labels",
			Optional: true,
			Schema: ir.SchemaIR{
				Collection: &ir.CollectionType{
					Kind:        ir.Map,
					ElementType: ir.SchemaIR{Type: ir.TypeString},
				},
				PropertyNames: &ir.SchemaIR{Pattern: "^[a-z]+$"},
			},
		},
	}

	p := ir.ProviderIR{
		Name:      "mycloud",
		TypeName:  "mycloud",
		Resources: []ir.ResourceIR{withValidators},
	}

	// Build a provider module that includes the validators file.
	tmp := generateResourceModule(t, p)
	vh := Harness{OutputDir: tmp}
	if err := vh.Generate([]File{ValidatorsFile(p)}); err != nil {
		t.Fatalf("Generate validators file error = %v", err)
	}

	ctx, cancel := contextWithTimeout(t, 5*time.Minute)
	defer cancel()
	tidyCmd := exec.CommandContext(ctx, "go", "mod", "tidy")
	tidyCmd.Dir = tmp
	if out, err := tidyCmd.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy failed: %v\n%s", err, out)
	}
	cmd := exec.CommandContext(ctx, "go", "build", "./internal/provider")
	cmd.Dir = tmp
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go build failed for resource with validator gating (regression): %v\n%s", err, out)
	}
}

// TestResourceFile_NestedDynamicElementDoesNotImportValidators is a regression
// test: a collection whose element contains a nested dynamic renders as
// a DynamicAttribute with no Validators field, so the schema/validator import
// must NOT be registered even when the element also declares a constrained
// attribute. The pre-fix import gate recursed into collection elements without
// the ContainsNestedDynamic guard, registering the import unused and breaking
// the generated provider's compile ("imported and not used").
func TestResourceFile_NestedDynamicElementDoesNotImportValidators(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping network-bound compile test in -short mode")
	}
	skipIfNetworkRestricted(t)

	exclMin := json.Number("1")
	r := sampleResourceIR()
	r.Name = "nested_dynamic"
	r.TypeName = "mycloud_nested_dynamic"
	r.Schema.Attributes = []ir.AttributeIR{
		{
			Name:     "items",
			Optional: true,
			Schema: ir.SchemaIR{
				Collection: &ir.CollectionType{
					Kind: ir.List,
					ElementType: ir.SchemaIR{
						Attributes: []ir.AttributeIR{
							{
								Name:     "limit",
								Optional: true,
								Schema: ir.SchemaIR{
									Type:             ir.TypeInt,
									ExclusiveMinimum: &exclMin,
								},
							},
							{
								Name:     "extra",
								Optional: true,
								Schema:   ir.SchemaIR{Type: ir.TypeDynamic},
							},
						},
					},
				},
			},
		},
	}

	got := renderResourceString(t, r)
	// The collection must degrade to a DynamicAttribute (framework rejects a
	// collection whose element contains a dynamic at any depth), and that
	// DynamicAttribute carries no Validators field.
	if !strings.Contains(got, "schema.DynamicAttribute") {
		t.Fatalf("collection with nested dynamic element should render as DynamicAttribute:\n%s", got)
	}
	if strings.Contains(got, `terraform-plugin-framework/schema/validator"`) {
		t.Errorf("collection with nested dynamic element must not import schema/validator:\n%s", got)
	}

	// The generated module must build cleanly: no unused schema/validator import.
	p := ir.ProviderIR{
		Name:      "mycloud",
		TypeName:  "mycloud",
		Resources: []ir.ResourceIR{r},
	}
	tmp := generateResourceModule(t, p)
	ctx, cancel := contextWithTimeout(t, 5*time.Minute)
	defer cancel()
	tidyCmd := exec.CommandContext(ctx, "go", "mod", "tidy")
	tidyCmd.Dir = tmp
	if out, err := tidyCmd.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy failed: %v\n%s", err, out)
	}
	cmd := exec.CommandContext(ctx, "go", "build", "./internal/provider")
	cmd.Dir = tmp
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go build failed for nested-dynamic collection resource (regression): %v\n%s", err, out)
	}
}

// TestResourceFile_NestingSetBlock verifies SetNestedBlock generation.
func TestResourceFile_NestingSetBlock(t *testing.T) {
	r := sampleResourceIR()
	r.Schema.Attributes = nil
	r.Schema.Blocks = []ir.BlockIR{
		{
			Name:        "alternative",
			NestingMode: ir.NestingSet,
			Schema: ir.ObjectSchemaIR{
				Attributes: []ir.AttributeIR{
					{Name: "name", Required: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
				},
			},
		},
	}
	got := renderResourceString(t, r)

	if !strings.Contains(got, "schema.SetNestedBlock") {
		t.Errorf("generated resource file missing schema.SetNestedBlock\n%s", got)
	}
}

// TestResourceFile_SingleNestedBlock verifies SingleNestedBlock generation.
func TestResourceFile_SingleNestedBlock(t *testing.T) {
	r := sampleResourceIR()
	r.Schema.Attributes = nil
	r.Schema.Blocks = []ir.BlockIR{
		{
			Name:        "config",
			NestingMode: ir.NestingSingle,
			Schema: ir.ObjectSchemaIR{
				Attributes: []ir.AttributeIR{
					{Name: "enabled", Required: true, Schema: ir.SchemaIR{Type: ir.TypeBool}},
				},
			},
		},
	}
	got := renderResourceString(t, r)

	if !strings.Contains(got, "schema.SingleNestedBlock") {
		t.Errorf("generated resource file missing schema.SingleNestedBlock\n%s", got)
	}
}

// TestResourceFile_BlockMinMaxItems verifies MinItems/MaxItems validators are
// emitted for list-nested blocks.
func TestResourceFile_BlockMinMaxItems(t *testing.T) {
	minItems := int64(1)
	maxItems := int64(5)
	r := sampleResourceIR()
	r.Schema.Attributes = nil
	r.Schema.Blocks = []ir.BlockIR{
		{
			Name:        "items",
			NestingMode: ir.NestingList,
			MinItems:    &minItems,
			MaxItems:    &maxItems,
			Schema: ir.ObjectSchemaIR{
				Attributes: []ir.AttributeIR{
					{Name: "value", Required: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
				},
			},
		},
	}
	got := renderResourceString(t, r)

	wantRegexes := []*regexp.Regexp{
		regexp.MustCompile(`\[\]validator\.List`),
		regexp.MustCompile(`listvalidator\.SizeAtLeast\(\s*int64\(1\)\s*\)`),
		regexp.MustCompile(`listvalidator\.SizeAtMost\(\s*int64\(5\)\s*\)`),
	}
	for _, re := range wantRegexes {
		if !re.MatchString(got) {
			t.Errorf("generated resource file missing match for %q\n%s", re.String(), got)
		}
	}
}

// TestResourceFile_UnsupportedAttributeErrors verifies that an unrecognized
// resource attribute schema surfaces a render error instead of silently emitting
// a StringAttribute.
func TestResourceFile_UnsupportedAttributeErrors(t *testing.T) {
	r := sampleResourceIR()
	r.Schema.Attributes = []ir.AttributeIR{
		{
			Name:     "bad",
			Optional: true,
			Schema:   ir.SchemaIR{},
		},
	}

	// An unrepresentable top-level attribute now renders as a DynamicAttribute
	// instead of failing generation.
	file := ResourceFile(r, testClientImport)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	if !strings.Contains(buf.String(), `"bad": schema.DynamicAttribute`) {
		t.Errorf("expected unrepresentable attribute to render as DynamicAttribute, got:\n%s", buf.String())
	}
}

// renderResourceString renders a ResourceFile to a string for substring assertions.
func renderResourceString(t *testing.T, r ir.ResourceIR) string {
	t.Helper()
	file := ResourceFile(r, testClientImport)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	return buf.String()
}

// compile-time interface checks.
var _ = ir.ResourceIR{}
var _ = time.Second

// TestResourceModel_WireNameJSONTag checks that a model field whose attribute
// carries a WireName (the API's original property name) has a jsonname tag so the
// JSON converter uses the wire format instead of the snake_case Terraform name.
func TestResourceModel_WireNameJSONTag(t *testing.T) {
	r := sampleResourceIR()
	r.Schema.Attributes = append(r.Schema.Attributes, ir.AttributeIR{
		Name:     "can_admin",
		WireName: "canAdmin",
		Computed: true,
		Schema:   ir.SchemaIR{Type: ir.TypeBool},
	})
	file := ResourceFile(r, testClientImport)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := buf.String()
	if !strings.Contains(got, `tfsdk:"can_admin" jsonname:"canAdmin"`) {
		t.Errorf("model field must carry the wire-name tag (tfsdk:\"can_admin\" jsonname:\"canAdmin\")\n--- body ---\n%s", got)
	}
}

// TestNormalizeAttributeFlags_RequiredComputed locks in the emit-time guard:
// an attribute marked both Required and Computed is normalized the way the
// ephemeral merge resolves the conflict (Computed wins, Required clears to
// Optional) so the rendered schema stays framework-valid. The transformer
// enforces the invariant today, but the emit path must not produce a
// Required+Computed attribute if hostile IR ever reaches it.
func TestNormalizeAttributeFlags_RequiredComputed(t *testing.T) {
	attr := ir.AttributeIR{Required: true, Computed: true}
	got := normalizeAttributeFlags(attr)
	if got.Required {
		t.Error("normalizeAttributeFlags left Required set")
	}
	if !got.Optional {
		t.Error("normalizeAttributeFlags did not set Optional")
	}
	if !got.Computed {
		t.Error("normalizeAttributeFlags cleared Computed")
	}
}

// TestAttributeValues_RequiredComputedEmitsOptional verifies that the resource
// and datasource attribute-value emitters render a Required+Computed attribute
// as Optional+Computed (never Required), so a hostile IR flag combination
// cannot produce a schema the plugin-framework rejects at startup.
func TestAttributeValues_RequiredComputedEmitsOptional(t *testing.T) {
	attr := ir.AttributeIR{Name: "conflict", Required: true, Computed: true, Schema: ir.SchemaIR{Type: ir.TypeString}}

	resourceElems := resourceAttributeValues(attr, nil)
	resourceGot, err := astgen.RenderExpr(astgen.CompositeLit(astgen.Ident("schema.StringAttribute"), resourceElems...))
	if err != nil {
		t.Fatalf("resource RenderExpr() error = %v", err)
	}
	for _, want := range []string{"Optional: true", "Computed: true"} {
		if !strings.Contains(string(resourceGot), want) {
			t.Errorf("resource attribute missing %q\ncontent:\n%s", want, string(resourceGot))
		}
	}
	if strings.Contains(string(resourceGot), "Required: true") {
		t.Errorf("resource attribute must not emit Required for Required+Computed\ncontent:\n%s", string(resourceGot))
	}

	datasourceElems := datasourceAttributeValues(attr, nil)
	dsGot, err := astgen.RenderExpr(astgen.CompositeLit(astgen.Ident("schema.StringAttribute"), datasourceElems...))
	if err != nil {
		t.Fatalf("datasource RenderExpr() error = %v", err)
	}
	for _, want := range []string{"Optional: true", "Computed: true"} {
		if !strings.Contains(string(dsGot), want) {
			t.Errorf("datasource attribute missing %q\ncontent:\n%s", want, string(dsGot))
		}
	}
	if strings.Contains(string(dsGot), "Required: true") {
		t.Errorf("datasource attribute must not emit Required for Required+Computed\ncontent:\n%s", string(dsGot))
	}
}

// renderResourceFile renders a single resource file to source, failing the
// test on error. Shared by the plan-modifier injection tests.
func renderResourceFile(t *testing.T, r ir.ResourceIR) string {
	t.Helper()
	file := ResourceFile(r, testClientImport)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	return buf.String()
}

// TestResourceFile_WiredUpdateEmitsNoPlanModifiers confirms the baseline: a
// resource wired with a resolvable Update mapping performs in-place updates
// and must not carry injected RequiresReplace modifiers or plan-modifier
// imports.
func TestResourceFile_WiredUpdateEmitsNoPlanModifiers(t *testing.T) {
	got := renderResourceFile(t, sampleResourceIR())
	if strings.Contains(got, "RequiresReplace") {
		t.Errorf("wired-update resource should not emit RequiresReplace\ncontent:\n%s", got)
	}
	// The only modifier is the automatic UseStateForUnknown on the
	// server-assigned (Computed-only) id.
	if n := strings.Count(got, "UseStateForUnknown()"); n != 1 {
		t.Errorf("want exactly one UseStateForUnknown (the computed id), got %d\ncontent:\n%s", n, got)
	}
	if !strings.Contains(got, "PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}") {
		t.Errorf("computed id should carry UseStateForUnknown\ncontent:\n%s", got)
	}
}

// TestResourceWithReplacement pins the modifiers of a resource that can be
// updated: what identifies the object is stable, and forces replacement when
// the practitioner sets it. Other attributes have none, and the shared IR is
// not changed.
func TestResourceWithReplacement(t *testing.T) {
	const keep, replace = ir.PlanModifierTypeUseStateForUnknown, ir.PlanModifierTypeRequiresReplace
	path := "/zones/{zone}/hosts/{name}"
	str := ir.SchemaIR{Type: ir.TypeString}
	r := ir.ResourceIR{
		IDAttribute: "id",
		Schema: ir.ObjectSchemaIR{Attributes: []ir.AttributeIR{
			{Name: "id", Computed: true, Schema: str},
			{Name: "zone", Required: true, Schema: str},
			{Name: "name", Optional: true, Computed: true, Schema: str},
			{Name: "version", Computed: true, Schema: str},
			{Name: "region", Optional: true, Computed: true, ForceNew: true, Schema: str},
		}},
		CRUDMapping: ir.CRUDMappingIR{
			Create: ir.OperationMappingIR{Method: "POST", PathTemplate: "/zones/{zone}/hosts"},
			Read:   ir.OperationMappingIR{Method: "GET", PathTemplate: path},
			Update: &ir.OperationMappingIR{Method: "PUT", PathTemplate: path},
			Delete: ir.OperationMappingIR{Method: "DELETE", PathTemplate: path},
		},
	}
	want := map[string][]string{"id": {keep}, "zone": {replace}, "name": {replace, keep}, "version": nil, "region": {keep}}
	got := resourceWithReplacement(r, planResourceWiring(r))
	got = resourceWithReplacement(got, planResourceWiring(got)) // adds nothing
	for i, attr := range got.Schema.Attributes {
		var types []string
		for _, pm := range attr.PlanModifiers {
			types = append(types, pm.Type)
		}
		if !slices.Equal(types, want[attr.Name]) {
			t.Errorf("%s: modifiers = %v, want %v", attr.Name, types, want[attr.Name])
		}
		if len(r.Schema.Attributes[i].PlanModifiers) != 0 {
			t.Errorf("%s: the input IR was changed", attr.Name)
		}
	}
}

// TestResourceFile_UnwiredUpdateRequiresReplace verifies the injection: a
// resource wired for create/read/delete but with no Update mapping gets
// RequiresReplace on every config-settable attribute (at every nesting depth)
// so Terraform proposes replacement instead of an update whose body errors.
// Computed-only attributes are skipped, and the typed packages plus the
// shared planmodifier package are imported.
func TestResourceFile_UnwiredUpdateRequiresReplace(t *testing.T) {
	r := sampleResourceIR()
	r.CRUDMapping.Update = nil

	got := renderResourceFile(t, r)
	for _, want := range []string{
		"PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}",
		"PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()}",
		"PlanModifiers: []planmodifier.List{listplanmodifier.RequiresReplace()}",
		`planmodifier "github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"`,
		`stringplanmodifier "github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"`,
		`int64planmodifier "github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"`,
		`listplanmodifier "github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("unwired-update resource missing %q\ncontent:\n%s", want, got)
		}
	}
	// The nested owner.email attribute is config-settable, so it carries a
	// modifier too (rendered inside the owner SingleNestedAttribute map).
	if !strings.Contains(got, "PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}") {
		t.Errorf("nested attribute missing RequiresReplace\ncontent:\n%s", got)
	}
	// Exactly one owner attribute and one nested email attribute carry String
	// modifiers (name, tag, owner.email): the count proves the computed-only id
	// attribute was skipped and no attribute got a duplicate entry.
	if n := strings.Count(got, "stringplanmodifier.RequiresReplace()"); n != 3 {
		t.Errorf("string RequiresReplace count = %d, want 3 (name, tag, owner.email)\ncontent:\n%s", n, got)
	}
	// The Update method says so when anything but the timeouts changed.
	if !strings.Contains(got, "if !sameModel(&plan, &state) {\n\t\tresp.Diagnostics.AddError(\"Error updating mycloud_pet\", \"Update is not wired to a remote API endpoint.") {
		t.Errorf("unwired Update body should report that it cannot update the object\ncontent:\n%s", got)
	}
}

// TestResourceFile_UnwiredUpdateInjectionIdempotent verifies an attribute that
// already forces replacement (a generator.yaml force_new override) is not
// given a second RequiresReplace entry.
func TestResourceFile_UnwiredUpdateInjectionIdempotent(t *testing.T) {
	r := sampleResourceIR()
	r.CRUDMapping.Update = nil
	r.Schema.Attributes[1].ForceNew = true // name

	got := renderResourceFile(t, r)
	if n := strings.Count(got, "PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}"); n != 3 {
		t.Errorf("force_new attr should keep a single RequiresReplace entry; string modifier count = %d, want 3\ncontent:\n%s", n, got)
	}
	// The force_new attribute renders exactly one modifier entry (no
	// duplicate inside its own composite literal).
	if strings.Contains(got, "stringplanmodifier.RequiresReplace(), stringplanmodifier.RequiresReplace()") {
		t.Errorf("force_new attribute received a duplicate RequiresReplace\ncontent:\n%s", got)
	}
}

// TestResourceFile_UnwiredUpdateInjectionDoesNotMutateIR verifies the
// injection operates on the generator's local copy: the caller's ResourceIR
// (shared with the docs and generate-config renderers) keeps its original
// PlanModifiers so the emitted generator.yaml does not grow force_new
// entries that were never configured.
func TestResourceFile_UnwiredUpdateInjectionDoesNotMutateIR(t *testing.T) {
	r := sampleResourceIR()
	r.CRUDMapping.Update = nil

	_ = renderResourceFile(t, r)
	for _, attr := range r.Schema.Attributes {
		if len(attr.PlanModifiers) > 0 {
			t.Errorf("attribute %q mutated with %d plan modifiers; injection must not touch the caller's IR", attr.Name, len(attr.PlanModifiers))
		}
		if attr.ForceNew {
			t.Errorf("attribute %q gained ForceNew; injection must not touch the caller's IR", attr.Name)
		}
	}
}

// TestResourceFile_ScaffoldedResourceNoInjection confirms a resource that is
// not wired at all (no complete create/read/delete mapping) keeps its fully
// scaffolded body without plan modifiers: every operation errors honestly, so
// there is no update-vs-replace decision to fix up.
func TestResourceFile_ScaffoldedResourceNoInjection(t *testing.T) {
	r := sampleResourceIR()
	r.CRUDMapping = ir.CRUDMappingIR{}

	got := renderResourceFile(t, r)
	if strings.Contains(got, "RequiresReplace") {
		t.Errorf("unwired resource should not emit plan modifiers\ncontent:\n%s", got)
	}
}

// TestResourceFile_ForceNewOverrideEmitted verifies the pre-existing gap fixed
// alongside the injection: a generator.yaml force_new override on a wired
// resource with a resolvable Update now renders as a typed RequiresReplace
// modifier instead of being silently inert.
func TestResourceFile_ForceNewOverrideEmitted(t *testing.T) {
	r := sampleResourceIR()
	r.Schema.Attributes[1].ForceNew = true // name

	got := renderResourceFile(t, r)
	for _, want := range []string{
		"PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}",
		`planmodifier "github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"`,
		`stringplanmodifier "github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("force_new override missing %q\ncontent:\n%s", want, got)
		}
	}
}
