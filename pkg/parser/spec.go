// Package parser provides a dedicated in-house OpenAPI parser for Eidos.
//
// The parser normalizes OpenAPI 2.0 (Swagger), 3.0.x, and 3.1.x documents into
// a single version-agnostic Spec model that downstream phases (normalizer,
// transformer, generator) consume. Every node carries SourceLocation metadata
// so diagnostics can pinpoint the originating file and line.
package parser

import (
	"encoding/json"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
)

// SourceLocation tracks where a node originated in the source document.
// It is attached to every model node to enable precise diagnostics.
//
// This is an alias for diagnostics.SourceLocation so that parser-produced
// locations can be used directly with the shared diagnostics model without
// manual conversion.
type SourceLocation = diagnostics.SourceLocation

// Spec is a version-agnostic representation of an OpenAPI document.
// It intentionally mirrors the union of OpenAPI 2.0, 3.0.x, and 3.1.x
// top-level fields so that version-specific converters can populate one
// shared model.
type Spec struct {
	OpenAPI           string                `json:"openapi,omitempty"`
	Swagger           string                `json:"swagger,omitempty"`
	JSONSchemaDialect string                `json:"jsonSchemaDialect,omitempty"`
	Info              *Info                 `json:"info,omitempty"`
	Servers           []Server              `json:"servers,omitempty"`
	Paths             map[string]*PathItem  `json:"paths,omitempty"`
	Webhooks          map[string]*PathItem  `json:"webhooks,omitempty"`
	Components        *Components           `json:"components,omitempty"`
	Security          []SecurityRequirement `json:"security,omitempty"`
	Tags              []Tag                 `json:"tags,omitempty"`
	ExternalDocs      *ExternalDocs         `json:"externalDocs,omitempty"`
	SourceLocation    SourceLocation        `json:"sourceLocation,omitempty"`
	Extensions        map[string]any        `json:"-"`
	refs              *refResolver
}

// Info corresponds to the OpenAPI info object.
type Info struct {
	Title          string         `json:"title,omitempty"`
	Summary        string         `json:"summary,omitempty"`
	Description    string         `json:"description,omitempty"`
	TermsOfService string         `json:"termsOfService,omitempty"`
	Contact        *Contact       `json:"contact,omitempty"`
	License        *License       `json:"license,omitempty"`
	Version        string         `json:"version,omitempty"`
	SourceLocation SourceLocation `json:"sourceLocation,omitempty"`
	Extensions     map[string]any `json:"-"`
}

// Contact corresponds to the OpenAPI contact object.
type Contact struct {
	Name           string         `json:"name,omitempty"`
	URL            string         `json:"url,omitempty"`
	Email          string         `json:"email,omitempty"`
	SourceLocation SourceLocation `json:"sourceLocation,omitempty"`
	Extensions     map[string]any `json:"-"`
}

// License corresponds to the OpenAPI license object.
// Identifier is used by OpenAPI 3.1; URL is used by earlier versions.
type License struct {
	Name           string         `json:"name,omitempty"`
	Identifier     string         `json:"identifier,omitempty"`
	URL            string         `json:"url,omitempty"`
	SourceLocation SourceLocation `json:"sourceLocation,omitempty"`
	Extensions     map[string]any `json:"-"`
}

// Server corresponds to the OpenAPI server object.
type Server struct {
	URL            string                     `json:"url,omitempty"`
	Description    string                     `json:"description,omitempty"`
	Variables      map[string]*ServerVariable `json:"variables,omitempty"`
	SourceLocation SourceLocation             `json:"sourceLocation,omitempty"`
	Extensions     map[string]any             `json:"-"`
}

// ServerVariable corresponds to the OpenAPI server variable object.
type ServerVariable struct {
	Enum           []string       `json:"enum,omitempty"`
	Default        string         `json:"default,omitempty"`
	Description    string         `json:"description,omitempty"`
	SourceLocation SourceLocation `json:"sourceLocation,omitempty"`
	Extensions     map[string]any `json:"-"`
}

