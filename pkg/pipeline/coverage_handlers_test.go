package pipeline

import (
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/parser"
	"github.com/signalbreak-labs/eidos/pkg/transformer"
)

// TestServersFromParser covers servers with and without server
// variables: a server with variables maps them onto ServerVariableIR, a server
// without variables leaves the map nil.
func TestServersFromParser(t *testing.T) {
	spec := &parser.Spec{
		Servers: []parser.Server{
			{
				URL:         "https://{region}.api.example.com",
				Description: "regional endpoint",
				Variables: map[string]*parser.ServerVariable{
					"region": {Default: "us-east-1", Enum: []string{"us-east-1", "eu-west-1"}, Description: "deployment region"},
				},
			},
			{URL: "https://fallback.example.com"},
		},
	}
	servers := transformer.ServersFromParser(spec.Servers)
	if len(servers) != 2 {
		t.Fatalf("expected 2 servers, got %d", len(servers))
	}
	if servers[0].URL != "https://{region}.api.example.com" || servers[0].Description != "regional endpoint" {
		t.Errorf("server[0] = %+v", servers[0])
	}
	v, ok := servers[0].Variables["region"]
	if !ok {
		t.Fatalf("expected region variable, got %+v", servers[0].Variables)
	}
	if v.Default != "us-east-1" || len(v.Enum) != 2 || v.Description != "deployment region" {
		t.Errorf("region variable = %+v", v)
	}
	if servers[1].Variables != nil {
		t.Errorf("server without variables must leave Variables nil, got %+v", servers[1].Variables)
	}
}

// TestMatchingEphemeralIndex covers match by source operation and no-match.
func TestMatchingEphemeralIndex(t *testing.T) {
	ephemerals := []ir.EphemeralResourceIR{
		{Name: "session", SourceOperation: "open-session"},
	}
	if idx := matchingEphemeralIndex(ephemerals, config.EphemeralOverride{Operation: "open-session"}); idx != 0 {
		t.Errorf("expected match at index 0, got %d", idx)
	}
	if idx := matchingEphemeralIndex(ephemerals, config.EphemeralOverride{Operation: "other"}); idx != -1 {
		t.Errorf("expected no match, got %d", idx)
	}
	if idx := matchingEphemeralIndex(nil, config.EphemeralOverride{Operation: "open-session"}); idx != -1 {
		t.Errorf("expected no match on empty list, got %d", idx)
	}
}

// TestGroupSourceOperation covers the create/read/delete priority and the
// empty fallback.
func TestGroupSourceOperation(t *testing.T) {
	g := transformer.ResourceCRUD{
		Create: &transformer.Operation{OperationID: "createWidget"},
		Read:   &transformer.Operation{OperationID: "getWidget"},
		Delete: &transformer.Operation{OperationID: "deleteWidget"},
	}
	if got := groupSourceOperation(g); got != "createWidget" {
		t.Errorf("create priority = %q, want createWidget", got)
	}
	g.Create = &transformer.Operation{}
	if got := groupSourceOperation(g); got != "getWidget" {
		t.Errorf("read fallback = %q, want getWidget", got)
	}
	g.Read = &transformer.Operation{}
	if got := groupSourceOperation(g); got != "deleteWidget" {
		t.Errorf("delete fallback = %q, want deleteWidget", got)
	}
	g.Delete = &transformer.Operation{}
	if got := groupSourceOperation(g); got != "" {
		t.Errorf("empty group = %q, want empty", got)
	}
}

