package ir

// PaginationIR captures pagination strategy metadata for list endpoints.
//
// Style holds one of the PaginationStyle* canonical string constants defined
// below. It is a raw string (rather than a typed enum) so the IR stays a pure
// data layer with no cross-package type dependency; the transformer
// (pkg/transformer/datasource.go) and generator (pkg/generator/client.go) each
// define their own typed enums whose values reference these constants so the
// three vocabularies cannot drift (previously each package hard-coded its
// own "offset"/"cursor"/"link_header"/"none" literals with no shared source of
// truth).
type PaginationIR struct {
	Style string `json:"style,omitempty"`
	// PageParam is the query parameter that selects the page (offset style).
	PageParam string `json:"page_param,omitempty"`
	// PageStart is PageParam's value for the first page. Nil means 1, or 0 when
	// PageUnit is PageUnitItem.
	PageStart *int `json:"page_start,omitempty"`
	// PageUnit says what PageParam counts: pages (PageUnitPage, the default)
	// or the items to skip (PageUnitItem).
	PageUnit string `json:"page_unit,omitempty"`
	// PageParamGuessed is set when the operation does not declare PageParam,
	// so the API may well ignore it.
	PageParamGuessed bool `json:"page_param_guessed,omitempty"`
	// PerPageParam is the query parameter for the page size. It is sent with
	// PageSize when that is set.
	PerPageParam     string `json:"per_page_param,omitempty"`
	PageSize         int    `json:"page_size,omitempty"`
	TotalCountHeader string `json:"total_count_header,omitempty"`
	// NextLinkHeader is the relation (rel) of the link to the next page in the
	// Link response header.
	NextLinkHeader string `json:"next_link_header,omitempty"`
	// CursorField is the response property with the next page's cursor
	// (dotted when nested), CursorParam the query parameter it is sent in.
	CursorField string `json:"cursor_field,omitempty"`
	CursorParam string `json:"cursor_param,omitempty"`
}

// Values of PaginationIR.PageUnit.
const (
	PageUnitPage = "page"
	PageUnitItem = "item"
)

// PaginationStyle* are the canonical string values for pagination strategies,
// shared by PaginationIR.Style and by the typed enums in the transformer and generator.
// They are untyped string constants so each package can adopt them into its
// own typed enum without import cycles.
const (
	// PaginationStyleOffset requests pages using offset/limit or
	// page/per_page parameters.
	PaginationStyleOffset = "offset"
	// PaginationStyleCursor requests pages using a cursor token.
	PaginationStyleCursor = "cursor"
	// PaginationStyleLinkHeader follows RFC 5988 Link headers to retrieve the
	// next page.
	PaginationStyleLinkHeader = "link_header"
	// PaginationStyleNone disables pagination helpers.
	PaginationStyleNone = "none"
)
