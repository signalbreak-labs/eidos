package pipeline

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/parser"
	"github.com/signalbreak-labs/eidos/pkg/transformer"
)

// TestLooksLikeSpecRoot drives the non-map, nil-key, and non-string-key branches
// of looksLikeSpecRoot.
func TestLooksLikeSpecRoot(t *testing.T) {
	if looksLikeSpecRoot(&parser.SequenceNode{}) {
		t.Error("a sequence must not look like a spec root")
	}
	// A nil key is skipped; the openapi key still matches.
	m := &parser.MapNode{Entries: []parser.MapEntry{
		{Key: nil, Value: &parser.ScalarNode{Value: "x"}},
		{Key: &parser.ScalarNode{Value: "openapi"}, Value: &parser.ScalarNode{Value: "3.0.0"}},
	}}
	if !looksLikeSpecRoot(m) {
		t.Error("map with an openapi key must look like a spec root")
	}
	// A non-string key value is skipped; the swagger key still matches.
	m2 := &parser.MapNode{Entries: []parser.MapEntry{
		{Key: &parser.ScalarNode{Value: 42}, Value: &parser.ScalarNode{Value: "x"}},
		{Key: &parser.ScalarNode{Value: "swagger"}, Value: &parser.ScalarNode{Value: "2.0"}},
	}}
	if !looksLikeSpecRoot(m2) {
		t.Error("map with a swagger key must look like a spec root")
	}
	// No version key → false.
	if looksLikeSpecRoot(&parser.MapNode{Entries: []parser.MapEntry{
		{Key: &parser.ScalarNode{Value: "a"}, Value: &parser.ScalarNode{Value: "1"}},
	}}) {
		t.Error("map without a version key must not look like a spec root")
	}
}

// TestParseSpec_UnknownVersion drives the ConvertForVersion error branch of
// ParseSpec: a document that parses but declares no OpenAPI version.
func TestParseSpec_UnknownVersion(t *testing.T) {
	_, _, err := Source{Data: []byte("a: 1\n")}.Parse()
	if err == nil {
		t.Fatal("expected an error for a spec with no version key")
	}
	if !strings.Contains(err.Error(), "unsupported or unknown OpenAPI version") {
		t.Errorf("error %q does not mention the version", err)
	}
}

// TestApplyOperationFilters_NilCfg drives the cfg == nil guard of
// applyOperationFilters.
func TestApplyOperationFilters_NilCfg(t *testing.T) {
	if got := applyOperationFilters(&parser.Spec{}, nil); got != nil {
		t.Errorf("nil cfg = %+v, want nil", got)
	}
}

// TestApplyOperationFilters_Dropped drives the dropped > 0 branch: a
// skip_operations entry that removes an operation yields an Info diagnostic.
func TestApplyOperationFilters_Dropped(t *testing.T) {
	spec := &parser.Spec{Paths: map[string]*parser.PathItem{
		"/pets": {Get: &parser.Operation{OperationID: "listPets"}},
	}}
	cfg := &config.Config{SkipOperations: []string{"listPets"}}
	diags := applyOperationFilters(spec, cfg)
	if len(diags) != 1 || diags[0].Severity != diagnostics.Info {
		t.Fatalf("expected one Info diagnostic, got %+v", diags)
	}
	if !strings.Contains(diags[0].Detail, "1 operation") {
		t.Errorf("detail %q does not mention the dropped count", diags[0].Detail)
	}
}

// TestOverrideSeedLabel_NoSeed drives the "(no schema or operation)" fallback of
// overrideSeedLabel.
func TestOverrideSeedLabel_NoSeed(t *testing.T) {
	if got := overrideSeedLabel(config.ResourceOverride{}); got != "(no schema or operation)" {
		t.Errorf("label = %q", got)
	}
}

// TestDatasourceFromResource_NoRead drives the empty-read and unresolved-op
// branches of datasourceFromResource.
func TestDatasourceFromResource_NoRead(t *testing.T) {
	// No read mapping → nil.
	if got := datasourceFromResource("acme", ir.ResourceIR{}, config.ResourceOverride{}, nil, nil); got != nil {
		t.Errorf("no read = %+v, want nil", got)
	}
	// Read mapping present but the op is not in pathOps → nil.
	r := ir.ResourceIR{CRUDMapping: ir.CRUDMappingIR{Read: ir.OperationMappingIR{Method: "GET", PathTemplate: "/widgets/{id}"}}}
	if got := datasourceFromResource("acme", r, config.ResourceOverride{}, nil, nil); got != nil {
		t.Errorf("unresolved op = %+v, want nil", got)
	}
}

// TestFunctionArgumentIndex_EmptyTarget drives the want == "" guard of
// functionArgumentIndex.
func TestFunctionArgumentIndex_EmptyTarget(t *testing.T) {
	if got := functionArgumentIndex([]ir.FunctionParamIR{{Name: "a"}}, "  "); got != -1 {
		t.Errorf("empty target = %d, want -1", got)
	}
}