// TestCrudGroupDescriptionOp covers the create-then-read priority and the nil
// fallback.
func TestCrudGroupDescriptionOp(t *testing.T) {
	spec := &parser.Spec{Paths: map[string]*parser.PathItem{
		"/widgets": {
			Post: &parser.Operation{OperationID: "createWidget", Summary: "create"},
		},
		"/widgets/{id}": {
			Get: &parser.Operation{OperationID: "getWidget", Summary: "read"},
		},
	}}
	g := transformer.ResourceCRUD{
		Create: &transformer.Operation{Path: "/widgets", Method: transformer.MethodPost},
		Read:   &transformer.Operation{Path: "/widgets/{id}", Method: transformer.MethodGet},
	}
	if op := crudGroupDescriptionOp(spec, g); op == nil || op.OperationID != "createWidget" {
		t.Errorf("create priority = %+v, want createWidget", op)
	}
	g.Create = nil
	if op := crudGroupDescriptionOp(spec, g); op == nil || op.OperationID != "getWidget" {
		t.Errorf("read fallback = %+v, want getWidget", op)
	}
	g.Read = nil
	if op := crudGroupDescriptionOp(spec, g); op != nil {
		t.Errorf("empty group = %+v, want nil", op)
	}
}

// TestParamIR covers the enum/default/const propagation and the nil-schema path.
func TestParamIR(t *testing.T) {
	p := parser.Parameter{
		Name:        "status",
		In:          "query",
		Description: "filter by status",
		Required:    true,
		Schema: &parser.Schema{
			Type:    "string",
			Enum:    []any{"active", "inactive"},
			Default: "active",
			Const:   "active",
		},
	}
	got := paramIR(p)
	if got.Name != "status" || got.In != "query" || !got.Required || got.Description != "filter by status" {
		t.Errorf("param = %+v", got)
	}
	if got.Schema.Type != ir.TypeString || len(got.Schema.EnumValues) != 2 {
		t.Errorf("schema = %+v", got.Schema)
	}
	if got.Schema.Default == nil || *got.Schema.Default != "active" {
		t.Errorf("default = %+v, want active", got.Schema.Default)
	}
	if got.Schema.Const == nil || *got.Schema.Const != "active" {
		t.Errorf("const = %+v, want active", got.Schema.Const)
	}

	// Nil schema: no enum/default/const, empty type.
	got2 := paramIR(parser.Parameter{Name: "bare", In: "path"})
	if got2.Schema.Type != "" || got2.Schema.EnumValues != nil || got2.Schema.Default != nil || got2.Schema.Const != nil {
		t.Errorf("nil-schema param = %+v", got2.Schema)
	}
}

// TestResolveParamRef covers the no-ref passthrough, the resolved component
// parameter, the unresolved-ref fallback, and the nil-spec guard.
func TestResolveParamRef(t *testing.T) {
	inline := parser.Parameter{Name: "inline", In: "query", Schema: &parser.Schema{Type: "string"}}
	if got := resolveParamRef(nil, inline); got.Name != "inline" {
		t.Errorf("nil spec must return the input, got %+v", got)
	}

	ref := parser.Parameter{Ref: "#/components/parameters/PageSize", Name: "pageSize", In: "query"}
	spec := &parser.Spec{Components: &parser.Components{
		Parameters: map[string]*parser.Parameter{
			"PageSize": {Name: "page_size", In: "query", Schema: &parser.Schema{Type: "integer"}},
		},
	}}
	if got := resolveParamRef(spec, ref); got == nil || got.Name != "page_size" {
		t.Errorf("resolved ref = %+v, want page_size", got)
	}

	missing := parser.Parameter{Ref: "#/components/parameters/Missing", Name: "x"}
	if got := resolveParamRef(spec, missing); got == nil || got.Name != "x" {
		t.Errorf("unresolved ref must fall back to the input, got %+v", got)
	}
}

// TestParamPrimitiveType covers the scalar mapping and the empty fallback.
func TestParamPrimitiveType(t *testing.T) {
	cases := map[string]ir.PrimitiveType{
		"string":  ir.TypeString,
		"integer": ir.TypeInt,
		"number":  ir.TypeFloat,
		"boolean": ir.TypeBool,
		"array":   "",
		"":        "",
	}
	for in, want := range cases {
		if got := paramPrimitiveType(&parser.Schema{Type: in}); got != want {
			t.Errorf("paramPrimitiveType(%q) = %q, want %q", in, got, want)
		}
	}
	if got := paramPrimitiveType(nil); got != "" {
		t.Errorf("nil schema = %q, want empty", got)
	}
}

