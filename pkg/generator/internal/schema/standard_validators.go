package schema

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/token"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/generator/astgen"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// This file turns the constraints that a specification declares (enum, const,
// lengths, patterns, bounds, sizes, ...) into validators: calls of the
// terraform-plugin-framework-validators library where it has one that fits,
// and of the validators in validators.go otherwise.

// validatorPackages maps the kind of an attribute, which is the name of its
// validator interface, to the library package for it.
var validatorPackages = map[string]string{
	"String":  "stringvalidator",
	"Int64":   "int64validator",
	"Float64": "float64validator",
	"Bool":    "boolvalidator",
	"List":    "listvalidator",
	"Set":     "setvalidator",
	"Map":     "mapvalidator",
	"Object":  "objectvalidator",
	"Dynamic": "dynamicvalidator",
}

// AddValidators adds a Validators field to elems when the attribute has
// constraints that a validator of the given kind can check. kind is the
// validator interface of the rendered attribute: String, Int64, Float64, Bool,
// List, Set, Map, Object or Dynamic. The interface of a collection depends on
// the collection alone, even if its elements are nested objects (see
// AddNestedObjectValidators for those).
func AddValidators(elems []ast.Expr, attr ir.AttributeIR, kind string) []ast.Expr {
	return addValidators(elems, attributeValidatorExprs(attr, kind), kind)
}

// AddNestedObjectValidators adds a Validators field to elems, the fields of a
// NestedAttributeObject, when the elements of the collection have constraints
// as a whole.
func AddNestedObjectValidators(elems []ast.Expr, attr ir.AttributeIR) []ast.Expr {
	if attr.Schema.Collection == nil || !settable(attr) {
		return elems
	}
	return addValidators(elems, valueValidatorExprs(attr.Schema.Collection.ElementType, "Object"), "Object")
}

func addValidators(elems, exprs []ast.Expr, kind string) []ast.Expr {
	if len(exprs) == 0 {
		return elems
	}
	return append(elems, astgen.KeyValueExpr(
		astgen.Ident("Validators"),
		astgen.CompositeLit(astgen.SliceType(astgen.QualExpr("validator", kind)), exprs...),
	))
}

// settable reports whether the configuration may set attr. Validators only run
// on the configuration, so on any other attribute they would never do anything.
func settable(attr ir.AttributeIR) bool {
	return attr.Required || attr.Optional
}

// attributeValidatorExprs returns the calls of the validators for attr.
func attributeValidatorExprs(attr ir.AttributeIR, kind string) []ast.Expr {
	if !settable(attr) {
		return nil
	}
	exprs := valueValidatorExprs(attr.Schema, kind)
	if len(attr.AlsoRequires) > 0 {
		siblings := make([]ast.Expr, len(attr.AlsoRequires))
		for i, name := range attr.AlsoRequires {
			parent := astgen.Call(astgen.Selector(astgen.Call(astgen.QualExpr("path", "MatchRelative")), "AtParent"))
			siblings[i] = astgen.Call(astgen.Selector(parent, "AtName"), astgen.Lit(name))
		}
		exprs = append(exprs, astgen.Call(astgen.QualExpr(validatorPackages[kind], "AlsoRequires"), siblings...))
	}
	return exprs
}

// WithSettableRequirements returns attrs, the attributes of one object, where
// AlsoRequires only names attributes that the configuration may set. Nobody
// could satisfy a requirement to set any other one.
func WithSettableRequirements(attrs []ir.AttributeIR) []ir.AttributeIR {
	byName := make(map[string]bool, len(attrs))
	for _, attr := range attrs {
		byName[attr.Name] = settable(attr)
	}
	out := make([]ir.AttributeIR, len(attrs))
	for i, attr := range attrs {
		var names []string
		for _, name := range attr.AlsoRequires {
			if byName[name] {
				names = append(names, name)
			}
		}
		attr.AlsoRequires = names
		out[i] = attr
	}
	return out
}