// TestApplyWriteOnlyAttributesToProvider_Nil drives the provider == nil guard.
func TestApplyWriteOnlyAttributesToProvider_Nil(t *testing.T) {
	var diags diagnostics.Diagnostics
	applyWriteOnlyAttributesToProvider(nil, &diags)
	if len(diags) != 0 {
		t.Errorf("nil provider must be a no-op, got %+v", diags)
	}
}

// TestInferSensitiveAttributesToProvider_Nil drives the provider == nil guard.
func TestInferSensitiveAttributesToProvider_Nil(t *testing.T) {
	var diags diagnostics.Diagnostics
	inferSensitiveAttributesToProvider(nil, &diags)
	if len(diags) != 0 {
		t.Errorf("nil provider must be a no-op, got %+v", diags)
	}
}

// TestBuildSecurityIR_OAuthFlows drives the implicit, password,
// clientCredentials, and authorizationCode flow branches of buildSecurityIR.
func TestBuildSecurityIR_OAuthFlows(t *testing.T) {
	spec := &parser.Spec{
		Components: &parser.Components{SecuritySchemes: map[string]*parser.SecurityScheme{
			"oauth": {
				Type: "oauth2",
				Flows: &parser.OAuthFlows{
					Implicit:          &parser.OAuthFlow{AuthorizationURL: "https://a/authorize"},
					Password:          &parser.OAuthFlow{TokenURL: "https://a/password-token"},
					ClientCredentials: &parser.OAuthFlow{TokenURL: "https://a/cc-token"},
					AuthorizationCode: &parser.OAuthFlow{TokenURL: "https://a/token"},
				},
			},
		}},
	}
	var diags diagnostics.Diagnostics
	security := buildSecurityIR(spec, nil, &diags)
	if len(security.Schemes) != 1 {
		t.Fatalf("expected 1 scheme, got %d", len(security.Schemes))
	}
	flows := security.Schemes[0].Flows
	if flows == nil || flows.Implicit == nil || flows.Password == nil || flows.ClientCredentials == nil || flows.AuthorizationCode == nil {
		t.Errorf("flows = %+v", flows)
	}
}

// TestApplySecurityConfigAttributes_NilPreview drives the nil-preview guard.
func TestApplySecurityConfigAttributes_NilPreview(t *testing.T) {
	var diags diagnostics.Diagnostics
	applySecurityConfigAttributes(nil, &diags)
	if len(diags) != 0 {
		t.Errorf("nil preview must be a no-op, got %+v", diags)
	}
}

// TestApplySecurityConfigAttributes_WithSchemes drives the seen-map population
// and the attribute-merge loop of applySecurityConfigAttributes: an apiKey
// scheme maps to a provider-config attribute that is appended to the schema.
func TestApplySecurityConfigAttributes_WithSchemes(t *testing.T) {
	preview := &ir.ProviderIR{
		ConfigSchema: ir.ObjectSchemaIR{Attributes: []ir.AttributeIR{{Name: "existing"}}},
		SecurityIR: ir.SecurityIR{Schemes: []ir.SecuritySchemeIR{
			{Name: "api_key", Type: ir.SecuritySchemeAPIKey, In: "header", NameField: "X-API-Key"},
		}},
	}
	var diags diagnostics.Diagnostics
	applySecurityConfigAttributes(preview, &diags)
	if len(diags) != 0 {
		t.Fatalf("expected no diagnostics, got %+v", diags)
	}
	if len(preview.ConfigSchema.Attributes) != 2 {
		t.Fatalf("expected the api key attribute appended, got %+v", preview.ConfigSchema.Attributes)
	}
}

// TestEmitPutAsCreateInfoDiagnostics_NotInSet drives the not-in-inferred-set
// skip of emitPutAsCreateInfoDiagnostics.
func TestEmitPutAsCreateInfoDiagnostics_NotInSet(t *testing.T) {
	preview := &ir.ProviderIR{Resources: []ir.ResourceIR{
		{Name: "a", CRUDMapping: ir.CRUDMappingIR{Create: ir.OperationMappingIR{Method: "PUT", PathTemplate: "/a"}}},
		{Name: "b", CRUDMapping: ir.CRUDMappingIR{Create: ir.OperationMappingIR{Method: "PUT", PathTemplate: "/b"}}},
	}}
	inferred := map[string]bool{"/b": true}
	var diags diagnostics.Diagnostics
	emitPutAsCreateInfoDiagnostics(preview, inferred, &diags)
	if len(diags) != 1 {
		t.Fatalf("expected 1 Info diagnostic (only /b), got %+v", diags)
	}
	if !strings.Contains(diags[0].Detail, "resource b") {
		t.Errorf("detail %q does not name resource b", diags[0].Detail)
	}
}

