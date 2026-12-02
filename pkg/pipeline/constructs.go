package pipeline

import (
	"fmt"
	"slices"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/parser"
	"github.com/signalbreak-labs/eidos/pkg/transformer"
)

func dataSourceFromOperation(op *parser.Operation, providerName, path, method string, pathOps map[string]map[transformer.HTTPMethod]transformer.Operation, diags *diagnostics.Diagnostics) ir.DataSourceIR {
	name := resourceName(op, method, path)
	ds := ir.DataSourceIR{
		Name:            name,
		FullName:        providerName + "_" + name,
		TypeName:        providerName + "_" + name,
		Description:     operationDescription(op, fmt.Sprintf("Reads the %s data source.", humanizeConstructName(name))),
		SourceOperation: op.OperationID,
		ReadMapping:     operationMapping(method, path, op, lookupTransformerOp(pathOps, path, method)),
		// An operation marked deprecated: true surfaces as a deprecated data
		// source so the flag reaches the generated schema.
		DeprecationMessage: deprecationMessage("data source", op.Deprecated),
	}
	// Build the data source schema from the resolved read operation so the
	// generator can wire Read against real filter/output attributes instead of
	// an empty schema. pathOps carries the operation's
	// resolved response schema and merged parameters; when the operation is not
	// present there (e.g. an unsupported method), the schema stays empty and the
	// generator keeps the honest scaffold Read body.
	if top := lookupTransformerOp(pathOps, path, method); top != nil {
		ds.Schema = transformer.DataSourceSchema(*top, diags)
		// A top-level array response marks a list data source: the generator
		// wires its Read to fetch (and paginate) the pages and expose them as a
		// Computed `items` List attribute.
		if top.ResponseSchema != nil && strings.EqualFold(top.ResponseSchema.Type, "array") {
			ds.IsList = true
		}
	}
	return ds
}

func actionFromOperation(op *parser.Operation, providerName, path, method string, pathOps map[string]map[transformer.HTTPMethod]transformer.Operation, diags *diagnostics.Diagnostics) ir.ActionIR {
	name := resourceName(op, method, path)
	// Build the config schema from the operation's parameters AND request-body
	// properties (via the transformer's ObjectSchemaFromOperation, the same
	// builder the ephemeral path uses) so a body-bearing action — even one the
	// generator keeps honestly scaffolded because the client cannot send its
	// body — still surfaces its intended inputs to the practitioner. Without
	// this, the essential register action would present an empty schema.
	configSchema := ir.ObjectSchemaIR{Attributes: actionConfigAttributes(op)}
	if top := lookupTransformerOp(pathOps, path, method); top != nil {
		configSchema = transformer.ObjectSchemaFromOperationWithDiagnostics(*top, diags)
	}
	// Actions have no result surface: the wired Invoke neither decodes a
	// response nor sets a result, so no response envelope is carried.
	invoke := operationMapping(method, path, op, lookupTransformerOp(pathOps, path, method))
	invoke.ResponseEnvelope = ""
	return ir.ActionIR{
		Name:            name,
		FullName:        providerName + "_" + name,
		TypeName:        providerName + "_" + name,
		Description:     actionDescription(op),
		SourceOperation: op.OperationID,
		InvokeMapping:   invoke,
		ConfigSchema:    configSchema,
	}
}

// actionDescription returns the description for an auto-inferred action. Actions
// have no natural noun phrase, so the empty-description fallback is "" (the
// generator omits an empty Description cleanly) rather than a generated
// sentence.
func actionDescription(op *parser.Operation) string {
	return operationDescription(op, "")
}

// actionConfigAttributes returns an attribute for each path, query, header and
// cookie parameter of an operation. Path parameters are always required. It has
// no attributes for the request body; actions get those from
// transformer.ObjectSchemaFromOperation instead, and functions have no body. A
// parameter that is not a primitive has an empty type, which the generator does
// not map.
func actionConfigAttributes(op *parser.Operation) []ir.AttributeIR {
	if op == nil {
		return nil
	}
	var attrs []ir.AttributeIR
	attributeName := transformer.ModelAttributeNamer()
	for _, p := range op.Parameters {
		if p.Name == "" {
			continue // Validation reports the missing name.
		}
		switch strings.ToLower(p.In) {
		case "path":
			attrs = append(attrs, ir.AttributeIR{
				Name:               attributeName(p.Name),
				WireName:           p.Name,
				Description:        p.Description,
				Required:           true,
				Schema:             ir.SchemaIR{Type: paramPrimitiveType(p.Schema)},
				Deprecated:         p.Deprecated,
				DeprecationMessage: deprecationMessage("parameter", p.Deprecated),
			})
		case "query", "header", "cookie":
			attrs = append(attrs, ir.AttributeIR{
				Name:               attributeName(p.Name),
				WireName:           p.Name,
				Description:        p.Description,
				Required:           p.Required,
				Schema:             ir.SchemaIR{Type: paramPrimitiveType(p.Schema)},
				Deprecated:         p.Deprecated,
				DeprecationMessage: deprecationMessage("parameter", p.Deprecated),
			})
		}
	}
	return attrs
}