// PathItem corresponds to the OpenAPI path item object.
type PathItem struct {
	Ref            string         `json:"$ref,omitempty"`
	Summary        string         `json:"summary,omitempty"`
	Description    string         `json:"description,omitempty"`
	Get            *Operation     `json:"get,omitempty"`
	Put            *Operation     `json:"put,omitempty"`
	Post           *Operation     `json:"post,omitempty"`
	Delete         *Operation     `json:"delete,omitempty"`
	Options        *Operation     `json:"options,omitempty"`
	Head           *Operation     `json:"head,omitempty"`
	Patch          *Operation     `json:"patch,omitempty"`
	Trace          *Operation     `json:"trace,omitempty"`
	Servers        []Server       `json:"servers,omitempty"`
	Parameters     []Parameter    `json:"parameters,omitempty"`
	SourceLocation SourceLocation `json:"sourceLocation,omitempty"`
	Extensions     map[string]any `json:"-"`

	// v2Parameters is the Swagger 2.0 parameter list as written, including the
	// body and formData parameters that Parameters leaves out.
	v2Parameters []Parameter
}

// operationSlot is one HTTP method of a path item.
type operationSlot struct {
	method string
	op     **Operation
}

// operationSlots returns the path item's methods in a fixed order.
func (s *PathItem) operationSlots() []operationSlot {
	if s == nil {
		return nil
	}
	return []operationSlot{
		{"get", &s.Get},
		{"put", &s.Put},
		{"post", &s.Post},
		{"delete", &s.Delete},
		{"options", &s.Options},
		{"head", &s.Head},
		{"patch", &s.Patch},
		{"trace", &s.Trace},
	}
}

// Operation corresponds to the OpenAPI operation object.
type Operation struct {
	Tags         []string              `json:"tags,omitempty"`
	Summary      string                `json:"summary,omitempty"`
	Description  string                `json:"description,omitempty"`
	ExternalDocs *ExternalDocs         `json:"externalDocs,omitempty"`
	OperationID  string                `json:"operationId,omitempty"`
	Parameters   []Parameter           `json:"parameters,omitempty"`
	RequestBody  *RequestBody          `json:"requestBody,omitempty"`
	Responses    map[string]*Response  `json:"responses,omitempty"`
	Callbacks    map[string]Callback   `json:"callbacks,omitempty"`
	Deprecated   bool                  `json:"deprecated,omitempty"`
	Security     []SecurityRequirement `json:"security,omitempty"`
	Servers      []Server              `json:"servers,omitempty"`
	// Schemes holds a Swagger 2.0 operation-level transport-scheme override
	// (e.g. ["https"]). OpenAPI 3.x has no operation-level schemes; the field is
	// only populated by the v2 parser. The pipeline does not honor per-operation
	// scheme overrides, so operations that do not support the scheme of the
	// generated base URL are surfaced as a warning at parse time.
	Schemes        []string       `json:"schemes,omitempty"`
	SourceLocation SourceLocation `json:"sourceLocation,omitempty"`
	Extensions     map[string]any `json:"-"`

	// v2 holds what building a Swagger 2.0 request body needs.
	v2 *v2Operation
}

// v2Operation is the part of a Swagger 2.0 operation that has no counterpart in
// the shared model.
type v2Operation struct {
	// parameters is the parameter list as written, including the body and
	// formData parameters that Operation.Parameters leaves out.
	parameters []Parameter
	// consumes is the effective list of request media types.
	consumes []string
}

// Parameter corresponds to the OpenAPI parameter object.
// It covers header, query, path, cookie, and formData parameters.
type Parameter struct {
	Ref             string                `json:"$ref,omitempty"`
	Name            string                `json:"name,omitempty"`
	In              string                `json:"in,omitempty"`
	Description     string                `json:"description,omitempty"`
	Required        bool                  `json:"required,omitempty"`
	Deprecated      bool                  `json:"deprecated,omitempty"`
	AllowEmptyValue bool                  `json:"allowEmptyValue,omitempty"`
	Schema          *Schema               `json:"schema,omitempty"`
	Content         map[string]*MediaType `json:"content,omitempty"`
	Style           string                `json:"style,omitempty"`
	// Explode is nil when the spec does not say; the default depends on Style.
	Explode        *bool               `json:"explode,omitempty"`
	AllowReserved  bool                `json:"allowReserved,omitempty"`
	Example        any                 `json:"example,omitempty"`
	Examples       map[string]*Example `json:"examples,omitempty"`
	SourceLocation SourceLocation      `json:"sourceLocation,omitempty"`
	Extensions     map[string]any      `json:"-"`
}

