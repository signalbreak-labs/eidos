package pipeline

import (
	"fmt"
	"slices"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/generator"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/parser"
	"github.com/signalbreak-labs/eidos/pkg/transformer"
)

// listResourceFromOperation builds a list resource from a list-classified
// operation. identityParams carries the paired instance path's template
// parameters (snake_cased) when the list was promoted from a CRUD group; they
// become the identity schema. Without them (an x-terraform-list operation with
// no known instance path), the identity falls back to the item object's "id"
// property when present. The resource schema is the item object's property
// set. Both come from the resolved response schema carried on pathOps: an
// array-of-objects response populates them, anything else leaves them empty
// (the generator keeps the list resource honestly scaffolded — F1). The config
// (filter) schema is always built from the collection path's parameters, even
// when the response is not a bare array, so a required query or header
// parameter is not dropped from an enveloped collection.
func listResourceFromOperation(op *parser.Operation, providerName, path, method string, pathOps map[string]map[transformer.HTTPMethod]transformer.Operation, identityParams []string, diags *diagnostics.Diagnostics) ir.ListResourceIR {
	name := resourceName(op, method, path)
	lr := ir.ListResourceIR{
		Name:            name,
		FullName:        providerName + "_" + name,
		TypeName:        providerName + "_" + name,
		Description:     operationDescription(op, fmt.Sprintf("Lists %s resources.", humanizeConstructName(name))),
		SourceOperation: op.OperationID,
		ListMapping:     operationMapping(method, path, op, lookupTransformerOp(pathOps, path, method)),
		// The collection endpoint this list was inferred from; pairs the list
		// with the managed resource from the same CRUD group so it can be
		// registered (pairListResourceRegistrations).
		CollectionPath: path,
	}

	top := lookupTransformerOp(pathOps, path, method)
	if top != nil {
		// ConfigSchema is the collection's input filters. It does not depend
		// on the response being a bare array; building it first keeps required
		// query/header/path parameters from vanishing when the response is an
		// enveloped collection such as {items: [...], context: {...}}.
		lr.ConfigSchema = transformer.ListResourceConfigSchema(*top, diags)
	}
	if top == nil || top.ResponseSchema == nil || !strings.EqualFold(top.ResponseSchema.Type, "array") {
		return lr
	}
	item := top.ResponseSchema.Items
	if item == nil || len(item.Properties) == 0 {
		return lr
	}
	rs := transformer.ObjectSchemaFromSpecWithDiagnostics(item, diags)
	lr.ResourceSchema = &rs

	// Identity: the paired instance path's parameters when known, else the
	// item's "id" property.
	if len(identityParams) > 0 {
		// The instance path starts with the collection's, so its first
		// parameters are the collection's, which can be named differently.
		// They are the same for all items: an item property of the same name,
		// such as its own ID, can be something else.
		parents := transformer.PathPlaceholders(path)
		for i, p := range identityParams {
			attr := ir.AttributeIR{Name: transformer.ToSnakeCase(p), WireName: p, Computed: true}
			if i < len(parents) {
				attr.PathPlaceholder = p
				attr.Schema.Type = ir.TypeString
				for _, param := range top.Parameters {
					if param.In == "path" && param.Name == parents[i] {
						attr.Schema.Type = primitiveTypeOf(param.Type)
						attr.Description = param.Description
					}
				}
			} else {
				// The matching item property's description documents what the
				// identity attribute identifies; dropping it left every identity
				// attribute blank even when the spec described it.
				attr.WireName = matchItemProperty(p, item.Properties)
				attr.Description = item.Properties[attr.WireName].Description
				attr.Schema.Type = primitiveTypeOf(item.Properties[attr.WireName].Type)
			}
			lr.IdentitySchema.Attributes = append(lr.IdentitySchema.Attributes, attr)
		}
	} else if _, ok := item.Properties["id"]; ok {
		lr.IdentitySchema.Attributes = append(lr.IdentitySchema.Attributes, ir.AttributeIR{
			Name:        "id",
			Description: item.Properties["id"].Description,
			Computed:    true,
			Schema:      ir.SchemaIR{Type: primitiveTypeOf(item.Properties["id"].Type)},
		})
	}
	return lr
}

