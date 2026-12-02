package transformer

import (
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// TestObjectSchemaFromOperationArrayQueryParamWarnsNonScalar locks in the
// fail-loud half: an array query parameter with non-scalar items is
// still modeled as a List of strings, but surfaces a Warning (mirroring
// paramSchemaIR) rather than being dropped or downgraded silently.
func TestObjectSchemaFromOperationArrayQueryParamWarnsNonScalar(t *testing.T) {
	op := Operation{
		OperationID: "list-ships",
		Parameters: []Parameter{
			{Name: "filters", In: "query", Type: "array", ItemsType: "object"},
		},
	}
	var diags diagnostics.Diagnostics
	ObjectSchemaFromOperationWithDiagnostics(op, &diags)
	if !hasWarning(diags, "non-scalar items") {
		t.Errorf("expected a non-scalar-items warning, got diags=%v", diags)
	}
}

// TestActionRequestBody_UnionDegradesToDynamicBody locks in the union
// branch: a request body that declares a oneOf/anyOf union (whether or not it
// also declares type: object) yields a single Dynamic `body` attribute plus a
// fail-loud Warning, never zero body attributes.
func TestActionRequestBody_UnionDegradesToDynamicBody(t *testing.T) {
	op := Operation{
		OperationID: "create-thing",
		RequestSchema: &SchemaSpec{
			Type: "object", // union of objects declared alongside type: object
			OneOf: []SchemaSpec{
				{Type: "object", RefName: "Cat", Properties: map[string]SchemaSpec{"meow": {Type: "string"}}},
				{Type: "object", RefName: "Dog", Properties: map[string]SchemaSpec{"bark": {Type: "string"}}},
			},
		},
	}
	var diags diagnostics.Diagnostics
	schema := ObjectSchemaFromOperationWithDiagnostics(op, &diags)
	if len(schema.Attributes) != 1 || schema.Attributes[0].Name != "body" {
		t.Fatalf("expected a single body attribute, got %+v", schema.Attributes)
	}
	if got := schema.Attributes[0].Schema.Type; got != ir.TypeDynamic {
		t.Errorf("body schema type = %q, want dynamic", got)
	}
	if !hasWarning(diags, "union request body") {
		t.Errorf("expected a union-degraded warning, got diags=%v", diags)
	}
}

// TestActionRequestBody_EmptyObjectDegradesToDynamicBody locks in the
// empty-object branch: `type: object` with no declared properties yields a
// single Dynamic `body` attribute plus a fail-loud Warning instead of silently
// producing zero body attributes.
func TestActionRequestBody_EmptyObjectDegradesToDynamicBody(t *testing.T) {
	op := Operation{
		OperationID: "create-thing",
		RequestSchema: &SchemaSpec{
			Type: "object",
		},
	}
	var diags diagnostics.Diagnostics
	schema := ObjectSchemaFromOperationWithDiagnostics(op, &diags)
	if len(schema.Attributes) != 1 || schema.Attributes[0].Name != "body" {
		t.Fatalf("expected a single body attribute, got %+v", schema.Attributes)
	}
	if !hasWarning(diags, "empty object request body") {
		t.Errorf("expected an empty-object warning, got diags=%v", diags)
	}
}

// TestActionRequestBody_BodyBodyCollisionWarns locks in the collision
// branch: two request-body properties whose sanitized names collide (fooBar and
// foo_bar) keep exactly one configurable attribute but surface a Warning
// instead of being dropped silently.
func TestActionRequestBody_BodyBodyCollisionWarns(t *testing.T) {
	op := Operation{
		OperationID: "create-thing",
		RequestSchema: &SchemaSpec{
			Type:     "object",
			Required: []string{"fooBar"},
			Properties: map[string]SchemaSpec{
				"fooBar":  {Type: "string"},
				"foo_bar": {Type: "integer"},
			},
		},
	}
	var diags diagnostics.Diagnostics
	schema := ObjectSchemaFromOperationWithDiagnostics(op, &diags)
	wireNames := map[string]string{}
	for _, a := range schema.Attributes {
		wireNames[a.Name] = a.WireName
	}
	if len(schema.Attributes) != 2 || wireNames["foo_bar"] != "foo_bar" || wireNames["foo_bar_2"] != "fooBar" {
		t.Errorf("got attributes %v, want one for each property", wireNames)
	}
	if !hasWarning(diags, "Attribute names collide") {
		t.Errorf("expected a body-collision warning, got diags=%v", diags)
	}
}

// TestActionRequestBody_PathBodyCollisionDisambiguated locks in the Bug #3 fix:
// when a request-body property's sanitized name collides with a path
// parameter's sanitized name (e.g. SpaceTraders transfer-cargo: path
// shipSymbol = source, body shipSymbol = target), the body attribute is
// disambiguated with a "body_" prefix and keeps its WireName so the request
// body key is correct, instead of being silently dropped. A fail-loud Warning
// is emitted. The path parameter keeps the bare name and carries no WireName
// (it is substituted into the URL path; emitting it into the body under its
// wire name would clobber the body's same-named field).
func TestActionRequestBody_PathBodyCollisionDisambiguated(t *testing.T) {
	op := Operation{
		OperationID: "transfer-cargo",
		Parameters: []Parameter{
			{Name: "shipSymbol", In: "path", Required: true, Type: "string"},
		},
		RequestSchema: &SchemaSpec{
			Type:     "object",
			Required: []string{"tradeSymbol", "units", "shipSymbol"},
			Properties: map[string]SchemaSpec{
				"tradeSymbol": {Type: "string"},
				"units":       {Type: "integer"},
				"shipSymbol":  {Type: "string"},
			},
		},
	}
	var diags diagnostics.Diagnostics
	schema := ObjectSchemaFromOperationWithDiagnostics(op, &diags)

	find := func(name string) (ir.AttributeIR, bool) {
		for _, a := range schema.Attributes {
			if a.Name == name {
				return a, true
			}
		}
		return ir.AttributeIR{}, false
	}
	// Path parameter keeps the bare name, no WireName.
	path, ok := find("ship_symbol")
	if !ok {
		t.Fatalf("expected path-parameter attribute ship_symbol, got %+v", schema.Attributes)
	}
	if path.WireName != "" {
		t.Errorf("path parameter ship_symbol WireName = %q, want empty (must not leak into body)", path.WireName)
	}
	// Body property is disambiguated and preserves its wire name.
	body, ok := find("body_ship_symbol")
	if !ok {
		t.Fatalf("expected disambiguated body attribute body_ship_symbol, got %+v", schema.Attributes)
	}
	if body.WireName != "shipSymbol" {
		t.Errorf("body_ship_symbol WireName = %q, want \"shipSymbol\" (request body key)", body.WireName)
	}
	if _, dup := find("ship_symbol"); !dup {
		t.Errorf("path attribute must still be present under its bare name")
	}
	// Exactly one ship-symbol-flavored attribute each; no silent drop.
	shipCount := 0
	for _, a := range schema.Attributes {
		if a.Name == "ship_symbol" || a.Name == "body_ship_symbol" {
			shipCount++
		}
	}
	if shipCount != 2 {
		t.Errorf("expected 2 ship-symbol attributes (path + body), got %d: %+v", shipCount, schema.Attributes)
	}
	// Fail-loud warning is emitted.
	if !hasWarning(diags, "collides with a path parameter") {
		t.Errorf("expected a path/body collision warning, got diags=%v", diags)
	}
	if !hasWarning(diags, "body_ship_symbol") {
		t.Errorf("warning should name the disambiguated attribute body_ship_symbol, got diags=%v", diags)
	}
}

// TestActionRequestBody_NoCollisionNoWarning ensures the collision diagnostic is
// not emitted for an action whose path and body names do not collide.
func TestActionRequestBody_NoCollisionNoWarning(t *testing.T) {
	op := Operation{
		OperationID: "navigate-ship",
		Parameters: []Parameter{
			{Name: "shipSymbol", In: "path", Required: true, Type: "string"},
		},
		RequestSchema: &SchemaSpec{
			Type:     "object",
			Required: []string{"waypointSymbol"},
			Properties: map[string]SchemaSpec{
				"waypointSymbol": {Type: "string"},
			},
		},
	}
	var diags diagnostics.Diagnostics
	ObjectSchemaFromOperationWithDiagnostics(op, &diags)
	if hasWarning(diags, "collides with a path parameter") {
		t.Errorf("did not expect a collision warning for non-colliding names, got diags=%v", diags)
	}
}

// hasWarning reports whether diags contains a Warning whose String contains s.
func hasWarning(diags diagnostics.Diagnostics, s string) bool {
	for _, d := range diags {
		if d.Severity == diagnostics.Warning && strings.Contains(d.String(), s) {
			return true
		}
	}
	return false
}

// hasInfoText reports whether diags contains an Info whose String contains s.
func hasInfoText(diags diagnostics.Diagnostics, s string) bool {
	for _, d := range diags {
		if d.Severity == diagnostics.Info && strings.Contains(d.String(), s) {
			return true
		}
	}
	return false
}

// TestRequestBodyAttributes_BodyFallbackDescription covers the scalar request
// body path, where the whole body collapses to a single `body` attribute and
// the schema's own description is the only prose available to document it.
func TestRequestBodyAttributes_BodyFallbackDescription(t *testing.T) {
	attrs := requestBodyAttributes(SchemaSpec{
		Type:        "string",
		Description: "Raw payload posted to the endpoint.",
	}, nil)
	if len(attrs) != 1 || attrs[0].Name != "body" {
		t.Fatalf("attrs = %+v, want a single \"body\" attribute", attrs)
	}
	if attrs[0].Description != "Raw payload posted to the endpoint." {
		t.Errorf("description = %q, want the schema's own text", attrs[0].Description)
	}
	if !attrs[0].Required {
		t.Error("a declared request body should be Required")
	}
}
