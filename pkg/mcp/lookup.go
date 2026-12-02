package mcp

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/signalbreak-labs/eidos/pkg/api"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/parser"
	"github.com/signalbreak-labs/eidos/pkg/pipeline"
	"github.com/signalbreak-labs/eidos/pkg/transformer"
)

// ---------------------------------------------------------------------------
// eidos_lookup — operation<->schema two-directional lookup over the raw spec
// ---------------------------------------------------------------------------

// LookupArgs is the input to eidos_lookup. At least one of operation_id or
// schema must be set; both may be set to answer the two directions in one call.
type LookupArgs struct {
	Spec        any    `json:"spec"`
	OperationID string `json:"operation_id,omitempty"`
	Schema      string `json:"schema,omitempty"`
}

// ParamSummary describes one path parameter of a looked-up operation.
type ParamSummary struct {
	Name     string `json:"name"`
	Required bool   `json:"required"`
	Type     string `json:"type,omitempty"`
}

// OperationLookup is the forward-direction answer for a looked-up operation.
type OperationLookup struct {
	OperationID       string         `json:"operation_id"`
	Path              string         `json:"path"`
	Method            string         `json:"method"`
	PathParams        []ParamSummary `json:"path_params"`
	RequestBodySchema string         `json:"request_body_schema,omitempty"`
	RequestMediaType  string         `json:"request_media_type,omitempty"`
	ResponseSchema    string         `json:"response_schema,omitempty"`
	ResponseEnvelope  string         `json:"response_envelope,omitempty"`
}

// SchemaUsage is one reverse-direction use of a looked-up schema: the operation
// whose request body or response is or contains it.
type SchemaUsage struct {
	OperationID string `json:"operation_id"`
	Path        string `json:"path"`
	Method      string `json:"method"`
	Role        string `json:"role"` // "request" | "response"
	// Direct is true when the body is the schema itself, and false when the
	// schema is nested in it: list items, an envelope property, or composition.
	Direct bool `json:"direct"`
}

// LookupResult is the JSON shape returned by eidos_lookup.
type LookupResult struct {
	Valid       bool                 `json:"valid"`
	Diagnostics []api.DiagnosticJSON `json:"diagnostics"`
	Operation   *OperationLookup     `json:"operation"`
	SchemaUsage []SchemaUsage        `json:"schema_usage"`
}

// LookupTool returns the eidos_lookup MCP tool definition.
func LookupTool() *sdkmcp.Tool {
	return &sdkmcp.Tool{
		Name:        "eidos_lookup",
		Description: "Look up an OpenAPI operation by operationId (forward: path, method, path params, request/response schema names) and/or a schema by name (reverse: every operation whose request body or response contains it, directly or nested, for example in a list). Reads the raw spec; generator.yaml overrides do not change operations or schemas, so config is not accepted.",
		InputSchema: &jsonschema.Schema{
			Type: "object",
			Properties: map[string]*jsonschema.Schema{
				"spec":         specInputSchema(),
				"operation_id": {Type: "string", Description: "Operation ID to look up (forward direction). Optional, but at least one of operation_id/schema is required."},
				"schema":       {Type: "string", Description: "Schema name ($ref final segment) to look up (reverse direction). Optional, but at least one of operation_id/schema is required."},
			},
			Required: []string{"spec"},
		},
		OutputSchema: &jsonschema.Schema{
			Type:        "object",
			Description: "Result of the eidos_lookup tool call",
			Required:    []string{"valid", "diagnostics", "schema_usage"},
			Properties: map[string]*jsonschema.Schema{
				"valid":        {Type: "boolean"},
				"diagnostics":  {Type: "array"},
				"operation":    {Types: []string{"object", "null"}},
				"schema_usage": {Type: "array"},
			},
		},
	}
}

