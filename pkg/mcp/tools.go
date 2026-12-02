package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"sort"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/signalbreak-labs/eidos/pkg/api"
	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/generator"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// These tools let an LLM drive the whole eidos workflow through the MCP server
// without codebase access: inspect what a spec yields (with CRUD completeness),
// run the generator, check generated schemas for framework-validity, and preview
// the effect of generator.yaml overrides.

// specInputSchema is the input schema for the spec argument shared by the
// eidos_* tools. It accepts both inline content (a string) and a parsed object,
// because LLM clients commonly pass the spec as a decoded JSON object rather
// than a serialized string. Without the object branch, the MCP SDK's input
// validation rejects the call with "has type object, want string" and the tool
// reports an empty result. normalizeSpec handles both shapes.
func specInputSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Description: "OpenAPI spec as inline JSON/YAML content, a parsed object, a local file path, a file:// URL, or an http(s):// URL (https-only; http requires EIDOS_SPEC_ALLOW_HTTP=1)",
		OneOf: []*jsonschema.Schema{
			{Type: "string"},
			{Type: "object"},
		},
	}
}

// ---------------------------------------------------------------------------
// eidos_inspect — IR preview with per-resource CRUD completeness + wired status
// ---------------------------------------------------------------------------

// InspectArgs is the input to eidos_inspect.
type InspectArgs struct {
	Spec   any    `json:"spec"`
	Config string `json:"config,omitempty"`
}

// InspectResult is the JSON shape returned by eidos_inspect.
type InspectResult struct {
	Valid       bool                 `json:"valid"`
	Diagnostics []api.DiagnosticJSON `json:"diagnostics"`
	Resources   []ResourceSummary    `json:"resources"`
	DataSources []EntitySummary      `json:"data_sources"`
	Actions     []EntitySummary      `json:"actions"`
	Ephemerals  []EntitySummary      `json:"ephemeral_resources"`
	Lists       []EntitySummary      `json:"list_resources"`
	Functions   []EntitySummary      `json:"functions"`
	Counts      InspectCounts        `json:"counts"`
}

// InspectCounts surfaces reliable, explicit construct counts derived from the
// config-aware IR preview so a caller does not have to infer them from array
// lengths. WiredResources/ScaffoldedResources split the managed-resource count
// by whether the full Create+Read+Delete mapping is wired.
type InspectCounts struct {
	Resources           int `json:"resources"`
	DataSources         int `json:"data_sources"`
	Actions             int `json:"actions"`
	EphemeralResources  int `json:"ephemeral_resources"`
	ListResources       int `json:"list_resources"`
	Functions           int `json:"functions"`
	WiredResources      int `json:"wired_resources"`
	ScaffoldedResources int `json:"scaffolded_resources"`
}

// ResourceSummary describes one managed resource and its CRUD wiring.
type ResourceSummary struct {
	Name     string `json:"name"`
	TypeName string `json:"type_name"`
	Wired    bool   `json:"wired"`
	Create   string `json:"create,omitempty"`
	Read     string `json:"read,omitempty"`
	Update   string `json:"update,omitempty"`
	Delete   string `json:"delete,omitempty"`
}

// EntitySummary describes a data source, action, ephemeral, list, or function.
type EntitySummary struct {
	Name     string `json:"name"`
	TypeName string `json:"type_name"`
	Wired    bool   `json:"wired"`
}

// InspectTool returns the eidos_inspect MCP tool definition.
func InspectTool() *sdkmcp.Tool {
	return &sdkmcp.Tool{
		Name:        "eidos_inspect",
		Description: "Parse an OpenAPI spec and report what eidos would generate: every resource with its CRUD mapping completeness and wired-vs-scaffolded status, plus data sources, actions, ephemeral resources, list resources, and functions. Use this to decide what is provisionable before generating.",
		InputSchema: &jsonschema.Schema{
			Type: "object",
			Properties: map[string]*jsonschema.Schema{
				"spec":   specInputSchema(),
				"config": {Type: "string", Description: "Optional generator.yaml as inline YAML/JSON content, a local file path, or a file:// URL. When set, overrides (e.g. generate_resource) shape the IR preview."},
			},
			Required: []string{"spec"},
		},
		OutputSchema: &jsonschema.Schema{
			Type:        "object",
			Description: "Result of the eidos_inspect tool call",
			Required:    []string{"valid", "diagnostics", "resources", "data_sources", "actions", "counts"},
			Properties: map[string]*jsonschema.Schema{
				"valid":        {Type: "boolean"},
				"diagnostics":  {Type: "array"},
				"resources":    {Type: "array"},
				"data_sources": {Type: "array"},
				"actions":      {Type: "array"},
				"counts":       {Type: "object"},
			},
		},
	}
}

