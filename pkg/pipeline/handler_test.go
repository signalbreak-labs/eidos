package pipeline

import (
	"strings"
	"testing"
	"time"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/parser"
	"github.com/signalbreak-labs/eidos/pkg/transformer"
)

// TestLoadNamedDocument_Format checks which parser reads a body, depending on
// its Content-Type, its name and its first character. A failure must come from
// the parser for the format that the body is meant to have.
func TestLoadNamedDocument_Format(t *testing.T) {
	const (
		spec     = `{"openapi": "3.0.3", "info": {"title": "T", "version": "1"}, "paths": {}}`
		comma    = `{"openapi": "3.0.3", "paths": {},}`
		flow     = `{openapi: 3.0.3, paths: {}}`
		block    = "openapi: 3.0.3\npaths: {}\n"
		badBlock = "openapi: 3.0.3\n  paths: {}\n"
		bom      = "\xef\xbb\xbf"
	)
	cases := []struct {
		name, body, contentType, file, wantErr string
	}{
		{"JSON", spec, "", "spec.json", ""},
		{"JSON with a BOM", bom + spec, "", "spec.json", ""},
		{"multi-line JSON with a BOM", bom + strings.ReplaceAll(spec, " ", "\n\t"), "", "spec.yaml", ""},
		{"JSON behind a comment", "# comment\n" + strings.ReplaceAll(spec, " ", "\n\t"), "", "spec.yaml", ""},
		{"JSON behind a document marker", "---\n" + spec, "application/yaml", "spec.yaml", ""},
		{"YAML with a BOM", bom + block, "", "spec.yaml", ""},
		{"YAML labeled as JSON", block, "application/json", "https://example.com/spec", ""},
		{"YAML in a .json file", block, "", "spec.json", ""},
		{"flow-style YAML", flow, "", "spec.yaml", ""},
		{"flow-style YAML without a name", flow, "", "", ""},
		{"trailing comma in a .json file", comma, "", "spec.json", "spec.json:1:34: object key must be a string"},
		{"trailing comma in labeled JSON", comma, "application/json", "spec", "spec:1:34: object key must be a string"},
		{"trailing comma in a .yaml file", comma, "", "spec.yaml", ""},
		{"flow-style YAML labeled as JSON", flow, "application/json", "spec", "spec:1:2: object key must be a string"},
		{"JSON that is not a spec", `{"a": 1,}`, "", "spec", "spec:1:9: object key must be a string"},
		{"broken YAML labeled as JSON", badBlock, "application/json", "spec", "spec:2:3: wrong indentation in mapping"},
		{"only a BOM", bom + " \n", "", "spec.yaml", "spec.yaml is empty"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var root parser.Node
			var err error
			if tc.file == "" {
				root, err = LoadDocument([]byte(tc.body), tc.contentType)
			} else {
				root, err = LoadNamedDocument([]byte(tc.body), tc.contentType, tc.file)
			}
			if tc.wantErr != "" {
				if err == nil || !strings.HasPrefix(err.Error(), tc.wantErr) {
					t.Fatalf("got error %v, want %s", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if version, diags := parser.DetectVersion(root); version != parser.Version3_0 {
				t.Errorf("got version %q and diagnostics %v", version, diags)
			}
		})
	}
}

func TestSpecMemoryLimit(t *testing.T) {
	spec := []byte("openapi: 3.0.3\ninfo: {title: T, version: 1}\nx-values: [" + strings.Repeat("0,", 20_000) + "]\npaths: {}\n")
	build := func() error {
		_, _, diags, err := BuildProviderIRContext(t.Context(), Source{Data: spec, Name: "spec.yaml"}, nil)
		if err == nil && diags.HasErrors() {
			t.Errorf("unexpected diagnostics %v", diags)
		}
		return err
	}
	for value, want := range map[string]string{
		"":    "",
		"0":   "",
		"100": "",
		"1":   "bytes); set EIDOS_SPEC_MAX_MEMORY_MIB to a higher limit",
		"-1":  `EIDOS_SPEC_MAX_MEMORY_MIB must be a whole number of MiB, got "-1"`,
		"1GB": `EIDOS_SPEC_MAX_MEMORY_MIB must be a whole number of MiB, got "1GB"`,
	} {
		t.Setenv("EIDOS_SPEC_MAX_MEMORY_MIB", value)
		if err := build(); (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("limit %q: got error %v, want %q", value, err, want)
		}
	}
}

func TestOperationMappingFromString(t *testing.T) {
	tests := []struct {
		input      string
		wantPath   string
		wantMethod string
	}{
		{"GET /pets/{id}", "/pets/{id}", "GET"},
		{"post /pets/{id}", "/pets/{id}", "POST"},
		{"/pets/{id}", "/pets/{id}", ""},
		{"", "", ""},
		{"GET", "GET", ""},
	}
	for _, tc := range tests {
		got := operationMappingFromString(tc.input)
		if got.PathTemplate != tc.wantPath {
			t.Errorf("operationMappingFromString(%q).PathTemplate = %q, want %q", tc.input, got.PathTemplate, tc.wantPath)
		}
		if got.Method != tc.wantMethod {
			t.Errorf("operationMappingFromString(%q).Method = %q, want %q", tc.input, got.Method, tc.wantMethod)
		}
	}
}

func TestPrimitiveTypeFromString(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"string", "string"},
		{"STRING", "string"},
		{"integer", "integer"},
		{"int", "integer"},
		{"number", "number"},
		{"float", "number"},
		{"boolean", "boolean"},
		{"bool", "boolean"},
		{"null", "null"},
		{"", "dynamic"},
		{"unknown", "dynamic"},
		{"  Int  ", "integer"},
	}
	for _, tc := range tests {
		got := primitiveTypeFromString(tc.input)
		if string(got) != tc.want {
			t.Errorf("primitiveTypeFromString(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestGenerateStarterConfig_SpecVersionFixtures(t *testing.T) {
	cases := []struct {
		name    string
		spec    string
		wantVer parser.Version
	}{
		{"OpenAPI 2.0", `swagger: "2.0"
info:
  title: Widget API
  version: "1.0"
paths: {}
`, parser.Version2_0},
		{"OpenAPI 3.0", `openapi: 3.0.3
info:
  title: Widget API
  version: "1.0"
paths: {}
`, parser.Version3_0},
		{"OpenAPI 3.1", `openapi: 3.1.0
info:
  title: Widget API
  version: "1.0"
paths: {}
`, parser.Version3_1},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			cfg, version, diags, err := GenerateStarterConfig(t.Context(), Source{Data: []byte(tt.spec)}, StarterOptions{})
			if err != nil {
				t.Fatalf("GenerateStarterConfig error: %v", err)
			}
			if version != tt.wantVer {
				t.Errorf("version = %q, want %q", version, tt.wantVer)
			}
			for _, d := range diags {
				if d.Severity == parser.SeverityError {
					t.Errorf("unexpected error diagnostic: %v", d)
				}
			}
			if cfg.Provider.Name == "" {
				t.Error("expected non-empty provider name")
			}
		})
	}
}

func TestGenerateStarterConfig_VersionDiagnosticsOnError(t *testing.T) {
	spec := []byte(`info:
  title: Widget API
  version: "1.0"
paths: {}
`)
	_, version, diags, err := GenerateStarterConfig(t.Context(), Source{Data: spec}, StarterOptions{})
	if err == nil {
		t.Fatal("expected error for missing version")
	}
	if version != parser.VersionUnknown {
		t.Errorf("version = %q, want unknown", version)
	}
	if len(diags) == 0 {
		t.Fatal("expected version diagnostics on error")
	}
}

// TestGroupedImportFormat_SimpleAndComposite covers the import wiring
// for grouped resources: a simple-id resource with a real id attribute is
// importable with a "{id}" format; a composite-id resource is importable only
// when every path parameter is a top-level schema attribute; a resource whose
// identifier is not a real attribute stays non-importable (honest, not silent).
func TestGroupedImportFormat_SimpleAndComposite(t *testing.T) {
	// Simple id: schema has an "id" attribute -> importable as "{id}".
	simple := transformer.ResourceCRUD{
		ID: transformer.IDInfo{Kind: transformer.IDSimple, ParameterNames: []string{"petId"}, AttributeName: "pet_id"},
	}
	simpleSchema := ir.ObjectSchemaIR{Attributes: []ir.AttributeIR{{Name: "id", Schema: ir.SchemaIR{Type: ir.TypeString}}}}
	got, ok := groupedImportFormat(simple, simpleSchema, "")
	if !ok || got != "{id}" {
		t.Errorf("simple id: got (%q,%v), want ({id},true)", got, ok)
	}

	// Simple id absent from schema -> not importable.
	got, ok = groupedImportFormat(simple, ir.ObjectSchemaIR{}, "pet_id")
	if ok {
		t.Errorf("simple id with no matching attr: got (%q,true), want not importable", got)
	}

	// Composite: both path params present as attributes -> importable as "{namespace}:{name}".
	composite := transformer.ResourceCRUD{
		ID: transformer.IDInfo{Kind: transformer.IDComposite, ParameterNames: []string{"namespace", "name"}},
	}
	compositeSchema := ir.ObjectSchemaIR{Attributes: []ir.AttributeIR{
		{Name: "namespace", Schema: ir.SchemaIR{Type: ir.TypeString}},
		{Name: "name", Schema: ir.SchemaIR{Type: ir.TypeString}},
	}}
	got, ok = groupedImportFormat(composite, compositeSchema, "")
	if !ok || got != "{namespace}:{name}" {
		t.Errorf("composite with both attrs: got (%q,%v), want ({namespace}:{name},true)", got, ok)
	}

	// Composite missing one path-param attribute -> not importable.
	partialSchema := ir.ObjectSchemaIR{Attributes: []ir.AttributeIR{{Name: "name", Schema: ir.SchemaIR{Type: ir.TypeString}}}}
	got, ok = groupedImportFormat(composite, partialSchema, "")
	if ok {
		t.Errorf("composite missing namespace attr: got (%q,true), want not importable", got)
	}
}

// TestParamsFromOperation_CookieAndFormData covers the parameter
// categorization: query and header params are surfaced as before, cookie params
// are surfaced on CookieParams (wired as a Cookie header), and formData params
// are surfaced on FormDataParams (kept honestly scaffolded) rather than dropped
// silently.
func TestParamsFromOperation_CookieAndFormData(t *testing.T) {
	op := &parser.Operation{
		Parameters: []parser.Parameter{
			{Name: "limit", In: "query", Schema: &parser.Schema{Type: "integer"}},
			{Name: "X-Trace-Id", In: "header", Schema: &parser.Schema{Type: "string"}},
			{Name: "session", In: "cookie", Schema: &parser.Schema{Type: "string"}},
			{Name: "upload", In: "formData", Schema: &parser.Schema{Type: "string"}},
		},
	}
	query, header, cookie, formData := paramsFromOperation(op)
	if len(query) != 1 || query[0].Name != "limit" {
		t.Errorf("query = %+v, want [limit]", query)
	}
	if len(header) != 1 || header[0].Name != "X-Trace-Id" {
		t.Errorf("header = %+v, want [X-Trace-Id]", header)
	}
	if len(cookie) != 1 || cookie[0].Name != "session" {
		t.Errorf("cookie = %+v, want [session]", cookie)
	}
	if len(formData) != 1 || formData[0].Name != "upload" {
		t.Errorf("formData = %+v, want [upload]", formData)
	}

	// operationMapping surfaces cookie and formData on the IR mapping.
	mapping := operationMapping("GET", "/items/{itemId}", op, nil)
	if len(mapping.CookieParams) != 1 || mapping.CookieParams[0].Name != "session" {
		t.Errorf("mapping.CookieParams = %+v, want [session]", mapping.CookieParams)
	}
	if len(mapping.FormDataParams) != 1 || mapping.FormDataParams[0].Name != "upload" {
		t.Errorf("mapping.FormDataParams = %+v, want [upload]", mapping.FormDataParams)
	}
}

// TestLoggingConfig_PlumbedOntoClientIR asserts the generator.yaml logging
// config is translated onto ClientIR.Logging (FilePath→LogFile) so the
// generator can bake it into the provider's Configure-time client.LoggingConfig.
func TestLoggingConfig_PlumbedOntoClientIR(t *testing.T) {
	spec := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Logging API", "version": "1.0.0"},
		"paths": {"/ping": {"get": {"operationId": "ping", "responses": {"200": {"description": "ok"}}}}}
	}`)
	cfg := &config.Config{Logging: &config.LoggingConfig{
		Enabled:               true,
		FilePath:              "provider.log",
		CaptureRequestHeaders: true,
		CaptureResponseBody:   true,
		MaxBodyBytes:          8192,
		RedactHeaders:         []string{"Authorization", "X-API-Key"},
	}}

	preview, _, _, err := BuildProviderIR(spec, cfg)
	if err != nil {
		t.Fatalf("BuildProviderIR() error = %v", err)
	}
	l := preview.ClientIR.Logging
	if l == nil {
		t.Fatal("ClientIR.Logging = nil, want translated logging config")
	}
	if l.LogFile != "provider.log" {
		t.Errorf("LogFile = %q, want %q", l.LogFile, "provider.log")
	}
	if !l.CaptureRequestHeaders || !l.CaptureResponseBody {
		t.Errorf("capture flags = %+v, want request-headers and response-body true", l)
	}
	if l.CaptureRequestBody || l.CaptureResponseHeaders {
		t.Errorf("capture flags = %+v, want request-body and response-headers false", l)
	}
	if l.MaxBodyBytes != 8192 {
		t.Errorf("MaxBodyBytes = %d, want 8192", l.MaxBodyBytes)
	}
	if len(l.RedactHeaders) != 2 || l.RedactHeaders[0] != "Authorization" {
		t.Errorf("RedactHeaders = %v, want [Authorization X-API-Key]", l.RedactHeaders)
	}
}

// TestLoggingConfig_DisabledDropsFilePath asserts a disabled logging config
// bakes no default log file: logging is enabled iff LogFile is non-empty,
// matching the generated client's New guard.
func TestLoggingConfig_DisabledDropsFilePath(t *testing.T) {
	spec := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Logging API", "version": "1.0.0"},
		"paths": {"/ping": {"get": {"operationId": "ping", "responses": {"200": {"description": "ok"}}}}}
	}`)
	cfg := &config.Config{Logging: &config.LoggingConfig{
		Enabled:  false,
		FilePath: "provider.log",
	}}

	preview, _, _, err := BuildProviderIR(spec, cfg)
	if err != nil {
		t.Fatalf("BuildProviderIR() error = %v", err)
	}
	l := preview.ClientIR.Logging
	if l == nil {
		t.Fatal("ClientIR.Logging = nil, want translated logging config")
	}
	if l.LogFile != "" {
		t.Errorf("LogFile = %q, want empty when logging is disabled", l.LogFile)
	}
}