// ephemeralLifecycle are the operations next to the one that opens an ephemeral
// resource that renew or close it. The first one that exists is used.
var ephemeralLifecycle = []struct {
	method, suffix string
	renews         bool
}{
	{"POST", "/renew", true},
	{"DELETE", "/close", false},
	{"DELETE", "/revoke", false},
}

func ephemeralFromOperation(spec *parser.Spec, op *parser.Operation, providerName, path, method string, pathOps map[string]map[transformer.HTTPMethod]transformer.Operation, diags *diagnostics.Diagnostics) ir.EphemeralResourceIR {
	name := resourceName(op, method, path)
	er := ir.EphemeralResourceIR{
		Name:            name,
		FullName:        providerName + "_" + name,
		TypeName:        providerName + "_" + name,
		Description:     operationDescription(op, fmt.Sprintf("Opens the %s ephemeral resource.", humanizeConstructName(name))),
		SourceOperation: op.OperationID,
		OpenMapping:     operationMapping(method, path, op, lookupTransformerOp(pathOps, path, method)),
	}
	// Build the config (input) schema from the open operation's path/query/header
	// parameters and the result (output) schema from its resolved response, so an
	// inferred ephemeral resource can wire its Open/Renew/Close bodies instead of
	// keeping an empty-schema scaffold. The transformer exposes
	// the same builders its own inferEphemeralResource uses.
	if top := lookupTransformerOp(pathOps, path, method); top != nil {
		er.ConfigSchema = transformer.ObjectSchemaFromOperationWithDiagnostics(*top, diags)
		er.ResultSchema = transformer.ResultSchemaFromResponseWithDiagnostics(top.ResponseSchema, diags)
		for i := range er.ResultSchema.Attributes {
			if attr := &er.ResultSchema.Attributes[i]; attr.WholeBody {
				attr.Name = transformer.WholeResponseName(func(name string) bool {
					return slices.ContainsFunc(er.ConfigSchema.Attributes, func(a ir.AttributeIR) bool { return a.Name == name })
				})
			}
		}
		var conflicts map[string]string
		er.ConfigSchema.Attributes, er.ResultSchema.Attributes, conflicts = transformer.SeparateResults(er.ConfigSchema.Attributes, er.ResultSchema.Attributes)
		for _, name := range SortedKeys(conflicts) {
			*diags = append(*diags, diagnostics.Diagnostic{
				Severity: diagnostics.Warning,
				Summary:  "Configuration and result types conflict",
				Detail: fmt.Sprintf("Operation %q has a configuration value and a result for the attribute %q that have different types. "+
					"The attribute %q is for the configuration, and the computed attribute %q has the value of the result.",
					op.OperationID, name, name, conflicts[name]),
			})
		}
	}
	// Renew/Close are wired to the sibling lifecycle operations when the spec
	// declares them (POST <path>/renew, DELETE <path>/close, with DELETE
	// <path>/revoke as the close fallback), mirroring the transformer's
	// inferEphemeralResource. When no such operations exist the mappings stay
	// unset — never a placeholder pointing at the open operation.
	lifecycle := func(method, path string) *ir.OperationMappingIR {
		op := parserOp(spec, path, method)
		if op == nil {
			return nil
		}
		m := operationMapping(method, path, op, lookupTransformerOp(pathOps, path, method))
		m.ResponseEnvelope = ""
		return &m
	}
	for _, sibling := range ephemeralLifecycle {
		mapping := &er.CloseMapping
		if sibling.renews {
			mapping = &er.RenewMapping
		}
		if *mapping == nil {
			*mapping = lifecycle(sibling.method, path+sibling.suffix)
		}
	}
	for _, m := range []*ir.OperationMappingIR{er.RenewMapping, er.CloseMapping} {
		if m != nil {
			m.BodyParams = bodyParams(lookupTransformerOp(pathOps, m.PathTemplate, m.Method))
		}
	}
	if er.RenewMapping != nil {
		er.RenewMapping.ResponseEnvelope = envelopeOf(lookupTransformerOp(pathOps, er.RenewMapping.PathTemplate, er.RenewMapping.Method))
	}
	er.HasRenew = er.RenewMapping != nil
	er.HasClose = er.CloseMapping != nil
	return er
}

