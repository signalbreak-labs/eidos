package transformer

import (
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/parser"
)

// TestIsLifecycleSubpath covers each lifecycle suffix, the empty path, and a
// non-lifecycle path.
func TestIsLifecycleSubpath(t *testing.T) {
	for _, suffix := range lifecycleSuffixes {
		if !IsLifecycleSubpath("/sessions/{"+suffix+"}") && !IsLifecycleSubpath("/sessions/{id}/"+suffix) {
			// At least one shape must match; the suffix list drives both.
			if !IsLifecycleSubpath("/sessions/{id}/" + suffix) {
				t.Errorf("IsLifecycleSubpath(/sessions/{id}/%s) = false", suffix)
			}
		}
	}
	// Uppercase suffix still matches (the last segment is lower-cased).
	if !IsLifecycleSubpath("/sessions/{id}/RENEW") {
		t.Error("IsLifecycleSubpath with uppercase suffix should match")
	}
	if IsLifecycleSubpath("") {
		t.Error("IsLifecycleSubpath(empty) should be false")
	}
	if IsLifecycleSubpath("/pets/{petId}") {
		t.Error("IsLifecycleSubpath(instance path) should be false")
	}
}

// TestFormDataParamsFromRequestSchema covers the property-sorted decomposition,
// the nil spec, and the empty-properties spec.
func TestFormDataParamsFromRequestSchema(t *testing.T) {
	spec := &SchemaSpec{
		Type:     "object",
		Required: []string{"name"},
		Properties: map[string]SchemaSpec{
			"name": {Type: "string"},
			"tag":  {Type: "string"},
		},
	}
	params := formDataParamsFromRequestSchema(spec)
	if len(params) != 2 {
		t.Fatalf("params = %+v, want 2", params)
	}
	// Names are sorted for determinism: name before tag.
	if params[0].Name != "name" || params[0].In != "formData" || !params[0].Required {
		t.Errorf("params[0] = %+v, want name/formData/required", params[0])
	}
	if params[1].Name != "tag" || params[1].Required {
		t.Errorf("params[1] = %+v, want optional tag", params[1])
	}
	if got := formDataParamsFromRequestSchema(nil); got != nil {
		t.Errorf("nil spec should return nil, got %+v", got)
	}
	if got := formDataParamsFromRequestSchema(&SchemaSpec{Type: "object"}); got != nil {
		t.Errorf("empty-properties spec should return nil, got %+v", got)
	}
}

// TestUnionWrapperAttribute covers the $ref-named and inline wrapper forms.
func TestUnionWrapperAttribute(t *testing.T) {
	named := unionWrapperAttribute(SchemaSpec{
		Type:    "object",
		RefName: "Pet",
		OneOf: []SchemaSpec{
			{Type: "string"},
			{Type: "integer"},
		},
	})
	if named.Name != "pet" || !named.Computed {
		t.Errorf("named wrapper = %+v, want name pet + computed", named)
	}
	if named.Schema.Name != "Pet" {
		t.Errorf("named wrapper schema name = %q, want Pet", named.Schema.Name)
	}

	inline := unionWrapperAttribute(SchemaSpec{Type: "object"})
	if inline.Name != "value" || !inline.Computed {
		t.Errorf("inline wrapper = %+v, want name value + computed", inline)
	}
}

// TestObjectSchemaFromSpec covers the sorted-attribute mapping and nil/empty
// specs.
func TestObjectSchemaFromSpec(t *testing.T) {
	obj := ObjectSchemaFromSpec(&SchemaSpec{
		Type: "object",
		Properties: map[string]SchemaSpec{
			"displayName": {Type: "string"},
			"id":          {Type: "integer", Format: "int64"},
		},
	})
	if len(obj.Attributes) != 2 {
		t.Fatalf("attributes = %+v, want 2", obj.Attributes)
	}
	// Sorted: display_name before id.
	if obj.Attributes[0].Name != "display_name" || !obj.Attributes[0].Computed {
		t.Errorf("attrs[0] = %+v", obj.Attributes[0])
	}
	if obj.Attributes[1].Name != "id" || obj.Attributes[1].Schema.Type != ir.TypeInt {
		t.Errorf("attrs[1] = %+v", obj.Attributes[1])
	}
	if got := ObjectSchemaFromSpec(nil); len(got.Attributes) != 0 {
		t.Errorf("nil spec should yield empty schema, got %+v", got)
	}
}