// TestLoggingConfig_AbsentLeavesLoggingNil asserts no logging config leaves
// ClientIR.Logging nil so no defaults are baked.
func TestLoggingConfig_AbsentLeavesLoggingNil(t *testing.T) {
	spec := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Logging API", "version": "1.0.0"},
		"paths": {"/ping": {"get": {"operationId": "ping", "responses": {"200": {"description": "ok"}}}}}
	}`)

	preview, _, _, err := BuildProviderIR(spec, nil)
	if err != nil {
		t.Fatalf("BuildProviderIR() error = %v", err)
	}
	if preview.ClientIR.Logging != nil {
		t.Errorf("ClientIR.Logging = %+v, want nil without a logging config", preview.ClientIR.Logging)
	}
}

// TestClientConfig_PlumbedOntoClientIR asserts the generator.yaml client section
// populates the ClientIR fields the generator bakes into the generated client:
// base URL template, user agent, timeout, and retry settings.
func TestClientConfig_PlumbedOntoClientIR(t *testing.T) {
	spec := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Client API", "version": "1.0.0"},
		"paths": {"/ping": {"get": {"operationId": "ping", "responses": {"200": {"description": "ok"}}}}}
	}`)
	retries := 7
	cfg := &config.Config{Client: &config.ClientConfig{
		BaseURLTemplate: "https://api.example.com/v2",
		UserAgent:       "custom-agent",
		Timeout:         durPtr(90 * time.Second),
		RetryMax:        &retries,
		RetryWaitMin:    durPtr(2 * time.Second),
		RetryWaitMax:    durPtr(time.Minute),
	}}

	preview, _, _, err := BuildProviderIR(spec, cfg)
	if err != nil {
		t.Fatalf("BuildProviderIR() error = %v", err)
	}
	c := preview.ClientIR
	if c.BaseURL != "https://api.example.com/v2" {
		t.Errorf("BaseURL = %q, want %q", c.BaseURL, "https://api.example.com/v2")
	}
	if c.UserAgent != "custom-agent" {
		t.Errorf("UserAgent = %q, want %q", c.UserAgent, "custom-agent")
	}
	if c.Timeout == nil || *c.Timeout != 90*time.Second {
		t.Errorf("Timeout = %v, want 90s", c.Timeout)
	}
	if c.RetryMax == nil || *c.RetryMax != 7 {
		t.Errorf("RetryMax = %v, want 7", c.RetryMax)
	}
	if c.RetryWaitMin != 2*time.Second {
		t.Errorf("RetryWaitMin = %v, want 2s", c.RetryWaitMin)
	}
	if c.RetryWaitMax != time.Minute {
		t.Errorf("RetryWaitMax = %v, want 1m", c.RetryWaitMax)
	}
}

