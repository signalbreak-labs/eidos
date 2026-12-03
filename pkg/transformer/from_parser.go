package transformer

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/parser"
)

// OperationsFromSpec converts a parsed, normalized OpenAPI spec into the
// transformer-internal path-operation map used by CRUD, data source, and list
// resource inference. It populates request/response metadata, response headers
// from successful responses, and operation extensions. Diagnostics produced
// during conversion (e.g. unrepresentable boolean schemas) are discarded; use
// OperationsFromSpecWithDiagnostics to surface them.
func OperationsFromSpec(spec *parser.Spec) map[string]map[HTTPMethod]Operation {
	ops, _ := OperationsFromSpecWithDiagnostics(spec)
	return ops
}

// OperationsFromSpecWithDiagnostics behaves like OperationsFromSpec but also
// returns the diagnostics collected while converting schemas, so callers can
// surface warnings about spec constructs the Terraform schema model cannot
// represent (such as boolean `items`/`additionalProperties` schemas) instead
// of dropping them silently.
func OperationsFromSpecWithDiagnostics(spec *parser.Spec) (map[string]map[HTTPMethod]Operation, diagnostics.Diagnostics) {
	ops, diags, _ := OperationsFromSpecWithOptions(context.Background(), spec, SchemaOptions{}) //nolint:errcheck // the only error is cancellation, and this context is never canceled
	return ops, diags
}

// OperationsFromSpecWithOptions is OperationsFromSpecWithDiagnostics with
// schema-conversion options (e.g. the recursion bound from generator.yaml
// max_recursion_depth). It stops with an error when ctx is canceled.
func OperationsFromSpecWithOptions(ctx context.Context, spec *parser.Spec, opts SchemaOptions) (map[string]map[HTTPMethod]Operation, diagnostics.Diagnostics, error) {
	if spec == nil || len(spec.Paths) == 0 {
		return nil, nil, nil
	}

	var diags diagnostics.Diagnostics
	opts.report = newSchemaReport()
	budget := newSchemaBudget(opts)
	out := make(map[string]map[HTTPMethod]Operation, len(spec.Paths))
	// Iterate paths in sorted order so diagnostics are appended deterministically
	// regardless of map iteration seed.
	for _, path := range sortedKeys(spec.Paths) {
		if err := ctx.Err(); err != nil {
			return nil, diags, err
		}
		pi := spec.Paths[path]
		var refDiags diagnostics.Diagnostics
		pi, refDiags = spec.ResolvePathItemReference(pi)
		diags = append(diags, refDiags...)
		spec.Paths[path] = pi
		if pi == nil {
			continue
		}
		ops := make(map[HTTPMethod]Operation)
		add := func(method HTTPMethod, op *parser.Operation) {
			if op == nil {
				return
			}
			ops[method] = operationFromParser(spec, path, method, op, pi, budget, &diags)
		}
		add(MethodGet, pi.Get)
		add(MethodPut, pi.Put)
		add(MethodPost, pi.Post)
		add(MethodDelete, pi.Delete)
		add(MethodPatch, pi.Patch)
		if len(ops) > 0 {
			out[path] = ops
		}
	}
	opts.report.flush(&diags)
	return out, spec.LocateDiagnostics(diags), nil
}

func operationFromParser(spec *parser.Spec, path string, method HTTPMethod, op *parser.Operation, pi *parser.PathItem, budget *schemaBudget, diags *diagnostics.Diagnostics) Operation {
	out := Operation{
		Method:      method,
		Path:        path,
		OperationID: op.OperationID,
		Summary:     op.Summary,
		Description: op.Description,
		Parameters:  parametersFromParser(spec, pi, op, budget, diags),
		Extensions:  shallowCopyExtensions(op.Extensions),
	}
	// formData parameters (OpenAPI 2.0 form-encoded request bodies) cannot be
	// wired: the generated request body only encodes JSON. Surface them as a
	// fail-loud warning so the construct is never silently dropped; the
	// generator keeps the operation honestly scaffolded.
	warnFormDataParameters(diags, op, pi)

	if op.RequestBody != nil {
		rb := resolveRequestBody(spec, op.RequestBody, diags)
		out.RequestBody = rb != nil && len(rb.Content) > 0
		out.RequestMediaType = selectMediaType(rb.Content)
		if s := firstContentSchema(rb.Content); s != nil {
			out.RequestSchema = budget.convert(spec, s, fmt.Sprintf("request body of %s %s", method, path), diags)
		}
		// Fail-loud for an unsupported request body media type. The generator
		// encodes JSON, form-urlencoded, multipart, and XML request bodies; any
		// other media type (e.g. application/octet-stream) leaves the operation
		// honestly scaffolded. Surface the limitation as a Warning so the construct
		// is not silently dropped to a JSON body, and the generator's scaffold is
		// explained.
		if out.RequestMediaType != "" && RequestBodyKind(out.RequestMediaType) == "unsupported" {
			*diags = append(*diags, diagnostics.Diagnostic{
				Severity: diagnostics.Warning,
				Summary:  "Unsupported request body media type",
				Detail: fmt.Sprintf(
					"operation %s declares request body media type %q, which the generator cannot encode. "+
						"Supported media types are application/json, application/x-www-form-urlencoded, "+
						"multipart/form-data, and application/xml; other media types leave the operation "+
						"honestly scaffolded (not wired to a remote API endpoint).",
					out.OperationID, out.RequestMediaType,
				),
			})
		}
	}

	if resp := successfulResponse(spec, op.OperationID, op.Responses, diags); resp != nil {
		out.ResponseBody = len(resp.Content) > 0
		if s := firstContentSchema(resp.Content); s != nil {
			out.ResponseSchema = budget.convert(spec, s, fmt.Sprintf("response of %s %s", method, path), diags)
			// Flatten a single-property response envelope (a common API
			// convention, e.g. SpaceTraders {data: <payload>} or DigitalOcean
			// {agent: <payload>}) so the Terraform schema exposes the payload
			// attributes directly instead of nesting them under a wrapper
			// attribute. The envelope key is recorded so the generator unwraps the
			// decoded response body to match.
			full := out.ResponseSchema
			out.ResponseSchema, out.ResponseEnvelope = UnwrapResponseEnvelope(full, out.RequestSchema)
			if out.ResponseEnvelope != "" {
				out.EnvelopedResponseSchema = full
			}
		}
		out.ResponseHeaders = headerNames(resp.Headers)
	}

	// Path-item and operation-level servers are parsed but the generated client
	// uses a single base URL derived from the spec-level servers, so an override
	// cannot be honored. Surface it fail-loud instead of dropping it silently.
	warnOperationServerOverride(diags, spec, pi, op, out.OperationID)

	// OpenAPI callbacks and response links are parsed into the spec model but
	// have no Terraform construct to map to. Surface them fail-loud instead of
	// dropping them silently.
	warnUnmappedCallbacks(diags, op)
	warnUnmappedLinks(diags, spec, op)

	return out
}

// warnUnmappedCallbacks records a fail-loud warning when an operation declares
// OpenAPI callbacks. Callbacks describe out-of-band requests the server may
// make to a client-supplied URL; eidos parses them into the spec model but has
// no Terraform construct to map them to, so they are dropped. The warning makes
// that visible instead of silent.
func warnUnmappedCallbacks(diags *diagnostics.Diagnostics, op *parser.Operation) {
	if len(op.Callbacks) == 0 {
		return
	}
	*diags = append(*diags, diagnostics.Diagnostic{
		Severity: diagnostics.Warning,
		Summary:  "operation callbacks are not mapped to a Terraform construct",
		Detail: fmt.Sprintf(
			"operation %q declares callback(s) %s. OpenAPI callbacks describe out-of-band "+
				"requests the server may make to a URL supplied by the client; eidos parses them "+
				"but does not map them to any Terraform resource, data source, or action, so they "+
				"are not generated.",
			op.OperationID, strings.Join(sortedKeys(op.Callbacks), ", "),
		),
	})
}

// warnUnmappedLinks records a fail-loud warning when an operation's responses
// declare OpenAPI links. Links describe follow-up requests derived from a
// response; eidos parses them into the spec model but has no Terraform
// construct to map them to, so they are dropped. The warning makes that visible
// instead of silent.
func warnUnmappedLinks(diags *diagnostics.Diagnostics, spec *parser.Spec, op *parser.Operation) {
	if len(op.Responses) == 0 {
		return
	}
	var names []string
	for _, code := range sortedKeys(op.Responses) {
		r := resolveResponse(spec, op.Responses[code], diags)
		if r == nil || len(r.Links) == 0 {
			continue
		}
		for _, name := range sortedKeys(r.Links) {
			names = append(names, code+"/"+name)
		}
	}
	if len(names) == 0 {
		return
	}
	*diags = append(*diags, diagnostics.Diagnostic{
		Severity: diagnostics.Warning,
		Summary:  "response links are not mapped to a Terraform construct",
		Detail: fmt.Sprintf(
			"operation %q declares response link(s) %s. OpenAPI links describe follow-up "+
				"requests derived from a response; eidos parses them but does not map them to any "+
				"Terraform resource, data source, or action, so they are not generated.",
			op.OperationID, strings.Join(names, ", "),
		),
	})
}

