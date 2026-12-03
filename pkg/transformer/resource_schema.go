package transformer

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/parser"
)

// schemaIRFromSpecRecursive converts a normalized SchemaSpec into an ir.SchemaIR
// node, recursing into array items, object properties, and additionalProperties
// so that a managed-resource schema built from a response body carries the full
// shape rather than only the shallow primitive mapping schemaIRFromSpec produces.
//
// Primitives map to the corresponding ir primitive type. Arrays map to a List
// (or Set when uniqueItems is set) whose ElementType recurses. Objects with
// properties map to an object-like SchemaIR (Attributes) whose nested attributes
// are read-only (Computed); objects with additionalProperties map to a Map
// collection. Anything unrecognized falls back to Dynamic so the generator still
// emits a valid attribute instead of failing (fail-loud is the job of the
// parser/transformer diagnostics, not the schema renderer).
func schemaIRFromSpecRecursive(spec SchemaSpec) ir.SchemaIR {
	// Union composition (oneOf/anyOf) wins over the concrete type: the variants
	// carry the alternative shapes. A discriminated union whose variants
	// merge keeps its Union (the generator renders it as one object with a
	// discriminator); any other union becomes a typed variant object.
	if len(spec.OneOf) > 0 || len(spec.AnyOf) > 0 {
		return typedUnionSchema(unionSchemaIRFromSpec(spec), spec)
	}
	return nonUnionSchemaIRFromSpec(spec)
}

// unionSchemaIRFromSpec converts a oneOf/anyOf SchemaSpec into a SchemaIR
// carrying the raw Union. Variant names come from the $ref the variant
// resolved to (RefName), so split-resources and the discriminator mapping can
// address them. The resource-root union wrapper (unionWrapperAttribute) keeps
// this form for the polymorphism strategies.
func unionSchemaIRFromSpec(spec SchemaSpec) ir.SchemaIR {
	union := &ir.UnionType{Kind: ir.OneOf}
	members := spec.OneOf
	if len(members) == 0 {
		union.Kind = ir.AnyOf
		members = spec.AnyOf
	}
	for _, m := range members {
		variant := schemaIRFromSpecRecursive(m)
		variant.Name = m.RefName
		union.Variants = append(union.Variants, variant)
	}
	if spec.Discriminator != nil {
		union.Discriminator = &ir.DiscriminatorIR{
			PropertyName: spec.Discriminator.PropertyName,
			Mapping:      spec.Discriminator.Mapping,
		}
	}
	return ir.SchemaIR{Union: union}
}

// typedUnionSchema returns s (a raw Union) unchanged when it is a
// discriminated union whose variants merge into one object — the generator
// renders that as a SingleNestedAttribute with a DiscriminatorValidator.
// Every other union becomes a VariantUnion object: one attribute per variant,
// named for the variant's $ref (or its kind: string, integer, number,
// boolean, list, map, object), of which exactly one is set. That shape is
// typed, so it can sit inside a list and round-trip, where the Dynamic
// fallback it replaces could not.
func typedUnionSchema(s ir.SchemaIR, spec SchemaSpec) ir.SchemaIR {
	if s.Union.Discriminator != nil {
		if merged, err := ApplyDynamicUnion(&s); err == nil && len(merged.Attributes) > 0 {
			return s
		}
	}
	// A single-member oneOf/anyOf is just that member, unless the others
	// recurse too deeply: then it has the type it has at the levels above.
	if len(s.Union.Variants) == 1 && !spec.CutAlternatives {
		only := s.Union.Variants[0]
		only.Name = ""
		return only
	}
	members := spec.OneOf
	if len(members) == 0 {
		members = spec.AnyOf
	}
	used := make(map[string]bool, len(s.Union.Variants))
	attrs := make([]ir.AttributeIR, 0, len(s.Union.Variants))
	for i, variant := range s.Union.Variants {
		name := variantAttributeName(variant, used)
		desc := ""
		if i < len(members) {
			desc = members[i].Description
		}
		variant.Name = ""
		attrs = append(attrs, ir.AttributeIR{
			Name:        name,
			Schema:      variant,
			Description: desc,
			Computed:    true,
		})
	}
	return ir.SchemaIR{Attributes: attrs, VariantUnion: true, CutAlternatives: spec.CutAlternatives}
}

// variantAttributeName names a union variant's attribute: the snake_cased
// $ref name when the variant has one, else its kind. A repeated name gets a
// numeric suffix (string, string_2) so every variant has its own attribute.
func variantAttributeName(v ir.SchemaIR, used map[string]bool) string {
	base := SanitizeAttributeName(ToSnakeCase(v.Name))
	if strings.TrimSpace(v.Name) == "" || base == "" {
		base = variantKindName(v)
	}
	name := base
	for n := 2; used[name]; n++ {
		name = fmt.Sprintf("%s_%d", base, n)
	}
	used[name] = true
	return name
}

// variantKindName describes a union variant by the kind of value it holds.
func variantKindName(v ir.SchemaIR) string {
	switch {
	case v.Collection != nil && v.Collection.Kind == ir.Map:
		return "map"
	case v.Collection != nil:
		return "list"
	case len(v.Attributes) > 0 || len(v.Blocks) > 0 || v.VariantUnion:
		return "object"
	}
	switch v.Type {
	case ir.TypeString:
		return "string"
	case ir.TypeInt:
		return "integer"
	case ir.TypeFloat:
		return "number"
	case ir.TypeBool:
		return "boolean"
	}
	return "value"
}

// nonUnionSchemaIRFromSpec converts a SchemaSpec without oneOf/anyOf.
func nonUnionSchemaIRFromSpec(spec SchemaSpec) ir.SchemaIR {
	switch strings.ToLower(strings.TrimSpace(spec.Type)) {
	case "string":
		s := ir.SchemaIR{Type: ir.TypeString, Format: spec.Format}
		applyScalarConstraints(&s, spec)
		return s
	case "integer":
		s := ir.SchemaIR{Type: ir.TypeInt, Format: spec.Format}
		applyScalarConstraints(&s, spec)
		return s
	case "number":
		s := ir.SchemaIR{Type: ir.TypeFloat, Format: spec.Format}
		applyScalarConstraints(&s, spec)
		return s
	case "boolean":
		s := ir.SchemaIR{Type: ir.TypeBool}
		applyScalarConstraints(&s, spec)
		return s
	case "array":
		if spec.Items == nil {
			return ir.SchemaIR{Type: ir.TypeDynamic}
		}
		elem := schemaIRFromSpecRecursive(*spec.Items)
		kind := ir.List
		if spec.UniqueItems {
			kind = ir.Set
		}
		s := ir.SchemaIR{Collection: &ir.CollectionType{Kind: kind, ElementType: elem}}
		applyScalarConstraints(&s, spec)
		return s
	case "object", "":
		if len(spec.Properties) > 0 {
			return ir.SchemaIR{Attributes: nestedAttributesFromSpec(spec)}
		}
		if spec.AdditionalProperties != nil {
			elem := schemaIRFromSpecRecursive(*spec.AdditionalProperties)
			s := ir.SchemaIR{Collection: &ir.CollectionType{Kind: ir.Map, ElementType: elem}}
			applyScalarConstraints(&s, spec)
			return s
		}
		return ir.SchemaIR{Type: ir.TypeDynamic}
	}
	return ir.SchemaIR{Type: ir.TypeDynamic}
}

// applyScalarConstraints copies the scalar constraints carried on a SchemaSpec
// (populated from the parser's schema by applyConstraintsFromParser) onto the
// converted ir.SchemaIR so the generator can emit framework validators
// (OneOf/Between/LengthBetween/RegexMatches and the custom
// exclusive-bound/multipleOf validators). Without this copy every constraint
// declared on a property or array element is silently dropped during
// SchemaSpec→SchemaIR conversion.
func applyScalarConstraints(s *ir.SchemaIR, spec SchemaSpec) {
	s.EnumValues = spec.Enum
	s.Const = spec.Const
	s.Example = spec.Example
	s.Pattern = spec.Pattern
	s.MinLength = spec.MinLength
	s.MaxLength = spec.MaxLength
	s.Minimum = spec.Minimum
	s.Maximum = spec.Maximum
	s.ExclusiveMinimum = spec.ExclusiveMinimum
	s.ExclusiveMaximum = spec.ExclusiveMaximum
	s.MultipleOf = spec.MultipleOf
	s.MinItems = spec.MinItems
	s.MaxItems = spec.MaxItems
	s.MinProperties = spec.MinProperties
	s.MaxProperties = spec.MaxProperties
	if len(spec.Not) > 0 {
		s.Not = &ir.SchemaIR{EnumValues: spec.Not}
	}
	if spec.PropertyNames != nil {
		names := schemaIRFromSpecRecursive(*spec.PropertyNames)
		s.PropertyNames = &names
	}
}

// nestedAttributesFromSpec builds the nested attribute list for an object-typed
// SchemaSpec. Nested attributes are read-only (Computed) by default; a managed
// resource's writable nested surface is reconciled against the request body
// after the fact by reconcileNestedRequestFlags, which promotes request-required
// nested fields to Required/Optional so the practitioner can supply them on
// create. Deeper nesting that the request does not carry stays Computed
// (server-managed).
func nestedAttributesFromSpec(spec SchemaSpec) []ir.AttributeIR {
	attrs := make([]ir.AttributeIR, 0, len(spec.Properties))
	names := attributeNames(spec.Properties)
	for _, name := range sortedKeys(spec.Properties) {
		prop := spec.Properties[name]
		attr := propertyAttribute(names[name], name, prop, schemaIRFromSpecRecursive(prop))
		attr.Computed = true
		attrs = append(attrs, attr)
	}
	applyDependentRequired(attrs, spec.DependentRequired)
	return attrs
}