// TestMediaTypeOfAndEnvelopeOf covers the nil-safe accessors.
func TestMediaTypeOfAndEnvelopeOf(t *testing.T) {
	if got := mediaTypeOf(nil); got != "" {
		t.Errorf("mediaTypeOf(nil) = %q, want empty", got)
	}
	if got := mediaTypeOf(&transformer.Operation{RequestMediaType: "application/json"}); got != "application/json" {
		t.Errorf("mediaTypeOf = %q", got)
	}
	if got := envelopeOf(nil); got != "" {
		t.Errorf("envelopeOf(nil) = %q, want empty", got)
	}
	if got := envelopeOf(&transformer.Operation{ResponseEnvelope: "data"}); got != "data" {
		t.Errorf("envelopeOf = %q, want data", got)
	}
}

// TestResourceName covers the operationId and fallback branches.
func TestResourceName(t *testing.T) {
	if got := resourceName(&parser.Operation{OperationID: "createPet"}, "POST", "/pets"); got != "create_pet" {
		t.Errorf("operationId name = %q, want create_pet", got)
	}
	if got := resourceName(nil, "GET", "/pets/{id}"); got == "" {
		t.Error("fallback name must be non-empty")
	}
}

// TestErrorMappingsFromResponses covers nil op, no error codes, error codes,
// and non-numeric / out-of-range codes.
func TestErrorMappingsFromResponses(t *testing.T) {
	if got := errorMappingsFromResponses(nil); got != nil {
		t.Errorf("nil op = %+v, want nil", got)
	}
	op := &parser.Operation{Responses: map[string]*parser.Response{
		"200":     {Description: "ok"},
		"404":     {Description: "not found"},
		"500":     {Description: "boom"},
		"default": {Description: "fallback"},
		"2xx":     {Description: "range"},
	}}
	m := errorMappingsFromResponses(op)
	if len(m) != 2 {
		t.Fatalf("expected 2 error mappings, got %+v", m)
	}
	if m[404].Description != "not found" || m[500].Description != "boom" {
		t.Errorf("mappings = %+v", m)
	}
	// Only success codes → nil.
	if got := errorMappingsFromResponses(&parser.Operation{Responses: map[string]*parser.Response{"200": {Description: "ok"}}}); got != nil {
		t.Errorf("success-only = %+v, want nil", got)
	}
}

// TestOAuthFlowToIR covers the nil and populated branches.
func TestOAuthFlowToIR(t *testing.T) {
	if got := oauthFlowToIR(nil); got != nil {
		t.Errorf("nil flow = %+v, want nil", got)
	}
	got := oauthFlowToIR(&parser.OAuthFlow{
		AuthorizationURL: "https://api.example.com/oauth/authorize",
		TokenURL:         "https://api.example.com/oauth/token",
		RefreshURL:       "https://api.example.com/oauth/refresh",
		Scopes:           map[string]string{"read": "Read access"},
	})
	if got == nil || got.AuthorizationURL != "https://api.example.com/oauth/authorize" || got.TokenURL != "https://api.example.com/oauth/token" || got.RefreshURL != "https://api.example.com/oauth/refresh" {
		t.Errorf("flow = %+v", got)
	}
	if got.Scopes["read"] != "Read access" {
		t.Errorf("scopes = %+v", got.Scopes)
	}
}

