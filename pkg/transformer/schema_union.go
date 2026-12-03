package transformer

import (
	"maps"
	"slices"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/parser"
)

// unionMembers returns the alternatives of s: those of oneOf, or else of anyOf.
func (s *SchemaSpec) unionMembers() []SchemaSpec {
	if len(s.OneOf) > 0 {
		return s.OneOf
	}
	return s.AnyOf
}

func (s *SchemaSpec) setUnionMembers(members []SchemaSpec) {
	if len(s.OneOf) > 0 {
		s.OneOf = members
	} else {
		s.AnyOf = members
	}
}

// resolveUnion combines the alternatives of s with what s declares itself, so
// that afterwards s is either a plain schema or nothing but its alternatives.
// The IR has no other form.
func (f *schemaFinisher) resolveUnion(s *SchemaSpec) {
	if len(s.OneOf) > 0 && len(s.AnyOf) > 0 {
		f.report.noteUnenforced("anyOf next to oneOf", s.Location)
		s.AnyOf = nil
	}
	members := slices.Clone(s.unionMembers())
	if len(members) == 0 {
		return
	}
	for i := range members {
		f.resolveUnion(&members[i])
	}

	base := *s
	base.OneOf, base.AnyOf, base.Discriminator = nil, nil, nil
	if base.hasShape() && !slices.ContainsFunc(members, func(m SchemaSpec) bool { return m.Type != base.Type && m.Type != "" || m.hasNestedShape() }) {
		// Typical are {required: [a]} and {required: [b]}: the alternatives
		// are rules about the values of s rather than kinds of values.
		f.report.noteUnenforced("oneOf or anyOf with alternatives that only restrict the schema around it", s.Location)
		*s = base
		return
	}

	if len(base.Properties) > 0 {
		members = slices.DeleteFunc(members, func(m SchemaSpec) bool {
			impossible := base.Type == "object" && m.Type != "" && m.Type != "object"
			if impossible {
				f.warnf(&m, "Impossible alternative", "An alternative of oneOf or anyOf has the type %s, but the schema around it only allows objects. It is left out.", m.Type)
			}
			return impossible
		})
	}
	allObjects := true
	for i := range members {
		if isObject := members[i].Type == "" || members[i].Type == "object"; !isObject {
			allObjects = false
			continue
		}
		// Object keywords say nothing about values of other types, but they
		// apply to every alternative that is an object.
		if len(base.Properties) > 0 || members[i].Type == "" {
			members[i] = f.combine(base, members[i])
			f.resolveUnion(&members[i])
			allObjects = allObjects && len(members[i].unionMembers()) == 0
		}
	}
	switch {
	case len(base.Properties) > 0 && allObjects && s.Discriminator == nil:
		*s = f.flatten(base, members)
		return
	case len(members) == 1 && s.Discriminator == nil && !s.CutAlternatives:
		member := members[0]
		*s = base
		refinement{keepText: true}.refine(s, &member, "")
		return
	}
	s.setUnionMembers(members)
	s.Properties, s.Required, s.DependentRequired = nil, nil, nil
	f.completeMapping(s)
}

// hasShape reports whether s says which kind of value it describes.
func (s *SchemaSpec) hasShape() bool {
	return s.Type != "" || s.hasNestedShape()
}

// hasNestedShape reports whether s describes nested values.
func (s *SchemaSpec) hasNestedShape() bool {
	return len(s.Properties) > 0 || s.Items != nil || s.AdditionalProperties != nil || len(s.PatternProperties) > 0 ||
		len(s.OneOf) > 0 || len(s.AnyOf) > 0
}

// combine returns the schema of the values that base and its alternative both
// accept.
func (f *schemaFinisher) combine(base, member SchemaSpec) SchemaSpec {
	combined := base
	combined.Description, combined.RefName, combined.Location = member.Description, member.RefName, member.Location
	if conflicts := (refinement{keepText: true}).refine(&combined, &member, ""); len(conflicts) > 0 {
		f.warnf(&member, "Alternative cannot be combined with the schema around it",
			"%s of this alternative of oneOf or anyOf cannot be combined with what the schema around it declares. The value of the latter is used.",
			strings.Join(conflicts, ", "))
	}
	return combined
}

// flatten returns an object with the properties of base and of all its
// alternatives, which is how the object looks in requests and responses. A
// property is required if it is in every alternative.
func (f *schemaFinisher) flatten(base SchemaSpec, alternatives []SchemaSpec) SchemaSpec {
	f.report.noteUnenforced("oneOf or anyOf next to properties (which of the optional properties belong together)", base.Location)
	out := base
	out.Properties = make(map[string]SchemaSpec, len(base.Properties))
	for i, alternative := range alternatives {
		for _, name := range sortedKeys(alternative.Properties) {
			property := alternative.Properties[name]
			if existing, ok := out.Properties[name]; ok {
				property = f.widen(existing, property, name)
			}
			out.Properties[name] = property
		}
		if out.AdditionalProperties == nil {
			out.AdditionalProperties = alternative.AdditionalProperties
		}
		if i == 0 {
			out.Required = slices.Clone(alternative.Required)
		} else {
			out.Required = common(out.Required, alternative.Required)
		}
	}
	return out
}