// reconcileNestedRequestFlags walks the nested attributes within a managed
// resource attribute's schema and re-derives their Required/Optional/Computed
// flags from the matching request-body property, mirroring the top-level
// reconciliation in ManagedResourceSchema. nestedAttributesFromSpec marks
// every nested attribute Computed, which is correct for response-only shapes but
// wrong for objects the practitioner must supply on create: a request-required
// nested field becomes Required, a request-optional field becomes Optional, and
// only request-absent fields stay Computed. The type structure is unchanged; only
// the flags are corrected.
//
// responseEchoes reports whether the response also returns this attribute (and
// thus its nested children). When true (the attribute is in the state shape), an
// optional request field is Optional+Computed: the practitioner may set it and the
// provider may repopulate it after apply. When false (a request-only
// attribute the response does not echo), an optional request field is Optional
// only — the server never returns it, so Computed would leave the framework
// expecting a value the provider cannot supply, causing inconsistency after
// apply. Required fields are Required either way; request-absent fields are
// Computed only when the response echoes the parent (otherwise they cannot
// occur, since a request-only attribute's children all come from the request).
//
// requestProp is the request body's version of the attribute; a requestProp with
// no Properties/Items means the request does not carry nested shape for this
// attribute, so its nested children keep their existing flags.
func reconcileNestedRequestFlags(s *ir.SchemaIR, requestProp SchemaSpec, responseEchoes bool) {
	if s == nil {
		return
	}
	useRequestConstraints(s, requestProp)
	// Descend through collections to the element schema, matching the request
	// property's items (array) or additionalProperties (map). A collection
	// element inherits the parent's response-echo status: the response returns
	// the element only if it returns the enclosing collection.
	// A variant object reconciles each alternative against the request's
	// matching oneOf/anyOf member: every variant is an Optional input (the
	// generated validator requires exactly one to be set) and its nested
	// shape follows that member's request schema.
	if s.VariantUnion {
		reconcileVariantUnionFlags(s, requestProp, responseEchoes)
		return
	}
	if s.Collection != nil {
		if s.Collection.Kind == ir.Map {
			if requestProp.AdditionalProperties != nil {
				reconcileNestedRequestFlags(&s.Collection.ElementType, *requestProp.AdditionalProperties, responseEchoes)
			}
			return
		}
		if requestProp.Items != nil {
			reconcileNestedRequestFlags(&s.Collection.ElementType, *requestProp.Items, responseEchoes)
		}
		return
	}
	if len(s.Attributes) == 0 || len(requestProp.Properties) == 0 {
		return
	}
	reqProps := make(map[string]struct{}, len(requestProp.Properties))
	for n := range requestProp.Properties {
		reqProps[n] = struct{}{}
	}
	reqRequired := make(map[string]bool, len(requestProp.Required))
	for _, n := range requestProp.Required {
		reqRequired[n] = true
	}
	for i := range s.Attributes {
		a := &s.Attributes[i]
		_, inReq := reqProps[a.WireName]
		switch {
		case requestProp.Properties[a.WireName].ReadOnly:
			// The server assigns the value, even if the property is required:
			// that only means that responses always have it.
			a.Required, a.Optional, a.Computed = false, false, true
			continue
		case reqRequired[a.WireName]:
			a.Required = true
			a.Optional = false
			a.Computed = false
		case inReq:
			a.Optional = true
			a.Required = false
			// When the response also returns this field, the provider may
			// repopulate it after apply. A request-only attribute's child
			// is never server-populated, so it stays Optional only.
			a.Computed = responseEchoes
		default:
			// A request-absent nested field is server-managed only when the
			// response returns the parent; a request-only attribute has no such
			// children (they all come from the request), so this arm is unreachable
			// there but kept defensive.
			a.Computed = responseEchoes
			a.Optional = false
			a.Required = false
		}
		// Recurse into the child's nested schema against the request's child,
		// propagating the response-echo status. An x-terraform-force-new marker
		// declared on the request's copy of the property counts too.
		if child, ok := requestProp.Properties[a.WireName]; ok {
			a.ForceNew = a.ForceNew || child.ForceNew
			applyPropertyFlags(a, child)
			reconcileNestedRequestFlags(&a.Schema, child, responseEchoes)
		}
	}
	appendNestedRequestAttributes(s, requestProp, reqRequired)
	applyDependentRequired(s.Attributes, requestProp.DependentRequired)
	if !responseEchoes {
		// Nobody would ever set these: not the configuration, because they
		// are read-only, and not a response, because there is none.
		s.Attributes = slices.DeleteFunc(s.Attributes, func(a ir.AttributeIR) bool { return a.ComputedOnly() })
	}
}

// appendNestedRequestAttributes adds the nested inputs that the response does
// not return, such as passwords. They are never computed.
func appendNestedRequestAttributes(s *ir.SchemaIR, requestProp SchemaSpec, required map[string]bool) {
	known := make(map[string]bool, len(s.Attributes))
	used := nameSet{}
	for _, a := range s.Attributes {
		known[a.WireName] = true
		used.add(a.Name)
	}
	for _, name := range sortedKeys(requestProp.Properties) {
		prop := requestProp.Properties[name]
		if known[name] || prop.ReadOnly {
			continue
		}
		attr := propertyAttribute(used.unused(SanitizeAttributeName(name)), name, prop, schemaIRFromSpecRecursive(prop))
		attr.Required, attr.Optional = required[name], !required[name]
		attr.WireDirection = ir.WireRequest
		reconcileNestedRequestFlags(&attr.Schema, prop, false)
		s.Attributes = append(s.Attributes, attr)
	}
	slices.SortStableFunc(s.Attributes, func(a, b ir.AttributeIR) int { return strings.Compare(a.WireName, b.WireName) })
}

// reconcileVariantUnionFlags is reconcileNestedRequestFlags for a variant
// object: each alternative is matched to the request's oneOf/anyOf member at
// the same position.
func reconcileVariantUnionFlags(s *ir.SchemaIR, requestProp SchemaSpec, responseEchoes bool) {
	members := requestProp.OneOf
	if len(members) == 0 {
		members = requestProp.AnyOf
	}
	if len(members) == 0 {
		return
	}
	for i := range s.Attributes {
		a := &s.Attributes[i]
		a.Required = false
		a.Optional = true
		a.Computed = responseEchoes
		if i < len(members) {
			reconcileNestedRequestFlags(&a.Schema, members[i], responseEchoes)
		}
	}
}

// applyManagedAttributeFlags sets the Required/Optional/Computed flags on a
// managed-resource attribute derived from a response property, reconciling it
// against the create request body so writable inputs stay writable and
// server-assigned identifiers stay Computed. inRequest reports whether the
// property appears in the create request body; requestRequired is the request
// body's required-property set; requestSpec is the create request body schema
// (nil when there is no request body), used to reconcile nested children. It
// returns true when the attribute is the resource identifier ("id"), so the
// caller can track whether the state shape already carries an id.
func applyManagedAttributeFlags(
	attr *ir.AttributeIR,
	name, snake string,
	inRequest bool,
	requestRequired map[string]bool,
	requestSpec *SchemaSpec,
) bool {
	// State-shape attributes are always echoed by the response, so an optional
	// input the response also returns is Optional+Computed: the practitioner may
	// set it, and the provider may populate it from the server (a create/read
	// response that carries the field must not be "inconsistent after apply" just
	// because the practitioner left it unset).
	switch {
	case requestRequired[name]:
		attr.Required = true
	case inRequest:
		attr.Optional = true
		attr.Computed = true
	default:
		attr.Computed = true
	}
	// A request-body property is a value the generated CRUD body sends, so a
	// computed_attributes override must not be able to make it Computed-only
	// (the request would send a value the practitioner can never supply).
	attr.RequestInput = inRequest || requestRequired[name]
	// A server-assigned identifier is Computed even when the request body
	// happens to list it; the provider must not require the practitioner to
	// supply the id on create. A practitioner-set identifier — one the create
	// request body declares — keeps its Required/Optional semantics so
	// resources whose name is set on create are distinguished from
	// server-assigned ids.
	if (snake == "id" || name == "id") && !inRequest && !requestRequired[name] {
		attr.Required = false
		attr.Optional = false
		attr.Computed = true
	}
	// Reconcile nested children against the request body so writable nested
	// fields (required/optional in the request body) are Required/Optional
	// rather than unconditionally Computed. Only attributes the request body
	// carries can expose writable nested fields; response-only attributes keep
	// their Computed nested children (server-managed).
	if requestSpec != nil {
		if reqProp, ok := requestSpec.Properties[name]; ok {
			reconcileNestedRequestFlags(&attr.Schema, reqProp, true)
		}
	}
	return snake == "id" || name == "id"
}

// ManagedResourceSchema builds the object schema for a managed resource inferred
// from a complete CRUD group, plus the name of the attribute that identifies an
// instance (the resource's ID attribute). The state shape is taken from the Read
// response (the canonical representation of a single instance); when the Read
// response has no body it falls back to the Create response, then the Create
// request body. Each top-level attribute is reconciled against the Create request
// body so writable inputs are Required/Optional and server-assigned fields are
// Computed.
//
// The returned idAttribute is "" when the state shape has an "id" property (the
// generator defaults the ID attribute to "id"); otherwise it is the path-derived
// identifier name from the CRUD group's IDInfo, and a synthetic Computed string
// attribute of that name is added so the generator's ID-field lookup succeeds and
// wired Read/Delete path substitution resolves.
func ManagedResourceSchema(c ResourceCRUD) (ir.ObjectSchemaIR, string) {
	return ManagedResourceSchemaWithDiagnostics(c, nil, false, false)
}

