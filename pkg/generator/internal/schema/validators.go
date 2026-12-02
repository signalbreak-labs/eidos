package schema

import (
	"errors"
	"go/ast"
	"go/token"
	"math"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/generator/astgen"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// numberValidator describes a validator for numbers that the library does not
// have.
type numberValidator struct {
	name    string // the constructor
	kind    string // Float64 or Int64
	param   string // the only parameter of the constructor
	list    bool   // whether param is variadic
	comment string
	rule    string // the description, with a %v for param
	imports []string
	// fails returns the condition, on the variable value, for an invalid value.
	fails func(value, param ast.Expr) ast.Expr
}

var numberValidators = []numberValidator{
	{
		name: "Float64ExclusiveMinimumValidator", kind: "Float64", param: "min",
		comment: "validates that a float64 value is strictly greater than min.",
		rule:    "value must be greater than %v",
		fails:   func(value, param ast.Expr) ast.Expr { return astgen.Binary(value, token.LEQ, param) },
	},
	{
		name: "Float64ExclusiveMaximumValidator", kind: "Float64", param: "max",
		comment: "validates that a float64 value is strictly less than max.",
		rule:    "value must be less than %v",
		fails:   func(value, param ast.Expr) ast.Expr { return astgen.Binary(value, token.GEQ, param) },
	},
	{
		name: "Float64MultipleOfValidator", kind: "Float64", param: "factor",
		comment: "validates that a float64 value is a multiple of factor.",
		rule:    "value must be a multiple of %v",
		imports: []string{"math/big", "strconv"},
		fails: func(value, param ast.Expr) ast.Expr {
			return astgen.Unary(token.NOT, astgen.Call(astgen.Ident("isMultipleOf"), value, param))
		},
	},
	{
		name: "Float64OneOfValidator", kind: "Float64", param: "values", list: true,
		comment: "validates that a float64 value is one of values.",
		rule:    "value must be one of %v",
		imports: []string{"slices"},
		fails: func(value, param ast.Expr) ast.Expr {
			return astgen.Unary(token.NOT, astgen.Call(astgen.QualExpr("slices", "Contains"), param, value))
		},
	},
	{
		name: "Float64NoneOfValidator", kind: "Float64", param: "values", list: true,
		comment: "validates that a float64 value is none of values.",
		rule:    "value must be none of %v",
		imports: []string{"slices"},
		fails: func(value, param ast.Expr) ast.Expr {
			return astgen.Call(astgen.QualExpr("slices", "Contains"), param, value)
		},
	},
	{
		name: "Int64MultipleOfValidator", kind: "Int64", param: "factor",
		comment: "validates that an int64 value is a multiple of factor.",
		rule:    "value must be a multiple of %v",
		fails: func(value, param ast.Expr) ast.Expr {
			return astgen.NotEqual(astgen.Binary(value, token.REM, param), astgen.IntLit(0))
		},
	},
}

// GenerateValidatorsFile builds the *ast.File for internal/provider/validators.go,
// which holds the validators that the rendered schemas use. It returns nil when
// they use none.
func GenerateValidatorsFile(pir ir.ProviderIR) *ast.File {
	used := usedValidators(pir)
	if len(used) == 0 {
		return nil
	}
	f := astgen.NewFile("provider")
	for _, v := range numberValidators {
		if used[v.name] {
			generateNumberValidator(f, v)
		}
	}
	if used["Float64MultipleOfValidator"] {
		generateIsMultipleOf(f)
	}
	if used["DiscriminatorValidator"] {
		generateDiscriminatorValidator(f)
	}
	if used["UnionVariantValidator"] {
		generateUnionVariantValidator(f)
	}
	return f.AST()
}

// usedValidators returns the names of the validators of this package that the
// rendered schemas refer to. Only managed resources and the provider
// configuration have validators for individual values; the other schemas only
// check discriminators.
func usedValidators(pir ir.ProviderIR) map[string]bool {
	used := map[string]bool{}
	addObjectValidators(pir.ConfigSchema, used)
	for _, r := range pir.Resources {
		addObjectValidators(r.Schema, used)
	}
	others := make([]ir.ObjectSchemaIR, 0, len(pir.DataSources)+len(pir.Actions)+2*len(pir.EphemeralResources)+len(pir.ListResources))
	for _, ds := range pir.DataSources {
		others = append(others, ds.Schema)
	}
	for _, a := range pir.Actions {
		others = append(others, a.ConfigSchema)
	}
	for _, er := range pir.EphemeralResources {
		others = append(others, er.ConfigSchema, er.ResultSchema)
	}
	for _, lr := range pir.ListResources {
		others = append(others, lr.ConfigSchema)
	}
	for _, s := range others {
		if ObjectSchemaHasDiscriminatedUnion(s) {
			used["DiscriminatorValidator"] = true
		}
	}
	return used
}

func addObjectValidators(s ir.ObjectSchemaIR, used map[string]bool) {
	for _, attr := range s.Attributes {
		addAttributeValidators(attr, used)
	}
	for _, block := range s.Blocks {
		addObjectValidators(block.Schema, used)
	}
}

func addAttributeValidators(attr ir.AttributeIR, used map[string]bool) {
	s := attr.Schema
	exprs := attributeValidatorExprs(attr, ValidatorKind(s))
	if merged := MergedDiscriminatedUnion(s); merged != nil {
		used["DiscriminatorValidator"] = true
		s = *merged
	}
	if s.Collection != nil && !IsDynamicAttribute(s) {
		s = s.Collection.ElementType
		if settable(attr) {
			exprs = append(exprs, valueValidatorExprs(s, "Object")...)
		}
	}
	for _, expr := range exprs {
		ast.Inspect(expr, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				if function, ok := call.Fun.(*ast.Ident); ok && strings.HasSuffix(function.Name, "Validator") {
					used[function.Name] = true
				}
			}
			return true
		})
	}
	addObjectValidators(ir.ObjectSchemaIR{Attributes: s.Attributes, Blocks: s.Blocks}, used)
}