// primitiveTypeOf returns the type of an identity attribute whose value has the
// given OpenAPI type. The identity can only have scalars, so anything else is a
// string.
func primitiveTypeOf(openAPIType string) ir.PrimitiveType {
	switch strings.ToLower(openAPIType) {
	case "integer":
		return ir.TypeInt
	case "number":
		return ir.TypeFloat
	case "boolean":
		return ir.TypeBool
	default:
		return ir.TypeString
	}
}

// pairListResourceRegistrations pairs each list resource with the managed
// resource it can be registered against, renaming it when necessary. The
// framework requires every registered ListResource type name to equal a
// managed resource type name, but list names are derived from the collection
// operation while managed resources are named from their CRUD group, so the
// two only coincide by accident. A list whose collection endpoint belongs to a
// surviving managed-resource CRUD group is renamed to that resource's type
// name, which makes it registerable and lets pairListResourceIdentities share
// the identity schema. A list that cannot pair — no managed resource for its
// collection path, the resource already claimed by another list, or an empty
// identity schema — stays unregisterable and gets a fail-loud Warning. It stays
// in the IR, so that previews and generator.yaml show it, but no code is
// generated for it, since that could never be used.
//
// Lists whose type name already matches a managed resource (e.g. a
// generator.yaml list_resource_override with resource: user) keep that
// pairing; the rename is only for inferred names.
func pairListResourceRegistrations(provider *ir.ProviderIR, diags *diagnostics.Diagnostics) {
	if len(provider.ListResources) == 0 {
		return
	}
	resourcesByCollection := make(map[string]int, len(provider.Resources))
	managedTypes := make(map[string]bool, len(provider.Resources))
	for i := range provider.Resources {
		res := &provider.Resources[i]
		managedTypes[res.TypeName] = true
		if res.CollectionPath != "" {
			if _, ok := resourcesByCollection[res.CollectionPath]; !ok {
				resourcesByCollection[res.CollectionPath] = i
			}
		}
	}
	// listNames guards renames against colliding with an existing list name —
	// two lists at one type name would fail checkDuplicateConstructNames.
	listNames := make(map[string]bool, len(provider.ListResources))
	for i := range provider.ListResources {
		listNames[provider.ListResources[i].Name] = true
	}
	// claimed tracks managed type names already spoken for, so a resource is
	// never registered against two lists.
	claimed := make(map[string]bool, len(provider.ListResources))

	// First pass: lists that already match a managed resource by type name keep
	// the pairing (preserves generator.yaml list overrides and specs whose
	// names happen to align, e.g. the collection operationId and the resource
	// name both reduce to "user").
	for i := range provider.ListResources {
		lr := &provider.ListResources[i]
		if managedTypes[lr.TypeName] && !claimed[lr.TypeName] && len(lr.IdentitySchema.Attributes) > 0 {
			lr.Registerable = true
			claimed[lr.TypeName] = true
		}
	}

	// Second pass: rename unpaired lists to the managed resource inferred from
	// the same CRUD group. Lists are visited in their slice order, which the
	// per-operation pass builds in sorted path order, so the claim is
	// deterministic for byte-identical generation.
	for i := range provider.ListResources {
		lr := &provider.ListResources[i]
		if lr.Registerable {
			continue
		}
		idx, ok := resourcesByCollection[lr.CollectionPath]
		if ok && !claimed[provider.Resources[idx].TypeName] &&
			!listNames[provider.Resources[idx].Name] &&
			len(lr.IdentitySchema.Attributes) > 0 {
			res := &provider.Resources[idx]
			*diags = append(*diags, diagnostics.Diagnostic{
				Severity: diagnostics.Info,
				Summary:  fmt.Sprintf("list resource %q is paired with managed resource %q", lr.Name, res.Name),
				Detail: fmt.Sprintf(
					"The Terraform Plugin Framework only registers a list resource whose type name equals a "+
						"managed resource type name, so the list resource inferred from %s %s is renamed from %q to "+
						"%q to match the managed resource from the same CRUD group. terraform query exposes it as "+
						"%s.", lr.ListMapping.Method, lr.ListMapping.PathTemplate, lr.Name, res.Name, res.TypeName),
			})
			delete(listNames, lr.Name)
			listNames[res.Name] = true
			claimed[res.TypeName] = true
			lr.Name = res.Name
			lr.FullName = res.TypeName
			lr.TypeName = res.TypeName
			lr.Registerable = true
			continue
		}
		var reason string
		switch {
		case !ok:
			reason = "no managed resource was inferred from its collection path's CRUD group"
		case len(lr.IdentitySchema.Attributes) == 0:
			reason = "its response is not known to be a list of objects that can be identified"
		default:
			reason = "the paired managed resource is already claimed by another list resource"
		}
		*diags = append(*diags, diagnostics.Diagnostic{
			Severity: diagnostics.Warning,
			Summary:  fmt.Sprintf("no list resource is generated for %s %s", lr.ListMapping.Method, lr.ListMapping.PathTemplate),
			Detail: fmt.Sprintf(
				"A list resource has to have the type name of a managed resource, and %s. "+
					"Add the missing CRUD operations to the spec, or declare the list with a generator.yaml "+
					"list_resource_overrides entry whose resource names a managed resource.", reason),
		})
	}
}

