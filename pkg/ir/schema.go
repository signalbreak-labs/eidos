package ir

import "encoding/json"

// ObjectSchemaIR describes the shape of an object-level schema, such as the
// schema of a resource, data source, action, or nested block. It is intentionally
// narrower than SchemaIR because it only represents object-like aggregates.
type ObjectSchemaIR struct {
	Attributes []AttributeIR `json:"attributes,omitempty"`
	Blocks     []BlockIR     `json:"blocks,omitempty"`

	// DependentRequired records JSON Schema conditional required fields at the
	// object level. It is duplicated on ObjectSchemaIR so that validators can be
	// inferred per trigger attribute when transforming attributes.
	DependentRequired map[string][]string `json:"dependent_required,omitempty"`
}

// AttributeIR is a single Terraform-plugin-framework-style attribute inside an
// object schema. It carries the attribute's own schema plus framework metadata
// like optionality, computedness, deprecation, validators, and plan modifiers.
type AttributeIR struct {
	Name string `json:"name"`
	// WireName is the original OpenAPI property/parameter name when it differs
	// from the Terraform attribute Name (which is snake_case and reserved-name
	// sanitized). Request bodies, response mapping, and query/header parameters
	// use WireName so the wire format matches the API.
	WireName string `json:"wire_name,omitempty"`
	// WirePath is the one-level API object containing this attribute when a
	// managed-resource path parameter is promoted from a nested response shape
	// (for example, metadata.name). Generated JSON conversion nests and unwraps
	// the value through this parent while Terraform keeps the path parameter as
	// a top-level attribute. Empty for ordinary attributes.
	WirePath string `json:"wire_path,omitempty"`
	// WireDirection is WireRequest or WireResponse if the attribute is only for
	// the property in requests or only for the one in responses, because these
	// have different types. It is empty for an attribute that is for both.
	WireDirection       string   `json:"wire_direction,omitempty"`
	Schema              SchemaIR `json:"schema"`
	Description         string   `json:"description,omitempty"`
	MarkdownDescription string   `json:"markdown_description,omitempty"`
	Required            bool     `json:"required,omitempty"`
	Optional            bool     `json:"optional,omitempty"`
	Computed            bool     `json:"computed,omitempty"`
	Sensitive           bool     `json:"sensitive,omitempty"`
	WriteOnly           bool     `json:"write_only,omitempty"` // writeOnly: true → not stored in state (Terraform 1.10+)
	ForceNew            bool     `json:"force_new,omitempty"`  // x-terraform-force-new / forceNew marker
	// RequestInput marks an attribute whose value the generated CRUD body
	// sends to the API: a create/update request-body property, a formData
	// field, or a path/query/header parameter fed from state. It guards the
	// computed_attributes override: making such an attribute Computed-only
	// would leave the request sending a value the practitioner can never
	// supply (e.g. a required clusterId query param), breaking create and
	// import.
	RequestInput bool `json:"request_input,omitempty"`
	// PathParam marks an attribute folded into the schema from an operation
	// path parameter (child resources: ManagedResourceSchemaWithDiagnostics
	// with childRead). It exists only so the CRUD paths can be filled from
	// state; it is not a request-body property, so the generator's JSON body
	// omits it (delete on the marshaled map) even though modelToJSONMap
	// encodes the whole model.
	PathParam bool `json:"path_param,omitempty"`
	// VersionOf names the write-only attribute of the same object whose changes
	// this attribute announces (<name>_wo_version). It only exists in
	// Terraform: Terraform cannot see that a write-only value changed, so a new
	// version is what causes the update that sends it. The API never sees it.
	VersionOf string `json:"version_of,omitempty"`
	// ReadPresence says whether the response of a managed resource's read
	// operation has the attribute's property: ReadAlways, ReadOptional, or
	// empty when the API does not describe it as part of the response. It
	// decides what it means when the property is missing.
	ReadPresence string `json:"read_presence,omitempty"`
	// NotSensitive says that the value is not a secret, whatever the name of
	// the attribute says (x-terraform-sensitive: false). Names are only a
	// hint: InferSensitiveAttributes leaves such an attribute alone.
	NotSensitive bool `json:"not_sensitive,omitempty"`
	// PathPlaceholder is the path placeholder (e.g. "id") this attribute
	// supplies when the attribute is named differently: a parent path
	// parameter with a generic name such as id belongs to the parent, so
	// /projects/{id}/members/{userId} has project_id for it, which can also be
	// a property of the member. The generator resolves a placeholder to the
	// attribute carrying it before any name match.
	PathPlaceholder string `json:"path_placeholder,omitempty"`
	// WholeBody marks an attribute whose value is a whole request or response
	// body, instead of one of the properties of an object.
	WholeBody bool `json:"whole_body,omitempty"`
	// Parameter is the name of the operation parameter that the attribute was
	// created for. It is empty for an attribute of a body property, even if a
	// parameter shares it.
	Parameter string `json:"parameter,omitempty"`
	// AlsoRequires names the attributes of the same object that must be set
	// when this one is (JSON Schema dependentRequired).
	AlsoRequires       []string         `json:"also_requires,omitempty"`
	Deprecated         bool             `json:"deprecated,omitempty"`
	DeprecationMessage string           `json:"deprecation_message,omitempty"`
	Default            *any             `json:"default,omitempty"`
	PlanModifiers      []PlanModifierIR `json:"plan_modifiers,omitempty"`
	Validators         []ValidatorIR    `json:"validators,omitempty"`
}

