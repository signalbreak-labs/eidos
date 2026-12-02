package generator

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// TestSchemaExampleLiteral_Constraints covers schemaExampleLiteral across the
// constraint shapes the standard validator emitters derive from a schema. The
// placeholder and the validator are generated from the same SchemaIR, so the
// placeholder must always satisfy the validator: an enum placeholder is a
// listed member, a const placeholder is the const, a bounded placeholder is
// within the bounds, a length-constrained placeholder fits the window, and a
// pattern placeholder matches when the deterministic candidate list allows.
// This is the regression test for the generated spacetraders provider, whose
// acceptance test failed at plan time with `ship_type = "example"` against the
// generated stringvalidator.OneOf(["SHIP_PROBE", …]).
func TestSchemaExampleLiteral_Constraints(t *testing.T) {
	strPtr := func(v string) *any {
		x := any(v)
		return &x
	}
	boolPtr := func(v bool) *any {
		x := any(v)
		return &x
	}
	intPtr := func(v int) *int {
		return &v
	}
	floatPtr := func(v float64) *json.Number {
		n := json.Number(strconv.FormatFloat(v, 'f', -1, 64))
		return &n
	}
	cases := []struct {
		name   string
		schema ir.SchemaIR
		want   string
	}{
		{
			name:   "string enum picks the first member",
			schema: ir.SchemaIR{Type: ir.TypeString, EnumValues: []any{"SHIP_PROBE", "SHIP_MINING_DRONE"}},
			want:   `"SHIP_PROBE"`,
		},
		{
			name:   "string const",
			schema: ir.SchemaIR{Type: ir.TypeString, Const: strPtr("standard")},
			want:   `"standard"`,
		},
		{
			name:   "string enum skipping non-string members",
			schema: ir.SchemaIR{Type: ir.TypeString, EnumValues: []any{float64(1), "alpha"}},
			want:   `"alpha"`,
		},
		{
			name:   "string minLength picks the shortest dictionary entry in the window",
			schema: ir.SchemaIR{Type: ir.TypeString, MinLength: intPtr(12)},
			want:   `"example-value"`,
		},
		{
			name:   "string maxLength truncates the placeholder",
			schema: ir.SchemaIR{Type: ir.TypeString, MaxLength: intPtr(3)},
			want:   `"exa"`,
		},
		{
			name:   "string pattern picks a matching candidate",
			schema: ir.SchemaIR{Type: ir.TypeString, Pattern: `^[A-Z]{3}-[0-9]+$`},
			want:   `"ABC-1"`,
		},
		{
			name:   "string pattern with no listed candidate",
			schema: ir.SchemaIR{Type: ir.TypeString, Pattern: `^[0-9a-f]{8}-[0-9a-f]{4}$`},
			want:   `"aaaaaaaa-aaaa"`,
		},
		{
			name:   "string pattern that nothing matches keeps the default",
			schema: ir.SchemaIR{Type: ir.TypeString, Pattern: `^a\bb$`},
			want:   `"example"`,
		},
		{
			name:   "int enum picks the first integral member",
			schema: ir.SchemaIR{Type: ir.TypeInt, EnumValues: []any{float64(3), float64(7)}},
			want:   `3`,
		},
		{
			name:   "int minimum clamps the default up",
			schema: ir.SchemaIR{Type: ir.TypeInt, Minimum: floatPtr(1)},
			want:   `1`,
		},
		{
			name:   "int maximum clamps the default down",
			schema: ir.SchemaIR{Type: ir.TypeInt, Maximum: floatPtr(-1)},
			want:   `-1`,
		},
		{
			name:   "int exclusive minimum excludes the endpoint",
			schema: ir.SchemaIR{Type: ir.TypeInt, ExclusiveMinimum: floatPtr(1)},
			want:   `2`,
		},
		{
			name:   "int multipleOf snaps up to a multiple",
			schema: ir.SchemaIR{Type: ir.TypeInt, Minimum: floatPtr(4), MultipleOf: floatPtr(3)},
			want:   `6`,
		},
		{
			name:   "float enum picks the first member",
			schema: ir.SchemaIR{Type: ir.TypeFloat, EnumValues: []any{float64(0.5), float64(2.5)}},
			want:   `0.5`,
		},
		{
			name:   "float maximum clamps the default",
			schema: ir.SchemaIR{Type: ir.TypeFloat, Maximum: floatPtr(0.25)},
			want:   `0.25`,
		},
		{
			name:   "bool enum picks the member",
			schema: ir.SchemaIR{Type: ir.TypeBool, EnumValues: []any{false}},
			want:   `false`,
		},
		{
			name:   "bool const",
			schema: ir.SchemaIR{Type: ir.TypeBool, Const: boolPtr(false)},
			want:   `false`,
		},
		{
			name:   "collection element enum is honored",
			schema: ir.SchemaIR{Type: ir.TypeString, EnumValues: []any{"info", "warn"}},
			want:   `"info"`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := schemaExampleLiteral(tc.schema); got != tc.want {
				t.Errorf("schemaExampleLiteral() = %s, want %s", got, tc.want)
			}
		})
	}
}