// generateNumberValidator emits the type, the constructor and the methods of v.
func generateNumberValidator(f *astgen.File, v numberValidator) {
	f.AddImports("context", "fmt")
	f.AddImports(v.imports...)
	f.AddImport("github.com/hashicorp/terraform-plugin-framework/schema/validator", "validator")

	typeName := strings.ToLower(v.name[:1]) + v.name[1:]
	recv := astgen.Ident(typeName)
	goType := astgen.Ident(strings.ToLower(v.kind))
	fieldType, paramType := ast.Expr(goType), ast.Expr(goType)
	if v.list {
		fieldType, paramType = astgen.SliceType(goType), astgen.Ellipsis(goType)
	}
	param := astgen.Selector(astgen.Ident("v"), v.param)
	configValue := astgen.Selector(astgen.Ident("req"), "ConfigValue")

	f.AddComment(typeName + " " + v.comment)
	f.AddDecl(astgen.TypeDecl(typeName, astgen.StructType(astgen.Field(v.param, fieldType, ""))))

	f.AddDecl(astgen.FuncDeclFull(v.name,
		astgen.Params(astgen.Field(v.param, paramType, "")),
		astgen.Params(astgen.Field("", astgen.QualExpr("validator", v.kind), "")),
		astgen.Block(astgen.Return(astgen.CompositeLit(recv, astgen.KeyValue(v.param, astgen.Ident(v.param))))),
	))

	f.AddDecl(astgen.MethodDecl("Description", "v", recv,
		astgen.Params(astgen.Field("_", astgen.QualExpr("context", "Context"), "")),
		astgen.Params(astgen.Field("", astgen.Ident("string"), "")),
		astgen.Block(astgen.Return(astgen.Call(astgen.QualExpr("fmt", "Sprintf"), astgen.Lit(v.rule), param))),
	))

	f.AddDecl(astgen.MethodDecl("MarkdownDescription", "v", recv,
		astgen.Params(astgen.Field("ctx", astgen.QualExpr("context", "Context"), "")),
		astgen.Params(astgen.Field("", astgen.Ident("string"), "")),
		astgen.Block(astgen.Return(astgen.Call(astgen.Selector(astgen.Ident("v"), "Description"), astgen.Ident("ctx")))),
	))

	f.AddDecl(astgen.MethodDecl("Validate"+v.kind, "v", recv,
		astgen.Params(
			astgen.Field("ctx", astgen.QualExpr("context", "Context"), ""),
			astgen.Field("req", astgen.QualExpr("validator", v.kind+"Request"), ""),
			astgen.Field("resp", astgen.StarExpr(astgen.QualExpr("validator", v.kind+"Response")), ""),
		),
		astgen.Params(),
		astgen.Block(
			astgen.If(
				astgen.Binary(
					astgen.Call(astgen.Selector(configValue, "IsNull")),
					token.LOR,
					astgen.Call(astgen.Selector(configValue, "IsUnknown")),
				),
				astgen.Return(),
			),
			astgen.AssignSingle(astgen.Ident("value"), astgen.Call(astgen.Selector(configValue, "Value"+v.kind))),
			astgen.If(v.fails(astgen.Ident("value"), param),
				astgen.ExprStmt(astgen.Call(
					astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Diagnostics"), "AddAttributeError"),
					astgen.Selector(astgen.Ident("req"), "Path"),
					astgen.Lit("Invalid Value"),
					astgen.Call(astgen.QualExpr("fmt", "Sprintf"), astgen.Lit(v.rule+", got %v"), param, astgen.Ident("value")),
				)),
			),
		),
	))
}