// warnOperationServerOverride records a fail-loud warning when an operation's
// effective servers (operation-level, else path-item-level, else global, per
// OpenAPI override semantics) differ from the spec-level servers. The generated
// client derives its single base URL from the spec-level servers, so any
// per-operation or per-path override is dropped; the warning makes that visible
// instead of silent.
func warnOperationServerOverride(diags *diagnostics.Diagnostics, spec *parser.Spec, pi *parser.PathItem, op *parser.Operation, operationID string) {
	global := parserServersToTransformer(spec.Servers)
	effective := NormalizeOperationServers(global, parserServersToTransformer(piServers(pi)), parserServersToTransformer(op.Servers))
	globalIR := NormalizeOperationServers(global, nil, nil)
	if reflect.DeepEqual(effective, globalIR) {
		return
	}
	*diags = append(*diags, diagnostics.Diagnostic{
		Severity: diagnostics.Warning,
		Summary:  "Operation server override not honored",
		Detail: fmt.Sprintf(
			"operation %s (or its path item) declares servers that differ from the spec-level servers. "+
				"The generated provider uses a single base URL from the spec-level servers, so this "+
				"per-operation/per-path server override is dropped. Move the override to the spec-level "+
				"servers list if the operation must target a different base URL.",
			operationID,
		),
	})
}

// piServers returns the path item's servers, or nil when the path item is absent.
func piServers(pi *parser.PathItem) []parser.Server {
	if pi == nil {
		return nil
	}
	return pi.Servers
}

func parametersFromParser(spec *parser.Spec, pi *parser.PathItem, op *parser.Operation, budget *schemaBudget, diags *diagnostics.Diagnostics) []Parameter {
	type key struct{ name, in string }
	seen := make(map[key]bool)
	var params []Parameter
	add := func(p parser.Parameter) {
		resolved := resolveParameter(spec, p, diags)
		if resolved.Name == "" {
			// Already reported as an error: the name is missing, or the
			// reference could not be resolved.
			return
		}
		k := key{resolved.Name, resolved.In}
		if seen[k] {
			return
		}
		seen[k] = true
		var schema *SchemaSpec
		paramType := ""
		itemsType := ""
		var defaultValue any
		if resolved.Schema != nil {
			defaultValue = resolved.Schema.Default
			schema = budget.convert(spec, resolved.Schema, fmt.Sprintf("%s parameter %q", resolved.In, resolved.Name), diags)
		}
		if example := scalarExample([]any{resolved.Example}, resolved.Examples); schema != nil && example != nil {
			// Several parameters can share the schema.
			withExample := *schema
			withExample.Example = example
			schema = &withExample
		}
		if schema != nil {
			paramType = schema.Type
			// An array parameter's element type comes from its `items` schema, so
			// that an array query parameter can be modeled as a List of the
			// element primitive instead of being flattened to a single string.
			if strings.EqualFold(paramType, "array") && schema.Items != nil {
				itemsType = schema.Items.Type
			}
		}
		if schema == nil && len(resolved.Content) > 0 {
			budget.opts.report.add(diags, diagnostics.Warning, resolved.SourceLocation, "Parameter has a media type",
				fmt.Sprintf("The %s parameter %q is serialized as %s. Its attribute is a string with the serialized value, "+
					"for example the result of jsonencode.", resolved.In, resolved.Name, strings.Join(sortedKeys(resolved.Content), " or ")))
		}
		if strings.EqualFold(resolved.In, "header") && !IsHeaderName(resolved.Name) {
			budget.opts.report.add(diags, diagnostics.Warning, resolved.SourceLocation, "Header name is not valid",
				fmt.Sprintf("%q cannot be the name of an HTTP header, so every request that sets this parameter fails before it is sent. Correct the name in the spec.", resolved.Name))
		}
		style := resolved.Style
		if paramType == "object" && strings.EqualFold(resolved.In, "query") {
			style = parser.QueryObjectStyle(resolved.Style, resolved.Explode)
		}
		params = append(params, Parameter{
			Name:        resolved.Name,
			In:          resolved.In,
			Description: resolved.Description,
			Required:    resolved.Required,
			Deprecated:  resolved.Deprecated,
			Schema:      schema,
			Type:        paramType,
			ItemsType:   itemsType,
			Default:     defaultValue,
			Style:       style,
			Fixed:       resolved.Schema != nil && (resolved.Schema.Const != nil || resolved.Schema.Default != nil || len(resolved.Schema.Enum) > 0),
		})
	}
	// Operation-level parameters take precedence over path-item parameters per
	// OpenAPI 3.x. Add operation params first so a path-level duplicate is skipped.
	for _, p := range op.Parameters {
		add(p)
	}
	if pi != nil {
		for _, p := range pi.Parameters {
			add(p)
		}
	}
	return params
}

// successfulResponse selects the operation's success response. It prefers an
// explicit 2xx (or 2XX wildcard) that actually carries a content schema: an
// empty 2xx (no content) must not shadow a content-bearing 2xx just because its
// status code sorts first. When no 2xx response exists it returns nil —
// the OpenAPI `default` response is the catch-all and frequently describes
// errors, so deriving the whole response shape from it would model a resource
// on an error schema; instead the operation stays honestly bodiless and a
// fail-loud warning is emitted.
func successfulResponse(spec *parser.Spec, operationID string, responses map[string]*parser.Response, diags *diagnostics.Diagnostics) *parser.Response {
	if len(responses) == 0 {
		return nil
	}

	// Collect success response keys: explicit 2xx codes plus OpenAPI 3 range
	// wildcards such as "2XX". A specific code is preferred over a wildcard at
	// the same hundred, so (sortKey, wildcard) sorts "200" before "2XX".
	type successKey struct {
		sortKey  int
		wildcard bool
		key      string
	}
	keys := make([]successKey, 0, len(responses))
	hasDefault := false
	for code := range responses {
		if code == "default" {
			hasDefault = true
			continue
		}
		if n, err := strconv.Atoi(code); err == nil {
			if n >= 200 && n < 300 {
				keys = append(keys, successKey{sortKey: n, key: code})
			}
			continue
		}
		if isRangeWildcard(code) {
			n := int(code[0]-'0') * 100
			if n >= 200 && n < 300 {
				keys = append(keys, successKey{sortKey: n, wildcard: true, key: code})
			}
		}
	}
	sort.SliceStable(keys, func(i, j int) bool {
		if keys[i].sortKey != keys[j].sortKey {
			return keys[i].sortKey < keys[j].sortKey
		}
		// Prefer the specific code over the wildcard at the same hundred.
		return !keys[i].wildcard && keys[j].wildcard
	})

	// Prefer the first 2xx that carries a content schema; keep the first
	// non-nil 2xx as the fallback so an all-empty 2xx set still yields the
	// lowest 2xx (its headers may still be meaningful for pagination).
	var fallback *parser.Response
	for _, k := range keys {
		r := resolveResponse(spec, responses[k.key], diags)
		if r == nil {
			continue
		}
		if fallback == nil {
			fallback = r
		}
		if firstContentSchema(r.Content) != nil {
			return r
		}
	}
	if fallback != nil {
		return fallback
	}

	// No 2xx response exists. Do not treat `default` as the success schema.
	if hasDefault && diags != nil {
		*diags = append(*diags, diagnostics.Diagnostic{
			Severity: diagnostics.Warning,
			Summary:  "operation has no 2xx response; default response is not used as the success schema",
			Detail: fmt.Sprintf(
				"operation %q declares no 2xx response (only a `default` and/or error responses). "+
					"The `default` response is the catch-all and frequently describes errors, so eidos "+
					"does not derive a response schema from it; the operation carries no response schema. "+
					"Declare an explicit 2xx response to model the payload.",
				operationID),
		})
	}
	return nil
}

// isRangeWildcard reports whether code is an OpenAPI 3 range response key of
// the form 1XX, 2XX, 3XX, 4XX, or 5XX (case-insensitive on the X digits).
func isRangeWildcard(code string) bool {
	if len(code) != 3 {
		return false
	}
	c := code[0]
	if c < '1' || c > '5' {
		return false
	}
	return (code[1] == 'X' || code[1] == 'x') && (code[2] == 'X' || code[2] == 'x')
}

func resolveResponse(spec *parser.Spec, r *parser.Response, diags *diagnostics.Diagnostics) *parser.Response {
	if r == nil || r.Ref == "" || spec == nil {
		return r
	}
	resolved, refDiags := spec.ResolveResponseReference(r)
	if diags != nil {
		*diags = append(*diags, refDiags...)
	}
	return resolved
}

func resolveRequestBody(spec *parser.Spec, rb *parser.RequestBody, diags *diagnostics.Diagnostics) *parser.RequestBody {
	if rb == nil || rb.Ref == "" || spec == nil {
		return rb
	}
	resolved, refDiags := spec.ResolveRequestBodyReference(rb)
	if diags != nil {
		*diags = append(*diags, refDiags...)
	}
	return resolved
}