// HandleLookup implements eidos_lookup.
func HandleLookup(ctx context.Context, req *sdkmcp.CallToolRequest, args LookupArgs) (*sdkmcp.CallToolResult, LookupResult, error) {
	return runTool(ctx, "eidos_lookup", lookupErrorResult, func(func()) (LookupResult, bool, error) {
		opID, schema := strings.TrimSpace(args.OperationID), strings.TrimSpace(args.Schema)
		if opID == "" && schema == "" {
			return LookupResult{}, true, errors.New("at least one of operation_id or schema is required")
		}
		in, err := loadToolInput(ctx, req, args.Spec, "")
		if err != nil {
			return LookupResult{}, true, err
		}
		spec, diags, err := in.spec.Parse()
		if err != nil {
			return LookupResult{}, true, err
		}
		pathOps, opDiags, err := transformer.OperationsFromSpecWithOptions(ctx, spec, transformer.SchemaOptions{})
		if err != nil {
			return LookupResult{}, true, err
		}
		result := LookupResult{
			Diagnostics: apiDiags(append(diags, opDiags...)),
			SchemaUsage: []SchemaUsage{},
		}
		result.Valid = !hasErrorDiags(result.Diagnostics)

		if opID != "" {
			result.Operation = lookupOperation(pathOps, opID)
			if result.Operation == nil {
				result.warn(fmt.Sprintf("operation %q not found in spec", opID))
			}
		}
		if schema != "" {
			result.SchemaUsage = lookupSchemaUsage(spec, schema)
			if len(result.SchemaUsage) == 0 && !hasComponentSchema(spec, schema) {
				result.warn(fmt.Sprintf("schema %q not found in spec", schema))
			}
		}
		return result, false, nil
	})
}

// warn appends a warning diagnostic.
func (r *LookupResult) warn(summary string) {
	r.Diagnostics = append(r.Diagnostics, api.DiagnosticJSON{Severity: "warning", Summary: summary})
}

func hasComponentSchema(spec *parser.Spec, name string) bool {
	return spec.Components != nil && spec.Components.Schemas[name] != nil
}

// lookupOperation scans pathOps deterministically for the first operation with
// the given operationId and returns its lookup summary, or nil if not found.
func lookupOperation(pathOps map[string]map[transformer.HTTPMethod]transformer.Operation, opID string) *OperationLookup {
	paths := sortedPathKeys(pathOps)
	for _, path := range paths {
		ops := pathOps[path]
		methods := sortedMethodKeys(ops)
		for _, method := range methods {
			op := ops[method]
			if op.OperationID == opID {
				return &OperationLookup{
					OperationID:       op.OperationID,
					Path:              op.Path,
					Method:            string(op.Method),
					PathParams:        pathParamSummaries(op),
					RequestBodySchema: schemaRefName(op.RequestSchema),
					RequestMediaType:  op.RequestMediaType,
					ResponseSchema:    schemaRefName(op.ResponseSchema),
					ResponseEnvelope:  op.ResponseEnvelope,
				}
			}
		}
	}
	return nil
}

// lookupSchemaUsage returns, in a fixed order, every operation whose request
// body or success response is or contains the named schema.
func lookupSchemaUsage(spec *parser.Spec, name string) []SchemaUsage {
	usage := []SchemaUsage{}
	for _, path := range pipeline.SortedKeys(spec.Paths) {
		item := spec.Paths[path]
		if item == nil {
			continue
		}
		for _, entry := range []struct {
			method string
			op     *parser.Operation
		}{
			{"DELETE", item.Delete}, {"GET", item.Get}, {"PATCH", item.Patch}, {"POST", item.Post}, {"PUT", item.Put},
		} {
			if entry.op == nil {
				continue
			}
			add := func(role string, schemas []*parser.Schema) {
				if found, direct := findSchema(spec, schemas, name); found {
					usage = append(usage, SchemaUsage{
						OperationID: entry.op.OperationID, Path: path, Method: entry.method, Role: role, Direct: direct,
					})
				}
			}
			add("request", requestSchemas(spec, entry.op))
			add("response", responseSchemas(spec, entry.op))
		}
	}
	return usage
}

func requestSchemas(spec *parser.Spec, op *parser.Operation) []*parser.Schema {
	body := op.RequestBody
	if body != nil && body.Ref != "" {
		body, _ = spec.ResolveRequestBodyReference(body)
	}
	if body == nil {
		return nil
	}
	return contentSchemas(body.Content)
}