// ManagedResourceSchemaWithDiagnostics is ManagedResourceSchema that appends
// fail-loud diagnostics to diags (a nil diags is allowed and simply suppresses
// emission). It emits a Warning when two distinct properties sanitize to the
// same Terraform attribute name (e.g. "fooBar" and "foo_bar") and one of them
// gets another one.
//
// skipUserSettableID suppresses the user-settable-identifier preference
// (userSettableIdentifier) so the synthetic Computed placeholder named for the
// path parameter is always added. The API layer passes true when a
// resource_override explicitly configures the identifier (id_attribute or
// import_format): the practitioner has chosen the ID attribute, so eidos must
// not guess a different one and leave the override referencing an attribute the
// schema no longer carries.
//
// childRead marks a child resource whose read is a parent GET (read_collection_path):
// the state shape is derived from the create request body instead of the read
// response, and path parameters are folded into the schema as Required
// attributes so the generated CRUD paths can be filled from state.
func ManagedResourceSchemaWithDiagnostics(c ResourceCRUD, diags *diagnostics.Diagnostics, skipUserSettableID, childRead bool) (ir.ObjectSchemaIR, string) {
	stateSpec := resourceStateSpec(c, childRead)

	// A top-level oneOf/anyOf response (the instance itself is a union, e.g.
	// Pet = oneOf[Cat, Dog]) cannot flatten into a concrete attribute set.
	// Surface it as a single Computed wrapper attribute carrying the union
	// — named for the schema's $ref — so the dynamic-union strategy renders it
	// as a discriminated SingleNestedAttribute and split-resources can address
	// it by schema name.
	if union := topLevelUnionSpec(stateSpec); union != nil {
		return ir.ObjectSchemaIR{Attributes: []ir.AttributeIR{unionWrapperAttribute(*union)}}, ""
	}

	idAttribute := strings.TrimSpace(c.ID.AttributeName)
	if idAttribute == "" {
		idAttribute = "id"
	}

	formData := createFormDataParams(c.Create)
	if resourceSchemaEmpty(stateSpec, formData) {
		// No response or request body to derive a schema from: the resource has
		// no fields to populate, so an identifier attribute here would be a
		// synthetic placeholder that path substitution would fill with an
		// unpopulated (null) value — a dishonest wired body. Return an empty
		// schema with no identifier so the resource stays honestly scaffolded
		// rather than wiring with an unpopulated id.
		return ir.ObjectSchemaIR{}, ""
	}
	if stateSpec == nil {
		stateSpec = &SchemaSpec{}
	}

	requestSpec := (*SchemaSpec)(nil)
	if c.Create != nil && c.Create.RequestSchema != nil {
		requestSpec = c.Create.RequestSchema
	}
	requestSpec = mergeUpdateRequestSpec(requestSpec, c.Update)
	var wirePaths map[string]string
	var ambiguousNested map[string]bool
	stateSpec, requestSpec, wirePaths, ambiguousNested = promoteNestedPathParameters(stateSpec, requestSpec, c, diags)
	requestProps, requestRequired := requestPropertySets(requestSpec, formData)
	// requestOnly holds the properties of the state that get an attribute of
	// their own for the request.
	requestOnly := map[string]bool{}

	names := managedAttributeNames(stateSpec, requestProps)
	warnRenames(diags, "properties of a managed resource", names)

	attrs := make([]ir.AttributeIR, 0, len(names))
	hasID := false
	for _, name := range sortedKeys(stateSpec.Properties) {
		prop := stateSpec.Properties[name]
		snake := names[name]
		attr := propertyAttribute(snake, name, prop, schemaIRFromSpecRecursive(prop))
		attr.WirePath = wirePaths[name]
		_, inRequest := requestProps[name]
		if inRequest && separateResponse(&attr, prop, requestSpec, idAttribute, names, diags) {
			attrs = append(attrs, attr)
			requestOnly[name] = true
			continue
		}
		applyRequestProperty(&attr, requestSpec)
		if applyManagedAttributeFlags(&attr, name, snake, inRequest, requestRequired, requestSpec) {
			hasID = true
		}
		attrs = append(attrs, attr)
	}

	// formData params not present in the response shape are write-only inputs;
	// emit them as Required/Optional attributes so the wired form-encoded create
	// body has a model field to read. They are never Computed (the server does
	// not return them). A non-primitive formData type (e.g. file upload) maps to
	// Dynamic; the generator treats a Dynamic formData attribute as unmapped and
	// keeps the operation honestly scaffolded, so the body is not wired with a
	// field it cannot form-encode. The transformer emits a
	// fail-loud warning for non-primitive formData so it is not silently dropped.
	attrs = appendFormDataOnlyAttributes(attrs, formData, requestRequired, names)
	// JSON request-body inputs the response does not echo are write-only inputs;
	// emit them as Required/Optional attributes so the wired create body has a
	// model field to read. Without this, a resource whose read response
	// wraps its payload (e.g. library elements: {result: {...}}) exposes no
	// writable attributes and cannot be configured.
	attrs = appendRequestOnlyAttributes(attrs, requestSpec, requestRequired, stateSpec, names, requestOnly)
	if requestSpec != nil {
		applyDependentRequired(attrs, requestSpec.DependentRequired)
	}
	applyDependentRequired(attrs, stateSpec.DependentRequired)
	// Query and header parameters on create/read/update/delete are inputs the
	// generated request always sends when required. Fold them into the schema
	// so a required query or header param is Required rather than silently
	// Optional+Computed from a readOnly body echo of the same name.
	attrs = reconcileOperationParameters(attrs, c, childRead, diags)
	attrs = appendDeleteInputs(attrs, c.Delete)

	resolvedID := idAttribute
	if hasID {
		// The state shape carries an "id" property; let the generator default to
		// "id" rather than the path-parameter name (e.g. "pet_id" for {petId}),
		// which would not match the response field and would disable wiring. The
		// id attribute already in attrs carries the response field's real type.
		resolvedID = ""
	} else {
		// No "id" property in the state shape. When the path-parameter name (e.g.
		// "username" for {username}) is itself a top-level response property, that
		// real attribute already supplies the identifier — do not add a duplicate
		// synthetic. Only when no attribute with the identifier name exists do we
		// consider a synthetic Computed string so path substitution can resolve
		// against an identifier populated via the create request or a Location
		// header.
		alreadyPresent := false
		for _, a := range attrs {
			if a.Name == idAttribute {
				alreadyPresent = true
				break
			}
		}
		if !alreadyPresent && !ambiguousNested[idAttribute] {
			// Prefer a practitioner-supplied identifier over the synthetic
			// placeholder (see resolveIdentifierAttribute). skipUserSettableID (an
			// explicit id_attribute/import_format override) disables the preference
			// so the override's chosen attribute stays in the schema.
			resolvedID, attrs = resolveIdentifierAttribute(attrs, c, stateSpec, requestSpec, idAttribute, skipUserSettableID)
		}
	}

	// PUT-as-create (upsert): the practitioner must supply the identifier in the
	// request URI, so the identifier attribute is Required (user-settable). A
	// POST-create resource's id is server-assigned (Computed), but a PUT-as-create
	// resource's id comes from the path the practitioner controls; the generated
	// Create body substitutes the plan's identifier into the path placeholder, so
	// a Computed id would emit a PUT /pets/ with a null value — a dishonest wired
	// body. Forcing the identifier Required is what makes the wired body honest.
	// This runs after the id-Computed logic above so it overrides it, and is gated
	// on Create.Method == PUT so POST-create resources are byte-identical. The
	// identifier is the "id" attribute when the state shape carries one (hasID),
	// else the path-parameter-named attribute (idAttribute) or its synthetic.
	if c.Create != nil && c.Create.Method == MethodPut {
		forcePutAsCreateIdentifiers(&attrs, c, hasID, idAttribute)
	}

	attrs = addParentAttributes(attrs, c, requestSpec, childRead)

	sort.Slice(attrs, func(i, j int) bool { return attrs[i].Name < attrs[j].Name })
	return ir.ObjectSchemaIR{Attributes: attrs}, resolvedID
}

// separateResponse turns attr, the attribute of the response property prop,
// into one that is only for the response, and reports whether it did. It does
// so if the request has a property of the same name but with another type,
// unless the property identifies the resource.
func separateResponse(attr *ir.AttributeIR, prop SchemaSpec, requestSpec *SchemaSpec, idAttribute string, names map[string]string, diags *diagnostics.Diagnostics) bool {
	if requestSpec == nil || !conflictingShapes(prop, requestSpec.Properties[attr.WireName]) {
		return false
	}
	identifies := attr.Name == "id" || attr.Name == idAttribute
	warnConflictingShapes(diags, attr.WireName, attr.Name, identifies)
	if identifies {
		return false
	}
	attr.Name = unusedAttributeName(attr.Name+"_response", names)
	attr.Computed = true
	attr.WireDirection = ir.WireResponse
	return true
}

// applyRequestProperty adds what the request says about the property of attr.
func applyRequestProperty(attr *ir.AttributeIR, requestSpec *SchemaSpec) {
	if requestSpec == nil {
		return
	}
	request := requestSpec.Properties[attr.WireName]
	attr.ForceNew = attr.ForceNew || request.ForceNew
	applyPropertyFlags(attr, request)
	if attr.Description == "" {
		// A common split: the create request body carries the prose and the
		// response schema is a bare echo. resourceStateSpec prefers the
		// response, so without this the documented half is lost.
		attr.Description = request.Description
	}
}

// managedAttributeNames names the attributes for the properties of the state
// and of the request body.
func managedAttributeNames(stateSpec *SchemaSpec, requestProps map[string]struct{}) map[string]string {
	properties := maps.Clone(requestProps)
	for name := range stateSpec.Properties {
		properties[name] = struct{}{}
	}
	return modelAttributeNames(properties)
}

// unusedAttributeName returns base, or base with a number, so that it is not
// one of names.
func unusedAttributeName(base string, names map[string]string) string {
	used := nameSet{"": false}
	for _, name := range names {
		used.add(name)
	}
	return used.unused(base)
}

// markRenamedPathParam records the placeholder a renamed parent path
// parameter attribute supplies. The attribute is never in the response, so
// its wire name is cleared and response mapping does not target it.
func markRenamedPathParam(a *ir.AttributeIR, renamed bool, placeholder string) {
	if !renamed {
		return
	}
	a.WireName = ""
	a.PathPlaceholder = placeholder
}

// responseHasServerAssigned reports whether response carries a property
// whose attribute name is snake and that the server assigns (readOnly, or the
// conventional id).
func responseHasServerAssigned(response *SchemaSpec, snake string) bool {
	if response == nil {
		return false
	}
	for propName, prop := range response.Properties {
		if SanitizeAttributeName(propName) == snake && (snake == "id" || prop.ReadOnly) {
			return true
		}
	}
	return false
}

// dataSourceParamAttributeName returns the attribute name a data source
// parameter maps to and whether it is a renamed parent path parameter.
func dataSourceParamAttributeName(p Parameter, renames map[string]string, names *parameterNames) (string, bool) {
	if strings.EqualFold(p.In, "path") {
		if renamed, ok := renames[p.Name]; ok {
			return renamed, true
		}
	}
	return names.names[p.Name], false
}

// isInputParameter reports whether p becomes an attribute of a data source or
// of the configuration of a list resource.
func isInputParameter(p Parameter) bool {
	switch strings.ToLower(p.In) {
	case "path", "query", "header", "cookie":
		return true
	}
	return false
}

// warnSameParameter reports that p shares its attribute with a parameter of
// the same name in another location.
func warnSameParameter(diags *diagnostics.Diagnostics, op Operation, p Parameter, attribute string) {
	(*schemaReport)(nil).add(diags, diagnostics.Warning, parser.SourceLocation{}, "Parameters with the same name share an attribute",
		fmt.Sprintf("Operation %q has several parameters with the name %q in different locations. "+
			"The %s parameter and the one before it both get the value of the attribute %q.", op.OperationID, p.Name, p.In, attribute))
}

// sameAttributeType reports whether the attribute of a parameter can hold the
// value of a response property too. Any two single values are similar enough,
// because a parameter is sent as text.
func sameAttributeType(parameter, property ir.SchemaIR) bool {
	single := func(s ir.SchemaIR) bool {
		return s.Type != "" && s.Type != ir.TypeDynamic && s.Type != ir.TypeNull && s.Collection == nil
	}
	if parameter.Collection != nil && property.Collection != nil {
		return parameter.Collection.Kind == property.Collection.Kind &&
			parameter.Collection.ElementType.Type == property.Collection.ElementType.Type && single(property.Collection.ElementType)
	}
	return single(parameter) && single(property)
}

// pathParameterNamed returns the first path parameter named name across ops
// (zero value when none declares it, which maps to a string attribute).
func pathParameterNamed(ops []*Operation, name string) Parameter {
	for _, op := range ops {
		if op == nil {
			continue
		}
		for _, p := range op.Parameters {
			if strings.EqualFold(p.In, "path") && p.Name == name {
				return p
			}
		}
	}
	return Parameter{Name: name, In: "path", Type: "string"}
}

// parentPathParamRenames maps parent path placeholders — those followed by
// more path segments, e.g. {id} in /projects/{id}/members/{userId} — whose
// attribute name is generic (genericNames) or collides (per collides) to a
// name qualified by the preceding literal segment, singularized: {id} after
// "projects" becomes project_id. A placeholder with no preceding literal
// segment is left alone. The result is deterministic for a given input.
func parentPathParamRenames(paths []string, collides func(snake string) bool) map[string]string {
	out := map[string]string{}
	for _, path := range paths {
		segments := strings.Split(strings.Trim(path, "/"), "/")
		prevLiteral := ""
		for i, seg := range segments {
			if !strings.HasPrefix(seg, "{") || !strings.HasSuffix(seg, "}") {
				prevLiteral = seg
				continue
			}
			ph := strings.TrimSuffix(strings.TrimPrefix(seg, "{"), "}")
			if i == len(segments)-1 || prevLiteral == "" {
				continue
			}
			if _, done := out[ph]; done {
				continue
			}
			snake := SanitizeAttributeName(ph)
			if slices.Contains(genericNames, snake) || collides(snake) {
				out[ph] = qualifiedParentName(prevLiteral, snake)
			}
		}
	}
	return out
}

