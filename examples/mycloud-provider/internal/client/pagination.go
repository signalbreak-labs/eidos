package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// PaginationStyle enumerates supported pagination strategies.
type PaginationStyle string

const (
	// PaginationStyleOffset selects pages with a page number or item offset.
	PaginationStyleOffset PaginationStyle = "offset"
	// PaginationStyleCursor requests pages using a cursor from the previous page.
	PaginationStyleCursor PaginationStyle = "cursor"
	// PaginationStyleLinkHeader follows RFC 8288 Link headers to the next page.
	PaginationStyleLinkHeader PaginationStyle = "link_header"
	// PaginationStyleNone reads a single page.
	PaginationStyleNone PaginationStyle = "none"
)

// Pagination says how to read the pages of one list operation. Only the fields
// of its style, and ItemsField, are used.
type Pagination struct {
	Style PaginationStyle
	// ItemsField is the property of a page that holds its items. It is empty
	// when a page is the JSON array of items itself.
	ItemsField string

	// PageParam is the query parameter that selects the page (offset style)
	// and PageStart its value for the first page. It is a page number, or with
	// CountItems the number of items to skip.
	PageParam  string
	PageStart  int
	CountItems bool
	// PageParamGuessed is set when the API description does not declare
	// PageParam for the operation. An API that then answers a second page with
	// the first one again does not paginate the operation; normally that is an
	// error.
	PageParamGuessed bool
	// TotalCountHeader is a response header with the total number of items.
	TotalCountHeader string

	// CursorField is the property of a page with the cursor of the next one.
	// It can be nested ("meta.next_cursor"), and its value can also be the
	// URL of the next page. CursorParam is the query parameter it is sent in.
	CursorField string
	CursorParam string

	// NextLinkRel is the relation of the Link to the next page.
	NextLinkRel string

	// PerPageParam asks for PageSize items per page unless the practitioner
	// asked for another number. It applies to every style.
	PerPageParam string
	PageSize     int
}

const (
	// maxPages bounds how many pages are read, so that a server that always
	// returns another page cannot keep that running forever.
	maxPages = 1000
	// maxListBytes bounds how much ListAllPages keeps in memory.
	maxListBytes = 256 << 20 // 256 MiB
)

// ListAllPages reads every page of a list operation and returns their bodies.
// It never returns an incomplete list. See ListPages for the parameters.
func (c *Client) ListAllPages(ctx context.Context, params url.Values, newRequest func(context.Context) (*http.Request, error), pagination Pagination) ([][]byte, error) {
	var pages [][]byte
	size := 0
	for body, err := range c.ListPages(ctx, params, newRequest, pagination) {
		if err != nil {
			return nil, err
		}
		if size += len(body); size > maxListBytes {
			return nil, fmt.Errorf("the list is larger than the limit of %d bytes", maxListBytes)
		}
		pages = append(pages, body)
	}
	return pages, nil
}

// ListPages returns the bodies of the pages of a list operation. It requests a
// page when the one before it has been used, so stopping early saves requests.
// An error is the last value. There also is one when ListPages cannot tell
// whether there is another page, so a list without an error is complete.
//
// newRequest builds the operation's request, with its credentials but without
// its query parameters, which are in params. A status other than 2xx is
// returned as an *APIError.
//
// The server chooses the URL of the next page when it uses Link headers (or
// puts URLs in cursors). Such a URL can be relative. It is followed only on the
// origin (scheme, host and port) of the API's base URL: following it elsewhere
// would send the credentials to, or put the items of, a server the practitioner
// did not configure. An http URL on an https API's host, which APIs behind a
// TLS proxy return by mistake, is requested with https.
func (c *Client) ListPages(ctx context.Context, params url.Values, newRequest func(context.Context) (*http.Request, error), pagination Pagination) iter.Seq2[[]byte, error] {
	return func(yield func([]byte, error) bool) {
		w, err := newPageWalker(params, pagination, c.baseURL)
		if err != nil {
			yield(nil, err)
			return
		}
		for n := 1; n <= maxPages; n++ {
			req, err := newRequest(ctx)
			if err != nil {
				yield(nil, err)
				return
			}
			w.apply(req)
			resp, body, err := c.fetchPage(req)
			if err != nil {
				yield(nil, err)
				return
			}
			if w.repeated(body) {
				if !w.PageParamGuessed {
					yield(nil, fmt.Errorf("the API returned the same page for %s=%s as for the page before it, so it seems to ignore the %[1]q parameter", w.PageParam, w.params.Get(w.PageParam)))
				}
				return
			}
			if !yield(body, nil) {
				return
			}
			more, err := w.advance(resp, body)
			if err != nil {
				yield(nil, fmt.Errorf("find the page after page %d: %w", n, err))
				return
			}
			if !more {
				return
			}
		}
		yield(nil, fmt.Errorf("pagination exceeded %d pages; the server keeps returning a next page", maxPages))
	}
}