// HandleInspect implements eidos_inspect. The optional config shapes the IR, so
// the result describes what a generation run with that config would produce.
func HandleInspect(ctx context.Context, req *sdkmcp.CallToolRequest, args InspectArgs) (*sdkmcp.CallToolResult, InspectResult, error) {
	return runTool(ctx, "eidos_inspect", inspectErrorResult, func(func()) (InspectResult, bool, error) {
		in, err := loadToolInput(ctx, req, args.Spec, args.Config)
		if err != nil {
			return InspectResult{}, true, err
		}
		resp := in.validate(ctx)
		if err := ctx.Err(); err != nil {
			return InspectResult{}, true, err
		}
		result := InspectResult{
			Valid:       resp.Valid,
			Diagnostics: nonNilDiags(resp.Diagnostics),
			Resources:   []ResourceSummary{},
			DataSources: []EntitySummary{},
			Actions:     []EntitySummary{},
			Ephemerals:  []EntitySummary{},
			Lists:       []EntitySummary{},
			Functions:   []EntitySummary{},
		}
		if resp.IRPreview != nil {
			result.Resources = summarizeResources(resp.IRPreview.Resources)
			result.DataSources = summarizeDataSources(resp.IRPreview.DataSources)
			result.Actions = summarizeActions(resp.IRPreview.Actions)
			result.Ephemerals = summarizeEphemerals(resp.IRPreview.EphemeralResources)
			result.Lists = summarizeLists(resp.IRPreview.ListResources)
			result.Functions = summarizeFunctions(resp.IRPreview.Functions)
		}
		result.Counts = countConstructs(result)
		return result, false, nil
	})
}

// ---------------------------------------------------------------------------
// eidos_generate — run the pipeline and return a manifest (optionally write)
// ---------------------------------------------------------------------------

// GenerateArgs is the input to eidos_generate.
type GenerateArgs struct {
	Spec   any    `json:"spec"`
	Config string `json:"config,omitempty"`
	Output string `json:"output,omitempty"`
	// DryRun, when true, collects and returns the planned file list without
	// writing anything to disk. When output is also set, the result additionally
	// reports which planned files would overwrite an existing file and which
	// files already in output would be left stale (not regenerated).
	DryRun bool `json:"dry_run,omitempty"`
	// Verify, when true and output is set (non-dry-run), runs `go mod tidy` +
	// `go build ./...` in the output directory after writing and reports whether
	// the generated provider compiles. Ignored in dry-run mode.
	Verify bool `json:"verify,omitempty"`
	// Force, when true and output is set (non-dry-run), overwrites existing files
	// in the output directory. Defaults to false so a write never silently
	// clobbers a hand-edited provider directory — mirroring the CLI's --force.
	// Without it, a write that would overwrite existing files fails loud
	// with the same refusal as the CLI.
	Force bool `json:"force,omitempty"`
}

