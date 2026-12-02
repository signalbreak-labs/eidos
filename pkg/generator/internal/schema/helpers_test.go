package schema

import (
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// stringAttr returns a primitive string attribute. required is kept as a
// parameter so call sites read as explicit attribute construction; every test
// currently builds required attributes.
func stringAttr(name string, required bool) ir.AttributeIR {
	return ir.AttributeIR{Name: name, Required: required, Schema: ir.SchemaIR{Type: ir.TypeString}}
}