// fetchPage sends req and reads the whole response.
func (c *Client) fetchPage(req *http.Request) (*http.Response, []byte, error) {
	resp, err := c.Do(req)
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		apiErr, err := NewAPIError(resp)
		if err != nil {
			return nil, nil, err
		}
		return nil, nil, apiErr
	}
	body, err := io.ReadAll(resp.Body)
	if closeErr := resp.Body.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, nil, err
	}
	return resp, body, nil
}

// pageWalker tracks where ListPages is.
type pageWalker struct {
	Pagination
	// base is the API's base URL. It is nil when that is not usable, in which
	// case newRequest has failed before it is needed.
	base *url.URL
	// params holds the next request's query parameters. When next is set it
	// is the next page's whole URL and params is not used.
	params url.Values
	next   *url.URL

	position int             // value of PageParam for the current page
	items    int             // items on the pages so far, plus any skipped ones
	previous json.RawMessage // items of the previous page
	visited  map[string]bool // cursors and URLs already followed
}

func newPageWalker(params url.Values, pagination Pagination, baseURL string) (*pageWalker, error) {
	w := &pageWalker{Pagination: pagination, params: url.Values{}, visited: map[string]bool{}}
	w.base, _ = parseBaseURL(baseURL)
	for name, values := range params {
		w.params[name] = append([]string(nil), values...)
	}
	if w.Style != PaginationStyleNone && w.PerPageParam != "" && w.PageSize > 0 && !w.params.Has(w.PerPageParam) {
		w.params.Set(w.PerPageParam, strconv.Itoa(w.PageSize))
	}
	if w.Style == PaginationStyleOffset {
		w.position = w.PageStart
		if w.params.Has(w.PageParam) {
			position, err := strconv.Atoi(w.params.Get(w.PageParam))
			if err != nil {
				return nil, fmt.Errorf("%s must be a whole number to read the pages after it", w.PageParam)
			}
			if position != w.PageStart {
				// The number of items on the skipped pages is not known.
				w.TotalCountHeader = ""
			}
			w.position = position
		}
		w.params.Set(w.PageParam, strconv.Itoa(w.position))
	}
	return w, nil
}

// apply points req, as built by newRequest, at the current page. Query
// parameters that are already on it, such as an API key, are kept, also when
// the server supplied the URL.
func (w *pageWalker) apply(req *http.Request) {
	own := req.URL.Query()
	if w.next == nil {
		for name, values := range w.params {
			own[name] = values
		}
		req.URL.RawQuery = own.Encode()
		return
	}
	next := *w.next
	next.User = req.URL.User
	query := next.Query()
	overlap := false
	for name := range own {
		overlap = overlap || query.Has(name)
	}
	switch {
	case len(own) == 0 || next.RawQuery == "":
		// Nothing to merge. Not re-encoding the query keeps it exactly as the
		// server wrote it.
		next.RawQuery += own.Encode()
	case !overlap:
		next.RawQuery += "&" + own.Encode()
	default:
		for name, values := range own {
			query[name] = values
		}
		next.RawQuery = query.Encode()
	}
	req.URL = &next
	req.Host = next.Host
}

// repeated reports whether an offset-style page has the same items as the one
// before it. advance reports pages it cannot decode.
func (w *pageWalker) repeated(body []byte) bool {
	if w.Style != PaginationStyleOffset {
		return false
	}
	items, err := w.rawItems(body)
	if err != nil {
		return false
	}
	same := w.previous != nil && bytes.Equal(w.previous, items)
	w.previous = items
	return same
}

// advance moves to the page after the given one and reports whether there is
// one.
func (w *pageWalker) advance(resp *http.Response, body []byte) (bool, error) {
	switch w.Style {
	case PaginationStyleOffset:
		return w.advanceOffset(resp, body)
	case PaginationStyleCursor:
		return w.advanceCursor(resp, body)
	case PaginationStyleLinkHeader:
		link := ExtractLinkHeader(strings.Join(resp.Header.Values("Link"), ", "), w.NextLinkRel)
		if link == "" {
			return false, nil
		}
		return w.follow(resp, link)
	default:
		return false, nil
	}
}

// advanceOffset moves to the next page number or item offset. Only an empty
// page or the total count ends the list: servers may return fewer items than
// asked for on any page, for example because they cap the page size.
func (w *pageWalker) advanceOffset(resp *http.Response, body []byte) (bool, error) {
	count, err := w.countItems(body)
	if err != nil || count == 0 {
		return false, err
	}
	w.items += count
	if w.TotalCountHeader != "" {
		if total, err := strconv.Atoi(resp.Header.Get(w.TotalCountHeader)); err == nil && w.items >= total {
			return false, nil
		}
	}
	if w.CountItems {
		w.position += count
	} else {
		w.position++
	}
	w.params.Set(w.PageParam, strconv.Itoa(w.position))
	return true, nil
}

// rawItems returns the JSON array of a page's items, or nil when the page has no
// ItemsField property.
func (w *pageWalker) rawItems(body []byte) (json.RawMessage, error) {
	if w.ItemsField == "" {
		return body, nil
	}
	var page map[string]json.RawMessage
	if err := json.Unmarshal(body, &page); err != nil {
		return nil, fmt.Errorf("decode page: %w", err)
	}
	return page[w.ItemsField], nil
}