// common returns the elements of a that are also in b.
func common(a, b []string) []string {
	return slices.DeleteFunc(slices.Clone(a), func(s string) bool { return !slices.Contains(b, s) })
}

// widen returns a schema that accepts the values of both a and b, which
// alternatives declare for the property name.
func (f *schemaFinisher) widen(a, b SchemaSpec, name string) SchemaSpec {
	if sameSchemaShape(a, b) {
		if a.Description == "" {
			a.Description = b.Description
		}
		return a
	}
	out := SchemaSpec{
		Type: a.Type, Description: a.Description, Location: a.Location,
		Nullable: a.Nullable || b.Nullable, ReadOnly: a.ReadOnly && b.ReadOnly, WriteOnly: a.WriteOnly && b.WriteOnly,
		ForceNew: a.ForceNew || b.ForceNew, Deprecated: a.Deprecated && b.Deprecated, Sensitive: a.Sensitive || b.Sensitive,
		NotSensitive: a.NotSensitive && b.NotSensitive,
	}
	if out.Description == "" {
		out.Description = b.Description
	}
	if a.Format == b.Format {
		out.Format = a.Format
	}
	aIsMap, bIsMap := a.AdditionalProperties != nil, b.AdditionalProperties != nil
	switch {
	case bothNumbers(a.Type, b.Type):
		out.Type, out.Format = "number", ""
	case a.Type != b.Type, len(a.unionMembers()) > 0, len(b.unionMembers()) > 0, (a.Items == nil) != (b.Items == nil),
		aIsMap != bIsMap, (len(a.Properties) > 0) != (len(b.Properties) > 0):
		f.warnf(&b, "Alternatives declare different types for a property",
			"The alternatives of a oneOf or anyOf declare different types for the property %q. It becomes a dynamic attribute, which accepts any value.", name)
		out.Type, out.Format = "", ""
		return out
	case a.Items != nil:
		items := f.widen(*a.Items, *b.Items, name+"[]")
		out.Items, out.UniqueItems = &items, a.UniqueItems && b.UniqueItems
		return out
	}
	if aIsMap {
		values := f.widen(*a.AdditionalProperties, *b.AdditionalProperties, name+".*")
		out.AdditionalProperties = &values
	}
	if len(a.Properties) > 0 {
		out.Properties = maps.Clone(a.Properties)
		for _, nested := range sortedKeys(b.Properties) {
			property := b.Properties[nested]
			if existing, ok := out.Properties[nested]; ok {
				property = f.widen(existing, property, name+"."+nested)
			}
			out.Properties[nested] = property
		}
		out.Required = common(a.Required, b.Required)
	}
	if valuesA, valuesB := a.allowed(), b.allowed(); len(valuesA) > 0 && len(valuesB) > 0 {
		out.Enum = append(slices.Clone(valuesA), valuesB...)
	}
	return out
}

// allowed returns the values that const or enum list.
func (s *SchemaSpec) allowed() []any {
	if s.Const != nil {
		return []any{*s.Const}
	}
	return s.Enum
}

// completeMapping adds the discriminator values of the alternatives that the
// mapping does not name. Such an alternative is selected by the value that it
// declares for the property itself, or else by its schema name. A mapping that
// cannot be completed is removed, because only its values would be accepted.
// No mapping at all means that the values are unknown.
func (f *schemaFinisher) completeMapping(s *SchemaSpec) {
	if s.Discriminator == nil {
		return
	}
	mapping := maps.Clone(s.Discriminator.Mapping)
	mapped := make(map[string]bool, len(mapping))
	for _, target := range mapping {
		mapped[parser.ReferenceName(target)] = true
	}
	for _, member := range s.unionMembers() {
		if len(mapping) == 0 || (member.RefName != "" && mapped[member.RefName]) {
			continue
		}
		property := member.Properties[s.Discriminator.PropertyName]
		var values []string
		for _, value := range property.allowed() {
			if text, ok := value.(string); ok {
				values = append(values, text)
			}
		}
		if len(values) == 0 && member.RefName != "" {
			values = []string{member.RefName}
		}
		if len(values) == 0 {
			mapping = nil
		}
		for _, value := range values {
			if _, ok := mapping[value]; !ok {
				mapping[value] = member.RefName
			}
		}
	}
	s.Discriminator = &DiscriminatorSpec{PropertyName: s.Discriminator.PropertyName, Mapping: mapping}

	schema := unionSchemaIRFromSpec(*s)
	schema.Name = s.RefName
	if _, err := ApplyDynamicUnion(&schema); err != nil {
		f.warnf(s, "Discriminated union cannot be one object", "The alternatives cannot be merged into one object with a discriminator: %v. "+
			"The union has one attribute for each alternative instead, or is dynamic if it is a whole response.", err)
	}
}
