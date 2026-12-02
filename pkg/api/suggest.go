package api

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/parser"
	"github.com/signalbreak-labs/eidos/pkg/pipeline"
)

// suggestConfig returns the starter generator.yaml for a built spec. It is the
// same one the CLI and the MCP server write, plus a pagination section when the
// spec has parameters that look like pagination. That section is a guess from
// parameter names. It is worth showing here, but not worth putting in a file
// that may be used without review.
func suggestConfig(spec *parser.Spec, preview *ir.ProviderIR) (string, error) {
	cfg, err := pipeline.StarterConfigFromIR(preview)
	if err != nil {
		return "", err
	}
	if cfg.Pagination == nil {
		cfg.Pagination = suggestPagination(spec)
	}
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return "", fmt.Errorf("marshal suggested config: %w", err)
	}
	return string(data), nil
}

// paginationHint captures a detected pagination style and its parameters.
type paginationHint struct {
	style        string
	pageParam    string
	perPageParam string
	cursorField  string
}

// suggestPagination inspects collection operations for common pagination
// parameter names and returns a starter PaginationConfig when a clear pattern
// is detected.
func suggestPagination(spec *parser.Spec) *config.PaginationConfig {
	if spec == nil || spec.Paths == nil {
		return nil
	}

	hints := make(map[string]paginationHint)
	processPathItem := func(path string, pi *parser.PathItem) {
		if pi == nil || !isCollectionPath(path) {
			return
		}
		for _, op := range []*parser.Operation{pi.Get, pi.Post} {
			if op == nil || op.Parameters == nil {
				continue
			}
			for _, p := range op.Parameters {
				name := strings.ToLower(p.Name)
				switch name {
				case "page", "pagenumber", "page_number":
					h := hints["offset"]
					h.style = "offset"
					h.pageParam = p.Name
					hints["offset"] = h
				case "limit", "perpage", "per_page", "pagesize", "page_size":
					h := hints["offset"]
					h.style = "offset"
					h.perPageParam = p.Name
					hints["offset"] = h
				case "offset":
					h := hints["offset"]
					h.style = "offset"
					h.pageParam = p.Name
					hints["offset"] = h
				case "cursor", "after", "nextcursor", "next_cursor":
					h := hints["cursor"]
					h.style = "cursor"
					h.cursorField = p.Name
					hints["cursor"] = h
				}
			}
		}
	}
	for _, path := range pipeline.SortedKeys(spec.Paths) {
		processPathItem(path, spec.Paths[path])
	}

	// Prefer offset pagination when both page and limit-like params are found.
	if h, ok := hints["offset"]; ok && h.perPageParam != "" {
		return &config.PaginationConfig{
			Style:        h.style,
			PageParam:    h.pageParam,
			PerPageParam: h.perPageParam,
		}
	}
	if h, ok := hints["cursor"]; ok {
		return &config.PaginationConfig{
			Style:       h.style,
			CursorField: h.cursorField,
		}
	}
	if h, ok := hints["offset"]; ok {
		return &config.PaginationConfig{
			Style:     h.style,
			PageParam: h.pageParam,
		}
	}
	return nil
}

// isCollectionPath reports whether path addresses a collection rather than a
// single item. Item paths contain a path parameter (e.g. /pets/{id}).
func isCollectionPath(path string) bool {
	return !pipeline.IsItemPath(path)
}
