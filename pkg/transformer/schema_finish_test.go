package transformer

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/parser"
)

// convertProperties converts an object with the given properties, in YAML flow
// style, as the request and the response of an operation.
func convertProperties(t *testing.T, properties, schemas string) (*SchemaSpec, diagnostics.Diagnostics) {
	t.Helper()
	root, err := parser.LoadFile("spec.yaml", []byte(`
openapi: 3.1.0
info: {title: t, version: "1"}
paths:
  /things:
    post:
      operationId: createThing
      requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/Thing'}}}}
      responses: {"201": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Thing'}}}}}
components:
  schemas:
    Thing: {type: object, properties: {`+properties+`}}
`+schemas))
	if err != nil {
		t.Fatal(err)
	}
	spec, diags, err := parser.ConvertV31(root)
	if err != nil || len(diags) > 0 {
		t.Fatalf("ConvertV31() = %v, %v", diags, err)
	}
	ops, reported := OperationsFromSpecWithDiagnostics(spec)
	return ops["/things"][MethodPost].RequestSchema, reported
}

// TestUnenforceableConstraintsAreReported checks that a constraint that no
// validator can check is left out with exactly one diagnostic, which names its
// place, and that those beside it stay.
func TestUnenforceableConstraintsAreReported(t *testing.T) {
	for _, tt := range []struct {
		name, schema string
		summary      string // the only diagnostic, or "" for none
		detail       string
		check        func(SchemaSpec) bool
	}{
		{"lookahead", `{type: string, pattern: '^(?!a)b$', maxLength: 5}`, "Pattern is not enforced", "invalid or unsupported Perl syntax",
			func(s SchemaSpec) bool { return s.Pattern == "" && *s.MaxLength == 5 }},
		{"surrogate", `{type: string, pattern: '\ud83d\ude00'}`, "Pattern is not enforced", "surrogate", func(s SchemaSpec) bool { return s.Pattern == "" }},
		{"unicode escapes", `{type: string, pattern: '^[\u00e9\\u0041]\u{1F600}$'}`, "", "",
			func(s SchemaSpec) bool { return s.Pattern == `^[\x{00e9}\\u0041]\x{1F600}$` }},
		{"lengths", `{type: string, minLength: 10, maxLength: 3, pattern: a}`, "Contradictory size limits", "minLength 10",
			func(s SchemaSpec) bool { return s.MinLength == nil && s.MaxLength == nil && s.Pattern == "a" }},
		{"items", `{type: array, items: {type: string}, minItems: 5, maxItems: 2}`, "Contradictory size limits", "minItems 5",
			func(s SchemaSpec) bool { return s.MinItems == nil && s.MaxItems == nil }},
		{"integer bounds", `{type: integer, minimum: 10, maximum: 3}`, "Contradictory bounds", "minimum 10 and maximum 3",
			func(s SchemaSpec) bool { return s.Minimum == nil && s.Maximum == nil }},
		{"no integer between", `{type: integer, exclusiveMinimum: 1, exclusiveMaximum: 2}`, "Contradictory bounds", "exclusiveMinimum 1 and exclusiveMaximum 2",
			func(s SchemaSpec) bool { return s.ExclusiveMinimum == nil }},
		{"number bounds", `{type: number, minimum: 1, exclusiveMaximum: 1}`, "Contradictory bounds", "exclusiveMaximum 1",
			func(s SchemaSpec) bool { return s.Minimum == nil }},
		{"one number", `{type: number, minimum: 1, maximum: 1, exclusiveMinimum: 0}`, "", "", func(s SchemaSpec) bool { return *s.Minimum == "1" }},
		{"no float64", `{type: number, minimum: 1e400}`, "Contradictory bounds", "minimum 1e400", func(s SchemaSpec) bool { return s.Minimum == nil }},
		{"uint64", `{type: integer, maximum: 18446744073709551615}`, "Integer bound exceeds 64 bits", "", func(SchemaSpec) bool { return true }},
		{"int64", `{type: integer, minimum: -9223372036854775808, maximum: 9223372036854775807}`, "", "",
			func(s SchemaSpec) bool { return *s.Maximum == "9223372036854775807" }},
		{"multipleOf", `{type: number, multipleOf: 0}`, "Invalid multipleOf", "multipleOf 0", func(s SchemaSpec) bool { return s.MultipleOf == nil }},
		{"fractional multipleOf", `{type: integer, multipleOf: 0.5}`, "", "", func(s SchemaSpec) bool { return *s.MultipleOf == "0.5" }},
		{"integer enum", `{type: integer, enum: [1, 2.5, 18446744073709551615]}`, "Invalid enum members", "2.5, 18446744073709551615",
			func(s SchemaSpec) bool { return slices.Equal(s.Enum, []any{int64(1)}) }},
		{"boolean enum", `{type: [boolean, 'null'], enum: [true, null]}`, "", "", func(s SchemaSpec) bool { return slices.Equal(s.Enum, []any{true}) }},
		{"string enum", `{allOf: [{enum: [auto, 1, 2]}], type: string}`, "Enum is not enforced", "1, 2", func(s SchemaSpec) bool { return len(s.Enum) == 0 }},
		{"const", `{type: integer, const: 1.5}`, "Invalid const", "1.5", func(s SchemaSpec) bool { return s.Const == nil }},
		{"not", `{type: string, enum: [a, b], not: {enum: [b, c]}}`, "", "", func(s SchemaSpec) bool { return slices.Equal(s.Enum, []any{"a"}) }},
		{"not null", `{type: string, not: {type: 'null'}}`, "", "", func(s SchemaSpec) bool { return len(s.Not) == 0 }},
		{"not with a pattern", `{type: string, not: {pattern: a}}`, "Schema keyword is not enforced", "not (other than", func(s SchemaSpec) bool { return s.Pattern == "" }},
		{"if", `{type: object, properties: {a: {type: string}}, if: {required: [a]}, then: {maxProperties: 1}}`,
			"Schema keyword is not enforced", "if/then/else in one place", func(SchemaSpec) bool { return true }},
		{"dependentSchemas", `{type: object, properties: {a: {type: string}}, dependentSchemas: {a: {required: [b]}}}`,
			"Schema keyword is not enforced", "dependentSchemas", func(SchemaSpec) bool { return true }},
		{"dependentRequired", `{type: object, properties: {a: {type: string}, b: {type: string}}, dependentRequired: {a: [b, c]}}`,
			"Schema keyword is not enforced", "dependentRequired with a property that is not declared",
			func(s SchemaSpec) bool {
				return reflect.DeepEqual(s.DependentRequired, map[string][]string{"a": {"b"}})
			}},
		{"open patternProperties", `{type: object, patternProperties: {'^x': {type: string}}}`,
			"Schema keyword is not enforced", "patternProperties", func(s SchemaSpec) bool { return s.AdditionalProperties == nil }},
		{"closed patternProperties", `{type: object, additionalProperties: false, patternProperties: {'^x': {type: string}, '^y': {type: string}}}`, "", "",
			func(s SchemaSpec) bool {
				return s.AdditionalProperties.Type == "string" && s.PropertyNames.Pattern == "(?:^x)|(?:^y)"
			}},
		{"different patternProperties", `{type: object, additionalProperties: false, patternProperties: {'^x': {type: string}, '^y': {type: integer}}}`,
			"Schema keyword is not enforced", "patternProperties", func(s SchemaSpec) bool { return s.AdditionalProperties == nil }},
		{"object size", `{type: object, minProperties: 1, maxProperties: 1, required: [a], properties: {a: {type: string}}}`, "", "",
			func(s SchemaSpec) bool { return s.MinProperties == nil }},
		{"small object", `{type: object, minProperties: 1, properties: {a: {type: string}}}`,
			"Schema keyword is not enforced", "minProperties of an object", func(s SchemaSpec) bool { return s.MinProperties == nil }},
		{"object enum", `{type: object, enum: [{a: 1}], properties: {a: {type: integer}}}`,
			"Schema keyword is not enforced", "enum of a schema that is not", func(s SchemaSpec) bool { return len(s.Enum) == 0 }},
		{"properties and more", `{type: object, properties: {a: {type: string}}, additionalProperties: {type: integer}}`,
			"Additional properties are not managed", "", func(SchemaSpec) bool { return true }},
		{"several types", `{type: [string, integer]}`, "Schema allows several types", "string, integer", func(s SchemaSpec) bool { return s.Type == "" }},
		{"integer or number", `{type: [integer, number]}`, "", "", func(s SchemaSpec) bool { return s.Type == "number" }},
		{"no items", `{type: array}`, "Array without items", "", func(SchemaSpec) bool { return true }},
		{"dynamic elements", `{type: array, items: {type: object, properties: {a: {}}}}`, "Collection becomes a dynamic attribute", "",
			func(SchemaSpec) bool { return true }},
		{"nested names", `{type: object, properties: {fooBar: {type: string}, foo_bar: {type: string}}}`, "Attribute names collide",
			`"fooBar" becomes "foo_bar_2"`, func(SchemaSpec) bool { return true }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			spec, diags := convertProperties(t, "value: "+tt.schema, "")
			if !tt.check(spec.Properties["value"]) {
				t.Errorf("converted to %+v", spec.Properties["value"])
			}
			if tt.summary == "" {
				if len(diags) > 0 {
					t.Errorf("unexpected diagnostics: %v", diags)
				}
				return
			}
			if len(diags) != 1 || diags[0].Summary != tt.summary || !strings.Contains(diags[0].Detail, tt.detail) ||
				!strings.Contains(diags[0].Detail, "(at #/components/schemas/Thing/properties/value") {
				t.Errorf("diagnostics = %v, want one %q with %q", diags, tt.summary, tt.detail)
			}
		})
	}
}

