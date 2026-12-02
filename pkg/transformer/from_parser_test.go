package transformer

import (
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/parser"
)

func TestOperationsFromSpec_ResponseHeadersAndExtensions(t *testing.T) {
	spec := &parser.Spec{
		Paths: map[string]*parser.PathItem{
			"/pets": {
				Get: &parser.Operation{
					OperationID: "listPets",
					Responses: map[string]*parser.Response{
						"200": {
							Headers: map[string]*parser.Header{
								"X-Total-Count": {},
								"Link":          {},
							},
							Content: map[string]*parser.MediaType{
								"application/json": {Schema: &parser.Schema{Type: "array"}},
							},
						},
					},
					Extensions: map[string]any{
						"x-pagination": "offset",
					},
				},
			},
		},
	}

	ops := OperationsFromSpec(spec)
	if ops == nil {
		t.Fatalf("OperationsFromSpec(spec) = nil, want non-nil")
	}
	got := ops["/pets"][MethodGet]

	wantHeaders := []string{"Link", "X-Total-Count"}
	if !reflect.DeepEqual(sortedStrings(got.ResponseHeaders), wantHeaders) {
		t.Errorf("ResponseHeaders = %v, want %v", got.ResponseHeaders, wantHeaders)
	}
	if got.ResponseBody != true {
		t.Errorf("ResponseBody = %v, want true", got.ResponseBody)
	}
	if got.ResponseSchema == nil || got.ResponseSchema.Type != "array" {
		t.Errorf("ResponseSchema.Type = %v, want array", got.ResponseSchema)
	}
	if got := DetectPagination(got, nil); got.Pagination == nil || got.Pagination.Style != ir.PaginationStyleOffset {
		t.Errorf("DetectPagination = %+v, want offset", got)
	}
}

func TestOperationsFromSpec_RequestAndParameters(t *testing.T) {
	spec := &parser.Spec{
		Paths: map[string]*parser.PathItem{
			"/pets/{petId}": {
				Parameters: []parser.Parameter{
					{
						Ref: "#/components/parameters/petId",
					},
				},
				Patch: &parser.Operation{
					OperationID: "updatePet",
					Parameters: []parser.Parameter{
						{
							Name:     "verbose",
							In:       "query",
							Required: false,
							Schema:   &parser.Schema{Type: "boolean"},
						},
					},
					RequestBody: &parser.RequestBody{
						Content: map[string]*parser.MediaType{
							"application/json": {Schema: &parser.Schema{Type: "object"}},
						},
					},
					Responses: map[string]*parser.Response{
						"200": {
							Content: map[string]*parser.MediaType{
								"application/json": {Schema: &parser.Schema{Type: "object"}},
							},
						},
					},
				},
			},
		},
		Components: &parser.Components{
			Parameters: map[string]*parser.Parameter{
				"petId": {
					Name:     "petId",
					In:       "path",
					Required: true,
					Schema:   &parser.Schema{Type: "string"},
				},
			},
		},
	}

	ops := OperationsFromSpec(spec)
	got := ops["/pets/{petId}"][MethodPatch]

	if got.OperationID != "updatePet" {
		t.Errorf("OperationID = %q, want updatePet", got.OperationID)
	}
	if !got.RequestBody {
		t.Errorf("RequestBody = %v, want true", got.RequestBody)
	}
	if got.RequestSchema == nil || got.RequestSchema.Type != "object" {
		t.Errorf("RequestSchema.Type = %v, want object", got.RequestSchema)
	}

	wantParams := []Parameter{
		{Name: "verbose", In: "query", Required: false, Type: "boolean"},
		{Name: "petId", In: "path", Required: true, Type: "string"},
	}
	if len(got.Parameters) != len(wantParams) {
		t.Fatalf("Parameters = %+v, want %+v", got.Parameters, wantParams)
	}
	for i, p := range got.Parameters {
		p.Schema = nil
		if !reflect.DeepEqual(p, wantParams[i]) {
			t.Errorf("Parameter[%d] = %+v, want %+v", i, p, wantParams[i])
		}
	}
}

// TestOperationsFromSpec_ParameterDeprecation checks that a parameter
// declared deprecated: true is carried onto the normalized transformer
// Parameter so the attributes derived from it can surface the deprecation.
func TestOperationsFromSpec_ParameterDeprecation(t *testing.T) {
	spec := &parser.Spec{
		Paths: map[string]*parser.PathItem{
			"/pets": {
				Get: &parser.Operation{
					OperationID: "listPets",
					Parameters: []parser.Parameter{
						{
							Name:       "limit",
							In:         "query",
							Deprecated: true,
							Schema:     &parser.Schema{Type: "integer"},
						},
						{
							Name:   "status",
							In:     "query",
							Schema: &parser.Schema{Type: "string"},
						},
					},
					Responses: map[string]*parser.Response{
						"200": {
							Content: map[string]*parser.MediaType{
								"application/json": {Schema: &parser.Schema{Type: "array", Items: &parser.Schema{Type: "string"}}},
							},
						},
					},
				},
			},
		},
	}

	ops := OperationsFromSpec(spec)
	got := ops["/pets"][MethodGet]
	if len(got.Parameters) != 2 {
		t.Fatalf("Parameters = %+v, want 2", got.Parameters)
	}
	if !got.Parameters[0].Deprecated {
		t.Errorf("limit parameter Deprecated = false, want true")
	}
	if got.Parameters[1].Deprecated {
		t.Errorf("status parameter Deprecated = true, want false")
	}
}

func TestOperationsFromSpec_OperationParamOverridesPathParam(t *testing.T) {
	spec := &parser.Spec{
		Paths: map[string]*parser.PathItem{
			"/pets/{id}": {
				Parameters: []parser.Parameter{
					{Name: "id", In: "path", Required: false, Schema: &parser.Schema{Type: "integer"}},
				},
				Patch: &parser.Operation{
					OperationID: "updatePet",
					Parameters: []parser.Parameter{
						{Name: "id", In: "path", Required: true, Schema: &parser.Schema{Type: "string"}},
					},
				},
			},
		},
	}

	ops := OperationsFromSpec(spec)
	got := ops["/pets/{id}"][MethodPatch]
	if len(got.Parameters) != 1 {
		t.Fatalf("expected one parameter after override, got %+v", got.Parameters)
	}
	want := Parameter{Name: "id", In: "path", Required: true, Type: "string"}
	got.Parameters[0].Schema = nil
	if !reflect.DeepEqual(got.Parameters[0], want) {
		t.Errorf("Parameter = %+v, want %+v", got.Parameters[0], want)
	}
}

func TestOperationsFromSpec_ResponseRefResolution(t *testing.T) {
	spec := &parser.Spec{
		Paths: map[string]*parser.PathItem{
			"/pets": {
				Get: &parser.Operation{
					Responses: map[string]*parser.Response{
						"200": {Ref: "#/components/responses/PetList"},
					},
				},
			},
		},
		Components: &parser.Components{
			Responses: map[string]*parser.Response{
				"PetList": {
					Headers: map[string]*parser.Header{
						"Link": {},
					},
				},
			},
		},
	}

	ops := OperationsFromSpec(spec)
	got := ops["/pets"][MethodGet]
	wantHeaders := []string{"Link"}
	if !reflect.DeepEqual(sortedStrings(got.ResponseHeaders), wantHeaders) {
		t.Errorf("ResponseHeaders = %v, want %v", got.ResponseHeaders, wantHeaders)
	}
}

func TestOperationsFromSpec_NilSpec(t *testing.T) {
	if got := OperationsFromSpec(nil); got != nil {
		t.Errorf("OperationsFromSpec(nil) = %v, want nil", got)
	}
}

func TestOperationsFromSpec_ParameterDedup(t *testing.T) {
	spec := &parser.Spec{
		Paths: map[string]*parser.PathItem{
			"/pets/{petId}": {
				Parameters: []parser.Parameter{
					{
						Name:     "petId",
						In:       "path",
						Required: true,
						Schema:   &parser.Schema{Type: "string"},
					},
				},
				Get: &parser.Operation{
					OperationID: "getPet",
					Parameters: []parser.Parameter{
						{
							Name:     "petId",
							In:       "path",
							Required: true,
							Schema:   &parser.Schema{Type: "string"},
						},
						{
							Name:     "verbose",
							In:       "query",
							Required: false,
							Schema:   &parser.Schema{Type: "boolean"},
						},
					},
					Responses: map[string]*parser.Response{
						"200": {Content: map[string]*parser.MediaType{
							"application/json": {Schema: &parser.Schema{Type: "object"}},
						}},
					},
				},
			},
		},
	}

	ops := OperationsFromSpec(spec)
	got := ops["/pets/{petId}"][MethodGet]

	if len(got.Parameters) != 2 {
		t.Fatalf("Parameters = %+v, want 2 entries", got.Parameters)
	}
	want := []Parameter{
		{Name: "petId", In: "path", Required: true, Type: "string"},
		{Name: "verbose", In: "query", Required: false, Type: "boolean"},
	}
	got.Parameters[0].Schema, got.Parameters[1].Schema = nil, nil
	if !reflect.DeepEqual(got.Parameters, want) {
		t.Errorf("Parameters = %+v, want %+v", got.Parameters, want)
	}
}

func TestOperationsFromSpec_RequestBodyRefResolution(t *testing.T) {
	spec := &parser.Spec{
		Paths: map[string]*parser.PathItem{
			"/pets": {
				Post: &parser.Operation{
					OperationID: "createPet",
					RequestBody: &parser.RequestBody{Ref: "#/components/requestBodies/PetBody"},
					Responses: map[string]*parser.Response{
						"201": {Content: map[string]*parser.MediaType{
							"application/json": {Schema: &parser.Schema{Type: "object"}},
						}},
					},
				},
			},
		},
		Components: &parser.Components{
			RequestBodies: map[string]*parser.RequestBody{
				"PetBody": {
					Content: map[string]*parser.MediaType{
						"application/json": {Schema: &parser.Schema{Type: "object"}},
					},
				},
			},
		},
	}

	ops := OperationsFromSpec(spec)
	got := ops["/pets"][MethodPost]

	if !got.RequestBody {
		t.Errorf("RequestBody = %v, want true", got.RequestBody)
	}
	if got.RequestSchema == nil || got.RequestSchema.Type != "object" {
		t.Errorf("RequestSchema.Type = %v, want object", got.RequestSchema)
	}
}