// TestClientConfig_AbsentLeavesClientIRZero asserts no client config leaves the
// ClientIR client fields at their zero values so the generator's
// clientConfigFromIR guards fall back to the defaults.
func TestClientConfig_AbsentLeavesClientIRZero(t *testing.T) {
	spec := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Client API", "version": "1.0.0"},
		"paths": {"/ping": {"get": {"operationId": "ping", "responses": {"200": {"description": "ok"}}}}}
	}`)

	preview, _, _, err := BuildProviderIR(spec, nil)
	if err != nil {
		t.Fatalf("BuildProviderIR() error = %v", err)
	}
	c := preview.ClientIR
	if c.BaseURL != "" || c.UserAgent != "" || c.Timeout != nil || c.RetryMax != nil {
		t.Errorf("ClientIR client fields = %+v, want zero values without a client config", c)
	}
}

// durPtr returns a *config.Duration for the given time.Duration.
func durPtr(d time.Duration) *config.Duration {
	dd := config.Duration(d)
	return &dd
}

// TestBuildProviderIR_NonLocalRefFailsLoud asserts that an inline spec cannot
// authorize filesystem access: its relative $ref must fail instead of being
// silently dropped into an empty schema.
func TestBuildProviderIR_NonLocalRefFailsLoud(t *testing.T) {
	spec := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "Bundled API", "version": "1.0.0"},
		"paths": {
			"/pets": {
				"post": {
					"operationId": "createPet",
					"requestBody": {"content": {"application/json": {"schema": {"$ref": "source/schemas/pet.json#/definitions/Pet"}}}},
					"responses": {"200": {"description": "ok"}}
				}
			}
		}
	}`)

	_, _, diags, err := BuildProviderIR(spec, nil)
	if err != nil {
		t.Fatalf("BuildProviderIR() error = %v", err)
	}
	if !diags.HasErrors() {
		t.Fatal("BuildProviderIR() diagnostics have no errors, want Non-local $ref error")
	}
	for _, d := range diags {
		if d.Severity == diagnostics.Error && d.Summary == "Non-local $ref" {
			return
		}
	}
	t.Errorf("BuildProviderIR() diagnostics = %v, want a Non-local $ref error", diags)
}