// generateIsMultipleOf emits the check of Float64MultipleOfValidator. It
// compares the decimal numbers that were written: 0.3 is a multiple of 0.1, but
// the nearest float64 of 0.3 is not one of the nearest float64 of 0.1. No
// tolerance is right for small, large and negative numbers alike.
func generateIsMultipleOf(f *astgen.File) {
	rat := astgen.Call(astgen.Ident("new"), astgen.QualExpr("big", "Rat"))
	decimal := func(name string) ast.Expr { return astgen.Call(astgen.Ident("decimal"), astgen.Ident(name)) }
	f.AddComment("isMultipleOf reports whether value is a multiple of factor, where both stand for the shortest decimal number that they are the nearest float64 of.")
	f.AddDecl(astgen.FuncDeclFull("isMultipleOf",
		astgen.Params(
			astgen.Field("value", astgen.Ident("float64"), ""),
			astgen.Field("factor", astgen.Ident("float64"), ""),
		),
		astgen.Params(astgen.Field("", astgen.Ident("bool"), "")),
		astgen.Block(
			astgen.AssignSingle(astgen.Ident("decimal"), astgen.FuncLit(
				astgen.FuncType(
					astgen.Params(astgen.Field("f", astgen.Ident("float64"), "")),
					astgen.Results(astgen.Field("", astgen.StarExpr(astgen.QualExpr("big", "Rat")), "")),
				),
				astgen.Block(
					astgen.Assign(
						[]ast.Expr{astgen.Ident("r"), astgen.Ident("_")},
						[]ast.Expr{astgen.Call(astgen.Selector(rat, "SetString"), astgen.Call(
							astgen.QualExpr("strconv", "FormatFloat"),
							astgen.Ident("f"), astgen.BasicLit(token.CHAR, "'g'"), astgen.IntLit(-1), astgen.IntLit(64),
						))},
					),
					astgen.Return(astgen.Ident("r")),
				),
			)),
			astgen.Return(astgen.Call(astgen.Selector(
				astgen.Call(astgen.Selector(rat, "Quo"), decimal("value"), decimal("factor")), "IsInt",
			))),
		),
	))
}