func TestAllOfKeepsEverything(t *testing.T) {
	spec, diags := convertProperties(t, `
      status: {allOf: [{$ref: '#/components/schemas/Status'}]},
      stamp: {allOf: [{$ref: '#/components/schemas/Stamp'}], description: own},
      limit: {allOf: [{$ref: '#/components/schemas/Limit'}, {maximum: 5, description: inline}]},
      tags: {allOf: [{$ref: '#/components/schemas/Tags'}]},
      both: {allOf: [{$ref: '#/components/schemas/Base'}, {oneOf: [{$ref: '#/components/schemas/Cat'}, {$ref: '#/components/schemas/Dog'}]}]}
`, `
    Status: {type: string, enum: [available, sold], description: Lifecycle, deprecated: true}
    Stamp: {type: string, format: date-time, readOnly: true, writeOnly: false, x-terraform-force-new: true, description: target}
    Limit: {type: integer, minimum: 1, maximum: 10, description: target}
    Tags: {type: array, uniqueItems: true, maxItems: 3, items: {type: string}}
    Base: {type: object, required: [id], description: base, properties: {id: {type: string}, kind: {type: string}}}
    Cat: {type: object, required: [kind, lives], properties: {kind: {const: cat}, lives: {type: integer}, size: {type: integer}, odd: {type: string}}}
    Dog: {type: object, required: [kind], properties: {kind: {const: dog}, bark: {type: string}, size: {type: number, minimum: 1}, odd: {type: boolean}}}
`)
	p := spec.Properties
	if s := p["status"]; s.Type != "string" || len(s.Enum) != 2 || s.Description != "Lifecycle" || !s.Deprecated {
		t.Errorf("status = %+v", s)
	}
	if s := p["stamp"]; !s.ReadOnly || !s.ForceNew || s.Format != "date-time" || s.Description != "own" {
		t.Errorf("stamp = %+v", s)
	}
	if s := p["limit"]; *s.Minimum != "1" || *s.Maximum != "5" || s.Description != "inline" {
		t.Errorf("limit = %+v", s)
	}
	if s := p["tags"]; !s.UniqueItems || *s.MaxItems != 3 {
		t.Errorf("tags = %+v", s)
	}
	both := p["both"]
	if len(both.OneOf) != 0 || !slices.Equal(sortedKeys(both.Properties), []string{"bark", "id", "kind", "lives", "odd", "size"}) ||
		!slices.Equal(both.Required, []string{"id", "kind"}) {
		t.Errorf("both = %+v", both)
	}
	if kind := both.Properties["kind"]; kind.Type != "string" || !slices.Equal(kind.Enum, []any{"cat", "dog"}) {
		t.Errorf("kind = %+v", kind)
	}
	if size, odd := both.Properties["size"], both.Properties["odd"]; size.Type != "number" || size.Minimum != nil || odd.Type != "" {
		t.Errorf("size = %+v, odd = %+v", size, odd)
	}
	summaries := make([]string, 0, len(diags))
	for _, d := range diags {
		summaries = append(summaries, d.Summary)
	}
	if want := []string{"Alternatives declare different types for a property", "Schema keyword is not enforced"}; !slices.Equal(summaries, want) {
		t.Errorf("diagnostics = %v", diags)
	}
}

