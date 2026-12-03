package transformer

import (
	"reflect"
	"slices"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// EphemeralResourceIR represents a Terraform Plugin Framework ephemeral
// resource inferred from an OpenAPI operation that returns temporary, sensitive,
// or short-lived data such as credentials or tokens.
type EphemeralResourceIR struct {
	Name            string            `json:"name"`
	FullName        string            `json:"full_name"`
	TypeName        string            `json:"type_name"`
	Description     string            `json:"description,omitempty"`
	ConfigSchema    ir.ObjectSchemaIR `json:"config_schema"`
	ResultSchema    ir.ObjectSchemaIR `json:"result_schema"`
	OpenMapping     Operation         `json:"open_mapping"`
	RenewMapping    *Operation        `json:"renew_mapping,omitempty"`
	CloseMapping    *Operation        `json:"close_mapping,omitempty"`
	HasRenew        bool              `json:"has_renew,omitempty"`
	HasClose        bool              `json:"has_close,omitempty"`
	SourceOperation string            `json:"source_operation,omitempty"`
}

var lifecycleSuffixes = []string{"renew", "close", "revoke", "refresh", "rotate"}

// expiryWords are the words of a property name that say when something ends.
var expiryWords = []string{"expires", "expiry", "expiration", "expire", "ttl", "lease"}

// HasSecretOrExpiry reports whether an object has a property that holds a
// secret or says when the object expires.
func HasSecretOrExpiry(object *SchemaSpec) bool {
	for name, prop := range object.Properties {
		snake := ToSnakeCase(name)
		if strings.EqualFold(prop.Type, "string") && !prop.NotSensitive && looksSensitive(snake, ir.SchemaIR{Type: ir.TypeString, Format: prop.Format}) {
			return true
		}
		for _, word := range strings.Split(snake, "_") {
			if slices.Contains(expiryWords, word) {
				return true
			}
		}
	}
	return false
}

// IsLifecycleSubpath reports whether path ends in an ephemeral lifecycle
// segment (renew/close/revoke/refresh/rotate). It exposes isLifecycleSubpath so
// the API preview classification (pkg/api) does not emit a sibling lifecycle
// operation as its own ephemeral resource.
func IsLifecycleSubpath(path string) bool {
	return isLifecycleSubpath(path)
}

func isLifecycleSubpath(path string) bool {
	segs := parsePath(path)
	if len(segs) == 0 {
		return false
	}
	last := strings.ToLower(segs[len(segs)-1].Value)
	for _, suffix := range lifecycleSuffixes {
		if last == suffix {
			return true
		}
	}
	return false
}

// ResultSchemaFromResponseWithDiagnostics returns the output attributes of an
// ephemeral resource: the properties of the response, or one attribute named
// "result" for a response that has none, such as a string or a list. It appends
// fail-loud diagnostics to diags (a nil diags is allowed and simply suppresses
// emission). It emits a Warning when two distinct response properties
// sanitize to the same Terraform attribute name (e.g. "fooBar" and "foo_bar")
// and one of them gets another one.
func ResultSchemaFromResponseWithDiagnostics(spec *SchemaSpec, diags *diagnostics.Diagnostics) ir.ObjectSchemaIR {
	if spec == nil {
		return ir.ObjectSchemaIR{}
	}
	if len(spec.Properties) > 0 {
		attrs := make([]ir.AttributeIR, 0, len(spec.Properties))
		names := modelAttributeNames(spec.Properties)
		warnRenames(diags, "properties of an ephemeral result", names)
		for _, name := range sortedKeys(spec.Properties) {
			prop := spec.Properties[name]
			schema := schemaIRFromSpec(prop)
			// The request-body mapper produces Required/Optional nested
			// attributes; a result schema is an output shape, so every nested
			// attribute must be Computed (a Computed parent cannot carry
			// Required children).
			markResultSchemaComputed(&schema)
			if prop.WriteOnly || !prop.NotSensitive && strings.EqualFold(prop.Format, "password") {
				schema.Sensitive = true
			}
			attr := propertyAttribute(names[name], name, prop, schema)
			attr.ForceNew, attr.Computed = false, true
			attr.Sensitive = attr.Sensitive || schema.Sensitive
			attrs = append(attrs, attr)
		}
		return ir.ObjectSchemaIR{Attributes: attrs}
	}
	schema := schemaIRFromSpec(*spec)
	markResultSchemaComputed(&schema)
	return ir.ObjectSchemaIR{
		Attributes: []ir.AttributeIR{{
			Name:        "result",
			Schema:      schema,
			Description: spec.Description,
			Computed:    true,
			// When this is all that a credential endpoint returns, it is the
			// credential.
			Sensitive: true,
			WholeBody: true,
		}},
	}
}

// markResultSchemaComputed recursively marks every nested attribute Computed,
// for output shapes (ephemeral result schemas) where all fields are
// provider-populated. The request-body mapper (schemaIRFromSpec) produces
// Required/Optional nested attributes; result schemas must flip them to
// Computed so a Computed parent does not carry Required children.
func markResultSchemaComputed(s *ir.SchemaIR) {
	for i := range s.Attributes {
		s.Attributes[i].Computed = true
		s.Attributes[i].Required = false
		s.Attributes[i].Optional = false
		markResultSchemaComputed(&s.Attributes[i].Schema)
	}
	if s.Collection != nil {
		markResultSchemaComputed(&s.Collection.ElementType)
	}
}

// SeparateResults returns the attributes of the configuration and of the result
// of an ephemeral resource, which share one schema, so that attributes of both
// with the same name have the same type. Where they have not, such as for the
// key of an object and that object itself, the result gets an attribute of its
// own. conflicts holds the names of the latter by those of the former.
func SeparateResults(config, result []ir.AttributeIR) (separateConfig, separateResult []ir.AttributeIR, conflicts map[string]string) {
	used := nameSet{"": false}
	indexes := make(map[string]int, len(config))
	for i, attr := range config {
		indexes[attr.Name] = i
		used.add(attr.Name)
	}
	for _, attr := range result {
		used.add(attr.Name)
	}
	separateConfig, separateResult = slices.Clone(config), slices.Clone(result)
	conflicts = make(map[string]string)
	for i, attr := range separateResult {
		j, ok := indexes[attr.Name]
		if !ok || sameShape(separateConfig[j].Schema, attr.Schema) {
			continue
		}
		name := used.unused(attr.Name + "_response")
		conflicts[attr.Name] = name
		separateConfig[j].WireDirection = ir.WireRequest
		separateResult[i].WireDirection = ir.WireResponse
		if separateResult[i].WireName == "" {
			separateResult[i].WireName = attr.Name
		}
		separateResult[i].Name = name
	}
	return separateConfig, separateResult, conflicts
}

// sameUnion reports whether a and b have the same alternatives, at all levels.
func sameUnion(a, b ir.UnionType) bool {
	sameVariant := func(v, w ir.SchemaIR) bool { return v.Name == w.Name && sameShape(v, w) }
	variantsA, variantsB := a.Variants, b.Variants
	a.Variants, b.Variants = nil, nil
	return reflect.DeepEqual(a, b) && slices.EqualFunc(variantsA, variantsB, sameVariant)
}

// sameShape reports whether a and b are the same type, at all levels.
func sameShape(a, b ir.SchemaIR) bool {
	if a.Type != b.Type || (a.Collection == nil) != (b.Collection == nil) || (a.Union == nil) != (b.Union == nil) ||
		a.VariantUnion != b.VariantUnion || len(a.Attributes) != len(b.Attributes) || len(a.Blocks) != len(b.Blocks) {
		return false
	}
	if a.Collection != nil && (a.Collection.Kind != b.Collection.Kind || !sameShape(a.Collection.ElementType, b.Collection.ElementType)) {
		return false
	}
	if a.Union != nil && !sameUnion(*a.Union, *b.Union) {
		return false
	}
	attrs := make(map[string]ir.SchemaIR, len(a.Attributes))
	for _, attr := range a.Attributes {
		attrs[attr.Name] = attr.Schema
	}
	for _, attr := range b.Attributes {
		if schema, ok := attrs[attr.Name]; !ok || !sameShape(schema, attr.Schema) {
			return false
		}
	}
	return len(a.Blocks) == 0 || reflect.DeepEqual(a.Blocks, b.Blocks)
}