// TestSchemaExampleLiteral_CollectionElementEnum exercises the call sites that
// render collection literals: an enum-constrained element must use a listed
// member so the generated ValueStringsAre(stringvalidator.OneOf(…)) validator
// accepts the config (the constraint-validators reference spec's severity
// attribute).
func TestSchemaExampleLiteral_CollectionElementEnum(t *testing.T) {
	elem := ir.SchemaIR{Type: ir.TypeString, EnumValues: []any{"info", "warn", "critical"}}
	attr := ir.AttributeIR{
		Name:     "severity",
		Required: true,
		Schema: ir.SchemaIR{
			Collection: &ir.CollectionType{Kind: ir.List, ElementType: elem},
		},
	}

	value, single := writeHCLAttributeValue(attr)
	if !single {
		t.Fatalf("writeHCLAttributeValue() single = false, want true for a primitive list")
	}
	if want := `["info"]`; value != want {
		t.Errorf("writeHCLAttributeValue() = %s, want %s", value, want)
	}
}

// TestSnapUpToMultiple covers the rounding direction for negative dividends,
// where Go's truncated integer division already rounds toward the next
// multiple up.
func TestSnapUpToMultiple(t *testing.T) {
	cases := []struct {
		v, m int64
		want int64
	}{
		{7, 5, 10},
		{10, 5, 10},
		{-6, 5, -5},
		{-1, 5, 0},
		{-14, 5, -10},
		{4, 0, 4},
	}
	for _, tc := range cases {
		if got := snapUpToMultiple(tc.v, tc.m); got != tc.want {
			t.Errorf("snapUpToMultiple(%d, %d) = %d, want %d", tc.v, tc.m, got, tc.want)
		}
	}
}

// TestExampleValues_FromSpecification checks that examples of the specification
// are used if the validators accept them.
func TestExampleValues_FromSpecification(t *testing.T) {
	number := func(s string) *json.Number { n := json.Number(s); return &n }
	long := strings.Repeat("x", maxExampleLength+1)
	for _, tc := range []struct {
		schema ir.SchemaIR
		want   string
	}{
		{ir.SchemaIR{Type: ir.TypeString, Example: "blue"}, `"blue"`},
		{ir.SchemaIR{Type: ir.TypeString, Example: int64(3)}, `"example"`},
		{ir.SchemaIR{Type: ir.TypeString, Example: ""}, `"example"`},
		{ir.SchemaIR{Type: ir.TypeString, Example: long}, `"example"`},
		{ir.SchemaIR{Type: ir.TypeString, Example: "blue", Pattern: "^[a-c]+$"}, `"abc"`},
		{ir.SchemaIR{Type: ir.TypeString, Example: "b", EnumValues: []any{"a", "b"}}, `"b"`},
		{ir.SchemaIR{Type: ir.TypeString, Example: "c", EnumValues: []any{"a", "b"}}, `"a"`},
		{ir.SchemaIR{Type: ir.TypeInt, Example: int64(7)}, "7"},
		{ir.SchemaIR{Type: ir.TypeInt, Example: int64(7), Maximum: number("5")}, "0"},
		{ir.SchemaIR{Type: ir.TypeInt, Example: int64(2), EnumValues: []any{int64(1), int64(2)}}, "2"},
		{ir.SchemaIR{Type: ir.TypeFloat, Example: 2.5}, "2.5"},
		{ir.SchemaIR{Type: ir.TypeFloat, Example: "2.5"}, "1.0"},
		{ir.SchemaIR{Type: ir.TypeFloat, Example: 2.5, Minimum: number("3")}, "3.0"},
		{ir.SchemaIR{Type: ir.TypeBool, Example: false}, "false"},
		{ir.SchemaIR{Type: ir.TypeBool, Example: false, EnumValues: []any{true}}, "true"},
	} {
		if got := schemaExampleLiteral(tc.schema); got != tc.want {
			t.Errorf("schemaExampleLiteral(%+v) = %s, want %s", tc.schema, got, tc.want)
		}
	}
}

