package transformer

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/parser"
)

// applyRefSiblings applies the keywords next to ref's $ref to out, the schema
// the $ref resolved to. out must be a copy its caller owns; what it points to
// may be shared and is never modified.
//
// In OpenAPI 3.1 a $ref is one keyword among others, so {$ref: X, readOnly:
// true} is X and readOnly. Earlier versions ignore the siblings (the parser
// reports that). A description is the exception: writing one next to a $ref is
// so common that dropping it would leave most fields undocumented, so it fills in for a
// target that has none.
func applyRefSiblings(out *SchemaSpec, spec *parser.Spec, ref *parser.Schema, depth, cycleDepth int, visited map[string]bool, memo schemaMemo, diags *diagnostics.Diagnostics) {
	if !spec.AppliesRefSiblings() {
		if out.Description == "" {
			out.Description = ref.Description
		}
		return
	}
	siblings := *ref
	siblings.Ref = ""
	siblings.Opaque = false
	by := schemaSpecFromParserDepthInner(spec, &siblings, depth, cycleDepth, visited, memo, diags)
	if out.RecursionCut {
		// Only what describes the property itself still applies: there is no
		// schema left to constrain.
		refinement{}.annotations(out, by)
		return
	}
	conflicts := refinement{}.refine(out, by, "")
	if len(conflicts) == 0 || diags == nil {
		return
	}
	loc := ref.SourceLocation
	conflict := diagnostics.Diagnostic{
		Severity: diagnostics.Warning,
		Summary:  "Keywords next to $ref cannot be combined",
		Detail: fmt.Sprintf("%s next to $ref %q cannot be combined with what the referenced schema declares, so the referenced schema's value is used.",
			strings.Join(conflicts, ", "), ref.Ref),
		SourceLocation: locPtrOrNil(loc),
	}
	// A shared schema is converted once for every place that uses it.
	if !slices.ContainsFunc(*diags, func(d diagnostics.Diagnostic) bool { return reflect.DeepEqual(d, conflict) }) {
		*diags = diags.Append(conflict)
	}
}

// refinement says how refine combines two schemas.
type refinement struct {
	// keepText keeps a description instead of replacing it by the one of the
	// schema that refines it.
	keepText bool
}

// annotations applies the keywords of by that describe how a value is used
// rather than which values are valid.
func (r refinement) annotations(out, by *SchemaSpec) {
	if by.Description != "" && (out.Description == "" || !r.keepText) {
		out.Description = by.Description
	}
	if by.Example != nil && (out.Example == nil || !r.keepText) {
		out.Example = by.Example
	}
	out.ReadOnly = out.ReadOnly || by.ReadOnly
	out.WriteOnly = out.WriteOnly || by.WriteOnly
	out.ForceNew = out.ForceNew || by.ForceNew
	out.Nullable = out.Nullable || by.Nullable
	out.Deprecated = out.Deprecated || by.Deprecated
	out.Sensitive = out.Sensitive || by.Sensitive
	out.NotSensitive = out.NotSensitive || by.NotSensitive
}

// refine narrows out to the values that by accepts as well. Where two
// constraints have no common form (two different patterns, say), out keeps its
// own, and the keyword is returned as a conflict, prefixed with its position
// (path) inside the schema.
func (r refinement) refine(out, by *SchemaSpec, path string) (conflicts []string) {
	conflict := func(keyword string) {
		conflicts = append(conflicts, path+keyword)
	}
	if by.Type != "" && out.Type != "" && by.Type != out.Type && !bothNumbers(out.Type, by.Type) {
		// The rest of by, such as its description, is about values of its type.
		annotations := *by
		if r.keepText {
			annotations.Description = ""
		}
		r.annotations(out, &annotations)
		return []string{path + "type"}
	}
	r.annotations(out, by)

	switch {
	case out.Type == "":
		out.Type = by.Type
	case by.Type == "integer" && out.Type == "number":
		out.Type, out.Format = by.Type, by.Format
	}
	if out.Format == "" {
		out.Format = by.Format
	} else if by.Format != "" && by.Format != out.Format {
		conflict("format")
	}

	refineValues(out, by, conflict)
	conflicts = append(conflicts, refineUnion(out, by, path)...)
	return append(conflicts, r.structure(out, by, path)...)
}

// bothNumbers reports whether a and b are "integer" and "number" in any order.
func bothNumbers(a, b string) bool {
	return (a == "integer" && b == "number") || (a == "number" && b == "integer")
}