func TestUnionsAreResolved(t *testing.T) {
	spec, _ := convertProperties(t, `
      contact: {type: object, properties: {email: {type: string}, phone: {type: string}}, oneOf: [{required: [email]}, {required: [phone]}]},
      contacts: {type: array, items: {type: object, properties: {email: {type: string}}, anyOf: [{required: [email]}, {}]}},
      note: {anyOf: [{type: string}, {type: 'null'}], description: text},
      meta: {oneOf: [{$ref: '#/components/schemas/Cat'}, {type: ['null']}, {enum: [null]}]},
      date: {type: string, anyOf: [{format: date}, {format: date-time}]},
      pet: {type: object, properties: {name: {type: string}}, discriminator: {propertyName: kind, mapping: {dog: Dog}},
        oneOf: [{$ref: '#/components/schemas/Cat'}, {$ref: '#/components/schemas/Dog'}, {type: object, properties: {kind: {const: fish}}}]},
      loose: {properties: {x: {type: string}}, oneOf: [{$ref: '#/components/schemas/Cat'}, {type: string}]}
`, `
    Cat: {type: object, properties: {kind: {type: string}, lives: {type: integer}}}
    Dog: {type: object, properties: {kind: {type: string}, bark: {type: string}}}
`)
	p := spec.Properties
	if s := p["contact"]; len(s.unionMembers()) != 0 || len(s.Properties) != 2 || len(s.Required) != 0 {
		t.Errorf("contact = %+v", s)
	}
	if s := p["contacts"].Items; len(s.unionMembers()) != 0 || len(s.Properties) != 1 {
		t.Errorf("contacts = %+v", s)
	}
	if s := p["note"]; s.Type != "string" || !s.Nullable || s.Description != "text" || len(s.unionMembers()) != 0 {
		t.Errorf("note = %+v", s)
	}
	if s := p["meta"]; s.Type != "object" || !s.Nullable || len(s.Properties) != 2 || len(s.unionMembers()) != 0 {
		t.Errorf("meta = %+v", s)
	}
	if s := p["date"]; s.Type != "string" || len(s.unionMembers()) != 0 {
		t.Errorf("date = %+v", s)
	}
	pet := p["pet"]
	if len(pet.OneOf) != 3 || len(pet.Properties) != 0 || pet.OneOf[0].Properties["name"].Type != "string" ||
		!reflect.DeepEqual(pet.Discriminator.Mapping, map[string]string{"dog": "Dog", "Cat": "Cat", "fish": ""}) {
		t.Errorf("pet = %+v, discriminator = %+v", pet, pet.Discriminator)
	}
	loose := p["loose"]
	if len(loose.OneOf) != 2 || loose.OneOf[0].Properties["x"].Type != "string" || loose.OneOf[1].Type != "string" || len(loose.OneOf[1].Properties) != 0 {
		t.Errorf("loose = %+v", loose)
	}
}

