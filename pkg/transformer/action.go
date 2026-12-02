package transformer

import (
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// ActionIR represents a Terraform Plugin Framework invoke action inferred from
// an OpenAPI operation that does not fit a managed-resource CRUD lifecycle.
type ActionIR struct {
	Name             string            `json:"name"`
	FullName         string            `json:"full_name"`
	TypeName         string            `json:"type_name"`
	Description      string            `json:"description,omitempty"`
	ConfigSchema     ir.ObjectSchemaIR `json:"config_schema"`
	InvokeMapping    Operation         `json:"invoke_mapping"`
	ModifyPlan       bool              `json:"modify_plan,omitempty"`
	ProgressMessages bool              `json:"progress_messages,omitempty"`
	SourceOperation  string            `json:"source_operation,omitempty"`
}

func toHumanName(s string) string {
	parts := strings.Split(s, "_")
	for i, p := range parts {
		if p == "" {
			continue
		}
		runes := []rune(p)
		runes[0] = unicode.ToUpper(runes[0])
		parts[i] = string(runes)
	}
	return strings.Join(parts, " ")
}

// ObjectSchemaFromOperationWithDiagnostics is ObjectSchemaFromOperation that
// appends fail-loud diagnostics to diags (a nil diags is allowed and simply
// suppresses emission). It emits two classes of diagnostic: the path/body name
// collision described below, and the array-query-parameter warnings surfaced by
// paramSchemaIR (non-scalar items modeled as a List of strings; non-form
// serialization styles serialized as repeated form values regardless).
//
// A request-body property whose sanitized Terraform name collides with a
// path-parameter's sanitized name represents a DISTINCT API field, not a
// duplicate: the path parameter identifies the resource acted on while the
// body property is a separate request input. The canonical case is
// SpaceTraders transfer-cargo, whose path /my/ships/{shipSymbol}/transfer names
// the source ship while the request body's required "shipSymbol" names the
// target ship. First-wins dedup would silently drop the body property, making
// the action unusable (the API rejects the missing required field) and
// violating fail-loud. Instead, the colliding body attribute is disambiguated
// with a "body_" prefix so both remain configurable; its WireName keeps the
// original property name so the request body key is correct. A Warning is
// emitted so the disambiguation is never silent. Path parameters deliberately
// carry no WireName here: they are substituted into the URL path, and emitting
// them into the request body under their wire name would collide with (and, by
// map-key overwrite, clobber) the body's same-named field.
//
// Parameters are mapped through paramSchemaIR (the same mapper the resource
// path uses) so an array query parameter becomes a List of its element type
// instead of being silently stringified: the generated provider then
// serializes one repeated query value per element, matching how data sources
// model the same parameter.
func ObjectSchemaFromOperationWithDiagnostics(op Operation, diags *diagnostics.Diagnostics) ir.ObjectSchemaIR {
	if len(op.Parameters) == 0 && op.RequestSchema == nil {
		return ir.ObjectSchemaIR{}
	}

	// Deduplicate by normalized attribute name so parameters and request-body
	// properties whose names collide after ToSnakeCase (e.g. "fooBar" and
	// "foo_bar") do not produce duplicate attributes. Parameters are appended
	// first and win on collision; the surviving set is then sorted by name.
	var attrs []ir.AttributeIR
	seen := make(map[string]struct{})
	pathNames := make(map[string]struct{})
	// add appends a and reports whether it was added. A duplicate name is
	// dropped (params are appended first and win); the caller decides whether
	// the drop is benign or must be surfaced fail-loud.
	add := func(a ir.AttributeIR) bool {
		if _, dup := seen[a.Name]; dup {
			return false
		}
		seen[a.Name] = struct{}{}
		attrs = append(attrs, a)
		return true
	}
	names := newParameterNames(op.Parameters, nil)
	warnRenames(diags, "parameters of an action", names.names)
	for _, p := range op.Parameters {
		name := names.names[p.Name]
		pathNames[name] = struct{}{}
		// paramSchemaIR models an array query parameter as a List of the element
		// type (with fail-loud warnings for non-scalar items and non-form styles)
		// instead of silently stringifying it via mapParamType's array default,
		// keeping actions consistent with data sources.
		if !add(ir.AttributeIR{
			Name:        name,
			Parameter:   p.Name,
			Schema:      parameterSchema(p, diags),
			Description: p.Description,
			Required:    p.Required,
			Optional:    !p.Required,
		}) {
			warnSameParameter(diags, op, p, name)
		}
	}

	if op.RequestSchema != nil {
		for _, a := range requestBodyAttributes(*op.RequestSchema, diags) {
			a = disambiguateBodyCollision(a, op, pathNames, seen, diags)
			if !add(a) {
				// The body attribute's sanitized name is already taken by a
				// parameter (path params were disambiguated above, so this is a
				// query/header/cookie param) or by another body property (e.g.
				// "fooBar" and "foo_bar"). The property is dropped from the
				// config surface; surface the loss fail-loud instead of silently
				// leaving it unconfigurable.
				if diags != nil {
					*diags = append(*diags, diagnostics.Diagnostic{
						Severity: diagnostics.Warning,
						Summary:  "request-body property dropped on name collision",
						Detail: fmt.Sprintf(
							"operation %q has a request-body property that normalizes to %q, which is already "+
								"taken by a parameter or another body property; the body property is not configurable "+
								"as its own attribute. Rename it in the spec, or set it via a raw body.",
							op.OperationID, a.Name),
					})
				}
			}
		}
	}

	sort.Slice(attrs, func(i, j int) bool {
		return attrs[i].Name < attrs[j].Name
	})
	return ir.ObjectSchemaIR{Attributes: attrs}
}

// disambiguateBodyCollision renames a request-body attribute whose sanitized
// name collides with a path parameter, preserving its WireName for the request
// body key. The rename picks an unused "body_<orig>[_N]" name. It also emits a
// fail-loud Warning so the disambiguation is never silent; a non-colliding body
// attribute is returned unchanged. This is a separate helper so
// ObjectSchemaFromOperationWithDiagnostics stays under the cognitive-complexity
// budget.
func disambiguateBodyCollision(a ir.AttributeIR, op Operation, pathNames, seen map[string]struct{}, diags *diagnostics.Diagnostics) ir.AttributeIR {
	if _, isPath := pathNames[a.Name]; !isPath {
		return a
	}
	orig := a.Name
	a.Name = "body_" + orig
	for i := 2; ; i++ {
		if _, dup := seen[a.Name]; !dup {
			break
		}
		a.Name = fmt.Sprintf("body_%s_%d", orig, i)
	}
	if diags != nil {
		*diags = append(*diags, diagnostics.Diagnostic{
			Severity: diagnostics.Warning,
			Summary:  "request-body property collides with a path parameter name",
			Detail: fmt.Sprintf(
				"operation %q has a path parameter and a request-body property that both normalize to %q. "+
					"They are distinct API fields, so the body attribute is disambiguated as %q "+
					"(wire name %q preserved for the request body). Set both in the action config: "+
					"the bare attribute for the path parameter and the body_-prefixed attribute for the request body.",
				op.OperationID, orig, a.Name, a.WireName),
		})
	}
	return a
}

// requestBodyAttributes maps a request-body SchemaSpec to writable body
// attributes. An object body maps each declared property to an attribute
// (carrying WireName for the request-body key). Two degenerate shapes degrade
// to a single Dynamic `body` attribute instead of producing zero attributes,
// each with a fail-loud Warning:
//
//   - A union body (oneOf/anyOf): the flat attribute model cannot switch on
//     variants, so the body is exposed as raw JSON the practitioner sets as-is.
//   - An empty object (`type: object`, no properties): there are no named
//     fields to expose; the Dynamic body keeps the action's request body
//     configurable rather than silently absent.
//
// A non-object body (string, array, ...) also maps to the single `body`
// attribute, marked Required (a declared request body is expected to be sent)
// so the generated schema is not rejected at runtime.
func requestBodyAttributes(spec SchemaSpec, diags *diagnostics.Diagnostics) []ir.AttributeIR {
	spec.Type = strings.ToLower(strings.TrimSpace(spec.Type))
	switch spec.Type {
	case "object":
		if len(spec.OneOf) > 0 || len(spec.AnyOf) > 0 {
			if diags != nil {
				*diags = append(*diags, diagnostics.Diagnostic{
					Severity: diagnostics.Warning,
					Summary:  "union request body degraded to a Dynamic body attribute",
					Detail: "The action request body declares a oneOf/anyOf union, which the flat " +
						"attribute model cannot switch on; eidos exposes it as a single Dynamic `body` " +
						"attribute. Set the body as raw JSON and it is sent as-is.",
				})
			}
			return []ir.AttributeIR{{
				Name:        "body",
				Schema:      schemaIRFromSpec(spec),
				Description: spec.Description,
				Required:    true,
				Optional:    false,
				WholeBody:   true,
			}}
		}
		if len(spec.Properties) == 0 {
			if diags != nil {
				*diags = append(*diags, diagnostics.Diagnostic{
					Severity: diagnostics.Warning,
					Summary:  "empty object request body degraded to a Dynamic body attribute",
					Detail: "The action request body declares an object with no properties; eidos " +
						"exposes it as a single Dynamic `body` attribute so the request body stays configurable.",
				})
			}
			return []ir.AttributeIR{{
				Name:        "body",
				Schema:      schemaIRFromSpec(spec),
				Description: spec.Description,
				Required:    true,
				Optional:    false,
				WholeBody:   true,
			}}
		}
		required := make(map[string]bool, len(spec.Required))
		for _, name := range spec.Required {
			required[name] = true
		}
		attrs := make([]ir.AttributeIR, 0, len(spec.Properties))
		names := modelAttributeNames(spec.Properties)
		warnRenames(diags, "properties of a request body", names)
		for _, name := range sortedKeys(spec.Properties) {
			prop := spec.Properties[name]
			// WireName carries the original OpenAPI property name (commonly
			// camelCase, e.g. "waypointSymbol") so the generated model field
			// gets a `jsonname:"waypointSymbol"` tag and modelToJSONMap emits the
			// API's wire name as the request-body key. Without it the body key
			// falls back to the snake_case Terraform attribute name and
			// multi-word fields are reported "undefined"/Required by the API
			// (422). Single-word names where snake_case == wire name are
			// unaffected, which is why symbol/units/produce happened to work.
			attr := propertyAttribute(names[name], name, prop, schemaIRFromSpec(prop))
			attr.Required = required[name]
			attr.Optional = !required[name]
			attrs = append(attrs, attr)
		}
		sort.SliceStable(attrs, func(i, j int) bool {
			return attrs[i].Name < attrs[j].Name
		})
		return attrs
	default:
		// A non-object request body is represented as a single `body` attribute.
		// The framework requires at least one mode flag per attribute, so mark it
		// Required (a declared request body is expected to be sent) — otherwise the
		// generated schema is rejected at runtime.
		return []ir.AttributeIR{{
			Name:        "body",
			Schema:      schemaIRFromSpec(spec),
			Description: spec.Description,
			Required:    true,
			Optional:    false,
			WholeBody:   true,
		}}
	}
}

func schemaIRFromSpec(spec SchemaSpec) ir.SchemaIR {
	switch strings.ToLower(strings.TrimSpace(spec.Type)) {
	case "string":
		s := ir.SchemaIR{Type: ir.TypeString, Format: spec.Format}
		applyScalarConstraints(&s, spec)
		return s
	case "integer":
		s := ir.SchemaIR{Type: ir.TypeInt}
		applyScalarConstraints(&s, spec)
		return s
	case "number":
		s := ir.SchemaIR{Type: ir.TypeFloat}
		applyScalarConstraints(&s, spec)
		return s
	case "boolean":
		s := ir.SchemaIR{Type: ir.TypeBool}
		applyScalarConstraints(&s, spec)
		return s
	case "array":
		// Map an array body/property to a collection attribute, honoring
		// uniqueItems as a Set. Elements are mapped with the same shallow mapper
		// (not schemaIRFromSpecRecursive) so writable request-body elements do not
		// inherit the Computed flag the recursive mapper applies to nested
		// response attributes.
		if spec.Items == nil {
			return ir.SchemaIR{Type: ir.TypeDynamic}
		}
		kind := ir.List
		if spec.UniqueItems {
			kind = ir.Set
		}
		s := ir.SchemaIR{Collection: &ir.CollectionType{Kind: kind, ElementType: schemaIRFromSpec(*spec.Items)}}
		applyScalarConstraints(&s, spec)
		return s
	case "object", "":
		// Map an object body/property to nested attributes (SingleNestedAttribute)
		// or a map (MapNestedAttribute/MapAttribute) instead of degrading to a
		// bare DynamicAttribute, so action/ephemeral config schemas retain the
		// request body's structure. Nested attributes are Required/Optional per
		// the nested schema's required list, mirroring requestBodyAttributes'
		// top-level mapping. A degenerate object (no properties, no
		// additionalProperties) still degrades to Dynamic.
		if len(spec.Properties) > 0 {
			return ir.SchemaIR{Attributes: requestNestedAttributesFromSpec(spec)}
		}
		if spec.AdditionalProperties != nil {
			elem := schemaIRFromSpec(*spec.AdditionalProperties)
			s := ir.SchemaIR{Collection: &ir.CollectionType{Kind: ir.Map, ElementType: elem}}
			applyScalarConstraints(&s, spec)
			return s
		}
		return ir.SchemaIR{Type: ir.TypeDynamic}
	default:
		return ir.SchemaIR{Type: ir.TypeDynamic}
	}
}

// requestNestedAttributesFromSpec builds nested attributes for an object-typed
// request-body property, marking each Required/Optional per the nested schema's
// required list (mirroring requestBodyAttributes' top-level mapping). WireName
// carries the original property name so the generated wireNames map has it and
// modelToJSONMap emits the API's wire name as the nested request-body key.
func requestNestedAttributesFromSpec(spec SchemaSpec) []ir.AttributeIR {
	required := make(map[string]bool, len(spec.Required))
	for _, name := range spec.Required {
		required[name] = true
	}
	attrs := make([]ir.AttributeIR, 0, len(spec.Properties))
	names := attributeNames(spec.Properties)
	for _, name := range sortedKeys(spec.Properties) {
		attr := propertyAttribute(names[name], name, spec.Properties[name], schemaIRFromSpec(spec.Properties[name]))
		attr.Required = required[name]
		attr.Optional = !required[name]
		attrs = append(attrs, attr)
	}
	applyDependentRequired(attrs, spec.DependentRequired)
	return attrs
}