// TestApplyResourceCreationOverrides_Update drives the updatePath != "" branch:
// an override with an explicit update operation consumes the update op.
func TestApplyResourceCreationOverrides_Update(t *testing.T) {
	pathOps := map[string]map[transformer.HTTPMethod]transformer.Operation{
		"/widgets": {transformer.MethodPost: {Method: transformer.MethodPost, Path: "/widgets", OperationID: "createWidget"}},
		"/widgets/{id}": {
			transformer.MethodGet:    {Method: transformer.MethodGet, Path: "/widgets/{id}", OperationID: "getWidget"},
			transformer.MethodPut:    {Method: transformer.MethodPut, Path: "/widgets/{id}", OperationID: "putWidget"},
			transformer.MethodDelete: {Method: transformer.MethodDelete, Path: "/widgets/{id}", OperationID: "deleteWidget"},
		},
	}
	spec := &parser.Spec{Paths: map[string]*parser.PathItem{
		"/widgets": {Post: &parser.Operation{OperationID: "createWidget"}},
		"/widgets/{id}": {
			Get:    &parser.Operation{OperationID: "getWidget"},
			Put:    &parser.Operation{OperationID: "putWidget"},
			Delete: &parser.Operation{OperationID: "deleteWidget"},
		},
	}}
	preview := &ir.ProviderIR{}
	var diags diagnostics.Diagnostics
	inf := newInference(spec, "acme", pathOps, &config.Config{ResourceOverrides: []config.ResourceOverride{
		{GenerateResource: boolPtr(true), CreateOperation: "createWidget", ReadOperation: "getWidget", UpdateOperation: "putWidget", DeleteOperation: "deleteWidget"},
	}}, &diags)
	preview.Resources = inf.buildResources()
	if len(preview.Resources) != 1 {
		t.Fatalf("expected 1 override-created resource, got %d", len(preview.Resources))
	}
	if inf.claims[operationKey{"/widgets/{id}", "PUT"}].resource == "" {
		t.Error("the update operation must be consumed")
	}
}

// TestListResourceFromOperation_PropTypeFallback drives the propType fallback
// branch: an identity parameter that matches no item property yields a string
// identity attribute.
func TestListResourceFromOperation_PropTypeFallback(t *testing.T) {
	pathOps := map[string]map[transformer.HTTPMethod]transformer.Operation{
		"/widgets": {transformer.MethodGet: {Method: transformer.MethodGet, Path: "/widgets", OperationID: "listWidgets",
			ResponseSchema: &transformer.SchemaSpec{
				Type: "array",
				Items: &transformer.SchemaSpec{
					Type:       "object",
					Properties: map[string]transformer.SchemaSpec{"id": {Type: "integer"}},
				},
			}}},
	}
	lr := listResourceFromOperation(&parser.Operation{OperationID: "listWidgets"}, "acme", "/widgets", "GET", pathOps, []string{"missing"}, nil)
	if len(lr.IdentitySchema.Attributes) != 1 {
		t.Fatalf("identity = %+v", lr.IdentitySchema.Attributes)
	}
	if lr.IdentitySchema.Attributes[0].Schema.Type != ir.TypeString {
		t.Errorf("unmatched identity type = %q, want string", lr.IdentitySchema.Attributes[0].Schema.Type)
	}
}

// TestProviderName_Fallback drives the "generated" fallback of providerName.
func TestProviderName_Fallback(t *testing.T) {
	if got := ProviderName(&parser.Spec{}, nil); got != "generated" {
		t.Errorf("fallback name = %q, want generated", got)
	}
}

// TestEmitPutAsCreateInfoDiagnostics drives the non-PUT skip, the not-in-set
// skip, and the sort comparator of emitPutAsCreateInfoDiagnostics.
func TestEmitPutAsCreateInfoDiagnostics(t *testing.T) {
	preview := &ir.ProviderIR{Resources: []ir.ResourceIR{
		{Name: "a", CRUDMapping: ir.CRUDMappingIR{Create: ir.OperationMappingIR{Method: "POST", PathTemplate: "/a"}}},
		{Name: "b", CRUDMapping: ir.CRUDMappingIR{Create: ir.OperationMappingIR{Method: "PUT", PathTemplate: "/b"}}},
		{Name: "c", CRUDMapping: ir.CRUDMappingIR{Create: ir.OperationMappingIR{Method: "PUT", PathTemplate: "/c"}}},
	}}
	inferred := map[string]bool{"/b": true, "/c": true}
	var diags diagnostics.Diagnostics
	emitPutAsCreateInfoDiagnostics(preview, inferred, &diags)
	if len(diags) != 2 {
		t.Fatalf("expected 2 Info diagnostics, got %+v", diags)
	}
	if diags[0].Severity != diagnostics.Info {
		t.Errorf("expected Info severity, got %+v", diags[0])
	}
}

