package transformer

import (
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// TestApplyOperationShapes_SplitProperty checks a property that is an object
// with different contents in requests and responses, so that it has an
// attribute for each. What only the response has must not be left out of the
// request, where another attribute has that name.
func TestApplyOperationShapes_SplitProperty(t *testing.T) {
	text := SchemaSpec{Type: "string"}
	object := func(property SchemaSpec) SchemaSpec {
		return SchemaSpec{Type: "object", Properties: map[string]SchemaSpec{"owner": property}}
	}
	request := object(SchemaSpec{Type: "object", Properties: map[string]SchemaSpec{"name": text}})
	response := object(SchemaSpec{Type: "object", Properties: map[string]SchemaSpec{"id": text}})
	attribute := func(name, direction, child string) ir.AttributeIR {
		return ir.AttributeIR{Name: name, WireName: "owner", WireDirection: direction, Schema: ir.SchemaIR{
			Attributes: []ir.AttributeIR{{Name: child, WireName: child, Schema: ir.SchemaIR{Type: ir.TypeString}}},
		}}
	}
	r := ir.ResourceIR{Name: "thing", Schema: ir.ObjectSchemaIR{Attributes: []ir.AttributeIR{
		attribute("owner", ir.WireRequest, "name"), attribute("owner_response", ir.WireResponse, "id"),
	}}}
	ApplyOperationShapes(&r, ResourceCRUD{
		Create: &Operation{Method: MethodPost, RequestSchema: &request},
		Read:   &Operation{Method: MethodGet, ResponseSchema: &response},
	}, nil)
	if omit := r.CRUDMapping.Create.BodyOmit; len(omit) != 0 {
		t.Errorf("the request leaves out %v", omit)
	}
	if owner, returned := r.Schema.Attributes[0], r.Schema.Attributes[1]; owner.ReadPresence != "" || returned.ReadPresence == "" || returned.WriteOnly {
		t.Errorf("owner = %+v, owner_response = %+v", owner, returned)
	}
}
