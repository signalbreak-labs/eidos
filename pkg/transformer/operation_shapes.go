package transformer

import (
	"fmt"
	"slices"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// ApplyOperationShapes compares the schema of a managed resource with the
// request and response schemas of its operations. The resource has one schema
// for all of them, so this records where an operation differs from it: which
// properties its request body does not accept (OperationMappingIR.BodyOmit),
// which properties the read response has (AttributeIR.ReadPresence), and which
// ones only requests have (AttributeIR.WriteOnly, see
// ApplyWriteOnlyAttributes). diags can be nil.
func ApplyOperationShapes(r *ir.ResourceIR, c ResourceCRUD, diags *diagnostics.Diagnostics) {
	markWriteOnly(r, c, diags)
	if c.Delete != nil && r.CRUDMapping.Delete.BodySchema != nil && (c.Delete.RequestSchema == nil || len(c.Delete.RequestSchema.Properties) == 0) {
		// Nothing says which values belong into it.
		r.CRUDMapping.Delete.BodySchema = nil
		warn(diags, "Request body of a delete is not sent", fmt.Sprintf(
			"The delete operation of resource %q (DELETE %s) has a request body without properties, so there is nothing to fill it from.", r.Name, c.Delete.Path))
	}
	r.CRUDMapping.Create.BodyOmit = bodyOmissions(r.Schema.Attributes, c.Create)
	r.CRUDMapping.Delete.BodyOmit = bodyOmissions(r.Schema.Attributes, c.Delete)
	if r.CRUDMapping.Update != nil {
		r.CRUDMapping.Update.BodyOmit = bodyOmissions(r.Schema.Attributes, c.Update)
	}
	// The read of a child resource returns its parent, which says nothing
	// about the child's own properties.
	if c.Read != nil && r.CRUDMapping.Read.NestedCollectionPath == "" {
		markReadPresence(r.Schema.Attributes, objectOf(c.Read.ResponseSchema))
	}
}

// objectOf returns the schema of the one object that a response with the given
// schema is about: an array that wraps it, or lists all objects, has it as its
// elements.
func objectOf(spec *SchemaSpec) *SchemaSpec {
	if spec != nil && strings.EqualFold(spec.Type, "array") {
		return spec.Items
	}
	return spec
}

func wireName(a ir.AttributeIR) string {
	if a.WireName != "" {
		return a.WireName
	}
	return a.Name
}

// bodyOmissions returns the paths of the attributes that op's request body
// does not accept. A body without declared properties accepts all of them.
func bodyOmissions(attrs []ir.AttributeIR, op *Operation) [][]string {
	if op == nil || op.RequestSchema == nil {
		return nil
	}
	var omit [][]string
	for _, a := range attrs {
		if a.WireDirection == ir.WireResponse {
			// It is never sent, and the property of its name that is sent
			// belongs to another attribute.
			continue
		}
		if a.WirePath == "" {
			omit = append(omit, attributeOmissions(a, op.RequestSchema, nil)...)
			continue
		}
		// The attribute is sent as a property of the object at WirePath.
		parent, ok := op.RequestSchema.Properties[a.WirePath]
		switch {
		case ok && !parent.ReadOnly:
			omit = append(omit, attributeOmissions(a, &parent, []string{a.WirePath})...)
		case len(op.RequestSchema.Properties) > 0:
			omit = append(omit, []string{a.WirePath, wireName(a)})
		}
	}
	slices.SortFunc(omit, slices.Compare)
	return slices.CompactFunc(omit, slices.Equal)
}

func attributeOmissions(a ir.AttributeIR, object *SchemaSpec, parent []string) [][]string {
	if len(object.Properties) == 0 {
		return nil
	}
	path := append(slices.Clip(parent), wireName(a))
	prop, ok := object.Properties[wireName(a)]
	if !ok || prop.ReadOnly {
		return [][]string{path}
	}
	return valueOmissions(a.Schema, &prop, path)
}

func valueOmissions(s ir.SchemaIR, spec *SchemaSpec, path []string) [][]string {
	var omit [][]string
	switch {
	case spec == nil:
	case s.VariantUnion:
		// A oneOf/anyOf value is sent as the one alternative that is set, at
		// the same path. A property can only be left out when no alternative
		// accepts it.
		members := spec.OneOf
		if len(members) == 0 {
			members = spec.AnyOf
		}
		for i, variant := range s.Attributes {
			if i >= len(members) {
				break
			}
			for _, p := range valueOmissions(variant.Schema, &members[i], path) {
				if !slices.ContainsFunc(members, func(m SchemaSpec) bool { return bodyAccepts(m, p[len(path)]) }) {
					omit = append(omit, p)
				}
			}
		}
	case s.Collection != nil:
		elem := spec.Items
		if s.Collection.Kind == ir.Map {
			elem = spec.AdditionalProperties
		}
		omit = valueOmissions(s.Collection.ElementType, elem, append(slices.Clip(path), "*"))
	default:
		for _, a := range s.Attributes {
			omit = append(omit, attributeOmissions(a, spec, path)...)
		}
	}
	return omit
}

func bodyAccepts(spec SchemaSpec, name string) bool {
	prop, ok := spec.Properties[name]
	return ok && !prop.ReadOnly
}

// markReadPresence sets ReadPresence on the attributes whose properties spec
// declares, at any depth.
func markReadPresence(attrs []ir.AttributeIR, spec *SchemaSpec) {
	if spec == nil {
		return
	}
	for i := range attrs {
		a := &attrs[i]
		if a.WireDirection == ir.WireRequest {
			continue // a response property of its name belongs to another attribute
		}
		object, required := spec, true
		if a.WirePath != "" {
			parent, ok := spec.Properties[a.WirePath]
			if !ok {
				continue
			}
			object, required = &parent, slices.Contains(spec.Required, a.WirePath)
		}
		name := wireName(*a)
		prop, ok := object.Properties[name]
		// An attribute added for a parent's path parameter has no property:
		// one of its name in the response is something else.
		if !ok || prop.WriteOnly || a.PathPlaceholder != "" && a.WireName == "" {
			continue
		}
		a.ReadPresence = ir.ReadOptional
		if required && slices.Contains(object.Required, name) {
			a.ReadPresence = ir.ReadAlways
		}
		markValueReadPresence(&a.Schema, &prop)
	}
}

func markValueReadPresence(s *ir.SchemaIR, spec *SchemaSpec) {
	switch {
	case spec == nil || s.VariantUnion:
	case s.Collection == nil:
		markReadPresence(s.Attributes, spec)
	case s.Collection.Kind == ir.Map:
		markValueReadPresence(&s.Collection.ElementType, spec.AdditionalProperties)
	default:
		markValueReadPresence(&s.Collection.ElementType, spec.Items)
	}
}

// markWriteOnly sets WriteOnly on the attributes whose properties a request
// accepts and the spec declares as writeOnly. Reads and deletes do not have
// write-only values, so an attribute that identifies the object or supplies a
// parameter cannot be one.
func markWriteOnly(r *ir.ResourceIR, c ResourceCRUD, diags *diagnostics.Diagnostics) {
	stored := map[string]bool{"id": true, r.IDAttribute: true}
	for _, op := range []*Operation{c.Create, c.Read, c.Update, c.Delete} {
		if op == nil {
			continue
		}
		for _, p := range op.Parameters {
			stored[SanitizeAttributeName(p.Name)] = true
		}
	}
	if c.Delete != nil && c.Delete.RequestSchema != nil {
		for name := range c.Delete.RequestSchema.Properties {
			stored[SanitizeAttributeName(name)] = true
		}
	}
	var requests []*SchemaSpec
	for _, op := range []*Operation{c.Create, c.Update} {
		if op != nil && op.RequestSchema != nil {
			requests = append(requests, op.RequestSchema)
		}
	}
	var response *SchemaSpec
	if c.Read != nil {
		response = objectOf(c.Read.ResponseSchema)
	}
	markWriteOnlyAttributes(r.Schema.Attributes, requests, response)
	for i := range r.Schema.Attributes {
		attr := &r.Schema.Attributes[i]
		if attr.WriteOnly && (stored[attr.Name] || attr.Parameter != "" || attr.PathParam) {
			attr.WriteOnly = false
			attr.Sensitive = true
			warn(diags, "Write-only property is stored in the state", fmt.Sprintf(
				"The write-only property %q of resource %q also identifies the object, or supplies a parameter or the body of its delete, "+
					"and reads and deletes need that value. It is generated as a sensitive argument: Terraform hides its value, but stores it in the plan and the state.",
				wireName(*attr), r.Name))
		}
	}
}

func markWriteOnlyAttributes(attrs []ir.AttributeIR, requests []*SchemaSpec, response *SchemaSpec) {
	for i := range attrs {
		attr := &attrs[i]
		if attr.WirePath != "" || attr.WireDirection == ir.WireResponse {
			continue // a promoted part of the object's address, or not an input
		}
		name := wireName(*attr)
		writeOnly := false
		var children []*SchemaSpec
		for _, spec := range requests {
			if prop, ok := spec.Properties[name]; ok && !prop.ReadOnly {
				writeOnly = writeOnly || prop.WriteOnly
				children = append(children, &prop)
			}
		}
		if len(children) == 0 {
			continue // not an input
		}
		var returned *SchemaSpec
		if response != nil && attr.WireDirection != ir.WireRequest {
			if prop, ok := response.Properties[name]; ok {
				writeOnly = writeOnly || prop.WriteOnly
				returned = &prop
			}
		}
		if writeOnly {
			attr.WriteOnly = true
			continue
		}
		markWriteOnlyValues(&attr.Schema, children, returned)
	}
}

func markWriteOnlyValues(s *ir.SchemaIR, requests []*SchemaSpec, response *SchemaSpec) {
	if s.VariantUnion {
		return
	}
	if s.Collection == nil {
		markWriteOnlyAttributes(s.Attributes, requests, response)
		return
	}
	element := func(spec *SchemaSpec) *SchemaSpec {
		switch {
		case spec == nil:
			return nil
		case s.Collection.Kind == ir.Map:
			return spec.AdditionalProperties
		default:
			return spec.Items
		}
	}
	var elements []*SchemaSpec
	for _, spec := range requests {
		if e := element(spec); e != nil {
			elements = append(elements, e)
		}
	}
	markWriteOnlyValues(&s.Collection.ElementType, elements, element(response))
}