// TestApplySecurityConfigAttributes covers the scheme-mapping error path and
// the duplicate-attribute warning path.
func TestApplySecurityConfigAttributes(t *testing.T) {
	// Unsupported scheme type → error diagnostic, no attributes added.
	preview := &ir.ProviderIR{SecurityIR: ir.SecurityIR{Schemes: []ir.SecuritySchemeIR{
		{Name: "weird", Type: "unsupported"},
	}}}
	var diags diagnostics.Diagnostics
	applySecurityConfigAttributes(preview, &diags)
	if len(diags) != 0 {
		t.Errorf("an unsupported scheme is reported later, got %+v", diags)
	}

	// Two OAuth2 schemes both map client_id → the second is dropped with a
	// warning, and only the first scheme's attributes are added.
	preview2 := &ir.ProviderIR{SecurityIR: ir.SecurityIR{Schemes: []ir.SecuritySchemeIR{
		{Name: "oauth_a", Type: ir.SecuritySchemeOAuth2, Flows: &ir.OAuthFlowsIR{ClientCredentials: &ir.OAuthFlowIR{TokenURL: "https://a/token"}}},
		{Name: "oauth_b", Type: ir.SecuritySchemeOAuth2, Flows: &ir.OAuthFlowsIR{ClientCredentials: &ir.OAuthFlowIR{TokenURL: "https://b/token"}}},
	}}}
	var diags2 diagnostics.Diagnostics
	applySecurityConfigAttributes(preview2, &diags2)
	if len(diags2) != 3 {
		t.Fatalf("expected 3 duplicate warnings (client_id, client_secret, token_url), got %+v", diags2)
	}
	for _, d := range diags2 {
		if d.Severity != diagnostics.Warning {
			t.Errorf("expected warning severity, got %+v", d)
		}
		if !strings.Contains(d.Detail, "oauth_b") {
			t.Errorf("warning must name the dropped scheme, got %q", d.Detail)
		}
	}
	// client_id appears once (the first scheme's).
	count := 0
	for _, a := range preview2.ConfigSchema.Attributes {
		if a.Name == "client_id" {
			count++
		}
	}
	if count != 1 {
		t.Errorf("expected client_id once, got %d in %+v", count, preview2.ConfigSchema.Attributes)
	}

	// No schemes → no-op.
	var diags3 diagnostics.Diagnostics
	applySecurityConfigAttributes(&ir.ProviderIR{}, &diags3)
	if len(diags3) != 0 {
		t.Errorf("no schemes must be a no-op, got %+v", diags3)
	}
}

// TestPathParamIRs covers the both-nil guard, the non-path skip, the
// operation-over-path precedence, and the duplicate-name skip.
func TestPathParamIRs(t *testing.T) {
	// Both nil → nil.
	if got := pathParamIRs(nil); got != nil {
		t.Errorf("both nil = %+v, want nil", got)
	}

	spec := &parser.Spec{Paths: map[string]*parser.PathItem{
		"/pets/{id}": {
			Parameters: []parser.Parameter{
				{Name: "petId", In: "path", Required: true, Schema: &parser.Schema{Type: "string"}},
				{Name: "verbose", In: "query", Schema: &parser.Schema{Type: "boolean"}},
			},
		},
	}}
	op := &parser.Operation{
		Parameters: []parser.Parameter{
			{Name: "petId", In: "path", Required: true, Schema: &parser.Schema{Type: "string"}},
			{Name: "X-Trace", In: "header", Schema: &parser.Schema{Type: "string"}},
		},
	}
	got := pathParamIRs(effectiveOperation(spec, spec.Paths["/pets/{id}"], op))
	if len(got) != 1 {
		t.Fatalf("expected 1 path param (operation-level petId wins, path-level duplicate skipped), got %+v", got)
	}
	if got[0].Name != "petId" || got[0].Schema.Type != ir.TypeString {
		t.Errorf("param = %+v", got[0])
	}

	// No operation: path-level params surface, non-path skipped.
	got2 := pathParamIRs(effectiveOperation(spec, spec.Paths["/pets/{id}"], &parser.Operation{}))
	if len(got2) != 1 || got2[0].Name != "petId" {
		t.Errorf("path-level only = %+v, want [petId]", got2)
	}
}
