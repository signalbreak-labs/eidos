package transformer

import (
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// TestCreateFormDataParams covers the nil op, the direct formData parameter
// passthrough, and the form/multipart request-body decomposition fallback.
func TestCreateFormDataParams(t *testing.T) {
	if got := createFormDataParams(nil); got != nil {
		t.Errorf("nil op should return nil, got %+v", got)
	}
	direct := createFormDataParams(&Operation{Parameters: []Parameter{
		{Name: "name", In: "formData", Required: true, Type: "string"},
		{Name: "id", In: "path", Required: true, Type: "integer"},
	}})
	if len(direct) != 1 || direct[0].Name != "name" || !direct[0].Required {
		t.Errorf("direct formData params = %+v, want the single formData param", direct)
	}
	// No in:formData parameters remain, so the form-encoded request body schema
	// is decomposed back into per-field parameters.
	fallback := createFormDataParams(&Operation{
		RequestMediaType: "application/x-www-form-urlencoded",
		RequestSchema: &SchemaSpec{
			Type:     "object",
			Required: []string{"name"},
			Properties: map[string]SchemaSpec{
				"name": {Type: "string"},
			},
		},
	})
	if len(fallback) != 1 || fallback[0].In != "formData" {
		t.Errorf("form fallback = %+v, want one formData param", fallback)
	}
	// A JSON request body with no formData params yields nothing.
	if got := createFormDataParams(&Operation{RequestMediaType: "application/json"}); got != nil {
		t.Errorf("json request = %+v, want nil", got)
	}
}

// TestAppendFormDataOnlyAttributes covers the present-name skip, the required
// and optional branches, and name snake-casing.
func TestAppendFormDataOnlyAttributes(t *testing.T) {
	formData := []Parameter{
		{Name: "displayName", Required: true, Type: "string"},
		{Name: "tag", Required: false, Type: "string"},
	}
	attrs := appendFormDataOnlyAttributes(
		[]ir.AttributeIR{{Name: "display_name", Schema: ir.SchemaIR{Type: ir.TypeString}}},
		formData,
		map[string]bool{"displayName": true},
		map[string]string{"displayName": "display_name", "tag": "tag"},
	)
	if len(attrs) != 2 {
		t.Fatalf("attrs = %+v, want 2 (display_name already present)", attrs)
	}
	// display_name was already present, so it is not duplicated; tag is appended
	// as an optional write-only input.
	if attrs[0].Name != "display_name" || attrs[0].Optional || attrs[0].Required {
		t.Errorf("attrs[0] = %+v, want the pre-existing display_name untouched", attrs[0])
	}
	if attrs[1].Name != "tag" || !attrs[1].Optional {
		t.Errorf("attrs[1] = %+v, want optional tag", attrs[1])
	}
}

// TestDataSourceSchema covers input parameters (path/query/header/cookie), the
// response-property merge keeping Required inputs Required, the
// union wrapper, and the array response (List and Set).
func TestDataSourceSchema(t *testing.T) {
	op := Operation{
		Parameters: []Parameter{
			{Name: "ownerId", In: "path", Required: true, Type: "integer"},
			{Name: "limit", In: "query", Type: "integer"},
			{Name: "token", In: "header", Type: "string"},
			{Name: "session", In: "cookie", Type: "string"},
		},
		ResponseSchema: &SchemaSpec{
			Type: "object",
			Properties: map[string]SchemaSpec{
				"ownerId":   {Type: "string"}, // response type wins over the path param
				"createdAt": {Type: "string", Format: "date-time"},
			},
		},
	}
	obj := DataSourceSchema(op, nil)
	// ownerId path param merges with the response property into one attribute:
	// owner_id, limit, token, session, created_at.
	if len(obj.Attributes) != 5 {
		t.Fatalf("attributes = %+v, want 5 (ownerId merged)", obj.Attributes)
	}
	byName := map[string]ir.AttributeIR{}
	for _, a := range obj.Attributes {
		byName[a.Name] = a
	}
	// Path param merged with the response property: response type, still
	// Required (never Required+Computed), and WireName from the response.
	owner := byName["owner_id"]
	if !owner.Required || owner.Computed || owner.Schema.Type != ir.TypeString || owner.WireName != "ownerId" {
		t.Errorf("owner_id = %+v, want required string from response", owner)
	}
	limit := byName["limit"]
	if !limit.Optional || limit.Required || limit.Schema.Type != ir.TypeInt {
		t.Errorf("limit = %+v, want optional int", limit)
	}
	if !byName["token"].Optional {
		t.Errorf("token = %+v, want optional header param", byName["token"])
	}
	if !byName["created_at"].Computed {
		t.Errorf("created_at = %+v, want computed response property", byName["created_at"])
	}
}

// TestDataSourceSchemaReservedNameParam ensures a path/query/header parameter
// whose name normalizes to a reserved Terraform root attribute name (e.g.
// "provider") is suffixed with "_" via SanitizeAttributeName — not left as the
// bare reserved name, which fails provider schema validation at runtime — and
// merges with a same-named response property under the sanitized key so the
// data source has one attribute, not two.
func TestDataSourceSchemaReservedNameParam(t *testing.T) {
	op := Operation{
		Parameters: []Parameter{
			{Name: "provider", In: "query", Type: "string"},
		},
		ResponseSchema: &SchemaSpec{
			Type: "object",
			Properties: map[string]SchemaSpec{
				"provider": {Type: "string"},
			},
		},
	}
	obj := DataSourceSchema(op, nil)
	byName := map[string]ir.AttributeIR{}
	for _, a := range obj.Attributes {
		byName[a.Name] = a
	}
	if _, bad := byName["provider"]; bad {
		t.Errorf("found unsanitized reserved attribute \"provider\"; attrs=%+v", obj.Attributes)
	}
	merged, ok := byName["provider_"]
	if !ok {
		t.Fatalf("expected sanitized attribute \"provider_\"; attrs=%+v", obj.Attributes)
	}
	if merged.Schema.Type != ir.TypeString {
		t.Errorf("provider_ schema = %s, want string", merged.Schema.Type)
	}
}

// TestDataSourceSchemaParamNameCollision verifies that an optional query/header
// parameter whose name normalizes to the same attribute name as a required path
// parameter (e.g. GitLab's GET /api/v4/projects/{id}/terraform/state/{name},
// which declares a path param `id` and a query param `ID`, both → "id") does not
// produce an invalid Required+Optional attribute. The path param wins (it is the
// essential instance identifier); the colliding optional param is dropped and the
// collision is surfaced as a fail-loud warning rather than lost silently.
func TestDataSourceSchemaParamNameCollision(t *testing.T) {
	var diags diagnostics.Diagnostics
	op := Operation{
		Parameters: []Parameter{
			{Name: "id", In: "path", Required: true, Type: "integer"},
			{Name: "name", In: "path", Required: true, Type: "string"},
			{Name: "ID", In: "query", Required: false, Type: "integer"},
		},
		ResponseSchema: &SchemaSpec{
			Type:       "object",
			Properties: map[string]SchemaSpec{"content": {Type: "string"}},
		},
	}
	obj := DataSourceSchema(op, &diags)
	byName := map[string]ir.AttributeIR{}
	for _, a := range obj.Attributes {
		byName[a.Name] = a
		if a.Required && a.Optional {
			t.Errorf("attribute %q has both Required and Optional set: %+v", a.Name, a)
		}
	}
	id, ok := byName["id"]
	if !ok {
		t.Fatalf("expected merged id attribute; attrs=%+v", obj.Attributes)
	}
	if !id.Required || id.Optional {
		t.Errorf("id = %+v, want Required and not Optional (path param wins)", id)
	}
	// The optional query parameter gets an attribute of its own.
	if other := byName["id_2"]; !other.Optional || other.WireName != "ID" || other.Schema.Type != ir.TypeInt {
		t.Errorf("id_2 = %+v", other)
	}
	if !hasWarning(diags, "Attribute names collide") {
		t.Errorf("expected a collision warning; diags=%+v", diags)
	}
}

// TestDataSourceSchemaUnionResponse covers the top-level oneOf response wrapper.
func TestDataSourceSchemaUnionResponse(t *testing.T) {
	op := Operation{ResponseSchema: &SchemaSpec{
		Type:    "object",
		RefName: "Pet",
		OneOf:   []SchemaSpec{{Type: "object", RefName: "Cat"}, {Type: "object", RefName: "Dog"}},
	}}
	obj := DataSourceSchema(op, nil)
	if len(obj.Attributes) != 1 || obj.Attributes[0].Name != "pet" || !obj.Attributes[0].Computed {
		t.Errorf("union response = %+v, want computed pet wrapper", obj.Attributes)
	}
}

// TestDataSourceSchemaArrayResponse covers List and Set array responses.
func TestDataSourceSchemaArrayResponse(t *testing.T) {
	listOp := Operation{ResponseSchema: &SchemaSpec{
		Type:  "array",
		Items: &SchemaSpec{Type: "string"},
	}}
	obj := DataSourceSchema(listOp, nil)
	if len(obj.Attributes) != 1 {
		t.Fatalf("list response = %+v, want one items attribute", obj.Attributes)
	}
	items := obj.Attributes[0]
	if items.Name != "items" || !items.Computed || items.Schema.Collection == nil || items.Schema.Collection.Kind != ir.List {
		t.Errorf("list items = %+v, want computed List", items)
	}
	setOp := Operation{ResponseSchema: &SchemaSpec{
		Type:        "array",
		UniqueItems: true,
		Items:       &SchemaSpec{Type: "string"},
	}}
	set := DataSourceSchema(setOp, nil)
	if set.Attributes[0].Schema.Collection.Kind != ir.Set {
		t.Errorf("uniqueItems response = %+v, want Set", set.Attributes[0])
	}
}
