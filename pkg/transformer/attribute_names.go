package transformer

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/parser"
)

// attributeNames returns the attribute name for each of the properties of an
// object. Different properties can correspond to the same name, such as
// "userId" and "user_id". Then the one that is spelled like the attribute, or
// else the first in alphabetical order, gets the name, and the others get it
// with a number, so that all of them can be used. The result does not depend
// on anything but the properties.
func attributeNames[V any](properties map[string]V) map[string]string {
	return assignNames(properties, nameSet{})
}

// modelAttributeNames is attributeNames for an object whose attributes are the
// fields of a generated model. Their names must differ as Go names, too.
func modelAttributeNames[V any](properties map[string]V) map[string]string {
	return assignNames(properties, nameSet{"": false})
}

func assignNames[V any](properties map[string]V, used nameSet) map[string]string {
	names := make(map[string]string, len(properties))
	sorted := sortedKeys(properties)
	for _, exact := range []bool{true, false} {
		for _, property := range sorted {
			name := SanitizeAttributeName(property)
			if _, named := names[property]; !named && (name == property || !exact) && used.add(name) {
				names[property] = name
			}
		}
	}
	for _, property := range sorted {
		if _, named := names[property]; !named {
			names[property] = used.unused(SanitizeAttributeName(property))
		}
	}
	return names
}

// nameSet is a set of attribute names. If it has the key "", it also treats
// names as equal that have the same Go name, such as "line_1" and "line1".
type nameSet map[string]bool

// add adds name and reports whether it was not in the set.
func (s nameSet) add(name string) bool {
	if _, model := s[""]; model {
		name = underscoreBeforeDigit.ReplaceAllString(name, "$1")
	}
	if s[name] {
		return false
	}
	s[name] = true
	return true
}

var underscoreBeforeDigit = regexp.MustCompile(`_+(\d)`)

// unused adds base, with a number if it is in the set already, and returns it.
func (s nameSet) unused(base string) string {
	name := base
	for n := 2; !s.add(name); n++ {
		name = fmt.Sprintf("%s_%d", base, n)
	}
	return name
}

// ModelAttributeNamer returns a function that returns the attribute name for an
// API name, with a number if it returned the same name before.
func ModelAttributeNamer() func(apiName string) string {
	used := nameSet{"": false}
	return func(apiName string) string { return used.unused(SanitizeAttributeName(apiName)) }
}

// renamedWireName returns the wire name that an attribute needs because it does
// not have the usual name for apiName, or "" if it has.
func renamedWireName(apiName, attribute string) string {
	if attribute == SanitizeAttributeName(apiName) {
		return ""
	}
	return apiName
}

// describeRenames describes the names that differ from the usual ones, or
// returns "" if there are none.
func describeRenames(names map[string]string) string {
	var renames []string
	for _, property := range sortedKeys(names) {
		usual := SanitizeAttributeName(property)
		if names[property] == usual {
			continue
		}
		renames = append(renames, fmt.Sprintf("%q becomes %q instead of %q", property, names[property], usual))
	}
	return strings.Join(renames, "; ")
}

// warnRenames reports the names that differ from the usual ones.
func warnRenames(diags *diagnostics.Diagnostics, what string, names map[string]string) {
	renames := describeRenames(names)
	if renames == "" {
		return
	}
	(*schemaReport)(nil).add(diags, diagnostics.Warning, parser.SourceLocation{}, "Attribute names collide",
		fmt.Sprintf("Several %s correspond to the same name. %s.", what, renames))
}

// parameterNames assigns attribute names to parameters. Parameters share the
// attribute of a property with the same attribute name, because usually both
// mean the same value, but two parameters never share one.
type parameterNames struct {
	used   nameSet           // all attribute names
	owners map[string]string // the parameter that has an attribute name
	names  map[string]string // the attribute name of each parameter
}

// newParameterNames names the parameters in params, where properties are the
// attribute names of the properties beside them. Path parameters get their
// usual names first, then those that are spelled like their attribute.
func newParameterNames(params []Parameter, properties map[string]string) *parameterNames {
	p := &parameterNames{used: nameSet{"": false}, owners: make(map[string]string), names: make(map[string]string)}
	shared := make(map[string]bool, len(properties))
	for _, name := range properties {
		p.used.add(name)
		shared[name] = true
	}
	for _, first := range []func(Parameter) bool{
		func(param Parameter) bool { return strings.EqualFold(param.In, "path") },
		func(param Parameter) bool {
			_, isProperty := properties[param.Name]
			return isProperty || SanitizeAttributeName(param.Name) == param.Name
		},
		func(Parameter) bool { return true },
	} {
		for _, param := range params {
			if _, named := p.names[param.Name]; named || !first(param) {
				continue
			}
			name, isProperty := properties[param.Name]
			if !isProperty {
				name = SanitizeAttributeName(param.Name)
			}
			// A property with the name is shared, unless another parameter
			// has it already. Any other name must be new.
			if _, owned := p.owners[name]; owned || !shared[name] {
				name = p.used.unused(name)
			}
			p.owners[name], p.names[param.Name] = param.Name, name
		}
	}
	return p
}

// reserve gives a parameter with the attribute name another one, because the
// name is for something in the response that is not a property.
func (p *parameterNames) reserve(name string) {
	if owner, ok := p.owners[name]; ok {
		p.names[owner] = p.used.unused(name)
		delete(p.owners, name)
	}
	p.used.add(name)
}

// withoutProperties returns the names of the parameters that are not named
// like a property. These were reported with the properties already.
func (p *parameterNames) withoutProperties(properties map[string]string) map[string]string {
	names := make(map[string]string, len(p.names))
	for param, name := range p.names {
		if _, ok := properties[param]; !ok {
			names[param] = name
		}
	}
	return names
}

// applyDependentRequired records, for the attributes of an object, which other
// attributes must be set with them.
func applyDependentRequired(attrs []ir.AttributeIR, required map[string][]string) {
	if len(required) == 0 {
		return
	}
	names := make(map[string]string, len(attrs))
	for _, attr := range attrs {
		names[attr.WireName] = attr.Name
	}
	for i := range attrs {
		if len(attrs[i].AlsoRequires) > 0 {
			continue
		}
		for _, property := range required[attrs[i].WireName] {
			if name := names[property]; name != "" && name != attrs[i].Name {
				attrs[i].AlsoRequires = append(attrs[i].AlsoRequires, name)
			}
		}
	}
}

// propertyAttribute returns the attribute for a property, without the flags
// that depend on its use. What the specification says about the property
// itself is not lost when a builder fills in the rest.
func propertyAttribute(name, property string, spec SchemaSpec, schema ir.SchemaIR) ir.AttributeIR {
	attr := ir.AttributeIR{
		Name:        name,
		WireName:    property,
		Schema:      schema,
		Description: spec.Description,
		ForceNew:    spec.ForceNew,
	}
	applyPropertyFlags(&attr, spec)
	return attr
}

// applyPropertyFlags marks attr as deprecated or sensitive if spec says so. A
// writeOnly value is a secret that the API never returns, so Terraform must
// not show it either.
func applyPropertyFlags(attr *ir.AttributeIR, spec SchemaSpec) {
	if spec.Deprecated && !attr.Deprecated {
		attr.Deprecated = true
		attr.DeprecationMessage = "This attribute is deprecated."
	}
	attr.Sensitive = attr.Sensitive || spec.WriteOnly || spec.Sensitive
	attr.NotSensitive = attr.NotSensitive || spec.NotSensitive
}