// The values of AttributeIR.WireDirection.
const (
	WireRequest  = "request"
	WireResponse = "response"
)

// AttributeIR.ReadPresence values.
const (
	// ReadAlways: the response schema requires the property.
	ReadAlways = "always"
	// ReadOptional: the response schema declares the property as optional.
	ReadOptional = "optional"
)

// ComputedOnly reports whether the attribute is server-populated and not
// practitioner-settable: Computed with neither Required nor Optional. An
// import ID must never target such an attribute — the practitioner cannot
// know its value before the first read.
func (a AttributeIR) ComputedOnly() bool {
	return a.Computed && !a.Required && !a.Optional
}

// BlockNestingMode describes how many block instances a Terraform block allows.
type BlockNestingMode string

const (
	// NestingSingle indicates exactly one block instance is allowed.
	NestingSingle BlockNestingMode = "single"
	// NestingList indicates zero or more ordered block instances.
	NestingList BlockNestingMode = "list"
	// NestingSet indicates zero or more unordered, unique block instances.
	NestingSet BlockNestingMode = "set"
)

// BlockIR is a Terraform-plugin-framework-style nested block. Blocks are used
// for object-like collections that require their own lifecycle or repeated
// groups of attributes, as distinct from plain attributes.
type BlockIR struct {
	Name               string           `json:"name"`
	Schema             ObjectSchemaIR   `json:"schema"`
	NestingMode        BlockNestingMode `json:"nesting_mode,omitempty"`
	MinItems           *int64           `json:"min_items,omitempty"`
	MaxItems           *int64           `json:"max_items,omitempty"`
	Description        string           `json:"description,omitempty"`
	Deprecated         bool             `json:"deprecated,omitempty"`
	DeprecationMessage string           `json:"deprecation_message,omitempty"`
}

