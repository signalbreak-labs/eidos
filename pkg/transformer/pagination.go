package transformer

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// PaginationFromConfig converts a generator.yaml pagination section. It returns
// nil for nil.
func PaginationFromConfig(c *config.PaginationConfig) *ir.PaginationIR {
	if c == nil {
		return nil
	}
	return &ir.PaginationIR{
		Style:            c.Style,
		PageParam:        c.PageParam,
		PageStart:        c.PageStart,
		PageUnit:         c.PageUnit,
		PerPageParam:     c.PerPageParam,
		PageSize:         c.PageSize,
		TotalCountHeader: c.TotalCountHeader,
		NextLinkHeader:   c.NextLinkHeader,
		CursorField:      c.CursorField,
		CursorParam:      c.CursorParam,
	}
}

// DetectedPagination is what the description of a list operation says about its
// pages.
type DetectedPagination struct {
	// Pagination holds the settings the description states, or is nil when it
	// states none. Explicit is set when they come from x-pagination.
	Pagination *ir.PaginationIR
	Explicit   bool
	// Hint names a query parameter that suggests that the operation is
	// paginated, when the description does not say how. A page parameter, for
	// example, can start at 0 or 1, and an API may reject pages past the last.
	// Guessing wrong would lose items or break reads that work today.
	Hint string
}

// DetectPagination reports what op says about its pages. It looks at:
//
//  1. the x-pagination extension: a style, or an object with a style and other
//     generator.yaml pagination settings;
//  2. a Link response header, which means link_header pagination;
//  3. a cursor in the response (such as next_cursor) together with a query
//     parameter to send it in (such as cursor), which means cursor pagination;
//  4. the names of the query parameters, which only give a hint.
func DetectPagination(op Operation, diags *diagnostics.Diagnostics) DetectedPagination {
	if value, ok := op.Extensions["x-pagination"]; ok {
		return DetectedPagination{Pagination: paginationFromExtension(value, op, diags), Explicit: true}
	}
	if declaresResponseHeader(op, "Link") {
		return DetectedPagination{Pagination: &ir.PaginationIR{Style: ir.PaginationStyleLinkHeader}}
	}
	if field, param := responseCursorField(op), pageParam(op, isCursorParam); field != "" && param != "" {
		return DetectedPagination{Pagination: &ir.PaginationIR{
			Style:       ir.PaginationStyleCursor,
			CursorField: field,
			CursorParam: param,
		}}
	}
	if param := pageParam(op, isCursorParam); param != "" {
		return DetectedPagination{Hint: param}
	}
	return DetectedPagination{Hint: pageParam(op, isOffsetParam)}
}

// ResolvePagination returns the complete pagination settings of op, given the
// ones configured in generator.yaml (or nil) and the ones detected in its
// description. It returns nil when neither says how op is paginated.
//
// Configured settings win over detected ones, except that detected settings of
// another style are ignored altogether. Whatever is still missing for the style
// is taken from the parameters and response op declares, then from defaults.
func ResolvePagination(op Operation, configured, detected *ir.PaginationIR) *ir.PaginationIR {
	p := OverlayPagination(detected, configured)
	if p == nil || p.Style == "" {
		return nil
	}
	switch p.Style {
	case ir.PaginationStyleOffset:
		resolveOffset(op, p)
	case ir.PaginationStyleCursor:
		resolveCursor(op, p)
	case ir.PaginationStyleLinkHeader:
		// The setting is the relation to look for, but its name also suggests
		// the name of the header, which is always Link.
		if p.NextLinkHeader == "" || strings.EqualFold(p.NextLinkHeader, "Link") {
			p.NextLinkHeader = "next"
		}
	}
	return p
}

func resolveOffset(op Operation, p *ir.PaginationIR) {
	p.PageParam = firstNonEmpty(p.PageParam, pageParam(op, isOffsetParam), "page")
	start := 1
	if p.PageUnit == "" {
		p.PageUnit = ir.PageUnitPage
		if isItemOffsetParam(p.PageParam) {
			p.PageUnit = ir.PageUnitItem
		}
	}
	if p.PageUnit == ir.PageUnitItem {
		start = 0
	}
	declared := queryParam(op, p.PageParam)
	p.PageParamGuessed = declared == nil
	if declared != nil {
		if n, err := strconv.Atoi(fmt.Sprint(declared.Default)); err == nil && n >= 0 {
			start = n
		}
	}
	if p.PageStart == nil {
		p.PageStart = &start
	}
}

func resolveCursor(op Operation, p *ir.PaginationIR) {
	p.CursorField = firstNonEmpty(p.CursorField, responseCursorField(op), "cursor")
	if p.CursorParam != "" {
		return
	}
	p.CursorParam = p.CursorField[strings.LastIndexByte(p.CursorField, '.')+1:]
	if queryParam(op, p.CursorParam) == nil {
		p.CursorParam = firstNonEmpty(pageParam(op, isCursorParam), p.CursorParam)
	}
}