// AddCreateResponseAttributes appends create-response-only properties to a
// managed resource schema as Computed attributes. The schema builder derives
// the state shape from the read response (resourceStateSpec), so a property
// the create response returns but the read does not echo is dropped — e.g. an
// activation id returned by POST but absent from the collection read. An
// override can name such properties (include_create_response_attributes) so
// the resource can track and delete the instance. A named property already
// present (by sanitized name) is skipped; one absent from the create response
// is surfaced fail-loud, never silently dropped.
func AddCreateResponseAttributes(schema *ir.ObjectSchemaIR, createResponse *SchemaSpec, names []string, diags *diagnostics.Diagnostics) {
	if schema == nil || createResponse == nil || len(names) == 0 {
		return
	}
	seen := make(map[string]bool, len(schema.Attributes))
	for _, a := range schema.Attributes {
		seen[a.Name] = true
	}
	for _, name := range names {
		prop, ok := createResponse.Properties[name]
		if !ok {
			if diags != nil {
				*diags = diags.Append(diagnostics.Diagnostic{
					Severity: diagnostics.Warning,
					Summary:  "include_create_response_attributes names a property absent from the create response",
					Detail:   fmt.Sprintf("The create response has no property %q, so the attribute is not added to the schema.", name),
				})
			}
			continue
		}
		snake := SanitizeAttributeName(name)
		if seen[snake] {
			continue
		}
		seen[snake] = true
		schema.Attributes = append(schema.Attributes, ir.AttributeIR{
			Name:        snake,
			WireName:    name,
			Schema:      schemaIRFromSpecRecursive(prop),
			Description: prop.Description,
			Computed:    true,
			ForceNew:    prop.ForceNew,
		})
	}
}

// resourceSchemaEmpty reports whether a resource has no schema to derive: no
// response properties and no formData inputs. A multipart/form-data create
// (e.g. a binary file upload whose read response is a scalar octet-stream body)
// is the exception — its formData fields are the resource's writable inputs, so
// the schema is derived from them even though the read response has no JSON
// properties.
func resourceSchemaEmpty(stateSpec *SchemaSpec, formData []Parameter) bool {
	return (stateSpec == nil || len(stateSpec.Properties) == 0) && len(formData) == 0
}

type nestedPathPromotion struct {
	parent string
	child  string
}

// promoteNestedPathParameters promotes a primitive response property nested
// one object level below the resource into a top-level Terraform attribute when
// it uniquely matches a path parameter. The generated JSON mapper uses the
// returned wire path to keep request and response payloads nested on the API
// wire. Existing top-level properties win, and ambiguous nested matches are
// warned and left unpromoted so path substitution cannot guess.
func promoteNestedPathParameters(stateSpec, requestSpec *SchemaSpec, c ResourceCRUD, diags *diagnostics.Diagnostics) (*SchemaSpec, *SchemaSpec, map[string]string, map[string]bool) {
	if stateSpec == nil || len(stateSpec.Properties) == 0 {
		return stateSpec, requestSpec, nil, nil
	}

	topLevel := make(map[string]bool, len(stateSpec.Properties))
	for name := range stateSpec.Properties {
		topLevel[SanitizeAttributeName(name)] = true
	}

	parents := make([]string, 0, len(stateSpec.Properties))
	for name := range stateSpec.Properties {
		parents = append(parents, name)
	}
	sort.Strings(parents)

	promotions := map[string]nestedPathPromotion{}
	ambiguous := map[string]bool{}
	for _, param := range resourcePathParameterNames(c) {
		attrName := SanitizeAttributeName(param)
		if topLevel[attrName] {
			continue
		}
		if skipNestedPathPromotion(c, param, stateSpec) {
			continue
		}

		candidates := nestedPathCandidates(stateSpec, parents, attrName)

		switch len(candidates) {
		case 1:
			promotions[attrName] = candidates[0]
		case 0:
			continue
		default:
			ambiguous[attrName] = true
			if diags == nil {
				continue
			}
			paths := make([]string, 0, len(candidates))
			for _, candidate := range candidates {
				paths = append(paths, candidate.parent+"."+candidate.child)
			}
			*diags = diags.Append(diagnostics.Diagnostic{
				Severity: diagnostics.Warning,
				Summary:  "ambiguous nested path parameter",
				Detail: fmt.Sprintf(
					"path parameter %q matches multiple one-level response properties (%s); none was promoted, so generated CRUD will remain unwired unless an explicit top-level identity is provided",
					param, strings.Join(paths, ", "),
				),
			})
		}
	}
	if len(promotions) == 0 {
		return stateSpec, requestSpec, nil, ambiguous
	}

	wirePaths := make(map[string]string, len(promotions))
	for _, promotion := range promotions {
		wirePaths[promotion.child] = promotion.parent
	}
	return promoteNestedProperties(stateSpec, promotions), promoteNestedProperties(requestSpec, promotions), wirePaths, ambiguous
}

// skipNestedPathPromotion reports whether a path parameter should not be
// promoted from a nested response object. A simple-id resource's identity path
// parameter is already resolved by the generator's id-attribute fallback (the
// resource id is substituted into the URL), so promoting a same-named nested
// property would only add a spurious top-level attribute — e.g. spacetraders'
// Ship: the {shipSymbol} path parameter is the ship's symbol, echoed top-level
// as "symbol", while the nested "cooldown.shipSymbol" is a transient cooldown
// field. When a top-level primitive property plausibly represents the path
// parameter (exact, suffix, or prefix name match), the promotion is skipped and
// the id fallback resolves the segment. Composite identities keep promoting:
// their id fallback is suppressed, so nested identity parameters must be lifted.
func skipNestedPathPromotion(c ResourceCRUD, param string, stateSpec *SchemaSpec) bool {
	if c.ID.Kind != IDSimple || len(c.ID.ParameterNames) != 1 {
		return false
	}
	if SanitizeAttributeName(c.ID.ParameterNames[0]) != SanitizeAttributeName(param) {
		return false // not the identity path parameter
	}
	lower := strings.ToLower(param)
	for name, prop := range stateSpec.Properties {
		if !primitiveSchemaSpec(prop) {
			continue
		}
		n := strings.ToLower(name)
		if n == lower || strings.HasSuffix(lower, n) || strings.HasPrefix(lower, n) {
			return true
		}
	}
	return false
}

// nestedPathCandidates returns the one-level response properties whose
// sanitized name matches attrName, as parent.child promotions. Extracted from
// promoteNestedPathParameters so the candidate scan stays a single concern.
func nestedPathCandidates(stateSpec *SchemaSpec, parents []string, attrName string) []nestedPathPromotion {
	var candidates []nestedPathPromotion
	for _, parent := range parents {
		wrapper := stateSpec.Properties[parent]
		children := make([]string, 0, len(wrapper.Properties))
		for child := range wrapper.Properties {
			children = append(children, child)
		}
		sort.Strings(children)
		for _, child := range children {
			if SanitizeAttributeName(child) != attrName || !primitiveSchemaSpec(wrapper.Properties[child]) {
				continue
			}
			candidates = append(candidates, nestedPathPromotion{parent: parent, child: child})
		}
	}
	return candidates
}

func resourcePathParameterNames(c ResourceCRUD) []string {
	names := make(map[string]string, len(c.ID.ParameterNames))
	for _, name := range c.ID.ParameterNames {
		names[SanitizeAttributeName(name)] = name
	}
	for _, op := range []*Operation{c.Create, c.Read, c.Update, c.Delete} {
		if op == nil {
			continue
		}
		for _, param := range op.Parameters {
			if strings.EqualFold(param.In, "path") {
				names[SanitizeAttributeName(param.Name)] = param.Name
			}
		}
	}
	keys := make([]string, 0, len(names))
	for key := range names {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, names[key])
	}
	return out
}

func primitiveSchemaSpec(spec SchemaSpec) bool {
	mapped := schemaIRFromSpecRecursive(spec)
	if mapped.Collection != nil || mapped.Union != nil || len(mapped.Attributes) > 0 || len(mapped.Blocks) > 0 {
		return false
	}
	switch mapped.Type {
	case ir.TypeString, ir.TypeInt, ir.TypeFloat, ir.TypeBool:
		return true
	default:
		return false
	}
}

func promoteNestedProperties(spec *SchemaSpec, promotions map[string]nestedPathPromotion) *SchemaSpec {
	if spec == nil {
		return nil
	}
	out := *spec
	out.Required = append([]string(nil), spec.Required...)
	out.Properties = make(map[string]SchemaSpec, len(spec.Properties)+len(promotions))
	for name, prop := range spec.Properties {
		out.Properties[name] = prop
	}

	keys := make([]string, 0, len(promotions))
	for key := range promotions {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		promotion := promotions[key]
		wrapper, ok := out.Properties[promotion.parent]
		if !ok {
			continue
		}
		child, ok := wrapper.Properties[promotion.child]
		if !ok {
			continue
		}

		wrapper.Properties = cloneSchemaProperties(wrapper.Properties)
		wrapper.Required = append([]string(nil), wrapper.Required...)
		delete(wrapper.Properties, promotion.child)
		wrapper.Required = removeRequiredName(wrapper.Required, promotion.child)
		out.Properties[promotion.child] = child
		if requiredName(out.Required, promotion.parent) && requiredName(spec.Properties[promotion.parent].Required, promotion.child) {
			out.Required = appendRequiredName(out.Required, promotion.child)
		}
		if len(wrapper.Properties) == 0 && wrapper.AdditionalProperties == nil && len(wrapper.OneOf) == 0 && len(wrapper.AnyOf) == 0 {
			delete(out.Properties, promotion.parent)
			out.Required = removeRequiredName(out.Required, promotion.parent)
		} else {
			out.Properties[promotion.parent] = wrapper
		}
	}
	return &out
}

func cloneSchemaProperties(properties map[string]SchemaSpec) map[string]SchemaSpec {
	out := make(map[string]SchemaSpec, len(properties))
	for name, prop := range properties {
		out[name] = prop
	}
	return out
}

func requiredName(required []string, name string) bool {
	for _, candidate := range required {
		if candidate == name {
			return true
		}
	}
	return false
}

func appendRequiredName(required []string, name string) []string {
	if requiredName(required, name) {
		return required
	}
	return append(required, name)
}

func removeRequiredName(required []string, name string) []string {
	out := required[:0]
	for _, candidate := range required {
		if candidate != name {
			out = append(out, candidate)
		}
	}
	return out
}