// pairListResourceIdentities copies each list resource's identity schema onto
// the managed resource that shares its type name. terraform query types the
// identities a list resource streams against the managed resource's identity
// schema (ResourceWithIdentity), so the two must be identical; a list resource
// whose type name has no matching managed resource is not registered by the
// generator's listRegistrationBody, so it is skipped here too.
func pairListResourceIdentities(provider *ir.ProviderIR) {
	resourcesByType := make(map[string]int, len(provider.Resources))
	for i := range provider.Resources {
		resourcesByType[provider.Resources[i].TypeName] = i
	}
	for i := range provider.ListResources {
		lr := &provider.ListResources[i]
		if len(lr.IdentitySchema.Attributes) == 0 {
			continue
		}
		idx, ok := resourcesByType[lr.TypeName]
		if !ok {
			continue
		}
		attrs := slices.DeleteFunc(slices.Clone(lr.IdentitySchema.Attributes), func(a ir.AttributeIR) bool {
			return generator.IsFixedIdentity(provider.Resources[idx], a)
		})
		if len(attrs) > 0 {
			lr.IdentitySchema.Attributes = attrs
		}
		identity := lr.IdentitySchema
		provider.Resources[idx].IdentitySchema = &identity
	}
}

// matchItemProperty resolves an instance path parameter name to the item
// object property that holds its value, returning that property's original
// (wire) name. The path parameter and the item identifier commonly differ in
// name — e.g. SpaceTraders GET /my/ships/{shipSymbol} returns ships whose
// identifier property is "symbol", not "shipSymbol" — so the identity
// extraction must probe the item's actual JSON key, not the path parameter
// name. Matching is: exact name first, then the last camelCase word of the
// parameter compared case-insensitively to the item properties (shipSymbol →
// "symbol"). When no property matches, the parameter name itself is returned
// (a best-effort wire name; the list extraction still falls back to "id").
// The result is deterministic: when several properties match, the
// lexicographically smallest name wins.
func matchItemProperty(param string, props map[string]transformer.SchemaSpec) string {
	if _, ok := props[param]; ok {
		return param
	}
	parts := strings.Split(transformer.ToSnakeCase(param), "_")
	last := strings.ToLower(parts[len(parts)-1])
	var match string
	for name := range props {
		if strings.EqualFold(name, last) {
			if match == "" || name < match {
				match = name
			}
		}
	}
	if match != "" {
		return match
	}
	return param
}