// Serialization styles the Swagger 2.0 converter uses for the collectionFormat
// values that OpenAPI 3.x spells differently or does not have.
const (
	styleSpace = "space" // ssv; spaceDelimited in 3.x
	stylePipe  = "pipe"  // pipes; pipeDelimited in 3.x
	styleTab   = "tab"   // tsv; not in 3.x
)

// QueryArraySeparator returns what separates the elements of an array in the
// query string under the given serialization. An empty separator means that the
// parameter is repeated for each element. ok is false for a style that does not
// define how arrays are written.
func QueryArraySeparator(style string, explode *bool) (separator string, ok bool) {
	switch style {
	case "", "form":
		// form explodes unless told otherwise; the other styles do not.
		if explode != nil && !*explode {
			return ",", true
		}
		return "", true
	case "spaceDelimited", styleSpace:
		separator = " "
	case "pipeDelimited", stylePipe:
		separator = "|"
	case styleTab:
		separator = "\t"
	default:
		return "", false
	}
	if explode != nil && *explode {
		separator = ""
	}
	return separator, true
}

// QueryObjectStyle returns how an object query parameter is sent: "deepObject"
// (name[key]=value), "form" (key=value), or "" when its style and explode
// describe something else, where the whole object is one value.
func QueryObjectStyle(style string, explode *bool) string {
	switch {
	case style == "deepObject":
		return style
	case (style == "" || style == "form") && (explode == nil || *explode):
		return "form"
	}
	return ""
}

// PathParameterPrefix returns what a path parameter's value is preceded by.
func PathParameterPrefix(name, style string) string {
	switch style {
	case "matrix":
		return ";" + name + "="
	case "label":
		return "."
	}
	return ""
}

// RequestBody corresponds to the OpenAPI request body object.
type RequestBody struct {
	Ref            string                `json:"$ref,omitempty"`
	Description    string                `json:"description,omitempty"`
	Content        map[string]*MediaType `json:"content,omitempty"`
	Required       bool                  `json:"required,omitempty"`
	SourceLocation SourceLocation        `json:"sourceLocation,omitempty"`
	Extensions     map[string]any        `json:"-"`
}

// MediaType corresponds to the OpenAPI media type object.
type MediaType struct {
	Schema         *Schema              `json:"schema,omitempty"`
	Example        any                  `json:"example,omitempty"`
	Examples       map[string]*Example  `json:"examples,omitempty"`
	Encoding       map[string]*Encoding `json:"encoding,omitempty"`
	SourceLocation SourceLocation       `json:"sourceLocation,omitempty"`
	Extensions     map[string]any       `json:"-"`
}

// Encoding corresponds to the OpenAPI encoding object.
type Encoding struct {
	ContentType    string             `json:"contentType,omitempty"`
	Headers        map[string]*Header `json:"headers,omitempty"`
	Style          string             `json:"style,omitempty"`
	Explode        bool               `json:"explode,omitempty"`
	AllowReserved  bool               `json:"allowReserved,omitempty"`
	SourceLocation SourceLocation     `json:"sourceLocation,omitempty"`
	Extensions     map[string]any     `json:"-"`
}

// Response corresponds to the OpenAPI response object.
type Response struct {
	Ref            string                `json:"$ref,omitempty"`
	Description    string                `json:"description,omitempty"`
	Headers        map[string]*Header    `json:"headers,omitempty"`
	Content        map[string]*MediaType `json:"content,omitempty"`
	Links          map[string]*Link      `json:"links,omitempty"`
	SourceLocation SourceLocation        `json:"sourceLocation,omitempty"`
	Extensions     map[string]any        `json:"-"`
}