// TestExampleValues_SatisfyConstraints checks that values are found, and
// different ones, where only few are allowed.
func TestExampleValues_SatisfyConstraints(t *testing.T) {
	number := func(s string) *json.Number { n := json.Number(s); return &n }
	size := func(n int) *int { return &n }
	for _, tc := range []struct {
		schema ir.SchemaIR
		n      int
		want   string
	}{
		{ir.SchemaIR{Type: ir.TypeString}, 3, `"example" "example-2" "example-3"`},
		{ir.SchemaIR{Type: ir.TypeString, MaxLength: size(1)}, 3, `"e" "2" "3"`},
		{ir.SchemaIR{Type: ir.TypeString, MaxLength: size(0)}, 2, `""`},
		{ir.SchemaIR{Type: ir.TypeString, Pattern: "^(red|green)$"}, 3, `"red" "green"`},
		{ir.SchemaIR{Type: ir.TypeString, Pattern: `^[0-9a-f]{8}(-[0-9a-f]{4}){3}$`}, 2, `"aaaaaaaa-aaaa-aaaa-aaaa" "baaaaaaa-aaaa-aaaa-aaaa"`},
		{ir.SchemaIR{Type: ir.TypeString, Pattern: `^\d+$`, MinLength: size(20)}, 1, `"00000000000000000000"`},
		{ir.SchemaIR{Type: ir.TypeString, Pattern: "q", MaxLength: size(1)}, 1, `"q"`},
		{ir.SchemaIR{Type: ir.TypeString, Not: &ir.SchemaIR{EnumValues: []any{"example"}}}, 1, `"example-2"`},
		{ir.SchemaIR{Type: ir.TypeInt, Minimum: number("-3"), ExclusiveMaximum: number("0"), MultipleOf: number("2")}, 2, "-2"},
		{ir.SchemaIR{Type: ir.TypeInt, Minimum: number("4"), Maximum: number("6")}, 5, "4 5 6"},
		{ir.SchemaIR{Type: ir.TypeInt, Maximum: number("-9223372036854775807"), Not: &ir.SchemaIR{EnumValues: []any{int64(-9223372036854775807)}}}, 2, "-9223372036854775808"},
		{ir.SchemaIR{Type: ir.TypeFloat, ExclusiveMinimum: number("0"), ExclusiveMaximum: number("1")}, 2, "0.5 0.3333333333333333"},
		{ir.SchemaIR{Type: ir.TypeFloat, MultipleOf: number("0.1"), Minimum: number("0.25"), Maximum: number("0.35")}, 2, "0.3"},
		{ir.SchemaIR{Type: ir.TypeFloat, MultipleOf: number("5")}, 2, "5.0 0.0"},
		{ir.SchemaIR{Type: ir.TypeFloat, Maximum: number("-1e300")}, 1, "-1" + strings.Repeat("0", 300)},
		{ir.SchemaIR{Type: ir.TypeBool, Not: &ir.SchemaIR{EnumValues: []any{true}}}, 2, "false"},
		{ir.SchemaIR{Type: ir.TypeBool}, 3, "true false"},
	} {
		var got []string
		for _, v := range exampleValues(tc.schema, tc.n) {
			got = append(got, exampleLiteral(v))
		}
		if strings.Join(got, " ") != tc.want {
			t.Errorf("exampleValues(%+v, %d) = %s, want %s", tc.schema, tc.n, strings.Join(got, " "), tc.want)
		}
	}
}
