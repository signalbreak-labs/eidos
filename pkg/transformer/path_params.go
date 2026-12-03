package transformer

import (
	"maps"
	"slices"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// genericNames are property names that every object may have. A parent's
// parameter and a property of the child that share one of them mean different
// things: {id} in /projects/{id}/members/{userId} is not the member's id.
var genericNames = []string{"id", "uid", "uuid", "guid", "sid", "name", "key", "slug"}

// pathSlot is a place in a path that a parameter fills. Operations of one
// resource can name the parameter differently. They still mean the same one
// when the shape of their paths up to it (PathShape) is the same.
type pathSlot struct {
	shape string
	// names are the names of the parameter, in the order of the operations.
	names []string
	// literal is the last segment before the parameter that is not one.
	literal string
}

// slotsOf returns the slots of the operations' paths, and the shapes of those
// at the end of a path.
func slotsOf(ops ...*Operation) (slots []pathSlot, trailing map[string]bool) {
	trailing = make(map[string]bool)
	for _, op := range ops {
		if op == nil {
			continue
		}
		segs := parsePath(op.Path)
		literal := ""
		for i, seg := range segs {
			if !seg.IsParam {
				literal = seg.Value
				continue
			}
			shape := string(keyForSegments(segs[:i+1]))
			if i >= len(prefixSegments(segs)) {
				trailing[shape] = true
			}
			at := slices.IndexFunc(slots, func(s pathSlot) bool { return s.shape == shape })
			if at < 0 {
				slots = append(slots, pathSlot{shape: shape, literal: literal})
				at = len(slots) - 1
			}
			if !slices.Contains(slots[at].names, seg.Value) {
				slots[at].names = append(slots[at].names, seg.Value)
			}
		}
	}
	return slots, trailing
}

// resourceSlots returns the slots that identify what a resource is in (its
// parents) and those that identify the resource itself.
//
// The resource itself is identified by the parameters at the end of the paths
// that read, update and delete it. Its parents are the other parameters that
// are needed to create it: their values have to come from the configuration.
func resourceSlots(c ResourceCRUD) (parents, own []pathSlot) {
	all, _ := slotsOf(c.Read, c.Update, c.Delete, c.Create)
	_, ownShapes := slotsOf(c.Read, c.Update, c.Delete)
	create, _ := slotsOf(c.Create)
	for _, slot := range all {
		switch {
		case ownShapes[slot.shape]:
			own = append(own, slot)
		case slices.ContainsFunc(create, func(s pathSlot) bool { return s.shape == slot.shape }):
			parents = append(parents, slot)
		}
	}
	return parents, own
}

// fixedParameter reports whether the operations declare a value for one of the
// slot's parameters, such as the version in /{apiVersion}/things.
func (s pathSlot) fixedParameter(c ResourceCRUD) bool {
	for _, op := range []*Operation{c.Read, c.Update, c.Delete, c.Create} {
		if op == nil {
			continue
		}
		for _, p := range op.Parameters {
			if strings.EqualFold(p.In, "path") && p.Fixed && slices.Contains(s.names, p.Name) {
				return true
			}
		}
	}
	return false
}

// attribute returns the index of the attribute that supplies the parent's
// parameter, or -1. It is the one that addParentAttributes marked for it, or the
// one of its name.
func (s pathSlot) attribute(attrs []ir.AttributeIR) int {
	for _, name := range s.names {
		if i := slices.IndexFunc(attrs, func(a ir.AttributeIR) bool { return a.PathPlaceholder == name }); i >= 0 {
			return i
		}
	}
	for _, name := range s.names {
		if i := attributeIndex(attrs, SanitizeAttributeName(name)); i >= 0 {
			return i
		}
	}
	return -1
}

// attributeNames returns the names that the attribute for the parameter can
// have, in the order addParentAttributes tries them. A generic name belongs to
// the resource itself, so the parent's is always qualified: {id} after
// "projects" is project_id.
func (s pathSlot) attributeNames() []string {
	name := SanitizeAttributeName(s.names[0])
	qualified := qualifiedParentName(s.literal, name)
	if slices.Contains(genericNames, name) || qualified == name {
		return []string{qualified}
	}
	return []string{name, qualified}
}

func attributeIndex(attrs []ir.AttributeIR, name string) int {
	return slices.IndexFunc(attrs, func(a ir.AttributeIR) bool { return a.Name == name })
}

// qualifiedParentName returns the name of the attribute for a parent's
// parameter whose own name is taken: {id} after "projects" is project_id.
func qualifiedParentName(literal, name string) string {
	parent := SingularName(literal)
	if parent == "" || parent == name {
		return "parent_" + name
	}
	return SanitizeAttributeName(parent + "_" + name)
}

// addParentAttributes makes sure that a Required attribute supplies each
// parameter of the resource's parents. It forces replacement, because a change
// moves the resource to another parent.
//
// The attribute is the property of its name (pathSlot.attributeNames) if it has
// the parameter's type and does not identify the resource. Otherwise an
// attribute is added that only fills the URL. An attribute that is not named
// after the parameter records it in PathPlaceholder.
func addParentAttributes(attrs []ir.AttributeIR, c ResourceCRUD, requestSpec *SchemaSpec, childRead bool) []ir.AttributeIR {
	if childRead {
		return attrs // reconcileOperationParameters added them all
	}
	parents, own := resourceSlots(c)
	claimed := map[string]bool{}
	for _, slot := range parents {
		if slot.fixedParameter(c) {
			continue
		}
		param := pathParameterNamed([]*Operation{c.Read, c.Update, c.Delete, c.Create}, slot.names[0])
		param.In, param.Name = "path", slot.names[0]
		schema := parameterSchema(param, nil)
		name, i := parentAttribute(attrs, slot, own, schema.Type, claimed)
		claimed[name] = true
		if i >= 0 {
			attr := &attrs[i]
			attr.Required, attr.Optional, attr.Computed = true, false, false
			attr.RequestInput, attr.ForceNew = true, true
			attr.PathParam = attr.PathParam || !acceptsProperty(requestSpec, name)
			if name != SanitizeAttributeName(slot.names[0]) {
				attr.PathPlaceholder = slot.names[0]
			}
			if attr.Description == "" {
				attr.Description = param.Description
			}
			continue
		}
		attrs = append(attrs, ir.AttributeIR{
			Name:            name,
			Schema:          schema,
			Description:     param.Description,
			Required:        true,
			RequestInput:    true,
			PathParam:       true,
			PathPlaceholder: slot.names[0],
			ForceNew:        true,
		})
	}
	return attrs
}

// parentAttribute returns the name of the attribute that supplies the parameter
// of a parent, and its index if there is one already. It is the first of the
// slot's names that no attribute has, or whose attribute can hold the value. An
// attribute can if it has the parameter's type (typ), another parent does not
// use it, and it does not identify the resource itself.
func parentAttribute(attrs []ir.AttributeIR, slot pathSlot, own []pathSlot, typ ir.PrimitiveType, claimed map[string]bool) (string, int) {
	names := slot.attributeNames()
	for _, name := range names {
		i := attributeIndex(attrs, name)
		if i < 0 {
			return name, -1
		}
		identifies := slices.ContainsFunc(own, func(s pathSlot) bool {
			return slices.ContainsFunc(s.names, func(n string) bool { return SanitizeAttributeName(n) == name })
		})
		if !claimed[name] && !identifies && attrs[i].Schema.Type != "" && attrs[i].Schema.Type == typ {
			return name, i
		}
	}
	used := nameSet{}
	for _, a := range attrs {
		used.add(a.Name)
	}
	return used.unused(names[len(names)-1]), -1
}

// hasProperty reports whether an object has a property for this attribute.
func hasProperty(object *SchemaSpec, attribute string) bool {
	if object == nil {
		return false
	}
	for name := range object.Properties {
		if SanitizeAttributeName(name) == attribute {
			return true
		}
	}
	return false
}

// acceptsProperty reports whether a request body may have a property for this
// attribute.
func acceptsProperty(body *SchemaSpec, attribute string) bool {
	if body == nil {
		return false
	}
	for name, prop := range body.Properties {
		if SanitizeAttributeName(name) == attribute {
			return !prop.ReadOnly
		}
	}
	return false
}

// PathBindings returns the attributes that fill the parameters of a resource's
// paths, for each path. It leaves out those that the generator finds by their
// name or takes from the parameter's schema. It also leaves out the identifier
// where it is the only parameter, so that an id_attribute override decides.
func PathBindings(attrs []ir.AttributeIR, idAttribute string, c ResourceCRUD) map[string]map[string]string {
	if idAttribute == "" {
		idAttribute = "id"
	}
	bound := make(map[string]string) // the attribute's name, by the slot's shape
	parents, own := resourceSlots(c)
	for _, slot := range parents {
		if i := slot.attribute(attrs); i >= 0 && !slot.fixedParameter(c) {
			bound[slot.shape] = attrs[i].Name
		}
	}
	for _, slot := range own {
		if name := ownAttribute(attrs, slot, idAttribute, len(own) == 1); name != "" && !slot.fixedParameter(c) {
			bound[slot.shape] = name
		}
	}

	bindings := make(map[string]map[string]string)
	for _, op := range []*Operation{c.Create, c.Read, c.Update, c.Delete} {
		if op == nil {
			continue
		}
		slots, _ := slotsOf(op)
		only := len(parents) == 0 && len(PathPlaceholders(op.Path)) == 1
		for _, slot := range slots {
			name, ok := bound[slot.shape]
			if !ok || name == slot.names[0] || only && name == idAttribute {
				continue
			}
			if bindings[op.Path] == nil {
				bindings[op.Path] = make(map[string]string)
			}
			bindings[op.Path][slot.names[0]] = name
		}
	}
	return bindings
}

// SetPathBindings sets the bindings that PathBindings returned on the mappings
// of a resource. Each mapping gets its own copy, which overrides may change.
func SetPathBindings(r *ir.ResourceIR, bindings map[string]map[string]string) {
	for _, m := range crudMappings(r) {
		m.PathBindings = maps.Clone(bindings[m.PathTemplate])
	}
}

// ownAttribute returns the name of the attribute that supplies a parameter
// which identifies the resource itself: the one of its name, or else the
// identifier, if it is the only such parameter.
func ownAttribute(attrs []ir.AttributeIR, slot pathSlot, idAttribute string, only bool) string {
	for _, name := range slot.names {
		for _, a := range attrs {
			if a.PathPlaceholder == "" && (a.WireName == name || a.Name == SanitizeAttributeName(name)) && a.Schema.Type != "" {
				return a.Name
			}
		}
	}
	if !only {
		return ""
	}
	if i := attributeIndex(attrs, "uid"); i >= 0 && strings.HasSuffix(SanitizeAttributeName(slot.names[0]), "uid") {
		return "uid"
	}
	if attributeIndex(attrs, idAttribute) >= 0 {
		return idAttribute
	}
	return ""
}
