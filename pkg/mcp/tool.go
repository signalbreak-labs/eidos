// Package mcp implements the Model Context Protocol server of eidos and its
// tools (see NewServer).
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"gopkg.in/yaml.v3"

	"github.com/signalbreak-labs/eidos/pkg/api"
	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/pipeline"
)

// GenerateConfigArgs is the argument shape accepted by eidos_generate_config.
type GenerateConfigArgs struct {
	// Spec is the OpenAPI document as a JSON/YAML string or a parsed object.
	Spec any `json:"spec"`
	// Format selects the output serialization for the returned config. Valid
	// values are "yaml" (default) and "json".
	Format string `json:"format,omitempty"`
	// IncludeComments requests explanatory comments in generated YAML output.
	IncludeComments bool `json:"include_comments,omitempty"`
	// SkipOperations lists operation IDs or name patterns to omit from generated
	// resources and data sources.
	SkipOperations []string `json:"skip_operations,omitempty"`
	// IncludeOperations lists operation IDs or name patterns that must be present
	// for a resource or data source to be generated. When empty, all operations
	// are candidates.
	IncludeOperations []string `json:"include_operations,omitempty"`
}

// GenerateConfigResult is the JSON shape returned by eidos_generate_config.
type GenerateConfigResult struct {
	Config      string               `json:"config"`
	Diagnostics []api.DiagnosticJSON `json:"diagnostics"`
	// Valid reports whether the spec validated without error-severity
	// diagnostics. It mirrors api.ValidateResponse.Valid and lets an MCP client
	// distinguish a starter config produced from a clean spec from one produced
	// (or, when false, withheld) from a spec with known errors. When
	// Valid is false, Config is empty even if an IR preview was built.
	Valid bool `json:"valid"`
}

// GenerateConfigTool returns the eidos_generate_config MCP tool definition.
func GenerateConfigTool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "eidos_generate_config",
		Description: "Generate a starter Eidos generator.yaml configuration from an OpenAPI specification. Format may be yaml (default) or json; include_comments adds generator metadata (YAML section comments, JSON _generator field).",
		InputSchema: &jsonschema.Schema{
			Type: "object",
			Properties: map[string]*jsonschema.Schema{
				"spec": specInputSchema(),
				"format": {
					Type:        "string",
					Description: "Output format for the generated config: yaml (default) or json",
					Enum:        []any{"yaml", "json"},
				},
				"include_comments": {
					Type:        "boolean",
					Description: "Add generator metadata to the output (YAML section comments, JSON _generator field)",
				},
				"skip_operations": {
					Type:        "array",
					Description: "Operation IDs or name patterns to skip during generation",
					Items:       &jsonschema.Schema{Type: "string"},
				},
				"include_operations": {
					Type:        "array",
					Description: "Operation IDs or name patterns that must match for an operation to be included",
					Items:       &jsonschema.Schema{Type: "string"},
				},
			},
			Required: []string{"spec"},
		},
		OutputSchema: &jsonschema.Schema{
			Type:        "object",
			Description: "Result of the eidos_generate_config tool call",
			Required:    []string{"config", "diagnostics", "valid"},
			Properties: map[string]*jsonschema.Schema{
				"config": {
					Type:        "string",
					Description: "Generated Eidos generator.yaml configuration, serialized according to the requested format. Empty when the spec did not validate (valid=false).",
				},
				"valid": {
					Type:        "boolean",
					Description: "Whether the spec validated without error-severity diagnostics. When false, config is empty even if an IR preview was built.",
				},
				"diagnostics": {
					Type:        "array",
					Description: "Diagnostics produced while validating the spec and generating the config",
					Items: &jsonschema.Schema{
						Type: "object",
						Properties: map[string]*jsonschema.Schema{
							"severity": {
								Type:        "string",
								Description: "Diagnostic severity",
								Enum:        []interface{}{"error", "warning", "info"},
							},
							"summary": {
								Type:        "string",
								Description: "Short human-readable summary of the diagnostic",
							},
							"detail": {
								Type:        "string",
								Description: "Additional detail for the diagnostic",
							},
							"source_location": {
								Type:        "object",
								Description: "Optional location in the source spec that triggered the diagnostic (may be null or absent)",
								Properties: map[string]*jsonschema.Schema{
									"file": {
										Type:        "string",
										Description: "File or source reference containing the issue",
									},
									"line": {
										Type:        "integer",
										Description: "One-based line number in the source",
									},
									"column": {
										Type:        "integer",
										Description: "One-based column number in the source",
									},
									"path": {
										Type:        "string",
										Description: "JSON pointer or path to the location within the source",
									},
								},
							},
						},
						Required: []string{"severity", "summary"},
					},
				},
			},
		},
	}
}