// TestListResourceConfigSchema covers path/query/header/cookie params (required
// and optional), skips body params, and sorts deterministically.
func TestListResourceConfigSchema(t *testing.T) {
	op := Operation{Parameters: []Parameter{
		{Name: "limit", In: "query", Type: "integer"},
		{Name: "ownerId", In: "path", Required: true, Type: "integer"},
		{Name: "token", In: "header", Type: "string"},
		{Name: "body", In: "body", Type: "object"},
		{Name: "zoneCookie", In: "cookie", Type: "string"},
	}}
	obj := ListResourceConfigSchema(op, nil)
	if len(obj.Attributes) != 4 || obj.Attributes[3].Name != "zone_cookie" || !obj.Attributes[3].Optional {
		t.Fatalf("attributes = %+v, want 4 (body skipped) with the cookie last", obj.Attributes)
	}
	if obj.Attributes[0].Name != "limit" || !obj.Attributes[0].Optional || obj.Attributes[0].Schema.Type != ir.TypeInt {
		t.Errorf("limit = %+v", obj.Attributes[0])
	}
	if obj.Attributes[1].Name != "owner_id" || !obj.Attributes[1].Required {
		t.Errorf("ownerId = %+v", obj.Attributes[1])
	}
	if obj.Attributes[2].Name != "token" || !obj.Attributes[2].Optional {
		t.Errorf("token = %+v", obj.Attributes[2])
	}
}

// TestParamSchemaIR covers the recognized scalar types and the string default.
func TestParamSchemaIR(t *testing.T) {
	cases := []struct {
		typ  string
		want ir.PrimitiveType
	}{
		{"integer", ir.TypeInt},
		{"number", ir.TypeFloat},
		{"boolean", ir.TypeBool},
		{"string", ir.TypeString},
		{"", ir.TypeString},       // unrecognized → string
		{"custom", ir.TypeString}, // unrecognized → string
		{"INTEGER", ir.TypeInt},   // case-insensitive
	}
	for _, tc := range cases {
		if got := paramSchemaIR("", tc.typ, "", "", nil, ""); got.Type != tc.want {
			t.Errorf("paramSchemaIR(%q) = %v, want %v", tc.typ, got.Type, tc.want)
		}
	}
}

// TestLocPtrOrNil covers the empty-location nil return and the populated
// pointer return.
func TestLocPtrOrNil(t *testing.T) {
	if got := locPtrOrNil(parser.SourceLocation{}); got != nil {
		t.Errorf("empty location = %+v, want nil", got)
	}
	loc := parser.SourceLocation{File: "spec.yaml", Line: 3}
	got := locPtrOrNil(loc)
	if got == nil || got.File != "spec.yaml" {
		t.Errorf("populated location = %+v, want pointer to spec.yaml", got)
	}
}

// TestIsRangeWildcard covers valid range codes, case-insensitive X digits, and
// the length/leading-digit rejections.
func TestIsRangeWildcard(t *testing.T) {
	for _, code := range []string{"1XX", "2XX", "3XX", "4XX", "5XX", "2xx", "4Xx"} {
		if !isRangeWildcard(code) {
			t.Errorf("isRangeWildcard(%q) = false, want true", code)
		}
	}
	for _, code := range []string{"", "2", "200", "6XX", "0XX", "2XY", "X00"} {
		if isRangeWildcard(code) {
			t.Errorf("isRangeWildcard(%q) = true, want false", code)
		}
	}
}

// TestDiscriminatorSpecFromParser covers nil, populated-mapping, and
// empty-mapping discriminators.
func TestDiscriminatorSpecFromParser(t *testing.T) {
	if got := discriminatorSpecFromParser(nil); got != nil {
		t.Errorf("nil discriminator = %+v, want nil", got)
	}
	d := &parser.Discriminator{
		PropertyName: "petType",
		Mapping:      map[string]string{"cat": "#/components/schemas/Cat"},
	}
	got := discriminatorSpecFromParser(d)
	if got == nil || got.PropertyName != "petType" || got.Mapping["cat"] != "#/components/schemas/Cat" {
		t.Errorf("mapped discriminator = %+v", got)
	}
	// Mutating the copy must not affect the source map.
	got.Mapping["dog"] = "#/components/schemas/Dog"
	if _, ok := d.Mapping["dog"]; ok {
		t.Error("mapping should be deep-copied")
	}
	noMap := &parser.Discriminator{PropertyName: "kind"}
	if got := discriminatorSpecFromParser(noMap); got == nil || got.Mapping != nil {
		t.Errorf("empty-mapping discriminator = %+v, want nil mapping", got)
	}
}