// TestBuildProviderIR_ProviderDescriptionOverride verifies that a
// generator.yaml provider.description overrides the spec's info.description,
// mirroring provider.name/version precedence. Without it, a custom provider
// description supplied in generator.yaml was silently dropped in favor of the
// spec's info.description.
func TestBuildProviderIR_ProviderDescriptionOverride(t *testing.T) {
	spec := []byte(`{
		"openapi": "3.0.1",
		"info": {"title": "MyCloud", "version": "1.0.0", "description": "Spec description."},
		"paths": {"/ping": {"get": {"operationId": "ping", "responses": {"200": {"description": "ok"}}}}}
	}`)

	cfg := &config.Config{
		Provider: config.ProviderConfig{
			Name:        "mycloud",
			Version:     "0.0.1",
			Description: "Custom provider description.",
		},
	}

	preview, _, _, err := BuildProviderIR(spec, cfg)
	if err != nil {
		t.Fatalf("BuildProviderIR() error = %v", err)
	}
	if preview.Description != "Custom provider description." {
		t.Errorf("provider Description = %q, want %q", preview.Description, "Custom provider description.")
	}

	// Without an override, the spec description is used.
	preview2, _, _, err := BuildProviderIR(spec, nil)
	if err != nil {
		t.Fatalf("BuildProviderIR() error = %v", err)
	}
	if preview2.Description != "Spec description." {
		t.Errorf("provider Description = %q, want %q", preview2.Description, "Spec description.")
	}
}

