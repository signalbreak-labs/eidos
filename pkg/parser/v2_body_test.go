package parser

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func formFields(rb *RequestBody) []string {
	if rb == nil {
		return nil
	}
	for _, mt := range rb.Content {
		names := make([]string, 0, len(mt.Schema.Properties))
		for name := range mt.Schema.Properties {
			names = append(names, name)
		}
		slices.Sort(names)
		return names
	}
	return nil
}

func bodyRef(rb *RequestBody) string {
	if rb == nil || rb.Content["application/json"] == nil || rb.Content["application/json"].Schema == nil {
		return ""
	}
	return rb.Content["application/json"].Schema.Ref
}

func TestConvertV2_ReferencedBodyParameters(t *testing.T) {
	root, spec, diags := convertSource(t, `
swagger: "2.0"
info: {title: T, version: "1"}
paths:
  /pets:
    post:
      parameters:
        - {$ref: '#/parameters/Alias'}
        - {$ref: '#/parameters/Trace'}
      responses: {"201": {description: ok}}
  /upload:
    post:
      consumes: [multipart/form-data]
      parameters: [{$ref: '#/parameters/Field'}, {name: file, in: formData, type: file}]
      responses: {"201": {description: ok}}
  /shared:
    parameters: [{$ref: '#/parameters/PetBody'}, {$ref: '#/parameters/Trace'}]
    get: {responses: {"200": {description: ok}}}
    put: {responses: {"200": {description: ok}}}
    patch:
      parameters: [{name: other, in: body, schema: {$ref: '#/definitions/Other'}}]
      responses: {"200": {description: ok}}
  /form:
    parameters: [{name: a, in: formData, type: string}, {name: b, in: formData, type: integer}]
    post:
      parameters: [{name: b, in: formData, type: string}]
      responses: {"200": {description: ok}}
parameters:
  Alias: {$ref: '#/parameters/PetBody'}
  PetBody: {name: body, in: body, required: true, description: the pet, schema: {$ref: '#/definitions/Pet'}}
  Field: {name: field, in: formData, type: string}
  Trace: {name: trace, in: header, type: string}
definitions:
  Pet: {type: object}
  Other: {type: object}
`)
	requireNoErrors(t, append(diags, Validate(root, spec, Version2_0)...))

	post := spec.Paths["/pets"].Post
	if bodyRef(post.RequestBody) != "#/definitions/Pet" || !post.RequestBody.Required || post.RequestBody.Description != "the pet" {
		t.Errorf("POST /pets body = %+v", post.RequestBody)
	}
	if len(post.Parameters) != 1 || post.Parameters[0].Ref != "#/parameters/Trace" {
		t.Errorf("POST /pets parameters = %+v, want only the header reference", post.Parameters)
	}
	if got := formFields(spec.Paths["/upload"].Post.RequestBody); !slices.Equal(got, []string{"field", "file"}) {
		t.Errorf("POST /upload fields = %v", got)
	}

	shared := spec.Paths["/shared"]
	if shared.Get.RequestBody != nil || bodyRef(shared.Put.RequestBody) != "#/definitions/Pet" || bodyRef(shared.Patch.RequestBody) != "#/definitions/Other" {
		t.Errorf("/shared bodies: GET %+v, PUT %+v, PATCH %+v", shared.Get.RequestBody, shared.Put.RequestBody, shared.Patch.RequestBody)
	}
	if len(shared.Parameters) != 1 || shared.Parameters[0].Ref != "#/parameters/Trace" {
		t.Errorf("/shared parameters = %+v", shared.Parameters)
	}
	if !hasDiag(diags, SeverityInfo, "Path-level body parameters not applied to every operation", "GET") {
		t.Errorf("the GET operation without the body is not mentioned: %v", diags)
	}

	form := spec.Paths["/form"].Post.RequestBody
	if got := formFields(form); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("POST /form fields = %v", got)
	}
	for _, mt := range form.Content {
		if typ := mt.Schema.Properties["b"].Type; typ != "string" {
			t.Errorf("field b has type %v, want the operation's own definition", typ)
		}
	}
}

func TestConvertV2_BodyParametersInOtherFiles(t *testing.T) {
	dir := writeRefTree(t, map[string]string{
		"openapi.yaml": `
swagger: "2.0"
info: {title: T, version: "1"}
paths:
  /pets:
    post:
      parameters: [{$ref: 'shared.yaml#/Body'}]
      responses: {"201": {description: ok}}
  /more: {$ref: 'shared.yaml#/More', parameters: [{$ref: 'shared.yaml#/Body'}]}
`,
		"shared.yaml": `
Body: {name: body, in: body, schema: {type: object, title: shared}}
More:
  put: {responses: {"200": {description: ok}}}
`,
	})
	root, spec := parseParserRefEntryVersion(t, filepath.Join(dir, "openapi.yaml"), Version2_0)
	requireNoErrors(t, Validate(root, spec, Version2_0))
	more, diags := spec.ResolvePathItemReference(spec.Paths["/more"])
	requireNoErrors(t, diags)
	for name, op := range map[string]*Operation{"POST /pets": spec.Paths["/pets"].Post, "PUT /more": more.Put} {
		if op.RequestBody == nil || op.RequestBody.Content["application/json"].Schema.Title != "shared" || len(op.Parameters) != 0 {
			t.Errorf("%s: body = %+v, parameters = %+v", name, op.RequestBody, op.Parameters)
		}
	}
}

