package transformer

import (
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/ir"
)

func TestSameShape(t *testing.T) {
	schemaType := func(t ir.PrimitiveType) ir.SchemaIR { return ir.SchemaIR{Type: t} }
	obj := func(names ...string) ir.SchemaIR {
		attrs := make([]ir.AttributeIR, 0, len(names))
		for _, n := range names {
			attrs = append(attrs, ir.AttributeIR{Name: n, Schema: schemaType(ir.TypeString)})
		}
		return ir.SchemaIR{Attributes: attrs}
	}

	cases := []struct {
		name string
		a, b ir.SchemaIR
		want bool
	}{
		{"equal primitives", schemaType(ir.TypeString), schemaType(ir.TypeString), true},
		{"different primitives", schemaType(ir.TypeString), schemaType(ir.TypeInt), false},
		{"collection presence mismatch", ir.SchemaIR{Collection: &ir.CollectionType{Kind: ir.List}}, schemaType(ir.TypeString), false},
		{"collection kind mismatch",
			ir.SchemaIR{Collection: &ir.CollectionType{Kind: ir.List}},
			ir.SchemaIR{Collection: &ir.CollectionType{Kind: ir.Set}},
			false},
		{"collection element mismatch",
			ir.SchemaIR{Collection: &ir.CollectionType{Kind: ir.List, ElementType: schemaType(ir.TypeString)}},
			ir.SchemaIR{Collection: &ir.CollectionType{Kind: ir.List, ElementType: schemaType(ir.TypeInt)}},
			false},
		{"equal collections",
			ir.SchemaIR{Collection: &ir.CollectionType{Kind: ir.List, ElementType: schemaType(ir.TypeString)}},
			ir.SchemaIR{Collection: &ir.CollectionType{Kind: ir.List, ElementType: schemaType(ir.TypeString)}},
			true},
		{"union presence mismatch", ir.SchemaIR{Union: &ir.UnionType{}}, schemaType(ir.TypeString), false},
		{"different unions", ir.SchemaIR{Union: &ir.UnionType{Kind: ir.OneOf}}, ir.SchemaIR{Union: &ir.UnionType{Kind: ir.AnyOf}}, false},
		{"equal unions", ir.SchemaIR{Union: &ir.UnionType{Kind: ir.OneOf}}, ir.SchemaIR{Union: &ir.UnionType{Kind: ir.OneOf}}, true},
		{"object presence mismatch", obj("a"), schemaType(ir.TypeString), false},
		{"object arity mismatch", obj("a"), obj("a", "b"), false},
		{"object attribute name mismatch", obj("a"), obj("b"), false},
		{"object attribute type mismatch", obj("a"),
			ir.SchemaIR{Attributes: []ir.AttributeIR{{Name: "a", Schema: schemaType(ir.TypeInt)}}},
			false},
		{"equal objects", obj("a", "b"), obj("b", "a"), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := sameShape(tc.a, tc.b); got != tc.want {
				t.Errorf("sameShape() = %v, want %v", got, tc.want)
			}
		})
	}
}