// TestResourceFromOverrideCRUD_Update drives the update branch of
// resourceFromOverrideCRUD.
func TestResourceFromOverrideCRUD_Update(t *testing.T) {
	spec := &parser.Spec{Paths: map[string]*parser.PathItem{
		"/widgets": {Post: &parser.Operation{OperationID: "createWidget"}},
		"/widgets/{id}": {
			Get:    &parser.Operation{OperationID: "getWidget"},
			Put:    &parser.Operation{OperationID: "putWidget"},
			Delete: &parser.Operation{OperationID: "deleteWidget"},
		},
	}}
	g := transformer.ResourceCRUD{
		Name:           "widget",
		CollectionPath: "/widgets",
		InstancePath:   "/widgets/{id}",
		Create:         &transformer.Operation{Method: transformer.MethodPost, Path: "/widgets", OperationID: "createWidget"},
		Read:           &transformer.Operation{Method: transformer.MethodGet, Path: "/widgets/{id}", OperationID: "getWidget"},
		Update:         &transformer.Operation{Method: transformer.MethodPut, Path: "/widgets/{id}", OperationID: "putWidget"},
		Delete:         &transformer.Operation{Method: transformer.MethodDelete, Path: "/widgets/{id}", OperationID: "deleteWidget"},
	}
	var diags diagnostics.Diagnostics
	res := (&inference{spec: spec, provider: "acme", diags: &diags}).buildResource(g, resourceOptions{readCollectionPath: "", created: true})
	if res.CRUDMapping.Update == nil || res.CRUDMapping.Update.Method != http.MethodPut {
		t.Errorf("update mapping = %+v, want PUT", res.CRUDMapping.Update)
	}
	if !res.OverrideCreated {
		t.Error("OverrideCreated must be true")
	}
}

// TestDetectResponseInnerPath_NonObject drives the non-object / empty-properties
// branches of detectResponseInnerPath.
func TestDetectResponseInnerPath_NonObject(t *testing.T) {
	write := &transformer.Operation{ResponseSchema: &transformer.SchemaSpec{
		Type:       "object",
		Properties: map[string]transformer.SchemaSpec{},
		RefName:    "CreateResp",
	}}
	read := &transformer.Operation{ResponseSchema: &transformer.SchemaSpec{RefName: "Widget"}}
	if got := detectResponseInnerPath(write, read); got != "" {
		t.Errorf("empty-properties response = %q, want empty", got)
	}
	// Non-object write response.
	write2 := &transformer.Operation{ResponseSchema: &transformer.SchemaSpec{Type: "array", RefName: "CreateResp"}}
	if got := detectResponseInnerPath(write2, read); got != "" {
		t.Errorf("non-object response = %q, want empty", got)
	}
}

// TestGroupedImportFormat_CompositeNoParams drives the empty-parameter-names
// branch of groupedImportFormat.
func TestGroupedImportFormat_CompositeNoParams(t *testing.T) {
	g := transformer.ResourceCRUD{ID: transformer.IDInfo{Kind: transformer.IDComposite}}
	if _, ok := groupedImportFormat(g, ir.ObjectSchemaIR{}, ""); ok {
		t.Error("composite ID with no parameter names must not be importable")
	}
}

// TestGroupDeprecationMessage drives the read and delete deprecation branches.
func TestGroupDeprecationMessage(t *testing.T) {
	spec := &parser.Spec{Paths: map[string]*parser.PathItem{
		"/widgets": {Post: &parser.Operation{OperationID: "createWidget"}},
		"/widgets/{id}": {
			Get:    &parser.Operation{OperationID: "getWidget", Deprecated: true},
			Delete: &parser.Operation{OperationID: "deleteWidget", Deprecated: true},
		},
	}}
	g := transformer.ResourceCRUD{
		Create: &transformer.Operation{Method: transformer.MethodPost, Path: "/widgets"},
		Read:   &transformer.Operation{Method: transformer.MethodGet, Path: "/widgets/{id}"},
		Delete: &transformer.Operation{Method: transformer.MethodDelete, Path: "/widgets/{id}"},
	}
	if got := groupDeprecationMessage(spec, g); got != "This resource is deprecated." {
		t.Errorf("read-deprecated message = %q", got)
	}
	// Create not deprecated, read not deprecated, delete deprecated.
	spec2 := &parser.Spec{Paths: map[string]*parser.PathItem{
		"/widgets": {Post: &parser.Operation{OperationID: "createWidget"}},
		"/widgets/{id}": {
			Get:    &parser.Operation{OperationID: "getWidget"},
			Delete: &parser.Operation{OperationID: "deleteWidget", Deprecated: true},
		},
	}}
	if got := groupDeprecationMessage(spec2, g); got != "This resource is deprecated." {
		t.Errorf("delete-deprecated message = %q", got)
	}
}

