package api

import (
	"slices"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/parser"
)

// DetectedSummary captures the high-level findings of the validation pipeline.
//
// Resources, DataSources, Actions, EphemeralResources, ListResources, and
// Functions are operation-derived construct counts produced by the same
// classifyOperation heuristic used to build the IR preview, so the `detected`
// and `ir_preview` fields of a ValidateResponse are consistent for a given
// spec, and so is ImportableResources. StateUpgraders counts the state_upgrades
// entries of the generator.yaml resource_overrides.
type DetectedSummary struct {
	Version                string `json:"version"`
	Title                  string `json:"title,omitempty"`
	InfoVersion            string `json:"info_version,omitempty"`
	Paths                  int    `json:"paths"`
	Schemas                int    `json:"schemas"`
	Operations             int    `json:"operations"`
	Resources              int    `json:"resources"`
	DataSources            int    `json:"data_sources"`
	Actions                int    `json:"actions,omitempty"`
	EphemeralResources     int    `json:"ephemeral_resources,omitempty"`
	ListResources          int    `json:"list_resources,omitempty"`
	Functions              int    `json:"functions,omitempty"`
	SecuritySchemes        int    `json:"security_schemes"`
	SchemasWithOneOf       int    `json:"schemas_with_oneOf"`
	SchemasWithAllOf       int    `json:"schemas_with_allOf"`
	SchemasWithAnyOf       int    `json:"schemas_with_anyOf"`
	WriteOnlyAttributes    int    `json:"write_only_attributes"`
	ReadOnlyAttributes     int    `json:"read_only_attributes"`
	NullableAttributes     int    `json:"nullable_attributes"`
	PaginationStyle        string `json:"pagination_style,omitempty"`
	ImportableResources    int    `json:"importable_resources"`
	StateUpgraders         int    `json:"state_upgraders"`
	GenerateTerraformTests bool   `json:"generate_terraform_tests"`
	LoggingEnabled         bool   `json:"logging_enabled"`
	PolymorphismStrategy   string `json:"polymorphism_strategy,omitempty"`
}

func buildDetectedSummary(spec *parser.Spec, cfg *config.Config, preview *ir.ProviderIR) DetectedSummary {
	ds := DetectedSummary{}

	if spec == nil {
		return ds
	}

	ds.Version = spec.OpenAPI
	if spec.Swagger != "" {
		ds.Version = spec.Swagger
	}
	if spec.Info != nil {
		ds.Title = spec.Info.Title
		ds.InfoVersion = spec.Info.Version
	}

	ds.Paths = len(spec.Paths)
	if spec.Components != nil {
		ds.Schemas = len(spec.Components.Schemas)
		ds.SecuritySchemes = len(spec.Components.SecuritySchemes)
	}

	ds.Operations = countOperations(spec)
	if preview != nil {
		ds.Resources = len(preview.Resources)
		ds.DataSources = len(preview.DataSources)
		ds.Actions = len(preview.Actions)
		ds.EphemeralResources = len(preview.EphemeralResources)
		ds.ListResources = len(preview.ListResources)
		ds.Functions = len(preview.Functions)
		for i := range preview.Resources {
			if preview.Resources[i].Importable {
				ds.ImportableResources++
			}
		}
	}

	schemaStats := analyzeSchemas(spec)
	ds.SchemasWithOneOf = schemaStats.oneOf
	ds.SchemasWithAllOf = schemaStats.allOf
	ds.SchemasWithAnyOf = schemaStats.anyOf
	ds.WriteOnlyAttributes = schemaStats.writeOnly
	ds.ReadOnlyAttributes = schemaStats.readOnly
	ds.NullableAttributes = schemaStats.nullable

	if cfg != nil && cfg.Polymorphism != nil && cfg.Polymorphism.Strategy != "" {
		ds.PolymorphismStrategy = cfg.Polymorphism.Strategy
	} else if schemaStats.oneOf > 0 {
		// The generator currently defaults to dynamic_union for polymorphic
		// unions, so detection reports the same default unless the caller
		// explicitly overrides the strategy.
		ds.PolymorphismStrategy = "dynamic_union"
	}

	// Provider settings (not operation-inferred) are driven by generator.yaml.
	if cfg != nil {
		for _, ro := range cfg.ResourceOverrides {
			ds.StateUpgraders += len(ro.StateUpgrades)
		}

		if cfg.Pagination != nil {
			ds.PaginationStyle = cfg.Pagination.Style
		}
		if cfg.GenerateTerraformTests != nil && *cfg.GenerateTerraformTests {
			ds.GenerateTerraformTests = true
		}
		if cfg.Logging != nil && cfg.Logging.Enabled {
			ds.LoggingEnabled = true
		}
	}

	return ds
}

