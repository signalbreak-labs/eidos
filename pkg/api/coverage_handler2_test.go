package api

import (
	"context"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/parser"
	"github.com/signalbreak-labs/eidos/pkg/pipeline"
)

// cancelAfterCalls is a context whose Err() returns nil for the first
// `remaining` calls and context.Canceled afterwards. It drives the mid-pipeline
// checkCtx branches of validateContext, which are otherwise unreachable with a
// plain canceled context (the entry check would return first).
type cancelAfterCalls struct {
	context.Context
	remaining int
}

func (c *cancelAfterCalls) Err() error {
	if c.remaining > 0 {
		c.remaining--
		return nil
	}
	return context.Canceled
}

// TestValidateSpec_CanceledMidPipeline cancels the context at successive
// checks, so each stage of the pipeline has to notice it.
func TestValidateSpec_CanceledMidPipeline(t *testing.T) {
	for _, tc := range []struct {
		name      string
		remaining int
	}{
		{"after load", 0},
		{"before converting operations", 1},
		{"while converting operations", 2},
		{"while classifying operations", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := &cancelAfterCalls{Context: context.Background(), remaining: tc.remaining}
			resp := ValidateSpec(ctx, pipeline.Source{Data: []byte(minimalSpec)}, nil)
			if resp.Valid {
				t.Error("expected invalid response for a canceled context")
			}
			found := false
			for _, d := range resp.Diagnostics {
				if d.Summary == "Request canceled" {
					found = true
				}
			}
			if !found {
				t.Errorf("expected a Request canceled diagnostic, got %+v", resp.Diagnostics)
			}
		})
	}
}

// TestExtractConfig_NonMapAndSkippedKeys drives the non-map root, nil-key, and
// non-string-key branches of extractConfig.
func TestExtractConfig_NonMapAndSkippedKeys(t *testing.T) {
	seq := &parser.SequenceNode{}
	cfg, root, diags := extractConfig(seq)
	if cfg != "" || root != seq || len(diags) != 0 {
		t.Errorf("non-map root = (%q, %T, %d diags)", cfg, root, len(diags))
	}
	// Nil-key and non-string-key entries are skipped; the openapi entry is kept.
	m := &parser.MapNode{Entries: []parser.MapEntry{
		{Key: nil, Value: &parser.ScalarNode{Value: "x"}},
		{Key: &parser.ScalarNode{Value: 42}, Value: &parser.ScalarNode{Value: "x"}},
		{Key: &parser.ScalarNode{Value: "openapi"}, Value: &parser.ScalarNode{Value: "3.0.0"}},
	}}
	cfg, root, diags = extractConfig(m)
	if cfg != "" || len(diags) != 0 {
		t.Errorf("no config key = (%q, %d diags)", cfg, len(diags))
	}
	// The nil-key and non-string-key entries are dropped; only the openapi key
	// survives.
	kept := root.(*parser.MapNode).Entries
	if len(kept) != 1 || kept[0].Key.Value != "openapi" {
		t.Errorf("expected only the openapi entry kept, got %+v", kept)
	}
}

// TestBuildDetectedSummary_NilSpec drives the spec == nil guard of
// buildDetectedSummary.
func TestBuildDetectedSummary_NilSpec(t *testing.T) {
	ds := buildDetectedSummary(nil, nil, nil)
	if ds.Version != "" || ds.Paths != 0 {
		t.Errorf("nil spec = %+v", ds)
	}
}

// TestBuildDetectedSummary_PolymorphismStrategy drives the explicit
// cfg.Polymorphism.Strategy branch of buildDetectedSummary.
func TestBuildDetectedSummary_PolymorphismStrategy(t *testing.T) {
	spec := &parser.Spec{OpenAPI: "3.0.1", Info: &parser.Info{Title: "T", Version: "1"}, Paths: map[string]*parser.PathItem{}}
	cfg := &config.Config{Polymorphism: &config.PolymorphismConfig{Strategy: "custom"}}
	ds := buildDetectedSummary(spec, cfg, nil)
	if ds.PolymorphismStrategy != "custom" {
		t.Errorf("strategy = %q, want custom", ds.PolymorphismStrategy)
	}
}