func TestUnmergeableDiscriminatedUnionIsReported(t *testing.T) {
	_, diags := convertProperties(t, `
      pet: {oneOf: [{$ref: '#/components/schemas/Cat'}, {$ref: '#/components/schemas/Dog'}], discriminator: {propertyName: kind}}
`, `
    Cat: {type: object, properties: {meows: {type: boolean}}}
    Dog: {type: object, properties: {meows: {type: integer}}}
`)
	if len(diags) != 1 || diags[0].Summary != "Discriminated union cannot be one object" || !strings.Contains(diags[0].Detail, `"meows"`) {
		t.Errorf("diagnostics = %v", diags)
	}
}

func TestNestedReadOnlyPropertiesAreComputed(t *testing.T) {
	stamp := SchemaSpec{Type: "string", ReadOnly: true}
	thing := &SchemaSpec{Type: "object", Required: []string{"owner"}, Properties: map[string]SchemaSpec{
		"owner": {
			Type: "object", Required: []string{"id", "name"},
			Properties: map[string]SchemaSpec{"id": stamp, "name": {Type: "string"}},
		},
		"toys": {Type: "array", Items: &SchemaSpec{
			Type: "object", Required: []string{"id"},
			Properties: map[string]SchemaSpec{"id": stamp, "label": {Type: "string"}},
		}},
	}}
	create := &Operation{Method: MethodPost, Path: "/things", RequestSchema: thing, ResponseSchema: thing}
	schema, _ := ManagedResourceSchema(ResourceCRUD{Create: create, Read: &Operation{Method: MethodGet, Path: "/things/{id}", ResponseSchema: thing}})
	owner, _ := findAttr(schema.Attributes, "owner")
	toys, _ := findAttr(schema.Attributes, "toys")
	for _, attrs := range [][]ir.AttributeIR{owner.Schema.Attributes, toys.Schema.Collection.ElementType.Attributes} {
		if id, ok := findAttr(attrs, "id"); !ok || !id.ComputedOnly() {
			t.Errorf("id = %+v", id)
		}
	}
	if name, _ := findAttr(owner.Schema.Attributes, "name"); !name.Required {
		t.Errorf("name = %+v", name)
	}

	// Without a response, nobody would ever know the value.
	schema, _ = ManagedResourceSchema(ResourceCRUD{Create: create, Read: &Operation{
		Method: MethodGet, Path: "/things/{id}",
		ResponseSchema: &SchemaSpec{Type: "object", Properties: map[string]SchemaSpec{"state": {Type: "string"}}},
	}})
	owner, _ = findAttr(schema.Attributes, "owner")
	if len(owner.Schema.Attributes) != 1 || owner.Schema.Attributes[0].Name != "name" {
		t.Errorf("owner = %+v", owner.Schema.Attributes)
	}
}