// OverlayPagination returns base with the settings of top that are set. When
// top has another style than base it returns top, because most settings only
// make sense for one style. Either can be nil; the result is always a copy.
func OverlayPagination(base, top *ir.PaginationIR) *ir.PaginationIR {
	if top == nil {
		base, top = nil, base
	}
	if top == nil {
		return nil
	}
	if base == nil || (top.Style != "" && base.Style != "" && top.Style != base.Style) {
		out := *top
		return &out
	}
	out := *base
	for _, s := range []struct {
		dst *string
		src string
	}{
		{&out.Style, top.Style},
		{&out.PageParam, top.PageParam},
		{&out.PageUnit, top.PageUnit},
		{&out.PerPageParam, top.PerPageParam},
		{&out.TotalCountHeader, top.TotalCountHeader},
		{&out.NextLinkHeader, top.NextLinkHeader},
		{&out.CursorField, top.CursorField},
		{&out.CursorParam, top.CursorParam},
	} {
		if s.src != "" {
			*s.dst = s.src
		}
	}
	if top.PageStart != nil {
		out.PageStart = top.PageStart
	}
	if top.PageSize != 0 {
		out.PageSize = top.PageSize
	}
	return &out
}

// PaginatedItemsField returns the response property that holds op's items when
// op is paginated as p says but its response was not recognized as a list, such
// as {"items": [...], "next_cursor": "..."}. It returns "" unless the response
// has a single array, next to nothing but scalars and page metadata, and op
// declares what p needs to find the next page: an object with an array is
// usually not a list.
func PaginatedItemsField(op Operation, p *ir.PaginationIR) string {
	s := op.ResponseSchema
	if p == nil || s == nil || op.ResponseEnvelope != "" || !strings.EqualFold(s.Type, "object") ||
		strings.HasSuffix(strings.TrimSuffix(op.Path, "/"), "}") {
		return ""
	}
	switch p.Style {
	case ir.PaginationStyleOffset:
		if queryParam(op, p.PageParam) == nil {
			return ""
		}
	case ir.PaginationStyleCursor:
		if !hasField(*s, p.CursorField) {
			return ""
		}
	case ir.PaginationStyleLinkHeader:
		if !declaresResponseHeader(op, "Link") {
			return ""
		}
	default:
		return ""
	}
	items := ""
	for name, property := range s.Properties {
		switch {
		case strings.EqualFold(property.Type, "array"):
			if items != "" {
				return ""
			}
			items = name
		case strings.EqualFold(property.Type, "object") && !isPageMetadata(name):
			return ""
		}
	}
	return items
}

// paginationFromExtension converts the value of an x-pagination extension. A
// value it cannot use is reported and means that op is not paginated: the
// description says something about its pages, so guessing would be worse.
func paginationFromExtension(value any, op Operation, diags *diagnostics.Diagnostics) *ir.PaginationIR {
	none := &ir.PaginationIR{Style: ir.PaginationStyleNone}
	settings, isObject := value.(map[string]any)
	if !isObject {
		settings = map[string]any{"style": value}
	}
	invalid := func(key string) {
		if diags != nil {
			*diags = append(*diags, diagnostics.Diagnostic{
				Severity: diagnostics.Warning,
				Summary:  "x-pagination is not valid",
				Detail: fmt.Sprintf(
					"%s %s: x-pagination must be offset, cursor, link_header or none, or an object with one of these as its style "+
						"and the settings of generator.yaml's pagination section; %s is not valid (%v). Only the first page is read.",
					op.Method, op.Path, key, settings[key]),
			})
		}
	}
	p := &ir.PaginationIR{}
	text := map[string]*string{
		"style":              &p.Style,
		"page_param":         &p.PageParam,
		"page_unit":          &p.PageUnit,
		"per_page_param":     &p.PerPageParam,
		"total_count_header": &p.TotalCountHeader,
		"next_link_header":   &p.NextLinkHeader,
		"cursor_field":       &p.CursorField,
		"cursor_param":       &p.CursorParam,
	}
	for _, key := range sortedKeys(settings) {
		field, isText := text[key]
		number, numberErr := strconv.Atoi(fmt.Sprint(settings[key]))
		switch {
		case isText:
			s, ok := settings[key].(string)
			if !ok {
				invalid(key)
				return none
			}
			*field = strings.TrimSpace(s)
		case key == "page_start" && numberErr == nil && number >= 0:
			p.PageStart = &number
		case key == "page_size" && numberErr == nil && number >= 0:
			p.PageSize = number
		default:
			invalid(key)
			return none
		}
	}
	if p.Style = normalizePaginationStyle(p.Style); p.Style == "" {
		invalid("style")
		return none
	}
	if p.PageUnit != "" && p.PageUnit != ir.PageUnitPage && p.PageUnit != ir.PageUnitItem {
		invalid("page_unit")
		return none
	}
	return p
}

