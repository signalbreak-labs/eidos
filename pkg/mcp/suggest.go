package mcp

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"gopkg.in/yaml.v3"

	"github.com/signalbreak-labs/eidos/pkg/api"
	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/transformer"
)

// ---------------------------------------------------------------------------
// eidos_suggest_resources — propose non-inferred CRUD groupings as overrides
// ---------------------------------------------------------------------------

// SuggestResourcesArgs is the input to eidos_suggest_resources.
type SuggestResourcesArgs struct {
	Spec   any    `json:"spec"`
	Config string `json:"config,omitempty"`
}

// Suggestion describes one CRUD grouping that CRUD inference dropped (typically
// because the instance path has no DELETE-method delete) and a ready-to-paste
// resource_overrides entry that would promote it to a wired managed resource.
type Suggestion struct {
	ResourceName    string `json:"resource_name"`
	CollectionPath  string `json:"collection_path"`
	InstancePath    string `json:"instance_path"`
	CreateOperation string `json:"create_operation"`
	ReadOperation   string `json:"read_operation"`
	UpdateOperation string `json:"update_operation,omitempty"`
	DeleteOperation string `json:"delete_operation,omitempty"`
	DeleteViaAction bool   `json:"delete_via_action"`
	Completeness    string `json:"completeness"`
	Reason          string `json:"reason"`
	OverrideYAML    string `json:"override_yaml"`
}

// SuggestResourcesResult is the JSON shape returned by eidos_suggest_resources.
type SuggestResourcesResult struct {
	Valid       bool                 `json:"valid"`
	Diagnostics []api.DiagnosticJSON `json:"diagnostics"`
	Suggestions []Suggestion         `json:"suggestions"`
}

// SuggestResourcesTool returns the eidos_suggest_resources MCP tool definition.
func SuggestResourcesTool() *sdkmcp.Tool {
	return &sdkmcp.Tool{
		Name:        "eidos_suggest_resources",
		Description: "Propose OpenAPI CRUD groupings that Terraform resource inference dropped (a collection POST + instance GET with no DELETE-method delete on the instance) as ready-to-paste resource_overrides entries. Scans for a near-miss delete — a non-DELETE verb operation on a sub-path of the instance (e.g. POST /my/ships/{id}/scrap, operationId scrap-ship) — and wires it as delete_operation with delete_via_action=true. A config declaring the resource suppresses its suggestion. Output is deterministic (sorted by resource name).",
		InputSchema: &jsonschema.Schema{
			Type: "object",
			Properties: map[string]*jsonschema.Schema{
				"spec":   specInputSchema(),
				"config": {Type: "string", Description: "Optional generator.yaml as inline YAML/JSON content, a local file path, or a file:// URL. Resources already declared here (inferred or via resource_overrides) are excluded from suggestions, and use_put_as_create is honored."},
			},
			Required: []string{"spec"},
		},
		OutputSchema: &jsonschema.Schema{
			Type:        "object",
			Description: "Result of the eidos_suggest_resources tool call",
			Required:    []string{"valid", "diagnostics", "suggestions"},
			Properties: map[string]*jsonschema.Schema{
				"valid":       {Type: "boolean"},
				"diagnostics": {Type: "array"},
				"suggestions": {Type: "array"},
			},
		},
	}
}

// HandleSuggestResources implements eidos_suggest_resources.
func HandleSuggestResources(ctx context.Context, req *sdkmcp.CallToolRequest, args SuggestResourcesArgs) (*sdkmcp.CallToolResult, SuggestResourcesResult, error) {
	return runTool(ctx, "eidos_suggest_resources", suggestResourcesErrorResult, func(func()) (SuggestResourcesResult, bool, error) {
		in, err := loadToolInput(ctx, req, args.Spec, args.Config)
		if err != nil {
			return SuggestResourcesResult{}, true, err
		}
		resp := in.validate(ctx)
		// The groups come from the unfiltered operations, so overrides never
		// change what is grouped. This second pass repeats the diagnostics of
		// the first one, so they are dropped.
		spec, _, err := in.spec.Parse()
		if err != nil {
			return SuggestResourcesResult{}, true, err
		}
		pathOps, _, err := transformer.OperationsFromSpecWithOptions(ctx, spec, transformer.SchemaOptions{})
		if err != nil {
			return SuggestResourcesResult{}, true, err
		}
		result := SuggestResourcesResult{
			Valid:       resp.Valid,
			Diagnostics: nonNilDiags(resp.Diagnostics),
			Suggestions: []Suggestion{},
		}

		// Group the same way as the pipeline, so the candidates match what it
		// did or did not infer.
		usePutAsCreate := in.config == nil || in.config.UsePutAsCreate == nil || *in.config.UsePutAsCreate
		consumed := consumedFromPreview(resp.IRPreview)
		refs := newOperationRefs(pathOps)
		var repeated diagnostics.Diagnostics
		for _, g := range transformer.InferResourceCRUDWithDiagnostics(pathOps, usePutAsCreate, &repeated) {
			if g.Create == nil || g.Read == nil || g.Delete != nil {
				continue // only the inference gap: create+read present, no DELETE-method delete
			}
			if consumed[opKey(string(g.Create.Method), g.Create.Path)] {
				continue // already a resource (inferred or overridden); don't re-propose
			}
			suggestion, err := buildSuggestion(g, pathOps, refs)
			if err != nil {
				return SuggestResourcesResult{}, true, err
			}
			result.Suggestions = append(result.Suggestions, suggestion)
		}
		sort.Slice(result.Suggestions, func(i, j int) bool {
			return result.Suggestions[i].ResourceName < result.Suggestions[j].ResourceName
		})
		return result, in.configErr != nil, nil
	})
}

