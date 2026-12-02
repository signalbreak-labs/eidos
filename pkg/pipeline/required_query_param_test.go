package pipeline

import (
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

func attrByName(attrs []ir.AttributeIR, name string) (ir.AttributeIR, bool) {
	for _, a := range attrs {
		if a.Name == name {
			return a, true
		}
	}
	return ir.AttributeIR{}, false
}