// UnmarshalJSON accepts both the schema's snake_case "dry_run" key and the
// camelCase "dryRun" key that some MCP clients (notably LLMs) send despite the
// input schema. Without this, a camelCase call leaves DryRun at its zero value,
// silently selects write mode, and creates a full provider tree on disk — a
// destructive footgun for a tool whose caller expects a no-op plan.
func (a *GenerateArgs) UnmarshalJSON(data []byte) error {
	var raw struct {
		Spec        any    `json:"spec"`
		Config      string `json:"config,omitempty"`
		Output      string `json:"output,omitempty"`
		DryRun      bool   `json:"dry_run,omitempty"`
		DryRunCamel bool   `json:"dryRun,omitempty"`
		Verify      bool   `json:"verify,omitempty"`
		Force       bool   `json:"force,omitempty"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	a.Spec = raw.Spec
	a.Config = raw.Config
	a.Output = raw.Output
	a.DryRun = raw.DryRun || raw.DryRunCamel
	a.Verify = raw.Verify
	a.Force = raw.Force
	return nil
}

// FileSummary describes one planned/written file.
type FileSummary struct {
	Path           string `json:"path"`
	Reason         string `json:"reason,omitempty"`
	WouldOverwrite bool   `json:"would_overwrite,omitempty"`
}

// GenerateResult is the JSON shape returned by eidos_generate.
type GenerateResult struct {
	Valid       bool                 `json:"valid"`
	Diagnostics []api.DiagnosticJSON `json:"diagnostics"`
	Resources   []ResourceSummary    `json:"resources"`
	DataSources []EntitySummary      `json:"data_sources"`
	Actions     []EntitySummary      `json:"actions"`
	Files       []FileSummary        `json:"files"`
	StaleFiles  []string             `json:"stale_files"`
	FileCount   int                  `json:"file_count"`
	OutputDir   string               `json:"output_dir,omitempty"`
	// VerifyOK is nil unless verification ran.
	VerifyOK     *bool  `json:"verify_ok,omitempty"`
	VerifyOutput string `json:"verify_output,omitempty"`
}

// GenerateTool returns the eidos_generate MCP tool definition.
func GenerateTool() *sdkmcp.Tool {
	return &sdkmcp.Tool{
		Name:        "eidos_generate",
		Description: "Run the eidos generation pipeline on an OpenAPI spec and return a manifest of what was generated (resources with CRUD wiring, data sources, actions, file list). When output is set, the provider files are written to that directory. dry_run returns the planned file list without writing (plus overwrite/stale analysis when output is set). verify runs `go mod tidy` and `go build ./...` in output after writing.",
		InputSchema: &jsonschema.Schema{
			Type: "object",
			Properties: map[string]*jsonschema.Schema{
				"spec":    specInputSchema(),
				"config":  {Type: "string", Description: "Optional generator.yaml as inline YAML/JSON content, a local file path, or a file:// URL. When set, overrides shape the generated provider and summaries."},
				"output":  {Type: "string", Description: "Optional directory to write the generated provider to"},
				"dry_run": {Type: "boolean", Description: "Collect and return the planned file list without writing. When output is set, also reports which planned files already exist there and which files of a previous eidos run would no longer be generated."},
				"verify":  {Type: "boolean", Description: "After writing (non-dry-run), run `go mod tidy` and `go build ./...` in output and report in verify_ok whether the generated provider compiles. It runs inside the tool call, for at most 5 minutes; other tool calls are serviced in the meantime."},
				"force":   {Type: "boolean", Description: "Like the CLI's --force (default false): overwrite existing files in output, and delete the unmodified files of a previous eidos run that are no longer generated. Without force, nothing is written if any file already exists."},
			},
			Required: []string{"spec"},
		},
		OutputSchema: &jsonschema.Schema{
			Type:        "object",
			Description: "Result of the eidos_generate tool call",
			Required:    []string{"valid", "diagnostics", "resources", "data_sources", "actions", "file_count", "files", "stale_files"},
			Properties: map[string]*jsonschema.Schema{
				"valid":         {Type: "boolean"},
				"diagnostics":   {Type: "array"},
				"resources":     {Type: "array"},
				"data_sources":  {Type: "array"},
				"actions":       {Type: "array"},
				"file_count":    {Type: "integer"},
				"files":         {Type: "array"},
				"stale_files":   {Type: "array"},
				"output_dir":    {Type: "string"},
				"verify_ok":     {Type: "boolean"},
				"verify_output": {Type: "string"},
			},
		},
	}
}

// HandleGenerate implements eidos_generate.
func HandleGenerate(ctx context.Context, req *sdkmcp.CallToolRequest, args GenerateArgs) (*sdkmcp.CallToolResult, GenerateResult, error) {
	return runTool(ctx, "eidos_generate", generateErrorResult, func(release func()) (GenerateResult, bool, error) {
		in, err := loadToolInput(ctx, req, args.Spec, args.Config)
		if err != nil {
			return GenerateResult{}, true, err
		}
		resp := in.validate(ctx)
		if err := ctx.Err(); err != nil {
			return GenerateResult{}, true, err
		}
		result := GenerateResult{
			Valid:       resp.Valid,
			Diagnostics: nonNilDiags(resp.Diagnostics),
			Resources:   []ResourceSummary{},
			DataSources: []EntitySummary{},
			Actions:     []EntitySummary{},
			Files:       []FileSummary{},
			StaleFiles:  []string{},
		}
		if resp.IRPreview != nil {
			result.Resources = summarizeResources(resp.IRPreview.Resources)
			result.DataSources = summarizeDataSources(resp.IRPreview.DataSources)
			result.Actions = summarizeActions(resp.IRPreview.Actions)
		}
		if !resp.Valid || resp.IRPreview == nil {
			return result, true, nil
		}
		output := strings.TrimSpace(args.Output)
		if !args.DryRun && output == "" {
			// The CLI requires --output too. Succeeding with file_count: 0 would
			// read as "nothing to generate".
			result.addError("Neither dry_run nor output was set", errors.New("eidos_generate requires either dry_run (plan-only) or output (a directory to write the provider to); pass output to generate files, or dry_run to preview them"))
			return result, true, nil
		}
		if err := result.generate(resp.IRPreview, in.config, output, args); err != nil {
			return result, true, nil
		}
		if !args.Verify || args.DryRun {
			return result, false, nil
		}
		// Verification can take minutes and does not use the pipeline, so other
		// calls can go ahead.
		release()
		return result, !result.verify(ctx, output), nil
	})
}

// addError appends an error diagnostic. Valid is left alone: it describes the
// spec and config, not whether writing worked.
func (r *GenerateResult) addError(summary string, err error) {
	r.Diagnostics = append(r.Diagnostics, api.DiagnosticJSON{Severity: "error", Summary: summary, Detail: err.Error()})
}

// generate plans or writes the provider and records what happened. A returned
// error is already in the diagnostics.
func (r *GenerateResult) generate(provider *ir.ProviderIR, cfg *config.Config, output string, args GenerateArgs) error {
	collect := generateCollectOptions(cfg)
	r.Diagnostics = append(r.Diagnostics, apiDiags(generator.DynamicReleaseDiagnostics(cfg, collect))...)
	opts := generator.Options{
		Mode:           generator.ModeWrite,
		OutputDir:      output,
		Force:          args.Force,
		CollectOptions: collect,
		Report: func(d diagnostics.Diagnostic) {
			r.Diagnostics = append(r.Diagnostics, apiDiags(diagnostics.Diagnostics{d})...)
		},
	}
	if cfg != nil {
		opts.Limits = cfg.Limits
	}
	if !args.DryRun {
		entries, err := generator.Run(provider, opts)
		if err != nil {
			r.addError("Provider generation failed", err)
			return err
		}
		r.recordFiles(entries, output)
		return nil
	}

	opts.Mode = generator.ModeRecord
	entries, err := generator.Run(provider, opts)
	if err != nil {
		r.addError("Provider plan failed", err)
		return err
	}
	r.recordFiles(entries, output)
	if output == "" {
		return nil
	}
	for i := range r.Files {
		r.Files[i].WouldOverwrite = pathExists(filepath.Join(output, filepath.FromSlash(r.Files[i].Path)))
	}
	stale, err := generator.StaleFiles(output, entries, collect)
	if err != nil {
		r.addError("Cannot use the output directory", err)
		return err
	}
	// The output schema requires a list, and a nil slice would be null.
	r.StaleFiles = append(r.StaleFiles, stale...)
	return nil
}

// recordFiles lists the planned or written files.
func (r *GenerateResult) recordFiles(entries []generator.FileEntry, output string) {
	r.OutputDir = output
	r.FileCount = len(entries)
	r.Files = make([]FileSummary, 0, len(entries))
	for _, e := range entries {
		r.Files = append(r.Files, FileSummary{Path: e.Path, Reason: e.Reason})
	}
	sort.Slice(r.Files, func(i, j int) bool { return r.Files[i].Path < r.Files[j].Path })
}

// verify builds the written provider, records the outcome and reports whether
// it compiles.
func (r *GenerateResult) verify(ctx context.Context, output string) bool {
	ok, buildOutput := runVerify(ctx, output)
	r.VerifyOK = &ok
	r.VerifyOutput = truncateForJSON(buildOutput, maxVerifyOutput)
	if !ok {
		r.addError("Post-generation verification failed", errors.New(r.VerifyOutput))
	}
	return ok
}

// ---------------------------------------------------------------------------
// eidos_validate_schemas — framework-validity of generated schemas
// ---------------------------------------------------------------------------

// ValidateSchemasArgs is the input to eidos_validate_schemas.
type ValidateSchemasArgs struct {
	Spec   any    `json:"spec"`
	Config string `json:"config,omitempty"`
}

// SchemaIssue describes one framework-invalid schema problem.
type SchemaIssue struct {
	Entity string `json:"entity"`
	Kind   string `json:"kind"`
	Path   string `json:"path"`
	Detail string `json:"detail"`
}

// ValidateSchemasResult is the JSON shape returned by eidos_validate_schemas.
type ValidateSchemasResult struct {
	Valid       bool                 `json:"valid"`
	Diagnostics []api.DiagnosticJSON `json:"diagnostics"`
	Issues      []SchemaIssue        `json:"issues"`
}

// ValidateSchemasTool returns the eidos_validate_schemas MCP tool definition.
func ValidateSchemasTool() *sdkmcp.Tool {
	return &sdkmcp.Tool{
		Name:        "eidos_validate_schemas",
		Description: "Report which generated resource/data source schemas terraform-plugin-framework would reject (dynamic-element collections, nested DynamicAttribute, invalid attribute names, Computed+Required, reserved root names), so an LLM can fix the spec/config before generating.",
		InputSchema: &jsonschema.Schema{
			Type: "object",
			Properties: map[string]*jsonschema.Schema{
				"spec":   specInputSchema(),
				"config": {Type: "string", Description: "Optional generator.yaml as inline YAML/JSON content, a local file path, or a file:// URL. When set, schema issues are reported against the override-shaped IR."},
			},
			Required: []string{"spec"},
		},
		OutputSchema: &jsonschema.Schema{
			Type:        "object",
			Description: "Result of the eidos_validate_schemas tool call",
			Required:    []string{"valid", "diagnostics", "issues"},
			Properties: map[string]*jsonschema.Schema{
				"valid":       {Type: "boolean"},
				"diagnostics": {Type: "array"},
				"issues":      {Type: "array"},
			},
		},
	}
}

// HandleValidateSchemas implements eidos_validate_schemas. The optional config
// shapes the IR, so the issues are those of the schemas that would be
// generated with it.
func HandleValidateSchemas(ctx context.Context, req *sdkmcp.CallToolRequest, args ValidateSchemasArgs) (*sdkmcp.CallToolResult, ValidateSchemasResult, error) {
	return runTool(ctx, "eidos_validate_schemas", validateSchemasErrorResult, func(func()) (ValidateSchemasResult, bool, error) {
		in, err := loadToolInput(ctx, req, args.Spec, args.Config)
		if err != nil {
			return ValidateSchemasResult{}, true, err
		}
		resp := in.validate(ctx)
		if err := ctx.Err(); err != nil {
			return ValidateSchemasResult{}, true, err
		}
		result := ValidateSchemasResult{
			Valid:       resp.Valid,
			Diagnostics: nonNilDiags(resp.Diagnostics),
			Issues:      []SchemaIssue{},
		}
		if resp.IRPreview != nil {
			for _, r := range resp.IRPreview.Resources {
				result.Issues = append(result.Issues, schemaIssues("resource "+r.Name, r.Schema)...)
			}
			for _, ds := range resp.IRPreview.DataSources {
				result.Issues = append(result.Issues, schemaIssues("data source "+ds.Name, ds.Schema)...)
			}
		}
		return result, false, nil
	})
}

// ---------------------------------------------------------------------------
// eidos_override_preview — IR after overrides + per-override match report
// ---------------------------------------------------------------------------

// OverridePreviewArgs is the input to eidos_override_preview.
type OverridePreviewArgs struct {
	Spec   any    `json:"spec"`
	Config string `json:"config"`
}

// OverrideReport describes one resource_override entry and whether it matched.
type OverrideReport struct {
	Operation string `json:"operation,omitempty"`
	Schema    string `json:"schema,omitempty"`
	Matched   bool   `json:"matched"`
	Note      string `json:"note,omitempty"`
}

// OverridePreviewResult is the JSON shape returned by eidos_override_preview.
type OverridePreviewResult struct {
	Valid       bool                 `json:"valid"`
	Diagnostics []api.DiagnosticJSON `json:"diagnostics"`
	Resources   []ResourceSummary    `json:"resources"`
	Overrides   []OverrideReport     `json:"overrides"`
}

// OverridePreviewTool returns the eidos_override_preview MCP tool definition.
func OverridePreviewTool() *sdkmcp.Tool {
	return &sdkmcp.Tool{
		Name:        "eidos_override_preview",
		Description: "Given an OpenAPI spec and a generator.yaml, return the IR preview after overrides plus a per-entry report of which resource_overrides matched and which had no effect (so silent no-ops are visible).",
		InputSchema: &jsonschema.Schema{
			Type: "object",
			Properties: map[string]*jsonschema.Schema{
				"spec":   specInputSchema(),
				"config": {Type: "string", Description: "generator.yaml as inline YAML/JSON content, a local file path, or a file:// URL (required)"},
			},
			Required: []string{"spec", "config"},
		},
		OutputSchema: &jsonschema.Schema{
			Type:        "object",
			Description: "Result of the eidos_override_preview tool call",
			Required:    []string{"valid", "diagnostics", "resources", "overrides"},
			Properties: map[string]*jsonschema.Schema{
				"valid":       {Type: "boolean"},
				"diagnostics": {Type: "array"},
				"resources":   {Type: "array"},
				"overrides":   {Type: "array"},
			},
		},
	}
}

// HandleOverridePreview implements eidos_override_preview.
func HandleOverridePreview(ctx context.Context, req *sdkmcp.CallToolRequest, args OverridePreviewArgs) (*sdkmcp.CallToolResult, OverridePreviewResult, error) {
	return runTool(ctx, "eidos_override_preview", overridePreviewErrorResult, func(func()) (OverridePreviewResult, bool, error) {
		in, err := loadToolInput(ctx, req, args.Spec, args.Config)
		if err != nil {
			return OverridePreviewResult{}, true, err
		}
		resp := in.validate(ctx)
		if err := ctx.Err(); err != nil {
			return OverridePreviewResult{}, true, err
		}
		result := OverridePreviewResult{
			Valid:       resp.Valid,
			Diagnostics: nonNilDiags(resp.Diagnostics),
			Resources:   []ResourceSummary{},
			Overrides:   reportOverrides(in.config, resp.MatchedResourceOverrides),
		}
		if resp.IRPreview != nil {
			result.Resources = summarizeResources(resp.IRPreview.Resources)
		}
		// Without a usable config there is nothing to preview.
		return result, in.configErr != nil, nil
	})
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

// countConstructs derives the InspectCounts summary from the populated result
// slices. WiredResources/ScaffoldedResources split the managed-resource count
// by the Wired flag (Create+Read+Delete all mapped).
func countConstructs(r InspectResult) InspectCounts {
	c := InspectCounts{
		Resources:          len(r.Resources),
		DataSources:        len(r.DataSources),
		Actions:            len(r.Actions),
		EphemeralResources: len(r.Ephemerals),
		ListResources:      len(r.Lists),
		Functions:          len(r.Functions),
	}
	for _, res := range r.Resources {
		if res.Wired {
			c.WiredResources++
		} else {
			c.ScaffoldedResources++
		}
	}
	return c
}

// The summarize functions list constructs by name. Wired comes from the
// generator's own decision, so it matches the generated code. A complete
// mapping alone is not enough: every path parameter must also resolve, for
// example.

func summarizeResources(resources []ir.ResourceIR) []ResourceSummary {
	out := make([]ResourceSummary, 0, len(resources))
	for _, r := range resources {
		s := ResourceSummary{Name: r.Name, TypeName: r.TypeName}
		if r.CRUDMapping.Create.PathTemplate != "" {
			s.Create = r.CRUDMapping.Create.Method + " " + r.CRUDMapping.Create.PathTemplate
		}
		if r.CRUDMapping.Read.PathTemplate != "" {
			s.Read = r.CRUDMapping.Read.Method + " " + r.CRUDMapping.Read.PathTemplate
		}
		if r.CRUDMapping.Update != nil && r.CRUDMapping.Update.PathTemplate != "" {
			s.Update = r.CRUDMapping.Update.Method + " " + r.CRUDMapping.Update.PathTemplate
		}
		if r.CRUDMapping.Delete.PathTemplate != "" {
			s.Delete = r.CRUDMapping.Delete.Method + " " + r.CRUDMapping.Delete.PathTemplate
		}
		s.Wired = generator.AnyResourceWired([]ir.ResourceIR{r})
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func summarizeDataSources(ds []ir.DataSourceIR) []EntitySummary {
	out := make([]EntitySummary, 0, len(ds))
	for _, d := range ds {
		out = append(out, EntitySummary{Name: d.Name, TypeName: d.TypeName, Wired: generator.AnyDataSourceWired([]ir.DataSourceIR{d})})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func summarizeActions(actions []ir.ActionIR) []EntitySummary {
	out := make([]EntitySummary, 0, len(actions))
	for _, a := range actions {
		out = append(out, EntitySummary{Name: a.Name, TypeName: a.TypeName, Wired: generator.AnyActionWired([]ir.ActionIR{a})})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func summarizeEphemerals(ers []ir.EphemeralResourceIR) []EntitySummary {
	out := make([]EntitySummary, 0, len(ers))
	for _, e := range ers {
		out = append(out, EntitySummary{Name: e.Name, TypeName: e.TypeName, Wired: generator.AnyEphemeralWired([]ir.EphemeralResourceIR{e})})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func summarizeLists(lrs []ir.ListResourceIR) []EntitySummary {
	out := make([]EntitySummary, 0, len(lrs))
	for _, l := range lrs {
		out = append(out, EntitySummary{Name: l.Name, TypeName: l.TypeName, Wired: generator.AnyListResourceWired([]ir.ListResourceIR{l})})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// summarizeFunctions lists the functions. The generator does not wire any of
// them to the API.
func summarizeFunctions(fns []ir.FunctionIR) []EntitySummary {
	out := make([]EntitySummary, 0, len(fns))
	for _, f := range fns {
		out = append(out, EntitySummary{Name: f.Name, TypeName: f.TypeName, Wired: false})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

var validTFName = regexp.MustCompile(`^[a-z0-9_]+$`)

var reservedRootNames = map[string]bool{
	"provider": true, "provisioner": true, "connection": true,
	"count": true, "depends_on": true, "for_each": true, "lifecycle": true,
}

// schemaIssues walks an object schema and reports framework-invalid attribute
// shapes. Each root attribute is checked for its own
// attribute-level violations (invalid identifier, reserved root name,
// Computed+Required) at depth 0, then its schema is walked for nested shapes.
func schemaIssues(entity string, schema ir.ObjectSchemaIR) []SchemaIssue {
	issues := make([]SchemaIssue, 0, len(schema.Attributes))
	for _, a := range schema.Attributes {
		issues = append(issues, attributeSchemaIssues(entity, a, a.Name, 0)...)
		walkSchemaIssues(&issues, entity, a.Schema, a.Name, 0)
	}
	return issues
}

// walkSchemaIssues recursively visits a schema, appending framework-invalid
// attribute shapes. depth counts how many collection/attribute levels the node
// sits below the resource root (a Dynamic attribute is only invalid nested).
func walkSchemaIssues(issues *[]SchemaIssue, entity string, s ir.SchemaIR, path string, depth int) {
	if s.Collection != nil {
		*issues = append(*issues, collectionSchemaIssues(entity, s, path)...)
		walkSchemaIssues(issues, entity, s.Collection.ElementType, path, depth+1)
	}
	if s.Union != nil {
		for _, v := range s.Union.Variants {
			walkSchemaIssues(issues, entity, v, path, depth+1)
		}
	}
	for _, a := range s.Attributes {
		ap := path + "." + a.Name
		*issues = append(*issues, attributeSchemaIssues(entity, a, ap, depth)...)
		walkSchemaIssues(issues, entity, a.Schema, ap, depth+1)
	}
}

// collectionSchemaIssues reports collection shapes terraform-plugin-framework
// rejects: a dynamic element type and a nested collection.
func collectionSchemaIssues(entity string, s ir.SchemaIR, path string) []SchemaIssue {
	elem := s.Collection.ElementType
	if elem.Type == ir.TypeDynamic || elem.Type == ir.TypeNull {
		return []SchemaIssue{{entity, "dynamic-element-collection", path,
			"collection with a dynamic element type is rejected by terraform-plugin-framework"}}
	}
	if elem.Collection != nil {
		return []SchemaIssue{{entity, "nested-collection", path,
			"nested collections are not representable in terraform-plugin-framework"}}
	}
	return nil
}

// attributeSchemaIssues reports the attribute-level framework-invalid shapes.
func attributeSchemaIssues(entity string, a ir.AttributeIR, ap string, depth int) []SchemaIssue {
	var issues []SchemaIssue
	if !validTFName.MatchString(a.Name) {
		issues = append(issues, SchemaIssue{entity, "invalid-attribute-name", ap,
			fmt.Sprintf("attribute name %q is not a valid Terraform identifier", a.Name)})
	}
	if reservedRootNames[a.Name] {
		issues = append(issues, SchemaIssue{entity, "reserved-root-name", ap,
			fmt.Sprintf("attribute name %q is a reserved Terraform root name", a.Name)})
	}
	if a.Required && a.Computed {
		issues = append(issues, SchemaIssue{entity, "computed-and-required", ap,
			"attribute cannot be both Computed and Required"})
	}
	if a.Schema.Type == ir.TypeDynamic && depth >= 1 {
		issues = append(issues, SchemaIssue{entity, "nested-dynamic", ap,
			"DynamicAttribute nested inside a collection is rejected by terraform-plugin-framework"})
	}
	return issues
}

// reportOverrides pairs each resource_overrides entry with whether the pipeline
// applied it to a resource. matched is empty when no IR was built, for example
// because the spec version is not supported. There is then nothing to report,
// and the diagnostics say why.
func reportOverrides(cfg *config.Config, matched []bool) []OverrideReport {
	reports := make([]OverrideReport, 0, len(matched))
	if cfg == nil {
		return reports
	}
	for i, ok := range matched {
		ro := cfg.ResourceOverrides[i]
		report := OverrideReport{Operation: ro.Operation, Schema: ro.Schema, Matched: ok}
		if !ok {
			report.Note = "no resource matched this override; check its operation or schema, or, if the operation was inferred as an action, set generate_resource with explicit create/read/update/delete operations"
		}
		reports = append(reports, report)
	}
	return reports
}

// generateCollectOptions returns the CLI's options for a run with cfg, except
// that no generator.yaml is written. The caller already has the config, and
// writing a canonical version could replace a hand-written one.
func generateCollectOptions(cfg *config.Config) generator.CollectOptions {
	opts := generator.CollectOptionsFromConfig(cfg)
	opts.IncludeConfig = false
	return opts
}

func pathExists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// maxVerifyOutput caps the captured `go build` output embedded in the result so
// a verbose build failure cannot balloon the MCP response.
const maxVerifyOutput = 4000

// runVerify runs `go mod tidy` then `go build ./...` in dir and reports whether
// the generated provider compiles. It is the first production use of os/exec in
// the repo; the build is bounded by a context timeout. A missing go toolchain
// surfaces as a non-nil error (clean diagnostic), not a panic.
func runVerify(ctx context.Context, dir string) (bool, string) {
	verifyCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	tidy := exec.CommandContext(verifyCtx, "go", "mod", "tidy")
	tidy.Dir = dir
	if out, err := tidy.CombinedOutput(); err != nil {
		return false, fmt.Sprintf("go mod tidy: %v\n%s", err, out)
	}
	build := exec.CommandContext(verifyCtx, "go", "build", "./...")
	build.Dir = dir
	if out, err := build.CombinedOutput(); err != nil {
		return false, fmt.Sprintf("go build ./...: %v\n%s", err, out)
	}
	return true, ""
}

// truncateForJSON caps a string at n bytes, appending an ellipsis when truncated,
// so embedded build output stays bounded.
func truncateForJSON(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// nonNilDiags returns d if non-nil, else a non-nil empty slice, so tool outputs
// never serialize a diagnostics array as JSON null. The MCP SDK validates tool
// output against the declared OutputSchema, which requires array fields to be
// arrays (not null); a nil Go slice marshals to null and is rejected.
func nonNilDiags(d []api.DiagnosticJSON) []api.DiagnosticJSON {
	if d == nil {
		return []api.DiagnosticJSON{}
	}
	return d
}

// errorDiags wraps a single error as an error-severity diagnostic slice. It is
// the shared building block for the per-tool error-result constructors, which
// the error and panic paths return as the structured tool output.
func errorDiags(err error) []api.DiagnosticJSON {
	return []api.DiagnosticJSON{{Severity: "error", Summary: err.Error()}}
}

// inspectErrorResult builds an eidos_inspect result for an error or panic path.
// Every array field the tool's OutputSchema requires is a non-nil empty slice so
// the SDK's output-schema validation passes; a zero-value InspectResult{} would
// marshal null arrays and be rejected with "has type null, want array".
func inspectErrorResult(err error) InspectResult {
	return InspectResult{
		Valid:       false,
		Diagnostics: errorDiags(err),
		Resources:   []ResourceSummary{},
		DataSources: []EntitySummary{},
		Actions:     []EntitySummary{},
		Ephemerals:  []EntitySummary{},
		Lists:       []EntitySummary{},
		Functions:   []EntitySummary{},
	}
}

// generateErrorResult builds an eidos_generate error/panic result. See
// inspectErrorResult for why every required array field is non-nil.
func generateErrorResult(err error) GenerateResult {
	return GenerateResult{
		Valid:       false,
		Diagnostics: errorDiags(err),
		Resources:   []ResourceSummary{},
		DataSources: []EntitySummary{},
		Actions:     []EntitySummary{},
		Files:       []FileSummary{},
		StaleFiles:  []string{},
	}
}

// validateSchemasErrorResult builds an eidos_validate_schemas error/panic result.
func validateSchemasErrorResult(err error) ValidateSchemasResult {
	return ValidateSchemasResult{
		Valid:       false,
		Diagnostics: errorDiags(err),
		Issues:      []SchemaIssue{},
	}
}

// overridePreviewErrorResult builds an eidos_override_preview error/panic result.
func overridePreviewErrorResult(err error) OverridePreviewResult {
	return OverridePreviewResult{
		Valid:       false,
		Diagnostics: errorDiags(err),
		Resources:   []ResourceSummary{},
		Overrides:   []OverrideReport{},
	}
}

// marshalToolResult serializes a result into an MCP text content result.
func marshalToolResult(result any) (*sdkmcp.CallToolResult, error) {
	data, err := json.Marshal(result)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal tool result: %w", err)
	}
	return &sdkmcp.CallToolResult{
		Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: string(data)}},
	}, nil
}

// recoverHandler is deferred by runTool to convert a panic in a tool into a
// valid, schema-conformant structured result with isError set. The panic is
// logged with a stack trace server-side, and the named returns are set to an
// error result whose required array fields are non-nil empty slices — so the
// SDK's output-schema validation does not reject the recovered output as "type
// null, want array".
//
// emptyResult builds the typed zero-empty result for the panicking tool; res and
// out are pointers to the handler's named returns. err is intentionally not a
// parameter: a recovered panic is represented as a diagnostic inside the
// structured result, not a protocol error, so the client receives the validated
// output. If marshalToolResult fails during recovery (essentially impossible for
// these plain-data structs), res is left nil and the SDK synthesizes an empty
// CallToolResult while still sending the structured output.
func recoverHandler[T any](name string, emptyResult func(error) T, res **sdkmcp.CallToolResult, out *T) {
	if rec := recover(); rec != nil {
		log.Printf("panic in %s handler: %v\n%s", name, rec, debug.Stack())
		*out = emptyResult(fmt.Errorf("panic in %s handler: %v", name, rec))
		r, mErr := marshalToolResult(*out)
		if mErr != nil {
			log.Printf("marshal failed during %s panic recovery: %v", name, mErr)
			return
		}
		r.IsError = true
		*res = r
	}
}
