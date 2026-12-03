package transformer

import (
	"encoding/json"

	"github.com/signalbreak-labs/eidos/pkg/parser"
)

// SchemaSpec is a minimal normalized OpenAPI schema used by the transformer when
// the parser/normalizer packages are not yet available. It carries enough
// information to decide the Terraform Plugin Framework attribute type.
//
// The previous TypeMapping/FrameworkType/GoModelType cluster (MapSchemaType,
// mapArrayType, mapObjectType, MapPrimitiveType, ApplyNullable, and the
// mapStringFormat/mapIntegerFormat/mapNumberFormat helpers) lived here as a
// parallel type-mapping surface that no production caller reached — only its own
// tests. The live type mapping is schemaIRFromSpecRecursive / schemaIRFromSpec
// (resource_schema.go, action.go), which already covers arrays, objects, maps,
// nullable, and uniqueItems→Set, so the parallel surface was removed as dead
// code rather than maintained as a correct-if-wired guarantee.
type SchemaSpec struct {
	Type string
	// Types holds all types except null if the schema allows several.
	Types []string
	// Description is the OpenAPI `description` of the schema (or of the property
	// this schema is the value of). It is carried through conversion so
	// attribute construction can set ir.AttributeIR.Description, which the
	// generators already render as the framework MarkdownDescription and as the
	// docs attribute blurb.
	Description string
	Format      string
	Nullable    bool
	UniqueItems bool
	WriteOnly   bool
	// ReadOnly is the OpenAPI `readOnly` flag. A readOnly property may appear
	// in responses but is not a practitioner input, even when the spec also
	// lists it on the request body (issue #40).
	ReadOnly bool
	// ForceNew is the `x-terraform-force-new: true` schema extension: a change
	// to the property forces resource replacement (RequiresReplace). It is
	// honored at the exact property it is declared on, so a nested property
	// can be marked without touching a same-named top-level attribute.
	ForceNew bool
	// Example is the first of the examples, if it is a scalar value.
	Example any
	// Deprecated is the `deprecated` flag.
	Deprecated bool
	// Sensitive is the `x-terraform-sensitive: true` schema extension, which
	// marks a secret whose name does not give it away.
	Sensitive bool
	// NotSensitive is `x-terraform-sensitive: false`: the value is not a
	// secret, whatever the name of its property says.
	NotSensitive bool
	// RecursionCut marks the point where a recursive schema was cut after
	// SchemaOptions.MaxRecursionDepth expansions (or an array/map of such a
	// point). The IR builders leave a property with this flag out of the
	// schema: an empty placeholder would render as Dynamic, which the plugin
	// framework rejects inside a collection and so degraded the whole
	// enclosing list.
	RecursionCut bool
	// CutAlternatives marks a oneOf/anyOf from which alternatives that
	// recurse past MaxRecursionDepth were left out. The others stay a union,
	// even if only one is left, so that the attribute has the same type at
	// every level of the recursion.
	CutAlternatives      bool
	Required             []string
	Items                *SchemaSpec
	Properties           map[string]SchemaSpec
	AdditionalProperties *SchemaSpec

	// OneOf/AnyOf carry union composition captured during conversion so the IR
	// can represent the union (SchemaIR.Union) instead of dropping it with
	// a warning. Top-level occurrences (the response/request root schema) are
	// wired through to generation; nested occurrences are also captured (they
	// render as Dynamic attributes) and still emit a fail-loud warning.
	// RefName records the schema name a $ref resolved to (e.g. "Pet"), used to
	// name union variants and wrapper attributes. Discriminator carries the
	// OpenAPI discriminator declared alongside a oneOf.
	OneOf         []SchemaSpec
	AnyOf         []SchemaSpec
	RefName       string
	Discriminator *DiscriminatorSpec

	// Location is where the specification declares the schema.
	Location parser.SourceLocation

	// dynamic reports that some value inside can have any type. finishSchema
	// sets it.
	dynamic bool

	// The constraints become the fields of the same names in ir.SchemaIR, and
	// from there validators of the generated provider. A nil pointer is
	// an absent constraint. Numbers are the exact literals of the
	// specification. finishSchema leaves only constraints that a validator can
	// check.
	Enum             []any
	Const            *any
	Pattern          string
	MinLength        *int
	MaxLength        *int
	Minimum          *json.Number
	Maximum          *json.Number
	ExclusiveMinimum *json.Number
	ExclusiveMaximum *json.Number
	MultipleOf       *json.Number
	MinItems         *int
	MaxItems         *int
	// Not holds the values that "not" excludes with an enum or a const.
	Not []any

	// Constraints of objects.
	MinProperties     *int
	MaxProperties     *int
	PropertyNames     *SchemaSpec
	PatternProperties map[string]SchemaSpec
	DependentRequired map[string][]string
	// ClosedProperties is additionalProperties: false.
	ClosedProperties bool
}

// DiscriminatorSpec carries an OpenAPI discriminator object: the property
// whose value selects the concrete variant, plus the optional value→schema
// mapping.
type DiscriminatorSpec struct {
	PropertyName string
	Mapping      map[string]string
}