// generateUnionVariantValidator emits UnionVariantValidator, attached to a
// VariantUnion object (a nested oneOf/anyOf rendered as one attribute per
// alternative): exactly one alternative must be set. Unknown alternatives
// defer the check to apply time, when every value is known.
func generateUnionVariantValidator(f *astgen.File) {
	f.AddImport("context", "")
	f.AddImport("fmt", "")
	f.AddImport("github.com/hashicorp/terraform-plugin-framework/schema/validator", "validator")

	recv := astgen.Ident("unionVariantValidator")
	f.AddComment("unionVariantValidator validates that exactly one alternative of a oneOf/anyOf value is set.")
	f.AddDecl(astgen.TypeDecl("unionVariantValidator", astgen.StructType()))

	f.AddComment("UnionVariantValidator returns a validator requiring exactly one alternative of a oneOf/anyOf value to be set.")
	f.AddDecl(astgen.FuncDeclFull("UnionVariantValidator",
		astgen.Params(),
		astgen.Params(astgen.Field("", astgen.QualExpr("validator", "Object"), "")),
		astgen.Block(astgen.Return(astgen.CompositeLit(astgen.Ident("unionVariantValidator")))),
	))

	f.AddDecl(astgen.MethodDecl("Description", "v", recv,
		astgen.Params(astgen.Field("_", astgen.QualExpr("context", "Context"), "")),
		astgen.Params(astgen.Field("", astgen.Ident("string"), "")),
		astgen.Block(astgen.Return(astgen.Lit("exactly one alternative must be set"))),
	))

	f.AddDecl(astgen.MethodDecl("MarkdownDescription", "v", recv,
		astgen.Params(astgen.Field("ctx", astgen.QualExpr("context", "Context"), "")),
		astgen.Params(astgen.Field("", astgen.Ident("string"), "")),
		astgen.Block(astgen.Return(astgen.Call(astgen.Selector(astgen.Ident("v"), "Description"), astgen.Ident("ctx")))),
	))

	configValue := astgen.Selector(astgen.Ident("req"), "ConfigValue")
	f.AddDecl(astgen.MethodDecl("ValidateObject", "v", recv,
		astgen.Params(
			astgen.Field("_", astgen.QualExpr("context", "Context"), ""),
			astgen.Field("req", astgen.QualExpr("validator", "ObjectRequest"), ""),
			astgen.Field("resp", astgen.StarExpr(astgen.QualExpr("validator", "ObjectResponse")), ""),
		),
		astgen.Params(),
		astgen.Block(
			astgen.If(
				astgen.Binary(
					astgen.Call(astgen.Selector(configValue, "IsNull")),
					token.LOR,
					astgen.Call(astgen.Selector(configValue, "IsUnknown")),
				),
				astgen.Return(),
			),
			astgen.AssignSingle(astgen.Ident("set"), astgen.IntLit(0)),
			astgen.RangeStmt(astgen.Ident("_"), astgen.Ident("value"), token.DEFINE,
				astgen.Call(astgen.Selector(configValue, "Attributes")),
				astgen.Block(
					astgen.If(astgen.Call(astgen.Selector(astgen.Ident("value"), "IsUnknown")), astgen.Return()),
					astgen.If(
						astgen.Unary(token.NOT, astgen.Call(astgen.Selector(astgen.Ident("value"), "IsNull"))),
						astgen.Inc(astgen.Ident("set")),
					),
				),
			),
			astgen.If(
				astgen.NotEqual(astgen.Ident("set"), astgen.IntLit(1)),
				astgen.ExprStmt(astgen.Call(
					astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Diagnostics"), "AddAttributeError"),
					astgen.Selector(astgen.Ident("req"), "Path"),
					astgen.Lit("Invalid Union Value"),
					astgen.Call(
						astgen.QualExpr("fmt", "Sprintf"),
						astgen.Lit("Exactly one alternative must be set; %d are set."),
						astgen.Ident("set"),
					),
				)),
			),
		),
	))
}

