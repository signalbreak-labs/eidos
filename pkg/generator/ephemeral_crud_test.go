package generator

import (
	"bytes"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// wiredEphemeralIR returns a wired ephemeral resource whose Open is a bodiless
// POST /token with a `scope` query input and string/int result attributes. It
// exercises the ephemeral Open wiring: the generator reads the config,
// issues the bodiless request through the generated client, decodes the JSON
// response, and stores the result.
func wiredEphemeralIR() ir.EphemeralResourceIR {
	return ir.EphemeralResourceIR{
		Name:     "token",
		TypeName: "mycloud_token",
		ConfigSchema: ir.ObjectSchemaIR{
			Attributes: []ir.AttributeIR{
				{Name: "scope", Optional: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
			},
		},
		ResultSchema: ir.ObjectSchemaIR{
			Attributes: []ir.AttributeIR{
				{Name: "access_token", Computed: true, Sensitive: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
				{Name: "expires_in", Computed: true, Schema: ir.SchemaIR{Type: ir.TypeInt}},
			},
		},
		OpenMapping: ir.OperationMappingIR{
			Method:       "POST",
			PathTemplate: "/token",
			SuccessCodes: []int{200},
			QueryParams: []ir.ParamIR{
				{Name: "scope", In: "query", Schema: ir.SchemaIR{Type: ir.TypeString}},
			},
		},
	}
}

// wiredEphemeralIRWithPath returns a wired ephemeral resource whose Open path
// carries a {name} placeholder resolved to a config attribute, exercising the
// strings.ReplaceAll path-substitution path and the needsStrings import.
func wiredEphemeralIRWithPath() ir.EphemeralResourceIR {
	return ir.EphemeralResourceIR{
		Name:     "secret",
		TypeName: "mycloud_secret",
		ConfigSchema: ir.ObjectSchemaIR{
			Attributes: []ir.AttributeIR{
				{Name: "name", Required: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
			},
		},
		ResultSchema: ir.ObjectSchemaIR{
			Attributes: []ir.AttributeIR{
				{Name: "value", Computed: true, Sensitive: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
			},
		},
		OpenMapping: ir.OperationMappingIR{
			Method:       "GET",
			PathTemplate: "/secrets/{name}",
			SuccessCodes: []int{200},
		},
	}
}

// sampleProviderWithEphemeralIR returns a minimal provider that configures an
// API client onto its ephemeral resources, so a wired ephemeral resource
// compiles inside a generated module.
func sampleProviderWithEphemeralIR(er ir.EphemeralResourceIR) ir.ProviderIR {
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
		EphemeralResources: []ir.EphemeralResourceIR{er},
	}
}

// ephemeralModuleFiles assembles the generated files for a compilable module
// containing the provider, its ephemeral resources, the generated client
// package, and (when an ephemeral resource is wired) the JSON conversion
// helpers the wired Open bodies call.
func ephemeralModuleFiles(t *testing.T, p ir.ProviderIR, cfg BuildConfig) []File {
	t.Helper()
	clientImport := cfg.modulePath() + "/internal/client"
	pf, err := ProviderFileWithClient(p, clientImport)
	if err != nil {
		t.Fatalf("ProviderFileWithClient() error = %v", err)
	}
	files := append(BuildFiles(cfg), pf)
	files = append(files, EphemeralFiles(p.EphemeralResources, clientImport)...)
	files = append(files, ClientFiles(p)...)
	if AnyEphemeralWired(p.EphemeralResources) {
		files = append(files, JSONConvertFiles(&p)...)
	}
	for _, helper := range usedHelperFiles(p) {
		files = append(files, helper.file())
	}
	return files
}

// generateWiredEphemeralModule writes the generated module for a provider with
// wired ephemeral resources into a temporary directory and returns the module
// root.
func generateWiredEphemeralModule(t *testing.T, p ir.ProviderIR) string {
	t.Helper()
	tmp := t.TempDir()
	cfg := BuildConfig{ProviderName: p.Name, Namespace: p.Name}
	h := Harness{OutputDir: tmp}
	if err := h.Generate(ephemeralModuleFiles(t, p, cfg)); err != nil {
		t.Fatalf("Generate() error = %v", err)
	}
	return tmp
}

// TestWiredEphemeralOpen_Render asserts the generated Open body reads the
// config, issues the bodiless request through the generated client, encodes
// the query parameter, decodes the JSON response, and stores the result — and
// carries no scaffold marker.
func TestWiredEphemeralOpen_Render(t *testing.T) {
	er := wiredEphemeralIR()

	file := EphemeralFile(er, testClientImport)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := buf.String()

	for _, want := range []string{
		// Read the config into the merged model (local var named `config` to
		// avoid colliding with the `data` map decodeAndApplyStmts declares).
		`req.Config.Get`,
		// Client guard before the request.
		`e.client == nil`,
		// Bodiless request through the generated client.
		`e.client.NewRequest(ctx, http.MethodPost, reqPath, nil)`,
		// Query parameter encoded onto the request URL.
		`query.Set("scope",`,
		`query.Encode()`,
		`e.client.Do(httpReq)`,
		// Decode the response and apply it to the model.
		`applyJSONToModel(&config, data)`,
		// Store the result.
		`resp.Result.Set(ctx, &result)`,
		// EphemeralResourceWithConfigure is asserted and the Configure method
		// stores the client.
		`EphemeralResourceWithConfigure`,
		`e.client = c`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("generated wired Open body missing %q\n--- body ---\n%s", want, got)
		}
	}
	if strings.Contains(got, "Open is not wired to a remote API endpoint") {
		t.Errorf("wired ephemeral Open must not carry scaffold marker\n--- body ---\n%s", got)
	}
}

// TestWiredEphemeralOpen_Path_Render asserts the Open body substitutes a path
// placeholder from the config and imports strings for the substitution.
func TestWiredEphemeralOpen_Path_Render(t *testing.T) {
	er := wiredEphemeralIRWithPath()

	file := EphemeralFile(er, testClientImport)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := buf.String()

	for _, want := range []string{
		`reqPath := "/secrets/{name}"`,
		`strings.ReplaceAll(reqPath, "{name}", url.PathEscape(`,
		`e.client.NewRequest(ctx, http.MethodGet, reqPath, nil)`,
		`resp.Result.Set(ctx, &result)`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("generated wired Open (path) body missing %q\n--- body ---\n%s", want, got)
		}
	}
	// strings is imported because of the path substitution.
	if !strings.Contains(got, `"strings"`) {
		t.Errorf("generated wired Open (path) body must import strings\n--- body ---\n%s", got)
	}
}

// TestWiredEphemeralOpen_Compiles generates a full provider module with a wired
// ephemeral resource and compiles it.
func TestWiredEphemeralOpen_Compiles(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping network-bound compile test in -short mode")
	}
	p := sampleProviderWithEphemeralIR(wiredEphemeralIR())
	tmp := generateWiredEphemeralModule(t, p)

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
		t.Fatalf("go build ./... failed for wired ephemeral: %v\n%s", err, out)
	}
}

