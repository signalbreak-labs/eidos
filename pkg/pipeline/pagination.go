package pipeline

import (
	"fmt"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/transformer"
)

// paginationFor returns how op is paginated, or nil when neither generator.yaml
// nor the spec says so. From the most to the least specific, the settings come
// from override (generator.yaml's settings for this operation), from
// x-pagination, from global (generator.yaml's pagination section) and from what
// was detected in op's description.
func paginationFor(op transformer.Operation, detected transformer.DetectedPagination, global, override *ir.PaginationIR) *ir.PaginationIR {
	fromSpec := detected.Pagination
	if detected.Explicit {
		global, fromSpec = transformer.OverlayPagination(global, fromSpec), nil
	}
	return transformer.ResolvePagination(op, transformer.OverlayPagination(global, override), fromSpec)
}

// unwrapPaginatedCollections makes lists of the collection reads whose response
// wraps the items in a page object, such as {"items": [...], "next_cursor":
// "..."}. Their data sources would otherwise expose that object and could only
// read one page. It only does so for an operation that generator.yaml or
// x-pagination says is paginated, because it changes the data source's schema.
func unwrapPaginatedCollections(pathOps map[string]map[transformer.HTTPMethod]transformer.Operation, cfg *config.Config) {
	var global *ir.PaginationIR
	if cfg != nil {
		global = transformer.PaginationFromConfig(cfg.Pagination)
	}
	for _, ops := range pathOps {
		op, ok := ops[transformer.MethodGet]
		if !ok {
			continue
		}
		detected := transformer.DetectPagination(op, nil)
		override := operationPaginationOverride(op, cfg)
		if !detected.Explicit && (global == nil || global.Style == "") && (override == nil || override.Style == "") {
			continue
		}
		field := transformer.PaginatedItemsField(op, paginationFor(op, detected, global, override))
		if field == "" {
			continue
		}
		full := op.ResponseSchema
		items := full.Properties[field]
		op.ResponseSchema, op.ResponseEnvelope, op.EnvelopedResponseSchema = &items, field, full
		ops[transformer.MethodGet] = op
	}
}

// operationPaginationOverride returns the pagination settings of the list
// resource override that names op, or nil.
func operationPaginationOverride(op transformer.Operation, cfg *config.Config) *ir.PaginationIR {
	if cfg == nil {
		return nil
	}
	var out *ir.PaginationIR
	for _, lo := range cfg.ListResourceOverrides {
		name := strings.TrimSpace(lo.Operation)
		mapping := ir.OperationMappingIR{Method: string(op.Method), PathTemplate: op.Path}
		if lo.Pagination != nil && name != "" && transformer.OverrideMatchesEntity(op.OperationID, mapping, name) {
			out = transformer.PaginationFromConfig(lo.Pagination)
		}
	}
	return out
}

// resolvePagination sets how every list data source and list resource reads
// its pages. A list resource's override also applies to the data source that
// reads the same operation. It reports the operations for which only the first
// page is read although they seem to have more.
func resolvePagination(preview *ir.ProviderIR, cfg *config.Config, pathOps map[string]map[transformer.HTTPMethod]transformer.Operation, diags *diagnostics.Diagnostics) {
	global := preview.ClientIR.Pagination
	overrides := make(map[string]*ir.PaginationIR)
	for _, lr := range preview.ListResources {
		if lr.PaginationOverride != nil {
			overrides[mappingKey(lr.ListMapping)] = lr.PaginationOverride
		}
	}
	r := paginationResolver{diags: diags, seen: make(map[string]*ir.PaginationIR)}
	resolve := func(mapping ir.OperationMappingIR, isList bool) *ir.PaginationIR {
		key := mappingKey(mapping)
		if p, done := r.seen[key]; done {
			return p
		}
		op := transformer.Operation{Method: transformer.HTTPMethod(mapping.Method), Path: mapping.PathTemplate}
		if known := lookupTransformerOp(pathOps, mapping.PathTemplate, mapping.Method); known != nil {
			op = *known
		}
		override := overrides[key]
		if override == nil {
			override = operationPaginationOverride(op, cfg)
		}
		return r.resolve(key, op, mapping.ResponseEnvelope, isList, global, override)
	}
	for i := range preview.DataSources {
		ds := &preview.DataSources[i]
		if p := resolve(ds.ReadMapping, ds.IsList); ds.IsList {
			ds.Pagination = p
		}
	}
	for i := range preview.ListResources {
		preview.ListResources[i].Pagination = resolve(preview.ListResources[i].ListMapping, true)
	}
	r.reportSinglePage()
}

func mappingKey(m ir.OperationMappingIR) string {
	return strings.ToUpper(m.Method) + " " + m.PathTemplate
}

// paginationResolver resolves the pagination of each operation once and
// collects the ones that are cut off after a page.
type paginationResolver struct {
	diags      *diagnostics.Diagnostics
	seen       map[string]*ir.PaginationIR
	singlePage []string
}

func (r *paginationResolver) resolve(key string, op transformer.Operation, envelope string, isList bool, global, override *ir.PaginationIR) *ir.PaginationIR {
	detected := transformer.DetectPagination(op, r.diags)
	p := paginationFor(op, detected, global, override)
	switch {
	case !isList:
		if transformer.PaginatedItemsField(op, p) != "" {
			r.singlePage = append(r.singlePage, key)
		}
		p = nil
	case p == nil && detected.Hint != "":
		r.singlePage = append(r.singlePage, fmt.Sprintf("%s (parameter %q)", key, detected.Hint))
	case p != nil && p.Style == ir.PaginationStyleCursor && envelope == "":
		*r.diags = append(*r.diags, diagnostics.Diagnostic{
			Severity: diagnostics.Warning,
			Summary:  "Cursor pagination needs a response object",
			Detail: fmt.Sprintf(
				"%s responds with a JSON array, which has no room for a cursor, so only its first page is read. "+
					"If it returns all of its items at once, set x-pagination: none on the operation (or pagination.style: none "+
					"in a list_resource_overrides entry for it) to hide this warning.", key),
		})
		p = &ir.PaginationIR{Style: ir.PaginationStyleNone}
	}
	r.seen[key] = p
	return p
}

// reportSinglePage reports the operations that seem to have more pages than the
// one that is read, in one warning.
func (r *paginationResolver) reportSinglePage() {
	const maxNamed = 20
	if len(r.singlePage) == 0 {
		return
	}
	named, more := r.singlePage, ""
	if len(named) > maxNamed {
		named, more = named[:maxNamed], fmt.Sprintf(" and %d more", len(named)-maxNamed)
	}
	*r.diags = append(*r.diags, diagnostics.Diagnostic{
		Severity: diagnostics.Warning,
		Summary:  "Only the first page of some lists is read",
		Detail: fmt.Sprintf(
			"These operations seem to be paginated, but the spec does not say how: %s%s. "+
				"Describe their pages in the pagination section of generator.yaml, or with x-pagination on the operations "+
				"(style none if they are not paginated).", strings.Join(named, "; "), more),
	})
}