// resolveIdentifierAttribute decides how a resource whose response lacks an
// attribute named for the path parameter gets its identifier. It prefers a
// practitioner-supplied identifier: when the response echoes the identifier
// under a different name than the path parameter (e.g. {serverAlias} with a
// response "alias" field), the synthetic would never be populated by the create
// response and the import would reference a value the practitioner cannot know.
// If a top-level create-body attribute's name relates to the path parameter
// (case-insensitive exact, suffix, or prefix match) and the response echoes it,
// that attribute is the identifier the practitioner supplies; it is returned as
// the resolved ID so the read substitutes it into the path and the import
// references it. When no such attribute exists the synthetic Computed
// placeholder named for the path parameter is appended (carrying the path
// parameter's description when the spec documents it), keeping the resource
// honest rather than guessing an identifier (e.g. a server-assigned id like
// {policyId} with no matching input). skipUserSettableID (an explicit
// id_attribute/import_format override) disables the preference so the
// override's chosen attribute stays in the schema.
func resolveIdentifierAttribute(attrs []ir.AttributeIR, c ResourceCRUD, stateSpec, requestSpec *SchemaSpec, idAttribute string, skipUserSettableID bool) (string, []ir.AttributeIR) {
	idAttr := ""
	if !skipUserSettableID {
		idAttr = userSettableIdentifier(attrs, stateSpec, requestSpec, idAttribute)
	}
	if idAttr == "" && !skipUserSettableID {
		// No practitioner-suppliable identifier: when the response echoes a
		// Computed-only property whose name relates to the path parameter, that
		// property is the real identifier even though the practitioner cannot
		// supply it (e.g. spacetraders' Ship: {shipSymbol} ↔ the Computed
		// "symbol" property). The synthetic placeholder is never populated by the
		// create response, so preferring the echoed property keeps the resource
		// honest and avoids a dead Computed attribute.
		idAttr = computedEchoedIdentifier(attrs, idAttribute)
	}
	if idAttr == "" && !skipUserSettableID && idAttribute == ToSnakeCase(c.Name) && hasProperty(stateSpec, "name") {
		// {repo} of a repo that has no other identifier is its name, if the
		// practitioner has to choose one.
		if i := attributeIndex(attrs, "name"); i >= 0 && attrs[i].Required && attrs[i].Schema.Type == ir.TypeString {
			idAttr = "name"
		}
	}
	if idAttr != "" {
		return idAttr, attrs
	}
	// The synthetic Computed placeholder carries the path parameter's description
	// when the spec documents it (e.g. {portId}'s "id of the target device Port
	// (format: boxId_slotId_port, example: 1_1_c1)"). Without this the synthetic
	// is a bare Computed string with no documentation even though the spec
	// documents the identifier.
	attrs = append(attrs, ir.AttributeIR{
		Name:        idAttribute,
		Schema:      ir.SchemaIR{Type: ir.TypeString},
		Computed:    true,
		Description: pathParamDescription(c, idAttribute),
	})
	return idAttribute, attrs
}

// userSettableIdentifier returns the name of a top-level create-body attribute
// that the API uses as the resource identifier, or "" when none can be inferred.
// It is consulted only when the response lacks an attribute named for the path
// parameter (so a synthetic Computed placeholder would otherwise be added). The
// identifier is the create-body attribute whose name relates to the path
// parameter name — case-insensitive exact (e.g. {userName} ↔ username), suffix
// (e.g. {serverAlias} ↔ alias), or prefix (e.g. {portId} ↔ port) — and that the
// response echoes (so the create response can populate it) and is user-settable
// (Required or Optional, not Computed-only). Exact matches win over suffix
// matches, which win over prefix matches; within a category the longest name
// wins so {serverAlias} prefers "alias" over a hypothetical shorter suffix. When
// no such attribute exists the caller falls back to the synthetic placeholder,
// keeping the resource honest rather than guessing an identifier (e.g. a
// server-assigned id like {policyId} with no matching input).
func userSettableIdentifier(attrs []ir.AttributeIR, stateSpec, requestSpec *SchemaSpec, idAttribute string) string {
	if requestSpec == nil || stateSpec == nil {
		return ""
	}
	// attrs is built from the response properties (plus request-only inputs); a
	// candidate must be echoed by the response to be the identifier, so it must
	// be a stateSpec property.
	lower := strings.ToLower(idAttribute)
	best := ""
	bestKind := 0 // 3 = exact, 2 = suffix, 1 = prefix
	bestLen := 0
	for _, a := range attrs {
		property := a.WireName
		if property == "" {
			property = a.Name
		}
		_, echoed := stateSpec.Properties[property]
		_, requested := requestSpec.Properties[property]
		if a.ComputedOnly() || a.WireDirection != "" || !echoed || !requested {
			continue
		}
		n := strings.ToLower(property)
		kind := 0
		switch {
		case n == lower:
			kind = 3
		case strings.HasSuffix(lower, n):
			kind = 2
		case strings.HasPrefix(lower, n):
			kind = 1
		}
		if kind == 0 {
			continue
		}
		if kind > bestKind || (kind == bestKind && len(n) > bestLen) {
			best = a.Name
			bestKind = kind
			bestLen = len(n)
		}
	}
	return best
}

// computedEchoedIdentifier returns the name of a Computed-only response property
// whose name relates to the path parameter (case-insensitive exact, suffix, or
// prefix match). The synthetic placeholder is never populated by the create
// response, so when the response echoes a same-named property that property is
// the real identifier even though the practitioner cannot supply it (e.g.
// spacetraders' Ship: {shipSymbol} ↔ the Computed "symbol" property). It runs
// after userSettableIdentifier so a practitioner-suppliable identifier still
// wins; exact matches beat suffix matches, which beat prefix matches, and within
// a category the longest name wins.
func computedEchoedIdentifier(attrs []ir.AttributeIR, idAttribute string) string {
	lower := strings.ToLower(idAttribute)
	best := ""
	bestKind := 0 // 3 = exact, 2 = suffix, 1 = prefix
	bestLen := 0
	for _, a := range attrs {
		if !a.Computed || a.Optional || a.Required {
			continue
		}
		n := strings.ToLower(a.WireName)
		if n == "" {
			n = strings.ToLower(a.Name)
		}
		kind := 0
		switch {
		case n == lower:
			kind = 3
		case strings.HasSuffix(lower, n):
			kind = 2
		case strings.HasPrefix(lower, n):
			kind = 1
		}
		if kind == 0 {
			continue
		}
		if kind > bestKind || (kind == bestKind && len(n) > bestLen) {
			best = a.Name
			bestKind = kind
			bestLen = len(n)
		}
	}
	return best
}

// pathParamDescription returns the OpenAPI description of the path parameter
// that names the resource identifier, so the synthetic Computed ID attribute
// carries the same prose the spec gives the path placeholder (e.g. {portId}'s
// "id of the target device Port (format: boxId_slotId_port, example: 1_1_c1)").
// The path parameter lives on the instance-path operations (read/update/delete;
// create for a PUT-as-create upsert), and its name sanitizes to the identifier
// attribute name (portId → port_id). Empty when no path parameter documents the
// identifier, which keeps the synthetic honest rather than inventing prose.
func pathParamDescription(c ResourceCRUD, idAttribute string) string {
	for _, op := range []*Operation{c.Read, c.Update, c.Delete, c.Create} {
		if op == nil {
			continue
		}
		for _, p := range op.Parameters {
			if p.In != "path" {
				continue
			}
			if SanitizeAttributeName(p.Name) == idAttribute {
				return p.Description
			}
		}
	}
	return ""
}

// forcePutAsCreateIdentifiers marks every identifier attribute Required for a
// PUT-as-create (upsert) resource. The practitioner supplies the identifier(s)
// in the request URI, so each must be user-settable; a Computed identifier would
// make the wired Create body substitute a null value into the path (a dishonest
// body). A composite id (multiple path parameters, e.g. /x/{notifType}/{taskId})
// has one identifier attribute per path parameter and ALL are forced Required —
// forcing only one would leave the other placeholder null. A simple id forces
// the single identifier: the "id" attribute when the state shape carries one
// (hasID), else the path-parameter-named attribute (idAttribute) or its
// synthetic. Gated on Create.Method == PUT by the caller, so POST-create
// resources are byte-identical.
//
// A singleton PUT-as-create (a create path with no {placeholder} segments,
// e.g. PUT /fm/copilot/config) substitutes nothing from the plan: forcing its
// identifier Required would demand a value no request ever sends (a bogus
// Required "id" the practitioner cannot meaningfully supply), so the identifier
// keeps its inferred flags (a Computed placeholder the import can still target).
func forcePutAsCreateIdentifiers(attrs *[]ir.AttributeIR, c ResourceCRUD, hasID bool, idAttribute string) {
	if c.Create == nil || !strings.Contains(c.Create.Path, "{") {
		return
	}
	var idNames []string
	switch {
	case c.ID.Kind == IDComposite:
		idNames = make([]string, 0, len(c.ID.ParameterNames))
		for _, p := range c.ID.ParameterNames {
			idNames = append(idNames, SanitizeAttributeName(p))
		}
	case hasID:
		idNames = []string{"id"}
	default:
		idNames = []string{idAttribute}
	}
	for _, idn := range idNames {
		for i := range *attrs {
			if (*attrs)[i].Name == idn {
				(*attrs)[i].Required = true
				(*attrs)[i].Optional = false
				(*attrs)[i].Computed = false
				break
			}
		}
	}
}

// createFormDataParams returns the create operation's formData parameters
// (OpenAPI 2.0 form-encoded request body fields). formData parameters are the
// create body when a spec declares no JSON request body; surfacing them lets
// ManagedResourceSchema emit them as writable schema attributes the wired
// create body sends as application/x-www-form-urlencoded.
func createFormDataParams(op *Operation) []Parameter {
	if op == nil {
		return nil
	}
	var form []Parameter
	for _, p := range op.Parameters {
		if strings.EqualFold(p.In, "formData") {
			form = append(form, p)
		}
	}
	if len(form) == 0 {
		// OpenAPI 2.0 formData parameters are normalized by the v2 parser into a
		// request-body content schema (they are dropped from op.Parameters), so a
		// form/multipart request body's object schema must be decomposed back into
		// per-field parameters for the resource schema to surface them as writable
		// inputs.
		if kind := RequestBodyKind(op.RequestMediaType); kind == "form" || kind == "multipart" {
			form = formDataParamsFromRequestSchema(op.RequestSchema)
		}
	}
	return form
}

// formDataParamsFromRequestSchema decomposes a form/multipart request body
// object schema back into per-field parameters (In: formData), preserving the
// declared Required set. The v2 parser builds this schema from the operation's
// in: formData parameters, so this reverses the normalization for downstream
// schema construction.
func formDataParamsFromRequestSchema(spec *SchemaSpec) []Parameter {
	if spec == nil || len(spec.Properties) == 0 {
		return nil
	}
	required := make(map[string]bool, len(spec.Required))
	for _, name := range spec.Required {
		required[name] = true
	}
	names := make([]string, 0, len(spec.Properties))
	for name := range spec.Properties {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]Parameter, 0, len(names))
	for _, name := range names {
		out = append(out, Parameter{
			Name:        name,
			In:          "formData",
			Description: spec.Properties[name].Description,
			Required:    required[name],
			Type:        spec.Properties[name].Type,
		})
	}
	return out
}

// appendFormDataOnlyAttributes appends write-only schema attributes for formData
// parameters that are not already present (from the response shape) in attrs.
// Each is Required or Optional per the create request's required set and never
// Computed, so the wired form-encoded create body has a model field to read. It
// returns the appended-to slice.
func appendFormDataOnlyAttributes(attrs []ir.AttributeIR, formData []Parameter, requestRequired map[string]bool, names map[string]string) []ir.AttributeIR {
	presentNames := make(map[string]bool, len(attrs))
	for _, a := range attrs {
		presentNames[a.Name] = true
	}
	for _, p := range formData {
		snake := names[p.Name]
		if presentNames[snake] {
			continue
		}
		attr := ir.AttributeIR{
			Name:        snake,
			WireName:    renamedWireName(p.Name, snake),
			Schema:      schemaIRFromSpecRecursive(SchemaSpec{Type: p.Type}),
			Description: p.Description,
			// A formData field is sent by the generated form-encoded create
			// body, so it is a request input the computed_attributes override
			// must not silence.
			RequestInput: true,
		}
		if requestRequired[p.Name] {
			attr.Required = true
		} else {
			attr.Optional = true
		}
		attrs = append(attrs, attr)
		presentNames[snake] = true
	}
	return attrs
}