// TestParserOp drives the PATCH and unknown-method branches of parserOp.
func TestParserOp(t *testing.T) {
	spec := &parser.Spec{Paths: map[string]*parser.PathItem{
		"/widgets/{id}": {Patch: &parser.Operation{OperationID: "patchWidget"}},
	}}
	if op := parserOp(spec, "/widgets/{id}", "PATCH"); op == nil || op.OperationID != "patchWidget" {
		t.Errorf("PATCH lookup = %+v", op)
	}
	if op := parserOp(spec, "/widgets/{id}", "TRACE"); op != nil {
		t.Errorf("unknown method = %+v, want nil", op)
	}
}

// TestSecurityRequirementsFromOp drives the nil-Requirements branch (an empty
// requirement object {} preserved as an empty map).
func TestSecurityRequirementsFromOp(t *testing.T) {
	op := &parser.Operation{Security: []parser.SecurityRequirement{
		{Requirements: nil},
		{Requirements: map[string][]string{"api_key": nil}},
	}}
	got := securityRequirementsFromOp(op)
	if len(got) != 2 {
		t.Fatalf("expected 2 requirements, got %+v", got)
	}
	if got[0] == nil || len(got[0]) != 0 {
		t.Errorf("empty requirement = %+v, want empty map", got[0])
	}
	if _, ok := got[1]["api_key"]; !ok {
		t.Errorf("api_key requirement missing from %+v", got[1])
	}
}

// TestParamsFromOperation_Nil drives the nil-op guard of paramsFromOperation.
func TestParamsFromOperation_Nil(t *testing.T) {
	q, h, c, f := paramsFromOperation(nil)
	if q != nil || h != nil || c != nil || f != nil {
		t.Errorf("nil op = (%v, %v, %v, %v), want all nil", q, h, c, f)
	}
}

// TestSuccessCodesFromResponses checks which status codes mean success: the
// declared ones, or any 2xx (nil) when the operation does not name them.
func TestSuccessCodesFromResponses(t *testing.T) {
	for _, tc := range []struct {
		codes []string
		want  []int
	}{
		{[]string{"201", "200", "404"}, []int{200, 201}},
		{[]string{"404"}, nil},
		{[]string{"default"}, nil},
		{[]string{"2XX"}, nil},
		{[]string{"201", "2xx"}, nil},
		{nil, nil},
	} {
		op := &parser.Operation{Responses: map[string]*parser.Response{}}
		for _, code := range tc.codes {
			op.Responses[code] = &parser.Response{Description: "r"}
		}
		if got := successCodesFromResponses(op); !slices.Equal(got, tc.want) {
			t.Errorf("%v: codes = %v, want %v", tc.codes, got, tc.want)
		}
	}
}

// TestLastPathSegment_NoSlash drives the no-slash branch of lastPathSegment.
func TestLastPathSegment_NoSlash(t *testing.T) {
	if got := lastPathSegment("pets"); got != "pets" {
		t.Errorf("no-slash segment = %q, want pets", got)
	}
}

// TestOperationDescription drives the nil-op and description-with-whitespace
// branches.
func TestOperationDescription(t *testing.T) {
	if got := operationDescription(nil, "fallback"); got != "fallback" {
		t.Errorf("nil op = %q, want fallback", got)
	}
	op := &parser.Operation{Description: "A real description.", Summary: "short"}
	if got := operationDescription(op, "fb"); got != "A real description." {
		t.Errorf("description = %q", got)
	}
	// A leaked PascalCase title (no whitespace) is skipped in favor of the summary.
	op2 := &parser.Operation{Description: "GigaAlarmBulkAcknowledgementSpec", Summary: "Acknowledge"}
	if got := operationDescription(op2, "fb"); got != "Acknowledge" {
		t.Errorf("leaked title = %q, want summary", got)
	}
}

// TestHumanizeConstructName_Empty drives the empty-name branch.
func TestHumanizeConstructName_Empty(t *testing.T) {
	if got := humanizeConstructName("  "); got != "resource" {
		t.Errorf("empty name = %q, want resource", got)
	}
}

// TestActionConfigAttributes_Nil drives the nil-op guard.
func TestActionConfigAttributes_Nil(t *testing.T) {
	if got := actionConfigAttributes(nil); got != nil {
		t.Errorf("nil op = %+v, want nil", got)
	}
}

// TestEphemeralFromOperation_RevokeFallback drives the revoke fallback branch:
// an ephemeral with no close op but a revoke op wires Close from revoke.
func TestEphemeralFromOperation_RevokeFallback(t *testing.T) {
	spec := &parser.Spec{Paths: map[string]*parser.PathItem{
		"/sessions":        {Post: &parser.Operation{OperationID: "openSession"}},
		"/sessions/revoke": {Delete: &parser.Operation{OperationID: "revokeSession"}},
	}}
	op := &parser.Operation{OperationID: "openSession"}
	er := ephemeralFromOperation(spec, op, "acme", "/sessions", "POST", nil, nil)
	if !er.HasClose || er.CloseMapping == nil || er.CloseMapping.PathTemplate != "/sessions/revoke" {
		t.Errorf("revoke fallback not wired: %+v", er.CloseMapping)
	}
}