// valueValidatorExprs returns the calls of the validators of the given kind
// that check a value of schema s.
func valueValidatorExprs(s ir.SchemaIR, kind string) []ast.Expr {
	switch kind {
	case "String":
		return stringValidatorExprs(s)
	case "Int64":
		return int64ValidatorExprs(s)
	case "Float64":
		return float64ValidatorExprs(s)
	case "Bool":
		return boolValidatorExprs(s)
	case "List", "Set", "Map":
		return collectionValidatorExprs(s, kind)
	case "Object":
		if s.VariantUnion {
			return []ast.Expr{astgen.Call(astgen.Ident("UnionVariantValidator"))}
		}
	}
	return nil
}

// allowedValues returns the values that enum and const allow, or nil if every
// value is allowed.
func allowedValues(s ir.SchemaIR) []any {
	if s.Const != nil {
		return []any{*s.Const}
	}
	return s.EnumValues
}

// forbiddenValues returns the values that "not" forbids.
func forbiddenValues(s ir.SchemaIR) []any {
	if s.Not == nil {
		return nil
	}
	return allowedValues(*s.Not)
}

// literals renders values as Go literals. Values of another type than the
// attribute cannot occur in a configuration and are left out.
func literals(values []any, render func(any) (ast.Expr, bool)) []ast.Expr {
	var out []ast.Expr
	for _, v := range values {
		if expr, ok := render(v); ok {
			out = append(out, expr)
		}
	}
	return out
}

// oneOfExprs returns the calls of the functions oneOf and noneOf for the values
// that s allows and forbids.
func oneOfExprs(s ir.SchemaIR, oneOf, noneOf ast.Expr, render func(any) (ast.Expr, bool)) []ast.Expr {
	var exprs []ast.Expr
	if args := literals(allowedValues(s), render); len(args) > 0 {
		exprs = append(exprs, astgen.Call(oneOf, args...))
	}
	if args := literals(forbiddenValues(s), render); len(args) > 0 {
		exprs = append(exprs, astgen.Call(noneOf, args...))
	}
	return exprs
}

// rangeExprs returns the call of one of three functions of the package pkg: the
// one with both limits, the one with a lower limit, or the one with an upper
// limit. A nil limit is absent.
func rangeExprs(pkg, between, atLeast, atMost string, lower, upper ast.Expr) []ast.Expr {
	switch {
	case lower != nil && upper != nil:
		return []ast.Expr{astgen.Call(astgen.QualExpr(pkg, between), lower, upper)}
	case lower != nil:
		return []ast.Expr{astgen.Call(astgen.QualExpr(pkg, atLeast), lower)}
	case upper != nil:
		return []ast.Expr{astgen.Call(astgen.QualExpr(pkg, atMost), upper)}
	}
	return nil
}

func sizeLit(n *int) ast.Expr {
	if n == nil {
		return nil
	}
	return astgen.IntLit(*n)
}

func int64Lit(n *int64) ast.Expr {
	if n == nil {
		return nil
	}
	return astgen.BasicLit(token.INT, strconv.FormatInt(*n, 10))
}

// stringValidatorExprs checks enum, const, not, pattern and the length, which
// JSON Schema counts in characters and not in bytes. The transformer leaves
// out patterns that Go cannot compile, so one that arrives here anyway is a
// defect that must not become a panic of the generated provider.
func stringValidatorExprs(s ir.SchemaIR) []ast.Expr {
	const pkg = "stringvalidator"
	exprs := oneOfExprs(s, astgen.QualExpr(pkg, "OneOf"), astgen.QualExpr(pkg, "NoneOf"), func(v any) (ast.Expr, bool) {
		text, ok := v.(string)
		return astgen.Lit(text), ok
	})
	exprs = append(exprs, rangeExprs(pkg, "UTF8LengthBetween", "UTF8LengthAtLeast", "UTF8LengthAtMost",
		sizeLit(s.MinLength), sizeLit(s.MaxLength))...)
	if s.Pattern != "" {
		if _, err := regexp.Compile(s.Pattern); err != nil {
			panic(constraintError(fmt.Sprintf("invalid pattern %q: %v", s.Pattern, err)))
		}
		exprs = append(exprs, astgen.Call(
			astgen.QualExpr(pkg, "RegexMatches"),
			astgen.Call(astgen.QualExpr("regexp", "MustCompile"), astgen.Lit(s.Pattern)),
			astgen.Lit(fmt.Sprintf("value must match pattern %q", s.Pattern)),
		))
	}
	return exprs
}