func TestConvertV2_InvalidBodyParameters(t *testing.T) {
	diags := validateSource(t, `
swagger: "2.0"
info: {title: T, version: "1"}
paths:
  /form:
    post:
      parameters: [{in: formData, type: string}, {name: f, in: formData, type: string}]
      responses: {"200": {description: ok}}
  /two:
    post:
      parameters: [{name: a, in: body, schema: {type: object}}, {name: b, in: body, schema: {type: object}}]
      responses: {"200": {description: ok}}
`)
	if !hasDiag(diags, SeverityError, "Missing required field", "Parameter in POST /form is missing the required 'name' field.") {
		t.Errorf("the parameter without a name is not reported: %v", diags)
	}
	if !hasDiag(diags, SeverityError, "Invalid parameter combination", `only one body parameter, but this one has 2: "a", "b"`) {
		t.Errorf("the second body parameter is not reported: %v", diags)
	}
	_, spec, _ := convertSource(t, `
swagger: "2.0"
paths:
  /form:
    post: {parameters: [{in: formData, type: string}, {name: f, in: formData, type: string}]}
`)
	if got := formFields(spec.Paths["/form"].Post.RequestBody); !slices.Equal(got, []string{"f"}) {
		t.Errorf("form fields = %q, want no unnamed field", got)
	}
}

func TestConvertV2_ParameterConstraints(t *testing.T) {
	_, spec, diags := convertSource(t, `
swagger: "2.0"
paths:
  /a:
    get:
      parameters:
        - {name: region, in: query, type: String, minLength: 2, maxLength: 8, pattern: '^[a-z]+$'}
        - {name: weight, in: query, type: integer, minimum: 0, maximum: 50, exclusiveMaximum: true, multipleOf: 5}
        - {name: tags, in: query, type: array, items: {type: string}, minItems: 1, maxItems: 3, uniqueItems: true}
      responses:
        "200": {description: ok, headers: {X-Rate: {type: integer, minimum: 1}}}
`)
	if len(diags) != 0 {
		t.Errorf("diagnostics = %v", diags)
	}
	get := spec.Paths["/a"].Get
	region, weight, tags := get.Parameters[0].Schema, get.Parameters[1].Schema, get.Parameters[2].Schema
	if region.Type != "string" || region.MinLength == nil || *region.MinLength != 2 || *region.MaxLength != 8 || region.Pattern != "^[a-z]+$" {
		t.Errorf("region = %+v", region)
	}
	if weight.Minimum == nil || *weight.Minimum != "0" || *weight.Maximum != "50" || weight.ExclusiveMaximum != true || *weight.MultipleOf != "5" {
		t.Errorf("weight = %+v", weight)
	}
	if tags.MinItems == nil || *tags.MinItems != 1 || *tags.MaxItems != 3 || !tags.UniqueItems {
		t.Errorf("tags = %+v", tags)
	}
	if header := get.Responses["200"].Headers["X-Rate"].Schema; header.Minimum == nil || *header.Minimum != "1" {
		t.Errorf("header = %+v", header)
	}
}

func TestConvertV2_WrongTypedCompositionWarns(t *testing.T) {
	_, _, diags := convertSource(t, `
swagger: "2.0"
paths: {}
definitions:
  D: {allOf: {type: object}, oneOf: x, anyOf: 1, prefixItems: true, unevaluatedProperties: 3}
`)
	for _, key := range []string{"allOf", "oneOf", "anyOf", "prefixItems", "unevaluatedProperties"} {
		if !hasDiag(diags, SeverityWarning, "Invalid schema."+key+" value", "(at #/definitions/D/"+key+")") {
			t.Errorf("%s is dropped silently: %v", key, diags)
		}
	}
}

// Documents that state the scheme on every operation, and nowhere else, are
// consistent: there is nothing to warn about. A real conflict is reported once.
func TestConvertV2_OperationSchemes(t *testing.T) {
	source := func(head, scheme string) string {
		var b strings.Builder
		fmt.Fprintf(&b, "swagger: '2.0'\n%s\npaths:\n", head)
		for i := range 20 {
			fmt.Fprintf(&b, "  /p%02d:\n    get: {schemes: [%s], responses: {'200': {description: ok}}}\n", i, scheme)
		}
		return b.String()
	}
	for _, head := range []string{"host: api.example.com", "", "schemes: [https, http]\nhost: api.example.com"} {
		if _, _, diags := convertSource(t, source(head, "https")); len(diags) != 0 {
			t.Errorf("%q: diagnostics = %v, want none", head, diags)
		}
	}
	_, _, diags := convertSource(t, source("host: api.example.com\nschemes: [https]", "http"))
	if len(diags) != 1 || !hasDiag(diags, SeverityWarning, "Operation-level schemes not honored",
		`the scheme "https", which 20 operation(s) do not support: GET /p00 [http]`) || !strings.Contains(diags[0].Detail, "and 15 more") {
		t.Errorf("diagnostics = %v, want one that covers all operations", diags)
	}
}
