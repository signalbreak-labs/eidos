package pipeline

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/parser"
	"github.com/signalbreak-labs/eidos/pkg/transformer"
)

// IsItemPath reports whether path addresses a single item by a path parameter,
// e.g. "/pets/{id}". Operations on item paths are treated as resource reads,
// updates, or deletes; operations on collection paths are treated as creates or
// custom actions.
func IsItemPath(path string) bool {
	return strings.Contains(path, "{")
}

// lookupTransformerOp returns the transformer Operation for a path/method pair,
// or nil when the pair is absent from the map (e.g. an unsupported method that
// OperationsFromSpecWithDiagnostics did not normalize).
func lookupTransformerOp(pathOps map[string]map[transformer.HTTPMethod]transformer.Operation, path, method string) *transformer.Operation {
	methods, ok := pathOps[path]
	if !ok {
		return nil
	}
	hm := transformer.HTTPMethod(strings.ToUpper(method))
	op, ok := methods[hm]
	if !ok {
		return nil
	}
	return &op
}

func resourceName(op *parser.Operation, method, path string) string {
	if op != nil && strings.TrimSpace(op.OperationID) != "" {
		return transformer.ToSnakeCase(op.OperationID)
	}
	return transformer.NormalizeOperationID("", method, path)
}

// operationMapping maps an operation, as parserOp returns it, to the request a
// generated body sends. top is the transformer's view of the same operation
// (nil when it has none): it selected the request media type and unwrapped the
// response envelope that the schemas are built from.
func operationMapping(method, path string, op *parser.Operation, top *transformer.Operation) ir.OperationMappingIR {
	query, header, cookie, formData := paramsFromOperation(op)
	mediaType := mediaTypeOf(top)
	if mediaType != "" && !isFormMediaType(mediaType) {
		// The body also has a form variant, which is not the one that is sent.
		formData = nil
	}
	m := ir.OperationMappingIR{
		Method:               method,
		PathTemplate:         path,
		SuccessCodes:         successCodesFromResponses(op),
		ErrorMappings:        errorMappingsFromResponses(op),
		QueryParams:          query,
		HeaderParams:         header,
		CookieParams:         cookie,
		FormDataParams:       formData,
		SecurityRequirements: securityRequirementsFromOp(op),
		ResponseEnvelope:     envelopeOf(top),
		MediaType:            mediaType,
	}
	if op != nil {
		m.OperationID = op.OperationID
	}
	// A declared request body disables bodiless wiring for actions, list
	// resources, and ephemeral resources: the generated client only encodes
	// request bodies through the resource CRUD path, so a bodiless call would
	// silently drop the practitioner's request body. Carry a non-nil BodySchema
	// so the generator's wiring gates (planActionWiring / planListWiring /
	// planEphemeralWiring) keep those constructs honestly scaffolded. The value
	// is a presence marker: no generator path reads BodySchema's contents, and
	// resource CRUD bodies get their schema from the transformer's RequestSchema.
	if op != nil && op.RequestBody != nil && len(op.RequestBody.Content) > 0 {
		m.BodySchema = &ir.SchemaIR{}
	}
	return m
}

// defaultSuccessCodes returns the usual success codes of an operation that is
// only known by its method and path.
func defaultSuccessCodes(method string) []int {
	switch method {
	case "POST":
		return []int{201, 200}
	case "DELETE":
		return []int{204, 200}
	default:
		return []int{200}
	}
}

// isFormMediaType reports whether a request body of this media type is sent as
// form fields.
func isFormMediaType(mediaType string) bool {
	kind := transformer.RequestBodyKind(mediaType)
	return kind == "form" || kind == "multipart"
}

// effectiveOperation returns a copy of op with its references resolved and the
// parameters it inherits from its path item. An operation-level parameter
// overrides the path-level one with the same name and location. The shared
// parser model is not changed, because it records which references are in use.
func effectiveOperation(spec *parser.Spec, pi *parser.PathItem, op *parser.Operation) *parser.Operation {
	if op == nil {
		return nil
	}
	type key struct{ name, in string }
	seen := make(map[key]bool)
	out := *op
	out.Parameters = nil
	add := func(params []parser.Parameter) {
		for _, p := range params {
			resolved := resolveParamRef(spec, p)
			if resolved == nil {
				continue // reported when the operation was converted
			}
			k := key{resolved.Name, strings.ToLower(resolved.In)}
			if seen[k] {
				continue
			}
			seen[k] = true
			out.Parameters = append(out.Parameters, *resolved)
		}
	}
	add(op.Parameters)
	if pi != nil {
		add(pi.Parameters)
	}
	if spec == nil {
		return &out
	}
	if op.RequestBody != nil && op.RequestBody.Ref != "" {
		if body, _ := spec.ResolveRequestBodyReference(op.RequestBody); body != nil {
			out.RequestBody = body
		}
	}
	cloned := false
	for code, resp := range op.Responses {
		if resp == nil || resp.Ref == "" {
			continue
		}
		resolved, _ := spec.ResolveResponseReference(resp)
		if resolved == nil {
			continue
		}
		if !cloned {
			out.Responses, cloned = maps.Clone(op.Responses), true
		}
		out.Responses[code] = resolved
	}
	return &out
}