// int64ValidatorExprs checks enum, const, not, all bounds and multipleOf. The
// bounds arrive as the exact numbers of the specification and are turned into
// the equivalent range of int64 values.
func int64ValidatorExprs(s ir.SchemaIR) []ast.Expr {
	const pkg = "int64validator"
	exprs := oneOfExprs(s, astgen.QualExpr(pkg, "OneOf"), astgen.QualExpr(pkg, "NoneOf"), func(v any) (ast.Expr, bool) {
		n, ok := ir.IntegralValue(v)
		return int64Lit(&n), ok
	})
	if limits := s.IntegerRange(); !limits.Empty {
		exprs = append(exprs, rangeExprs(pkg, "Between", "AtLeast", "AtMost", int64Lit(limits.Min), int64Lit(limits.Max))...)
	}
	if factor := s.IntegerMultipleOf(); factor > 1 {
		exprs = append(exprs, astgen.Call(astgen.Ident("Int64MultipleOfValidator"), int64Lit(&factor)))
	}
	return exprs
}

// float64ValidatorExprs checks enum, const, not, all bounds and multipleOf. The
// library compares the members of an enum with the configured number at its
// full precision, in which 0.1 does not equal the nearest float64, so these use
// validators that compare float64 values.
func float64ValidatorExprs(s ir.SchemaIR) []ast.Expr {
	exprs := oneOfExprs(s, astgen.Ident("Float64OneOfValidator"), astgen.Ident("Float64NoneOfValidator"), func(v any) (ast.Expr, bool) {
		f, ok := ir.FloatValue(v)
		return astgen.FloatLit(f), ok && isFiniteFloat(f)
	})
	bound := func(n *json.Number) ast.Expr {
		f, ok := ir.FiniteFloat(n)
		switch {
		case !ok:
			return nil
		case f == math.Trunc(f) && math.Abs(f) < 1<<53:
			return astgen.BasicLit(token.INT, strconv.FormatInt(int64(f), 10))
		}
		return astgen.FloatLit(f)
	}
	for _, limit := range []struct {
		n        *json.Number
		function string
	}{
		{s.ExclusiveMinimum, "Float64ExclusiveMinimumValidator"},
		{s.ExclusiveMaximum, "Float64ExclusiveMaximumValidator"},
		{s.MultipleOf, "Float64MultipleOfValidator"},
	} {
		if f, ok := ir.FiniteFloat(limit.n); ok && (limit.n != s.MultipleOf || f > 0) {
			exprs = append(exprs, astgen.Call(astgen.Ident(limit.function), astgen.FloatLit(f)))
		}
	}
	return append(exprs, rangeExprs("float64validator", "Between", "AtLeast", "AtMost", bound(s.Minimum), bound(s.Maximum))...)
}

// boolValidatorExprs checks that the value is the only one that enum, const and
// not leave. If they leave both, there is nothing to check.
func boolValidatorExprs(s ir.SchemaIR) []ast.Expr {
	left := map[bool]bool{}
	for _, v := range allowedValues(s) {
		if b, ok := v.(bool); ok {
			left[b] = true
		}
	}
	if len(left) == 0 {
		left = map[bool]bool{true: true, false: true}
	}
	for _, v := range forbiddenValues(s) {
		if b, ok := v.(bool); ok {
			delete(left, b)
		}
	}
	if len(left) != 1 {
		return nil
	}
	return []ast.Expr{astgen.Call(astgen.QualExpr("boolvalidator", "Equals"), astgen.BoolLit(left[true]))}
}

