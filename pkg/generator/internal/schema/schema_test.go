package schema

import (
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/ir"
)

func TestIsPrimitiveSchema(t *testing.T) {
	tests := []struct {
		name string
		s    ir.SchemaIR
		want bool
	}{
		{name: "string", s: ir.SchemaIR{Type: ir.TypeString}, want: true},
		{name: "int", s: ir.SchemaIR{Type: ir.TypeInt}, want: true},
		{name: "float", s: ir.SchemaIR{Type: ir.TypeFloat}, want: true},
		{name: "bool", s: ir.SchemaIR{Type: ir.TypeBool}, want: true},
		{name: "dynamic", s: ir.SchemaIR{Type: ir.TypeDynamic}, want: true},
		{name: "null is not primitive", s: ir.SchemaIR{Type: ir.TypeNull}, want: false},
		{name: "object is not primitive", s: ir.SchemaIR{Attributes: []ir.AttributeIR{stringAttr("x", true)}}, want: false},
		{name: "empty is not primitive", s: ir.SchemaIR{}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsPrimitiveSchema(tt.s); got != tt.want {
				t.Errorf("IsPrimitiveSchema(%+v) = %v, want %v", tt.s, got, tt.want)
			}
		})
	}
}

func TestIsObjectLike(t *testing.T) {
	if !IsObjectLike(ir.SchemaIR{Attributes: []ir.AttributeIR{stringAttr("x", true)}}) {
		t.Error("schema with attributes should be object-like")
	}
	if !IsObjectLike(ir.SchemaIR{Blocks: []ir.BlockIR{{Name: "b"}}}) {
		t.Error("schema with blocks should be object-like")
	}
	if IsObjectLike(ir.SchemaIR{}) {
		t.Error("empty schema should not be object-like")
	}
	if IsObjectLike(ir.SchemaIR{Type: ir.TypeString}) {
		t.Error("primitive schema should not be object-like")
	}
}

func TestSkipAttrForModel(t *testing.T) {
	if SkipAttrForModel(ir.AttributeIR{Name: "anything", Schema: ir.SchemaIR{Type: ir.TypeString}}) {
		t.Error("SkipAttrForModel is a no-op hook and must return false")
	}
}

// TestJSONConvertSourceHandlesTuple guards the request-body serialization path
// in the emitted json_convert.go template against regression. A Dynamic
// attribute configured with a list literal (e.g. `attr = [ null ]` or a
// heterogeneous array) is parsed by the framework as a basetypes.TupleValue,
// not a List; modelToJSONMap -> attrValueToJSON must serialize it as a JSON
// array or every Create/Update on such a resource fails with "unsupported
// attribute value type basetypes.TupleValue" (seen on GitLab protected_branch
// allowed_to_merge and Grafana alert_rule data). The template is a string
// constant, so its runtime logic is not compiled here; this asserts the case is
// present and reachable from the request path.
func TestJSONConvertSourceHandlesTuple(t *testing.T) {
	if !strings.Contains(JSONConvertSource, "case types.Tuple:") {
		t.Error("JSONConvertSource lost its case types.Tuple branch; Dynamic array literals would fail to serialize")
	}
	if !strings.Contains(JSONConvertSource, "case types.Number:") {
		t.Error("JSONConvertSource lost its case types.Number branch; numbers inside Dynamic attributes would fail to serialize")
	}
	if !strings.Contains(JSONConvertSource, "func dynamicValueFromRaw(") || !strings.Contains(JSONConvertSource, "func inferTFTypes(") {
		t.Error("JSONConvertSource lost its dynamicValueFromRaw/inferTFTypes helpers; non-null Dynamic response values (arrays/objects/scalars) could not be read into state")
	}
}