// countOperations returns the total number of HTTP operations declared by the
// spec (across paths and webhooks). Construct counts are derived from the IR
// preview in buildDetectedSummary so that `detected` and `ir_preview` stay
// consistent; this routine supplies only the raw operation total.
func countOperations(spec *parser.Spec) int {
	var total int
	processPathItem := func(pi *parser.PathItem) {
		if pi == nil {
			return
		}
		countOp := func(op *parser.Operation) {
			if op != nil {
				total++
			}
		}
		countOp(pi.Get)
		countOp(pi.Post)
		countOp(pi.Put)
		countOp(pi.Patch)
		countOp(pi.Delete)
	}
	for _, pi := range spec.Paths {
		processPathItem(pi)
	}
	for _, pi := range spec.Webhooks {
		processPathItem(pi)
	}
	return total
}

type schemaStats struct {
	oneOf     int
	allOf     int
	anyOf     int
	writeOnly int
	readOnly  int
	nullable  int
}

// analyzeSchemas counts schema features across the top-level schemas declared in
// components/schemas plus their direct inline children (Properties, Items,
// AdditionalProperties, AllOf, OneOf, AnyOf, and Not). Schemas that are only reachable through a $ref
// and are not themselves declared top-level are not visited, which matches the
// parser's behavior of preserving refs rather than inlining them.
func analyzeSchemas(spec *parser.Spec) schemaStats {
	var stats schemaStats
	seen := make(map[*parser.Schema]struct{})
	if spec.Components != nil {
		for _, s := range spec.Components.Schemas {
			analyzeSchema(s, seen, &stats)
		}
	}
	return stats
}

func analyzeSchema(s *parser.Schema, seen map[*parser.Schema]struct{}, stats *schemaStats) {
	if s == nil {
		return
	}
	if _, ok := seen[s]; ok {
		return
	}
	seen[s] = struct{}{}

	if s.WriteOnly {
		stats.writeOnly++
	}
	if s.ReadOnly {
		stats.readOnly++
	}
	if isNullable(s) {
		stats.nullable++
	}
	if len(s.OneOf) > 0 {
		stats.oneOf++
	}
	if len(s.AllOf) > 0 {
		stats.allOf++
	}
	if len(s.AnyOf) > 0 {
		stats.anyOf++
	}
	for _, child := range s.Properties {
		analyzeSchema(child, seen, stats)
	}
	if items, ok := s.Items.(*parser.Schema); ok {
		analyzeSchema(items, seen, stats)
	}
	if values, ok := s.AdditionalProperties.(*parser.Schema); ok {
		analyzeSchema(values, seen, stats)
	}
	for _, child := range s.AllOf {
		analyzeSchema(child, seen, stats)
	}
	for _, child := range s.OneOf {
		analyzeSchema(child, seen, stats)
	}
	for _, child := range s.AnyOf {
		analyzeSchema(child, seen, stats)
	}
	if s.Not != nil {
		analyzeSchema(s.Not, seen, stats)
	}
}

// isNullable reports whether s allows null, in either the OpenAPI 3.0 form
// (nullable: true) or the 3.1 form (a type list that contains "null").
func isNullable(s *parser.Schema) bool {
	if s.Nullable {
		return true
	}
	switch types := s.Type.(type) {
	case []string:
		return slices.Contains(types, "null")
	case []any:
		return slices.Contains(types, any("null"))
	}
	return false
}