// responseSchemas returns the schemas of the success responses, and of the
// default response when there is no other one.
func responseSchemas(spec *parser.Spec, op *parser.Operation) []*parser.Schema {
	var schemas, fallback []*parser.Schema
	for _, code := range pipeline.SortedKeys(op.Responses) {
		success := strings.HasPrefix(code, "2")
		if !success && code != "default" {
			continue
		}
		resp := op.Responses[code]
		if resp != nil && resp.Ref != "" {
			resp, _ = spec.ResolveResponseReference(resp)
		}
		if resp == nil {
			continue
		}
		if success {
			schemas = append(schemas, contentSchemas(resp.Content)...)
		} else {
			fallback = contentSchemas(resp.Content)
		}
	}
	if schemas == nil {
		return fallback
	}
	return schemas
}

func contentSchemas(content map[string]*parser.MediaType) []*parser.Schema {
	var schemas []*parser.Schema
	for _, mediaType := range pipeline.SortedKeys(content) {
		if mt := content[mediaType]; mt != nil && mt.Schema != nil {
			schemas = append(schemas, mt.Schema)
		}
	}
	return schemas
}

// findSchema reports whether the named schema occurs in any of roots, following
// references, and whether one of the roots is that schema itself. It searches
// the parsed schemas because the conversion for generation merges allOf members
// and loses their names.
func findSchema(spec *parser.Spec, roots []*parser.Schema, name string) (found, direct bool) {
	for _, s := range roots {
		if isSchemaRef(s, name) {
			return true, true
		}
	}
	seen := map[*parser.Schema]bool{}
	queue := slices.Clone(roots)
	for len(queue) > 0 {
		s := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		if s == nil || seen[s] {
			continue
		}
		seen[s] = true
		if isSchemaRef(s, name) {
			return true, false
		}
		if s.Ref != "" {
			resolved, _ := spec.ResolveSchemaReference(s)
			queue = append(queue, resolved)
			continue
		}
		for _, property := range s.Properties {
			queue = append(queue, property)
		}
		for _, nested := range []any{s.Items, s.AdditionalProperties} {
			if sub, ok := nested.(*parser.Schema); ok {
				queue = append(queue, sub)
			}
		}
		queue = append(queue, s.AllOf...)
		queue = append(queue, s.OneOf...)
		queue = append(queue, s.AnyOf...)
	}
	return false, false
}

func isSchemaRef(s *parser.Schema, name string) bool {
	if s == nil || s.Ref == "" {
		return false
	}
	return s.Ref[strings.LastIndex(s.Ref, "/")+1:] == name
}

func pathParamSummaries(op transformer.Operation) []ParamSummary {
	out := []ParamSummary{}
	for _, p := range op.Parameters {
		if p.In != "path" {
			continue
		}
		out = append(out, ParamSummary{Name: p.Name, Required: p.Required, Type: p.Type})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func schemaRefName(s *transformer.SchemaSpec) string {
	if s == nil {
		return ""
	}
	return s.RefName
}

func sortedPathKeys(m map[string]map[transformer.HTTPMethod]transformer.Operation) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedMethodKeys(m map[transformer.HTTPMethod]transformer.Operation) []transformer.HTTPMethod {
	keys := make([]transformer.HTTPMethod, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return string(keys[i]) < string(keys[j]) })
	return keys
}

// apiDiags converts diagnostics.Diagnostics to the JSON diagnostic shape used by
// the MCP tools.
func apiDiags(ds diagnostics.Diagnostics) []api.DiagnosticJSON {
	out := make([]api.DiagnosticJSON, 0, len(ds))
	for _, d := range ds {
		out = append(out, api.DiagnosticJSON{
			Severity:       d.Severity.String(),
			Summary:        d.Summary,
			Detail:         d.Detail,
			SourceLocation: d.SourceLocation,
		})
	}
	return out
}

// hasErrorDiags reports whether a JSON diagnostic slice contains an error.
func hasErrorDiags(ds []api.DiagnosticJSON) bool {
	for _, d := range ds {
		if d.Severity == diagnostics.Error.String() {
			return true
		}
	}
	return false
}

// lookupErrorResult builds an eidos_lookup error/panic result with non-nil
// required arrays.
func lookupErrorResult(err error) LookupResult {
	return LookupResult{
		Valid:       false,
		Diagnostics: errorDiags(err),
		SchemaUsage: []SchemaUsage{},
	}
}