// countItems returns the number of items on a page.
func (w *pageWalker) countItems(body []byte) (int, error) {
	raw, err := w.rawItems(body)
	if err != nil || raw == nil {
		return 0, err
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return 0, fmt.Errorf("decode the items of the page: %w", err)
	}
	return len(items), nil
}

func (w *pageWalker) advanceCursor(resp *http.Response, body []byte) (bool, error) {
	cursor, err := w.cursor(body)
	if err != nil || cursor == "" {
		return false, err
	}
	if strings.HasPrefix(cursor, "http://") || strings.HasPrefix(cursor, "https://") {
		return w.follow(resp, cursor)
	}
	if cursor == w.params.Get(w.CursorParam) {
		// The cursor did not move: some APIs keep returning the last one.
		return false, nil
	}
	if w.visited[cursor] {
		return false, errors.New("the API returned a cursor it had returned before")
	}
	w.visited[cursor] = true
	w.next = nil
	w.params.Set(w.CursorParam, cursor)
	return true, nil
}

// cursor returns the cursor in a page, or "" on the last page. CursorField is
// looked up in the page and then, for APIs that keep it next to the items, in
// the ItemsField object.
func (w *pageWalker) cursor(body []byte) (string, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var page any
	if err := decoder.Decode(&page); err != nil {
		return "", fmt.Errorf("decode page: %w", err)
	}
	object, ok := page.(map[string]any)
	if !ok {
		return "", fmt.Errorf("the page is not a JSON object, so it cannot have the cursor property %q", w.CursorField)
	}
	value := lookupField(object, w.CursorField)
	if inner, ok := object[w.ItemsField].(map[string]any); ok && value == nil {
		value = lookupField(inner, w.CursorField)
	}
	switch value := value.(type) {
	case nil, bool:
		return "", nil
	case string:
		return value, nil
	case json.Number:
		return value.String(), nil
	default:
		return "", fmt.Errorf("the cursor property %q is not a string or number", w.CursorField)
	}
}

// lookupField returns the value of a property: the one with the given name or,
// when there is none, the one at the dotted path.
func lookupField(object map[string]any, path string) any {
	if value, ok := object[path]; ok {
		return value
	}
	name, rest, nested := strings.Cut(path, ".")
	if !nested {
		return nil
	}
	inner, _ := object[name].(map[string]any)
	return lookupField(inner, rest)
}

// follow moves to the page at a URL from the server's response.
func (w *pageWalker) follow(resp *http.Response, link string) (bool, error) {
	if w.base == nil || resp.Request == nil || resp.Request.URL == nil {
		return false, errors.New("the URL of the current page is not known")
	}
	next, err := resp.Request.URL.Parse(link)
	if err != nil {
		return false, errors.New("the URL of the next page is not valid")
	}
	next.Fragment = ""
	if w.base.Scheme == "https" && next.Scheme == "http" && (next.Port() == "" || next.Port() == "80") {
		next.Scheme, next.Host = "https", hostWithoutPort(next)
	}
	if !sameOrigin(w.base, next) {
		return false, fmt.Errorf("the next page is at %s://%s, not at the API's %s://%s; refusing to send the request and its credentials there", next.Scheme, next.Host, w.base.Scheme, w.base.Host)
	}
	if w.visited[next.String()] {
		return false, errors.New("the API returned a next page it had returned before")
	}
	w.visited[next.String()] = true
	w.next = next
	return true, nil
}

// hostWithoutPort returns u's host without the port, keeping the brackets of an
// IPv6 address.
func hostWithoutPort(u *url.URL) string {
	return strings.TrimSuffix(u.Host, ":"+u.Port())
}

// ExtractLinkHeader returns the target of the first link with the relation rel
// in a Link header (RFC 8288), or "". The target can be a relative URL.
func ExtractLinkHeader(header string, rel string) string {
	for _, link := range splitUnquoted(header, ',') {
		target, params, ok := strings.Cut(strings.TrimSpace(link), ">")
		if !ok || !strings.HasPrefix(target, "<") {
			continue
		}
		for _, param := range splitUnquoted(params, ';') {
			name, value, _ := strings.Cut(param, "=")
			if !strings.EqualFold(strings.TrimSpace(name), "rel") {
				continue
			}
			// A link can have several relations.
			for _, r := range strings.Fields(strings.Trim(strings.TrimSpace(value), "\"")) {
				if strings.EqualFold(r, rel) {
					return strings.TrimSpace(target[1:])
				}
			}
			// Only a link's first rel parameter counts.
			break
		}
	}
	return ""
}

// splitUnquoted splits s at every sep outside of <...> and "...".
func splitUnquoted(s string, sep byte) []string {
	var parts []string
	start, inURL, inQuotes := 0, false, false
	for i := 0; i < len(s); i++ {
		switch ch := s[i]; {
		case inQuotes && ch == '\\':
			i++
		case ch == '"' && !inURL:
			inQuotes = !inQuotes
		case inQuotes:
		case ch == '<':
			inURL = true
		case ch == '>':
			inURL = false
		case ch == sep && !inURL:
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	return append(parts, s[start:])
}