// paramsFromOperation splits an operation's parameters into query, header,
// cookie, and formData ParamIRs. Path parameters are not surfaced here: wired
// bodies substitute path placeholders from the resource schema directly (see
// resolvePathSubstitution), so carrying them on the mapping would be redundant.
// Cookie parameters are wired onto the request as Cookie headers (see
// requestCookieStmts). formData parameters (FormDataParams) become a
// form or multipart body. The generator does not wire an operation that has one
// it cannot send; the transformer warns about it.
func paramsFromOperation(op *parser.Operation) (query, header, cookie, formData []ir.ParamIR) {
	if op == nil {
		return nil, nil, nil, nil
	}
	for _, p := range op.Parameters {
		switch strings.ToLower(p.In) {
		case "query":
			query = append(query, paramIR(p))
		case "header":
			header = append(header, paramIR(p))
		case "cookie":
			cookie = append(cookie, paramIR(p))
		case "formdata":
			formData = append(formData, paramIR(p))
		}
	}
	// OpenAPI 2.0 formData parameters are normalized by the v2 parser into a
	// request-body content schema (and dropped from op.Parameters); decompose
	// that schema back into per-field parameters so grouped v2 resources
	// populate FormDataParams and their form/multipart bodies wire. The media
	// type itself is already carried on OperationMappingIR.MediaType.
	if len(formData) == 0 {
		formData = append(formData, v2FormDataParams(op)...)
	}
	return query, header, cookie, formData
}

// v2FormDataParams decomposes an OpenAPI 2.0 formData request body (the
// form/multipart content schema buildFormDataContent built from the operation's
// in: formData parameters) back into per-field ParamIRs. Without this
// decomposition FormDataParams stays empty for grouped v2 resources and the
// generator's form/multipart body builders (formBodyStmts, multipartBodyStmts)
// never fire, so the create/update bodies stay honestly scaffolded even though
// the IR-level machinery is implemented and tested.
func v2FormDataParams(op *parser.Operation) []ir.ParamIR {
	if op == nil || op.RequestBody == nil {
		return nil
	}
	for _, ct := range []string{"application/x-www-form-urlencoded", "multipart/form-data"} {
		mt := op.RequestBody.Content[ct]
		if mt == nil || mt.Schema == nil || len(mt.Schema.Properties) == 0 {
			continue
		}
		required := make(map[string]bool, len(mt.Schema.Required))
		for _, name := range mt.Schema.Required {
			required[name] = true
		}
		names := make([]string, 0, len(mt.Schema.Properties))
		for name := range mt.Schema.Properties {
			names = append(names, name)
		}
		sort.Strings(names)
		out := make([]ir.ParamIR, 0, len(names))
		for _, name := range names {
			prop := mt.Schema.Properties[name]
			out = append(out, ir.ParamIR{
				Name:     name,
				In:       "formdata",
				Required: required[name],
				Schema:   ir.SchemaIR{Type: paramPrimitiveType(prop), Format: prop.Format},
			})
		}
		return out
	}
	return nil
}

// paramIR converts a parser parameter to its IR form, carrying a best-effort
// primitive schema type so downstream consumers can distinguish scalar
// parameters from structured ones. The schema's const/default/enum are carried
// so a path parameter that is not a resource attribute (e.g. a shared
// {apiVersion} versioning segment with enum ["v4","v4beta"]) can be substituted
// with a static literal by the generator's resolvePathSubstitution, wiring the
// resource instead of leaving it an honest scaffold.
func paramIR(p parser.Parameter) ir.ParamIR {
	s := ir.SchemaIR{Type: paramPrimitiveType(p.Schema), Format: paramFormat(p.Schema)}
	if p.Schema != nil {
		if len(p.Schema.Enum) > 0 {
			s.EnumValues = p.Schema.Enum
		}
		if p.Schema.Default != nil {
			d := p.Schema.Default
			s.Default = &d
		}
		if p.Schema.Const != nil {
			c := p.Schema.Const
			s.Const = &c
		}
	}
	separator := ""
	if strings.EqualFold(p.In, "query") && p.Schema != nil && schemaTypeString(p.Schema) == "array" {
		// The transformer reports a style this does not cover.
		separator, _ = parser.QueryArraySeparator(p.Style, p.Explode)
	}
	objectStyle, pathPrefix := "", ""
	switch {
	case strings.EqualFold(p.In, "query") && p.Schema != nil && schemaTypeString(p.Schema) == "object":
		objectStyle = parser.QueryObjectStyle(p.Style, p.Explode)
	case strings.EqualFold(p.In, "path"):
		pathPrefix = parser.PathParameterPrefix(p.Name, p.Style)
	}
	return ir.ParamIR{
		Name:           p.Name,
		In:             p.In,
		Description:    p.Description,
		Required:       p.Required,
		Schema:         s,
		Deprecated:     p.Deprecated,
		ArraySeparator: separator,
		ObjectStyle:    objectStyle,
		PathPrefix:     pathPrefix,
	}
}