// buildSuggestion turns one dropped CRUD group into a Suggestion with a
// ready-to-paste override, searching pathOps for a near-miss delete.
func buildSuggestion(g transformer.ResourceCRUD, pathOps map[string]map[transformer.HTTPMethod]transformer.Operation, refs operationRefs) (Suggestion, error) {
	name := transformer.ToSnakeCase(g.Name)

	parts := []string{"create", "read"}
	if g.Update != nil {
		parts = append(parts, "update")
	}

	near := findNearMissDelete(g, pathOps)
	reason := fmt.Sprintf(
		"no DELETE-method delete on %s and no verb-like delete operation detected; the resource would have a scaffolded delete",
		g.InstancePath)
	if near != nil {
		parts = append(parts, "delete")
		reason = fmt.Sprintf(
			"no DELETE-method delete on %s; %s (%s) proposed as delete_operation (delete via action)",
			g.InstancePath, refs.ref(near), string(near.Method))
	}
	completeness := strings.Join(parts, "+")

	s := Suggestion{
		ResourceName:    name,
		CollectionPath:  g.CollectionPath,
		InstancePath:    g.InstancePath,
		CreateOperation: refs.ref(g.Create),
		ReadOperation:   refs.ref(g.Read),
		Completeness:    completeness,
		Reason:          reason,
	}
	if g.Update != nil {
		s.UpdateOperation = refs.ref(g.Update)
	}
	if near != nil {
		s.DeleteOperation = refs.ref(near)
		s.DeleteViaAction = string(near.Method) != "DELETE"
	}
	var err error
	s.OverrideYAML, err = buildOverrideYAML(s)
	return s, err
}

// operationRefs counts how many operations have each operationId.
type operationRefs map[string]int

func newOperationRefs(pathOps map[string]map[transformer.HTTPMethod]transformer.Operation) operationRefs {
	refs := operationRefs{}
	for _, ops := range pathOps {
		for _, op := range ops {
			refs[op.OperationID]++
		}
	}
	return refs
}

// ref returns how generator.yaml can refer to op: with its operationId or, if
// it has none of its own, with its method and path.
func (refs operationRefs) ref(op *transformer.Operation) string {
	if op.OperationID != "" && refs[op.OperationID] == 1 {
		return op.OperationID
	}
	return opKey(string(op.Method), op.Path)
}

// findNearMissDelete searches pathOps for an operation that can serve as the
// group's delete even though it is not a DELETE on the instance path. It matches
// either a sub-path of the instance whose trailing static segment is a delete
// verb (POST /my/ships/{id}/scrap), or any operation whose operationId leads
// with a delete verb, excluding the group's own create/read/update ops. The
// result is the first match in deterministic (path, method) order, or nil.
func findNearMissDelete(g transformer.ResourceCRUD, pathOps map[string]map[transformer.HTTPMethod]transformer.Operation) *transformer.Operation {
	own := map[string]bool{
		opKey(string(g.Create.Method), g.Create.Path): true,
		opKey(string(g.Read.Method), g.Read.Path):     true,
	}
	if g.Update != nil {
		own[opKey(string(g.Update.Method), g.Update.Path)] = true
	}

	var best *transformer.Operation
	paths := sortedPathKeys(pathOps)
	for _, path := range paths {
		ops := pathOps[path]
		methods := sortedMethodKeys(ops)
		for _, method := range methods {
			op := ops[method]
			if own[opKey(string(op.Method), op.Path)] {
				continue
			}
			if !isNearMissDelete(op, g) {
				continue
			}
			best = &op
			break
		}
		if best != nil {
			break
		}
	}
	return best
}