// appendRequestOnlyAttributes adds JSON request-body inputs that the response
// does not echo as Required/Optional attributes, so a resource whose read
// response wraps its payload still exposes its create inputs. The
// attributes are never Computed (the server does not return them).
//
// requestOnly holds properties that the response has too, but with another
// type. Their attributes are for the request alone.
func appendRequestOnlyAttributes(attrs []ir.AttributeIR, requestSpec *SchemaSpec, requestRequired map[string]bool, stateSpec *SchemaSpec, attributes map[string]string, requestOnly map[string]bool) []ir.AttributeIR {
	if requestSpec == nil {
		return attrs
	}
	presentNames := make(map[string]bool, len(attrs))
	for _, a := range attrs {
		presentNames[a.Name] = true
	}
	names := make([]string, 0, len(requestSpec.Properties))
	for name := range requestSpec.Properties {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if requestSpec.Properties[name].ReadOnly {
			continue // readOnly request fields are not practitioner inputs
		}
		if _, inState := stateSpec.Properties[name]; inState && !requestOnly[name] {
			continue // already reconciled from the state shape
		}
		snake := attributes[name]
		if presentNames[snake] {
			continue
		}
		prop := requestSpec.Properties[name]
		attr := propertyAttribute(snake, name, prop, schemaIRFromSpecRecursive(prop))
		if requestOnly[name] {
			attr.WireDirection = ir.WireRequest
		}
		// A request-body input the response does not echo is still sent by the
		// generated CRUD body, so it is a request input the computed_attributes
		// override must not silence.
		attr.RequestInput = true
		if requestRequired[name] {
			attr.Required = true
		} else {
			attr.Optional = true
		}
		// Reconcile nested children against the request body. A request-only
		// attribute is not echoed by the response, so its optional nested inputs
		// are Optional only (not Computed): the server never returns them, so
		// marking them Computed would leave the framework expecting a value the
		// provider cannot supply. Required nested inputs become Required.
		reconcileNestedRequestFlags(&attr.Schema, requestSpec.Properties[name], false)
		attrs = append(attrs, attr)
		presentNames[snake] = true
	}
	return attrs
}

// appendDeleteInputs adds the properties that only the delete request's body
// has. Like its parameters, their values come from the state.
func appendDeleteInputs(attrs []ir.AttributeIR, del *Operation) []ir.AttributeIR {
	if del == nil || del.RequestSchema == nil {
		return attrs
	}
	known := make(map[string]bool, 2*len(attrs))
	for _, a := range attrs {
		known[a.Name], known[a.WireName] = true, true
	}
	for _, name := range slices.Sorted(maps.Keys(del.RequestSchema.Properties)) {
		prop, snake := del.RequestSchema.Properties[name], SanitizeAttributeName(name)
		if prop.ReadOnly || known[name] || known[snake] {
			continue
		}
		required := slices.Contains(del.RequestSchema.Required, name)
		attr := ir.AttributeIR{
			Name: snake, WireName: name, Schema: schemaIRFromSpecRecursive(prop), Description: prop.Description,
			Required: required, Optional: !required, RequestInput: true,
		}
		reconcileNestedRequestFlags(&attr.Schema, prop, false)
		attrs = append(attrs, attr)
		known[snake] = true
	}
	return attrs
}

// reconcileOperationParameters folds query, header and cookie parameters from the
// resource's CRUD operations into the schema. A required parameter that
// matches an existing attribute is forced Required (Optional and Computed
// are cleared) so the practitioner must supply the value the generated
// request always sends. A parameter with no matching attribute is appended
// as Required or Optional. Path parameters are identifiers already handled
// by the id-attribute logic and are skipped.
func reconcileOperationParameters(attrs []ir.AttributeIR, c ResourceCRUD, childRead bool, diags *diagnostics.Diagnostics) []ir.AttributeIR {
	merged := collectOperationParameters(attrs, c, childRead, diags)
	names := make([]string, 0, len(merged))
	for name := range merged {
		names = append(names, name)
	}
	sort.Strings(names)

	byName := make(map[string]int, len(attrs))
	for i, a := range attrs {
		byName[a.Name] = i
	}
	for _, snake := range names {
		p := merged[snake]
		if idx, ok := byName[snake]; ok {
			attrs[idx] = applyParamFlags(attrs[idx], p)
			continue
		}
		attrs = append(attrs, newAttributeFromParam(snake, p, diags))
		byName[snake] = len(attrs) - 1
	}
	return attrs
}

type operationParamFlags struct {
	required    bool
	description string
	schema      Parameter // the first parameter with the name
}

// mergeType makes the attribute a string if p has another type than the first
// parameter with its name: one attribute supplies all of them, and a string can
// have the text of every other type.
func (f *operationParamFlags) mergeType(p Parameter, attribute string, diags *diagnostics.Diagnostics) {
	if f.schema.Type == p.Type && f.schema.ItemsType == p.ItemsType {
		return
	}
	if f.schema.Type != "string" || f.schema.ItemsType != "" {
		warn(diags, "Parameter has different types", fmt.Sprintf(
			"The operations of a resource declare the parameter %q with different types (%q and %q). Its attribute %q is a string.",
			p.Name, f.schema.Type, p.Type, attribute))
	}
	f.schema.Type, f.schema.ItemsType, f.schema.Schema = "string", "", nil
}

// collectOperationParameters returns the parameters that become attributes of
// the resource or share one of attrs, by attribute name.
func collectOperationParameters(attrs []ir.AttributeIR, c ResourceCRUD, childRead bool, diags *diagnostics.Diagnostics) map[string]*operationParamFlags {
	merged := map[string]*operationParamFlags{}
	var params []Parameter
	for _, op := range []*Operation{c.Create, c.Read, c.Update, c.Delete} {
		if op == nil {
			continue
		}
		for _, p := range op.Parameters {
			in := strings.ToLower(p.In)
			// Query, header and cookie parameters are always folded into the schema so a
			// required one is Required rather than silently Optional+Computed from
			// a readOnly body echo of the same name. Path parameters are normally
			// resolved by the generator's substitution logic against an attribute
			// the body/response already carries (or the id fallback), so they are
			// not added here. A child resource is the exception: its read is a
			// parent GET, so the create-body-derived schema carries none of the
			// parent path's parameters, and the CRUD paths cannot be filled from
			// state without them. Fold path parameters in as Required attributes
			// for child resources.
			if in != "query" && in != "header" && in != "cookie" && (!childRead || in != "path") {
				continue
			}
			// If-Match / If-None-Match carry ETags the generated provider
			// manages itself (private state), so they never become schema
			// attributes the practitioner would have to fill by hand.
			if isConditionalHeaderParam(p.In, p.Name) {
				continue
			}
			params = append(params, p)
		}
	}

	properties := make(map[string]string, len(attrs))
	for _, a := range attrs {
		if a.WireName != "" && a.WireDirection != ir.WireResponse {
			properties[a.WireName] = a.Name
		} else {
			properties[a.Name] = a.Name
		}
	}
	names := newParameterNames(params, properties)
	warnRenames(diags, "parameters of a managed resource", names.withoutProperties(properties))
	for _, p := range params {
		snake := names.names[p.Name]
		existing, ok := merged[snake]
		if !ok {
			existing = &operationParamFlags{
				description: p.Description,
				schema:      p,
			}
		} else {
			existing.mergeType(p, snake, diags)
		}
		merged[snake] = existing
		if p.Required {
			existing.required = true
		}
		if existing.description == "" {
			existing.description = p.Description
		}
	}
	return merged
}

func applyParamFlags(attr ir.AttributeIR, p *operationParamFlags) ir.AttributeIR {
	// The generated CRUD body substitutes this attribute into a path/query/
	// header parameter, so it is a request input the computed_attributes
	// override must not be able to make Computed-only.
	attr.RequestInput = true
	if p.required {
		attr.Required = true
		attr.Optional = false
		attr.Computed = false
		if attr.Description == "" {
			attr.Description = p.description
		}
		return attr
	}
	if !attr.Required {
		// Optional query/header param on a Computed-only attribute: the
		// practitioner may set it, and the provider may populate it from the
		// response.
		attr.Optional = true
		attr.Computed = true
	}
	return attr
}

func newAttributeFromParam(snake string, p *operationParamFlags, diags *diagnostics.Diagnostics) ir.AttributeIR {
	attr := ir.AttributeIR{
		Name:        snake,
		WireName:    p.schema.Name,
		Parameter:   p.schema.Name,
		Schema:      parameterSchema(p.schema, diags),
		Description: p.description,
		// A query/header parameter is sent from state, so it is a request
		// input the computed_attributes override must not be able to make
		// Computed-only.
		RequestInput: true,
		// A path parameter folded into the schema (child resources only; path
		// params are otherwise skipped) fills the URL from state but is not a
		// request-body property — the generated JSON/XML body must omit it.
		PathParam: strings.EqualFold(p.schema.In, "path"),
	}
	if p.schema.Deprecated {
		attr.Deprecated = true
		attr.DeprecationMessage = "This parameter is deprecated."
	}
	if p.required {
		attr.Required = true
	} else {
		attr.Optional = true
	}
	return attr
}

// requestPropertySets builds the request-property membership and required
// sets reconciled against the response schema: the Create request body's
// properties, plus formData parameters (OpenAPI 2.0 form-encoded create
// bodies), which are practitioner inputs the wired create body sends as
// application/x-www-form-urlencoded — a formData param
// also present in the response keeps Required/Optional (write) semantics
// instead of Computed, and a formData-only param is emitted as a write-only
// attribute.
func requestPropertySets(requestSpec *SchemaSpec, formData []Parameter) (map[string]struct{}, map[string]bool) {
	requestProps := map[string]struct{}{}
	requestRequired := map[string]bool{}
	if requestSpec != nil {
		for name, prop := range requestSpec.Properties {
			if prop.ReadOnly {
				continue
			}
			requestProps[name] = struct{}{}
		}
		for _, name := range requestSpec.Required {
			if prop, ok := requestSpec.Properties[name]; ok && prop.ReadOnly {
				continue
			}
			requestRequired[name] = true
		}
	}
	for _, p := range formData {
		requestProps[p.Name] = struct{}{}
		if p.Required {
			requestRequired[p.Name] = true
		}
	}
	return requestProps, requestRequired
}

// mergeUpdateRequestSpec merges writable properties that only the update
// operation's request body carries into the create request spec. Without them,
// their descriptions would be dropped and settable fields would become
// response-only Computed attributes. The resource is one model for create and
// update — the wired bodies marshal the whole model, and modelToJSONMap omits
// null values — so an update-only property left unset is simply not sent on
// create. Create stays authoritative: a property present in both keeps the
// Create body's shape and description, and the merged spec's Required list
// stays Create's alone, so an update-required-only property is Optional
// (settable) rather than Required at create time.
func mergeUpdateRequestSpec(create *SchemaSpec, update *Operation) *SchemaSpec {
	if update == nil || update.RequestSchema == nil {
		return create
	}
	if create == nil {
		return update.RequestSchema
	}
	if create == update.RequestSchema {
		return create
	}
	merged := *create
	merged.Properties = make(map[string]SchemaSpec, len(create.Properties)+len(update.RequestSchema.Properties))
	for name, prop := range create.Properties {
		merged.Properties[name] = prop
	}
	for name, prop := range update.RequestSchema.Properties {
		if _, ok := create.Properties[name]; !ok {
			merged.Properties[name] = prop
		}
	}
	return &merged
}