// resolveParamRef resolves a parser parameter's $ref against the spec's
// components/parameters, returning the dereferenced parameter. A parameter with
// no $ref (declared inline) is returned as-is. This mirrors the transformer's
// resolveParameter so path-level parameters referenced by $ref expose their
// schema (and const/default/enum) to paramIR.
func resolveParamRef(spec *parser.Spec, p parser.Parameter) *parser.Parameter {
	if p.Ref == "" || spec == nil {
		return &p
	}
	resolved, _ := spec.ResolveParameterReference(&p)
	return resolved
}

// pathParamIRs returns the operation's path parameters, sorted by name for
// deterministic IR. Only managed-resource CRUD mappings consume PathParams (via
// resolvePathSubstitution); data sources, actions, ephemerals, and lists
// resolve their paths against their own config schemas, so this is only
// populated for resource operations.
func pathParamIRs(op *parser.Operation) []ir.ParamIR {
	if op == nil {
		return nil
	}
	var out []ir.ParamIR
	for _, p := range op.Parameters {
		if strings.EqualFold(p.In, "path") {
			out = append(out, paramIR(p))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// resourceOperationMapping builds the mapping of a managed resource's CRUD
// step. It adds the path parameters, which let the generator substitute a
// literal for a path segment that is not a resource attribute (e.g. a shared
// {apiVersion}), and the conditional request headers.
func resourceOperationMapping(spec *parser.Spec, step *transformer.Operation) ir.OperationMappingIR {
	op := parserOp(spec, step.Path, string(step.Method))
	m := operationMapping(string(step.Method), step.Path, op, step)
	m.PathParams = pathParamIRs(op)
	applyConditionalHeaders(op, &m)
	return m
}

// applyConditionalHeaders records the operation's If-Match / If-None-Match
// request headers on a managed-resource mapping and removes them from
// HeaderParams. The generated provider manages these ETag headers itself
// (private state), so they must not be resolved against schema attributes.
// ResponseETag records whether a success response declares an ETag header.
func applyConditionalHeaders(op *parser.Operation, m *ir.OperationMappingIR) {
	if op == nil {
		return
	}
	for _, p := range op.Parameters {
		if !strings.EqualFold(p.In, "header") {
			continue
		}
		presence := ir.ConditionalHeaderOptional
		if p.Required {
			presence = ir.ConditionalHeaderRequired
		}
		switch name := strings.TrimSpace(p.Name); {
		case strings.EqualFold(name, transformer.HeaderIfMatch):
			m.IfMatch = presence
		case strings.EqualFold(name, transformer.HeaderIfNoneMatch):
			m.IfNoneMatch = presence
		}
	}
	m.HeaderParams = slices.DeleteFunc(m.HeaderParams, func(p ir.ParamIR) bool {
		return transformer.IsConditionalHeader(p.Name)
	})
	if len(m.HeaderParams) == 0 {
		m.HeaderParams = nil
	}
	m.ResponseETag = successResponseDeclaresETag(op)
}

// successResponseDeclaresETag reports whether any 2xx response of the
// operation declares an ETag response header (case-insensitive).
func successResponseDeclaresETag(op *parser.Operation) bool {
	for code, resp := range op.Responses {
		n, ok := parseStatusCode(code)
		if !ok || n < 200 || n >= 300 || resp == nil {
			continue
		}
		for name := range resp.Headers {
			if strings.EqualFold(strings.TrimSpace(name), "ETag") {
				return true
			}
		}
	}
	return false
}

// paramFormat carries a parameter schema's OpenAPI format onto the IR so the
// generator can distinguish binary string formData (format: binary → multipart
// file part) from plain string formData (form text field) when the operation's
// media type is multipart/form-data.
func paramFormat(schema *parser.Schema) string {
	if schema == nil {
		return ""
	}
	return schema.Format
}

// paramPrimitiveType maps a parameter's schema to an IR primitive type when it
// is a simple scalar. Non-scalar or absent schemas yield an empty type so the
// generator treats the parameter as unmapped unless a same-named schema
// attribute supplies the value.
func paramPrimitiveType(schema *parser.Schema) ir.PrimitiveType {
	if schema == nil {
		return ""
	}
	switch schemaTypeString(schema) {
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

// schemaTypeString extracts the type name from a parser schema whose Type is
// either a string (OpenAPI 2.0/3.0) or a slice (3.1, where it may list several
// types). The first non-null type is used; an absent or empty type yields "".
func schemaTypeString(schema *parser.Schema) string {
	switch v := schema.Type.(type) {
	case string:
		return v
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && s != "null" {
				return s
			}
		}
	case []string:
		for _, s := range v {
			if s != "null" {
				return s
			}
		}
	}
	return ""
}

// successCodesFromResponses returns the 2xx status codes an operation
// declares, sorted so that generation stays deterministic. It returns nil when
// any 2xx code means success: the operation declares the range 2XX, or it
// declares no such code, like one that only has a default response.
func successCodesFromResponses(op *parser.Operation) []int {
	if op == nil {
		return nil
	}
	var codes []int
	for code := range op.Responses {
		if strings.EqualFold(code, "2XX") {
			return nil
		}
		if n, ok := parseStatusCode(code); ok && n >= 200 && n < 300 {
			codes = append(codes, n)
		}
	}
	sort.Ints(codes)
	return codes
}

// errorMappingsFromResponses collects 4xx/5xx response codes with their spec
// descriptions, so generated wired bodies can surface per-code diagnostics
// instead of a generic client error. Returns nil when there are none.
func errorMappingsFromResponses(op *parser.Operation) map[int]ir.ErrorMappingIR {
	if op == nil || len(op.Responses) == 0 {
		return nil
	}
	m := make(map[int]ir.ErrorMappingIR)
	for code, resp := range op.Responses {
		n, ok := parseStatusCode(code)
		if !ok || n < 400 {
			continue
		}
		desc := ""
		if resp != nil {
			desc = resp.Description
		}
		m[n] = ir.ErrorMappingIR{StatusCode: n, Description: desc}
	}
	if len(m) == 0 {
		return nil
	}
	return m
}

// parseStatusCode parses a numeric HTTP status code key. Non-numeric keys
// ("default"), range keys ("2xx"), and out-of-range values are rejected.
func parseStatusCode(code string) (int, bool) {
	n, err := strconv.Atoi(code)
	if err != nil || n < 100 || n > 599 {
		return 0, false
	}
	return n, true
}

// operationDescription picks the most useful human-readable description for a
// construct (resource, data source, or action) inferred from an OpenAPI
// operation. Operations carry both a short summary and a verbose description;
// either is acceptable, but some specs (notably the Gigamon GigaVUE-FM bundle)
// accidentally copy a referenced schema component name into the operation
// description field (e.g. description "GigaAlarmBulkAcknowledgementSpec"
// alongside summary "Acknowledge Multiple Alarms"). A bare PascalCase
// identifier with no whitespace is not a description a practitioner can use, so
// such leaked titles are skipped in favor of the summary. The fallback chain
// is:
//
//  1. op.Description, when it reads as a sentence (contains whitespace)
//  2. op.Summary, when present
//  3. fallback (a construct-specific generated phrase, or "" for actions)
//
// This keeps real verbose descriptions, fills the many constructs whose only
// human-readable field is the summary, and never surfaces a leaked schema
// title as the description. The same chain is applied to resources, data
// sources, and actions so the generated schema MarkdownDescription and the
// docs front matter stay consistent and non-empty.
func operationDescription(op *parser.Operation, fallback string) string {
	if op == nil {
		return fallback
	}
	if desc := strings.TrimSpace(op.Description); desc != "" && strings.ContainsAny(desc, " \t\n") {
		return desc
	}
	if summary := strings.TrimSpace(op.Summary); summary != "" {
		return summary
	}
	return fallback
}

// deprecationMessage returns the standard deprecation message for a construct
// whose source OpenAPI operation declares deprecated: true. OpenAPI carries no
// message with the boolean flag, so a fixed honest message naming the construct
// kind is used. An empty kind yields the empty message (not deprecated).
func deprecationMessage(kind string, deprecated bool) string {
	if !deprecated {
		return ""
	}
	return fmt.Sprintf("This %s is deprecated.", kind)
}

// humanizeConstructName turns a snake_case construct name into a space-separated
// phrase for use in a generated description fallback (e.g. "alert_policy" ->
// "alert policy").
func humanizeConstructName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "resource"
	}
	return strings.ReplaceAll(name, "_", " ")
}