// isNearMissDelete reports whether op can serve as a delete for the resource of
// g. It must be on the instance path and have an operationId that starts with a
// delete verb, or be one static segment below it. In that case, either the
// segment is a delete verb (POST /ships/{id}/scrap), or the operationId is a
// delete verb followed by the resource's own name. Otherwise the operation
// deletes something else: DELETE /ships/{id}/cargo (removeCargo) does not
// delete the ship.
func isNearMissDelete(op transformer.Operation, g transformer.ResourceCRUD) bool {
	verb := leadingVerb(op.OperationID)
	if op.Path == g.InstancePath {
		return isDeleteVerb(verb)
	}
	segment, below := strings.CutPrefix(op.Path, g.InstancePath+"/")
	if !below || strings.Contains(segment, "/") || strings.HasPrefix(segment, "{") {
		return false // multi-segment or parameterized tail is not a clean verb
	}
	if isDeleteVerb(leadingVerb(segment)) {
		return true
	}
	object, _ := strings.CutPrefix(transformer.ToSnakeCase(op.OperationID), verb)
	object = strings.Trim(object, "_")
	return isDeleteVerb(verb) && object == transformer.ToSnakeCase(g.Name)
}

// leadingVerb extracts the leading word of an operationId, lowercased. It
// handles camelCase (scrapShip -> scrap), snake/kebab case (scrap_ship,
// scrap-ship -> scrap), and dotted names by taking the leading run of lowercase
// letters/digits up to the first uppercase letter or separator.
func leadingVerb(operationID string) string {
	if operationID == "" {
		return ""
	}
	for i, r := range operationID {
		if !isLowerAlphaNum(r) {
			if i == 0 {
				// Leading separator or uppercase: fall back to the first
				// separator-delimited token, else the whole id lowercased.
				if j := strings.IndexAny(operationID, "-_."); j > 0 {
					return strings.ToLower(operationID[:j])
				}
				return strings.ToLower(operationID)
			}
			return operationID[:i]
		}
	}
	return operationID
}

// isLowerAlphaNum reports whether r is a lowercase ASCII letter or digit, the
// characters that make up a camelCase verb's leading run.
func isLowerAlphaNum(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= '0' && r <= '9'
}

// isDeleteVerb reports whether v is a verb that semantically deletes/retires a
// resource, so a non-DELETE operation with this verb can stand in for a delete.
func isDeleteVerb(v string) bool {
	switch v {
	case "delete", "scrap", "remove", "destroy", "purge", "cancel", "terminate",
		"retire", "archive", "trash", "dismiss", "close", "shutdown", "deactivate",
		"revoke", "drop", "wipe", "abandon", "expire":
		return true
	}
	return false
}

// buildOverrideYAML renders a ready-to-paste resource_overrides entry for s.
// `operation` is the required seed/match operation (the create); the explicit
// read/update/delete operations wire the rest. The create is resolved from the
// seed, so create_operation is omitted to avoid a redundant ignored field. The
// references come from the spec, so the entry is built by the YAML encoder,
// which quotes them: text in one must not become structure.
func buildOverrideYAML(s Suggestion) (string, error) {
	generate := true
	data, err := yaml.Marshal(struct {
		ResourceOverrides []config.ResourceOverride `yaml:"resource_overrides"`
	}{[]config.ResourceOverride{{
		Operation:        s.CreateOperation,
		GenerateResource: &generate,
		ResourceName:     s.ResourceName,
		ReadOperation:    s.ReadOperation,
		UpdateOperation:  s.UpdateOperation,
		DeleteOperation:  s.DeleteOperation,
	}}})
	if err != nil {
		return "", fmt.Errorf("failed to serialize the suggested override: %w", err)
	}
	return string(data), nil
}

// consumedFromPreview builds the set of "METHOD path" pairs already claimed by
// resources in the IR preview (inferred + override-created), so suggest never
// re-proposes an existing resource. Only resource CRUD mappings are counted —
// not actions/data sources — because the create op of a dropped group becomes an
// action when the group is dropped, and counting that action would wrongly
// suppress the suggestion.
func consumedFromPreview(preview *ir.ProviderIR) map[string]bool {
	consumed := map[string]bool{}
	if preview == nil {
		return consumed
	}
	for _, r := range preview.Resources {
		addConsumed(consumed, r.CRUDMapping.Create.Method, r.CRUDMapping.Create.PathTemplate)
		addConsumed(consumed, r.CRUDMapping.Read.Method, r.CRUDMapping.Read.PathTemplate)
		if r.CRUDMapping.Update != nil {
			addConsumed(consumed, r.CRUDMapping.Update.Method, r.CRUDMapping.Update.PathTemplate)
		}
		addConsumed(consumed, r.CRUDMapping.Delete.Method, r.CRUDMapping.Delete.PathTemplate)
	}
	return consumed
}

func addConsumed(consumed map[string]bool, method, path string) {
	if method == "" || path == "" {
		return
	}
	consumed[opKey(method, path)] = true
}

func opKey(method, path string) string { return method + " " + path }

// suggestResourcesErrorResult builds an eidos_suggest_resources error/panic
// result with non-nil required arrays.
func suggestResourcesErrorResult(err error) SuggestResourcesResult {
	return SuggestResourcesResult{
		Valid:       false,
		Diagnostics: errorDiags(err),
		Suggestions: []Suggestion{},
	}
}