// Header corresponds to the OpenAPI header object.
type Header struct {
	Ref             string                `json:"$ref,omitempty"`
	Description     string                `json:"description,omitempty"`
	Required        bool                  `json:"required,omitempty"`
	Deprecated      bool                  `json:"deprecated,omitempty"`
	AllowEmptyValue bool                  `json:"allowEmptyValue,omitempty"`
	Schema          *Schema               `json:"schema,omitempty"`
	Content         map[string]*MediaType `json:"content,omitempty"`
	Style           string                `json:"style,omitempty"`
	Explode         bool                  `json:"explode,omitempty"`
	AllowReserved   bool                  `json:"allowReserved,omitempty"`
	Example         any                   `json:"example,omitempty"`
	Examples        map[string]*Example   `json:"examples,omitempty"`
	SourceLocation  SourceLocation        `json:"sourceLocation,omitempty"`
	Extensions      map[string]any        `json:"-"`
}

// Example corresponds to the OpenAPI example object.
type Example struct {
	Ref            string         `json:"$ref,omitempty"`
	Summary        string         `json:"summary,omitempty"`
	Description    string         `json:"description,omitempty"`
	Value          any            `json:"value,omitempty"`
	ExternalValue  string         `json:"externalValue,omitempty"`
	SourceLocation SourceLocation `json:"sourceLocation,omitempty"`
	Extensions     map[string]any `json:"-"`
}

// Link corresponds to the OpenAPI link object.
type Link struct {
	Ref            string         `json:"$ref,omitempty"`
	OperationID    string         `json:"operationId,omitempty"`
	OperationRef   string         `json:"operationRef,omitempty"`
	Parameters     map[string]any `json:"parameters,omitempty"`
	RequestBody    any            `json:"requestBody,omitempty"`
	Description    string         `json:"description,omitempty"`
	Server         *Server        `json:"server,omitempty"`
	SourceLocation SourceLocation `json:"sourceLocation,omitempty"`
	Extensions     map[string]any `json:"-"`
}

// Callback corresponds to the OpenAPI callback object.
// OpenAPI represents a callback as a map keyed by runtime expressions
// (for example `{$request.body#/callbackUrl}`), where each value is a
// PathItem, or as a Reference Object `{"$ref": "..."}` pointing to a
// reusable callback in components. A reference has the single key "$ref",
// with a PathItem that carries only its Ref.
type Callback map[string]*PathItem

// Components corresponds to the OpenAPI components object.
type Components struct {
	Schemas         map[string]*Schema         `json:"schemas,omitempty"`
	Responses       map[string]*Response       `json:"responses,omitempty"`
	Parameters      map[string]*Parameter      `json:"parameters,omitempty"`
	Examples        map[string]*Example        `json:"examples,omitempty"`
	RequestBodies   map[string]*RequestBody    `json:"requestBodies,omitempty"`
	Headers         map[string]*Header         `json:"headers,omitempty"`
	SecuritySchemes map[string]*SecurityScheme `json:"securitySchemes,omitempty"`
	Links           map[string]*Link           `json:"links,omitempty"`
	Callbacks       map[string]Callback        `json:"callbacks,omitempty"`
	PathItems       map[string]*PathItem       `json:"pathItems,omitempty"`
	SourceLocation  SourceLocation             `json:"sourceLocation,omitempty"`
	Extensions      map[string]any             `json:"-"`
}

// SecurityScheme corresponds to the OpenAPI security scheme object.
type SecurityScheme struct {
	Ref              string         `json:"$ref,omitempty"`
	Type             string         `json:"type,omitempty"`
	Description      string         `json:"description,omitempty"`
	Name             string         `json:"name,omitempty"`
	In               string         `json:"in,omitempty"`
	Scheme           string         `json:"scheme,omitempty"`
	BearerFormat     string         `json:"bearerFormat,omitempty"`
	Flows            *OAuthFlows    `json:"flows,omitempty"`
	OpenIDConnectURL string         `json:"openIdConnectUrl,omitempty"`
	SourceLocation   SourceLocation `json:"sourceLocation,omitempty"`
	Extensions       map[string]any `json:"-"`
}