// contentSchemaSpec converts the schema of a request or response body. A body
// declared as {"$ref": "#/components/schemas/Pet"} contributes Pet's real
// properties, and keeps its name for union wrapper naming.
func contentSchemaSpec(spec *parser.Spec, s *parser.Schema, opts SchemaOptions, diags *diagnostics.Diagnostics) (*SchemaSpec, int) {
	memo := newSchemaMemo(opts)
	target, refs := resolveSchemaRef(spec, s, diags)
	out := schemaSpecFromParserDepth(spec, target, 0, 0, nil, memo, diags)
	if out == nil {
		return nil, 0
	}
	for _, ref := range refs {
		applyRefSiblings(out, spec, ref, 0, 0, nil, memo, diags)
	}
	if out.RefName == "" {
		out.RefName = parser.ReferenceName(s.Ref)
	}
	finishSchema(out, opts.report, diags)
	return out, *memo.nodes
}

// resolveSchemaRef follows a schema's chain of references. It returns the
// schema the chain ends at and the references it passed through, innermost
// first, whose sibling keywords may still have to be applied. It stops on a
// cycle (the parser marks cyclic references Opaque, which the schema conversion
// honors as a boundary) or an unresolvable reference; the returned schema is
// then that reference itself.
func resolveSchemaRef(spec *parser.Spec, s *parser.Schema, diags *diagnostics.Diagnostics) (target *parser.Schema, refs []*parser.Schema) {
	if s == nil || spec == nil {
		return s, nil
	}
	visited := map[string]bool{}
	cur := s
	for cur.Ref != "" {
		key := spec.ReferenceKey(cur.Ref, cur.SourceLocation)
		if visited[key] {
			break
		}
		visited[key] = true
		resolved, refDiags := spec.ResolveSchemaReference(cur)
		if diags != nil {
			*diags = append(*diags, refDiags...)
		}
		if resolved == nil || resolved == cur {
			break
		}
		refs = append(refs, cur)
		cur = resolved
	}
	slices.Reverse(refs)
	return cur, refs
}

func resolveParameter(spec *parser.Spec, p parser.Parameter, diags *diagnostics.Diagnostics) *parser.Parameter {
	if p.Ref == "" || spec == nil {
		return &p
	}
	resolved, refDiags := spec.ResolveParameterReference(&p)
	if diags != nil {
		*diags = append(*diags, refDiags...)
	}
	return resolved
}

func firstContentSchema(content map[string]*parser.MediaType) *parser.Schema {
	name := selectMediaType(content)
	if name == "" {
		return nil
	}
	return content[name].Schema
}

// UnwrapResponseEnvelope flattens a single-property response envelope — a
// common API convention where the response is {<wrapper>: <payload>} plus
// optional "meta"/"links" companions — into the payload schema itself, returning
// the flattened schema and the envelope property name. It returns the input
// schema unchanged with an empty key when the response is not enveloped.
//
// The canonical {data: <payload>} envelope is always unwrapped. Any other
// single-property wrapper (e.g. {agent: {...}}, {role: {...}}) is unwrapped only
// when there is evidence the wrapper is an envelope rather than the resource's
// real shape: the create/update request body must NOT be the same
// single-property object (i.e. request and response are not both wrapped with
// the same key). When the request body is absent or a flat multi-field object,
// the wrapper is treated as an envelope. This prevents flattening a genuinely
// single-field resource whose request and response are both {<wrapper>: {...}},
// where the request body must carry the wrapper key. An operation without a
// request, such as a read, has no such evidence: ResourceCRUD.KeepRequestFields
// compares it with the other operations of its resource.
//
// The payload must be an object with properties, an unresolved $ref to one, a
// union, or an array; a scalar or map (additionalProperties) wrapper value is a legitimate
// field, not an envelope. Only "meta" and "links" are permitted as always-on
// companion properties. A collection envelope of the form {<items>: [...],
// context: {...}} is also unwrapped to the item array: "context" is
// pagination/request metadata, not a second payload. {object, context} is left
// wrapped — that is a real two-field resource. The generator reads the
// returned key to unwrap the decoded response body before applying it to the
// model, keeping the schema and the response consistent.
func UnwrapResponseEnvelope(spec, requestSpec *SchemaSpec) (*SchemaSpec, string) {
	if spec == nil || !strings.EqualFold(spec.Type, "object") || len(spec.Properties) == 0 {
		return spec, ""
	}
	// Scan for payload properties (the envelope wrapper). The conventional
	// envelope companions "meta" and "links" are allowed regardless of their
	// shape (pagination metadata is often an object with properties); a
	// non-companion property that is not a payload means this is a normal
	// multi-field object, not an envelope.
	var payloads []envelopePayload
	for name, p := range spec.Properties {
		if isEnvelopeCompanion(name) {
			continue
		}
		isPayload := (p.RefName != "" && p.Type == "") ||
			len(p.unionMembers()) > 0 ||
			(strings.EqualFold(p.Type, "object") && len(p.Properties) > 0) ||
			strings.EqualFold(p.Type, "array")
		if !isPayload {
			return spec, ""
		}
		payloads = append(payloads, envelopePayload{name: name, spec: p})
	}
	if key, cand, ok := collectionArrayEnvelope(payloads); ok {
		return cand, key
	}
	if len(payloads) != 1 {
		return spec, ""
	}
	candName := payloads[0].name
	cand := payloads[0].spec
	// A non-"data" wrapper is unwrapped only when the request body is not the
	// same single-property object. If request and response are both wrapped with
	// the same key, the wrapper is the resource's real shape (the request body
	// must carry it), not an envelope, so it is kept.
	if !strings.EqualFold(candName, "data") && requestSpec != nil &&
		strings.EqualFold(requestSpec.Type, "object") && len(requestSpec.Properties) == 1 {
		for reqKey := range requestSpec.Properties {
			if strings.EqualFold(reqKey, candName) {
				return spec, ""
			}
		}
	}
	return &cand, candName
}

type envelopePayload struct {
	name string
	spec SchemaSpec
}

func isEnvelopeCompanion(name string) bool {
	return strings.EqualFold(name, "meta") || strings.EqualFold(name, "links")
}

// collectionArrayEnvelope reports a collection envelope: exactly one array
// payload plus a "context" companion. Two arrays, or an object payload paired
// with context, are not collection envelopes.
func collectionArrayEnvelope(payloads []envelopePayload) (string, *SchemaSpec, bool) {
	if len(payloads) != 2 {
		return "", nil, false
	}
	var arrayName string
	var arraySpec *SchemaSpec
	hasContext := false
	for i := range payloads {
		p := &payloads[i]
		if strings.EqualFold(p.name, "context") {
			hasContext = true
			continue
		}
		if strings.EqualFold(p.spec.Type, "array") {
			if arraySpec != nil {
				return "", nil, false
			}
			arrayName = p.name
			cp := p.spec
			arraySpec = &cp
		}
	}
	if !hasContext || arraySpec == nil || arrayName == "" {
		return "", nil, false
	}
	return arrayName, arraySpec, true
}

// selectMediaType returns the media-type name whose schema is carried into the
// IR, chosen deterministically: application/json is preferred when it carries a
// schema, otherwise the first schema-bearing media type in lexicographic order
// (not map iteration order, which is random per run) so RequestSchema /
// ResponseSchema are deterministic for specs that use e.g.
// application/hal+json alongside application/problem+json. It returns ""
// when no media type carries a schema, so the request body media type is empty
// (the generator defaults to application/json) for bodiless or schema-less
// operations. The name is carried onto OperationMappingIR.MediaType so the
// generator emits the matching body encoding.
func selectMediaType(content map[string]*parser.MediaType) string {
	if len(content) == 0 {
		return ""
	}
	for _, name := range sortedKeys(content) {
		mt := content[name]
		if strings.EqualFold(name, "application/json") && mt != nil && mt.Schema != nil {
			return name
		}
	}
	for _, name := range sortedKeys(content) {
		mt := content[name]
		if mt != nil && mt.Schema != nil {
			return name
		}
	}
	return ""
}

// RequestBodyKind classifies a request body media type into the encoding the
// generator emits. "json" covers application/json and any JSON dialect whose
// media type ends in "+json" (e.g. application/hal+json) — those encode as JSON.
// "form", "multipart", and "xml" map to the matching body builder. Any other
// media type is "unsupported": the operation stays honestly scaffolded and the
// transformer emits a fail-loud Warning so the construct is not silently
// dropped to a JSON body. The comparison is case-insensitive and ignores an
// optional ";charset=..." suffix. Shared by the transformer warning and the
// generator dispatch so the two agree on what each media type means.
func RequestBodyKind(mt string) string {
	m := normalizeMediaType(mt)
	// An empty/absent media type defaults to JSON: a synthetic IR (test helpers)
	// or an operation whose request body content was not surfaced leaves
	// MediaType empty, and wiring a JSON body preserves the pre-A2 behavior and
	// the documented "JSON is the default for empty media types" contract. The
	// transformer's fail-loud warning is guarded on RequestMediaType != "" so an
	// absent media type never falsely reports an unsupported type.
	if m == "" {
		return "json"
	}
	if isJSONMediaType(m) {
		return "json"
	}
	// "*/*" (and the equivalent "application/octet-stream"-agnostic wildcard)
	// declares that the endpoint accepts any request body media type. The client
	// therefore chooses the encoding; JSON is the natural choice for a
	// Terraform provider's structured request body, matching the OpenAPI 2.0
	// convention that an unspecified content type defaults to application/json.
	// Real-world specs rely on this: Kubernetes declares consumes: ["*/*"] on
	// every create/update while its API server accepts JSON. Treating "*/*" as
	// JSON wires those operations instead of leaving them honestly scaffolded.
	if m == "*/*" {
		return "json"
	}
	switch m {
	case "application/x-www-form-urlencoded":
		return "form"
	case "multipart/form-data":
		return "multipart"
	case "application/xml", "text/xml":
		return "xml"
	}
	return "unsupported"
}

