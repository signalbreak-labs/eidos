package generator

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// wiredListResourceIR returns a list resource whose GET /pets list mapping
// resolves: a `status` query filter against the config schema, an `id`
// identity attribute, and a resource schema for the full item. It exercises
// the F1 wiring: the List body fetches pages through the generated client and
// streams one ListResult per item.
func wiredListResourceIR() ir.ListResourceIR {
	rs := ir.ObjectSchemaIR{
		Attributes: []ir.AttributeIR{
			{Name: "id", Computed: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
			{Name: "name", Computed: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
		},
	}
	return ir.ListResourceIR{
		Name:     "pets",
		TypeName: "mycloud_pet",
		ConfigSchema: ir.ObjectSchemaIR{
			Attributes: []ir.AttributeIR{
				{Name: "status", Optional: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
			},
		},
		IdentitySchema: ir.ObjectSchemaIR{
			Attributes: []ir.AttributeIR{
				{Name: "id", Computed: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
			},
		},
		ResourceSchema: &rs,
		ListMapping: ir.OperationMappingIR{
			Method:       "GET",
			PathTemplate: "/pets",
			SuccessCodes: []int{200},
			QueryParams: []ir.ParamIR{
				{Name: "status", In: "query", Schema: ir.SchemaIR{Type: ir.TypeString}},
			},
		},
	}
}

// TestPlanListResourceWiring verifies the wiring decision: a bodiless list
// mapping with an identity schema and resolvable parameters wires; a list
// resource with no identity attributes or with a request body stays
// scaffolded.
func TestPlanListResourceWiring(t *testing.T) {
	t.Run("resolvable mapping wires", func(t *testing.T) {
		plan := planListResourceWiring(wiredListResourceIR())
		if !plan.wired {
			t.Fatal("plan.wired = false, want true")
		}
		if !plan.hasConfigModel {
			t.Fatal("plan.hasConfigModel = false, want true (status filter attribute)")
		}
	})

	t.Run("no identity attributes stays scaffolded", func(t *testing.T) {
		lr := wiredListResourceIR()
		lr.IdentitySchema = ir.ObjectSchemaIR{}
		if plan := planListResourceWiring(lr); plan.wired {
			t.Fatal("plan.wired = true, want false (no identity attributes)")
		}
	})

	t.Run("request body stays scaffolded", func(t *testing.T) {
		lr := wiredListResourceIR()
		lr.ListMapping.BodySchema = &ir.SchemaIR{Type: ir.TypeString}
		if plan := planListResourceWiring(lr); plan.wired {
			t.Fatal("plan.wired = true, want false (request body cannot be sent)")
		}
	})

	t.Run("unresolvable query param stays scaffolded", func(t *testing.T) {
		lr := wiredListResourceIR()
		lr.ListMapping.QueryParams = append(lr.ListMapping.QueryParams,
			ir.ParamIR{Name: "missing", In: "query", Required: true, Schema: ir.SchemaIR{Type: ir.TypeString}})
		if plan := planListResourceWiring(lr); plan.wired {
			t.Fatal("plan.wired = true, want false (required query param with no matching attribute)")
		}
	})

	t.Run("required query param with matching config attribute wires", func(t *testing.T) {
		lr := wiredListResourceIR()
		lr.ConfigSchema.Attributes = append(lr.ConfigSchema.Attributes, ir.AttributeIR{
			Name:     "cluster_id",
			Required: true,
			Schema:   ir.SchemaIR{Type: ir.TypeString},
		})
		lr.ListMapping.QueryParams = append(lr.ListMapping.QueryParams, ir.ParamIR{
			Name:     "clusterId",
			In:       "query",
			Required: true,
			Schema:   ir.SchemaIR{Type: ir.TypeString},
		})
		plan := planListResourceWiring(lr)
		if !plan.wired {
			t.Fatal("plan.wired = false, want true (required clusterId maps to cluster_id)")
		}
		if !plan.hasConfigModel {
			t.Fatal("plan.hasConfigModel = false, want true")
		}
	})
}

// TestListedObjects_Identity checks where the identity of a listed object comes
// from.
func TestListedObjects_Identity(t *testing.T) {
	str := ir.SchemaIR{Type: ir.TypeString}
	parent := func(name string) ir.AttributeIR {
		return ir.AttributeIR{Name: name, PathPlaceholder: name, Schema: str}
	}
	for name, test := range map[string]struct {
		path      string
		arguments []ir.AttributeIR
		identity  []ir.AttributeIR
		paired    *ir.ResourceIR
		want      []string
	}{
		"wire name first, ID last": {
			"/ships", nil, []ir.AttributeIR{{Name: "ship_symbol", WireName: "symbol"}}, nil,
			[]string{`properties: map[string][]string{"ship_symbol": {"symbol", "ship_symbol", "id"}}`},
		},
		"declared property": {
			"/ships", nil, []ir.AttributeIR{{Name: "ship_name", WireName: "name"}}, nil,
			[]string{`{"ship_name": {"name", "ship_name"}}`},
		},
		"without duplicates": {
			"/ships", nil, []ir.AttributeIR{{Name: "id", WireName: "id"}}, nil,
			[]string{`{"id": {"id"}}`},
		},
		"no guessing among several values": {
			"/ships", nil, []ir.AttributeIR{{Name: "region"}, {Name: "name"}}, nil,
			[]string{`{"region": {"region"}, "name": {"name"}}`},
		},
		"parents with other names in the collection path": {
			"/orgs/{organization}/teams/{team}/ships",
			[]ir.AttributeIR{{Name: "organization", Schema: str}, {Name: "team", Schema: str}},
			[]ir.AttributeIR{parent("org_id"), parent("team_id"), {Name: "ship_id", WireName: "id"}}, nil,
			[]string{
				`configured: map[string]string{"org_id": "organization", "team_id": "team"}, config: &config`,
				`{"ship_id": {"id", "ship_id"}}`,
			},
		},
		"resource attribute": {
			"/ships", nil, []ir.AttributeIR{{Name: "ship"}},
			&ir.ResourceIR{Name: "ship", IDAttribute: "call_sign", Schema: ir.ObjectSchemaIR{Attributes: []ir.AttributeIR{
				{Name: "call_sign", WireName: "callSign", Schema: str},
			}}, CRUDMapping: ir.CRUDMappingIR{Read: ir.OperationMappingIR{Method: "GET", PathTemplate: "/ships/{ship}"}}},
			[]string{
				`{"ship": {"callSign", "call_sign", "ship", "id"}}`,
				`return &ShipResourceModel{}`,
				`attributes: map[string]string{"ship": "call_sign"}`,
			},
		},
	} {
		lr := ir.ListResourceIR{
			ResourceSchema: &ir.ObjectSchemaIR{Attributes: []ir.AttributeIR{{Name: "name", Schema: str}}},
			Name:           "ship", ConfigSchema: ir.ObjectSchemaIR{Attributes: test.arguments}, IdentitySchema: ir.ObjectSchemaIR{Attributes: test.identity},
			ListMapping: ir.OperationMappingIR{Method: "GET", PathTemplate: test.path},
		}
		got := renderDocs(t, ListResourceFile(lr, test.paired, testClientImport))
		for _, want := range test.want {
			if !strings.Contains(got, want) {
				t.Errorf("%s: missing %s in:\n%s", name, want, got)
			}
		}
	}
}

// TestWiredListResource_Render asserts the wired List body: the stream.Results
// closure decodes the filter config, streams the items of the pages from
// client.ListPages through listedObjects, and carries no scaffold marker.
func TestWiredListResource_Render(t *testing.T) {
	lr := wiredListResourceIR()

	file := ListResourceFile(lr, nil, testClientImport)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := buf.String()

	for _, want := range []string{
		// Interface assertions and the client-carrying struct.
		`list.ListResourceWithConfigure`,
		`client *client.Client`,
		// Config model and decode inside the iterator.
		`PetsListResourceModel struct`,
		`req.Config.Get(ctx, &config)`,
		`l.client == nil`,
		// Page fetching.
		// Optional query parameters are gated on a non-null value so an unset
		// parameter is omitted rather than sent as the empty string.
		`if !config.Status.IsNull() {`,
		`params.Set("status", config.Status.ValueString())`,
		`return l.client.NewRequest(ctx, http.MethodGet, reqPath, nil)`,
		`return listedItems(l.client.ListPages(ctx, params, newRequest, client.Pagination{Style: client.PaginationStyleNone}), "")`,
		`objects := listedObjects{properties: map[string][]string{"id": {"id"}}}`,
		`objects.push(ctx, req, "Error listing mycloud_pet", l.listRemote(ctx, &config), push)`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("generated wired List body missing %q\n--- body ---\n%s", want, got)
		}
	}
	if strings.Contains(got, "List is not wired to a remote API endpoint") {
		t.Errorf("wired list resource must not carry scaffold marker\n--- body ---\n%s", got)
	}
}

// TestWiredListResource_Pagination asserts the offset pagination strategy is
// threaded through the wired List body, with the configured page parameter.
func TestWiredListResource_Pagination(t *testing.T) {
	lr := wiredListResourceIR()
	lr.Pagination = &ir.PaginationIR{Style: ir.PaginationStyleOffset, PageParam: "pageNumber"}

	file := ListResourceFile(lr, nil, testClientImport)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := buf.String()

	for _, want := range []string{
		`l.client.ListPages(ctx, params, newRequest, client.Pagination{Style: client.PaginationStyleOffset, PageParam: "pageNumber", PageStart: 1})`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("generated wired List body (offset pagination) missing %q\n--- body ---\n%s", want, got)
		}
	}
}

// TestWiredListResource_Scaffolded_Render asserts the counterpart: a list
// resource with no identity schema keeps the honest scaffold List body and
// carries no client wiring.
func TestWiredListResource_Scaffolded_Render(t *testing.T) {
	lr := wiredListResourceIR()
	lr.IdentitySchema = ir.ObjectSchemaIR{}

	file := ListResourceFile(lr, nil, testClientImport)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := buf.String()

	if !strings.Contains(got, "List is not wired to a remote API endpoint") {
		t.Errorf("unresolvable list resource must keep the scaffold marker\n--- body ---\n%s", got)
	}
	if strings.Contains(got, "l.client.NewRequest") {
		t.Errorf("unresolvable list resource must not wire the client\n--- body ---\n%s", got)
	}
}

// TestWiredListResource_Compiles generates a full provider module with a wired
// list resource and compiles it, proving the streaming iterator, identity
// conversion, Configure method, and imports are syntactically valid.
func TestWiredListResource_Compiles(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping network-bound compile test in -short mode")
	}
	pir := ir.ProviderIR{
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
		ListResources: []ir.ListResourceIR{wiredListResourceIR()},
	}

	tmp := t.TempDir()
	cfg := BuildConfig{ProviderName: pir.Name, Namespace: pir.Name}
	clientImport := cfg.modulePath() + "/internal/client"
	pf, err := ProviderFileWithClient(pir, clientImport)
	if err != nil {
		t.Fatalf("ProviderFileWithClient() error = %v", err)
	}
	files := append(BuildFiles(cfg), pf)
	files = append(files, ListResourceFiles(pir.ListResources, pir.Resources, clientImport)...)
	files = append(files, ClientFiles(pir)...)
	files = append(files, conversionFiles(&pir)...)
	for _, helper := range usedHelperFiles(pir) {
		files = append(files, helper.file())
	}
	h := Harness{OutputDir: tmp}
	if err := h.Generate(files); err != nil {
		t.Fatalf("Generate() error = %v", err)
	}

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
		t.Fatalf("go build ./... failed for wired list resource: %v\n%s", err, out)
	}
}