// OAuthFlows corresponds to the OpenAPI OAuth flows object.
type OAuthFlows struct {
	Implicit          *OAuthFlow     `json:"implicit,omitempty"`
	Password          *OAuthFlow     `json:"password,omitempty"`
	ClientCredentials *OAuthFlow     `json:"clientCredentials,omitempty"`
	AuthorizationCode *OAuthFlow     `json:"authorizationCode,omitempty"`
	SourceLocation    SourceLocation `json:"sourceLocation,omitempty"`
	Extensions        map[string]any `json:"-"`
}

// OAuthFlow corresponds to a single OpenAPI OAuth flow object.
type OAuthFlow struct {
	AuthorizationURL string            `json:"authorizationUrl,omitempty"`
	TokenURL         string            `json:"tokenUrl,omitempty"`
	RefreshURL       string            `json:"refreshUrl,omitempty"`
	Scopes           map[string]string `json:"scopes,omitempty"`
	SourceLocation   SourceLocation    `json:"sourceLocation,omitempty"`
	Extensions       map[string]any    `json:"-"`
}

// SecurityRequirement is the OpenAPI security requirement object. It is
// wrapped in a struct rather than a plain map alias so that source-location
// metadata can be attached for diagnostics.
//
// Use the Requirements field to access security scheme names and their
// required scopes; the struct wrapper carries SourceLocation for diagnostics.
// SourceLocation is a model-internal field and is not part of the OpenAPI spec.
type SecurityRequirement struct {
	Requirements   map[string][]string `json:"-"`
	SourceLocation SourceLocation      `json:"sourceLocation,omitempty"`
}

// Tag corresponds to the OpenAPI tag object.
type Tag struct {
	Name           string         `json:"name,omitempty"`
	Description    string         `json:"description,omitempty"`
	ExternalDocs   *ExternalDocs  `json:"externalDocs,omitempty"`
	SourceLocation SourceLocation `json:"sourceLocation,omitempty"`
	Extensions     map[string]any `json:"-"`
}

// ExternalDocs corresponds to the OpenAPI external documentation object.
type ExternalDocs struct {
	Description    string         `json:"description,omitempty"`
	URL            string         `json:"url,omitempty"`
	SourceLocation SourceLocation `json:"sourceLocation,omitempty"`
	Extensions     map[string]any `json:"-"`
}