// TestWiredEphemeralOpen_Path_Compiles generates a full provider module with a
// wired ephemeral resource whose Open carries a path placeholder and compiles
// it, proving the path-substitution + strings import are syntactically valid.
func TestWiredEphemeralOpen_Path_Compiles(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping network-bound compile test in -short mode")
	}
	p := sampleProviderWithEphemeralIR(wiredEphemeralIRWithPath())
	tmp := generateWiredEphemeralModule(t, p)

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
		t.Fatalf("go build ./... failed for wired ephemeral (path): %v\n%s", err, out)
	}
}

// wiredEphemeralIRWithBody returns a wired ephemeral resource whose Open is a
// body-bearing POST /tokens/create with a JSON media type. It exercises the
// body-wiring path: the merged config model is encoded as the JSON request body
// (modelToJSONMap + json.Marshal + bytes.NewReader), mirroring body-bearing
// action Invokes, so token-style create openings send their payloads.
func wiredEphemeralIRWithBody() ir.EphemeralResourceIR {
	er := wiredEphemeralIR()
	er.OpenMapping = ir.OperationMappingIR{
		Method:       "POST",
		PathTemplate: "/tokens/create",
		SuccessCodes: []int{200},
		MediaType:    "application/json",
		BodySchema:   &ir.SchemaIR{},
	}
	// A required config attribute that no parameter references: the body-bearing
	// open sends the whole model, so the required-attribute gate does not apply.
	er.ConfigSchema.Attributes = append(er.ConfigSchema.Attributes,
		ir.AttributeIR{Name: "ttl", Required: true, Schema: ir.SchemaIR{Type: ir.TypeInt}},
	)
	return er
}