// TestCountOperations_Webhooks drives the webhooks loop and the nil-path-item
// guard of countOperations.
func TestCountOperations_Webhooks(t *testing.T) {
	spec := &parser.Spec{
		Paths: map[string]*parser.PathItem{
			"/pets": {Get: &parser.Operation{OperationID: "listPets"}},
			"/nil":  nil,
		},
		Webhooks: map[string]*parser.PathItem{
			"hook": {Post: &parser.Operation{OperationID: "onEvent"}},
			"nil":  nil,
		},
	}
	if got := countOperations(spec); got != 2 {
		t.Errorf("count = %d, want 2", got)
	}
}

// TestAnalyzeSchemas drives the nil-schema, seen-guard, Items-as-schema, and
// Not branches of analyzeSchema.
func TestAnalyzeSchemas(t *testing.T) {
	shared := &parser.Schema{Type: "string", ReadOnly: true}
	spec := &parser.Spec{Components: &parser.Components{Schemas: map[string]*parser.Schema{
		"nil": nil,
		"A": {
			Type: "object",
			Properties: map[string]*parser.Schema{
				"shared": shared,
				"items":  {Type: "array", Items: &parser.Schema{Type: "integer", WriteOnly: true}},
			},
			AllOf: []*parser.Schema{shared}, // shared → seen guard
			Not:   &parser.Schema{Type: "string", Nullable: true},
		},
	}}}
	stats := analyzeSchemas(spec)
	if stats.readOnly != 1 {
		t.Errorf("readOnly = %d, want 1 (shared counted once)", stats.readOnly)
	}
	if stats.writeOnly != 1 {
		t.Errorf("writeOnly = %d, want 1", stats.writeOnly)
	}
	if stats.nullable != 1 {
		t.Errorf("nullable = %d, want 1", stats.nullable)
	}
}

// TestSuggestPagination_NilSpec drives the nil-spec and nil-Paths guards of
// suggestPagination.
func TestSuggestPagination_NilSpec(t *testing.T) {
	if got := suggestPagination(nil); got != nil {
		t.Errorf("nil spec = %+v, want nil", got)
	}
	if got := suggestPagination(&parser.Spec{}); got != nil {
		t.Errorf("nil paths = %+v, want nil", got)
	}
}

// TestSuggestPagination drives the offset-param, cursor-param, cursor-only, and
// offset-without-perPage branches.
func TestSuggestPagination(t *testing.T) {
	// offset param + limit param → offset style with both.
	spec := &parser.Spec{Paths: map[string]*parser.PathItem{
		"/widgets": {Get: &parser.Operation{Parameters: []parser.Parameter{
			{Name: "offset", In: "query"},
			{Name: "limit", In: "query"},
		}}},
	}}
	pg := suggestPagination(spec)
	if pg == nil || pg.Style != "offset" || pg.PageParam != "offset" || pg.PerPageParam != "limit" {
		t.Errorf("offset pagination = %+v", pg)
	}
	// cursor param only → cursor style.
	spec2 := &parser.Spec{Paths: map[string]*parser.PathItem{
		"/widgets": {Get: &parser.Operation{Parameters: []parser.Parameter{
			{Name: "cursor", In: "query"},
		}}},
	}}
	pg2 := suggestPagination(spec2)
	if pg2 == nil || pg2.Style != "cursor" || pg2.CursorField != "cursor" {
		t.Errorf("cursor pagination = %+v", pg2)
	}
	// offset param without perPage → offset style with page only.
	spec3 := &parser.Spec{Paths: map[string]*parser.PathItem{
		"/widgets": {Get: &parser.Operation{Parameters: []parser.Parameter{
			{Name: "page", In: "query"},
		}}},
	}}
	pg3 := suggestPagination(spec3)
	if pg3 == nil || pg3.Style != "offset" || pg3.PageParam != "page" || pg3.PerPageParam != "" {
		t.Errorf("offset-only pagination = %+v", pg3)
	}
	// No pagination params → nil.
	if got := suggestPagination(&parser.Spec{Paths: map[string]*parser.PathItem{"/widgets": {Get: &parser.Operation{}}}}); got != nil {
		t.Errorf("no pagination = %+v, want nil", got)
	}
}