func TestOperationsFromSpec_ParameterRefResolution(t *testing.T) {
	spec := &parser.Spec{
		Paths: map[string]*parser.PathItem{
			"/pets/{petId}": {
				Get: &parser.Operation{
					OperationID: "getPet",
					Parameters: []parser.Parameter{
						{Ref: "#/components/parameters/petId"},
					},
					Responses: map[string]*parser.Response{
						"200": {Content: map[string]*parser.MediaType{
							"application/json": {Schema: &parser.Schema{Type: "object"}},
						}},
					},
				},
			},
		},
		Components: &parser.Components{
			Parameters: map[string]*parser.Parameter{
				"petId": {
					Name:     "petId",
					In:       "path",
					Required: true,
					Schema:   &parser.Schema{Type: "integer"},
				},
			},
		},
	}

	ops := OperationsFromSpec(spec)
	got := ops["/pets/{petId}"][MethodGet]

	if len(got.Parameters) != 1 {
		t.Fatalf("Parameters = %+v, want 1 entry", got.Parameters)
	}
	want := Parameter{Name: "petId", In: "path", Required: true, Type: "integer"}
	got.Parameters[0].Schema = nil
	if !reflect.DeepEqual(got.Parameters[0], want) {
		t.Errorf("Parameter = %+v, want %+v", got.Parameters[0], want)
	}
}

func TestOperationsFromSpec_RangeWildcardResponse(t *testing.T) {
	// OpenAPI 3 allows range response keys such as "2XX". A spec declaring only
	// "2XX" must still surface a success response schema/headers.
	spec := &parser.Spec{
		Paths: map[string]*parser.PathItem{
			"/pets": {
				Get: &parser.Operation{
					OperationID: "listPets",
					Responses: map[string]*parser.Response{
						"2XX": {
							Headers: map[string]*parser.Header{
								"Link": {},
							},
							Content: map[string]*parser.MediaType{
								"application/json": {Schema: &parser.Schema{Type: "array"}},
							},
						},
					},
				},
			},
		},
	}

	ops := OperationsFromSpec(spec)
	got := ops["/pets"][MethodGet]

	if got.ResponseSchema == nil || got.ResponseSchema.Type != "array" {
		t.Errorf("ResponseSchema.Type = %v, want array (2XX should be a success)", got.ResponseSchema)
	}
	wantHeaders := []string{"Link"}
	if !reflect.DeepEqual(sortedStrings(got.ResponseHeaders), wantHeaders) {
		t.Errorf("ResponseHeaders = %v, want %v", got.ResponseHeaders, wantHeaders)
	}

	// A specific 2xx code is preferred over the wildcard when both are present.
	spec.Paths["/pets"].Get.Responses["200"] = &parser.Response{
		Content: map[string]*parser.MediaType{
			"application/json": {Schema: &parser.Schema{Type: "object"}},
		},
	}
	got = OperationsFromSpec(spec)["/pets"][MethodGet]
	if got.ResponseSchema == nil || got.ResponseSchema.Type != "object" {
		t.Errorf("specific 200 should win over 2XX: ResponseSchema.Type = %v, want object", got.ResponseSchema)
	}
}

func TestOperationsFromSpec_BooleanSchemaWarns(t *testing.T) {
	// JSON Schema 2020-12 boolean schemas must not be dropped silently,
	// but the severities split by whether the loss is actionable:
	// items: false (array must be empty) is a real semantic loss → Warning;
	// additionalProperties: true (open map) is inert in practice — a Terraform
	// configuration cannot express undeclared attributes — → Info.
	// additionalProperties: false is deliberately NOT diagnosed (benign:
	// Terraform objects are closed by default), so this spec uses true to
	// exercise the diagnostic path.
	spec := &parser.Spec{
		Paths: map[string]*parser.PathItem{
			"/pets": {
				Post: &parser.Operation{
					OperationID: "createPet",
					RequestBody: &parser.RequestBody{
						Content: map[string]*parser.MediaType{
							"application/json": {Schema: &parser.Schema{
								Type:                 "object",
								AdditionalProperties: true,
								Items:                false,
							}},
						},
					},
					Responses: map[string]*parser.Response{
						"200": {
							Content: map[string]*parser.MediaType{
								"application/json": {Schema: &parser.Schema{Type: "object"}},
							},
						},
					},
				},
			},
		},
	}

	_, diags := OperationsFromSpecWithDiagnostics(spec)
	var sawItems, sawItemsWarn, sawAP, sawAPInfo bool
	for _, d := range diags {
		if !strings.Contains(d.Detail, "boolean schema") {
			continue
		}
		if strings.Contains(d.Summary, "items") {
			sawItems = true
			sawItemsWarn = d.Severity == diagnostics.Warning
		}
		if strings.Contains(d.Summary, "additionalProperties") {
			sawAP = true
			sawAPInfo = d.Severity == diagnostics.Info
		}
	}
	if !sawItems || !sawItemsWarn {
		t.Errorf("expected a Warning for boolean items schema, got %v", diags)
	}
	if !sawAP || !sawAPInfo {
		t.Errorf("expected an Info for boolean additionalProperties schema, got %v", diags)
	}
}

// TestOperationsFromSpec_BooleanAdditionalPropertiesFalseNoWarn asserts that
// additionalProperties: false (a closed property set) does NOT emit a warning:
// Terraform objects are closed by default, so dropping the constraint is a
// no-op with no information loss. Real-world specs declare false on thousands
// of objects (Linode: 3147); warning on each would drown out genuine losses.
func TestOperationsFromSpec_BooleanAdditionalPropertiesFalseNoWarn(t *testing.T) {
	spec := &parser.Spec{
		Paths: map[string]*parser.PathItem{
			"/pets": {
				Post: &parser.Operation{
					OperationID: "createPet",
					RequestBody: &parser.RequestBody{
						Content: map[string]*parser.MediaType{
							"application/json": {Schema: &parser.Schema{
								Type:                 "object",
								AdditionalProperties: false,
								Properties: map[string]*parser.Schema{
									"name": {Type: "string"},
								},
							}},
						},
					},
					Responses: map[string]*parser.Response{
						"200": {
							Content: map[string]*parser.MediaType{
								"application/json": {Schema: &parser.Schema{Type: "object"}},
							},
						},
					},
				},
			},
		},
	}

	_, diags := OperationsFromSpecWithDiagnostics(spec)
	for _, d := range diags {
		if strings.Contains(d.Summary, "additionalProperties") {
			t.Fatalf("expected NO warning for additionalProperties: false (benign, closed set is Terraform default), got: %s: %s", d.Summary, d.Detail)
		}
	}
}

// TestOperationsFromSpec_FormDataParameterWarns verifies that a formData
// parameter (OpenAPI 2.0 form-encoded request body) is surfaced as a fail-loud
// Warning rather than silently dropped: the generated request body only encodes
// JSON, so the operation is kept honestly scaffolded.
func TestOperationsFromSpec_FormDataParameterWarns(t *testing.T) {
	// A non-primitive formData parameter (file upload) cannot be form-encoded
	// from a typed attribute, so the operation stays honestly scaffolded and a
	// fail-loud warning surfaces why. Primitive formData (string/integer/
	// number/boolean) is now wired and does not warn (see
	// TestOperationsFromSpec_PrimitiveFormDataDoesNotWarn).
	spec := &parser.Spec{
		Paths: map[string]*parser.PathItem{
			"/uploads": {
				Post: &parser.Operation{
					OperationID: "uploadFile",
					Parameters: []parser.Parameter{
						{Name: "file", In: "formData", Schema: &parser.Schema{Type: "file"}},
					},
					Responses: map[string]*parser.Response{
						"200": {Description: "ok"},
					},
				},
			},
		},
	}

	_, diags := OperationsFromSpecWithDiagnostics(spec)
	var sawFormData bool
	for _, d := range diags {
		if d.Severity == diagnostics.Warning && strings.Contains(d.Summary, "formData") {
			sawFormData = true
		}
	}
	if !sawFormData {
		t.Errorf("expected a formData-not-wired warning, got %v", diags)
	}
}

// TestOperationsFromSpec_FormDataInBodyContentWarns checks that the
// v2 parser normalizes `in: formData` parameters into the request body's
// form/multipart content schema (and drops them from op.Parameters), so a
// non-primitive formData property (file upload, object, array) surfaces the
// fail-loud "formData parameter not wired" Warning by walking the request body
// content — not just the direct formData parameters.
func TestOperationsFromSpec_FormDataInBodyContentWarns(t *testing.T) {
	spec := &parser.Spec{
		Paths: map[string]*parser.PathItem{
			"/uploads": {
				Post: &parser.Operation{
					OperationID: "uploadFile",
					RequestBody: &parser.RequestBody{
						Content: map[string]*parser.MediaType{
							"multipart/form-data": {
								Schema: &parser.Schema{
									Type: "object",
									Properties: map[string]*parser.Schema{
										"file":    {Type: "file"},
										"caption": {Type: "string"},
									},
								},
							},
						},
					},
					Responses: map[string]*parser.Response{
						"200": {Description: "ok"},
					},
				},
			},
		},
	}

	_, diags := OperationsFromSpecWithDiagnostics(spec)
	var fileWarn, captionWarn bool
	for _, d := range diags {
		if d.Severity != diagnostics.Warning || !strings.Contains(d.Summary, "formData") {
			continue
		}
		if strings.Contains(d.Detail, "file") {
			fileWarn = true
		}
		if strings.Contains(d.Detail, "caption") {
			captionWarn = true
		}
	}
	if !fileWarn {
		t.Errorf("expected a formData-not-wired Warning for the file property, got %v", diags)
	}
	if captionWarn {
		t.Errorf("primitive formData property caption must not warn (it is wired), got %v", diags)
	}
}

