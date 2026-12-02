package generator

import (
	"bytes"
	"go/format"
	"go/token"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// listDataSourceIR returns a wired list data source whose Read response is a
// top-level JSON array of pets, with a `limit` query input and no
// pagination. It exercises the list data source wiring: the
// generator fetches pages via client.ListAllPages and exposes the accumulated
// array as the Computed `items` List attribute.
func listDataSourceIR() ir.DataSourceIR {
	return ir.DataSourceIR{
		Name:     "pets",
		TypeName: "mycloud_pets",
		Schema: ir.ObjectSchemaIR{
			Attributes: []ir.AttributeIR{
				{
					Name:     "limit",
					Optional: true,
					Schema:   ir.SchemaIR{Type: ir.TypeInt},
				},
				{
					Name:     "items",
					Computed: true,
					Schema: ir.SchemaIR{
						Collection: &ir.CollectionType{
							Kind:        ir.List,
							ElementType: ir.SchemaIR{Type: ir.TypeString},
						},
					},
				},
			},
		},
		ReadMapping: ir.OperationMappingIR{
			Method:       "GET",
			PathTemplate: "/pets",
			SuccessCodes: []int{200},
			QueryParams: []ir.ParamIR{
				{Name: "limit", In: "query", Schema: ir.SchemaIR{Type: ir.TypeInt}},
			},
		},
		IsList: true,
	}
}

// sampleProviderWithDataSourceIR returns a minimal provider that configures an
// API client onto its data sources, so a wired list data source compiles inside
// a generated module.
func sampleProviderWithDataSourceIR(ds ir.DataSourceIR) ir.ProviderIR {
	return ir.ProviderIR{
		Name:     "mycloud",
		TypeName: "mycloud",
		ClientIR: ir.ClientIR{
			BaseURL: "https://api.mycloud.example.com/v1",
		},
		ConfigSchema: ir.ObjectSchemaIR{
			Attributes: []ir.AttributeIR{
				{Name: "api_key", Required: true, Sensitive: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
			},
		},
		DataSources: []ir.DataSourceIR{ds},
	}
}

// dataSourceModuleFiles assembles the generated files for a compilable module
// containing the provider, its data sources, the generated client package, and
// (when a data source is wired) the JSON conversion helpers the wired Read
// bodies call.
func dataSourceModuleFiles(t *testing.T, p ir.ProviderIR, cfg BuildConfig) []File {
	t.Helper()
	clientImport := cfg.modulePath() + "/internal/client"
	pf, err := ProviderFileWithClient(p, clientImport)
	if err != nil {
		t.Fatalf("ProviderFileWithClient() error = %v", err)
	}
	files := append(BuildFiles(cfg), pf)
	files = append(files, DataSourceFiles(p.DataSources, clientImport)...)
	files = append(files, ClientFiles(p)...)
	if AnyDataSourceWired(p.DataSources) {
		files = append(files, JSONConvertFiles(&p)...)
	}
	for _, helper := range usedHelperFiles(p) {
		files = append(files, helper.file())
	}
	return files
}

// generateWiredDataSourceModule writes the generated module for a provider with
// wired data sources into a temporary directory and returns the module root.
func generateWiredDataSourceModule(t *testing.T, p ir.ProviderIR) string {
	t.Helper()
	tmp := t.TempDir()
	cfg := BuildConfig{ProviderName: p.Name, Namespace: p.Name}
	h := Harness{OutputDir: tmp}
	if err := h.Generate(dataSourceModuleFiles(t, p, cfg)); err != nil {
		t.Fatalf("Generate() error = %v", err)
	}
	return tmp
}

// TestWiredListDataSource_None_Render asserts the generated list Read body
// fetches a single page (pagination disabled) via client.ListAllPages, encodes
// the query parameter into url.Values, decodes each page into []any, and applies the accumulated items to the model.
func TestWiredListDataSource_None_Render(t *testing.T) {
	ds := listDataSourceIR() // no pagination → single page

	file := DataSourceFile(ds, testClientImport)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := buf.String()

	for _, want := range []string{
		`params := url.Values{}`,
		// Optional query parameters are gated on a non-null value so an unset
		// parameter is omitted rather than sent as the zero value.
		`if !config.Limit.IsNull() {`,
		`params.Set("limit", strconv.FormatInt(config.Limit.ValueInt64(), 10))`,
		// The newRequest closure builds the request through the generated client.
		`return d.client.NewRequest(ctx, http.MethodGet, reqPath, nil)`,
		`d.client.ListAllPages(ctx, params, newRequest, client.Pagination{Style: client.PaginationStyleNone})`,
		// Accumulation wraps the array as {"items": items} for the model.
		`items := []any{}`,
		`pageItems := []any{}`,
		// Pages decode with a json.Decoder + UseNumber so numeric item fields
		// arrive as json.Number (not float64); applyJSONToModel rejects float64
		// for Int64/Number attributes, which would break list reads against any
		// API whose items carry a number. Regression guard for the list-decode
		// UseNumber fix.
		`dec := json.NewDecoder(bytes.NewReader(page))`,
		`dec.UseNumber()`,
		`dec.Decode(&pageItems)`,
		`items = append(items, pageItems...)`,
		`applyJSONToModel(&config, map[string]any{"items": items})`,
		`resp.State.Set(ctx, &config)`,
		// No scaffold marker: the data source is wired.
		`is not wired to a remote API endpoint`,
	} {
		if want == `is not wired to a remote API endpoint` {
			if strings.Contains(got, want) {
				t.Errorf("wired list data source must not carry scaffold marker, but contains %q\n--- body ---\n%s", want, got)
			}
			continue
		}
		if !strings.Contains(got, want) {
			t.Errorf("generated list body missing %q\n--- body ---\n%s", want, got)
		}
	}
	// Regression guard: the list path must not decode pages with json.Unmarshal,
	// which turns every JSON number into float64 and breaks numeric attributes.
	if strings.Contains(got, "json.Unmarshal(page") {
		t.Errorf("generated list body must decode pages with UseNumber, but contains json.Unmarshal(page)\n--- body ---\n%s", got)
	}
}

// TestPaginationLiteral checks the settings each pagination style passes to the
// generated client. How the client uses them is tested by running it.
func TestPaginationLiteral(t *testing.T) {
	zero := 0
	tests := []struct {
		name     string
		in       *ir.PaginationIR
		envelope string
		want     string
	}{
		{"none", nil, "data", `client.Pagination{Style: client.PaginationStyleNone, ItemsField: "data"}`},
		{"offset defaults", &ir.PaginationIR{Style: ir.PaginationStyleOffset}, "",
			`client.Pagination{Style: client.PaginationStyleOffset, PageParam: "page", PageStart: 1}`},
		{"item offset", &ir.PaginationIR{Style: ir.PaginationStyleOffset, PageParam: "skip", PageUnit: ir.PageUnitItem, PageParamGuessed: true, TotalCountHeader: "X-Total"}, "data",
			`client.Pagination{Style: client.PaginationStyleOffset, ItemsField: "data", PageParam: "skip", PageStart: 0, CountItems: true, PageParamGuessed: true, TotalCountHeader: "X-Total"}`},
		{"page size", &ir.PaginationIR{Style: ir.PaginationStyleOffset, PageStart: &zero, PerPageParam: "size", PageSize: 50}, "",
			`client.Pagination{Style: client.PaginationStyleOffset, PageParam: "page", PageStart: 0, PerPageParam: "size", PageSize: 50}`},
		{"cursor", &ir.PaginationIR{Style: ir.PaginationStyleCursor, CursorField: "meta.next", CursorParam: "cursor"}, "data",
			`client.Pagination{Style: client.PaginationStyleCursor, ItemsField: "data", CursorField: "meta.next", CursorParam: "cursor"}`},
		{"link header", &ir.PaginationIR{Style: ir.PaginationStyleLinkHeader}, "",
			`client.Pagination{Style: client.PaginationStyleLinkHeader, NextLinkRel: "next"}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := format.Node(&buf, token.NewFileSet(), paginationLiteral(tc.in, tc.envelope)); err != nil {
				t.Fatal(err)
			}
			if got := buf.String(); got != tc.want {
				t.Errorf("got  %s\nwant %s", got, tc.want)
			}
		})
	}
}

// TestWiredListDataSource_None_Compiles generates a full provider module with a
// single-page list data source and compiles it.
func TestWiredListDataSource_None_Compiles(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping network-bound compile test in -short mode")
	}
	p := sampleProviderWithDataSourceIR(listDataSourceIR())
	tmp := generateWiredDataSourceModule(t, p)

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
		t.Fatalf("go build ./... failed for list data source (none): %v\n%s", err, out)
	}
}

// TestPlanDataSourceWiring_List verifies the wiring plan for a list data source:
// it is wired, marked as a list, and requires net/url.
func TestPlanDataSourceWiring_List(t *testing.T) {
	t.Run("none style int param", func(t *testing.T) {
		ds := listDataSourceIR()
		plan := planDataSourceWiring(ds)
		if !plan.wired {
			t.Fatalf("plan.wired = false, want true")
		}
		if !plan.list {
			t.Fatalf("plan.list = false, want true")
		}
		if !plan.needsURL() {
			t.Fatalf("needsURL() = false, want true")
		}
		// limit is an int query parameter rendered via strconv.
		if !plan.read.needsStrconv() {
			t.Fatalf("needsStrconv() = false, want true")
		}
		// No path placeholders, so strings.ReplaceAll is never referenced.
		if len(plan.read.subs) != 0 {
			t.Fatalf("plan.read.subs = %v, want no path placeholders", plan.read.subs)
		}
	})
}

// singlePageDataSourceIR returns a wired single-object data source (not a list
// data source) whose Read endpoint carries a `page` query parameter mapped to a
// `page` schema attribute, plus a Computed `name` output attribute. It mirrors the
// Gigamon load_all_* shape: an envelope/single-object response from a paginated
// endpoint, where the data source returns one page only.
func singlePageDataSourceIR() ir.DataSourceIR {
	return ir.DataSourceIR{
		Name:     "roles",
		TypeName: "mycloud_roles",
		Schema: ir.ObjectSchemaIR{
			Attributes: []ir.AttributeIR{
				{Name: "page", Optional: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
				{Name: "name", Computed: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
			},
		},
		ReadMapping: ir.OperationMappingIR{
			Method:       "GET",
			PathTemplate: "/roles",
			SuccessCodes: []int{200},
			QueryParams: []ir.ParamIR{
				{Name: "page", In: "query", Schema: ir.SchemaIR{Type: ir.TypeString}},
			},
		},
	}
}

// TestWiredDataSource_SinglePageWarning_Render asserts that a single-object
// data source whose endpoint carries a pagination query parameter emits a
// non-fatal AddWarning when that argument is unset, so the single-page
// limitation is surfaced rather than silently truncating a paginated endpoint.
func TestWiredDataSource_SinglePageWarning_Render(t *testing.T) {
	ds := singlePageDataSourceIR()

	file := DataSourceFile(ds, testClientImport)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := buf.String()

	// The warning is gated on the page argument being null (unset) so a
	// practitioner who explicitly selects a page is not warned.
	if !strings.Contains(got, "if config.Page.IsNull() {") {
		t.Errorf("expected single-page warning gated on config.Page.IsNull(), missing in body:\n%s", got)
	}
	if !strings.Contains(got, "AddWarning") {
		t.Errorf("expected AddWarning for single-page paginated data source, missing in body:\n%s", got)
	}
	if !strings.Contains(got, "Single-page result") {
		t.Errorf("expected 'Single-page result' warning summary, missing in body:\n%s", got)
	}
	if !strings.Contains(got, `\"page\"`) {
		t.Errorf("expected warning to name the page argument, missing in body:\n%s", got)
	}
}

// TestWiredDataSource_NoPaginationParamNoWarning asserts that a single-object
// data source whose endpoint has no pagination query parameter does NOT emit the
// single-page warning (there is no pagination to truncate).
func TestWiredDataSource_NoPaginationParamNoWarning(t *testing.T) {
	ds := singlePageDataSourceIR()
	// Replace the page query param with a non-pagination filter param.
	ds.ReadMapping.QueryParams[0] = ir.ParamIR{Name: "filter", In: "query", Schema: ir.SchemaIR{Type: ir.TypeString}}
	// Keep the schema attribute named for the filter so wiring stays valid.
	ds.Schema.Attributes[0] = ir.AttributeIR{Name: "filter", Optional: true, Schema: ir.SchemaIR{Type: ir.TypeString}}

	file := DataSourceFile(ds, testClientImport)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := buf.String()

	if strings.Contains(got, "Single-page result") {
		t.Errorf("non-paginated data source must not emit the single-page warning, but it did:\n%s", got)
	}
}

// arrayQueryDataSourceIR returns a wired single-object data source whose Read
// endpoint carries an `expand` array query parameter modeled as a List of
// strings (transformer.paramSchemaIR for an OpenAPI `type: array, items: string`
// query parameter), plus a Computed `name` output attribute. It exercises the
// collection query-parameter emission: one repeated query.Add per element.
func arrayQueryDataSourceIR() ir.DataSourceIR {
	return ir.DataSourceIR{
		Name:     "account",
		TypeName: "mycloud_account",
		Schema: ir.ObjectSchemaIR{
			Attributes: []ir.AttributeIR{
				{
					Name:     "expand",
					Optional: true,
					Schema: ir.SchemaIR{
						Collection: &ir.CollectionType{
							Kind:        ir.List,
							ElementType: ir.SchemaIR{Type: ir.TypeString},
						},
					},
				},
				{Name: "name", Computed: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
			},
		},
		ReadMapping: ir.OperationMappingIR{
			Method:       "GET",
			PathTemplate: "/account",
			SuccessCodes: []int{200},
			QueryParams: []ir.ParamIR{
				{Name: "expand", In: "query", Schema: ir.SchemaIR{Type: ir.TypeString}},
			},
		},
	}
}

// TestWiredDataSource_ArrayQueryParam_Render asserts that an array query
// parameter (modeled as a List attribute) is serialized as one repeated
// query.Add per element — `?expand=a&expand=b` (OpenAPI form style, explode:
// true) — rather than a single flattened query.Set on a string.
func TestWiredDataSource_ArrayQueryParam_Render(t *testing.T) {
	ds := arrayQueryDataSourceIR()

	file := DataSourceFile(ds, testClientImport)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := buf.String()

	for _, want := range []string{
		// The array query parameter is gated on a non-null List value, then each
		// element is added as a repeated query value via query.Add.
		`if !config.Expand.IsNull() {`,
		`for _, elem := range config.Expand.Elements() {`,
		`query.Add("expand", elem.(types.String).ValueString())`,
		`httpReq.URL.RawQuery = query.Encode()`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("generated body missing %q\n--- body ---\n%s", want, got)
		}
	}
	// A collection query parameter must never be flattened to a single Set on
	// the List value (types.List has no ValueString accessor and would not
	// compile / would send a single bogus value).
	if strings.Contains(got, `query.Set("expand", config.Expand.ValueString())`) {
		t.Errorf("array query parameter must use repeated query.Add, not a single Set:\n%s", got)
	}
}

// TestWiredDataSource_ArrayQueryParam_Compiles generates a full provider module
// with the array-query-parameter data source and compiles it, proving the range
// loop, the types.String type assertion, and the query.Add call are syntactically
// valid together.
func TestWiredDataSource_ArrayQueryParam_Compiles(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping network-bound compile test in -short mode")
	}
	p := sampleProviderWithDataSourceIR(arrayQueryDataSourceIR())
	tmp := generateWiredDataSourceModule(t, p)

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
		t.Fatalf("go build ./... failed for array-query data source: %v\n%s", err, out)
	}
}

// TestResolveDataSourcePathSubstitution_PathPlaceholderWins pins that a
// renamed parent path parameter (project_id carrying PathPlaceholder "id")
// claims the {id} placeholder ahead of the child's same-named output id.
func TestResolveDataSourcePathSubstitution_PathPlaceholderWins(t *testing.T) {
	attrs := []ir.AttributeIR{
		{Name: "id", Computed: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
		{Name: "project_id", Required: true, PathPlaceholder: "id", Schema: ir.SchemaIR{Type: ir.TypeString}},
	}
	sub, ok := resolveDataSourcePathSubstitution(attrs, "id")
	if !ok || sub.field != "ProjectId" {
		t.Fatalf("resolved %+v (ok %v), want field ProjectId", sub, ok)
	}
}