// TestListResourceFromOperation drives the propType branches and the id
// fallback of listResourceFromOperation.
func TestListResourceFromOperation(t *testing.T) {
	pathOps := map[string]map[transformer.HTTPMethod]transformer.Operation{
		"/widgets": {transformer.MethodGet: {Method: transformer.MethodGet, Path: "/widgets", OperationID: "listWidgets",
			ResponseSchema: &transformer.SchemaSpec{
				Type: "array",
				Items: &transformer.SchemaSpec{
					Type: "object",
					Properties: map[string]transformer.SchemaSpec{
						"id":    {Type: "integer"},
						"count": {Type: "number"},
						"ok":    {Type: "boolean"},
						"name":  {Type: "string"},
					},
				},
			}}},
	}
	// No identity params → id fallback.
	lr := listResourceFromOperation(&parser.Operation{OperationID: "listWidgets"}, "acme", "/widgets", "GET", pathOps, nil, nil)
	if len(lr.IdentitySchema.Attributes) != 1 || lr.IdentitySchema.Attributes[0].Name != "id" {
		t.Fatalf("id fallback = %+v", lr.IdentitySchema.Attributes)
	}
	if lr.IdentitySchema.Attributes[0].Schema.Type != ir.TypeInt {
		t.Errorf("id type = %q, want int", lr.IdentitySchema.Attributes[0].Schema.Type)
	}
	// Identity params drive the propType branches.
	lr2 := listResourceFromOperation(&parser.Operation{OperationID: "listWidgets"}, "acme", "/widgets", "GET", pathOps, []string{"count", "ok", "name", "id"}, nil)
	if len(lr2.IdentitySchema.Attributes) != 4 {
		t.Fatalf("identity params = %+v", lr2.IdentitySchema.Attributes)
	}
	types := map[string]ir.PrimitiveType{}
	for _, a := range lr2.IdentitySchema.Attributes {
		types[a.Name] = a.Schema.Type
	}
	if types["count"] != ir.TypeFloat || types["ok"] != ir.TypeBool || types["name"] != ir.TypeString || types["id"] != ir.TypeInt {
		t.Errorf("prop types = %+v", types)
	}
}

// TestListResourceFromOperation_IdentityDescriptions covers the identity
// attribute descriptions: the matching item property's description documents
// what each identity attribute identifies, so it must be carried onto the
// identity attribute for both the identity-params path and the id fallback.
// Undescribed item properties leave the identity attribute undescribed.
func TestListResourceFromOperation_IdentityDescriptions(t *testing.T) {
	pathOps := map[string]map[transformer.HTTPMethod]transformer.Operation{
		"/widgets": {transformer.MethodGet: {Method: transformer.MethodGet, Path: "/widgets", OperationID: "listWidgets",
			ResponseSchema: &transformer.SchemaSpec{
				Type: "array",
				Items: &transformer.SchemaSpec{
					Type: "object",
					Properties: map[string]transformer.SchemaSpec{
						"id":   {Type: "integer", Description: "Widget identifier."},
						"name": {Type: "string", Description: "Widget name."},
						"ok":   {Type: "boolean"},
					},
				},
			}}},
	}
	// Identity params take the description of the matched item property.
	lr := listResourceFromOperation(&parser.Operation{OperationID: "listWidgets"}, "acme", "/widgets", "GET", pathOps, []string{"name", "ok"}, nil)
	descs := map[string]string{}
	for _, a := range lr.IdentitySchema.Attributes {
		descs[a.Name] = a.Description
	}
	if descs["name"] != "Widget name." {
		t.Errorf("name description = %q, want %q", descs["name"], "Widget name.")
	}
	if descs["ok"] != "" {
		t.Errorf("undescribed ok = %q, want empty", descs["ok"])
	}
	// The id fallback branch also carries the item property's description.
	lr2 := listResourceFromOperation(&parser.Operation{OperationID: "listWidgets"}, "acme", "/widgets", "GET", pathOps, nil, nil)
	if len(lr2.IdentitySchema.Attributes) != 1 || lr2.IdentitySchema.Attributes[0].Name != "id" {
		t.Fatalf("id fallback = %+v", lr2.IdentitySchema.Attributes)
	}
	if got := lr2.IdentitySchema.Attributes[0].Description; got != "Widget identifier." {
		t.Errorf("id description = %q, want %q", got, "Widget identifier.")
	}
}