// TestOperationsFromSpec_PrimitiveFormDataDoesNotWarn verifies that a
// primitive (string) formData parameter is wired as
// application/x-www-form-urlencoded and so does not emit the not-wired warning.
func TestOperationsFromSpec_PrimitiveFormDataDoesNotWarn(t *testing.T) {
	spec := &parser.Spec{
		Paths: map[string]*parser.PathItem{
			"/uploads": {
				Post: &parser.Operation{
					OperationID: "uploadFile",
					Parameters: []parser.Parameter{
						{Name: "name", In: "formData", Schema: &parser.Schema{Type: "string"}},
					},
					Responses: map[string]*parser.Response{
						"200": {Description: "ok"},
					},
				},
			},
		},
	}

	_, diags := OperationsFromSpecWithDiagnostics(spec)
	for _, d := range diags {
		if d.Severity == diagnostics.Warning && strings.Contains(d.Summary, "formData") {
			t.Errorf("primitive formData parameter must not warn (it is wired), got: %s: %s", d.Summary, d.Detail)
		}
	}
}

// TestOperationsFromSpec_DefaultResponseNotSuccess checks that the `default`
// response is the OpenAPI catch-all and frequently describes errors, so it is
// NOT treated as the success schema. An operation that declares only a default
// (plus error codes) carries no response schema and surfaces a fail-loud
// warning instead of deriving the entire resource shape from the default.
func TestOperationsFromSpec_DefaultResponseNotSuccess(t *testing.T) {
	spec := &parser.Spec{
		Paths: map[string]*parser.PathItem{
			"/pets": {
				Get: &parser.Operation{
					OperationID: "listPets",
					Responses: map[string]*parser.Response{
						"404": {
							Content: map[string]*parser.MediaType{
								"application/json": {Schema: &parser.Schema{Type: "object"}},
							},
						},
						"default": {
							Headers: map[string]*parser.Header{
								"Link": {},
							},
							Content: map[string]*parser.MediaType{
								"application/json": {Schema: &parser.Schema{Type: "array"}},
							},
						},
					},
				},
			},
		},
	}

	ops, diags := OperationsFromSpecWithDiagnostics(spec)
	got := ops["/pets"][MethodGet]

	if got.ResponseBody {
		t.Errorf("ResponseBody = %v, want false (no 2xx success response)", got.ResponseBody)
	}
	if got.ResponseSchema != nil {
		t.Errorf("ResponseSchema = %+v, want nil (default must not be used as the success schema)", got.ResponseSchema)
	}
	if len(got.ResponseHeaders) != 0 {
		t.Errorf("ResponseHeaders = %v, want none (default headers must not be adopted)", got.ResponseHeaders)
	}
	warned := false
	for _, d := range diags {
		if d.Severity == diagnostics.Warning && strings.Contains(d.Summary, "no 2xx response") {
			warned = true
		}
	}
	if !warned {
		t.Errorf("expected a fail-loud warning that the default response is not used as success, got diags=%v", diags)
	}
}

// TestOperationsFromSpec_ContentBearing2xxBeatsEmptyLower2xx locks in the
// other half: an empty 200 (no content) must not shadow a
// content-bearing 201 just because 200 sorts first.
func TestOperationsFromSpec_ContentBearing2xxBeatsEmptyLower2xx(t *testing.T) {
	spec := &parser.Spec{
		Paths: map[string]*parser.PathItem{
			"/pets": {
				Post: &parser.Operation{
					OperationID: "createPet",
					Responses: map[string]*parser.Response{
						"200": {}, // declared but carries no content
						"201": {
							Content: map[string]*parser.MediaType{
								"application/json": {Schema: &parser.Schema{Type: "object"}},
							},
						},
					},
				},
			},
		},
	}

	ops := OperationsFromSpec(spec)
	got := ops["/pets"][MethodPost]

	if !got.ResponseBody {
		t.Errorf("ResponseBody = %v, want true", got.ResponseBody)
	}
	if got.ResponseSchema == nil || got.ResponseSchema.Type != "object" {
		t.Errorf("ResponseSchema.Type = %v, want object (content-bearing 201 should win over empty 200)", got.ResponseSchema)
	}
}

func sortedStrings(s []string) []string {
	out := append([]string(nil), s...)
	sort.Strings(out)
	return out
}