// generateDiscriminatorValidator emits a custom object validator that checks
// the discriminator property value against a set of allowed variant keys.
func generateDiscriminatorValidator(f *astgen.File) {
	f.AddImport("context", "")
	f.AddImport("fmt", "")
	f.AddImport("strings", "")
	f.AddImport("github.com/hashicorp/terraform-plugin-framework/schema/validator", "validator")
	f.AddImport("github.com/hashicorp/terraform-plugin-framework/types", "types")

	f.AddComment("discriminatorValidator validates that an object's discriminator property matches one of the allowed variant keys.")
	f.AddDecl(astgen.TypeDecl("discriminatorValidator", astgen.StructType(
		astgen.Field("propertyName", astgen.Ident("string"), ""),
		astgen.Field("allowed", astgen.SliceType(astgen.Ident("string")), ""),
	)))

	f.AddDecl(astgen.FuncDeclFull("DiscriminatorValidator",
		astgen.Params(
			astgen.Field("propertyName", astgen.Ident("string"), ""),
			astgen.Field("allowed", astgen.Ellipsis(astgen.Ident("string")), ""),
		),
		astgen.Params(astgen.Field("", astgen.QualExpr("validator", "Object"), "")),
		astgen.Block(astgen.Return(astgen.CompositeLit(astgen.Ident("discriminatorValidator"),
			astgen.KeyValue("propertyName", astgen.Ident("propertyName")),
			astgen.KeyValue("allowed", astgen.Ident("allowed")),
		))),
	))

	f.AddDecl(astgen.MethodDecl("Description", "v", astgen.Ident("discriminatorValidator"),
		astgen.Params(astgen.Field("_", astgen.QualExpr("context", "Context"), "")),
		astgen.Params(astgen.Field("", astgen.Ident("string"), "")),
		astgen.Block(astgen.Return(astgen.Call(
			astgen.QualExpr("fmt", "Sprintf"),
			astgen.Lit("discriminator property %q must be one of [%s]"),
			astgen.Selector(astgen.Ident("v"), "propertyName"),
			astgen.Call(
				astgen.QualExpr("strings", "Join"),
				astgen.Selector(astgen.Ident("v"), "allowed"),
				astgen.Lit(", "),
			),
		))),
	))

	f.AddDecl(astgen.MethodDecl("MarkdownDescription", "v", astgen.Ident("discriminatorValidator"),
		astgen.Params(astgen.Field("ctx", astgen.QualExpr("context", "Context"), "")),
		astgen.Params(astgen.Field("", astgen.Ident("string"), "")),
		astgen.Block(astgen.Return(astgen.Call(
			astgen.Selector(astgen.Ident("v"), "Description"),
			astgen.Ident("ctx"),
		))),
	))

	f.AddDecl(astgen.MethodDecl("ValidateObject", "v", astgen.Ident("discriminatorValidator"),
		astgen.Params(
			astgen.Field("ctx", astgen.QualExpr("context", "Context"), ""),
			astgen.Field("req", astgen.QualExpr("validator", "ObjectRequest"), ""),
			astgen.Field("resp", astgen.StarExpr(astgen.QualExpr("validator", "ObjectResponse")), ""),
		),
		astgen.Params(),
		astgen.Block(
			astgen.If(
				astgen.Binary(
					astgen.Call(astgen.Selector(astgen.Selector(astgen.Ident("req"), "ConfigValue"), "IsNull")),
					token.LOR,
					astgen.Call(astgen.Selector(astgen.Selector(astgen.Ident("req"), "ConfigValue"), "IsUnknown")),
				),
				astgen.Return(),
			),
			astgen.Assign(
				[]ast.Expr{astgen.Ident("attr"), astgen.Ident("ok")},
				[]ast.Expr{astgen.IndexExpr(
					astgen.Call(astgen.Selector(astgen.Selector(astgen.Ident("req"), "ConfigValue"), "Attributes")),
					astgen.Selector(astgen.Ident("v"), "propertyName"),
				)},
			),
			astgen.If(
				astgen.Unary(token.NOT, astgen.Ident("ok")),
				astgen.Block(
					astgen.ExprStmt(astgen.Call(
						astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Diagnostics"), "AddAttributeError"),
						astgen.Call(astgen.Selector(astgen.Selector(astgen.Ident("req"), "Path"), "AtName"), astgen.Selector(astgen.Ident("v"), "propertyName")),
						astgen.Lit("Missing Discriminator"),
						astgen.Call(
							astgen.QualExpr("fmt", "Sprintf"),
							astgen.Lit("discriminator property %q is required"),
							astgen.Selector(astgen.Ident("v"), "propertyName"),
						),
					)),
					astgen.Return(),
				),
			),
			astgen.If(
				astgen.Binary(
					astgen.Call(astgen.Selector(astgen.Ident("attr"), "IsNull")),
					token.LOR,
					astgen.Call(astgen.Selector(astgen.Ident("attr"), "IsUnknown")),
				),
				astgen.Return(),
			),
			astgen.Assign(
				[]ast.Expr{astgen.Ident("str"), astgen.Ident("ok")},
				[]ast.Expr{astgen.TypeAssertExpr(astgen.Ident("attr"), astgen.QualExpr("types", "String"))},
			),
			astgen.If(
				astgen.Unary(token.NOT, astgen.Ident("ok")),
				astgen.Block(
					astgen.ExprStmt(astgen.Call(
						astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Diagnostics"), "AddAttributeError"),
						astgen.Call(astgen.Selector(astgen.Selector(astgen.Ident("req"), "Path"), "AtName"), astgen.Selector(astgen.Ident("v"), "propertyName")),
						astgen.Lit("Invalid Discriminator"),
						astgen.Lit("discriminator value must be a string"),
					)),
					astgen.Return(),
				),
			),
			astgen.AssignSingle(
				astgen.Ident("value"),
				astgen.Call(astgen.Selector(astgen.Ident("str"), "ValueString")),
			),
			// When the spec declares a discriminator but provides no mapping and
			// the variant schemas are inline (no $ref names to infer from), the
			// allowed-key set is empty. An empty set means the constraint is
			// unspecified, not "reject every value": skip the membership check
			// rather than failing every config with an unverifiable error. The
			// discriminator property's presence and string type are still enforced
			// above. (Seen on Linode payment_method.data: oneOf of inline objects
			// with discriminator propertyName "type" and no mapping.)
			astgen.If(
				astgen.Binary(
					astgen.Call(astgen.Ident("len"), astgen.Selector(astgen.Ident("v"), "allowed")),
					token.EQL,
					astgen.IntLit(0),
				),
				astgen.Return(),
			),
			astgen.RangeStmt(
				astgen.Ident("_"), astgen.Ident("allowed"), token.DEFINE,
				astgen.Selector(astgen.Ident("v"), "allowed"),
				astgen.Block(
					astgen.If(
						astgen.Binary(astgen.Ident("allowed"), token.EQL, astgen.Ident("value")),
						astgen.Return(),
					),
				),
			),
			astgen.ExprStmt(astgen.Call(
				astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Diagnostics"), "AddAttributeError"),
				astgen.Call(astgen.Selector(astgen.Selector(astgen.Ident("req"), "Path"), "AtName"), astgen.Selector(astgen.Ident("v"), "propertyName")),
				astgen.Lit("Invalid Discriminator"),
				astgen.Call(
					astgen.QualExpr("fmt", "Sprintf"),
					astgen.Lit("value %q is not one of the allowed discriminators: [%s]"),
					astgen.Ident("value"),
					astgen.Call(
						astgen.QualExpr("strings", "Join"),
						astgen.Selector(astgen.Ident("v"), "allowed"),
						astgen.Lit(", "),
					),
				),
			)),
		),
	))
}

// ErrInvalidValidatorConstraint is the error of the panics about a constraint
// that no validator can check. The transformer reports such constraints and
// leaves them out, so a panic is a defect, but the render-recovery wrappers
// still tell it apart from other ones.
var ErrInvalidValidatorConstraint = errors.New("invalid validator constraint")

// constraintError is the message of an ErrInvalidValidatorConstraint.
type constraintError string

func (e constraintError) Error() string { return string(e) }

func (e constraintError) Unwrap() error { return ErrInvalidValidatorConstraint }

// isFiniteFloat reports whether v is a finite float64 (not NaN or ±Inf).
func isFiniteFloat(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}