// elementValidators maps the kind of the elements of a collection to the
// library function that applies validators to each element. There is none for
// booleans. Nested objects check their elements themselves.
var elementValidators = map[string]string{
	"String":  "ValueStringsAre",
	"Int64":   "ValueInt64sAre",
	"Float64": "ValueFloat64sAre",
	"List":    "ValueListsAre",
	"Set":     "ValueSetsAre",
	"Map":     "ValueMapsAre",
}

// collectionValidatorExprs checks the number of elements, each element, and
// the keys of a map.
func collectionValidatorExprs(s ir.SchemaIR, kind string) []ast.Expr {
	pkg := validatorPackages[kind]
	smallest, largest := s.MinItems, s.MaxItems
	if kind == "Map" {
		smallest, largest = s.MinProperties, s.MaxProperties
	}
	exprs := rangeExprs(pkg, "SizeBetween", "SizeAtLeast", "SizeAtMost", sizeLit(smallest), sizeLit(largest))
	if kind == "Map" && s.PropertyNames != nil {
		if keys := stringValidatorExprs(*s.PropertyNames); len(keys) > 0 {
			exprs = append(exprs, astgen.Call(astgen.QualExpr(pkg, "KeysAre"), keys...))
		}
	}
	if s.Collection == nil {
		return exprs
	}
	elementKind := ValidatorKind(s.Collection.ElementType)
	if function := elementValidators[elementKind]; function != "" {
		if elements := valueValidatorExprs(s.Collection.ElementType, elementKind); len(elements) > 0 {
			exprs = append(exprs, astgen.Call(astgen.QualExpr(pkg, function), elements...))
		}
	}
	return exprs
}

// ValidatorKind returns the validator interface of an attribute with schema s,
// which is "Dynamic" for everything that renders as a DynamicAttribute.
func ValidatorKind(s ir.SchemaIR) string {
	if IsDynamicAttribute(s) {
		return "Dynamic"
	}
	if s.Collection != nil {
		return map[ir.CollectionKind]string{ir.List: "List", ir.Set: "Set", ir.Map: "Map"}[s.Collection.Kind]
	}
	switch s.Type {
	case ir.TypeString:
		return "String"
	case ir.TypeInt:
		return "Int64"
	case ir.TypeFloat:
		return "Float64"
	case ir.TypeBool:
		return "Bool"
	}
	if s.Union != nil && MergedDiscriminatedUnion(s) == nil {
		return "Dynamic"
	}
	return "Object"
}

// UsedSchemaImports returns the import paths and aliases of the packages that
// the validators and element types in rendered schema expressions refer to,
// sorted by path.
// Like UsedPlanModifierImports it looks at what was rendered, so that a file
// never imports a package that it does not use.
func UsedSchemaImports(exprs []ast.Expr) [][2]string {
	used := map[string]string{}
	for _, expr := range exprs {
		ast.Inspect(expr, func(n ast.Node) bool {
			selector, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := selector.X.(*ast.Ident)
			switch {
			case !ok:
			case pkg.Name == "validator":
				used["github.com/hashicorp/terraform-plugin-framework/schema/validator"] = pkg.Name
			case pkg.Name == "attr" || pkg.Name == "types":
				used["github.com/hashicorp/terraform-plugin-framework/"+pkg.Name] = pkg.Name
			case pkg.Name == "path":
				used["github.com/hashicorp/terraform-plugin-framework/path"] = pkg.Name
			case pkg.Name == "regexp":
				used["regexp"] = pkg.Name
			case strings.HasSuffix(pkg.Name, "validator"):
				used["github.com/hashicorp/terraform-plugin-framework-validators/"+pkg.Name] = pkg.Name
			}
			return true
		})
	}
	imports := make([][2]string, 0, len(used))
	for path, alias := range used {
		imports = append(imports, [2]string{path, alias})
	}
	sort.Slice(imports, func(i, j int) bool { return imports[i][0] < imports[j][0] })
	return imports
}
