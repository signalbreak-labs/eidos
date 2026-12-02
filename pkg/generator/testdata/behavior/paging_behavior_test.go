// Package provider: this file is copied into the provider generated from
// paging.yaml by the tests in pkg/generator. It reads lists through the
// generated data sources and list resource from a server that paginates.
package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"example.com/paging/internal/client"
)

// pagingServer serves five things, two per page, in every way paging.yaml
// describes, and records the queries it gets.
func pagingServer(t *testing.T) (*client.Client, *[]string) {
	t.Helper()
	const total, perPage = 5, 2
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if query.Get("api_key") != "k3y" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		query.Del("api_key")
		queries = append(queries, query.Encode())
		number := func(name string) int {
			n, err := strconv.Atoi(query.Get(name))
			if err != nil && query.Has(name) {
				t.Errorf("%s = %q", name, query.Get(name))
			}
			return n
		}
		first := 0
		switch r.URL.Path {
		case "/gadgets":
			first = number("offset")
			w.Header().Set("X-Total", strconv.Itoa(total))
		case "/widgets":
			first = number("pageNumber") * perPage
		case "/events":
			first = number("cursor")
		case "/zones":
			if first = number("from"); first+perPage < total {
				w.Header().Set("Link", fmt.Sprintf(`<?from=%d>; rel="next"`, first+perPage))
			}
			if r.Header.Get("X-Region") != "eu" {
				t.Errorf("X-Region = %q", r.Header.Get("X-Region"))
			}
		}
		things := []map[string]string{}
		for i := first; i < min(first+perPage, total); i++ {
			things = append(things, map[string]string{"id": strconv.Itoa(i)})
		}
		var body any = things
		if r.URL.Path == "/events" {
			page := map[string]any{"events": things}
			if first+perPage < total {
				page["next_cursor"] = strconv.Itoa(first + perPage)
			}
			body = page
		}
		if err := json.NewEncoder(w).Encode(body); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(srv.Close)
	return client.New(
		client.WithBaseURL(srv.URL),
		client.WithSchemeInterceptor("key", client.APIKeyAuth("k3y", "query", "api_key")),
	), &queries
}

// noItems is the value that the framework decodes unset items to.
func noItems() types.List {
	return types.ListNull(types.ObjectType{AttrTypes: map[string]attr.Type{"id": types.StringType, "name": types.StringType}})
}

func ids(items types.List) string {
	var out []string
	for _, item := range items.Elements() {
		out = append(out, item.(types.Object).Attributes()["id"].(types.String).ValueString())
	}
	return strings.Join(out, " ")
}

func TestBehavior_DataSourcesReadEveryPage(t *testing.T) {
	c, queries := pagingServer(t)
	check := func(name, got, wantIDs, wantQueries string, resp *datasource.ReadResponse) {
		t.Helper()
		if resp.Diagnostics.HasError() {
			t.Errorf("%s: %v", name, resp.Diagnostics)
		}
		if got != wantIDs {
			t.Errorf("%s: items = %s, want %s", name, got, wantIDs)
		}
		if got := strings.Join(*queries, " "); got != wantQueries {
			t.Errorf("%s: queries = %s, want %s", name, got, wantQueries)
		}
		*queries = nil
	}
	ctx := context.Background()

	var resp datasource.ReadResponse
	gadgets := ListGadgetsDataSourceModel{Items: noItems()}
	(&ListGadgetsDataSource{client: c}).readListRemote(ctx, &gadgets, &resp)
	check("gadgets", ids(gadgets.Items), "0 1 2 3 4", "limit=2&offset=0 limit=2&offset=2 limit=2&offset=4", &resp)

	gadgets = ListGadgetsDataSourceModel{Items: noItems(), Offset: types.Int64Value(3), Limit: types.Int64Value(1)}
	(&ListGadgetsDataSource{client: c}).readListRemote(ctx, &gadgets, &resp)
	check("gadgets from 3", ids(gadgets.Items), "3 4", "limit=1&offset=3 limit=1&offset=5", &resp)

	events := ListEventsDataSourceModel{Items: noItems()}
	(&ListEventsDataSource{client: c}).readListRemote(ctx, &events, &resp)
	check("events", ids(events.Items), "0 1 2 3 4", " cursor=2 cursor=4", &resp)

	zones := ListZonesDataSourceModel{Items: noItems(), XRegion: types.StringValue("eu")}
	(&ListZonesDataSource{client: c}).readListRemote(ctx, &zones, &resp)
	check("zones", ids(zones.Items), "0 1 2 3 4", " from=2 from=4", &resp)

	widgets := ListWidgetsDataSourceModel{Items: noItems()}
	(&ListWidgetsDataSource{client: c}).readListRemote(ctx, &widgets, &resp)
	check("widgets", ids(widgets.Items), "0 1 2 3 4", "pageNumber=0 pageNumber=1 pageNumber=2 pageNumber=3", &resp)
}

func TestBehavior_ListResourceReadsEveryPage(t *testing.T) {
	c, queries := pagingServer(t)
	for start, want := range map[int64]string{-1: "pageNumber=0 pageNumber=1 pageNumber=2 pageNumber=3", 2: "pageNumber=2 pageNumber=3"} {
		var config WidgetListResourceModel
		if start >= 0 {
			config.PageNumber = types.Int64Value(start)
		}
		*queries = nil
		items := 0
		for _, err := range (&WidgetListResource{client: c}).listRemote(context.Background(), &config) {
			if err != nil {
				t.Fatal(err)
			}
			items++
		}
		if want := 5 - 2*max(0, int(start)); items != want {
			t.Errorf("from page %d: read %d items, want %d", start, items, want)
		}
		if got := strings.Join(*queries, " "); got != want {
			t.Errorf("from page %d: queries = %s, want %s", start, got, want)
		}
	}
}