// HandleGenerateConfig implements eidos_generate_config. The config comes from
// the same code as `eidos generate-config`.
func HandleGenerateConfig(ctx context.Context, req *mcp.CallToolRequest, args GenerateConfigArgs) (*mcp.CallToolResult, GenerateConfigResult, error) {
	return runTool(ctx, "eidos_generate_config", generateConfigErrorResult, func(func()) (GenerateConfigResult, bool, error) {
		in, err := loadToolInput(ctx, req, args.Spec, "")
		if err != nil {
			return GenerateConfigResult{}, true, err
		}
		cfg, _, diags, err := pipeline.GenerateStarterConfig(ctx, in.spec, pipeline.StarterOptions{
			SkipOperations:    args.SkipOperations,
			IncludeOperations: args.IncludeOperations,
		})
		if ctxErr := ctx.Err(); ctxErr != nil {
			return GenerateConfigResult{}, true, ctxErr
		}
		result := GenerateConfigResult{Diagnostics: apiDiags(diags)}
		// A config built from a spec with errors would misrepresent it, so it
		// is withheld even when there is one.
		if err == nil && !diags.HasErrors() {
			var data []byte
			if data, err = marshalConfig(cfg, args.Format, args.IncludeComments); err == nil {
				result.Config = string(data)
				for _, w := range cfg.Warnings {
					result.Diagnostics = append(result.Diagnostics, api.DiagnosticJSON{Severity: "warning", Summary: w})
				}
			}
		}
		if err != nil {
			result.Diagnostics = append(result.Diagnostics, api.DiagnosticJSON{
				Severity: "error",
				Summary:  "Config generation failed",
				Detail:   err.Error(),
			})
		}
		result.Valid = !hasErrorDiags(result.Diagnostics)
		return result, !result.Valid, nil
	})
}

// maxSpecSize is the largest OpenAPI document the MCP tool will accept. It
// mirrors the HTTP API request body limit and bounds the memory the handler
// allocates after the MCP SDK has decoded the JSON arguments payload.
//
// Caveat: the MCP SDK fully decodes the arguments (including spec) into Go
// values before HandleGenerateConfig runs, so this limit is enforced
// post-decode and does not bound the transport-level memory the SDK allocates
// while parsing the request. It prevents the handler itself from amplifying a
// huge spec into the generator pipeline, but a client could still exhaust
// memory during the SDK's own decode (the prior comment's OOM claim held
// only after decode).
const maxSpecSize = 10 * 1024 * 1024 // 10 MiB

// normalizeSpecSource also retains a loaded file's canonical path so relative
// references have the same base in every MCP tool.
func normalizeSpecSource(ctx context.Context, spec any, rawArgs json.RawMessage) (pipeline.Source, error) {
	if spec == nil {
		return pipeline.Source{}, fmt.Errorf("spec is required")
	}
	var normalized pipeline.Source
	switch v := spec.(type) {
	case string:
		// A string may be inline spec content OR a reference the CLI also
		// accepts: a local file path, a file:// URL, or an http(s):// URL. Try
		// to load it as a reference first; if it is not one, treat it as inline
		// content so callers that pass the spec body still work.
		if data, contentType, name, err := loadSpecRef(ctx, v); err == nil {
			// Already size-checked, against a limit the operator can change.
			return pipeline.Source{Data: data, Name: name, ContentType: contentType}, nil
		} else if errors.Is(err, errNotASourceRef) {
			normalized.Data = []byte(v)
		} else {
			return pipeline.Source{}, err
		}
	case []byte:
		normalized.Data = v
	case json.RawMessage:
		normalized.Data = []byte(v)
	case map[string]any:
		// The MCP SDK decodes object arguments into map[string]any with plain
		// encoding/json, which turns every number into a float64 and silently
		// rounds integers beyond 2^53. Re-extract the spec from the raw
		// wire arguments so integer precision survives the transport boundary,
		// matching the string-spec path. Fall back to marshaling the decoded
		// map when the raw arguments are unavailable (e.g. direct handler calls
		// in tests).
		if raw, ok := specFromRawArguments(rawArgs); ok {
			normalized.Data = raw
		} else {
			data, err := json.Marshal(v)
			if err != nil {
				return pipeline.Source{}, fmt.Errorf("failed to marshal spec object: %w", err)
			}
			normalized.Data = data
		}
	default:
		// Reject scalar or otherwise unsupported types early instead of
		// letting api.Validate fail with a less helpful parse error.
		return pipeline.Source{}, fmt.Errorf("spec must be a string, []byte, json.RawMessage, or map[string]any, got %T", v)
	}
	if len(normalized.Data) > maxSpecSize {
		return pipeline.Source{}, fmt.Errorf("spec exceeds maximum size of %d bytes", maxSpecSize)
	}
	return normalized, nil
}

// specFromRawArguments extracts the raw JSON bytes of the "spec" argument from
// the original wire arguments. The SDK decodes object arguments into
// map[string]any with float64 numbers, which silently rounds integers beyond
// 2^53; re-decoding the raw bytes preserves them. It returns ok=false when
// the arguments are absent or the spec is not a JSON object, in which case the
// caller falls back to marshaling the decoded map.
func specFromRawArguments(rawArgs json.RawMessage) (json.RawMessage, bool) {
	if len(rawArgs) == 0 {
		return nil, false
	}
	var args struct {
		Spec json.RawMessage `json:"spec"`
	}
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, false
	}
	if len(args.Spec) == 0 || args.Spec[0] != '{' {
		return nil, false
	}
	return args.Spec, true
}