// normalizeMediaType lower-cases the media type and strips an optional
// ";charset=..." (or other parameter) suffix so "application/json; charset=utf-8"
// matches "application/json".
func normalizeMediaType(mt string) string {
	mt = strings.ToLower(strings.TrimSpace(mt))
	if i := strings.IndexByte(mt, ';'); i >= 0 {
		mt = strings.TrimSpace(mt[:i])
	}
	return mt
}

// isJSONMediaType reports whether a normalized media type is application/json or
// a JSON dialect (suffix "+json"), all of which the generator encodes as JSON.
func isJSONMediaType(m string) bool {
	return m == "application/json" || strings.HasSuffix(m, "+json")
}

func headerNames(headers map[string]*parser.Header) []string {
	if len(headers) == 0 {
		return nil
	}
	names := make([]string, 0, len(headers))
	for name := range headers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// maxSchemaDepth caps how deeply schemaSpecFromParser will recurse into nested
// schemas. It is a backstop against unbounded recursion on a deeply-nested or
// cyclic spec that escapes the parser's own depth limits after $ref expansion.
// The parser marks $ref cycles as Opaque, which schemaSpecFromParser
// honors as an opaque boundary; this depth cap guards the remaining (non-cyclic)
// deep-nesting path.
const maxSchemaDepth = 1000

// maxCyclicDepth bounds how many cyclic $ref edges schemaSpecFromParser descends
// along a single path before cutting the cycle to an opaque (scalar-only)
// boundary. It preserves the first-entry properties of a circular schema (the
// target's direct fields are emitted) while keeping the generated IR finite and
// shallow: a cyclic ref is expanded up to maxCyclicDepth levels, then deeper
// re-entry is treated as an opaque boundary instead of recursing forever.
//
// This is the resolution to the circular-schema tension documented in
// docs/PROJECT_DESIGN.md §12.4: cutting at the ref holder
// (depth 0) regressed first-entry circular refs to DynamicAttribute, while
// unbounded expansion produced an enormous IR that hung generation. Expanding a
// fixed number of levels keeps first-entry properties and bounds output size,
// and — because cycleDepth is the only path-varying dimension for an Opaque ref
// (cyclic refs are not added to the visited set) — the conversion of a schema at
// a given cycleDepth is path-independent, so memoizing on (schema, cycleDepth)
// is sound.
const maxCyclicDepth = 2

// schemaMemo caches the SchemaSpec conversion of a (non-ref parser.Schema,
// cycleDepth) pair so a shared sub-schema in a DAG is converted once per
// top-level conversion instead of once per path (exponential on real-world
// specs). The cycleDepth dimension is required for cyclic schemas: a schema
// reached after k cyclic-ref descents has a different (bounded) shape than the
// same schema reached after k+1, and the cycleDepth key keeps those distinct
// without conflating them. The memo is scoped to a single schemaSpecFromParser
// call, so concurrent conversions (e.g. the API server handling requests in
// parallel) never share a cache.
type schemaMemoKey struct {
	schema     *parser.Schema
	cycleDepth int
}

// schemaMemo carries the per-conversion memo plus the conversion options
// (the recursion bound), so both reach every recursive step without widening
// each signature.
type schemaMemo struct {
	entries        map[schemaMemoKey]schemaMemoEntry
	maxCyclicDepth int
	report         *schemaReport
	// maxNodes is the size limit of one converted schema; see schemaBudget.
	maxNodes int
	// nodes counts the fully expanded size of everything converted so far, so
	// the difference across a conversion is the size of its result. A memo hit
	// adds the size of the cached schema: the conversion shares it, but every
	// later stage copies it.
	nodes *int
}

// schemaMemoEntry is a converted schema and its fully expanded size.
type schemaMemoEntry struct {
	schema *SchemaSpec
	nodes  int
}

func newSchemaMemo(opts SchemaOptions) schemaMemo {
	depth := opts.MaxRecursionDepth
	if depth <= 0 {
		depth = maxCyclicDepth
	}
	maxNodes := opts.MaxSchemaNodes
	if maxNodes <= 0 {
		maxNodes = DefaultMaxSchemaNodes
	}
	return schemaMemo{
		entries:        make(map[schemaMemoKey]schemaMemoEntry),
		maxCyclicDepth: depth,
		maxNodes:       maxNodes,
		nodes:          new(int),
		report:         opts.report,
	}
}

// DefaultMaxSchemaNodes is the default for SchemaOptions.MaxSchemaNodes. The
// largest published specs need this much (Stripe's has 2.3 million nodes, for
// about 1.4 GB of memory), although a provider that size is too large for
// Terraform unless parts of it are skipped. Most large specs stay below 400,000.
const DefaultMaxSchemaNodes = 3_000_000

// SchemaOptions tunes the OpenAPI-schema → SchemaSpec conversion.
type SchemaOptions struct {
	// MaxRecursionDepth is how many times a recursive ($ref cycle) schema is
	// expanded before the recursion is cut (generator.yaml
	// max_recursion_depth). Zero uses the default (maxCyclicDepth). The
	// property that would recurse past the bound is left out of the schema.
	MaxRecursionDepth int
	// MaxSchemaNodes bounds the total size of all request and response
	// schemas, counted after every $ref is replaced by its target (a schema
	// used twice counts twice). Terraform schemas have no references, so a
	// small spec whose schemas refer to each other several times per level
	// expands exponentially. Zero uses DefaultMaxSchemaNodes.
	MaxSchemaNodes int

	// report is shared by all conversions of one specification.
	report *schemaReport
}

// schemaBudget enforces SchemaOptions.MaxSchemaNodes across the operations of a
// spec. Each schema is measured while it is converted, when shared parts are
// still stored once, so an oversized schema is cut before anything expands it.
type schemaBudget struct {
	opts     SchemaOptions
	limit    int
	used     int
	exceeded bool
}

func newSchemaBudget(opts SchemaOptions) *schemaBudget {
	limit := opts.MaxSchemaNodes
	if limit <= 0 {
		limit = DefaultMaxSchemaNodes
	}
	return &schemaBudget{opts: opts, limit: limit}
}

// convert converts s, or returns a schema without content once the spec's
// schemas exceed the limit. The first schema that does so is reported as an
// error, which fails the build; what names it there ("request body of
// operation x").
func (b *schemaBudget) convert(spec *parser.Spec, s *parser.Schema, what string, diags *diagnostics.Diagnostics) *SchemaSpec {
	if b.exceeded {
		return placeholderSchemaSpec(spec, s)
	}
	out, nodes := contentSchemaSpec(spec, s, b.opts, diags)
	b.used += nodes
	if b.used <= b.limit {
		return out
	}
	b.exceeded = true
	*diags = append(*diags, diagnostics.Diagnostic{
		Severity: diagnostics.Error,
		Summary:  "schemas are too large to expand",
		Detail: fmt.Sprintf("Terraform schemas cannot share definitions, so every $ref is replaced by a copy of its target. "+
			"With the %s, the schemas of this spec grow past the limit of %d nodes. "+
			"Exclude operations with skip_operations or include_operations, reduce repeated or nested references in the spec, lower max_recursion_depth, or raise limits.max_schema_nodes.",
			what, b.limit),
		SourceLocation: locPtrOrNil(s.SourceLocation),
	})
	return placeholderSchemaSpec(spec, s)
}

// placeholderSchemaSpec stands in for a schema that is too large to convert. It
// only has the type of the schema that s refers to.
func placeholderSchemaSpec(spec *parser.Spec, s *parser.Schema) *SchemaSpec {
	var ignored diagnostics.Diagnostics // Reported when the schema was converted or will be by validation.
	target, _ := resolveSchemaRef(spec, s, &ignored)
	if target == nil {
		return &SchemaSpec{}
	}
	return &SchemaSpec{Type: schemaTypeString(target.Type)}
}

func schemaSpecFromParser(spec *parser.Spec, s *parser.Schema, diags *diagnostics.Diagnostics) *SchemaSpec {
	return schemaSpecFromParserWithOptions(spec, s, SchemaOptions{}, diags)
}

// schemaSpecFromParserWithOptions is schemaSpecFromParser with options.
func schemaSpecFromParserWithOptions(spec *parser.Spec, s *parser.Schema, opts SchemaOptions, diags *diagnostics.Diagnostics) *SchemaSpec {
	return schemaSpecFromParserDepth(spec, s, 0, 0, nil, newSchemaMemo(opts), diags)
}

// applyConstraintsFromParser copies the scalar constraints (enum, const,
// pattern, length/bounds, multipleOf, collection sizes) from a parser.Schema
// onto a SchemaSpec so they survive into the ir.SchemaIR and the generated
// provider's validators. Without it, every enum/bound declared in a spec is
// silently dropped during conversion.
//
// The parser's numeric and size bounds are pointers, so a declared bound of 0
// (e.g. `minimum: 0`, which genuinely forbids negative values) is preserved.
// OpenAPI 3.0's boolean exclusiveMinimum/exclusiveMaximum are normalized to
// their 2020-12 numeric form: the flag migrates the sibling minimum/maximum
// into the exclusive field instead of setting both (which would emit
// contradictory validators).
func applyConstraintsFromParser(out *SchemaSpec, s *parser.Schema) {
	if s == nil {
		return
	}
	if len(s.Enum) > 0 {
		out.Enum = append([]any(nil), s.Enum...)
	}
	if s.Const != nil {
		c := s.Const
		out.Const = &c
	}
	out.Pattern = s.Pattern
	out.MinLength = s.MinLength
	out.MaxLength = s.MaxLength
	out.MinItems = s.MinItems
	out.MaxItems = s.MaxItems
	out.MinProperties = s.MinProperties
	out.MaxProperties = s.MaxProperties
	out.DependentRequired = s.DependentRequired
	out.Minimum, out.ExclusiveMinimum = inclusiveAndExclusive(s.Minimum, s.ExclusiveMinimum)
	out.Maximum, out.ExclusiveMaximum = inclusiveAndExclusive(s.Maximum, s.ExclusiveMaximum)
	out.MultipleOf = s.MultipleOf
	// An example is no constraint, but placeholders take it into account like
	// one, so it goes where the constraints go.
	out.Example = scalarExample(append([]any{s.Example}, s.ExamplesArray...), s.Examples)
}

// scalarExample returns the first scalar value of values, or else of the named
// examples in the order of their names.
func scalarExample(values []any, named map[string]*parser.Example) any {
	for _, name := range slices.Sorted(maps.Keys(named)) {
		if named[name] != nil {
			values = append(values, named[name].Value)
		}
	}
	for _, value := range values {
		switch value.(type) {
		case string, bool, int64, uint64, float64, json.Number:
			return value
		}
	}
	return nil
}

// inclusiveAndExclusive returns the inclusive and the exclusive bound that a
// pair of keywords, such as minimum and exclusiveMinimum, declares. In OpenAPI
// 3.0 the second one is a flag that makes the first one exclusive.
func inclusiveAndExclusive(bound *json.Number, exclusive any) (*json.Number, *json.Number) {
	switch v := exclusive.(type) {
	case bool:
		if v {
			return nil, bound
		}
	case json.Number:
		return bound, &v
	}
	return bound, nil
}

// schemaSpecFromParserDepth converts a parser.Schema into a SchemaSpec, recursing
// into items, object properties, and additionalProperties. A nested schema that
// is itself a $ref is resolved against spec.Components before descent (via
// resolveSchemaRef), so a body whose properties reference component schemas —
// not just a top-level request/response $ref — carries the referenced shape
// instead of falling back to Dynamic.
//
// cycleDepth counts how many cyclic (Opaque) $ref edges have been descended on
// the current path. It bounds circular-schema expansion: a cyclic ref is
// expanded up to maxCyclicDepth levels (preserving first-entry properties) and
// then cut to an opaque boundary, so the IR stays finite and shallow instead of
// re-expanding the dense component graph on every operation.
//
// Cycle safety is layered: (1) the parser marks $ref cycles as Opaque on the
// ref holder, and the Opaque branch below bounds expansion by cycleDepth; (2)
// resolveSchemaRef stops following a chained ref at a cycle; (3) the path-local
// visited set passed to each *acyclic* descent stops a $ref re-entered via
// object properties (a cross-property cycle the parser did not mark Opaque,
// e.g. a synthetic or malformed spec) from recursing to maxSchemaDepth. Cyclic
// (Opaque) refs are intentionally not added to visited, so the conversion of a
// schema at a given cycleDepth is path-independent and memoizing on
// (schema, cycleDepth) is sound. The visited set is copied only when an acyclic
// ref is resolved, so sibling properties (which do not grow the path) share it
// without interfering with each other.
func schemaSpecFromParserDepth(spec *parser.Spec, s *parser.Schema, depth, cycleDepth int, visited map[string]bool, memo schemaMemo, diags *diagnostics.Diagnostics) *SchemaSpec {
	if s == nil {
		return nil
	}
	// Resolve a nested $ref against the component schemas before processing, so
	// referenced properties/items/additionalProperties contribute their real
	// shape.
	if s.Ref != "" && spec != nil {
		refName := parser.ReferenceName(s.Ref)
		if s.Opaque {
			// A cyclic $ref. Bound expansion by cycleDepth so the circular schema
			// is expanded a fixed number of levels (preserving first-entry
			// properties) and then cut to an opaque boundary, instead of
			// re-expanding the cycle on every operation. Cyclic refs are not
			// added to the visited set: cycleDepth is the only path-varying
			// dimension, which keeps the (schema, cycleDepth) memo sound.
			if cycleDepth >= memo.maxCyclicDepth {
				cut := &SchemaSpec{
					Type:         schemaTypeString(s.Type),
					Description:  s.Description,
					Format:       s.Format,
					Nullable:     s.Nullable,
					RefName:      refName,
					RecursionCut: true,
				}
				applyConstraintsFromParser(cut, s)
				infoRecursionTruncated(diags, refName, memo.maxCyclicDepth, s.SourceLocation)
				return cut
			}
			return refSchemaSpec(spec, s, depth, cycleDepth+1, visited, memo, diags)
		}
		// An acyclic $ref. The visited set backstops cycles the parser did not
		// mark Opaque (a synthetic or malformed spec): if the same ref is already
		// on this descent path, stop — re-entering it is a cross-property cycle,
		// and descending would recurse to maxSchemaDepth and emit pathological
		// nesting. Treat the boundary as opaque (scalar fields only, no descent),
		// matching the Opaque handling below.
		refKey := spec.ReferenceKey(s.Ref, s.SourceLocation)
		if visited[refKey] {
			cut := &SchemaSpec{
				Type:        schemaTypeString(s.Type),
				Description: s.Description,
				Format:      s.Format,
				Nullable:    s.Nullable,
				RefName:     refName,
			}
			applyConstraintsFromParser(cut, s)
			return cut
		}
		// Copy the path-local visited set and add this ref so descendants see it,
		// without mutating the set shared with sibling properties.
		pathVisited := make(map[string]bool, len(visited)+1)
		for k := range visited {
			pathVisited[k] = true
		}
		pathVisited[refKey] = true
		visited = pathVisited
		return refSchemaSpec(spec, s, depth, cycleDepth, visited, memo, diags)
	}
	// A non-ref schema the parser marked Opaque (e.g. an additionalProperties
	// bare $ref that closes a cycle) is an opaque boundary too: keep its scalar
	// fields but do not descend, which would recurse forever.
	if s.Opaque {
		cut := &SchemaSpec{
			Type:        schemaTypeString(s.Type),
			Description: s.Description,
			Format:      s.Format,
			Nullable:    s.Nullable,
		}
		applyConstraintsFromParser(cut, s)
		return cut
	}
	// A non-ref schema is converted once per (schema, cycleDepth) and memoized:
	// the schema graph is a DAG whose shared sub-schemas would otherwise be
	// re-converted along every path (exponential on real-world specs). With the
	// cycleDepth bound above, a schema participating in a $ref cycle is cut after
	// a fixed number of levels, so the conversion result depends only on
	// (schema, cycleDepth) and memoizing on that pair is sound. The cached result
	// is returned as a shallow copy so callers that stamp a RefName
	// (operationFromParser, unionSpecsFromParser) never mutate the cache.
	key := schemaMemoKey{schema: s, cycleDepth: cycleDepth}
	if cached, ok := memo.entries[key]; ok {
		*memo.nodes += cached.nodes
		cp := *cached.schema
		return &cp
	}
	before := *memo.nodes
	*memo.nodes++
	out := schemaSpecFromParserDepthInner(spec, s, depth, cycleDepth, visited, memo, diags)
	nodes := *memo.nodes - before
	if nodes > memo.maxNodes {
		// Too large to expand. Dropping its content keeps the schemas that
		// contain it small enough to process; keeping a size above the limit
		// makes schemaBudget.convert report the error.
		out = &SchemaSpec{Type: out.Type}
		nodes = memo.maxNodes + 1
		*memo.nodes = before + nodes
	}
	memo.entries[key] = schemaMemoEntry{schema: out, nodes: nodes}
	// Return a copy on the first conversion too: callers stamp a RefName on the
	// result (operationFromParser, unionSpecsFromParser), and mutating the
	// memoized entry would leak that name into every later ref to the same
	// schema — which name survives then depends on map-iteration order and breaks
	// byte-identical determinism.
	cp := *out
	return &cp
}

// refSchemaSpec converts the schema that s, a reference, resolves to, together
// with the keywords next to each $ref on the way there.
func refSchemaSpec(spec *parser.Spec, s *parser.Schema, depth, cycleDepth int, visited map[string]bool, memo schemaMemo, diags *diagnostics.Diagnostics) *SchemaSpec {
	target, refs := resolveSchemaRef(spec, s, diags)
	out := schemaSpecFromParserDepth(spec, target, depth+1, cycleDepth, visited, memo, diags)
	if out == nil {
		return nil
	}
	for _, ref := range refs {
		applyRefSiblings(out, spec, ref, depth+1, cycleDepth, visited, memo, diags)
	}
	if out.RefName == "" {
		out.RefName = parser.ReferenceName(s.Ref)
	}
	return out
}

// schemaSpecFromParserDepthInner converts a non-ref parser.Schema into a
// SchemaSpec, recursing into items, object properties, and additionalProperties.
// It is the memoized body of schemaSpecFromParserDepth; callers must go through
// the memoizing wrapper so shared sub-schemas are converted once.
func schemaSpecFromParserDepthInner(spec *parser.Spec, s *parser.Schema, depth, cycleDepth int, visited map[string]bool, memo schemaMemo, diags *diagnostics.Diagnostics) *SchemaSpec {
	out := &SchemaSpec{
		Type:         schemaTypeString(s.Type),
		Description:  s.Description,
		Format:       s.Format,
		Nullable:     s.Nullable,
		UniqueItems:  s.UniqueItems,
		WriteOnly:    s.WriteOnly,
		ReadOnly:     s.ReadOnly,
		ForceNew:     extensionTruthy(s.Extensions, "x-terraform-force-new"),
		Deprecated:   s.Deprecated,
		Sensitive:    extensionTruthy(s.Extensions, "x-terraform-sensitive"),
		NotSensitive: extensionFalse(s.Extensions, "x-terraform-sensitive"),
		Required:     s.Required,
		Location:     s.SourceLocation,
	}
	if types := nonNullTypes(s.Type); len(types) > 1 && out.Type == "" {
		out.Types = types
	}
	applyConstraintsFromParser(out, s)
	// A depth backstop keeps a pathologically deep (non-cyclic) schema from
	// stack-overflowing; the Opaque/visited/cycleDepth guards above handle
	// cycles.
	if depth >= maxSchemaDepth {
		if s.Items != nil || s.AdditionalProperties != nil || len(s.Properties)+len(s.AllOf)+len(s.OneOf)+len(s.AnyOf) > 0 {
			memo.report.add(diags, diagnostics.Warning, s.SourceLocation, "Schema is nested too deeply",
				fmt.Sprintf("What is inside this schema is left out, because it is %d levels deep.", maxSchemaDepth))
		}
		return out
	}
	// Descents into items/properties/additionalProperties are not $ref descents,
	// so cycleDepth is propagated unchanged: only descending through a cyclic
	// $ref (handled in schemaSpecFromParserDepth) grows it.
	switch v := s.Items.(type) {
	case *parser.Schema:
		if v != nil {
			out.Items = schemaSpecFromParserDepth(spec, v, depth+1, cycleDepth, visited, memo, diags)
			// An array of a cut recursive schema is itself cut: its elements
			// have no shape left to model.
			if out.Items != nil && out.Items.RecursionCut {
				out.RecursionCut = true
			}
		}
	case bool:
		// items: false means no items are allowed; items: true is the permissive
		// default and dropping it is benign. Only the constraint (false) is both
		// unrepresentable in SchemaSpec and a real semantic loss, so warn.
		if !v {
			warnBooleanSchemaDropped(diags, "items", s.SourceLocation)
		}
	}
	convertKeywordsInto(out, spec, s, depth, cycleDepth, visited, memo, diags)
	if len(s.Properties) > 0 {
		convertPropertiesInto(out, spec, s, depth, cycleDepth, visited, memo, diags)
	}
	switch v := s.AdditionalProperties.(type) {
	case *parser.Schema:
		if v != nil {
			out.AdditionalProperties = schemaSpecFromParserDepth(spec, v, depth+1, cycleDepth, visited, memo, diags)
			if out.AdditionalProperties != nil && out.AdditionalProperties.RecursionCut {
				if len(out.Properties) == 0 {
					out.RecursionCut = true
				} else {
					out.AdditionalProperties = nil
				}
			}
		}
	case bool:
		if v {
			// additionalProperties: true means arbitrary extras are allowed,
			// which Terraform's closed object type cannot represent; the
			// generated schema is stricter than the spec. That loss is inert
			// in practice — a Terraform configuration cannot declare an
			// attribute the provider schema does not model, so no practitioner
			// input is ever rejected — so it is surfaced as Info, not Warning.
			// Warning here fired once per schema object (1,430 on
			// gigavuecore) and drowned out the actionable diagnostics;
			// dropping it silently would violate fail-loud.
			infoBooleanSchemaDropped(diags, "additionalProperties", s.SourceLocation)
		}
		// additionalProperties: false (a closed property set) is benign and
		// intentionally NOT warned: Terraform objects are closed by default, so
		// dropping the constraint changes nothing. Warning on it would flag a
		// no-op — real-world specs declare additionalProperties: false on
		// thousands of objects (Linode: 3147 vs only 4 true), and warning on
		// each drowns out genuine losses. The fail-loud principle targets
		// constructs that change behavior when dropped; false does not.
		out.ClosedProperties = !v
	}
	// allOf/oneOf/anyOf composition inside nested properties is handled by a
	// separate pass so the main conversion stays readable.
	flattenCompositionInto(out, spec, s, depth, cycleDepth, visited, memo, diags)
	return out
}

// convertKeywordsInto converts the keywords of JSON Schema that go beyond the
// shape of a value, and notes those that the generated provider cannot enforce.
func convertKeywordsInto(out *SchemaSpec, spec *parser.Spec, s *parser.Schema, depth, cycleDepth int, visited map[string]bool, memo schemaMemo, diags *diagnostics.Diagnostics) {
	for _, keyword := range []struct {
		name string
		used bool
	}{
		{"if/then/else", s.If != nil},
		{"dependentSchemas", len(s.DependentSchemas) > 0},
		{"unevaluatedProperties", s.UnevaluatedProperties != nil},
		{"unevaluatedItems", s.UnevaluatedItems != nil},
		{"prefixItems", len(s.PrefixItems) > 0},
		{"contains", s.Contains != nil},
		{"contentSchema", s.ContentSchema != nil},
	} {
		if keyword.used {
			memo.report.noteUnenforced(keyword.name, s.SourceLocation)
		}
	}
	if s.Not != nil {
		values, ok := excludedValues(spec, s.Not, diags)
		if !ok {
			memo.report.noteUnenforced("not (other than with enum or const)", s.SourceLocation)
		}
		out.Not = values
	}
	if s.PropertyNames != nil {
		names := schemaSpecFromParserDepth(spec, s.PropertyNames, depth+1, cycleDepth, visited, memo, diags)
		names.Type = "string"
		out.PropertyNames = names
	}
	for _, pattern := range sortedKeys(s.PatternProperties) {
		value := schemaSpecFromParserDepth(spec, s.PatternProperties[pattern], depth+1, cycleDepth, visited, memo, diags)
		if value == nil || value.RecursionCut {
			memo.report.noteUnenforced("patternProperties", s.SourceLocation)
			out.PatternProperties = nil
			return
		}
		if out.PatternProperties == nil {
			out.PatternProperties = make(map[string]SchemaSpec, len(s.PatternProperties))
		}
		out.PatternProperties[pattern] = *value
	}
}

// excludedValues returns the values that the schema under "not" matches. It
// reports false if the schema does more than to list them. A schema that only
// matches null excludes nothing: to leave an attribute out is not to set null.
func excludedValues(spec *parser.Spec, not *parser.Schema, diags *diagnostics.Diagnostics) ([]any, bool) {
	target, refs := resolveSchemaRef(spec, not, diags)
	listing := parser.Schema{
		Type: target.Type, Enum: target.Enum, Const: target.Const,
		// These say nothing about values.
		Title: target.Title, Description: target.Description, Format: target.Format,
		Example: target.Example, Examples: target.Examples, ExamplesArray: target.ExamplesArray,
		SourceLocation: target.SourceLocation, Extensions: target.Extensions,
	}
	if len(refs) > 0 || !reflect.DeepEqual(listing, *target) {
		return nil, false
	}
	switch {
	case target.Const != nil && len(target.Enum) == 0:
		return []any{target.Const}, true
	case target.Const == nil && len(target.Enum) > 0:
		return target.Enum, true
	}
	return nil, target.Type == "null"
}

// convertPropertiesInto converts s's object properties onto out. A property
// that recurses past max_recursion_depth is left out (reported once by
// infoRecursionTruncated) rather than kept as an empty placeholder that would
// render as Dynamic, and it is removed from out.Required.
func convertPropertiesInto(out *SchemaSpec, spec *parser.Spec, s *parser.Schema, depth, cycleDepth int, visited map[string]bool, memo schemaMemo, diags *diagnostics.Diagnostics) {
	out.Properties = make(map[string]SchemaSpec, len(s.Properties))
	// A property that is both required and readOnly is valid OpenAPI: it is
	// always present in responses and never sent in requests. The schema
	// builders already treat readOnly properties as Computed, so no
	// diagnostic is needed (and one would fire on correct specs).
	for _, name := range sortedKeys(s.Properties) {
		prop := s.Properties[name]
		if prop == nil {
			continue
		}
		child := schemaSpecFromParserDepth(spec, prop, depth+1, cycleDepth, visited, memo, diags)
		if child == nil {
			continue
		}
		// A property that recurses past max_recursion_depth is left out
		// (reported once by infoRecursionTruncated) rather than kept as
		// an empty placeholder that would render as Dynamic.
		if child.RecursionCut {
			// Copy before filtering: out.Required aliases the parser
			// schema's slice.
			kept := make([]string, 0, len(out.Required))
			for _, r := range out.Required {
				if r != name {
					kept = append(kept, r)
				}
			}
			out.Required = kept
			continue
		}
		out.Properties[name] = *child
	}
}

// flattenCompositionInto folds allOf/oneOf/anyOf composition on s into the
// already-built out SchemaSpec. allOf is flattened (merged) so a nested
// property that composes several object schemas carries the union of their
// properties instead of falling back to Dynamic; each member is converted
// through schemaSpecFromParserDepth (which recursively flattens its own allOf
// and resolves its $refs) and combined by refinement. oneOf/anyOf are
// captured onto out (OneOf/AnyOf/Discriminator, with variant RefNames) so the
// IR can represent the union: a top-level composition (depth 0, the
// response/request root schema) wires through to generation as a
// discriminated SingleNestedAttribute or split resources, while a nested
// composition becomes a typed variant object (one attribute per alternative,
// see typedUnionSchema) unless it is a discriminated union whose variants
// merge.
func flattenCompositionInto(out *SchemaSpec, spec *parser.Spec, s *parser.Schema, depth, cycleDepth int, visited map[string]bool, memo schemaMemo, diags *diagnostics.Diagnostics) {
	for _, member := range s.AllOf {
		if member == nil {
			continue
		}
		merged := schemaSpecFromParserDepth(spec, member, depth+1, cycleDepth, visited, memo, diags)
		if merged == nil {
			continue
		}
		description := out.Description
		conflicts := refinement{keepText: true}.refine(out, merged, "")
		// The text of a member only describes the whole if the schema has none
		// itself and the member is the only one or is written in place. Another
		// member is usually a base schema with a text about itself.
		if description != "" || (len(s.AllOf) > 1 && member.Ref != "") {
			out.Description = description
		}
		out.RecursionCut = out.RecursionCut || (merged.RecursionCut && len(s.AllOf) == 1 && len(out.Properties) == 0)
		if len(conflicts) > 0 {
			memo.report.add(diags, diagnostics.Warning, member.SourceLocation, "allOf members cannot be combined",
				fmt.Sprintf("%s of this allOf member cannot be combined with what the members before it or the schema itself declare, "+
					"so the first value is used.", strings.Join(conflicts, ", ")))
		}
	}
	for _, union := range []struct {
		members []*parser.Schema
		out     *[]SchemaSpec
	}{{s.OneOf, &out.OneOf}, {s.AnyOf, &out.AnyOf}} {
		if len(union.members) == 0 {
			continue
		}
		members, cut := unionSpecsFromParser(spec, union.members, depth, cycleDepth, visited, memo, diags)
		// A null alternative only says that the value can be null: this is how
		// OpenAPI 3.1 specs write an optional value of another type.
		values := slices.DeleteFunc(members, isNull)
		out.Nullable = out.Nullable || len(values) < len(members)
		switch {
		case len(*union.out) > 0:
			memo.report.noteUnenforced("oneOf or anyOf next to an allOf member that has one too", s.SourceLocation)
		case len(values) > 0:
			*union.out = values
			out.CutAlternatives = cut
		case cut && !out.hasShape():
			// Every alternative recurses further: like a property that does,
			// the value is left out.
			out.RecursionCut = true
		}
	}
	if len(s.OneOf) > 0 || len(s.AnyOf) > 0 {
		out.Discriminator = discriminatorSpecFromParser(s.Discriminator)
	}
}

// isNull reports whether null is the only value of s.
func isNull(s SchemaSpec) bool {
	return s.Type == "null" || (len(s.Enum) > 0 && !slices.ContainsFunc(s.Enum, func(v any) bool { return v != nil }))
}

// unionSpecsFromParser converts oneOf/anyOf variant schemas, recording each
// variant's RefName from its $ref's final segment (e.g. "Cat") so union
// variants carry the concrete schema names the split-resources strategy and
// the discriminator mapping need. Nil members are skipped, and so are those
// that recurse past max_recursion_depth, which cut reports.
func unionSpecsFromParser(spec *parser.Spec, members []*parser.Schema, depth, cycleDepth int, visited map[string]bool, memo schemaMemo, diags *diagnostics.Diagnostics) (out []SchemaSpec, cut bool) {
	out = make([]SchemaSpec, 0, len(members))
	for _, member := range members {
		if member == nil {
			continue
		}
		converted := schemaSpecFromParserDepth(spec, member, depth+1, cycleDepth, visited, memo, diags)
		if converted == nil {
			continue
		}
		if converted.RecursionCut {
			cut = true
			continue
		}
		if converted.RefName == "" {
			converted.RefName = parser.ReferenceName(member.Ref)
		}
		out = append(out, *converted)
	}
	return out, cut
}

// discriminatorSpecFromParser converts an OpenAPI discriminator object,
// copying the mapping so later mutation cannot alias the parser's data.
func discriminatorSpecFromParser(d *parser.Discriminator) *DiscriminatorSpec {
	if d == nil {
		return nil
	}
	out := &DiscriminatorSpec{PropertyName: d.PropertyName}
	if len(d.Mapping) > 0 {
		out.Mapping = make(map[string]string, len(d.Mapping))
		for k, v := range d.Mapping {
			out.Mapping[k] = v
		}
	}
	return out
}

// sameSchemaShape reports whether two schemas describe the same shape.
// Location and description are excluded: it is prose, not structure, so two members
// that agree on the shape and differ only in wording are not the first-wins
// data loss the conflict warning exists to surface (the merge keeps whichever
// description is non-empty). Every other SchemaSpec field is structural.
//
// Descriptions are cleared at every depth, not just the top: a SchemaSpec nests
// through Properties/Items/AdditionalProperties/OneOf/AnyOf, so comparing only
// the outer level would report a conflict for two members whose nested wording
// differs.
func sameSchemaShape(a, b SchemaSpec) bool {
	return reflect.DeepEqual(withoutDescriptions(a, 0), withoutDescriptions(b, 0))
}

// withoutDescriptions returns a copy of s with the description and the example
// cleared at every depth. Nested schemas are shared pointers, so the copy is deep for exactly
// the fields that can carry a description. depth backstops the same
// pathological nesting maxSchemaDepth guards during conversion.
func withoutDescriptions(s SchemaSpec, depth int) SchemaSpec {
	s.Description = ""
	s.Example = nil
	s.Location = parser.SourceLocation{}
	s.dynamic = false
	if depth >= maxSchemaDepth {
		return s
	}
	if s.Items != nil {
		items := withoutDescriptions(*s.Items, depth+1)
		s.Items = &items
	}
	if s.AdditionalProperties != nil {
		ap := withoutDescriptions(*s.AdditionalProperties, depth+1)
		s.AdditionalProperties = &ap
	}
	if s.PropertyNames != nil {
		names := withoutDescriptions(*s.PropertyNames, depth+1)
		s.PropertyNames = &names
	}
	for _, nested := range []*map[string]SchemaSpec{&s.Properties, &s.PatternProperties} {
		if len(*nested) == 0 {
			continue
		}
		props := make(map[string]SchemaSpec, len(*nested))
		for name, prop := range *nested {
			props[name] = withoutDescriptions(prop, depth+1)
		}
		*nested = props
	}
	s.OneOf = withoutDescriptionsSlice(s.OneOf, depth)
	s.AnyOf = withoutDescriptionsSlice(s.AnyOf, depth)
	return s
}

// withoutDescriptionsSlice applies withoutDescriptions to each union variant,
// returning nil for an empty input so the copy stays DeepEqual-comparable with
// a schema that declared no variants at all.
func withoutDescriptionsSlice(in []SchemaSpec, depth int) []SchemaSpec {
	if len(in) == 0 {
		return nil
	}
	out := make([]SchemaSpec, len(in))
	for i, v := range in {
		out[i] = withoutDescriptions(v, depth+1)
	}
	return out
}

// infoRecursionTruncated records that a recursive schema was expanded
// maxDepth times and the property recursing deeper was left out of the
// generated schema. Values below that depth are not managed by Terraform;
// raising generator.yaml max_recursion_depth models more levels. It is Info,
// not Warning: the bound is a deliberate, configurable modeling choice and the
// schema is otherwise valid. Repeats (the same schema reached from several
// operations) are reported once.
func infoRecursionTruncated(diags *diagnostics.Diagnostics, refName string, maxDepth int, loc parser.SourceLocation) {
	if diags == nil {
		return
	}
	name := refName
	if name == "" {
		name = "(inline schema)"
	}
	detail := fmt.Sprintf(
		"Schema %q is recursive. It is expanded %d level(s) deep; the property or oneOf/anyOf alternative that recurses further is left out of the generated schema, so values nested deeper are not managed by Terraform. Set generator.yaml max_recursion_depth to model more levels.",
		name, maxDepth,
	)
	for _, d := range *diags {
		if d.Detail == detail {
			return
		}
	}
	*diags = diags.Append(diagnostics.Diagnostic{
		Severity:       diagnostics.Info,
		Summary:        "recursive schema truncated",
		Detail:         detail,
		SourceLocation: locPtrOrNil(loc),
	})
}

// warnBooleanSchemaDropped records a warning that a JSON Schema 2020-12 boolean
// schema (items: false) could not be represented in the Terraform schema model
// and was dropped. A nil diags sink makes the helper a no-op so callers without
// a diagnostics channel are not affected.
func warnBooleanSchemaDropped(diags *diagnostics.Diagnostics, field string, loc parser.SourceLocation) {
	if diags == nil {
		return
	}
	*diags = diags.Append(diagnostics.Diagnostic{
		Severity:       diagnostics.Warning,
		Summary:        fmt.Sprintf("boolean %s schema dropped", field),
		Detail:         fmt.Sprintf("%s is a JSON Schema 2020-12 boolean schema that the Terraform schema model cannot represent; the constraint is dropped", field),
		SourceLocation: locPtrOrNil(loc),
	})
}

// infoBooleanSchemaDropped records an Info diagnostic for a dropped JSON Schema
// 2020-12 boolean schema whose loss is inert in practice (additionalProperties:
// true — the generated schema is stricter, but a Terraform configuration cannot
// express undeclared attributes anyway). It stays visible as Info instead of
// being dropped silently, because Warning at this volume (once per schema
// object; 1,430 on gigavuecore) drowns the actionable diagnostics. A nil
// diags sink makes the helper a no-op.
func infoBooleanSchemaDropped(diags *diagnostics.Diagnostics, field string, loc parser.SourceLocation) {
	if diags == nil {
		return
	}
	*diags = diags.Append(diagnostics.Diagnostic{
		Severity:       diagnostics.Info,
		Summary:        fmt.Sprintf("boolean %s schema dropped", field),
		Detail:         fmt.Sprintf("%s is a JSON Schema 2020-12 boolean schema that the Terraform schema model cannot represent; the constraint is dropped", field),
		SourceLocation: locPtrOrNil(loc),
	})
}

// warnFormDataParameters records a fail-loud warning for each formData
// parameter that cannot be wired. Primitive formData parameters (string,
// integer, number, boolean) are now wired: the generator sends them as
// application/x-www-form-urlencoded, and ManagedResourceSchema surfaces them as
// writable schema attributes. A non-primitive formData
// parameter (e.g. a file upload, object, or array) cannot be form-encoded from a
// typed attribute, so the generator keeps the operation honestly scaffolded
// and this warning surfaces why, so the construct is never silently dropped. A
// nil diags sink makes the helper a no-op so callers without a diagnostics
// channel are not affected.
func warnFormDataParameters(diags *diagnostics.Diagnostics, op *parser.Operation, pi *parser.PathItem) {
	if diags == nil {
		return
	}
	seen := make(map[string]bool)
	emit := func(name string, loc parser.SourceLocation) {
		if seen[name] {
			return
		}
		seen[name] = true
		*diags = diags.Append(diagnostics.Diagnostic{
			Severity: diagnostics.Warning,
			Summary:  "formData parameter not wired",
			Detail: fmt.Sprintf(
				"parameter %q is declared in: formData with a non-primitive type. The generated request body form-encodes primitive (string/integer/number/boolean) formData parameters, but this parameter's type cannot be form-encoded from a typed attribute, so this operation is not wired to a remote API endpoint. Use a primitive formData type, a JSON request body, or a generator.yaml override.",
				name,
			),
			SourceLocation: locPtrOrNil(loc),
		})
	}
	emitParam := func(p parser.Parameter) {
		if !strings.EqualFold(p.In, "formData") {
			return
		}
		if isWireableFormDataPrimitive(p) {
			// Primitive formData is wired as application/x-www-form-urlencoded;
			// no warning, because the construct is not dropped.
			return
		}
		emit(p.Name, p.SourceLocation)
	}
	if op != nil {
		for _, p := range op.Parameters {
			emitParam(p)
		}
		// The v2 parser normalizes in: formData parameters into the request body
		// (v2.go) and drops them from op.Parameters, so the loop above sees none
		// of them. Walk the form-encoded content schemas to surface non-primitive
		// formData parameters (file uploads, objects, arrays) that would otherwise
		// be silently dropped.
		warnFormDataRequestBody(op.RequestBody, emit)
	}
	if pi != nil {
		for _, p := range pi.Parameters {
			emitParam(p)
		}
	}
}

// warnFormDataRequestBody emits the not-wired warning for every non-primitive
// form-encoded request-body property, walking the content schemas the v2 parser
// normalized in: formData parameters into. It is a separate helper so
// warnFormDataParameters stays under the cognitive-complexity budget.
func warnFormDataRequestBody(body *parser.RequestBody, emit func(name string, loc parser.SourceLocation)) {
	if body == nil {
		return
	}
	for _, mediaType := range sortedKeys(body.Content) {
		mt := body.Content[mediaType]
		if mt == nil || mt.Schema == nil {
			continue
		}
		switch RequestBodyKind(mediaType) {
		case "form", "multipart":
		default:
			continue
		}
		for _, name := range sortedKeys(mt.Schema.Properties) {
			s := mt.Schema.Properties[name]
			if s == nil || isWireableFormDataSchema(s) {
				continue
			}
			emit(name, s.SourceLocation)
		}
	}
}

// isWireableFormDataSchema reports whether a form-encoded request body property
// can be wired from a typed attribute. It mirrors isWireableFormDataPrimitive
// for the schema form the v2 parser stores formData parameters in.
func isWireableFormDataSchema(s *parser.Schema) bool {
	if s == nil {
		return false
	}
	switch schemaTypeString(s.Type) {
	case "string", "integer", "number", "boolean":
		return true
	}
	return false
}

// locPtrOrNil returns a pointer to loc when it carries a file, or nil when the
// location is empty, so diagnostics without a source do not carry a misleading
// zero-value location.
func locPtrOrNil(loc parser.SourceLocation) *diagnostics.SourceLocation {
	if loc.IsEmpty() {
		return nil
	}
	cp := loc
	return &cp
}

func schemaTypeString(t any) string {
	switch v := t.(type) {
	case string:
		return v
	case []any:
		switch types := nonNullTypes(v); {
		case len(types) == 1:
			return types[0]
		case len(types) == 2 && bothNumbers(types[0], types[1]):
			return "number"
		case len(v) > 0 && len(types) == 0:
			return "null"
		}
		// finishSchema reports that several types become a dynamic attribute.
		return ""
	default:
		return ""
	}
}

// nonNullTypes returns the types that a list of types allows besides null.
func nonNullTypes(t any) []string {
	list, ok := t.([]any)
	if !ok {
		return nil
	}
	var types []string
	for _, item := range list {
		if s, ok := item.(string); ok && s != "null" {
			types = append(types, s)
		}
	}
	return types
}

// isWireableFormDataPrimitive reports whether a formData parameter's schema is
// a primitive the generated request body can form-encode (string, integer,
// number, or boolean). A file upload, object, array, or absent schema cannot
// be form-encoded from a typed attribute, so the operation carrying it stays
// honestly scaffolded and warnFormDataParameters surfaces why.
func isWireableFormDataPrimitive(p parser.Parameter) bool {
	if p.Schema == nil {
		return false
	}
	switch schemaTypeString(p.Schema.Type) {
	case "string", "integer", "number", "boolean":
		return true
	}
	return false
}

func shallowCopyExtensions(ext map[string]any) map[string]any {
	if len(ext) == 0 {
		return nil
	}
	out := make(map[string]any, len(ext))
	for k, v := range ext {
		out[k] = v
	}
	return out
}

// extensionTruthy reports whether the named x-* extension is set to a truthy
// value (boolean true or the string "true", case-insensitive).
// extensionFalse reports whether an extension is set to false (as a bool or
// the string "false"), which is not the same as leaving it out.
func extensionFalse(ext map[string]any, key string) bool {
	switch v := ext[key].(type) {
	case bool:
		return !v
	case string:
		return strings.EqualFold(strings.TrimSpace(v), "false")
	}
	return false
}

func extensionTruthy(ext map[string]any, key string) bool {
	switch v := ext[key].(type) {
	case bool:
		return v
	case string:
		return strings.EqualFold(strings.TrimSpace(v), "true")
	}
	return false
}
