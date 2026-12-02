package schema

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/generator/astgen"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// renderValidators returns the generated validators.go with collapsed
// whitespace, or "" when no validators are needed.
func renderValidators(t *testing.T, pir ir.ProviderIR) string {
	t.Helper()
	f := GenerateValidatorsFile(pir)
	if f == nil {
		return ""
	}
	source, err := astgen.FormatGoFile(f)
	if err != nil {
		t.Fatalf("format validators AST: %v", err)
	}
	return strings.Join(strings.Fields(string(source)), " ")
}

func num(text string) *json.Number {
	n := json.Number(text)
	return &n
}

// TestGenerateValidatorsFile checks that the file has exactly the validators
// that the rendered schemas use, wherever these are.
func TestGenerateValidatorsFile(t *testing.T) {
	optional := func(s ir.SchemaIR) ir.AttributeIR { return ir.AttributeIR{Name: "a", Optional: true, Schema: s} }
	object := func(attrs ...ir.AttributeIR) ir.ObjectSchemaIR { return ir.ObjectSchemaIR{Attributes: attrs} }
	resource := func(attrs ...ir.AttributeIR) ir.ProviderIR {
		return ir.ProviderIR{Resources: []ir.ResourceIR{{Name: "pet", Schema: object(attrs...)}}}
	}
	list := func(element ir.SchemaIR) ir.SchemaIR {
		return ir.SchemaIR{Collection: &ir.CollectionType{Kind: ir.List, ElementType: element}}
	}
	multiple := ir.SchemaIR{Type: ir.TypeInt, MultipleOf: num("5")}
	union := ir.SchemaIR{VariantUnion: true, Attributes: []ir.AttributeIR{optional(ir.SchemaIR{Type: ir.TypeString})}}
	discriminated := ir.SchemaIR{Union: &ir.UnionType{
		Variants:      []ir.SchemaIR{{Attributes: []ir.AttributeIR{{Name: "b", Schema: multiple}}}},
		Discriminator: &ir.DiscriminatorIR{PropertyName: "kind"},
	}}
	for name, tt := range map[string]struct {
		pir  ir.ProviderIR
		want string
	}{
		"nothing":               {resource(optional(ir.SchemaIR{Type: ir.TypeString})), ""},
		"integer bounds":        {resource(optional(ir.SchemaIR{Type: ir.TypeInt, ExclusiveMinimum: num("1")})), ""},
		"integer multipleOf 1":  {resource(optional(ir.SchemaIR{Type: ir.TypeInt, MultipleOf: num("0.5")})), ""},
		"integer multipleOf":    {resource(optional(multiple)), "Int64MultipleOfValidator"},
		"exclusive minimum":     {resource(optional(ir.SchemaIR{Type: ir.TypeFloat, ExclusiveMinimum: num("1")})), "Float64ExclusiveMinimumValidator"},
		"exclusive maximum":     {resource(optional(ir.SchemaIR{Type: ir.TypeFloat, ExclusiveMaximum: num("1")})), "Float64ExclusiveMaximumValidator"},
		"number multipleOf":     {resource(optional(ir.SchemaIR{Type: ir.TypeFloat, MultipleOf: num("1")})), "Float64MultipleOfValidator"},
		"number enum":           {resource(optional(ir.SchemaIR{Type: ir.TypeFloat, EnumValues: []any{0.1}})), "Float64OneOfValidator"},
		"number not":            {resource(optional(ir.SchemaIR{Type: ir.TypeFloat, Not: &ir.SchemaIR{EnumValues: []any{0.1}}})), "Float64NoneOfValidator"},
		"computed":              {resource(ir.AttributeIR{Name: "a", Computed: true, Schema: multiple}), ""},
		"provider config":       {ir.ProviderIR{ConfigSchema: object(optional(multiple))}, "Int64MultipleOfValidator"},
		"data source":           {ir.ProviderIR{DataSources: []ir.DataSourceIR{{Schema: object(optional(multiple))}}}, ""},
		"list element":          {resource(optional(list(multiple))), "Int64MultipleOfValidator"},
		"nested list element":   {resource(optional(list(list(multiple)))), "Int64MultipleOfValidator"},
		"nested attribute":      {resource(optional(ir.SchemaIR{Attributes: []ir.AttributeIR{optional(multiple)}})), "Int64MultipleOfValidator"},
		"union":                 {resource(optional(union)), "UnionVariantValidator"},
		"union in a list":       {resource(optional(list(union))), "UnionVariantValidator"},
		"discriminated union":   {resource(optional(discriminated)), "DiscriminatorValidator Int64MultipleOfValidator"},
		"discriminator, action": {ir.ProviderIR{Actions: []ir.ActionIR{{ConfigSchema: object(optional(discriminated))}}}, "DiscriminatorValidator"},
		"block": {ir.ProviderIR{Resources: []ir.ResourceIR{{Schema: ir.ObjectSchemaIR{Blocks: []ir.BlockIR{{
			Name: "outer", Schema: ir.ObjectSchemaIR{Blocks: []ir.BlockIR{{Name: "inner", Schema: object(optional(multiple))}}},
		}}}}}}, "Int64MultipleOfValidator"},
	} {
		t.Run(name, func(t *testing.T) {
			source := renderValidators(t, tt.pir)
			var got []string
			for _, function := range []string{
				"DiscriminatorValidator", "Float64ExclusiveMaximumValidator", "Float64ExclusiveMinimumValidator", "Float64MultipleOfValidator",
				"Float64NoneOfValidator", "Float64OneOfValidator", "Int64MultipleOfValidator", "UnionVariantValidator",
			} {
				if strings.Contains(source, "func "+function+"(") {
					got = append(got, function)
				}
			}
			if strings.Join(got, " ") != tt.want || (tt.want == "") != (source == "") {
				t.Errorf("got validators %v, want %s:\n%s", got, tt.want, source)
			}
			if strings.Contains(source, "func isMultipleOf(") != strings.Contains(tt.want, "Float64MultipleOf") {
				t.Errorf("unexpected helper functions:\n%s", source)
			}
		})
	}
}

func TestUsedSchemaImports(t *testing.T) {
	attr := ir.AttributeIR{
		Name: "a", Optional: true, AlsoRequires: []string{"b"},
		Schema: ir.SchemaIR{Type: ir.TypeString, Pattern: "^a"},
	}
	got := UsedSchemaImports(AddValidators(nil, attr, "String"))
	want := [][2]string{
		{"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator", "stringvalidator"},
		{"github.com/hashicorp/terraform-plugin-framework/path", "path"},
		{"github.com/hashicorp/terraform-plugin-framework/schema/validator", "validator"},
		{"regexp", "regexp"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("got %v, want %v", got[i], want[i])
		}
	}
	if got := UsedSchemaImports(AddValidators(nil, ir.AttributeIR{Computed: true, Schema: attr.Schema}, "String")); len(got) != 0 {
		t.Errorf("a computed attribute needs %v", got)
	}
}

func TestWithSettableRequirements(t *testing.T) {
	attrs := []ir.AttributeIR{
		{Name: "a", Optional: true, AlsoRequires: []string{"b", "c", "missing"}},
		{Name: "b", Required: true},
		{Name: "c", Computed: true, AlsoRequires: []string{"c"}},
	}
	got := WithSettableRequirements(attrs)
	if len(got[0].AlsoRequires) != 1 || got[0].AlsoRequires[0] != "b" || len(got[2].AlsoRequires) != 0 || len(attrs[0].AlsoRequires) != 3 {
		t.Errorf("got %+v from %+v", got, attrs)
	}
}