// TestFunctionReturnSchema drives the integer/boolean primitives, array-of-
// primitives, non-flat object, and default branches.
func TestFunctionReturnSchema(t *testing.T) {
	if got := functionReturnSchema(&transformer.SchemaSpec{Type: "integer"}); got.Type != ir.TypeInt {
		t.Errorf("integer = %+v", got)
	}
	if got := functionReturnSchema(&transformer.SchemaSpec{Type: "boolean"}); got.Type != ir.TypeBool {
		t.Errorf("boolean = %+v", got)
	}
	if got := functionReturnSchema(&transformer.SchemaSpec{Type: "array", Items: &transformer.SchemaSpec{Type: "string"}}); got.Collection == nil || got.Collection.ElementType.Type != ir.TypeString {
		t.Errorf("array of strings = %+v", got)
	}
	// Non-flat object (a nested object property) → Dynamic.
	nonFlat := &transformer.SchemaSpec{Type: "object", Properties: map[string]transformer.SchemaSpec{
		"nested": {Type: "object"},
	}}
	if got := functionReturnSchema(nonFlat); got.Type != ir.TypeDynamic {
		t.Errorf("non-flat object = %+v, want Dynamic", got)
	}
	// Unknown type → Dynamic.
	if got := functionReturnSchema(&transformer.SchemaSpec{Type: "weird"}); got.Type != ir.TypeDynamic {
		t.Errorf("unknown type = %+v, want Dynamic", got)
	}
}

// TestBuildProviderIR_LoadError drives the load-error branch of buildProviderIR.
func TestBuildProviderIR_LoadError(t *testing.T) {
	_, _, _, err := BuildProviderIR([]byte(""), nil)
	if err == nil || !strings.Contains(err.Error(), "failed to load spec") {
		t.Errorf("empty body error = %v", err)
	}
}

// TestBuildProviderIR_DetectVersionError drives the version-detection error
// branch of buildProviderIR: a document that parses but declares no OpenAPI
// version.
func TestBuildProviderIR_DetectVersionError(t *testing.T) {
	_, _, _, err := BuildProviderIR([]byte("a: 1\n"), nil)
	if err == nil || !strings.Contains(err.Error(), "failed to detect OpenAPI version") {
		t.Errorf("no-version error = %v", err)
	}
}

// TestResourceFromOverrideCRUD_CollectionReadFlag drives the placeholder-free
// array-read detection: an override-created resource whose read fetches
// the collection (no path placeholder) and whose response is an array of
// instances (the GigaVUE-FM diameter_whitelist shape: read_operation
// loadDiameterWhitelists, delete_operation on /{alias}) gets
// ResponseIsCollection on its Read mapping, so the generated readRemote
// selects the matching element by identifier. An instance read (placeholder
// path) whose response is a get-one array wrapper keeps the flag clear.
// TestResourceFromOverrideCRUD_ReadCollectionPath drives the
// read_collection_path branch of resourceFromOverrideCRUD: a valid path sets
// the nested-collection read mapping and switches the schema to the
// create-body state shape; an invalid path is dropped fail-loud (Warning) and
// the mapping keeps a plain read.
func TestResourceFromOverrideCRUD_ReadCollectionPath(t *testing.T) {
	childGroup := func() transformer.ResourceCRUD {
		ruleSpec := &transformer.SchemaSpec{Type: "object", Properties: map[string]transformer.SchemaSpec{
			"ruleId": {Type: "string"},
			"match":  {Type: "string"},
		}}
		return transformer.ResourceCRUD{
			Name:           "port_filter_rule",
			CollectionPath: "/ports/{portId}/filters/rules",
			InstancePath:   "/ports/{portId}/filters/rules/{ruleId}",
			Create: &transformer.Operation{Method: transformer.MethodPost, Path: "/ports/{portId}/filters/rules", OperationID: "createRule",
				RequestSchema: ruleSpec},
			Read: &transformer.Operation{Method: transformer.MethodGet, Path: "/ports/{portId}/filters/rules", OperationID: "listRules",
				ResponseSchema: &transformer.SchemaSpec{Type: "object", Properties: map[string]transformer.SchemaSpec{
					"rules": {Type: "array", Items: ruleSpec},
				}}},
			Update: &transformer.Operation{Method: transformer.MethodPut, Path: "/ports/{portId}/filters/rules/{ruleId}", OperationID: "updateRule"},
			Delete: &transformer.Operation{Method: transformer.MethodDelete, Path: "/ports/{portId}/filters/rules/{ruleId}", OperationID: "deleteRule"},
		}
	}
	spec := &parser.Spec{Paths: map[string]*parser.PathItem{
		"/ports/{portId}/filters/rules": {
			Post: &parser.Operation{OperationID: "createRule"},
			Get:  &parser.Operation{OperationID: "listRules"},
		},
		"/ports/{portId}/filters/rules/{ruleId}": {
			Put:    &parser.Operation{OperationID: "updateRule"},
			Delete: &parser.Operation{OperationID: "deleteRule"},
		},
	}}

	t.Run("valid nested path wires the child read", func(t *testing.T) {
		var diags diagnostics.Diagnostics
		res := (&inference{spec: spec, provider: "acme", diags: &diags}).buildResource(childGroup(), resourceOptions{readCollectionPath: "rules.*", created: true})
		if got := res.CRUDMapping.Read.NestedCollectionPath; got != "rules.*" {
			t.Errorf("NestedCollectionPath = %q, want rules.*", got)
		}
		if !res.CRUDMapping.Read.ResponseIsCollection {
			t.Error("ResponseIsCollection must be true for a nested collection read")
		}
		// The state shape comes from the create request body, not the parent
		// read response: "match" is present, "rules" is not.
		names := map[string]bool{}
		for _, a := range res.Schema.Attributes {
			names[a.Name] = true
		}
		if !names["match"] {
			t.Errorf("create-body attribute match expected, got %v", names)
		}
		if names["rules"] {
			t.Errorf("parent-read attribute rules must be absent, got %v", names)
		}
	})

	t.Run("invalid nested path is dropped with a warning", func(t *testing.T) {
		var diags diagnostics.Diagnostics
		res := (&inference{spec: spec, provider: "acme", diags: &diags}).buildResource(childGroup(), resourceOptions{readCollectionPath: "rules.*.x", created: true})
		if got := res.CRUDMapping.Read.NestedCollectionPath; got != "" {
			t.Errorf("NestedCollectionPath = %q, want dropped", got)
		}
		if res.CRUDMapping.Read.ResponseIsCollection {
			t.Error("ResponseIsCollection must stay clear when the path is dropped")
		}
		found := false
		for _, d := range diags {
			if d.Severity == diagnostics.Warning && strings.Contains(d.Detail, "read_collection_path") {
				found = true
			}
		}
		if !found {
			t.Errorf("expected a read_collection_path warning, got %+v", diags)
		}
	})
}