// TestWiredEphemeralOpen_Body_Render asserts the generated openRemote helper
// encodes the merged config model as the JSON request body, decodes the
// response, and imports bytes — and carries no scaffold marker.
func TestWiredEphemeralOpen_Body_Render(t *testing.T) {
	er := wiredEphemeralIRWithBody()

	file := EphemeralFile(er, testClientImport)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := buf.String()

	for _, want := range []string{
		// The configuration is encoded as the JSON request body.
		`body, err := requestBody(config, "scope", "ttl")`,
		`json.Marshal(body)`,
		`bytes.NewReader(payload)`,
		// The body travels through the generated client request.
		`e.client.NewRequest(ctx, http.MethodPost, reqPath, bytes.NewReader(payload))`,
		// A JSON body sets the default media type.
		`httpReq.Header.Set("Content-Type", "application/json")`,
		// Decode the response and store the result.
		`applyJSONToModel(&config, data)`,
		`resp.Result.Set(ctx, &result)`,
		// bytes is imported for the body reader.
		`"bytes"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("generated wired Open (body) body missing %q\n--- body ---\n%s", want, got)
		}
	}
	if strings.Contains(got, "Open is not wired to a remote API endpoint") {
		t.Errorf("wired ephemeral Open (body) must not carry scaffold marker\n--- body ---\n%s", got)
	}
}

// TestWiredEphemeralOpen_Body_Compiles generates a full provider module with a
// body-bearing wired ephemeral resource and compiles it, proving the JSON body
// encoding + bytes import are syntactically valid.
func TestWiredEphemeralOpen_Body_Compiles(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping network-bound compile test in -short mode")
	}
	p := sampleProviderWithEphemeralIR(wiredEphemeralIRWithBody())
	tmp := generateWiredEphemeralModule(t, p)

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
		t.Fatalf("go build ./... failed for wired ephemeral (body): %v\n%s", err, out)
	}
}

// TestPlanEphemeralWiring verifies the wiring plan for an ephemeral resource:
// a bodiless open with a resolvable config attribute is wired; an open with a
// JSON request body is wired too (the merged config model is encoded as the
// body, mirroring body-bearing actions); an open with a non-JSON body media
// type or formData stays unwired; and the strings import is needed only when
// the path carries a placeholder.
func TestPlanEphemeralWiring(t *testing.T) {
	t.Run("bodiless query param wired", func(t *testing.T) {
		plan := planEphemeralWiring(wiredEphemeralIR())
		if !plan.wired {
			t.Fatalf("plan.wired = false, want true")
		}
		if plan.open.needsStrconv() {
			t.Fatalf("needsStrconv() = true, want false (string param)")
		}
	})

	t.Run("path placeholder needs strings", func(t *testing.T) {
		plan := planEphemeralWiring(wiredEphemeralIRWithPath())
		if !plan.wired {
			t.Fatalf("plan.wired = false, want true")
		}
		if len(plan.open.subs) != 1 {
			t.Fatalf("plan.open.subs = %v, want one path placeholder", plan.open.subs)
		}
	})

	t.Run("JSON request body wired", func(t *testing.T) {
		er := wiredEphemeralIR()
		er.OpenMapping.BodySchema = &ir.SchemaIR{}
		plan := planEphemeralWiring(er)
		if !plan.wired {
			t.Fatalf("Open with a JSON request body must be wired")
		}
		if !plan.open.hasBody {
			t.Fatalf("plan.open.hasBody = false, want true")
		}
	})

	t.Run("non-JSON request body not wired", func(t *testing.T) {
		er := wiredEphemeralIR()
		er.OpenMapping.BodySchema = &ir.SchemaIR{}
		er.OpenMapping.MediaType = "application/xml"
		if planEphemeralWiring(er).wired {
			t.Fatalf("Open with a non-JSON request body must not be wired")
		}
	})

	t.Run("formData not wired", func(t *testing.T) {
		er := wiredEphemeralIR()
		er.OpenMapping.FormDataParams = []ir.ParamIR{{Name: "grant_type", In: "formData", Required: true, Schema: ir.SchemaIR{Type: ir.TypeString}}}
		if planEphemeralWiring(er).wired {
			t.Fatalf("Open with formData parameters must not be wired")
		}
	})

	t.Run("no result output not wired", func(t *testing.T) {
		er := wiredEphemeralIR()
		er.ResultSchema = ir.ObjectSchemaIR{}
		if planEphemeralWiring(er).wired {
			t.Fatalf("Open with no result attributes must not be wired")
		}
	})
}

// TestUnwiredDiagnostics_Ephemeral verifies the generation-time fail-loud
// warning: wired ephemerals stay silent, and each unwired condition produces a
// Warning naming the ephemeral resource and the rejected condition.
func TestUnwiredDiagnostics_Ephemeral(t *testing.T) {
	if diags := UnwiredDiagnostics(ir.ProviderIR{EphemeralResources: []ir.EphemeralResourceIR{wiredEphemeralIR()}}); len(diags) != 0 {
		t.Fatalf("wired ephemeral emitted %d diagnostics, want none: %v", len(diags), diags)
	}
	if diags := UnwiredDiagnostics(ir.ProviderIR{EphemeralResources: []ir.EphemeralResourceIR{wiredEphemeralIRWithBody()}}); len(diags) != 0 {
		t.Fatalf("body-wired ephemeral emitted %d diagnostics, want none: %v", len(diags), diags)
	}

	cases := []struct {
		name   string
		mutate func(*ir.EphemeralResourceIR)
		detail string
	}{
		{
			name:   "no result attributes",
			mutate: func(er *ir.EphemeralResourceIR) { er.ResultSchema = ir.ObjectSchemaIR{} },
			detail: "what its response contains",
		},
		{
			name:   "no open mapping",
			mutate: func(er *ir.EphemeralResourceIR) { er.OpenMapping = ir.OperationMappingIR{} },
			detail: "it has no operation to call",
		},
		{
			name: "formData body",
			mutate: func(er *ir.EphemeralResourceIR) {
				er.OpenMapping.FormDataParams = []ir.ParamIR{{Name: "grant_type", In: "formData", Required: true, Schema: ir.SchemaIR{Type: ir.TypeString}}}
			},
			detail: "form data",
		},
		{
			name: "non-JSON body media type",
			mutate: func(er *ir.EphemeralResourceIR) {
				er.OpenMapping.BodySchema = &ir.SchemaIR{}
				er.OpenMapping.MediaType = "application/xml"
			},
			detail: "its request body is application/xml",
		},
		{
			name: "unresolvable path placeholder",
			mutate: func(er *ir.EphemeralResourceIR) {
				er.OpenMapping.PathTemplate = "/tokens/{account}/create"
			},
			detail: `path parameter "account"`,
		},
		{
			name: "unresolvable required query parameter",
			mutate: func(er *ir.EphemeralResourceIR) {
				er.OpenMapping.QueryParams = append(er.OpenMapping.QueryParams, ir.ParamIR{Name: "region", In: "query", Required: true, Schema: ir.SchemaIR{Type: ir.TypeString}})
			},
			detail: `required query parameter "region"`,
		},
		{
			name: "unreferenced required config attribute",
			mutate: func(er *ir.EphemeralResourceIR) {
				er.ConfigSchema.Attributes = append(er.ConfigSchema.Attributes, ir.AttributeIR{Name: "tenant", Required: true, Schema: ir.SchemaIR{Type: ir.TypeString}})
			},
			detail: `required argument "tenant"`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			er := wiredEphemeralIR()
			tc.mutate(&er)
			diags := UnwiredDiagnostics(ir.ProviderIR{EphemeralResources: []ir.EphemeralResourceIR{er}})
			if len(diags) != 1 {
				t.Fatalf("unwired ephemeral emitted %d diagnostics, want 1: %v", len(diags), diags)
			}
			if !strings.Contains(diags[0].Summary, "mycloud_token") {
				t.Errorf("diagnostic summary must name the ephemeral resource, got %q", diags[0].Summary)
			}
			if !strings.Contains(diags[0].Detail, tc.detail) {
				t.Errorf("diagnostic detail missing %q, got %q", tc.detail, diags[0].Detail)
			}
			if diags[0].Severity != diagnostics.Warning {
				t.Errorf("diagnostic severity = %v, want Warning", diags[0].Severity)
			}
		})
	}
}

// TestAnyEphemeralWired verifies the gate reports true when at least one
// ephemeral resource is wired and false otherwise, so the provider Configure
// client construction and JSON helpers are only emitted when needed.
func TestAnyEphemeralWired(t *testing.T) {
	if !AnyEphemeralWired([]ir.EphemeralResourceIR{wiredEphemeralIR()}) {
		t.Fatalf("AnyEphemeralWired = false for a wired ephemeral, want true")
	}
	er := wiredEphemeralIR()
	er.OpenMapping.FormDataParams = []ir.ParamIR{{Name: "grant_type", In: "formData", Required: true, Schema: ir.SchemaIR{Type: ir.TypeString}}}
	if AnyEphemeralWired([]ir.EphemeralResourceIR{er}) {
		t.Fatalf("AnyEphemeralWired = true for an unwired ephemeral, want false")
	}
	if AnyEphemeralWired(nil) {
		t.Fatalf("AnyEphemeralWired = true for no ephemeral resources, want false")
	}
}

// TestEphemeralLifecycleQueryParamsNoPathNoStrings asserts that an
// ephemeral whose Renew/Close carry query/header/cookie parameters but no path
// placeholders must not import strings or net/url, which only path substitution uses: the
// generated file would not compile.
func TestEphemeralLifecycleQueryParamsNoPathNoStrings(t *testing.T) {
	er := wiredEphemeralIR()
	scope := []ir.ParamIR{{Name: "scope", In: "query", Schema: ir.SchemaIR{Type: ir.TypeString}}}
	er.HasRenew = true
	er.RenewMapping = &ir.OperationMappingIR{
		Method:       "POST",
		PathTemplate: "/token/renew",
		SuccessCodes: []int{200},
		QueryParams:  scope,
	}
	er.HasClose = true
	er.CloseMapping = &ir.OperationMappingIR{
		Method:       "DELETE",
		PathTemplate: "/token",
		SuccessCodes: []int{204},
		QueryParams:  scope,
	}
	plan := planEphemeralWiring(er)
	if !plan.wired {
		t.Fatalf("plan.wired = false, want true")
	}
	if plan.renew == nil || plan.close == nil {
		t.Fatalf("renew/close must resolve: renew=%v close=%v", plan.renew != nil, plan.close != nil)
	}
	if got := plan.savedAttributes(); !slices.Equal(got, []string{"scope"}) {
		t.Fatalf("savedAttributes() = %v, want scope", got)
	}

	file := EphemeralFile(er, testClientImport)
	var buf bytes.Buffer
	if err := file.Render(&buf); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	got := buf.String()
	for _, banned := range []string{
		`"strings"`,
		`"net/url"`,
	} {
		if strings.Contains(got, banned) {
			t.Errorf("placeholder-free lifecycle body must not contain %q\n--- body ---\n%s", banned, got)
		}
	}
}

// TestEphemeralLifecycle_NotWired checks that a type does not implement Renew
// or Close when it cannot send the request, or when Open is a scaffold:
// Terraform calls them after every successful Open.
func TestEphemeralLifecycle_NotWired(t *testing.T) {
	unusable := &ir.OperationMappingIR{Method: "POST", PathTemplate: "/secrets/{name}/renew", BodySchema: &ir.SchemaIR{}}
	usable := &ir.OperationMappingIR{Method: "DELETE", PathTemplate: "/secrets/{name}"}

	er := wiredEphemeralIRWithPath()
	er.HasRenew, er.RenewMapping = true, unusable
	er.HasClose, er.CloseMapping = true, usable
	got := renderDocs(t, EphemeralFile(er, testClientImport))
	if strings.Contains(got, "WithRenew") || strings.Contains(got, ") Renew(") ||
		!strings.Contains(got, "WithClose") || !strings.Contains(got, ") Close(") {
		t.Errorf("only Close can be sent, but the file is:\n%s", got)
	}

	er.OpenMapping = ir.OperationMappingIR{}
	got = renderDocs(t, EphemeralFile(er, testClientImport))
	if strings.Contains(got, "Renew") || strings.Contains(got, "Close") {
		t.Errorf("Open is a scaffold, but the file is:\n%s", got)
	}
}

// TestFindExpiry checks which attributes say when an ephemeral resource
// expires.
func TestFindExpiry(t *testing.T) {
	str, integer, number := ir.SchemaIR{Type: ir.TypeString}, ir.SchemaIR{Type: ir.TypeInt}, ir.SchemaIR{Type: ir.TypeFloat}
	for name, test := range map[string]struct {
		attrs []ir.AttributeIR
		want  string
	}{
		"seconds":               {[]ir.AttributeIR{{Name: "expires_in", WireName: "expiresIn", Schema: integer}}, "expiresIn true"},
		"seconds beat a time":   {[]ir.AttributeIR{{Name: "expires_at", Schema: str}, {Name: "ttl", Schema: number}}, "ttl true"},
		"time":                  {[]ir.AttributeIR{{Name: "expiration", Schema: str}}, "expiration false"},
		"Unix time":             {[]ir.AttributeIR{{Name: "expires_at", Schema: integer}}, "expires_at false"},
		"in seconds":            {[]ir.AttributeIR{{Name: "ttl", Description: "In seconds, at most 24 hours.", Schema: integer}}, "ttl true"},
		"in minutes":            {[]ir.AttributeIR{{Name: "ttl", Description: "Validity in minutes.", Schema: integer}}, ""},
		"in milliseconds":       {[]ir.AttributeIR{{Name: "expires_in", Description: "Milliseconds until it expires", Schema: integer}}, ""},
		"duration as text":      {[]ir.AttributeIR{{Name: "ttl", Schema: str}}, ""},
		"date":                  {[]ir.AttributeIR{{Name: "expires_on", Schema: ir.SchemaIR{Type: ir.TypeString, Format: "date"}}}, ""},
		"expiry of other thing": {[]ir.AttributeIR{{Name: "refresh_token_expires_in", Schema: integer}}, ""},
	} {
		got := ""
		if expiry := findExpiry(test.attrs); expiry != nil {
			got = fmt.Sprint(expiry.property, " ", expiry.seconds)
		}
		if got != test.want {
			t.Errorf("%s: %q, want %q", name, got, test.want)
		}
	}
}