func TestRequestAndResponseShapes(t *testing.T) {
	text, integer := SchemaSpec{Type: "string"}, SchemaSpec{Type: "integer"}
	object := func(property SchemaSpec) SchemaSpec {
		return SchemaSpec{Type: "object", Properties: map[string]SchemaSpec{"a": property}}
	}
	list := func(items SchemaSpec) SchemaSpec { return SchemaSpec{Type: "array", Items: &items} }
	for _, tt := range []struct {
		name              string
		response, request SchemaSpec
		conflict          bool
	}{
		{"equal", text, text, false},
		{"numbers", integer, SchemaSpec{Type: "number"}, false},
		{"types", integer, text, true},
		{"object for a string", object(text), text, true},
		{"items", list(integer), list(text), true},
		{"nested", object(integer), object(text), true},
		{"nested readOnly", object(integer), object(SchemaSpec{Type: "string", ReadOnly: true}), false},
		{"map for an object", SchemaSpec{Type: "object", AdditionalProperties: &text}, object(text), true},
		{"untyped", SchemaSpec{}, text, false},
		{"free-form object", SchemaSpec{Type: "object"}, object(text), false},
		{"union for a string", SchemaSpec{OneOf: []SchemaSpec{text, integer}}, text, true},
		{"equal unions", SchemaSpec{OneOf: []SchemaSpec{text, integer}}, SchemaSpec{AnyOf: []SchemaSpec{text, integer}}, false},
	} {
		if got := conflictingShapes(tt.response, tt.request); got != tt.conflict {
			t.Errorf("%s: conflict = %t", tt.name, got)
		}
	}

	// The configuration sets the value of the request, so its constraints count.
	schema := ir.SchemaIR{Type: ir.TypeString, EnumValues: []any{"a"}}
	useRequestConstraints(&schema, SchemaSpec{Type: "string", Enum: []any{"b"}})
	useRequestConstraints(&schema, text)
	useRequestConstraints(&schema, SchemaSpec{Type: "integer", Enum: []any{int64(1)}})
	if !slices.Equal(schema.EnumValues, []any{"b"}) {
		t.Errorf("enum = %v", schema.EnumValues)
	}
}
