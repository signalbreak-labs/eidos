package transformer

import (
	"fmt"
	"reflect"
	"slices"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/parser"
)

// conflictingShapes reports whether no attribute type can hold both the value
// that a request sends and the one that a response returns, such as the ID of
// another object and that object itself. Schemas without a type do not
// conflict with anything.
func conflictingShapes(response, request SchemaSpec) bool {
	responseUnion, requestUnion := response.unionMembers(), request.unionMembers()
	if len(responseUnion) > 0 || len(requestUnion) > 0 {
		return len(responseUnion) != len(requestUnion) ||
			slices.ContainsFunc(sortedIndexes(responseUnion), func(i int) bool { return conflictingShapes(responseUnion[i], requestUnion[i]) })
	}
	if kindOf(response) == "" || kindOf(request) == "" || bothNumbers(response.Type, request.Type) {
		return false
	}
	if kindOf(response) != kindOf(request) {
		return true
	}
	if response.Items != nil && request.Items != nil {
		return conflictingShapes(*response.Items, *request.Items)
	}
	if response.AdditionalProperties != nil && request.AdditionalProperties != nil {
		return conflictingShapes(*response.AdditionalProperties, *request.AdditionalProperties)
	}
	for name, property := range response.Properties {
		if sent, ok := request.Properties[name]; ok && !sent.ReadOnly && conflictingShapes(property, sent) {
			return true
		}
	}
	return false
}

func sortedIndexes[T any](s []T) []int {
	indexes := make([]int, len(s))
	for i := range s {
		indexes[i] = i
	}
	return indexes
}

// kindOf returns the type of s, where objects with fixed properties and maps
// are different types, or "" if s accepts values of several types.
func kindOf(s SchemaSpec) string {
	switch {
	case len(s.Properties) > 0:
		return "object"
	case s.AdditionalProperties != nil:
		return "map"
	case s.Type == "object":
		return ""
	case s.Type == "array" && s.Items == nil:
		return ""
	}
	return s.Type
}

func warnConflictingShapes(diags *diagnostics.Diagnostics, property, attribute string, identifies bool) {
	resolution := fmt.Sprintf("The attribute %q is for the request, and the computed attribute %q has the value of the response.",
		attribute, attribute+"_response")
	if identifies {
		resolution = "It identifies the resource, so its attribute has the type of the response."
	}
	(*schemaReport)(nil).add(diags, diagnostics.Warning, parser.SourceLocation{}, "Request and response types conflict",
		fmt.Sprintf("The property %q has different types in the request and in the response of a managed resource. %s", property, resolution))
}

// useRequestConstraints replaces the constraints of s, which describe the value
// in a response, by those of the request if it has any. They are for the value
// that the configuration sets. An attribute for both an integer and a number
// is a number.
func useRequestConstraints(s *ir.SchemaIR, request SchemaSpec) {
	if s.Type == ir.TypeInt && request.Type == "number" {
		s.Type = ir.TypeFloat
	}
	sent := schemaIRFromSpecShallow(request)
	if sent.Type != s.Type || (sent.Collection == nil) != (s.Collection == nil) {
		return
	}
	var constraints ir.SchemaIR
	applyScalarConstraints(&constraints, request)
	constraints.Example = nil // not a constraint
	if !reflect.DeepEqual(constraints, ir.SchemaIR{}) {
		example := s.Example
		applyScalarConstraints(s, request)
		if s.Example == nil {
			s.Example = example
		}
	} else if request.Example != nil {
		s.Example = request.Example
	}
}

// schemaIRFromSpecShallow converts spec without its nested schemas.
func schemaIRFromSpecShallow(spec SchemaSpec) ir.SchemaIR {
	var untyped SchemaSpec
	if spec.Items != nil {
		spec.Items = &untyped
	}
	if spec.AdditionalProperties != nil {
		spec.AdditionalProperties = &untyped
	}
	if len(spec.Properties) > 0 {
		spec.Properties = map[string]SchemaSpec{"": {}}
	}
	spec.OneOf, spec.AnyOf = nil, nil
	return schemaIRFromSpecRecursive(spec)
}