// preferDescription returns next when it says something, else keeps cur. It is
// how an attribute merged from two sources (a parameter and a same-named
// response property) keeps whichever description is non-empty instead of the
// later source blanking the earlier one.
func preferDescription(cur, next string) string {
	if next != "" {
		return next
	}
	return cur
}

// topLevelUnionSpec returns spec when it is a non-nil top-level union schema
// (carries oneOf or anyOf variants), or nil otherwise.
func topLevelUnionSpec(spec *SchemaSpec) *SchemaSpec {
	if spec == nil || (len(spec.OneOf) == 0 && len(spec.AnyOf) == 0) {
		return nil
	}
	return spec
}

// unionWrapperAttribute returns the Computed wrapper attribute synthesized for
// a top-level union schema: named for the schema's $ref (snake_cased, "value"
// when inline), carrying the full union (variants + discriminator) so the
// dynamic-union and split-resources strategies can render or split it.
func unionWrapperAttribute(spec SchemaSpec) ir.AttributeIR {
	name := ToSnakeCase(spec.RefName)
	if name == "" {
		name = "value"
	}
	schema := unionSchemaIRFromSpec(spec)
	// Carry the component schema name (e.g. "Pet") so SelectStrategy can match
	// per-oneOf generator.yaml overrides and SplitResources can name the split
	// base. Computed marks the wrapper as an output shape, so the dynamic-union
	// merge renders its children Computed as well (a Computed parent cannot
	// have Required children).
	schema.Name = spec.RefName
	schema.Computed = true
	return ir.AttributeIR{
		Name:        name,
		Computed:    true,
		Schema:      schema,
		Description: spec.Description,
	}
}

// ObjectSchemaFromSpec maps an object SchemaSpec's properties to an
// ObjectSchemaIR, one attribute per property (snake_cased name, recursively
// mapped type, Computed). It is used for shapes that are outputs by
// construction — the list resource identity/resource schemas derived from a
// collection endpoint's item type (F1). A nil spec or one with no properties
// yields an empty schema. Attributes are sorted by name for deterministic
// generation.
func ObjectSchemaFromSpec(spec *SchemaSpec) ir.ObjectSchemaIR {
	return ObjectSchemaFromSpecWithDiagnostics(spec, nil)
}

// ObjectSchemaFromSpecWithDiagnostics is ObjectSchemaFromSpec that appends
// fail-loud diagnostics to diags (a nil diags is allowed and simply suppresses
// emission). It emits a Warning when two distinct properties sanitize to the
// same Terraform attribute name (e.g. "fooBar" and "foo_bar") and one of them
// gets another one.
func ObjectSchemaFromSpecWithDiagnostics(spec *SchemaSpec, diags *diagnostics.Diagnostics) ir.ObjectSchemaIR {
	if spec == nil || len(spec.Properties) == 0 {
		return ir.ObjectSchemaIR{}
	}
	attrs := make([]ir.AttributeIR, 0, len(spec.Properties))
	names := modelAttributeNames(spec.Properties)
	warnRenames(diags, "properties of a list resource", names)
	for _, name := range sortedKeys(spec.Properties) {
		attr := ir.AttributeIR{
			Name:        names[name],
			WireName:    renamedWireName(name, names[name]),
			Computed:    true,
			Schema:      schemaIRFromSpecRecursive(spec.Properties[name]),
			Description: spec.Properties[name].Description,
		}
		applyPropertyFlags(&attr, spec.Properties[name])
		attrs = append(attrs, attr)
	}
	return ir.ObjectSchemaIR{Attributes: attrs}
}