// rawArguments returns the original wire arguments for a tool call, or nil when
// the request is absent. The SDK decodes object arguments into map[string]any
// with float64 numbers, so normalizeSpec re-reads the raw bytes to preserve
// integer precision.
func rawArguments(req *mcp.CallToolRequest) json.RawMessage {
	if req == nil || req.Params == nil {
		return nil
	}
	return req.Params.Arguments
}

// normalizeConfig resolves a generator.yaml input the same way normalizeSpec
// resolves a spec: a string may be inline YAML/JSON content, a local file path,
// or a file:// URL. It tries to load the string as a file reference first; if it
// is not one, it returns the string unchanged so callers that pass the config
// body inline keep working. An empty config is returned empty. This lets an LLM
// pass `config` by path or file:// URL instead of only inline contents.
func normalizeConfig(ctx context.Context, configYAML string) (string, error) {
	if strings.TrimSpace(configYAML) == "" {
		return "", nil
	}
	if b, err := loadConfigRef(ctx, configYAML); err == nil {
		return string(b), nil
	} else if !errors.Is(err, errNotASourceRef) {
		return "", err
	}
	return configYAML, nil
}

func marshalConfig(cfg *config.Config, format string, includeComments bool) ([]byte, error) {
	switch format {
	case "json":
		if includeComments {
			// Inject _generator as the first field via a wrapper struct so the
			// config's own field order is preserved. The prior implementation
			// round-tripped through map[string]any, which re-sorts all keys
			// alphabetically and produces a noisy diff against the non-comments
			// JSON output.
			return json.MarshalIndent(struct {
				Generator string `json:"_generator"`
				*config.Config
			}{Generator: "eidos_generate_config", Config: cfg}, "", "  ")
		}
		return json.MarshalIndent(cfg, "", "  ")
	case "yaml", "":
		if includeComments {
			return marshalConfigWithComments(cfg)
		}
		return yaml.Marshal(cfg)
	default:
		// The MCP SDK validates format against the tool's input schema enum
		// ("yaml"|"json") before this handler runs, so this branch is
		// unreachable through the MCP transport. It is retained for direct
		// callers (e.g. tests) that bypass the SDK, where an unsupported
		// format is a genuine caller error rather than a protocol violation
		// (previously the two divergent error shapes — the SDK's IsError
		// envelope vs. this diagnostics payload — were undocumented).
		return nil, fmt.Errorf("unsupported format %q", format)
	}
}

// sectionComment provides a short explanatory comment for each top-level
// generator.yaml section. It is used when include_comments is enabled.
var sectionComment = map[string]string{
	"provider":                     "Provider metadata (name, version, description, etc.)",
	"servers":                      "Optional server URL templates and variables",
	"resource_overrides":           "Optional per-resource customization",
	"datasource_overrides":         "Optional per-data-source customization",
	"action_overrides":             "Optional action overrides",
	"ephemeral_resource_overrides": "Optional ephemeral resource overrides",
	"list_resource_overrides":      "Optional list resource overrides",
	"function_overrides":           "Optional function overrides",
	"logging":                      "Optional HTTP trace logging configuration",
	"auth":                         "Optional provider authentication schemes",
	"naming":                       "Optional Terraform resource/data source naming rules",
	"skip_operations":              "Operation IDs or patterns to skip during generation",
	"include_operations":           "Operation IDs or patterns that must match for an operation to be included",
	"global_timeouts":              "Default CRUD timeout overrides",
	"pagination":                   "Collection pagination behavior",
	"polymorphism":                 "OneOf/anyOf generation strategy",
	"generate_terraform_tests":     "Whether to generate Terraform acceptance tests",
	"generation":                   "Controls which constructs are generated and how they are packaged",
	"spec":                         "Optional reference to the source OpenAPI spec (documentary)",
}

// marshalConfigWithComments serializes cfg to YAML and adds a banner header plus
// a short explanatory comment above each top-level section.
func marshalConfigWithComments(cfg *config.Config) ([]byte, error) {
	yamlBytes, err := yaml.Marshal(cfg)
	if err != nil {
		return nil, err
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(yamlBytes, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("expected YAML mapping node, got %v", doc.Content)
	}

	mapping := doc.Content[0]
	for i := 0; i < len(mapping.Content); i += 2 {
		keyNode := mapping.Content[i]
		if comment, ok := sectionComment[keyNode.Value]; ok {
			keyNode.HeadComment = comment
		}
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}

	return append([]byte("# Generated by eidos_generate_config\n"), buf.Bytes()...), nil
}

// generateConfigErrorResult builds an eidos_generate_config error/panic result.
func generateConfigErrorResult(err error) GenerateConfigResult {
	return GenerateConfigResult{Diagnostics: errorDiags(err)}
}