// Schema corresponds to the OpenAPI / JSON Schema object.
// It carries the union of fields used across OpenAPI 2.0, 3.0.x, and 3.1.x.
type Schema struct {
	Ref         string `json:"$ref,omitempty"`
	Type        any    `json:"type,omitempty"`
	Format      string `json:"format,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Default     any    `json:"default,omitempty"`
	// Numeric and size constraints are pointers so a declared bound of 0 is
	// distinct from an absent one: `minimum: 0` genuinely forbids negative
	// values and must survive the trip to the generated validators.
	//
	// Numeric constraints are the literals of the document, because a float64
	// cannot represent common bounds such as 9223372036854775807. They are
	// always valid JSON numbers; see NumberInt64. ExclusiveMaximum and
	// ExclusiveMinimum are a bool, a json.Number, or nil if absent.
	MultipleOf            *json.Number        `json:"multipleOf,omitempty"`
	Maximum               *json.Number        `json:"maximum,omitempty"`
	ExclusiveMaximum      any                 `json:"exclusiveMaximum,omitempty"`
	Minimum               *json.Number        `json:"minimum,omitempty"`
	ExclusiveMinimum      any                 `json:"exclusiveMinimum,omitempty"`
	MaxLength             *int                `json:"maxLength,omitempty"`
	MinLength             *int                `json:"minLength,omitempty"`
	Pattern               string              `json:"pattern,omitempty"`
	MaxItems              *int                `json:"maxItems,omitempty"`
	MinItems              *int                `json:"minItems,omitempty"`
	UniqueItems           bool                `json:"uniqueItems,omitempty"`
	MaxProperties         *int                `json:"maxProperties,omitempty"`
	MinProperties         *int                `json:"minProperties,omitempty"`
	Required              []string            `json:"required,omitempty"`
	Enum                  []any               `json:"enum,omitempty"`
	AllOf                 []*Schema           `json:"allOf,omitempty"`
	OneOf                 []*Schema           `json:"oneOf,omitempty"`
	AnyOf                 []*Schema           `json:"anyOf,omitempty"`
	Not                   *Schema             `json:"not,omitempty"`
	Discriminator         *Discriminator      `json:"discriminator,omitempty"`
	Properties            map[string]*Schema  `json:"properties,omitempty"`
	AdditionalProperties  any                 `json:"additionalProperties,omitempty"`
	PatternProperties     map[string]*Schema  `json:"patternProperties,omitempty"`
	PropertyNames         *Schema             `json:"propertyNames,omitempty"`
	Items                 any                 `json:"items,omitempty"`
	PrefixItems           []*Schema           `json:"prefixItems,omitempty"`
	Contains              *Schema             `json:"contains,omitempty"`
	MinContains           *int                `json:"minContains,omitempty"`
	MaxContains           *int                `json:"maxContains,omitempty"`
	UnevaluatedItems      *Schema             `json:"unevaluatedItems,omitempty"`
	UnevaluatedProperties *Schema             `json:"unevaluatedProperties,omitempty"`
	DependentSchemas      map[string]*Schema  `json:"dependentSchemas,omitempty"`
	DependentRequired     map[string][]string `json:"dependentRequired,omitempty"`
	If                    *Schema             `json:"if,omitempty"`
	Then                  *Schema             `json:"then,omitempty"`
	Else                  *Schema             `json:"else,omitempty"`
	Nullable              bool                `json:"nullable,omitempty"`
	ReadOnly              bool                `json:"readOnly,omitempty"`
	WriteOnly             bool                `json:"writeOnly,omitempty"`
	Deprecated            bool                `json:"deprecated,omitempty"`
	Example               any                 `json:"example,omitempty"`
	Examples              map[string]*Example `json:"examples,omitempty"`
	// ExamplesArray holds the OpenAPI 3.1 / JSON Schema 2020-12 form of the
	// schema-level "examples" keyword: an array of raw values. The 3.0 form is a
	// map of Example objects (Examples); the two forms are mutually exclusive per
	// version, and both are preserved so a valid 3.1 spec is not dropped.
	ExamplesArray    []any         `json:"examplesArray,omitempty"`
	XML              *XML          `json:"xml,omitempty"`
	ExternalDocs     *ExternalDocs `json:"externalDocs,omitempty"`
	Const            any           `json:"const,omitempty"`
	ContentMediaType string        `json:"contentMediaType,omitempty"`
	ContentEncoding  string        `json:"contentEncoding,omitempty"`
	ContentSchema    *Schema       `json:"contentSchema,omitempty"`
	// Opaque is set by the parser when this schema (or a schema referenced by
	// one of its $refs) participates in a circular reference. Downstream consumers
	// should treat Opaque schemas as opaque reference boundaries rather than
	// expanding them, preventing infinite recursion during generation.
	Opaque         bool           `json:"opaque,omitempty"`
	SourceLocation SourceLocation `json:"sourceLocation,omitempty"`
	Extensions     map[string]any `json:"-"`
}

// Discriminator corresponds to the OpenAPI discriminator object.
type Discriminator struct {
	PropertyName   string            `json:"propertyName,omitempty"`
	Mapping        map[string]string `json:"mapping,omitempty"`
	SourceLocation SourceLocation    `json:"sourceLocation,omitempty"`
	Extensions     map[string]any    `json:"-"`
}

// XML corresponds to the OpenAPI XML object.
type XML struct {
	Name           string         `json:"name,omitempty"`
	Namespace      string         `json:"namespace,omitempty"`
	Prefix         string         `json:"prefix,omitempty"`
	Attribute      bool           `json:"attribute,omitempty"`
	Wrapped        bool           `json:"wrapped,omitempty"`
	SourceLocation SourceLocation `json:"sourceLocation,omitempty"`
	Extensions     map[string]any `json:"-"`
}