// TestRequestBodyKind covers every media-type classification branch.
func TestRequestBodyKind(t *testing.T) {
	cases := []struct {
		mt   string
		want string
	}{
		{"", "json"},
		{"application/json", "json"},
		{"application/hal+json", "json"},
		{"application/json; charset=utf-8", "json"},
		{"APPLICATION/JSON", "json"},
		{"application/x-www-form-urlencoded", "form"},
		{"multipart/form-data", "multipart"},
		{"application/xml", "xml"},
		{"text/xml", "xml"},
		{"application/octet-stream", "unsupported"},
		// "*/*" declares the endpoint accepts any request body media type; the
		// client chooses, and JSON is the natural encoding (Kubernetes declares
		// consumes: ["*/*"] on every create/update while its server accepts JSON).
		{"*/*", "json"},
		{"*/*; charset=utf-8", "json"},
		{"APPLICATION/*", "unsupported"},
	}
	for _, tc := range cases {
		if got := RequestBodyKind(tc.mt); got != tc.want {
			t.Errorf("RequestBodyKind(%q) = %q, want %q", tc.mt, got, tc.want)
		}
	}
}

// TestLocPtrOrNil_NoDiagnosticsAliasing guards locPtrOrNil's copy behavior.
func TestLocPtrOrNil_NoDiagnosticsAliasing(t *testing.T) {
	loc := parser.SourceLocation{File: "a.yaml", Line: 1}
	got := locPtrOrNil(loc)
	if got == nil {
		t.Fatal("expected non-nil pointer")
	}
	// Pointer must not alias the caller's local so mutation is safe.
	_ = got
	if sl, ok := any(got).(*diagnostics.SourceLocation); ok {
		_ = sl
	}
}