// normalizePaginationStyle returns the canonical name of a pagination style, or
// "" when it is not known.
func normalizePaginationStyle(s string) string {
	switch strings.ToLower(s) {
	case "offset", "page":
		return ir.PaginationStyleOffset
	case "cursor":
		return ir.PaginationStyleCursor
	case "link_header", "link":
		return ir.PaginationStyleLinkHeader
	case "none":
		return ir.PaginationStyleNone
	}
	return ""
}

// pageParam returns the name of op's first query parameter that matches.
func pageParam(op Operation, matches func(string) bool) string {
	for _, p := range op.Parameters {
		if strings.EqualFold(p.In, "query") && matches(p.Name) {
			return p.Name
		}
	}
	return ""
}

func queryParam(op Operation, name string) *Parameter {
	for i := range op.Parameters {
		if strings.EqualFold(op.Parameters[i].In, "query") && op.Parameters[i].Name == name {
			return &op.Parameters[i]
		}
	}
	return nil
}

func declaresResponseHeader(op Operation, name string) bool {
	for _, header := range op.ResponseHeaders {
		if strings.EqualFold(header, name) {
			return true
		}
	}
	return false
}

// SelectsPage reports whether a query parameter's name says that it selects a
// page, with a page number, an item offset or a cursor.
func SelectsPage(name string) bool { return isCursorParam(name) || isOffsetParam(name) }

// isCursorParam reports whether a query parameter's name says that it takes a
// cursor. The whole name must match or its first word: "after_id" is a cursor,
// the filter "updated_after" is not.
func isCursorParam(name string) bool {
	switch foldName(name) {
	case "pagetoken", "nextpagetoken", "nexttoken", "nextcursor", "pagecursor", "continuationtoken", "marker":
		return true
	}
	return startsWithWord(name, "cursor") || startsWithWord(name, "after")
}

// isOffsetParam reports whether a query parameter's name says that it takes a
// page number or an item offset.
func isOffsetParam(name string) bool {
	switch foldName(name) {
	case "pagesize", "pagelimit":
		return false
	}
	return !isCursorParam(name) && (startsWithWord(name, "page") || isItemOffsetParam(name))
}

// isItemOffsetParam reports whether an offset parameter counts items, not pages.
func isItemOffsetParam(name string) bool {
	switch foldName(name) {
	case "start", "startindex", "startat":
		return true
	}
	return startsWithWord(name, "offset") || startsWithWord(name, "skip")
}

// startsWithWord reports whether the first word of a snake_case or camelCase
// name is word. Matching ignores case except to find where a word ends.
func startsWithWord(name, word string) bool {
	if len(name) < len(word) || !strings.EqualFold(name[:len(word)], word) {
		return false
	}
	next, _ := utf8.DecodeRuneInString(name[len(word):])
	return len(name) == len(word) || next == '_' || next == '-' || unicode.IsUpper(next)
}

// foldName returns name in lower case without its word separators.
func foldName(name string) string {
	return strings.ToLower(strings.NewReplacer("_", "", "-", "").Replace(name))
}

// responseCursorField returns the path of the property in op's response that
// holds the next page's cursor, or "" when none is declared.
func responseCursorField(op Operation) string {
	s := op.EnvelopedResponseSchema
	if s == nil {
		s = op.ResponseSchema
	}
	if s == nil {
		return ""
	}
	for _, name := range sortedKeys(s.Properties) {
		if isCursorField(name) {
			return name
		}
	}
	for _, name := range sortedKeys(s.Properties) {
		if !isPageMetadata(name) {
			continue
		}
		for _, inner := range sortedKeys(s.Properties[name].Properties) {
			if isCursorField(inner) {
				return name + "." + inner
			}
		}
	}
	return ""
}

func isCursorField(name string) bool {
	switch foldName(name) {
	case "nextcursor", "nextpagetoken", "nexttoken", "continuationtoken", "nextmarker", "endcursor":
		return true
	}
	return false
}

// isPageMetadata reports whether a response property is one that APIs use for
// information about the page rather than for its items.
func isPageMetadata(name string) bool {
	switch foldName(name) {
	case "meta", "metadata", "responsemetadata", "pagination", "paging", "page", "pageinfo", "links", "context", "cursors":
		return true
	}
	return false
}

// hasField reports whether s declares the property at the dotted path.
func hasField(s SchemaSpec, path string) bool {
	if _, ok := s.Properties[path]; ok {
		return true
	}
	name, rest, nested := strings.Cut(path, ".")
	inner, ok := s.Properties[name]
	return nested && ok && hasField(inner, rest)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