// SchemaIR is the core IR schema node. A SchemaIR is either a primitive type,
// a collection, a union, or an object-like aggregate described by Attributes
// and Blocks.
//
// The framework flags below (Required/Optional/Computed/Sensitive/WriteOnly/
// ForceNew/Deprecated/DeprecationMessage/Default/Validators/PlanModifiers) are
// for STANDALONE schema nodes (e.g. ParamIR.Schema, function return types).
// When a SchemaIR is embedded in an AttributeIR, the AttributeIR is the single
// source of truth for those flags and the embedded SchemaIR carries only the
// shape fields (Type/Collection/Union/Attributes/Blocks/...); producers and
// consumers never read the flag copies on an embedded SchemaIR.
type SchemaIR struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Type        PrimitiveType   `json:"type,omitempty"`
	Collection  *CollectionType `json:"collection,omitempty"`
	Union       *UnionType      `json:"union,omitempty"`
	Attributes  []AttributeIR   `json:"attributes,omitempty"`
	Blocks      []BlockIR       `json:"blocks,omitempty"`
	// VariantUnion marks an object node whose Attributes are the alternatives
	// of a nested oneOf/anyOf, one Optional attribute per variant in spec
	// order. Exactly one is set; on the wire the node is the set variant's
	// value itself (not an object holding it). This gives a typed shape to a
	// union that would otherwise render as Dynamic — which the plugin
	// framework rejects inside a collection.
	VariantUnion bool `json:"variant_union,omitempty"`
	// CutAlternatives marks a VariantUnion whose spec has more alternatives,
	// which recurse past max_recursion_depth. A value of one of them is not
	// managed by Terraform: the generated provider reads it as null.
	CutAlternatives       bool                 `json:"cut_alternatives,omitempty"`
	Required              bool                 `json:"required,omitempty"`
	Optional              bool                 `json:"optional,omitempty"`
	Computed              bool                 `json:"computed,omitempty"`
	Sensitive             bool                 `json:"sensitive,omitempty"`
	WriteOnly             bool                 `json:"write_only,omitempty"` // writeOnly: true → not stored in state (Terraform 1.10+)
	ForceNew              bool                 `json:"force_new,omitempty"`  // x-terraform-force-new / forceNew marker
	Deprecated            bool                 `json:"deprecated,omitempty"`
	DeprecationMessage    string               `json:"deprecation_message,omitempty"`
	Default               *any                 `json:"default,omitempty"`
	Validators            []ValidatorIR        `json:"validators,omitempty"`
	PlanModifiers         []PlanModifierIR     `json:"plan_modifiers,omitempty"`
	Format                string               `json:"format,omitempty"`  // OpenAPI format: date-time, email, uuid, etc.
	Example               any                  `json:"example,omitempty"` // a scalar value from the specification, for placeholders
	Pattern               string               `json:"pattern,omitempty"`
	EnumValues            []any                `json:"enum_values,omitempty"`
	Const                 *any                 `json:"const,omitempty"` // JSON Schema const: exact value match
	MinLength             *int                 `json:"min_length,omitempty"`
	MaxLength             *int                 `json:"max_length,omitempty"`
	Minimum               *json.Number         `json:"minimum,omitempty"`
	Maximum               *json.Number         `json:"maximum,omitempty"`
	ExclusiveMinimum      *json.Number         `json:"exclusive_minimum,omitempty"` // JSON Schema 2020-12: strict > bound
	ExclusiveMaximum      *json.Number         `json:"exclusive_maximum,omitempty"` // JSON Schema 2020-12: strict < bound
	MultipleOf            *json.Number         `json:"multiple_of,omitempty"`       // JSON Schema: value must be divisible by this
	MinItems              *int                 `json:"min_items,omitempty"`
	MaxItems              *int                 `json:"max_items,omitempty"`
	MinProperties         *int                 `json:"min_properties,omitempty"`         // JSON Schema: min object property count
	MaxProperties         *int                 `json:"max_properties,omitempty"`         // JSON Schema: max object property count
	Not                   *SchemaIR            `json:"not,omitempty"`                    // JSON Schema: negation
	IfSchema              *SchemaIR            `json:"if,omitempty"`                     // JSON Schema: conditional if
	ThenSchema            *SchemaIR            `json:"then,omitempty"`                   // JSON Schema: conditional then
	ElseSchema            *SchemaIR            `json:"else,omitempty"`                   // JSON Schema: conditional else
	DependentRequired     map[string][]string  `json:"dependent_required,omitempty"`     // JSON Schema: conditional required fields
	DependentSchemas      map[string]*SchemaIR `json:"dependent_schemas,omitempty"`      // JSON Schema: conditional schema application
	PatternProperties     map[string]*SchemaIR `json:"pattern_properties,omitempty"`     // JSON Schema: regex-matched property schemas
	PropertyNames         *SchemaIR            `json:"property_names,omitempty"`         // JSON Schema: validates property names
	UnevaluatedProperties *SchemaIR            `json:"unevaluated_properties,omitempty"` // JSON Schema 2020-12: controls unevaluated properties
	// Source position tracking for schema nodes was removed: no producer
	// ever set SourceLocation, and its JSON tag diverged from
	// diagnostics.SourceLocation (col vs column). Source traceability for
	// diagnostics lives on the parser's Schema and the diagnostics themselves.
}

// NewDefaultInt returns a pointer to a default value suitable for
// AttributeIR.Default or SchemaIR.Default. The value is stored as int64 so
// that integer precision is preserved for in-memory consumers (the generator
// reads defaults back via int64Value). JSON marshaling still emits the exact
// integer; only an encoding/json *any* decode (which yields float64) loses
// precision, and the IR is the canonical in-memory form, not a reload source.
func NewDefaultInt(v int) *any {
	a := any(int64(v))
	return &a
}

// NewDefaultInt64 returns a pointer to a default value suitable for
// AttributeIR.Default or SchemaIR.Default. The value is stored as int64 so
// that integer precision above 2^53 is preserved for in-memory consumers.
func NewDefaultInt64(v int64) *any {
	a := any(v)
	return &a
}

// NewDefaultFloat64 returns a pointer to a float64 default value suitable for
// AttributeIR.Default or SchemaIR.Default.
func NewDefaultFloat64(v float64) *any {
	a := any(v)
	return &a
}

// NewDefaultString returns a pointer to a string default value suitable for
// AttributeIR.Default or SchemaIR.Default.
func NewDefaultString(v string) *any {
	a := any(v)
	return &a
}

// NewDefaultBool returns a pointer to a bool default value suitable for
// AttributeIR.Default or SchemaIR.Default.
func NewDefaultBool(v bool) *any {
	a := any(v)
	return &a
}