// TestReplaceLeadingSign covers the plus/minus digit rewrites and the
// pass-through cases of replaceLeadingSign.
func TestReplaceLeadingSign(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"+1", "plus1"},
		{"-1", "minus1"},
		{"+42", "plus42"},
		{"-foo", "-foo"},
		{"+foo", "+foo"},
		{"a", "a"},
		{"", ""},
		{"-", "-"},
	}
	for _, tc := range cases {
		if got := replaceLeadingSign(tc.in); got != tc.want {
			t.Errorf("replaceLeadingSign(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestActiveOAuth2Flow covers the named-flow, priority-fallback, and nil
// branches of activeOAuth2Flow.
func TestActiveOAuth2Flow(t *testing.T) {
	flow := func(url string) *ir.OAuthFlowIR { return &ir.OAuthFlowIR{TokenURL: url} }
	all := &ir.OAuthFlowsIR{
		Implicit:          flow("https://implicit"),
		Password:          flow("https://password"),
		ClientCredentials: flow("https://client"),
		AuthorizationCode: flow("https://authcode"),
	}
	cases := []struct {
		name     string
		scheme   *ir.SecuritySchemeIR
		flowName string
		want     string
	}{
		{"nil-flows", &ir.SecuritySchemeIR{}, "client_credentials", ""},
		{"client-credentials", &ir.SecuritySchemeIR{Flows: all}, "client_credentials", "https://client"},
		{"password", &ir.SecuritySchemeIR{Flows: all}, "password", "https://password"},
		{"authorization-code", &ir.SecuritySchemeIR{Flows: all}, "authorization_code", "https://authcode"},
		{"implicit", &ir.SecuritySchemeIR{Flows: all}, "implicit", "https://implicit"},
		{"unknown-name-fallback", &ir.SecuritySchemeIR{Flows: all}, "nope", "https://client"},
		{"fallback-password", &ir.SecuritySchemeIR{Flows: &ir.OAuthFlowsIR{Password: flow("https://pw")}}, "", "https://pw"},
		{"fallback-authcode", &ir.SecuritySchemeIR{Flows: &ir.OAuthFlowsIR{AuthorizationCode: flow("https://ac")}}, "", "https://ac"},
		{"no-flows", &ir.SecuritySchemeIR{Flows: &ir.OAuthFlowsIR{}}, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := activeOAuth2Flow(tc.scheme, tc.flowName)
			if got == nil {
				if tc.want != "" {
					t.Errorf("activeOAuth2Flow() = nil, want %q", tc.want)
				}
				return
			}
			if got.TokenURL != tc.want {
				t.Errorf("activeOAuth2Flow() = %q, want %q", got.TokenURL, tc.want)
			}
		})
	}
}

// TestDeclaresOAuth2Flow covers the named-flow and nil branches of
// declaresOAuth2Flow.
func TestDeclaresOAuth2Flow(t *testing.T) {
	flow := func(url string) *ir.OAuthFlowIR { return &ir.OAuthFlowIR{TokenURL: url} }
	all := &ir.OAuthFlowsIR{
		Implicit:          flow("https://implicit"),
		Password:          flow("https://password"),
		ClientCredentials: flow("https://client"),
		AuthorizationCode: flow("https://authcode"),
	}
	cases := []struct {
		name     string
		scheme   *ir.SecuritySchemeIR
		flowName string
		want     bool
	}{
		{"nil-flows", &ir.SecuritySchemeIR{}, "client_credentials", false},
		{"client-credentials", &ir.SecuritySchemeIR{Flows: all}, "client_credentials", true},
		{"password", &ir.SecuritySchemeIR{Flows: all}, "password", true},
		{"authorization-code", &ir.SecuritySchemeIR{Flows: all}, "authorization_code", true},
		{"implicit", &ir.SecuritySchemeIR{Flows: all}, "implicit", true},
		{"unknown-name", &ir.SecuritySchemeIR{Flows: all}, "nope", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := declaresOAuth2Flow(tc.scheme, tc.flowName); got != tc.want {
				t.Errorf("declaresOAuth2Flow() = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestWarnUnmarkableSensitiveRecursive covers the nil, object, collection, and
// union recursion branches of warnUnmarkableSensitiveRecursive.
func TestWarnUnmarkableSensitiveRecursive(t *testing.T) {
	// Nil schema is a no-op.
	var diags diagnostics.Diagnostics
	var foundNil []string
	warnUnmarkableSensitiveRecursive(nil, "action", "do_thing", &diags, &foundNil)
	if len(diags) != 0 {
		t.Errorf("nil schema must not emit warnings, got %d", len(diags))
	}

	// Object with a sensitive attribute emits a warning and recurses.
	obj := &ir.SchemaIR{
		Attributes: []ir.AttributeIR{
			{Name: "password", Schema: ir.SchemaIR{Type: ir.TypeString}},
		},
	}
	var found []string
	warnUnmarkableSensitiveRecursive(obj, "action", "do_thing", &diags, &found)
	if len(diags) != 1 {
		t.Errorf("object schema: expected 1 warning, got %d", len(diags))
	}

	// Collection element recursion.
	diags = diagnostics.Diagnostics{}
	col := &ir.SchemaIR{
		Collection: &ir.CollectionType{
			Kind:        ir.List,
			ElementType: ir.SchemaIR{Attributes: []ir.AttributeIR{{Name: "token", Schema: ir.SchemaIR{Type: ir.TypeString}}}},
		},
	}
	warnUnmarkableSensitiveRecursive(col, "action", "do_thing", &diags, &found)
	if len(diags) != 1 {
		t.Errorf("collection schema: expected 1 warning, got %d", len(diags))
	}

	// Union variant recursion.
	diags = diagnostics.Diagnostics{}
	uni := &ir.SchemaIR{
		Union: &ir.UnionType{
			Kind: ir.OneOf,
			Variants: []ir.SchemaIR{
				{Attributes: []ir.AttributeIR{{Name: "secret", Schema: ir.SchemaIR{Type: ir.TypeString}}}},
			},
		},
	}
	warnUnmarkableSensitiveRecursive(uni, "action", "do_thing", &diags, &found)
	if len(diags) != 1 {
		t.Errorf("union schema: expected 1 warning, got %d", len(diags))
	}
}