// DataSourceSchema builds the object schema for a data source inferred from a
// read operation. Path, query, and header parameters become
// practitioner-set input attributes — Required for path parameters and required
// query/header parameters, Optional otherwise — and the response body's
// properties become Computed output attributes. When a parameter and a response
// property share a snake_case name the attribute is both an input (Required or
// Optional) and an output (Computed): the same attribute identifies the instance
// to read and carries the refreshed value, so a path such as GET /pets/{id} whose
// response also exposes `id` yields a single Required+Computed `id` attribute.
//
// The response property's type wins over the parameter's when they collide,
// because the model field is populated from the response and only stringified
// into the request URL. Attributes are sorted by name for deterministic
// generation. The schema alone does not decide wiring: the generator resolves the
// read mapping against these attributes and only wires when every path
// placeholder and required query/header parameter maps to a primitive attribute
// and at least one Computed output attribute is present (i.e. the response is a
// single object, not an array — array responses are a documented follow-up).
func DataSourceSchema(op Operation, diags *diagnostics.Diagnostics) ir.ObjectSchemaIR {
	attrs := map[string]ir.AttributeIR{}
	// A parent path parameter with a generic name, or one that a
	// server-assigned response property (the child's own id) has, gets a
	// qualified attribute (e.g. project_id for /projects/{id}/members/{userId}),
	// as for the managed resource (addParentAttributes).
	renames := parentPathParamRenames([]string{op.Path}, func(snake string) bool {
		return responseHasServerAssigned(op.ResponseSchema, snake)
	})
	properties, names := dataSourceNames(op, renames, diags)
	upsert := func(name string, mutate func(*ir.AttributeIR)) {
		a := attrs[name]
		a.Name = name
		mutate(&a)
		attrs[name] = a
	}

	// Input attributes from path/query/header parameters. Path parameters are
	// always required: the instance cannot be identified without them.
	for _, p := range op.Parameters {
		if !isInputParameter(p) {
			continue
		}
		// SanitizeAttributeName (not bare ToSnakeCase) so a parameter whose
		// name normalizes to a reserved Terraform root attribute name — e.g.
		// GitLab's `provider` query parameter on /api/v4/users and
		// /api/v4/ldap/:provider/groups — is suffixed with "_" and merges with a
		// same-named response property under the same sanitized key. Bare
		// ToSnakeCase left "provider" unsuffixed, producing an invalid reserved
		// root attribute that fails provider schema validation at runtime, and
		// diverged from the response-property path (which already sanitized),
		// so a param and response prop of the same name became two attributes
		// instead of one.
		snake, isRenamed := dataSourceParamAttributeName(p, renames, names)
		upsert(snake, func(a *ir.AttributeIR) {
			priorDescription := a.Description
			if a.Name != "" && a.WireName == p.Name {
				warnSameParameter(diags, op, p, snake)
			}
			a.Schema = parameterSchema(p, diags)
			a.WireName = p.Name
			a.Parameter = p.Name
			markRenamedPathParam(a, isRenamed, p.Name)
			a.Description = preferDescription(a.Description, p.Description)
			// A deprecated parameter surfaces as a deprecated input attribute so
			// the flag reaches the generated schema. OpenAPI carries no
			// message with the boolean, so a fixed honest message is used.
			if p.Deprecated {
				a.Deprecated = true
				a.DeprecationMessage = "This parameter is deprecated."
			}
			switch {
			case p.Required || strings.EqualFold(p.In, "path"):
				a.Required = true
				a.Optional = false
			case !a.Required:
				// No prior required param (e.g. a path param) of the same name: this optional query/header param is a plain Optional input.
				a.Optional = true
				a.Required = false
			default:
				// An optional parameter with the name of a required one in another
				// location. An attribute cannot be both Required and Optional, so
				// it stays Required, and the optional parameter gets the same
				// value (warnSameParameter). Its description is of the other use.
				a.Optional = false
				a.Description = priorDescription
			}
		})
	}

	// Output attributes from the response body. A response property that shares
	// its name with a parameter attribute contributes the response type and the
	// Computed flag without clearing the input's Required/Optional, so the
	// attribute is both a practitioner-set filter and a refreshed output. A
	// Required input that the response also returns stays Required (the
	// practitioner supplies the value; the response echoes it) — never
	// Required+Computed, which the framework rejects.
	addResponseProperties(attrs, properties, op, diags)

	// A top-level oneOf/anyOf response (the read returns a union instance, e.g.
	// Pet = oneOf[Cat, Dog]) carries no properties; surface it as a single
	// Computed wrapper attribute carrying the union so the dynamic-union
	// strategy renders it as a discriminated SingleNestedAttribute.
	if op.ResponseSchema != nil && (len(op.ResponseSchema.OneOf) > 0 || len(op.ResponseSchema.AnyOf) > 0) {
		wrapper := unionWrapperAttribute(*op.ResponseSchema)
		upsert(wrapper.Name, func(a *ir.AttributeIR) {
			a.Schema = wrapper.Schema
			a.Description = preferDescription(a.Description, wrapper.Description)
			a.Computed = true
			a.WholeBody = true
		})
	}

	// An array response (a list endpoint) carries no object properties; instead
	// it contributes a single Computed `items` List attribute whose element type
	// is the array's item schema, so a list data source exposes the collection as
	// state and the generator can wire its Read to fetch (and paginate) the
	// pages. Object-wrapped arrays (e.g. {"items": [...], "next": ...}) are not
	// modeled here: their container path is ambiguous without a convention, so
	// they fall through to the object-property branch above when the wrapper
	// object's properties are present, and otherwise stay honestly scaffolded.
	if op.ResponseSchema != nil && strings.EqualFold(op.ResponseSchema.Type, "array") && op.ResponseSchema.Items != nil {
		elem := schemaIRFromSpecRecursive(*op.ResponseSchema.Items)
		// uniqueItems: true on the array response yields a Set attribute; the
		// framework models unordered, de-duplicated collections as a Set.
		kind := ir.List
		if op.ResponseSchema.UniqueItems {
			kind = ir.Set
		}
		upsert("items", func(a *ir.AttributeIR) {
			a.Schema = ir.SchemaIR{
				Collection: &ir.CollectionType{
					Kind:        kind,
					ElementType: elem,
				},
			}
			// The array response's own description documents the collection the
			// `items` attribute stands for.
			a.Description = preferDescription(a.Description, op.ResponseSchema.Description)
			a.Computed = true
		})
	}

	addWholeResponse(attrs, op.ResponseSchema)

	out := make([]ir.AttributeIR, 0, len(attrs))
	for _, a := range attrs {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return ir.ObjectSchemaIR{Attributes: out}
}

// dataSourceNames returns the attribute names of the response properties and of
// the parameters of a data source, without those in renames.
func dataSourceNames(op Operation, renames map[string]string, diags *diagnostics.Diagnostics) (map[string]string, *parameterNames) {
	var properties map[string]string
	if op.ResponseSchema != nil {
		properties = modelAttributeNames(op.ResponseSchema.Properties)
	}
	warnRenames(diags, "response properties of a data source", properties)
	var inputs []Parameter
	for _, p := range op.Parameters {
		_, renamed := renames[p.Name]
		if isInputParameter(p) && (!renamed || !strings.EqualFold(p.In, "path")) {
			inputs = append(inputs, p)
		}
	}
	names := newParameterNames(inputs, properties)
	if op.ResponseSchema != nil {
		if strings.EqualFold(op.ResponseSchema.Type, "array") {
			names.reserve("items")
		}
		if len(op.ResponseSchema.unionMembers()) > 0 {
			names.reserve(unionWrapperAttribute(*op.ResponseSchema).Name)
		}
	}
	warnRenames(diags, "parameters of a data source", names.withoutProperties(properties))
	return properties, names
}

// addResponseProperties adds the response properties of a data source to attrs.
func addResponseProperties(attrs map[string]ir.AttributeIR, properties map[string]string, op Operation, diags *diagnostics.Diagnostics) {
	for _, propName := range sortedKeys(properties) {
		prop := op.ResponseSchema.Properties[propName]
		schema := schemaIRFromSpecRecursive(prop)
		attr, isInput := attrs[properties[propName]]
		if isInput && !sameAttributeType(attr.Schema, schema) {
			separateOutput(attrs, properties, attr, propertyAttribute("", propName, prop, schema), op, diags)
			continue
		}
		attr.Name = properties[propName]
		attr.Schema = schema
		attr.WireName = propName
		// A response property that merges with a same-named parameter
		// keeps the parameter's description when it has none of its own.
		attr.Description = preferDescription(attr.Description, prop.Description)
		applyPropertyFlags(&attr, prop)
		if !attr.Required {
			attr.Computed = true
		}
		attrs[attr.Name] = attr
	}
}

// separateOutput adds output, the attribute of a response property, next to
// input, a parameter with the same attribute name but another type. Such a
// parameter only names what the response describes, such as the key of an
// embedded object. It needs an attribute that the configuration can set and
// that a request can send.
func separateOutput(attrs map[string]ir.AttributeIR, properties map[string]string, input, output ir.AttributeIR, op Operation, diags *diagnostics.Diagnostics) {
	used := nameSet{"": false}
	for name := range attrs {
		used.add(name)
	}
	for _, name := range properties {
		used.add(name)
	}
	output.Name = used.unused(input.Name + "_response")
	output.ForceNew, output.Computed, output.WireDirection = false, true, ir.WireResponse
	input.WireDirection = ir.WireRequest
	attrs[input.Name], attrs[output.Name] = input, output
	(*schemaReport)(nil).add(diags, diagnostics.Warning, parser.SourceLocation{}, "Parameter and response types conflict",
		fmt.Sprintf("The parameter %q of operation %q has another type than the response property %q. "+
			"The attribute %q is for the parameter, and the computed attribute %q has the value of the response.",
			input.Parameter, op.OperationID, output.WireName, input.Name, output.Name))
}

// addWholeResponse adds the attribute for a response that has neither
// properties, alternatives nor elements that attributes could stand for: a
// string, number or boolean, a map, or an object the spec says nothing about.
func addWholeResponse(attrs map[string]ir.AttributeIR, r *SchemaSpec) {
	if r == nil || len(r.Properties)+len(r.OneOf)+len(r.AnyOf) > 0 || strings.EqualFold(r.Type, "array") {
		return
	}
	name := WholeResponseName(func(name string) bool { _, taken := attrs[name]; return taken })
	attrs[name] = ir.AttributeIR{
		Name:        name,
		Schema:      schemaIRFromSpecRecursive(*r),
		Description: r.Description,
		Computed:    true,
		WholeBody:   true,
	}
}

// WholeResponseName returns the name of the attribute that stands for a whole
// response: "result", or a name derived from it if that is taken.
func WholeResponseName(taken func(string) bool) string {
	name := "result"
	for taken(name) {
		name = "response_" + name
	}
	return name
}

// ListResourceConfigSchema builds the config (filter) schema for a list
// resource from the collection path's path, query, and header parameters — the
// same input-attribute mapping DataSourceSchema applies to read operations. Path
// parameters are Required (a collection GET cannot stream matching instances
// without them); required query/header parameters stay Required, and optional
// parameters are Optional. Without these input attributes a list resource whose
// collection path carries parameters could never resolve its path substitutions
// against the config schema and would stay an honest scaffold even when the
// response schema is present.
func ListResourceConfigSchema(op Operation, diags *diagnostics.Diagnostics) ir.ObjectSchemaIR {
	var inputs []Parameter
	for _, p := range op.Parameters {
		if isInputParameter(p) {
			inputs = append(inputs, p)
		}
	}
	names := newParameterNames(inputs, nil)
	warnRenames(diags, "parameters of a list resource", names.names)
	attrs := make([]ir.AttributeIR, 0, len(inputs))
	index := make(map[string]int, len(inputs))
	for _, p := range inputs {
		name := names.names[p.Name]
		if i, ok := index[name]; ok {
			warnSameParameter(diags, op, p, name)
			if p.Required {
				attrs[i].Required, attrs[i].Optional = true, false
			}
			continue
		}
		index[name] = len(attrs)
		attr := ir.AttributeIR{
			Name:        name,
			WireName:    renamedWireName(p.Name, name),
			Parameter:   p.Name,
			Schema:      parameterSchema(p, diags),
			Description: p.Description,
		}
		if p.Required || strings.EqualFold(p.In, "path") {
			attr.Required = true
		} else {
			attr.Optional = true
		}
		// A deprecated parameter surfaces as a deprecated filter attribute so the
		// flag reaches the generated schema.
		if p.Deprecated {
			attr.Deprecated = true
			attr.DeprecationMessage = "This parameter is deprecated."
		}
		attrs = append(attrs, attr)
	}
	sort.Slice(attrs, func(i, j int) bool { return attrs[i].Name < attrs[j].Name })
	return ir.ObjectSchemaIR{Attributes: attrs}
}

// paramSchemaIR maps a parameter's declared type to an ir schema. A scalar
// parameter (string/integer/number/boolean) maps to the matching primitive;
// parameters without a recognized scalar type default to string, which is how
// path/query/header values are serialized into the request URL regardless of
// the declared type, so the generated attribute is always usable as a filter.
//
// An array query parameter (OpenAPI `type: array, items: <scalar>`) is modeled
// as a List of the element primitive. The default query serialization
// (style: form, explode: true) emits one repeated query value per element
// (`?name=a&name=b`), which the generator produces via url.Values.Add; only
// query parameters are array-serialized, since header/cookie carry single scalar
// values. Two genuinely lossy cases are surfaced with fail-loud warnings rather
// than dropped silently (AGENTS.md "fail loud, never silently"):
//
//   - A non-scalar element (object/array items, or an unrecognized type) cannot
//     be carried as repeated scalar query values; the recursive call falls
//     through to string, so each element is serialized as a string.
//   - A non-form serialization style (spaceDelimited, pipeDelimited, ...) is not
//     modeled; repeated form values are emitted regardless. (explode cannot be
//     checked reliably: the parser's bool field cannot distinguish an explicit
//     `explode: false` from an omitted field whose default is true, so warning on
//     it would false-positive on every array query parameter that omits explode.)
func paramSchemaIR(in, typeStr, itemsTypeStr, style string, diags *diagnostics.Diagnostics, paramName string) ir.SchemaIR {
	if strings.EqualFold(typeStr, "array") && strings.EqualFold(in, "query") {
		elem := paramSchemaIR("", itemsTypeStr, "", "", nil, "")
		if diags != nil {
			if !isScalarItemType(itemsTypeStr) {
				*diags = append(*diags, diagnostics.Diagnostic{
					Severity: diagnostics.Warning,
					Summary:  "array query parameter with non-scalar items modeled as a List of strings",
					Detail: fmt.Sprintf(
						"The query parameter %q is an array whose items type %q is not a scalar "+
							"(string/integer/number/boolean); repeated query values can only carry scalars, "+
							"so each element is serialized as a string.",
						paramName, itemsTypeStr),
				})
			}
			if _, ok := parser.QueryArraySeparator(style, nil); !ok {
				*diags = append(*diags, diagnostics.Diagnostic{
					Severity: diagnostics.Warning,
					Summary:  "array query parameter serialized as repeated values regardless of declared style",
					Detail: fmt.Sprintf(
						"The query parameter %q declares serialization style %q, which does not define how "+
							"an array is written. The generated provider repeats the parameter for each "+
							"element (style: form, explode: true, i.e. `?name=a&name=b`), which is correct "+
							"only when the API accepts that encoding.",
						paramName, style),
				})
			}
		}
		return ir.SchemaIR{Collection: &ir.CollectionType{Kind: ir.List, ElementType: elem}}
	}
	switch typ := strings.ToLower(strings.TrimSpace(typeStr)); typ {
	case "integer":
		return ir.SchemaIR{Type: ir.TypeInt}
	case "number":
		return ir.SchemaIR{Type: ir.TypeFloat}
	case "boolean":
		return ir.SchemaIR{Type: ir.TypeBool}
	case "object", "array":
		if typ == "object" && strings.EqualFold(in, "query") && style != "" {
			return ir.SchemaIR{Collection: &ir.CollectionType{Kind: ir.Map, ElementType: ir.SchemaIR{Type: ir.TypeString}}}
		}
		if in != "" {
			warn(diags, "Parameter has to be written as text", fmt.Sprintf(
				"The %s parameter %q is an %s, which is sent as a single value here. Its attribute is a string, "+
					"and has to be set to the text that the API expects.", strings.ToLower(in), paramName, typ))
		}
	}
	return ir.SchemaIR{Type: ir.TypeString}
}

// parameterSchema returns the schema of the attribute for p. A single value
// keeps its constraints: it is checked before it is sent.
func parameterSchema(p Parameter, diags *diagnostics.Diagnostics) ir.SchemaIR {
	s := paramSchemaIR(p.In, p.Type, p.ItemsType, p.Style, diags, p.Name)
	if p.Schema != nil {
		useRequestConstraints(&s, *p.Schema)
	}
	return s
}

// isScalarItemType reports whether a parameter items type string is a scalar
// that can be carried as a repeated query value: string, integer, number, or
// boolean. Object/array/unrecognized item types are not scalar.
func isScalarItemType(itemsTypeStr string) bool {
	switch strings.ToLower(strings.TrimSpace(itemsTypeStr)) {
	case "string", "integer", "number", "boolean":
		return true
	}
	return false
}

// resourceStateSpec returns the schema the resource's state shape is derived
// from, or nil if no operation has one. A normal resource's read response is
// the instance shape, so it wins, followed by the create response and the
// create request. A response without any properties, such as a list of
// strings, cannot describe an instance, so another operation that can comes
// first.
//
// A child resource (childRead) is the exception: its read is a parent GET whose
// response is the parent object, not the child, so the state shape must come
// from the create request body (the child's own shape) instead — otherwise the
// schema would expose the parent's fields (e.g. a port filter rule resource
// exposing the port filter's "port" and "rules" instead of the rule's
// "ruleId"/"matches").
func resourceStateSpec(c ResourceCRUD, childRead bool) *SchemaSpec {
	var candidates []*SchemaSpec
	if childRead && c.Create != nil {
		candidates = append(candidates, c.Create.RequestSchema)
	}
	if c.Read != nil {
		candidates = append(candidates, c.Read.ResponseSchema)
	}
	if c.Create != nil {
		candidates = append(candidates, c.Create.ResponseSchema, c.Create.RequestSchema)
	}
	var first *SchemaSpec
	for _, spec := range candidates {
		if spec == nil {
			continue
		}
		// A "get one" read that returns a single-array response wrapper (e.g.
		// {"Policies": [{...}]}) is flattened by UnwrapResponseEnvelope to an
		// array schema. The resource represents a single instance, so the
		// instance's shape is the array's items, not the collection itself.
		if strings.EqualFold(spec.Type, "array") && spec.Items != nil {
			spec = spec.Items
		}
		if len(spec.Properties) > 0 || len(spec.unionMembers()) > 0 {
			return spec
		}
		if first == nil {
			first = spec
		}
	}
	return first
}