// TestMatchItemProperty locks in the heuristic that resolves an instance path
// parameter name to the item object property that holds its value. The path
// parameter and the item identifier commonly differ (SpaceTraders
// {shipSymbol} ↔ item "symbol"), and identity extraction must probe the item's
// actual JSON key.
func TestMatchItemProperty(t *testing.T) {
	props := map[string]transformer.SchemaSpec{
		"symbol":        {Type: "string"},
		"registration":  {Type: "object"},
		"factionSymbol": {Type: "string"},
	}
	tests := []struct {
		name  string
		param string
		want  string
	}{
		{"last camelCase word matches item property", "shipSymbol", "symbol"},
		{"exact match wins", "symbol", "symbol"},
		{"no match falls back to param name", "missingThing", "missingThing"},
		{"single word matches id", "id", "id"}, // id not in props → fallback to "id"
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := matchItemProperty(tc.param, props)
			if got != tc.want {
				t.Errorf("matchItemProperty(%q) = %q, want %q", tc.param, got, tc.want)
			}
		})
	}
}

// TestPairListResourceIdentities verifies the pairing pass copies a list
// resource's identity schema onto the managed resource that shares its type
// name, and skips list resources with no matching managed resource (they are
// not registered by the generator anyway).
func TestPairListResourceIdentities(t *testing.T) {
	identity := ir.ObjectSchemaIR{
		Attributes: []ir.AttributeIR{
			{Name: "ship_symbol", WireName: "symbol", Computed: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
		},
	}
	provider := &ir.ProviderIR{
		Resources: []ir.ResourceIR{
			{Name: "get_my_ships", TypeName: "space-traders-api_get_my_ships"},
		},
		ListResources: []ir.ListResourceIR{
			{
				Name:           "get_my_ships",
				TypeName:       "space-traders-api_get_my_ships",
				IdentitySchema: identity,
			},
			// Unpaired list resource: no managed resource of this type name.
			{
				Name:           "get_systems",
				TypeName:       "space-traders-api_get_systems",
				IdentitySchema: identity,
			},
		},
	}

	pairListResourceIdentities(provider)

	if provider.Resources[0].IdentitySchema == nil {
		t.Fatalf("expected managed resource to receive the paired list resource's identity schema")
	}
	got := provider.Resources[0].IdentitySchema
	if len(got.Attributes) != 1 || got.Attributes[0].Name != "ship_symbol" || got.Attributes[0].WireName != "symbol" {
		t.Errorf("IdentitySchema = %+v, want one ship_symbol attribute with WireName symbol", got)
	}
}

func TestWarnUnwritableManagedResource(t *testing.T) {
	computedOnly := ir.ResourceIR{
		FullName: "test_widget",
		Schema: ir.ObjectSchemaIR{
			Attributes: []ir.AttributeIR{
				{Name: "id", Computed: true},
				{Name: "name", Computed: true},
			},
		},
	}
	createNoBody := &transformer.Operation{OperationID: "createWidget"}

	t.Run("all-Computed with bodyless create warns", func(t *testing.T) {
		var diags diagnostics.Diagnostics
		warnUnwritableManagedResource(&diags, computedOnly, createNoBody)
		if len(diags) != 1 {
			t.Fatalf("expected 1 warning, got %d: %+v", len(diags), diags)
		}
		if diags[0].Severity != diagnostics.Warning {
			t.Errorf("expected Warning severity, got %v", diags[0].Severity)
		}
		if !strings.Contains(diags[0].Detail, "test_widget") || !strings.Contains(diags[0].Detail, "createWidget") {
			t.Errorf("warning should name the resource and create operation, got %q", diags[0].Detail)
		}
	})

	t.Run("writable attribute suppresses warning", func(t *testing.T) {
		writable := ir.ResourceIR{
			FullName: "test_widget",
			Schema: ir.ObjectSchemaIR{
				Attributes: []ir.AttributeIR{
					{Name: "id", Computed: true},
					{Name: "name", Required: true},
				},
			},
		}
		var diags diagnostics.Diagnostics
		warnUnwritableManagedResource(&diags, writable, createNoBody)
		if len(diags) != 0 {
			t.Errorf("expected no warning for a writable resource, got %+v", diags)
		}
	})

	t.Run("nil create still warns for all-Computed resource", func(t *testing.T) {
		var diags diagnostics.Diagnostics
		warnUnwritableManagedResource(&diags, computedOnly, nil)
		if len(diags) != 1 {
			t.Fatalf("expected 1 warning with nil create, got %d: %+v", len(diags), diags)
		}
	})
}

// TestDetectResponseInnerPath locks in the nested-create-response detection:
// a create/update response that wraps the resource under a named property (whose
// $ref matches the read response $ref) alongside side-effect objects resolves to
// that property name; a response that already is the resource, an ambiguous
// (zero or multiple) $ref match, or a missing $ref resolves to "" so the
// generator applies the body as-is and surfaces a clear diagnostic (fail-loud).
func TestDetectResponseInnerPath(t *testing.T) {
	ship := func() transformer.SchemaSpec {
		return transformer.SchemaSpec{Type: "object", RefName: "Ship", Properties: map[string]transformer.SchemaSpec{
			"symbol": {Type: "string"},
		}}
	}
	read := &transformer.Operation{ResponseSchema: ptr(ship())}

	t.Run("nested resource resolved", func(t *testing.T) {
		create := &transformer.Operation{ResponseSchema: &transformer.SchemaSpec{
			Type: "object",
			Properties: map[string]transformer.SchemaSpec{
				"ship":        {RefName: "Ship"},
				"agent":       {RefName: "Agent"},
				"transaction": {RefName: "ShipyardTransaction"},
			},
		}}
		if got := detectResponseInnerPath(create, read); got != "ship" {
			t.Fatalf("detectResponseInnerPath = %q, want %q", got, "ship")
		}
	})

	t.Run("response is the resource directly -> empty", func(t *testing.T) {
		create := &transformer.Operation{ResponseSchema: ptr(ship())}
		if got := detectResponseInnerPath(create, read); got != "" {
			t.Fatalf("detectResponseInnerPath = %q, want empty (create IS the resource)", got)
		}
	})

	t.Run("no read refname -> empty", func(t *testing.T) {
		readNoRef := &transformer.Operation{ResponseSchema: &transformer.SchemaSpec{Type: "object", Properties: map[string]transformer.SchemaSpec{"symbol": {Type: "string"}}}}
		create := &transformer.Operation{ResponseSchema: &transformer.SchemaSpec{Type: "object", Properties: map[string]transformer.SchemaSpec{"ship": {RefName: "Ship"}}}}
		if got := detectResponseInnerPath(create, readNoRef); got != "" {
			t.Fatalf("detectResponseInnerPath = %q, want empty (no read RefName to match)", got)
		}
	})

	t.Run("no matching property -> empty", func(t *testing.T) {
		create := &transformer.Operation{ResponseSchema: &transformer.SchemaSpec{Type: "object", Properties: map[string]transformer.SchemaSpec{
			"agent":       {RefName: "Agent"},
			"transaction": {RefName: "ShipyardTransaction"},
		}}}
		if got := detectResponseInnerPath(create, read); got != "" {
			t.Fatalf("detectResponseInnerPath = %q, want empty (no property refs Ship)", got)
		}
	})

	t.Run("ambiguous multiple matches -> empty", func(t *testing.T) {
		create := &transformer.Operation{ResponseSchema: &transformer.SchemaSpec{Type: "object", Properties: map[string]transformer.SchemaSpec{
			"ship":  {RefName: "Ship"},
			"ship2": {RefName: "Ship"},
		}}}
		if got := detectResponseInnerPath(create, read); got != "" {
			t.Fatalf("detectResponseInnerPath = %q, want empty (ambiguous)", got)
		}
	})

	t.Run("nil operations -> empty", func(t *testing.T) {
		if got := detectResponseInnerPath(nil, read); got != "" {
			t.Fatalf("detectResponseInnerPath(nil, read) = %q, want empty", got)
		}
		if got := detectResponseInnerPath(&transformer.Operation{}, nil); got != "" {
			t.Fatalf("detectResponseInnerPath(create, nil) = %q, want empty", got)
		}
	})
}

// ptr is a small helper returning the address of its argument, used to build
// *transformer.SchemaSpec values in tests.
func ptr[T any](v T) *T { return &v }