// refineValues combines the keywords that constrain a single value.
func refineValues(out, by *SchemaSpec, conflict func(keyword string)) {
	if len(out.Enum) == 0 {
		out.Enum = by.Enum
	} else if len(by.Enum) > 0 {
		var common []any
		for _, value := range out.Enum {
			if slices.ContainsFunc(by.Enum, func(other any) bool { return reflect.DeepEqual(value, other) }) {
				common = append(common, value)
			}
		}
		if len(common) == 0 {
			conflict("enum")
		} else {
			out.Enum = common
		}
	}
	if out.Const == nil {
		out.Const = by.Const
	} else if by.Const != nil && !reflect.DeepEqual(*by.Const, *out.Const) {
		conflict("const")
	}
	if out.Pattern == "" {
		out.Pattern = by.Pattern
	} else if by.Pattern != "" && by.Pattern != out.Pattern {
		conflict("pattern")
	}
	if out.MultipleOf == nil {
		out.MultipleOf = by.MultipleOf
	} else if by.MultipleOf != nil && ir.CompareNumbers(*by.MultipleOf, *out.MultipleOf) != 0 {
		conflict("multipleOf")
	}
	out.UniqueItems = out.UniqueItems || by.UniqueItems
	out.Minimum = tighterNumber(out.Minimum, by.Minimum, 1)
	out.ExclusiveMinimum = tighterNumber(out.ExclusiveMinimum, by.ExclusiveMinimum, 1)
	out.MinLength = tighter(out.MinLength, by.MinLength, 1)
	out.MinItems = tighter(out.MinItems, by.MinItems, 1)
	out.Maximum = tighterNumber(out.Maximum, by.Maximum, -1)
	out.ExclusiveMaximum = tighterNumber(out.ExclusiveMaximum, by.ExclusiveMaximum, -1)
	out.MaxLength = tighter(out.MaxLength, by.MaxLength, -1)
	out.MaxItems = tighter(out.MaxItems, by.MaxItems, -1)
	out.MinProperties = tighter(out.MinProperties, by.MinProperties, 1)
	out.MaxProperties = tighter(out.MaxProperties, by.MaxProperties, -1)
	out.Not = append(slices.Clone(out.Not), by.Not...)
	if len(out.Not) == 0 {
		out.Not = nil
	}
}

// tighter returns the stricter of two optional bounds: the larger one for a
// lower bound (direction 1), the smaller one for an upper bound (-1).
func tighter(a, b *int, direction int) *int {
	if a == nil || (b != nil && *b*direction > *a*direction) {
		return b
	}
	return a
}

// tighterNumber is tighter for exact numbers.
func tighterNumber(a, b *json.Number, direction int) *json.Number {
	if a == nil || (b != nil && ir.CompareNumbers(*b, *a) == direction) {
		return b
	}
	return a
}

// refineUnion combines oneOf/anyOf.
func refineUnion(out, by *SchemaSpec, path string) []string {
	var conflicts []string
	if len(by.OneOf) > 0 {
		if len(out.OneOf) > 0 {
			conflicts = append(conflicts, path+"oneOf")
		} else {
			out.OneOf = by.OneOf
		}
	}
	if len(by.AnyOf) > 0 {
		if len(out.AnyOf) > 0 {
			conflicts = append(conflicts, path+"anyOf")
		} else {
			out.AnyOf = by.AnyOf
		}
	}
	if out.Discriminator == nil {
		out.Discriminator = by.Discriminator
	}
	return conflicts
}

// structure combines the keywords that describe nested values.
func (r refinement) structure(out, by *SchemaSpec, path string) (conflicts []string) {
	out.ClosedProperties = out.ClosedProperties || by.ClosedProperties
	if len(out.PatternProperties) == 0 {
		out.PatternProperties = by.PatternProperties
	} else if len(by.PatternProperties) > 0 {
		conflicts = append(conflicts, path+"patternProperties")
	}
	if len(by.DependentRequired) > 0 {
		out.DependentRequired = maps.Clone(out.DependentRequired)
		if out.DependentRequired == nil {
			out.DependentRequired = make(map[string][]string, len(by.DependentRequired))
		}
		for name, required := range by.DependentRequired {
			out.DependentRequired[name] = append(slices.Clone(out.DependentRequired[name]), required...)
		}
	}
	out.Required = slices.Clone(out.Required)
	for _, name := range by.Required {
		if !slices.Contains(out.Required, name) {
			out.Required = append(out.Required, name)
		}
	}
	if len(by.Properties) > 0 {
		out.Properties = maps.Clone(out.Properties)
		if out.Properties == nil {
			out.Properties = make(map[string]SchemaSpec, len(by.Properties))
		}
		for _, name := range sortedKeys(by.Properties) {
			property := by.Properties[name]
			if existing, ok := out.Properties[name]; ok {
				conflicts = append(conflicts, r.refine(&existing, &property, path+"properties."+name+".")...)
				property = existing
			}
			out.Properties[name] = property
		}
	}
	for _, nested := range []struct {
		out  **SchemaSpec
		by   *SchemaSpec
		name string
	}{
		{&out.Items, by.Items, "items."},
		{&out.AdditionalProperties, by.AdditionalProperties, "additionalProperties."},
		{&out.PropertyNames, by.PropertyNames, "propertyNames."},
	} {
		switch {
		case nested.by == nil:
		case *nested.out == nil:
			*nested.out = nested.by
		default:
			refined := **nested.out
			conflicts = append(conflicts, r.refine(&refined, nested.by, path+nested.name)...)
			*nested.out = &refined
		}
	}
	return conflicts
}
