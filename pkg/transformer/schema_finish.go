package transformer

import (
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// schemaFinisher brings converted schemas into the form that the IR builders
// expect. What it does depends on the whole schema, so it runs after allOf
// members and the siblings of references have been merged.
//
// Schemas share their nested schemas. The finisher changes these in place, so
// every change must have no effect when it is made again.
type schemaFinisher struct {
	report *schemaReport
	diags  *diagnostics.Diagnostics
	// done holds the maps, slices and pointers with nested schemas that are
	// finished already, by address. Keeping them alive keeps the addresses
	// unique.
	done map[uintptr]any
	// root is the whole request or response. The builders of constructs name
	// its attributes, together with others, and report collisions.
	root *SchemaSpec
}

func finishSchema(s *SchemaSpec, report *schemaReport, diags *diagnostics.Diagnostics) {
	f := schemaFinisher{report: report, diags: diags, done: make(map[uintptr]any), root: s}
	f.finish(s)
}

func (f *schemaFinisher) finish(s *SchemaSpec) {
	f.resolveUnion(s)
	for _, members := range [][]SchemaSpec{s.OneOf, s.AnyOf} {
		if len(members) > 0 && f.begin(members) {
			for i := range members {
				f.finish(&members[i])
			}
		}
	}
	for _, nested := range []*SchemaSpec{s.Items, s.AdditionalProperties, s.PropertyNames} {
		if nested != nil && f.begin(nested) {
			f.finish(nested)
		}
	}
	if len(s.Properties) > 0 && f.begin(s.Properties) {
		for _, name := range sortedKeys(s.Properties) {
			property := s.Properties[name]
			f.finish(&property)
			s.Properties[name] = property
		}
	}
	f.finishConstraints(s)
	f.finishShape(s)
}

// finishShape reports the parts of the shape of a schema that Terraform cannot
// represent.
func (f *schemaFinisher) finishShape(s *SchemaSpec) {
	if s != f.root && len(s.Properties) > 1 {
		if renames := describeRenames(attributeNames(s.Properties)); renames != "" {
			f.warnf(s, "Attribute names collide", "Several properties correspond to the same attribute name. %s.", renames)
		}
	}
	if len(s.Properties) > 0 && s.AdditionalProperties != nil {
		f.warnf(s, "Additional properties are not managed", "The object has fixed properties and a schema for additional ones. "+
			"Terraform objects cannot have both, so the generated provider neither sends nor reads additional properties.")
	}
	if s.Type == "" && len(s.Types) > 1 {
		as := "a dynamic attribute, which accepts any value"
		if s.hasNestedShape() {
			as = "the kind of value that its other keywords describe"
		}
		f.warnf(s, "Schema allows several types", "The schema allows the types %s, but an attribute has one type. It becomes %s.",
			strings.Join(s.Types, ", "), as)
	}
	if s.Type == "array" && s.Items == nil {
		f.warnf(s, "Array without items", "The array does not declare the schema of its items, so it becomes a dynamic attribute, which accepts any value.")
	}

	element := s.Items
	if element == nil && len(s.Properties) == 0 {
		element = s.AdditionalProperties
	}
	if element != nil && element.dynamic {
		f.report.add(f.diags, diagnostics.Info, s.Location, "Collection becomes a dynamic attribute",
			"The elements hold values of any type, which Terraform does not allow inside of a collection, so the whole collection becomes a dynamic attribute.")
	}
	s.dynamic = !s.hasNestedShape() && (s.Type == "" || s.Type == "object" || s.Type == "array") || element != nil && element.dynamic ||
		slices.ContainsFunc(s.unionMembers(), func(m SchemaSpec) bool { return m.dynamic })
	for _, property := range s.Properties {
		s.dynamic = s.dynamic || property.dynamic
	}
}

// begin reports whether nested, a map, slice or pointer, is not finished yet,
// and marks it as finished.
func (f *schemaFinisher) begin(nested any) bool {
	pointer := reflect.ValueOf(nested).Pointer()
	if _, ok := f.done[pointer]; ok {
		return false
	}
	f.done[pointer] = nested
	return true
}

func (f *schemaFinisher) warnf(s *SchemaSpec, summary, format string, args ...any) {
	f.report.add(f.diags, diagnostics.Warning, s.Location, summary, fmt.Sprintf(format, args...))
}

// finishConstraints leaves only constraints that a validator can check, and
// reports the others.
func (f *schemaFinisher) finishConstraints(s *SchemaSpec) {
	kind := strings.ToLower(s.Type)
	f.finishPatternProperties(s)
	isMap := len(s.Properties) == 0 && s.AdditionalProperties != nil
	f.finishValues(s, kind)
	switch kind {
	case "string":
		f.finishSizes(s, "minLength", "maxLength", &s.MinLength, &s.MaxLength)
		f.finishPattern(s)
	case "integer":
		f.finishIntegerBounds(s)
	case "number":
		f.finishNumberBounds(s)
	case "array":
		f.finishSizes(s, "minItems", "maxItems", &s.MinItems, &s.MaxItems)
	case "object", "":
		f.finishSizes(s, "minProperties", "maxProperties", &s.MinProperties, &s.MaxProperties)
		if !isMap {
			f.finishObject(s)
		}
	}
}

// finishSizes leaves out a pair of size limits that no value can satisfy. The
// validators of the library would fail for every value and blame the provider.
func (f *schemaFinisher) finishSizes(s *SchemaSpec, minName, maxName string, smallest, largest **int) {
	if *smallest == nil || *largest == nil || **smallest <= **largest {
		return
	}
	f.warnf(s, "Contradictory size limits", "%s %d is greater than %s %d, so no value is valid. Both are ignored.",
		minName, **smallest, maxName, **largest)
	*smallest, *largest = nil, nil
}

func (f *schemaFinisher) finishPattern(s *SchemaSpec) {
	if s.Pattern == "" {
		return
	}
	pattern, err := goPattern(s.Pattern)
	if err != nil {
		f.warnf(s, "Pattern is not enforced", "The pattern %q cannot be checked by the generated provider, "+
			"because Go regular expressions do not support it (%v). It is left out, so only the API checks it.", s.Pattern, err)
	}
	s.Pattern = pattern
}

// unicodeEscape matches a \u escape of a JavaScript regular expression, or any
// other escape so that the backslashes are paired up correctly.
var unicodeEscape = regexp.MustCompile(`\\u([0-9a-fA-F]{4})|\\u\{([0-9a-fA-F]+)\}|\\[^u]`)

// goPattern translates pattern, a JavaScript regular expression, for the
// regexp package. It returns an error if the package cannot compile it.
func goPattern(pattern string) (string, error) {
	var surrogate bool
	pattern = unicodeEscape.ReplaceAllStringFunc(pattern, func(escape string) string {
		match := unicodeEscape.FindStringSubmatch(escape)
		digits := match[1] + match[2]
		if digits == "" {
			return escape
		}
		if n, err := strconv.ParseUint(digits, 16, 32); err == nil && n >= 0xD800 && n < 0xE000 {
			surrogate = true
		}
		return `\x{` + digits + `}`
	})
	if surrogate {
		return "", fmt.Errorf("a \\u escape is half of a surrogate pair")
	}
	if _, err := regexp.Compile(pattern); err != nil {
		return "", err
	}
	return pattern, nil
}

// bounds returns the numeric keywords of s in the form of the IR.
func (s *SchemaSpec) bounds() ir.SchemaIR {
	return ir.SchemaIR{
		Minimum: s.Minimum, ExclusiveMinimum: s.ExclusiveMinimum,
		Maximum: s.Maximum, ExclusiveMaximum: s.ExclusiveMaximum,
		MultipleOf: s.MultipleOf,
	}
}

func (f *schemaFinisher) finishIntegerBounds(s *SchemaSpec) {
	limits := s.bounds().IntegerRange()
	switch {
	case limits.Empty:
		f.contradictoryBounds(s, "64-bit integer")
	case limits.Clipped:
		f.warnf(s, "Integer bound exceeds 64 bits", "The bounds allow integers outside of the signed 64-bit range. "+
			"Terraform attributes of the generated provider cannot hold these, so they can neither be configured nor read.")
	}
	if s.bounds().IntegerMultipleOf() == 0 {
		f.ignoreMultipleOf(s)
	}
}

func (f *schemaFinisher) finishNumberBounds(s *SchemaSpec) {
	lower, lowerOK := ir.FiniteFloat(tighterNumber(s.Minimum, s.ExclusiveMinimum, 1))
	upper, upperOK := ir.FiniteFloat(tighterNumber(s.Maximum, s.ExclusiveMaximum, -1))
	exclusive := s.ExclusiveMinimum != nil || s.ExclusiveMaximum != nil
	switch {
	case lowerOK && upperOK && lower > upper,
		lowerOK && upperOK && lower == upper && exclusive && !allowsBoth(s),
		!lowerOK && lower > 0, // beyond the largest float64
		!upperOK && upper < 0:
		f.contradictoryBounds(s, "64-bit floating-point number")
	}
	if factor, ok := ir.FiniteFloat(s.MultipleOf); s.MultipleOf != nil && (!ok || factor <= 0) {
		f.ignoreMultipleOf(s)
	}
}

// allowsBoth reports whether the inclusive bounds of s are stricter than its
// exclusive ones, so that the value of a one-value range is valid.
func allowsBoth(s *SchemaSpec) bool {
	return s.Minimum != nil && s.Maximum != nil &&
		(s.ExclusiveMinimum == nil || ir.CompareNumbers(*s.Minimum, *s.ExclusiveMinimum) > 0) &&
		(s.ExclusiveMaximum == nil || ir.CompareNumbers(*s.Maximum, *s.ExclusiveMaximum) < 0)
}

func (f *schemaFinisher) contradictoryBounds(s *SchemaSpec, kind string) {
	var bounds []string
	for _, bound := range []struct {
		name  string
		value fmt.Stringer
		set   bool
	}{
		{"minimum", s.Minimum, s.Minimum != nil},
		{"exclusiveMinimum", s.ExclusiveMinimum, s.ExclusiveMinimum != nil},
		{"maximum", s.Maximum, s.Maximum != nil},
		{"exclusiveMaximum", s.ExclusiveMaximum, s.ExclusiveMaximum != nil},
	} {
		if bound.set {
			bounds = append(bounds, fmt.Sprintf("%s %s", bound.name, bound.value))
		}
	}
	f.warnf(s, "Contradictory bounds", "No %s satisfies %s. These bounds are ignored.", kind, strings.Join(bounds, " and "))
	s.Minimum, s.ExclusiveMinimum, s.Maximum, s.ExclusiveMaximum = nil, nil, nil, nil
}

func (f *schemaFinisher) ignoreMultipleOf(s *SchemaSpec) {
	f.warnf(s, "Invalid multipleOf", "multipleOf %s is not a positive number in the range of the attribute. It is ignored.", s.MultipleOf)
	s.MultipleOf = nil
}

// finishValues leaves only values of the type of the schema in enum, const and
// not, because no other value can be configured.
func (f *schemaFinisher) finishValues(s *SchemaSpec, kind string) {
	var valid func(any) bool
	switch kind {
	case "string":
		valid = func(v any) bool { _, ok := v.(string); return ok }
	case "integer":
		valid = func(v any) bool { _, ok := ir.IntegralValue(v); return ok }
	case "number":
		valid = func(v any) bool { _, ok := ir.FloatValue(v); return ok }
	case "boolean":
		valid = func(v any) bool { _, ok := v.(bool); return ok }
	default:
		for keyword, used := range map[string]bool{"enum": len(s.Enum) > 0, "const": s.Const != nil, "not": len(s.Not) > 0} {
			if used {
				f.report.noteUnenforced(keyword+" of a schema that is not a string, number or boolean", s.Location)
			}
		}
		s.Enum, s.Const, s.Not = nil, nil, nil
		return
	}
	invalid := func(v any) bool { return !valid(v) }

	if s.Const != nil && !valid(*s.Const) {
		f.warnf(s, "Invalid const", "The const %v is not a value of type %s, so it is ignored.", *s.Const, kind)
		s.Const = nil
	}
	s.Not = slices.DeleteFunc(slices.Clone(s.Not), invalid)
	members := slices.DeleteFunc(slices.Clone(s.Enum), func(v any) bool { return v == nil }) // null means unset
	kept := slices.DeleteFunc(slices.Clone(members), invalid)
	switch {
	case len(kept) == len(members):
	case kind == "string":
		// The members may well be strings that were written without quotes.
		// Rejecting them would be worse than not checking the value.
		f.warnf(s, "Enum is not enforced", "The enum of a string schema has members that are not strings: %s. "+
			"Quote them in the specification. Until then the provider accepts every string.", listValues(members, invalid))
		kept = nil
	default:
		f.warnf(s, "Invalid enum members", "The enum has members that an attribute of type %s cannot have: %s. They are left out.",
			kind, listValues(members, invalid))
	}
	s.Enum = slices.DeleteFunc(kept, func(v any) bool {
		return slices.ContainsFunc(s.Not, func(forbidden any) bool { return reflect.DeepEqual(v, forbidden) })
	})
}

func listValues(values []any, include func(any) bool) string {
	var out []string
	for _, v := range values {
		if include(v) {
			out = append(out, fmt.Sprint(v))
		}
	}
	return strings.Join(out, ", ")
}

// finishPatternProperties turns a closed object without fixed properties whose
// values all have the same schema into a map with checked keys.
func (f *schemaFinisher) finishPatternProperties(s *SchemaSpec) {
	if len(s.PatternProperties) == 0 {
		return
	}
	patterns := sortedKeys(s.PatternProperties)
	value := s.PatternProperties[patterns[0]]
	supported := s.ClosedProperties && len(s.Properties) == 0 && s.AdditionalProperties == nil &&
		(s.PropertyNames == nil || s.PropertyNames.Pattern == "")
	combined := make([]string, len(patterns))
	for i, pattern := range patterns {
		translated, err := goPattern(pattern)
		supported = supported && err == nil && sameSchemaShape(value, s.PatternProperties[pattern])
		combined[i] = "(?:" + translated + ")"
		if len(patterns) == 1 {
			combined[i] = translated
		}
	}
	s.PatternProperties = nil
	if !supported {
		f.report.noteUnenforced("patternProperties", s.Location)
		return
	}
	f.finish(&value)
	s.AdditionalProperties = &value
	names := SchemaSpec{Type: "string", Location: s.Location}
	if s.PropertyNames != nil {
		names = *s.PropertyNames
	}
	names.Pattern = strings.Join(combined, "|")
	s.PropertyNames = &names
}

// finishObject handles the keywords of objects that are not maps. Terraform
// checks which attributes exist, but not how many of them are set.
func (f *schemaFinisher) finishObject(s *SchemaSpec) {
	if s.MinProperties != nil && *s.MinProperties > len(s.Required) {
		f.report.noteUnenforced("minProperties of an object that is not a map", s.Location)
	}
	if s.MaxProperties != nil && (len(s.Properties) == 0 || *s.MaxProperties < len(s.Properties)) {
		f.report.noteUnenforced("maxProperties of an object that is not a map", s.Location)
	}
	if s.PropertyNames != nil && len(s.Properties) == 0 {
		f.report.noteUnenforced("propertyNames of an object that is not a map", s.Location)
	}
	s.MinProperties, s.MaxProperties, s.PropertyNames = nil, nil, nil

	requirements := maps.Clone(s.DependentRequired)
	for _, name := range sortedKeys(requirements) {
		required := slices.DeleteFunc(slices.Clone(requirements[name]), func(other string) bool {
			_, ok := s.Properties[other]
			return !ok
		})
		if _, ok := s.Properties[name]; !ok || len(required) < len(requirements[name]) {
			f.report.noteUnenforced("dependentRequired with a property that is not declared", s.Location)
		}
		requirements[name] = required
		if _, ok := s.Properties[name]; !ok || len(required) == 0 {
			delete(requirements, name)
		}
	}
	s.DependentRequired = requirements
}