func TestResourceFromOverrideCRUD_CollectionReadFlag(t *testing.T) {
	arrayResponse := &transformer.SchemaSpec{Type: "array", Items: &transformer.SchemaSpec{
		Type: "object",
		Properties: map[string]transformer.SchemaSpec{
			"alias": {Type: "string"},
		},
	}}
	spec := &parser.Spec{Paths: map[string]*parser.PathItem{
		"/whitelists": {
			Post: &parser.Operation{OperationID: "createWhitelist"},
			Get:  &parser.Operation{OperationID: "loadWhitelists"},
		},
		"/whitelists/{alias}": {Delete: &parser.Operation{OperationID: "deleteWhitelist"}},
	}}
	g := transformer.ResourceCRUD{
		Name:           "whitelist",
		CollectionPath: "/whitelists",
		InstancePath:   "/whitelists/{alias}",
		Create: &transformer.Operation{Method: transformer.MethodPost, Path: "/whitelists", OperationID: "createWhitelist",
			RequestSchema: &transformer.SchemaSpec{Properties: map[string]transformer.SchemaSpec{"alias": {Type: "string"}}}},
		Read:   &transformer.Operation{Method: transformer.MethodGet, Path: "/whitelists", OperationID: "loadWhitelists", ResponseSchema: arrayResponse},
		Delete: &transformer.Operation{Method: transformer.MethodDelete, Path: "/whitelists/{alias}", OperationID: "deleteWhitelist"},
	}
	var diags diagnostics.Diagnostics
	res := (&inference{spec: spec, provider: "acme", diags: &diags}).buildResource(g, resourceOptions{readCollectionPath: "", created: true})
	if !res.CRUDMapping.Read.ResponseIsCollection {
		t.Errorf("placeholder-free array read must set ResponseIsCollection, got %+v", res.CRUDMapping.Read)
	}

	// An instance read (placeholder path) with the same array response is a
	// get-one wrapper: the flag stays clear.
	instanceSpec := &parser.Spec{Paths: map[string]*parser.PathItem{
		"/widgets":      {Post: &parser.Operation{OperationID: "createWidget"}},
		"/widgets/{id}": {Get: &parser.Operation{OperationID: "getWidget"}, Delete: &parser.Operation{OperationID: "deleteWidget"}},
	}}
	g2 := transformer.ResourceCRUD{
		Name:           "widget",
		CollectionPath: "/widgets",
		InstancePath:   "/widgets/{id}",
		Create:         &transformer.Operation{Method: transformer.MethodPost, Path: "/widgets", OperationID: "createWidget"},
		Read:           &transformer.Operation{Method: transformer.MethodGet, Path: "/widgets/{id}", OperationID: "getWidget", ResponseSchema: arrayResponse},
		Delete:         &transformer.Operation{Method: transformer.MethodDelete, Path: "/widgets/{id}", OperationID: "deleteWidget"},
	}
	res2 := (&inference{spec: instanceSpec, provider: "acme", diags: &diags}).buildResource(g2, resourceOptions{readCollectionPath: "", created: true})
	if res2.CRUDMapping.Read.ResponseIsCollection {
		t.Errorf("instance read with a get-one array wrapper must keep ResponseIsCollection clear, got %+v", res2.CRUDMapping.Read)
	}
}