func TestSchemaTypeString(t *testing.T) {
	cases := []struct {
		in   any
		want string
	}{
		{"string", "string"},
		{[]any{"string"}, "string"},
		{[]any{"string", "null"}, "string"},
		{[]any{"null", "string"}, "string"},
		// JSON Schema 3.1 multi-type unions fall back to Dynamic.
		{[]any{"string", "integer"}, ""},
		{[]any{"string", "integer", "null"}, ""},
		{[]any{"null"}, "null"},
		{[]any{"integer", "number"}, "number"},
		{nil, ""},
		{42, ""},
	}
	for _, tc := range cases {
		if got := schemaTypeString(tc.in); got != tc.want {
			t.Errorf("schemaTypeString(%#v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestFirstContentSchemaDeterministicForNonJSON checks that when no
// application/json entry is present, the schema is selected from the
// schema-bearing media type that sorts first lexicographically, so the result
// is stable regardless of map iteration order.
func TestFirstContentSchemaDeterministicForNonJSON(t *testing.T) {
	hal := &parser.Schema{Type: "object", Description: "hal"}
	problem := &parser.Schema{Type: "object", Description: "problem"}
	content := map[string]*parser.MediaType{
		"application/problem+json": {Schema: problem},
		"application/hal+json":     {Schema: hal},
	}
	// "application/hal+json" < "application/problem+json" lexicographically.
	got := firstContentSchema(content)
	if got != hal {
		t.Fatalf("expected hal schema (lexicographically first), got %+v", got)
	}

	// application/json is always preferred when present, regardless of order.
	jsonSchema := &parser.Schema{Type: "object", Description: "json"}
	content["application/json"] = &parser.MediaType{Schema: jsonSchema}
	if got := firstContentSchema(content); got != jsonSchema {
		t.Fatalf("expected application/json schema to be preferred, got %+v", got)
	}
}

// TestSchemaSpecFromParserOpaqueStopsRecursion checks that an Opaque
// schema (a $ref cycle boundary set by the parser) is treated as an opaque
// boundary, so a self-referential Properties graph does not recurse forever.
func TestSchemaSpecFromParserOpaqueStopsRecursion(t *testing.T) {
	cyclic := &parser.Schema{Type: "object"}
	cyclic.Properties = map[string]*parser.Schema{"self": cyclic}
	cyclic.Opaque = true

	// This would hang/stack-overflow without the Opaque guard.
	spec := schemaSpecFromParser(nil, cyclic, nil)
	if spec == nil {
		t.Fatal("expected non-nil SchemaSpec")
	}
	if spec.Type != "object" {
		t.Fatalf("expected type object, got %q", spec.Type)
	}
	// An opaque boundary keeps its scalar fields but must not expand nested
	// schemas, so Properties is empty even though the source had one.
	if len(spec.Properties) != 0 {
		t.Fatalf("expected opaque boundary to drop nested Properties, got %d", len(spec.Properties))
	}
}

// TestSchemaSpecFromParserDepthCap locks in the depth backstop: a
// pathologically deep (non-cyclic) schema is cut at the limit, which is
// reported once. One that just fits is complete.
func TestSchemaSpecFromParserDepthCap(t *testing.T) {
	// Build a 5000-deep chain of object.schemas.nested.
	leaf := &parser.Schema{Type: "string"}
	curr := leaf
	for i := 0; i < 5000; i++ {
		parent := &parser.Schema{Type: "object"}
		parent.Properties = map[string]*parser.Schema{"nested": curr}
		curr = parent
	}
	var diags diagnostics.Diagnostics
	if got := specDepth(schemaSpecFromParser(nil, curr, &diags)); got != maxSchemaDepth {
		t.Errorf("the schema has %d levels, want %d", got, maxSchemaDepth)
	}
	if len(diags) != 1 || diags[0].Severity != diagnostics.Warning || diags[0].Summary != "Schema is nested too deeply" {
		t.Errorf("diagnostics = %v", diags)
	}

	fits := leaf
	for range maxSchemaDepth {
		fits = &parser.Schema{Type: "object", Properties: map[string]*parser.Schema{"nested": fits}}
	}
	diags = nil
	if got := specDepth(schemaSpecFromParser(nil, fits, &diags)); got != maxSchemaDepth || len(diags) > 0 {
		t.Errorf("the schema has %d levels, want %d; diagnostics = %v", got, maxSchemaDepth, diags)
	}
}

// specDepth returns how many levels of "nested" properties are in spec.
func specDepth(spec *SchemaSpec) int {
	depth := 0
	for spec != nil {
		nested, ok := spec.Properties["nested"]
		if !ok {
			break
		}
		depth++
		spec = &nested
	}
	return depth
}

// TestSchemaSpecFromParserResolvesNestedRef checks that a $ref inside an object
// property (and inside an array's items) is resolved against components.schemas
// during SchemaSpec conversion, so the referenced shape contributes its real
// properties instead of falling back to Dynamic. Previously only the top-level
// request/response $ref was resolved; nested property $refs produced an empty
// (Dynamic) SchemaSpec.
func TestSchemaSpecFromParserResolvesNestedRef(t *testing.T) {
	category := &parser.Schema{
		Type: "object",
		Properties: map[string]*parser.Schema{
			"name": {Type: "string"},
		},
	}
	tag := &parser.Schema{
		Type: "object",
		Properties: map[string]*parser.Schema{
			"name": {Type: "string"},
		},
	}
	pet := &parser.Schema{
		Type: "object",
		Properties: map[string]*parser.Schema{
			// A nested $ref to a component schema.
			"category": {Ref: "#/components/schemas/Category"},
			// An array whose items are a nested $ref.
			"tags": {
				Type:  "array",
				Items: &parser.Schema{Ref: "#/components/schemas/Tag"},
			},
			// A plain primitive for control.
			"id": {Type: "integer"},
		},
	}
	spec := &parser.Spec{
		Components: &parser.Components{
			Schemas: map[string]*parser.Schema{
				"Pet":      pet,
				"Category": category,
				"Tag":      tag,
			},
		},
	}

	// Resolve a top-level $ref to Pet; its nested property/array $refs must
	// also resolve.
	got := schemaSpecFromParser(spec, &parser.Schema{Ref: "#/components/schemas/Pet"}, nil)
	if got == nil {
		t.Fatal("expected non-nil SchemaSpec")
	}
	if len(got.Properties) != 3 {
		t.Fatalf("expected 3 properties on Pet, got %d: %+v", len(got.Properties), got.Properties)
	}

	cat, ok := got.Properties["category"]
	if !ok {
		t.Fatal("expected category property")
	}
	if len(cat.Properties) != 1 {
		t.Errorf("expected category $ref resolved to an object with 1 property, got %+v", cat)
	}
	if _, ok := cat.Properties["name"]; !ok {
		t.Errorf("expected category.name resolved from $ref, got %+v", cat.Properties)
	}

	tags, ok := got.Properties["tags"]
	if !ok {
		t.Fatal("expected tags property")
	}
	if tags.Items == nil {
		t.Fatalf("expected tags array items resolved from $ref, got nil Items")
	}
	if len(tags.Items.Properties) != 1 {
		t.Errorf("expected tags[].name resolved from $ref (1 property), got %+v", tags.Items)
	}
}

// TestSchemaSpecFromParserCrossPropertyCycleBounded locks in the visited-set
// cycle defense: a cross-property $ref cycle (A.b -> $ref B, B.a -> $ref A)
// that is NOT marked Opaque by the parser must stop at the cycle boundary
// instead of recursing to maxSchemaDepth and emitting pathological nesting. The
// result is a shallow (bounded) schema, and the call returns promptly.
func TestSchemaSpecFromParserCrossPropertyCycleBounded(t *testing.T) {
	a := &parser.Schema{Type: "object"}
	b := &parser.Schema{Type: "object"}
	a.Properties = map[string]*parser.Schema{"b": {Ref: "#/components/schemas/B"}}
	b.Properties = map[string]*parser.Schema{"a": {Ref: "#/components/schemas/A"}}
	spec := &parser.Spec{
		Components: &parser.Components{
			Schemas: map[string]*parser.Schema{"A": a, "B": b},
		},
	}

	done := make(chan struct{})
	var got *SchemaSpec
	go func() {
		got = schemaSpecFromParser(spec, &parser.Schema{Ref: "#/components/schemas/A"}, nil)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("schemaSpecFromParser hung on a cross-property cycle (visited-set defense regressed)")
	}
	if got == nil {
		t.Fatal("expected non-nil SchemaSpec")
	}
	bProp, ok := got.Properties["b"]
	if !ok {
		t.Fatal("expected property b on A")
	}
	aProp, ok := bProp.Properties["a"]
	if !ok {
		t.Fatal("expected property a on B (resolved once before the cycle boundary)")
	}
	// a is the cycle boundary: it must not descend further, so it carries no
	// nested Properties/Items. This is what keeps the generated nesting shallow.
	if len(aProp.Properties) != 0 || aProp.Items != nil {
		t.Errorf("expected cycle boundary to stop descent (no nested shape), got Properties=%v Items=%+v", aProp.Properties, aProp.Items)
	}
}

// TestSchemaSpecFromParserCyclicDepthBounded locks in the circular-schema fix
// (docs/PROJECT_DESIGN.md §12.4): a $ref the parser marks Opaque
// is expanded up to maxCyclicDepth levels — preserving first-entry properties so
// the generated attribute stays a concrete object instead of degrading to
// Dynamic — and then cut to an opaque boundary, so the conversion returns
// promptly instead of re-expanding the cycle on every descent (the generator
// hang). This mirrors TestSchemaSpecFromParserCrossPropertyCycleBounded but
// exercises the Opaque/cycleDepth path the parser drives on real specs.
func TestSchemaSpecFromParserCyclicDepthBounded(t *testing.T) {
	// Department: id, subDepartments (array of Department). The items ref-holder
	// is Opaque, exactly as the parser marks it (Department is circular).
	department := &parser.Schema{Type: "object"}
	department.Properties = map[string]*parser.Schema{
		"id":             {Type: "string"},
		"subDepartments": {Type: "array", Items: &parser.Schema{Ref: "#/components/schemas/Department", Opaque: true}},
	}
	spec := &parser.Spec{
		Components: &parser.Components{
			Schemas: map[string]*parser.Schema{"Department": department},
		},
	}

	// Top-level ref to Department; its ref-holder is Opaque (Department is
	// circular). Must return promptly instead of hanging on the self-cycle.
	done := make(chan struct{})
	var got *SchemaSpec
	go func() {
		got = schemaSpecFromParser(spec, &parser.Schema{Ref: "#/components/schemas/Department", Opaque: true}, nil)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("schemaSpecFromParser hung on a self-referential Opaque cycle (cycleDepth bound regressed)")
	}
	if got == nil {
		t.Fatal("expected non-nil SchemaSpec")
	}
	// First-entry properties are preserved: Department keeps its scalar fields,
	// so the generated attribute is a concrete object rather than Dynamic.
	if got.Type != "object" {
		t.Fatalf("expected type object (first-entry properties preserved), got %q", got.Type)
	}
	if len(got.Properties) == 0 {
		t.Fatal("expected first-entry properties preserved (non-empty Properties), got none")
	}
	sub, ok := got.Properties["subDepartments"]
	if !ok {
		t.Fatal("expected subDepartments property preserved at the first entry")
	}
	if sub.Items == nil {
		t.Fatal("expected subDepartments items expanded one level (not a scalar boundary)")
	}
	// The first-level expansion descends into Department again (cycleDepth 1 -> 2);
	// at cycleDepth == maxCyclicDepth the cycle is cut, so the next re-entry carries
	// no nested shape. This is what keeps the IR finite and shallow.
	if len(sub.Items.Properties) == 0 {
		t.Fatalf("expected the expanded level to carry Department's properties, got none")
	}
	// At the cut the recursing property is left out entirely (an empty
	// placeholder would render as Dynamic and poison enclosing lists).
	if _, ok := sub.Items.Properties["subDepartments"]; ok {
		t.Error("expected the recursing subDepartments dropped at maxCyclicDepth")
	}
	if _, ok := sub.Items.Properties["id"]; !ok {
		t.Error("expected the expanded level to keep its non-recursive id")
	}
}

// TestSchemaSpecFromParser_MaxRecursionDepthOption pins the configurable
// bound: one more level is modeled per extra depth, and the truncation is
// reported once as Info.
func TestSchemaSpecFromParser_MaxRecursionDepthOption(t *testing.T) {
	department := &parser.Schema{Type: "object"}
	department.Properties = map[string]*parser.Schema{
		"id":             {Type: "string"},
		"subDepartments": {Type: "array", Items: &parser.Schema{Ref: "#/components/schemas/Department", Opaque: true}},
	}
	spec := &parser.Spec{Components: &parser.Components{Schemas: map[string]*parser.Schema{"Department": department}}}
	levels := func(depth int) (int, diagnostics.Diagnostics) {
		var diags diagnostics.Diagnostics
		got := schemaSpecFromParserWithOptions(spec, &parser.Schema{Ref: "#/components/schemas/Department", Opaque: true}, SchemaOptions{MaxRecursionDepth: depth}, &diags)
		n := 0
		for cur := got; cur != nil; n++ {
			sub, ok := cur.Properties["subDepartments"]
			if !ok {
				break
			}
			cur = sub.Items
		}
		return n, diags
	}
	two, diags := levels(0)
	four, _ := levels(4)
	if four != two+2 {
		t.Errorf("levels at depth 4 = %d, at default = %d; want two more", four, two)
	}
	infos := 0
	for _, d := range diags {
		if d.Summary == "recursive schema truncated" && d.Severity == diagnostics.Info {
			infos++
		}
	}
	if infos != 1 {
		t.Errorf("want exactly one truncation Info, got %d: %v", infos, diags)
	}
}

// TestSchemaSpecFromParserCyclicMemoSound locks in the memo soundness half of
// the fix: a cyclic component reached at two different cycleDepths within one
// conversion must produce two distinct forms (one expanded, one cut), not a
// single conflated cached form. The pre-fix memo was keyed only on the schema
// pointer, so whichever path converted first won and other paths got the wrong
// (over- or under-expanded) shape; keying on (schema, cycleDepth) fixes that.
func TestSchemaSpecFromParserCyclicMemoSound(t *testing.T) {
	// department: id, subDepartments (array of Department), cyclic.
	department := &parser.Schema{Type: "object"}
	department.Properties = map[string]*parser.Schema{
		"id":             {Type: "string"},
		"subDepartments": {Type: "array", Items: &parser.Schema{Ref: "#/components/schemas/Department", Opaque: true}},
	}
	// wrapper: a second cyclic schema that also references Department, so
	// Department is reached at cycleDepth 1 (via "direct") and cycleDepth 2 (via
	// "through" -> Wrapper.dept) in the same top-level conversion.
	wrapper := &parser.Schema{Type: "object"}
	wrapper.Properties = map[string]*parser.Schema{
		"dept": {Ref: "#/components/schemas/Department", Opaque: true},
	}
	spec := &parser.Spec{
		Components: &parser.Components{
			Schemas: map[string]*parser.Schema{"Department": department, "Wrapper": wrapper},
		},
	}
	root := &parser.Schema{Type: "object", Properties: map[string]*parser.Schema{
		"direct":  {Ref: "#/components/schemas/Department", Opaque: true},
		"through": {Ref: "#/components/schemas/Wrapper", Opaque: true},
	}}

	got := schemaSpecFromParser(spec, root, nil)
	if got == nil {
		t.Fatal("expected non-nil SchemaSpec")
	}
	direct, ok := got.Properties["direct"]
	if !ok {
		t.Fatal("expected direct property")
	}
	through, ok := got.Properties["through"]
	if !ok {
		t.Fatal("expected through property")
	}
	// "direct" reaches Department at cycleDepth 1, so its subDepartments items
	// expand one more level (Department at cycleDepth 2, which then cuts).
	directSub, ok := direct.Properties["subDepartments"]
	if !ok || directSub.Items == nil {
		t.Fatal("expected direct.subDepartments to be expanded (cycleDepth 1 -> 2)")
	}
	if len(directSub.Items.Properties) == 0 {
		t.Error("expected direct.subDepartments items to carry Department's properties (expanded form)")
	}
	// "through" reaches Department at cycleDepth 2 (through -> Wrapper.dept), so
	// Department's own cyclic ref (subDepartments) is cut: its items is a scalar
	// boundary carrying no nested shape.
	throughDept, ok := through.Properties["dept"]
	if !ok {
		t.Fatal("expected through.dept (Department reached via Wrapper)")
	}
	if _, ok := throughDept.Properties["subDepartments"]; ok {
		t.Error("expected through.dept.subDepartments dropped at maxCyclicDepth (the cut form)")
	}
	// The two Department occurrences have distinct shapes (expanded vs cut);
	// a sound memo must not conflate them. If the memo were keyed on the schema
	// pointer alone, the cut form and the expanded form would collapse into one
	// and one of these assertions would fail.
}

// names no component schema does not panic and falls back to an empty (Dynamic)
// shape rather than dropping the property — fail-loud is the renderer's job via
// diagnostics, but the SchemaSpec must remain structurally valid.
func TestSchemaSpecFromParserNestedRefUnresolvable(t *testing.T) {
	spec := &parser.Spec{
		Components: &parser.Components{
			Schemas: map[string]*parser.Schema{},
		},
	}
	parent := &parser.Schema{
		Type: "object",
		Properties: map[string]*parser.Schema{
			"missing": {Ref: "#/components/schemas/Missing"},
			"id":      {Type: "string"},
		},
	}
	got := schemaSpecFromParser(spec, parent, nil)
	if got == nil {
		t.Fatal("expected non-nil SchemaSpec")
	}
	if len(got.Properties) != 2 {
		t.Fatalf("expected 2 properties (missing + id), got %d", len(got.Properties))
	}
	// The unresolvable ref yields an empty schema (no type, no properties);
	// the sibling primitive is unaffected.
	if _, ok := got.Properties["id"]; !ok {
		t.Errorf("expected id property present alongside unresolvable ref, got %+v", got.Properties)
	}
}

// TestSchemaSpecFromParserFlattensNestedAllOf locks in allOf flattening inside
// nested properties: a property whose schema composes two
// object schemas via allOf must carry the union of their properties (and the
// union of their required lists) instead of falling back to Dynamic.
func TestSchemaSpecFromParserFlattensNestedAllOf(t *testing.T) {
	spec := &parser.Spec{
		Components: &parser.Components{
			Schemas: map[string]*parser.Schema{
				"Base": {
					Type:     "object",
					Required: []string{"id"},
					Properties: map[string]*parser.Schema{
						"id": {Type: "string"},
					},
				},
				"Traits": {
					Type: "object",
					Properties: map[string]*parser.Schema{
						"name": {Type: "string"},
						"tags": {Type: "array", Items: &parser.Schema{Type: "string"}},
					},
					Required: []string{"name"},
				},
			},
		},
	}
	parent := &parser.Schema{
		Type: "object",
		Properties: map[string]*parser.Schema{
			"item": {
				AllOf: []*parser.Schema{
					{Ref: "#/components/schemas/Base"},
					{Ref: "#/components/schemas/Traits"},
				},
			},
		},
	}
	got := schemaSpecFromParser(spec, parent, nil)
	if got == nil {
		t.Fatal("expected non-nil SchemaSpec")
	}
	item, ok := got.Properties["item"]
	if !ok {
		t.Fatal("expected item property")
	}
	if len(item.Properties) != 3 {
		t.Fatalf("expected allOf-flattened item to have 3 properties (id,name,tags), got %d: %+v", len(item.Properties), item.Properties)
	}
	for _, want := range []string{"id", "name", "tags"} {
		if _, ok := item.Properties[want]; !ok {
			t.Errorf("expected flattened property %q, got %+v", want, item.Properties)
		}
	}
	// Required is the union of Base.Required (id) and Traits.Required (name).
	wantRequired := map[string]bool{"id": true, "name": true}
	for _, r := range item.Required {
		if !wantRequired[r] {
			t.Errorf("unexpected required entry %q in %v", r, item.Required)
		}
		delete(wantRequired, r)
	}
	if len(wantRequired) > 0 {
		t.Errorf("missing required entries %v (got %v)", wantRequired, item.Required)
	}
	// Array items from the Traits member survive the merge.
	if item.Properties["tags"].Items == nil {
		t.Errorf("expected tags array items to survive allOf merge, got %+v", item.Properties["tags"])
	}
}

// TestSchemaSpecFromParserAllOfConflictWarns checks that when two
// allOf members define the same property with different schemas, the first
// member's definition wins (first-wins) and a Warning naming the property is
// emitted instead of the drop being silent.
func TestSchemaSpecFromParserAllOfConflictWarns(t *testing.T) {
	spec := &parser.Spec{
		Components: &parser.Components{
			Schemas: map[string]*parser.Schema{
				"One": {Type: "object", Properties: map[string]*parser.Schema{"name": {Type: "string"}}},
				"Two": {Type: "object", Properties: map[string]*parser.Schema{"name": {Type: "integer"}}},
			},
		},
	}
	parent := &parser.Schema{
		AllOf: []*parser.Schema{
			{Ref: "#/components/schemas/One"},
			{Ref: "#/components/schemas/Two"},
		},
	}
	var diags diagnostics.Diagnostics
	got := schemaSpecFromParser(spec, parent, &diags)
	if got == nil {
		t.Fatal("expected non-nil SchemaSpec")
	}
	// First-wins: name keeps the string type from the first member.
	prop, ok := got.Properties["name"]
	if !ok {
		t.Fatal("expected name property")
	}
	if prop.Type != "string" {
		t.Errorf("name type = %q, want string (first allOf member wins)", prop.Type)
	}
	if !hasWarning(diags, "allOf members cannot be combined") || !hasWarning(diags, "properties.name.type") {
		t.Fatalf("expected an allOf conflict Warning naming the property, got diags: %+v", diags)
	}
}

// TestSchemaSpecFromParserRefNameNotLeakedAcrossRefs checks that a
// memoized SchemaSpec returned for an acyclic ref is a copy, so the RefName a
// caller stamps on one ref does not leak into later refs to the same underlying
// schema. Without the copy, both oneOf variants here would end up carrying the
// same RefName, and which one won would depend on map-iteration order — breaking
// byte-identical determinism.
func TestSchemaSpecFromParserRefNameNotLeakedAcrossRefs(t *testing.T) {
	spec := &parser.Spec{
		Components: &parser.Components{
			Schemas: map[string]*parser.Schema{
				"Pet": {
					Type: "object",
					Properties: map[string]*parser.Schema{
						"name": {Type: "string"},
					},
				},
				"PetAlias": {
					Ref: "#/components/schemas/Pet",
				},
			},
		},
	}
	parent := &parser.Schema{
		OneOf: []*parser.Schema{
			{Ref: "#/components/schemas/Pet"},
			{Ref: "#/components/schemas/PetAlias"},
		},
	}

	// Convert twice: the RefNames must be identical across runs.
	for i := 0; i < 2; i++ {
		got := schemaSpecFromParser(spec, parent, nil)
		if got == nil {
			t.Fatal("expected non-nil SchemaSpec")
		}
		if len(got.OneOf) != 2 {
			t.Fatalf("expected 2 oneOf variants, got %d: %+v", len(got.OneOf), got.OneOf)
		}
		names := map[string]bool{}
		for _, v := range got.OneOf {
			names[v.RefName] = true
		}
		if !names["Pet"] {
			t.Errorf("iteration %d: expected a variant with RefName %q, got %v", i, "Pet", got.OneOf)
		}
		if !names["PetAlias"] {
			t.Errorf("iteration %d: expected a variant with RefName %q (not leaked %q), got %v", i, "PetAlias", "Pet", got.OneOf)
		}
	}
}

// TestSchemaSpecFromParserOneOfAnyOfCaptured locks in oneOf/anyOf composition
// in nested properties: the composition is not flattened
// into a single object (semantically wrong for alternatives) but captured as
// variants, which the IR models as a typed variant object, so no warning is
// emitted.
func TestSchemaSpecFromParserOneOfAnyOfCaptured(t *testing.T) {
	spec := &parser.Spec{
		Components: &parser.Components{
			Schemas: map[string]*parser.Schema{
				"Cat": {Type: "object", Properties: map[string]*parser.Schema{"meow": {Type: "string"}}},
				"Dog": {Type: "object", Properties: map[string]*parser.Schema{"bark": {Type: "string"}}},
			},
		},
	}
	parent := &parser.Schema{
		Type: "object",
		Properties: map[string]*parser.Schema{
			"pet":  {OneOf: []*parser.Schema{{Ref: "#/components/schemas/Cat"}, {Ref: "#/components/schemas/Dog"}}},
			"obj":  {AnyOf: []*parser.Schema{{Ref: "#/components/schemas/Cat"}, {Ref: "#/components/schemas/Dog"}}},
			"name": {Type: "string"},
		},
	}
	var diags diagnostics.Diagnostics
	got := schemaSpecFromParser(spec, parent, &diags)
	if got == nil {
		t.Fatal("expected non-nil SchemaSpec")
	}
	if len(got.Properties) != 3 {
		t.Fatalf("expected 3 properties preserved, got %d", len(got.Properties))
	}
	// oneOf/anyOf are NOT flattened into the union of variant properties.
	pet := got.Properties["pet"]
	if len(pet.Properties) != 0 {
		t.Errorf("expected oneOf NOT flattened (no variant properties), got %+v", pet.Properties)
	}
	if len(pet.OneOf) != 2 || len(got.Properties["obj"].AnyOf) != 2 {
		t.Errorf("expected the oneOf/anyOf variants captured, got oneOf=%d anyOf=%d", len(pet.OneOf), len(got.Properties["obj"].AnyOf))
	}
	for _, d := range diags {
		if strings.Contains(d.Summary, "oneOf") || strings.Contains(d.Summary, "anyOf") {
			t.Errorf("nested oneOf/anyOf is modeled and must not warn, got %+v", d)
		}
	}
}

// objSpec builds a flat object SchemaSpec with the given property names mapped
// to string scalars, used as a stand-in request body or envelope payload.
func objSpec(props ...string) *SchemaSpec {
	p := make(map[string]SchemaSpec, len(props))
	for _, name := range props {
		p[name] = SchemaSpec{Type: "string"}
	}
	return &SchemaSpec{Type: "object", Properties: p}
}

func TestUnwrapResponseEnvelope(t *testing.T) {
	inner := SchemaSpec{
		Type: "object",
		Properties: map[string]SchemaSpec{
			"uuid": {Type: "string"},
			"name": {Type: "string"},
		},
	}
	wrap := func(key string, extra map[string]SchemaSpec) *SchemaSpec {
		props := map[string]SchemaSpec{key: inner}
		for k, v := range extra {
			props[k] = v
		}
		return &SchemaSpec{Type: "object", Properties: props}
	}

	tests := []struct {
		name        string
		spec        *SchemaSpec
		requestSpec *SchemaSpec
		wantKey     string
		wantUnwrap  bool
	}{
		{
			name:       "data envelope always unwrapped",
			spec:       wrap("data", map[string]SchemaSpec{"meta": {Type: "object", Properties: map[string]SchemaSpec{"total": {Type: "integer"}}}}),
			wantKey:    "data",
			wantUnwrap: true,
		},
		{
			name:        "arbitrary wrapper with flat request is unwrapped",
			spec:        wrap("agent", nil),
			requestSpec: objSpec("name", "description"),
			wantKey:     "agent",
			wantUnwrap:  true,
		},
		{
			name:        "arbitrary wrapper with no request body is unwrapped (read/data source)",
			spec:        wrap("agent", nil),
			requestSpec: nil,
			wantKey:     "agent",
			wantUnwrap:  true,
		},
		{
			name:        "same-key single-property request is NOT unwrapped (genuine wrapped resource)",
			spec:        wrap("agent", nil),
			requestSpec: &SchemaSpec{Type: "object", Properties: map[string]SchemaSpec{"agent": inner}},
			wantKey:     "",
			wantUnwrap:  false,
		},
		{
			name:        "wrapper with a non-companion peer field is NOT unwrapped",
			spec:        wrap("agent", map[string]SchemaSpec{"count": {Type: "integer"}}),
			requestSpec: objSpec("name"),
			wantKey:     "",
			wantUnwrap:  false,
		},
		{
			name:        "scalar wrapper value is NOT unwrapped",
			spec:        &SchemaSpec{Type: "object", Properties: map[string]SchemaSpec{"agent": {Type: "string"}}},
			requestSpec: objSpec("name"),
			wantKey:     "",
			wantUnwrap:  false,
		},
		{
			name:        "multi-field response is NOT unwrapped",
			spec:        objSpec("name", "description", "region"),
			requestSpec: objSpec("name", "description"),
			wantKey:     "",
			wantUnwrap:  false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, key := UnwrapResponseEnvelope(tc.spec, tc.requestSpec)
			if key != tc.wantKey {
				t.Errorf("envelope key = %q, want %q", key, tc.wantKey)
			}
			unwrap := key != "" && got != tc.spec
			if unwrap != tc.wantUnwrap {
				t.Errorf("unwrapped = %v, want %v (got=%v)", unwrap, tc.wantUnwrap, got)
			}
			if tc.wantUnwrap && got != nil && len(got.Properties) != len(inner.Properties) {
				t.Errorf("unwrapped schema should expose inner payload properties, got %d props", len(got.Properties))
			}
		})
	}
}

// TestUnwrapResponseEnvelope_CollectionContext locks in issue #40: a collection
// response shaped {<items>: [...], context: {...}} is an envelope, not a
// two-field resource. Unwrap it to the item array so list resources can wire.
// {object, context} stays wrapped — that is a real two-field resource.
func TestUnwrapResponseEnvelope_CollectionContext(t *testing.T) {
	item := &SchemaSpec{
		Type: "object",
		Properties: map[string]SchemaSpec{
			"id":   {Type: "string"},
			"name": {Type: "string"},
		},
	}
	mapsArray := SchemaSpec{Type: "array", Items: item}
	contextObj := SchemaSpec{
		Type:       "object",
		Properties: map[string]SchemaSpec{"offset": {Type: "integer"}},
	}

	t.Run("{maps, context} unwraps to the maps array", func(t *testing.T) {
		spec := &SchemaSpec{
			Type: "object",
			Properties: map[string]SchemaSpec{
				"maps":    mapsArray,
				"context": contextObj,
			},
		}
		got, key := UnwrapResponseEnvelope(spec, nil)
		if key != "maps" {
			t.Errorf("envelope key = %q, want %q", key, "maps")
		}
		if got == nil || !strings.EqualFold(got.Type, "array") {
			t.Fatalf("unwrapped type = %v, want array", got)
		}
		if got.Items == nil || len(got.Items.Properties) != 2 {
			t.Errorf("unwrapped array items should expose the map object, got %+v", got.Items)
		}
	})

	t.Run("{maps, context, meta} unwraps (meta is a companion)", func(t *testing.T) {
		spec := &SchemaSpec{
			Type: "object",
			Properties: map[string]SchemaSpec{
				"maps":    mapsArray,
				"context": contextObj,
				"meta":    {Type: "object", Properties: map[string]SchemaSpec{"total": {Type: "integer"}}},
			},
		}
		got, key := UnwrapResponseEnvelope(spec, nil)
		if key != "maps" {
			t.Errorf("envelope key = %q, want %q", key, "maps")
		}
		if got == nil || !strings.EqualFold(got.Type, "array") {
			t.Fatalf("unwrapped type = %v, want array", got)
		}
	})

	t.Run("{data, context} unwraps to the data array", func(t *testing.T) {
		spec := &SchemaSpec{
			Type: "object",
			Properties: map[string]SchemaSpec{
				"data":    mapsArray,
				"context": contextObj,
			},
		}
		got, key := UnwrapResponseEnvelope(spec, nil)
		if key != "data" {
			t.Errorf("envelope key = %q, want %q", key, "data")
		}
		if got == nil || !strings.EqualFold(got.Type, "array") {
			t.Fatalf("unwrapped type = %v, want array", got)
		}
	})

	t.Run("{agent, context} is NOT unwrapped (object payload, not a collection)", func(t *testing.T) {
		spec := &SchemaSpec{
			Type: "object",
			Properties: map[string]SchemaSpec{
				"agent":   innerObjectSpec(),
				"context": contextObj,
			},
		}
		got, key := UnwrapResponseEnvelope(spec, nil)
		if key != "" {
			t.Errorf("envelope key = %q, want empty (real two-field resource)", key)
		}
		if got != spec {
			t.Errorf("spec should be returned unchanged, got %+v", got)
		}
	})

	t.Run("{maps, clusters, context} is NOT unwrapped (two arrays)", func(t *testing.T) {
		spec := &SchemaSpec{
			Type: "object",
			Properties: map[string]SchemaSpec{
				"maps":     mapsArray,
				"clusters": mapsArray,
				"context":  contextObj,
			},
		}
		got, key := UnwrapResponseEnvelope(spec, nil)
		if key != "" {
			t.Errorf("envelope key = %q, want empty (ambiguous collection)", key)
		}
		if got != spec {
			t.Errorf("spec should be returned unchanged, got %+v", got)
		}
	})
}

func innerObjectSpec() SchemaSpec {
	return SchemaSpec{
		Type: "object",
		Properties: map[string]SchemaSpec{
			"uuid": {Type: "string"},
			"name": {Type: "string"},
		},
	}
}

// TestOperationsFromSpec_RequiredReadOnlyPropertyNoWarning asserts a property
// listed in required that is also readOnly emits no diagnostic: OpenAPI reads
// it as "always present in responses, never sent", which the schema builders
// already model as Computed. (Issue #40 originally warned; that fired on
// correct specs.)
func TestOperationsFromSpec_RequiredReadOnlyPropertyNoWarning(t *testing.T) {
	spec := &parser.Spec{
		Paths: map[string]*parser.PathItem{
			"/clients": {
				Post: &parser.Operation{
					OperationID: "createClient",
					RequestBody: &parser.RequestBody{
						Content: map[string]*parser.MediaType{
							"application/json": {Schema: &parser.Schema{
								Type:     "object",
								Required: []string{"clusterId", "name"},
								Properties: map[string]*parser.Schema{
									"clusterId": {Type: "string", ReadOnly: true},
									"name":      {Type: "string"},
								},
							}},
						},
					},
					Responses: map[string]*parser.Response{
						"201": {Description: "created"},
					},
				},
			},
		},
	}

	_, diags := OperationsFromSpecWithDiagnostics(spec)
	for _, d := range diags {
		if strings.Contains(d.Summary, "required") && strings.Contains(strings.ToLower(d.Summary), "readonly") {
			t.Errorf("required+readOnly is valid OpenAPI and must not warn, got: %+v", d)
		}
	}
}

// TestOperationsFromSpec_RequiredReadOnlyAbsentWhenNotBoth asserts a required
// writable property, or a readOnly property that is not required, does not
// emit the required+readOnly warning.
func TestOperationsFromSpec_RequiredReadOnlyAbsentWhenNotBoth(t *testing.T) {
	spec := &parser.Spec{
		Paths: map[string]*parser.PathItem{
			"/clients": {
				Post: &parser.Operation{
					OperationID: "createClient",
					RequestBody: &parser.RequestBody{
						Content: map[string]*parser.MediaType{
							"application/json": {Schema: &parser.Schema{
								Type:     "object",
								Required: []string{"name"},
								Properties: map[string]*parser.Schema{
									"clusterId": {Type: "string", ReadOnly: true},
									"name":      {Type: "string"},
								},
							}},
						},
					},
					Responses: map[string]*parser.Response{
						"201": {Description: "created"},
					},
				},
			},
		},
	}

	_, diags := OperationsFromSpecWithDiagnostics(spec)
	for _, d := range diags {
		if strings.Contains(strings.ToLower(d.Summary), "readonly") &&
			strings.Contains(d.Summary, "required") {
			t.Errorf("did not expect a required+readOnly warning, got: %+v", d)
		}
	}
}

// mergeMember combines an allOf member with the schema before it.
func mergeMember(dst *SchemaSpec, member SchemaSpec) []string {
	return refinement{keepText: true}.refine(dst, &member, "")
}

// TestMergeAllOfMember_Descriptions covers the interaction between the
// allOf first-wins property merge and property descriptions: prose alone must
// not read as a structural conflict (at any depth), a documented member must
// be able to document an undocumented one, and a genuinely conflicting member's
// prose must not be pasted onto the differently-shaped survivor.
func TestMergeAllOfMember_Descriptions(t *testing.T) {
	t.Run("same shape, different wording is not a conflict", func(t *testing.T) {
		dst := &SchemaSpec{Type: "object", Properties: map[string]SchemaSpec{
			"label": {Type: "string", Description: "First wording."},
		}}
		conflicts := mergeMember(dst, SchemaSpec{Properties: map[string]SchemaSpec{
			"label": {Type: "string", Description: "Second wording."},
		}})
		if len(conflicts) != 0 {
			t.Errorf("conflicts = %v, want none", conflicts)
		}
		if got := dst.Properties["label"].Description; got != "First wording." {
			t.Errorf("description = %q, want the first member's", got)
		}
	})

	t.Run("nested wording difference is not a conflict", func(t *testing.T) {
		nested := func(desc string) SchemaSpec {
			return SchemaSpec{Type: "object", Properties: map[string]SchemaSpec{
				"owner": {Type: "string", Description: desc},
			}}
		}
		dst := &SchemaSpec{Type: "object", Properties: map[string]SchemaSpec{"meta": nested("First wording.")}}
		conflicts := mergeMember(dst, SchemaSpec{Properties: map[string]SchemaSpec{"meta": nested("Second wording.")}})
		if len(conflicts) != 0 {
			t.Errorf("conflicts = %v, want none (only nested prose differs)", conflicts)
		}
	})

	t.Run("undocumented property adopts a later member's description", func(t *testing.T) {
		dst := &SchemaSpec{Type: "object", Properties: map[string]SchemaSpec{
			"label": {Type: "string"},
		}}
		if conflicts := mergeMember(dst, SchemaSpec{Properties: map[string]SchemaSpec{
			"label": {Type: "string", Description: "Adopted."},
		}}); len(conflicts) != 0 {
			t.Errorf("conflicts = %v, want none", conflicts)
		}
		if got := dst.Properties["label"].Description; got != "Adopted." {
			t.Errorf("description = %q, want %q", got, "Adopted.")
		}
	})

	t.Run("shape conflict still warns and does not adopt the dropped prose", func(t *testing.T) {
		dst := &SchemaSpec{Type: "object", Properties: map[string]SchemaSpec{
			"count": {Type: "string", Description: "As string."},
		}}
		conflicts := mergeMember(dst, SchemaSpec{Properties: map[string]SchemaSpec{
			"count": {Type: "integer", Description: "As integer."},
		}})
		if len(conflicts) != 1 || conflicts[0] != "properties.count.type" {
			t.Errorf("conflicts = %v, want [properties.count.type]", conflicts)
		}
		if got := dst.Properties["count"].Description; got != "As string." {
			t.Errorf("description = %q, want the surviving member's prose", got)
		}
	})

	t.Run("a member with no properties contributes nothing", func(t *testing.T) {
		dst := &SchemaSpec{Type: "object", Properties: map[string]SchemaSpec{
			"label": {Type: "string", Description: "Kept."},
		}}
		if conflicts := mergeMember(dst, SchemaSpec{Type: "object"}); conflicts != nil {
			t.Errorf("conflicts = %v, want nil", conflicts)
		}
		if got := dst.Properties["label"].Description; got != "Kept." {
			t.Errorf("description = %q, want it untouched", got)
		}
	})

	t.Run("undocumented property with a conflicting shape stays undocumented", func(t *testing.T) {
		dst := &SchemaSpec{Type: "object", Properties: map[string]SchemaSpec{
			"count": {Type: "string"},
		}}
		mergeMember(dst, SchemaSpec{Properties: map[string]SchemaSpec{
			"count": {Type: "integer", Description: "Describes the integer shape."},
		}})
		if got := dst.Properties["count"].Description; got != "" {
			t.Errorf("description = %q, want empty (the prose describes the dropped shape)", got)
		}
	})
}

// TestSameSchemaShape_IgnoresDescriptionAtEveryDepth covers the recursive
// description stripping. A SchemaSpec nests through Properties, Items,
// AdditionalProperties, OneOf and AnyOf; wording that differs in any of those
// positions is prose, not a structural conflict.
func TestSameSchemaShape_IgnoresDescriptionAtEveryDepth(t *testing.T) {
	cases := map[string]func(desc string) SchemaSpec{
		"top level": func(d string) SchemaSpec {
			return SchemaSpec{Type: "string", Description: d}
		},
		"object property": func(d string) SchemaSpec {
			return SchemaSpec{Type: "object", Properties: map[string]SchemaSpec{"x": {Type: "string", Description: d}}}
		},
		"array items": func(d string) SchemaSpec {
			return SchemaSpec{Type: "array", Items: &SchemaSpec{Type: "string", Description: d}}
		},
		"additionalProperties": func(d string) SchemaSpec {
			return SchemaSpec{Type: "object", AdditionalProperties: &SchemaSpec{Type: "string", Description: d}}
		},
		"oneOf variant": func(d string) SchemaSpec {
			return SchemaSpec{OneOf: []SchemaSpec{{Type: "string", Description: d}}}
		},
		"anyOf variant": func(d string) SchemaSpec {
			return SchemaSpec{AnyOf: []SchemaSpec{{Type: "string", Description: d}}}
		},
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			if !sameSchemaShape(build("First wording."), build("Second wording.")) {
				t.Error("descriptions differ but shapes match; want same shape")
			}
		})
	}

	t.Run("a real shape difference is still detected", func(t *testing.T) {
		if sameSchemaShape(SchemaSpec{Type: "array", Items: &SchemaSpec{Type: "string"}},
			SchemaSpec{Type: "array", Items: &SchemaSpec{Type: "integer"}}) {
			t.Error("array element types differ; want different shape")
		}
	})

	t.Run("an empty variant slice compares equal to none at all", func(t *testing.T) {
		if !sameSchemaShape(SchemaSpec{Type: "string", OneOf: []SchemaSpec{}}, SchemaSpec{Type: "string"}) {
			t.Error("an empty OneOf should normalize to nil")
		}
	})

	t.Run("pathological nesting hits the depth backstop without recursing forever", func(t *testing.T) {
		build := func() SchemaSpec {
			s := SchemaSpec{Type: "string"}
			for i := 0; i < maxSchemaDepth+5; i++ {
				inner := s
				s = SchemaSpec{Type: "array", Items: &inner}
			}
			return s
		}
		if !sameSchemaShape(build(), build()) {
			t.Error("identical deep schemas should compare equal")
		}
	})
}

func TestWarnOperationServerOverride_OperationDiffers(t *testing.T) {
	spec := &parser.Spec{
		Servers: []parser.Server{{URL: "https://api.example.com"}},
	}
	op := &parser.Operation{
		OperationID: "getThing",
		Servers:     []parser.Server{{URL: "https://staging.example.com"}},
	}
	var diags diagnostics.Diagnostics
	warnOperationServerOverride(&diags, spec, nil, op, op.OperationID)
	if len(diags) != 1 {
		t.Fatalf("warnOperationServerOverride diags = %d, want 1", len(diags))
	}
	if diags[0].Severity != diagnostics.Warning {
		t.Errorf("severity = %v, want Warning", diags[0].Severity)
	}
	if !strings.Contains(diags[0].Detail, "getThing") {
		t.Errorf("detail %q does not name the operation", diags[0].Detail)
	}
}

func TestWarnOperationServerOverride_PathItemDiffers(t *testing.T) {
	spec := &parser.Spec{
		Servers: []parser.Server{{URL: "https://api.example.com"}},
	}
	pi := &parser.PathItem{
		Servers: []parser.Server{{URL: "https://api.example.com/v1"}},
	}
	op := &parser.Operation{OperationID: "listThings"}
	var diags diagnostics.Diagnostics
	warnOperationServerOverride(&diags, spec, pi, op, op.OperationID)
	if len(diags) != 1 {
		t.Fatalf("warnOperationServerOverride diags = %d, want 1", len(diags))
	}
}

func TestWarnOperationServerOverride_NoWarning(t *testing.T) {
	cases := []struct {
		name string
		spec *parser.Spec
		pi   *parser.PathItem
		op   *parser.Operation
	}{
		{
			name: "no servers anywhere",
			spec: &parser.Spec{},
			op:   &parser.Operation{OperationID: "getThing"},
		},
		{
			name: "operation matches global",
			spec: &parser.Spec{Servers: []parser.Server{{URL: "https://api.example.com"}}},
			op:   &parser.Operation{OperationID: "getThing", Servers: []parser.Server{{URL: "https://api.example.com"}}},
		},
		{
			name: "path item matches global",
			spec: &parser.Spec{Servers: []parser.Server{{URL: "https://api.example.com"}}},
			pi:   &parser.PathItem{Servers: []parser.Server{{URL: "https://api.example.com"}}},
			op:   &parser.Operation{OperationID: "getThing"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var diags diagnostics.Diagnostics
			warnOperationServerOverride(&diags, tc.spec, tc.pi, tc.op, tc.op.OperationID)
			if len(diags) != 0 {
				t.Fatalf("warnOperationServerOverride diags = %d, want 0: %#v", len(diags), diags)
			}
		})
	}
}

func TestWarnOperationServerOverride_ExplicitEmptyOverride(t *testing.T) {
	// An explicit empty operation-level servers list overrides the global
	// servers to "none", which the generated client cannot honor.
	spec := &parser.Spec{
		Servers: []parser.Server{{URL: "https://api.example.com"}},
	}
	op := &parser.Operation{
		OperationID: "getThing",
		Servers:     []parser.Server{},
	}
	var diags diagnostics.Diagnostics
	warnOperationServerOverride(&diags, spec, nil, op, op.OperationID)
	if len(diags) != 1 {
		t.Fatalf("warnOperationServerOverride diags = %d, want 1", len(diags))
	}
}

func TestOperationsFromSpecWithDiagnostics_ServerOverrideWarning(t *testing.T) {
	spec := &parser.Spec{
		Servers: []parser.Server{{URL: "https://api.example.com"}},
		Paths: map[string]*parser.PathItem{
			"/things": {
				Get: &parser.Operation{
					OperationID: "listThings",
					Servers:     []parser.Server{{URL: "https://staging.example.com"}},
				},
			},
		},
	}
	_, diags := OperationsFromSpecWithDiagnostics(spec)
	if len(diags) != 1 {
		t.Fatalf("OperationsFromSpecWithDiagnostics diags = %d, want 1: %#v", len(diags), diags)
	}
	if diags[0].Severity != diagnostics.Warning {
		t.Errorf("severity = %v, want Warning", diags[0].Severity)
	}
}

func TestOperationsFromSpecWithDiagnostics_SortedPathOrder(t *testing.T) {
	// Diagnostics must be appended in sorted path order, not map-iteration
	// order, so CLI/dry-run diagnostic output is deterministic.
	spec := &parser.Spec{
		Servers: []parser.Server{{URL: "https://api.example.com"}},
		Paths: map[string]*parser.PathItem{
			"/zebra": {
				Get: &parser.Operation{
					OperationID: "getZebra",
					Servers:     []parser.Server{{URL: "https://staging.example.com"}},
				},
			},
			"/alpha": {
				Get: &parser.Operation{
					OperationID: "getAlpha",
					Servers:     []parser.Server{{URL: "https://staging.example.com"}},
				},
			},
			"/mango": {
				Get: &parser.Operation{
					OperationID: "getMango",
					Servers:     []parser.Server{{URL: "https://staging.example.com"}},
				},
			},
		},
	}
	_, diags := OperationsFromSpecWithDiagnostics(spec)
	if len(diags) != 3 {
		t.Fatalf("diags = %d, want 3: %#v", len(diags), diags)
	}
	// Each warning names its operation; the operation IDs must appear in the
	// order the sorted paths (/alpha, /mango, /zebra) were processed.
	var got []string
	for _, d := range diags {
		for _, opID := range []string{"getAlpha", "getMango", "getZebra"} {
			if strings.Contains(d.Detail, opID) {
				got = append(got, opID)
				break
			}
		}
	}
	want := []string{"getAlpha", "getMango", "getZebra"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("diagnostic order = %v, want %v", got, want)
	}
}

func TestWarnUnmappedCallbacks(t *testing.T) {
	var diags diagnostics.Diagnostics
	op := &parser.Operation{
		OperationID: "subscribeToStream",
		Callbacks: map[string]parser.Callback{
			"onData":  {},
			"onError": {},
		},
	}
	warnUnmappedCallbacks(&diags, op)
	if len(diags) != 1 {
		t.Fatalf("diags = %d, want 1: %#v", len(diags), diags)
	}
	if diags[0].Severity != diagnostics.Warning {
		t.Errorf("severity = %v, want Warning", diags[0].Severity)
	}
	if !strings.Contains(diags[0].Summary, "callbacks are not mapped") {
		t.Errorf("summary = %q, want callbacks-not-mapped", diags[0].Summary)
	}
	if !strings.Contains(diags[0].Detail, "subscribeToStream") {
		t.Errorf("detail should name the operation: %q", diags[0].Detail)
	}
	// Callback names must be listed deterministically (sorted).
	if !strings.Contains(diags[0].Detail, "onData, onError") {
		t.Errorf("detail should list sorted callback names: %q", diags[0].Detail)
	}
}

func TestWarnUnmappedCallbacks_NoCallbacks(t *testing.T) {
	var diags diagnostics.Diagnostics
	warnUnmappedCallbacks(&diags, &parser.Operation{OperationID: "getThing"})
	if len(diags) != 0 {
		t.Fatalf("diags = %d, want 0: %#v", len(diags), diags)
	}
}

func TestWarnUnmappedLinks(t *testing.T) {
	var diags diagnostics.Diagnostics
	op := &parser.Operation{
		OperationID: "listUsers",
		Responses: map[string]*parser.Response{
			"200": {
				Links: map[string]*parser.Link{
					"userDetails": {},
				},
			},
		},
	}
	warnUnmappedLinks(&diags, &parser.Spec{}, op)
	if len(diags) != 1 {
		t.Fatalf("diags = %d, want 1: %#v", len(diags), diags)
	}
	if diags[0].Severity != diagnostics.Warning {
		t.Errorf("severity = %v, want Warning", diags[0].Severity)
	}
	if !strings.Contains(diags[0].Summary, "response links are not mapped") {
		t.Errorf("summary = %q, want links-not-mapped", diags[0].Summary)
	}
	if !strings.Contains(diags[0].Detail, "listUsers") {
		t.Errorf("detail should name the operation: %q", diags[0].Detail)
	}
	if !strings.Contains(diags[0].Detail, "200/userDetails") {
		t.Errorf("detail should name the response code and link: %q", diags[0].Detail)
	}
}

func TestWarnUnmappedLinks_NoLinks(t *testing.T) {
	var diags diagnostics.Diagnostics
	op := &parser.Operation{
		OperationID: "getThing",
		Responses: map[string]*parser.Response{
			"200": {Description: "ok"},
		},
	}
	warnUnmappedLinks(&diags, &parser.Spec{}, op)
	if len(diags) != 0 {
		t.Fatalf("diags = %d, want 0: %#v", len(diags), diags)
	}
}

func TestWarnUnmappedLinks_RefResponse(t *testing.T) {
	// Links on a $ref-referenced response must still be detected.
	var diags diagnostics.Diagnostics
	spec := &parser.Spec{
		Components: &parser.Components{
			Responses: map[string]*parser.Response{
				"UserList": {
					Links: map[string]*parser.Link{"userDetails": {}},
				},
			},
		},
	}
	op := &parser.Operation{
		OperationID: "listUsers",
		Responses: map[string]*parser.Response{
			"200": {Ref: "#/components/responses/UserList"},
		},
	}
	warnUnmappedLinks(&diags, spec, op)
	if len(diags) != 1 {
		t.Fatalf("diags = %d, want 1: %#v", len(diags), diags)
	}
	if !strings.Contains(diags[0].Detail, "200/userDetails") {
		t.Errorf("detail should name the resolved link: %q", diags[0].Detail)
	}
}

func TestOperationsFromSpecWithDiagnostics_CallbackAndLinkWarnings(t *testing.T) {
	// End-to-end: a spec whose operations declare callbacks and links must
	// surface both fail-loud warnings through the pipeline.
	spec := &parser.Spec{
		Paths: map[string]*parser.PathItem{
			"/streams": {
				Post: &parser.Operation{
					OperationID: "subscribeToStream",
					Callbacks:   map[string]parser.Callback{"onData": {}},
				},
			},
			"/users": {
				Get: &parser.Operation{
					OperationID: "listUsers",
					Responses: map[string]*parser.Response{
						"200": {Links: map[string]*parser.Link{"userDetails": {}}},
					},
				},
			},
		},
	}
	_, diags := OperationsFromSpecWithDiagnostics(spec)
	if len(diags) != 2 {
		t.Fatalf("diags = %d, want 2: %#v", len(diags), diags)
	}
	// Sorted path order: /streams (callback) before /users (link).
	if !strings.Contains(diags[0].Summary, "callbacks are not mapped") {
		t.Errorf("diags[0] = %q, want callback warning", diags[0].Summary)
	}
	if !strings.Contains(diags[1].Summary, "response links are not mapped") {
		t.Errorf("diags[1] = %q, want link warning", diags[1].Summary)
	}
}

// TestSchemaSpecFromParserMergesSiblingDescription checks that a
// description written next to a $ref (the "sibling description" idiom —
// common in Swagger 2.0 and hand-maintained specs even though OpenAPI 3.x
// formally ignores $ref siblings) must survive ref resolution instead of
// being dropped silently. The target schema's own description wins; the
// sibling only fills an empty one.
func TestSchemaSpecFromParserMergesSiblingDescription(t *testing.T) {
	component := &parser.Schema{
		Type: "object",
		Properties: map[string]*parser.Schema{
			"name": {Type: "string"},
		},
	}
	spec := &parser.Spec{
		Components: &parser.Components{
			Schemas: map[string]*parser.Schema{
				// The target has no description of its own: the sibling fills it.
				"Bare": component,
				// The target carries its own description: it must win.
				"Described": {Type: "object", Description: "from the component", Properties: map[string]*parser.Schema{}},
			},
		},
	}

	got := schemaSpecFromParser(spec, &parser.Schema{
		Ref:         "#/components/schemas/Bare",
		Description: "sibling description of the ref",
	}, nil)
	if got == nil {
		t.Fatal("expected non-nil SchemaSpec")
	}
	if got.Description != "sibling description of the ref" {
		t.Errorf("empty target description must be filled by the $ref sibling, got %q", got.Description)
	}

	got = schemaSpecFromParser(spec, &parser.Schema{
		Ref:         "#/components/schemas/Described",
		Description: "sibling description of the ref",
	}, nil)
	if got.Description != "from the component" {
		t.Errorf("component description must win over the $ref sibling, got %q", got.Description)
	}

	// A chained ref (ref → ref → schema) must still merge the outer sibling.
	spec.Components.Schemas["Chained"] = &parser.Schema{Ref: "#/components/schemas/Bare"}
	got = schemaSpecFromParser(spec, &parser.Schema{
		Ref:         "#/components/schemas/Chained",
		Description: "outer sibling",
	}, nil)
	if got.Description != "outer sibling" {
		t.Errorf("chained ref must merge the outer sibling description, got %q", got.Description)
	}
}
