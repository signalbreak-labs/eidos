package schema

import (
	"errors"
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/generator/astgen"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

func intPtr(v int) *int { return &v }

func TestAttributeValidators(t *testing.T) {
	constant := func(v any) *any { return &v }
	collection := func(kind ir.CollectionKind, element ir.SchemaIR) ir.SchemaIR {
		return ir.SchemaIR{Collection: &ir.CollectionType{Kind: kind, ElementType: element}}
	}
	sized := collection(ir.List, ir.SchemaIR{Attributes: []ir.AttributeIR{{Name: "port"}}})
	sized.MinItems, sized.MaxItems = intPtr(1), intPtr(3)
	mapped := collection(ir.Map, ir.SchemaIR{Type: ir.TypeBool, EnumValues: []any{true}})
	mapped.MinProperties, mapped.MaxProperties = intPtr(1), intPtr(3)
	mapped.MinItems = intPtr(9)
	mapped.PropertyNames = &ir.SchemaIR{Pattern: "^a", MaxLength: intPtr(5)}

	for _, tt := range []struct {
		name, want string
		schema     ir.SchemaIR
	}{
		{"string enum", `stringvalidator.OneOf("a", "b")`, ir.SchemaIR{Type: ir.TypeString, EnumValues: []any{"a", "b", 3, nil}}},
		{"string const", `stringvalidator.OneOf("a")`, ir.SchemaIR{Type: ir.TypeString, Const: constant("a"), EnumValues: []any{"a", "b"}}},
		{"string not", `stringvalidator.NoneOf("a")`, ir.SchemaIR{Type: ir.TypeString, Not: &ir.SchemaIR{EnumValues: []any{"a"}}}},
		{"string lengths", `stringvalidator.UTF8LengthBetween(3, 64)`, ir.SchemaIR{Type: ir.TypeString, MinLength: intPtr(3), MaxLength: intPtr(64)}},
		{"string minLength", `stringvalidator.UTF8LengthAtLeast(0)`, ir.SchemaIR{Type: ir.TypeString, MinLength: intPtr(0)}},
		{"string maxLength", `stringvalidator.UTF8LengthAtMost(8)`, ir.SchemaIR{Type: ir.TypeString, MaxLength: intPtr(8)}},
		{"string pattern", `stringvalidator.RegexMatches(regexp.MustCompile("^[A-Z]+$"), "value must match pattern \"^[A-Z]+$\"")`, ir.SchemaIR{Type: ir.TypeString, Pattern: "^[A-Z]+$"}},

		{"integer bounds", `int64validator.Between(0, 3)`, ir.SchemaIR{Type: ir.TypeInt, Minimum: num("0"), Maximum: num("3")}},
		{"integer minimum", `int64validator.AtLeast(1)`, ir.SchemaIR{Type: ir.TypeInt, Minimum: num("0.5")}},
		{"integer exclusive maximum", `int64validator.AtMost(4)`, ir.SchemaIR{Type: ir.TypeInt, ExclusiveMaximum: num("5")}},
		{"integer limits", ``, ir.SchemaIR{Type: ir.TypeInt, Minimum: num("-9223372036854775808"), Maximum: num("9223372036854775807")}},
		{"large integers", `int64validator.Between(9007199254740993, 9007199254740995)`, ir.SchemaIR{Type: ir.TypeInt, Minimum: num("9007199254740993"), Maximum: num("9007199254740995")}},
		{"integer enum", `int64validator.OneOf(1, 9223372036854775807)`, ir.SchemaIR{Type: ir.TypeInt, EnumValues: []any{1.0, 2.5, "x", int64(9223372036854775807)}}},
		{"integer const", `int64validator.OneOf(5)`, ir.SchemaIR{Type: ir.TypeInt, Const: constant(int64(5))}},
		{"integer not", `int64validator.NoneOf(0)`, ir.SchemaIR{Type: ir.TypeInt, Not: &ir.SchemaIR{Const: constant(int64(0))}}},
		{"integer multipleOf", `Int64MultipleOfValidator(5)`, ir.SchemaIR{Type: ir.TypeInt, MultipleOf: num("2.5")}},

		{"number bounds", `float64validator.Between(0, 0.5)`, ir.SchemaIR{Type: ir.TypeFloat, Minimum: num("0"), Maximum: num("0.5")}},
		{"number bound beyond float64", ``, ir.SchemaIR{Type: ir.TypeFloat, Maximum: num("1e400")}},
		{"number exclusive bounds", `Float64ExclusiveMinimumValidator(1.5); Float64ExclusiveMaximumValidator(9.5)`, ir.SchemaIR{Type: ir.TypeFloat, ExclusiveMinimum: num("1.5"), ExclusiveMaximum: num("9.5")}},
		{"number multipleOf", `Float64MultipleOfValidator(0.1)`, ir.SchemaIR{Type: ir.TypeFloat, MultipleOf: num("0.1")}},
		{"number multipleOf 0", ``, ir.SchemaIR{Type: ir.TypeFloat, MultipleOf: num("0")}},
		{"number enum", `Float64OneOfValidator(0.1, 3.0)`, ir.SchemaIR{Type: ir.TypeFloat, EnumValues: []any{0.1, int64(3)}}},
		{"number const and not", `Float64OneOfValidator(0.1); Float64NoneOfValidator(2.0)`, ir.SchemaIR{Type: ir.TypeFloat, Const: constant(0.1), Not: &ir.SchemaIR{EnumValues: []any{2.0}}}},

		{"boolean enum with one value", `boolvalidator.Equals(true)`, ir.SchemaIR{Type: ir.TypeBool, EnumValues: []any{true, nil, true}}},
		{"boolean enum with both values", ``, ir.SchemaIR{Type: ir.TypeBool, EnumValues: []any{true, false}}},
		{"boolean const", `boolvalidator.Equals(false)`, ir.SchemaIR{Type: ir.TypeBool, Const: constant(false)}},
		{"boolean not", `boolvalidator.Equals(false)`, ir.SchemaIR{Type: ir.TypeBool, Not: &ir.SchemaIR{Const: constant(true)}}},

		{"list of objects", `listvalidator.SizeBetween(1, 3)`, sized},
		{"map", `mapvalidator.SizeBetween(1, 3); mapvalidator.KeysAre(stringvalidator.UTF8LengthAtMost(5), stringvalidator.RegexMatches(regexp.MustCompile("^a"), "value must match pattern \"^a\""))`, mapped},
		{"string elements", `setvalidator.ValueStringsAre(stringvalidator.OneOf("a"), stringvalidator.UTF8LengthAtMost(3))`, collection(ir.Set, ir.SchemaIR{Type: ir.TypeString, EnumValues: []any{"a"}, MaxLength: intPtr(3)})},
		{"integer elements", `listvalidator.ValueInt64sAre(int64validator.OneOf(1, 2))`, collection(ir.List, ir.SchemaIR{Type: ir.TypeInt, EnumValues: []any{1.0, 2.0}})},
		{"number elements", `mapvalidator.ValueFloat64sAre(float64validator.AtLeast(0.5))`, collection(ir.Map, ir.SchemaIR{Type: ir.TypeFloat, Minimum: num("0.5")})},
		{"nested collections", `listvalidator.ValueMapsAre(mapvalidator.ValueStringsAre(stringvalidator.UTF8LengthAtLeast(1)))`, collection(ir.List, collection(ir.Map, ir.SchemaIR{Type: ir.TypeString, MinLength: intPtr(1)}))},
		{"union", `UnionVariantValidator()`, ir.SchemaIR{VariantUnion: true, Attributes: []ir.AttributeIR{{Name: "string"}}}},
		{"dynamic", ``, ir.SchemaIR{Type: ir.TypeDynamic, EnumValues: []any{"a"}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			kind := ValidatorKind(tt.schema)
			var got []string
			for _, expr := range attributeValidatorExprs(ir.AttributeIR{Name: "x", Required: true, Schema: tt.schema}, kind) {
				source, err := astgen.RenderExpr(expr)
				if err != nil {
					t.Fatal(err)
				}
				got = append(got, string(source))
			}
			if strings.Join(got, "; ") != tt.want {
				t.Errorf("got  %s\nwant %s", strings.Join(got, "; "), tt.want)
			}
			if exprs := attributeValidatorExprs(ir.AttributeIR{Name: "x", Computed: true, Schema: tt.schema}, kind); len(exprs) != 0 {
				t.Errorf("a computed attribute has %d validators", len(exprs))
			}
		})
	}
}

func TestAlsoRequires(t *testing.T) {
	exprs := attributeValidatorExprs(ir.AttributeIR{Name: "x", Optional: true, AlsoRequires: []string{"a", "b"}, Schema: ir.SchemaIR{Type: ir.TypeDynamic}}, "Dynamic")
	if len(exprs) != 1 {
		t.Fatalf("got %d validators", len(exprs))
	}
	source, err := astgen.RenderExpr(exprs[0])
	want := `dynamicvalidator.AlsoRequires(path.MatchRelative().AtParent().AtName("a"), path.MatchRelative().AtParent().AtName("b"))`
	if err != nil || string(source) != want {
		t.Errorf("got %s, %v", source, err)
	}
}

// TestInvalidPatternPanics checks the safeguard for patterns that the
// transformer should have left out.
func TestInvalidPatternPanics(t *testing.T) {
	defer func() {
		err, ok := recover().(error)
		if !ok || !errors.Is(err, ErrInvalidValidatorConstraint) || !strings.HasPrefix(err.Error(), `invalid pattern "["`) {
			t.Errorf("recovered %v", err)
		}
	}()
	stringValidatorExprs(ir.SchemaIR{Type: ir.TypeString, Pattern: "["})
}