// bodyParams returns the properties of an operation's request body, sorted, or
// nil if it is not an object with properties.
func bodyParams(op *transformer.Operation) []ir.ParamIR {
	if op == nil || op.RequestSchema == nil || len(op.RequestSchema.OneOf)+len(op.RequestSchema.AnyOf) > 0 {
		return nil
	}
	var params []ir.ParamIR
	for _, name := range SortedKeys(op.RequestSchema.Properties) {
		if op.RequestSchema.Properties[name].ReadOnly {
			continue
		}
		params = append(params, ir.ParamIR{
			Name:     name,
			In:       "body",
			Required: slices.Contains(op.RequestSchema.Required, name),
		})
	}
	return params
}

// functionFromOperation builds a provider-defined function from an operation,
// inferring its signature: Arguments come from the operation's path, query,
// header, and cookie parameters (the same primitive mapping actions use), and
// ReturnType comes from the resolved response schema carried on pathOps.
// Primitives, arrays of primitives, and flat objects of primitives map
// directly; anything more complex falls back to a Dynamic return (honest, not
// a guessed String). The function body stays a scaffold (F4 is out of scope).
func functionFromOperation(op *parser.Operation, providerName, path, method string, pathOps map[string]map[transformer.HTTPMethod]transformer.Operation) ir.FunctionIR {
	name := resourceName(op, method, path)
	fn := ir.FunctionIR{
		Name:     name,
		FullName: providerName + "_" + name,
		// Provider-defined functions are invoked as provider::<provider>::<name>,
		// so the framework-registered name is the bare function name. Prefixing
		// it with the provider name (unlike managed resources, whose type names
		// require the prefix) doubles the prefix in the invocation:
		// provider::gigavuecore::gigavuecore_query_raw_data(...).
		TypeName:        name,
		Description:     operationDescription(op, fmt.Sprintf("Provider-defined function %s.", humanizeConstructName(name))),
		SourceOperation: op.OperationID,
		Arguments:       actionConfigAttributes(op),
	}
	if top := lookupTransformerOp(pathOps, path, method); top != nil && top.ResponseSchema != nil {
		fn.ReturnType = functionReturnSchema(top.ResponseSchema)
	}
	return fn
}

// functionReturnSchema maps a resolved response schema to a function return
// type. Only shapes the function generator can express are mapped — primitives,
// arrays of primitives, and flat objects of primitives; anything else (nested
// objects, unions, maps) resolves to TypeDynamic.
func functionReturnSchema(spec *transformer.SchemaSpec) ir.SchemaIR {
	primitive := func(t string) ir.PrimitiveType {
		switch strings.ToLower(t) {
		case "string":
			return ir.TypeString
		case "integer":
			return ir.TypeInt
		case "number":
			return ir.TypeFloat
		case "boolean":
			return ir.TypeBool
		}
		return ""
	}

	switch strings.ToLower(spec.Type) {
	case "array":
		if spec.Items != nil {
			if elem := primitive(spec.Items.Type); elem != "" {
				return ir.SchemaIR{Collection: &ir.CollectionType{Kind: ir.List, ElementType: ir.SchemaIR{Type: elem}}}
			}
		}
	case "object":
		if len(spec.Properties) > 0 {
			attrs := make([]ir.AttributeIR, 0, len(spec.Properties))
			flat := true
			for _, name := range SortedKeys(spec.Properties) {
				prop := spec.Properties[name]
				t := primitive(prop.Type)
				if t == "" {
					flat = false
					break
				}
				attrs = append(attrs, ir.AttributeIR{Name: name, Schema: ir.SchemaIR{Type: t}, Description: prop.Description})
			}
			if flat {
				return ir.SchemaIR{Attributes: attrs}
			}
		}
	default:
		if t := primitive(spec.Type); t != "" {
			return ir.SchemaIR{Type: t}
		}
	}
	return ir.SchemaIR{Type: ir.TypeDynamic}
}
