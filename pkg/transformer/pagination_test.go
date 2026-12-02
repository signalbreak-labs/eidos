package transformer

import (
	"reflect"
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// query returns query parameters with the given names.
func query(names ...string) []Parameter {
	params := make([]Parameter, 0, len(names))
	for _, name := range names {
		params = append(params, Parameter{Name: name, In: "query"})
	}
	return params
}

func object(properties map[string]SchemaSpec) SchemaSpec {
	return SchemaSpec{Type: "object", Properties: properties}
}

func TestDetectPagination(t *testing.T) {
	withCursor := object(map[string]SchemaSpec{"items": {Type: "array"}, "nextPageToken": {Type: "string"}})
	nestedCursor := object(map[string]SchemaSpec{
		"data": {Type: "array"},
		"meta": object(map[string]SchemaSpec{"next_cursor": {Type: "string"}}),
	})
	extension := func(value any) Operation {
		return Operation{Method: MethodGet, Path: "/pets", Parameters: query("page"), Extensions: map[string]any{"x-pagination": value}}
	}
	three := 3
	none := &ir.PaginationIR{Style: ir.PaginationStyleNone}
	tests := []struct {
		name     string
		op       Operation
		want     *ir.PaginationIR
		explicit bool
		hint     string
		warn     bool
	}{
		{name: "nothing", op: Operation{Parameters: query("status")}},
		{name: "extension style", op: extension("offset"), explicit: true, want: &ir.PaginationIR{Style: ir.PaginationStyleOffset}},
		{name: "extension alias", op: extension("Link"), explicit: true, want: &ir.PaginationIR{Style: ir.PaginationStyleLinkHeader}},
		{name: "extension none", op: extension("none"), explicit: true, want: none},
		{
			name:     "extension object",
			op:       extension(map[string]any{"style": "offset", "page_param": "p", "page_start": float64(3), "page_size": 50, "page_unit": "item"}),
			explicit: true,
			want:     &ir.PaginationIR{Style: ir.PaginationStyleOffset, PageParam: "p", PageStart: &three, PageSize: 50, PageUnit: ir.PageUnitItem},
		},
		{name: "extension unknown style", op: extension("rocket"), explicit: true, want: none, warn: true},
		{name: "extension without style", op: extension(map[string]any{"page_param": "p"}), explicit: true, want: none, warn: true},
		{name: "extension unknown key", op: extension(map[string]any{"style": "offset", "pages": 3}), explicit: true, want: none, warn: true},
		{name: "extension wrong type", op: extension([]any{"offset"}), explicit: true, want: none, warn: true},
		{
			name: "Link header in any case wins over parameters",
			op:   Operation{Parameters: query("page"), ResponseHeaders: []string{"X-Total", "link"}},
			want: &ir.PaginationIR{Style: ir.PaginationStyleLinkHeader},
		},
		{
			name: "cursor in response and request",
			op:   Operation{Parameters: query("page_size", "pageToken"), ResponseSchema: &withCursor},
			want: &ir.PaginationIR{Style: ir.PaginationStyleCursor, CursorField: "nextPageToken", CursorParam: "pageToken"},
		},
		{
			name: "cursor next to an unwrapped envelope",
			op:   Operation{Parameters: query("cursor"), ResponseSchema: &SchemaSpec{Type: "array"}, EnvelopedResponseSchema: &nestedCursor},
			want: &ir.PaginationIR{Style: ir.PaginationStyleCursor, CursorField: "meta.next_cursor", CursorParam: "cursor"},
		},
		{name: "cursor only in response", op: Operation{Parameters: query("status"), ResponseSchema: &withCursor}},
		{name: "cursor only in request", op: Operation{Parameters: query("page", "cursor")}, hint: "cursor"},
		{name: "page", op: Operation{Parameters: query("limit", "page")}, hint: "page"},
		{name: "query in any case", op: Operation{Parameters: []Parameter{{Name: "offset", In: "Query"}}}, hint: "offset"},
		{name: "path parameter", op: Operation{Parameters: []Parameter{{Name: "page", In: "path"}}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var diags diagnostics.Diagnostics
			got := DetectPagination(tc.op, &diags)
			if want := (DetectedPagination{Pagination: tc.want, Explicit: tc.explicit, Hint: tc.hint}); !reflect.DeepEqual(got, want) {
				t.Errorf("got %+v (%+v), want %+v (%+v)", got, got.Pagination, want, want.Pagination)
			}
			if warned := len(diags) == 1 && strings.Contains(diags[0].Detail, "GET /pets"); warned != tc.warn {
				t.Errorf("diagnostics = %v, want a warning = %v", diags, tc.warn)
			}
		})
	}
}

func TestPaginationParameterNames(t *testing.T) {
	for name, want := range map[string]string{
		"page": "page", "pageNumber": "page", "page_number": "page", "Page-Index": "page",
		"offset": "item", "offset_value": "item", "skip": "item", "start": "item", "startIndex": "item", "start_at": "item",
		"cursor": "cursor", "after": "cursor", "after_id": "cursor", "afterId": "cursor", "pageToken": "cursor",
		"page_token": "cursor", "next_token": "cursor", "continuationToken": "cursor", "marker": "cursor",
		"page_size": "", "pageSize": "", "per_page": "", "limit": "", "pager": "", "start_date": "", "startTime": "",
		"afternoon": "", "safe_after": "", "updated_after": "", "homepage": "", "offsets": "",
	} {
		got := ""
		switch {
		case isCursorParam(name):
			got = "cursor"
		case isItemOffsetParam(name):
			got = "item"
		case isOffsetParam(name):
			got = "page"
		}
		if got != want {
			t.Errorf("%s is classified as %q, want %q", name, got, want)
		}
		if isOffsetParam(name) != (want == "page" || want == "item") {
			t.Errorf("isOffsetParam(%s) = %v", name, !isOffsetParam(name))
		}
	}
}

func TestResolvePagination(t *testing.T) {
	zero, one, two := 0, 1, 2
	offset := ir.PaginationStyleOffset
	cursor := ir.PaginationStyleCursor
	withCursor := object(map[string]SchemaSpec{"next_cursor": {Type: "string"}})
	tests := []struct {
		name       string
		op         Operation
		configured *ir.PaginationIR
		detected   *ir.PaginationIR
		want       *ir.PaginationIR
	}{
		{name: "nothing"},
		{name: "settings without a style", configured: &ir.PaginationIR{PageParam: "p"}},
		{
			name:       "undeclared page parameter",
			configured: &ir.PaginationIR{Style: offset},
			want:       &ir.PaginationIR{Style: offset, PageParam: "page", PageUnit: ir.PageUnitPage, PageStart: &one, PageParamGuessed: true},
		},
		{
			name:       "declared item offset",
			op:         Operation{Parameters: query("limit", "offset")},
			configured: &ir.PaginationIR{Style: offset, PerPageParam: "limit"},
			want:       &ir.PaginationIR{Style: offset, PageParam: "offset", PageUnit: ir.PageUnitItem, PageStart: &zero, PerPageParam: "limit"},
		},
		{
			name:       "declared default is the first page",
			op:         Operation{Parameters: []Parameter{{Name: "page", In: "query", Default: 0}}},
			configured: &ir.PaginationIR{Style: offset},
			want:       &ir.PaginationIR{Style: offset, PageParam: "page", PageUnit: ir.PageUnitPage, PageStart: &zero},
		},
		{
			name:       "configured settings win",
			op:         Operation{Parameters: []Parameter{{Name: "skip", In: "query", Default: 0}}},
			configured: &ir.PaginationIR{Style: offset, PageParam: "skip", PageUnit: ir.PageUnitPage, PageStart: &two},
			want:       &ir.PaginationIR{Style: offset, PageParam: "skip", PageUnit: ir.PageUnitPage, PageStart: &two},
		},
		{
			name:       "cursor is read from one name and sent as another",
			op:         Operation{Parameters: query("cursor"), ResponseSchema: &withCursor},
			configured: &ir.PaginationIR{Style: cursor},
			want:       &ir.PaginationIR{Style: cursor, CursorField: "next_cursor", CursorParam: "cursor"},
		},
		{
			name:       "declared parameter with the name of the field",
			op:         Operation{Parameters: query("cursor", "next")},
			configured: &ir.PaginationIR{Style: cursor, CursorField: "meta.next"},
			want:       &ir.PaginationIR{Style: cursor, CursorField: "meta.next", CursorParam: "next"},
		},
		{
			name:       "configuration refines the detected style",
			configured: &ir.PaginationIR{NextLinkHeader: "forward", PerPageParam: "n", PageSize: 5},
			detected:   &ir.PaginationIR{Style: ir.PaginationStyleLinkHeader},
			want:       &ir.PaginationIR{Style: ir.PaginationStyleLinkHeader, NextLinkHeader: "forward", PerPageParam: "n", PageSize: 5},
		},
		{
			name:       "header name instead of relation",
			configured: &ir.PaginationIR{Style: ir.PaginationStyleLinkHeader, NextLinkHeader: "Link"},
			want:       &ir.PaginationIR{Style: ir.PaginationStyleLinkHeader, NextLinkHeader: "next"},
		},
		{
			name:       "configuration replaces another style",
			configured: &ir.PaginationIR{Style: ir.PaginationStyleNone},
			detected:   &ir.PaginationIR{Style: cursor, CursorField: "a", CursorParam: "b"},
			want:       &ir.PaginationIR{Style: ir.PaginationStyleNone},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ResolvePagination(tc.op, tc.configured, tc.detected); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got  %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

func TestPaginatedItemsField(t *testing.T) {
	page := func(extra map[string]SchemaSpec) *SchemaSpec {
		s := object(map[string]SchemaSpec{"items": {Type: "array"}, "next_cursor": {Type: "string"}, "total": {Type: "integer"}})
		for name, property := range extra {
			s.Properties[name] = property
		}
		return &s
	}
	cursor := &ir.PaginationIR{Style: ir.PaginationStyleCursor, CursorField: "next_cursor"}
	offset := &ir.PaginationIR{Style: ir.PaginationStyleOffset, PageParam: "page"}
	link := &ir.PaginationIR{Style: ir.PaginationStyleLinkHeader}
	tests := []struct {
		name string
		op   Operation
		p    *ir.PaginationIR
		want string
	}{
		{"cursor", Operation{Path: "/things", ResponseSchema: page(nil)}, cursor, "items"},
		{"undeclared cursor", Operation{Path: "/things", ResponseSchema: page(nil)}, &ir.PaginationIR{Style: ir.PaginationStyleCursor, CursorField: "other"}, ""},
		{"page metadata", Operation{Path: "/things", ResponseSchema: page(map[string]SchemaSpec{"paging": object(nil)})}, cursor, "items"},
		{"other object", Operation{Path: "/things", ResponseSchema: page(map[string]SchemaSpec{"owner": object(nil)})}, cursor, ""},
		{"two arrays", Operation{Path: "/things", ResponseSchema: page(map[string]SchemaSpec{"tags": {Type: "array"}})}, cursor, ""},
		{"item", Operation{Path: "/things/{id}", ResponseSchema: page(nil)}, cursor, ""},
		{"page parameter", Operation{Path: "/things", Parameters: query("page"), ResponseSchema: page(nil)}, offset, "items"},
		{"no page parameter", Operation{Path: "/things", ResponseSchema: page(nil)}, offset, ""},
		{"Link header", Operation{Path: "/things", ResponseHeaders: []string{"Link"}, ResponseSchema: page(nil)}, link, "items"},
		{"no Link header", Operation{Path: "/things", ResponseSchema: page(nil)}, link, ""},
		{"array", Operation{Path: "/things", ResponseSchema: &SchemaSpec{Type: "array"}}, cursor, ""},
		{"not paginated", Operation{Path: "/things", ResponseSchema: page(nil)}, nil, ""},
	}
	for _, tc := range tests {
		if got := PaginatedItemsField(tc.op, tc.p); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
