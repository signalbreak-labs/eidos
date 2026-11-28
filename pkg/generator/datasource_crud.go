package generator

import (
	"fmt"
	"go/ast"
	"go/token"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/generator/astgen"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/naming"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/schema"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// This file builds the wired Read body for data sources whose ReadMapping carries
// enough information to emit a real call against the generated API client
// (internal/client). Data sources without a resolvable read mapping, or whose
// response is not a single object, keep their honest scaffold Read body; the
// decision is made once by planDataSourceWiring so partial mappings never produce
// half-wired data sources.

// dataSourceWiringPlan describes how a data source's Read method is wired to the
// generated API client. wired is false when the read mapping cannot be resolved
// against the data source schema, in which case the Read method keeps its honest
// scaffold body. list is true for a list data source (top-level array response),
// whose Read body fetches the collection — following the configured pagination
// strategy — and exposes it as a Computed `items` List attribute (REMAINING_GAPS
// §2/§4).
type dataSourceWiringPlan struct {
	wired bool
	list  bool
	read  crudOperationPlan

	needsStrings bool
	needsStrconv bool
	needsURL     bool
}

// AnyDataSourceWired reports whether at least one data source has a resolvable
// read mapping over a single-object response. It gates emission of the JSON
// conversion helpers so providers with no wired data sources carry no dead code.
func AnyDataSourceWired(dataSources []ir.DataSourceIR) bool {
	for _, ds := range dataSources {
		if planDataSourceWiring(ds).wired {
			return true
		}
	}
	return false
}

// planDataSourceWiring resolves the generation plan for a data source's wired
// Read body. The read mapping's path placeholders and required query/header
// parameters must each resolve to a primitive schema attribute, and the schema
// must carry at least one Computed output attribute (a single-object response
// property, or — for a list data source — the Computed `items` List attribute
// built from a top-level array response). Data sources read their inputs from
// req.Config, so the resolved attributes are the practitioner-set filter
// attributes built by transformer.DataSourceSchema.
func planDataSourceWiring(ds ir.DataSourceIR) dataSourceWiringPlan {
	var plan dataSourceWiringPlan
	if !dataSourceHasComputedOutput(ds) {
		return plan
	}
	read, ok := planDataSourceRead(ds)
	if !ok {
		return plan
	}
	plan.read = read
	plan.wired = true
	plan.list = ds.IsList
	// A list data source wires its Read through client.ListAllPages, which takes
	// a url.Values of query parameters and parses link-header next URLs, so
	// net/url is required. The offset pagination `next` callback advances the
	// page parameter with strconv, so offset style forces strconv even when every
	// parameter is a string.
	if plan.list {
		plan.needsURL = true
		if style, _, _, _ := listPaginationConfig(ds); style == ir.PaginationStyleOffset {
			plan.needsStrconv = true
		}
	}
	// strings.ReplaceAll is only referenced by requestPathStmts for path
	// placeholders; query/header/cookie parameters render through url.Values /
	// http.Header / strconv, so they require strconv (when non-string) but never
	// strings. Setting needsStrings for parameters would import strings unused.
	for _, sub := range read.subs {
		plan.needsStrings = true
		plan.needsURL = true
		if sub.primitive != ir.TypeString {
			plan.needsStrconv = true
		}
	}
	for _, params := range [][]paramSubstitution{read.queryParams, read.headerParams, read.cookieParams} {
		for _, p := range params {
			if p.primitive != ir.TypeString {
				plan.needsStrconv = true
			}
		}
	}
	return plan
}

// dataSourceHasComputedOutput reports whether the data source schema has at
// least one Computed attribute, i.e. the response contributed output attributes.
// Array responses contribute no output attributes (only filter inputs), so they
// are not wired until array response mapping is implemented.
func dataSourceHasComputedOutput(ds ir.DataSourceIR) bool {
	for _, a := range ds.Schema.Attributes {
		if a.Computed {
			return true
		}
	}
	return false
}

// planDataSourceRead resolves the data source Read operation into a generation
// plan. Path placeholders match a schema attribute by normalized (PascalCase)
// field name — so a placeholder such as {userId} resolves to a snake_case
// `user_id` attribute — with no resource ID fallback, because a data source has
// no designated identifier attribute. Required query/header parameters with no
// matching attribute disable wiring; optional unmapped parameters are skipped.
func planDataSourceRead(ds ir.DataSourceIR) (crudOperationPlan, bool) {
	var planned crudOperationPlan
	planned.method = strings.ToUpper(strings.TrimSpace(ds.ReadMapping.Method))
	planned.template = strings.TrimSpace(ds.ReadMapping.PathTemplate)
	planned.successCodes = ds.ReadMapping.SuccessCodes
	planned.errorMappings = errorMappingDescriptions(ds.ReadMapping.ErrorMappings)
	planned.responseEnvelope = ds.ReadMapping.ResponseEnvelope
	if planned.method == "" || planned.template == "" {
		return planned, false
	}
	attrs := ds.Schema.Attributes
	for _, placeholder := range pathPlaceholders(planned.template) {
		sub, ok := resolveDataSourcePathSubstitution(attrs, placeholder)
		if !ok {
			return crudOperationPlan{}, false
		}
		planned.subs = append(planned.subs, sub)
	}
	// formData parameters cannot be wired (the generated request body only
	// encodes JSON), so a data source whose read carries formData stays honestly
	// scaffolded (REMAINING_GAPS §2). The transformer emits a fail-loud warning.
	if len(ds.ReadMapping.FormDataParams) > 0 {
		return crudOperationPlan{}, false
	}
	queryParams, qok := resolveParamSubstitutions(attrs, ds.ReadMapping.QueryParams)
	if !qok {
		return crudOperationPlan{}, false
	}
	headerParams, hok := resolveParamSubstitutions(attrs, ds.ReadMapping.HeaderParams)
	if !hok {
		return crudOperationPlan{}, false
	}
	cookieParams, cok := resolveParamSubstitutions(attrs, ds.ReadMapping.CookieParams)
	if !cok {
		return crudOperationPlan{}, false
	}
	planned.queryParams = queryParams
	planned.headerParams = headerParams
	planned.cookieParams = cookieParams
	// Per-operation security (REMAINING_GAPS §1). See applySecurityRequirements.
	applySecurityRequirements(&planned, ds.ReadMapping.SecurityRequirements)
	return planned, true
}

// resolveDataSourcePathSubstitution resolves a path placeholder to a primitive
// schema attribute by normalized (PascalCase) field name. Unlike the resource
// resolver it has no ID-attribute fallback: a data source identifies its target
// through a declared path parameter, so an unresolvable placeholder means the
// schema did not surface that filter and the data source is not wired.
func resolveDataSourcePathSubstitution(attrs []ir.AttributeIR, placeholder string) (pathSubstitution, bool) {
	if sub, ok := placeholderAttributeSubstitution(attrs, placeholder); ok {
		return sub, true
	}
	want := naming.GoFieldName(placeholder)
	for _, attr := range attrs {
		if naming.GoFieldName(attr.Name) != want {
			continue
		}
		if !schema.IsPrimitiveSchema(attr.Schema) {
			return pathSubstitution{}, false
		}
		return pathSubstitution{placeholder: placeholder, field: naming.GoFieldName(attr.Name), primitive: attr.Schema.Type}, true
	}
	return pathSubstitution{}, false
}

// wiredDataSourceReadBody returns the framework Read body for a wired
// single-object data source: it reads the practitioner-supplied filter
// attributes from the request config, delegates the HTTP exchange to
// readRemote (which writes diagnostics to the same resp and mutates *config),
// then surfaces the single-page pagination warning and stores state. The HTTP
// logic lives in a separate method so it is unit-testable without constructing
// a tfsdk.Config, whose Schema is built from an internal fwschema type that
// generated code cannot instantiate.
func wiredDataSourceReadBody(plan crudOperationPlan, modelName string) []ast.Stmt {
	stmts := make([]ast.Stmt, 0, 12)
	stmts = append(stmts,
		astgen.VarDecl("config", modelName, nil),
		astgen.ExprStmt(astgen.Call(
			astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Diagnostics"), "Append"),
			astgen.Ellipsis(astgen.Call(
				astgen.Selector(astgen.Selector(astgen.Ident("req"), "Config"), "Get"),
				astgen.Ident("ctx"),
				astgen.UnaryPtr(astgen.Ident("config")),
			)),
		)),
		astgen.If(
			astgen.Call(astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Diagnostics"), "HasError")),
			astgen.Return(),
		),
		astgen.ExprStmt(astgen.Call(
			astgen.Selector(astgen.Ident("d"), "readRemote"),
			astgen.Ident("ctx"),
			astgen.UnaryPtr(astgen.Ident("config")),
			astgen.Ident("resp"),
		)),
		astgen.If(
			astgen.Call(astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Diagnostics"), "HasError")),
			astgen.Return(),
		),
	)
	// A single-object data source whose endpoint exposes a pagination query
	// parameter (page/offset/skip/cursor/after) returns one page only — it does
	// not aggregate across pages the way a list data source (bare-array response)
	// does. When the practitioner leaves that argument unset, they receive the
	// default page (typically page 1) and may not realize further pages exist.
	// Surface the limitation as a non-fatal warning so it is not silently
	// truncated (REMAINING_GAPS §4). When the argument is set, the practitioner
	// has explicitly chosen a page and the warning is suppressed.
	if p := paginationSuggestingParam(plan); p != nil {
		stmts = append(stmts, astgen.If(
			astgen.Call(astgen.Selector(astgen.Selector(astgen.Ident("config"), p.field), "IsNull")),
			astgen.Block(addWarningStmt(
				"Single-page result",
				astgen.Call(astgen.QualExpr("fmt", "Sprintf"),
					astgen.Lit(fmt.Sprintf(
						"This data source reads a single page of a paginated API endpoint and does not aggregate results across pages. "+
							"The %q argument is unset, so the default page is returned; set it to retrieve a different page.",
						p.name)),
				),
			)),
		))
	}
	stmts = append(stmts, stateSetStmt("config"))
	return stmts
}

// wiredDataSourceReadHelperBody returns the body of readRemote: the client
// guard, request path, HTTP exchange, and response decode. It writes
// diagnostics to resp.Diagnostics and mutates *config, so the framework Read
// method can call it and then store state on success. A 404 surfaces an error
// diagnostic rather than silently dropping state, because a data source read
// references an instance the practitioner expected to exist.
func wiredDataSourceReadHelperBody(ds ir.DataSourceIR, plan crudOperationPlan) []ast.Stmt {
	summary := fmt.Sprintf("Error reading %s", dataSourceTypeName(ds))
	// A 404 on a data source read means the referenced instance does not exist:
	// surface an error rather than silently leaving stale state.
	notFound := []ast.Stmt{
		addErrorStmt(summary, astgen.Lit("The requested resource was not found.")),
		astgen.Return(),
	}
	stmts := make([]ast.Stmt, 0, 16)
	stmts = append(stmts, clientGuardStmt("d"))
	stmts = append(stmts, requestPathStmts(plan, "config")...)
	stmts = append(stmts, sendRequestStmts(plan, "d", summary, "config", nil, notFound)...)
	stmts = append(stmts, decodeAndApplyStmts(summary, "config", plan.responseEnvelope, "")...)
	return stmts
}

// wiredDataSourceReadHelperDecl emits the readRemote method declaration wired
// to the generated API client. Emitted only for wired single-object data
// sources, alongside Read.
func wiredDataSourceReadHelperDecl(ds ir.DataSourceIR, plan crudOperationPlan, modelName, structName string) *ast.FuncDecl {
	return astgen.MethodDecl(
		"readRemote", "d", astgen.StarExpr(astgen.Ident(structName)),
		astgen.Params(
			astgen.Field("ctx", astgen.QualExpr("context", "Context"), ""),
			astgen.Field("config", astgen.StarExpr(astgen.Ident(modelName)), ""),
			astgen.Field("resp", astgen.StarExpr(astgen.QualExpr("datasource", "ReadResponse")), ""),
		),
		astgen.Results(),
		astgen.Block(wiredDataSourceReadHelperBody(ds, plan)...),
	)
}

// paginationSuggestingParam returns the first query parameter on the plan whose
// name suggests a pagination control (page/offset/skip/cursor/after), or nil
// when none of the mapped query parameters are pagination controls. It is used
// to surface the single-page limitation of a single-object data source whose
// endpoint is paginated (REMAINING_GAPS §4).
func paginationSuggestingParam(plan crudOperationPlan) *paramSubstitution {
	for i := range plan.queryParams {
		p := &plan.queryParams[i]
		name := strings.ToLower(p.name)
		if strings.Contains(name, "page") ||
			strings.Contains(name, "offset") ||
			strings.Contains(name, "skip") ||
			strings.Contains(name, "cursor") ||
			strings.Contains(name, "after") {
			return p
		}
	}
	return nil
}

// wiredListDataSourceReadBody returns the Read body for a list data source (a read
// whose response is a top-level JSON array). It fetches the collection via the
// generated client's ListAllPages helper, following the configured pagination
// strategy (offset/cursor/link_header) or fetching a single page when pagination
// is disabled (none). Each page body is a JSON array decoded into []any and the
// accumulated elements are exposed as the Computed `items` List attribute by
// applying them to the model through applyJSONToModel with an {"items": ...}
// wrapper, reusing the same JSON-to-attr conversion the single-object Read body
// uses (REMAINING_GAPS §2/§4).
// wiredListDataSourceReadBody returns the framework Read body for a wired list
// data source (a read whose response is a top-level JSON array): it reads the
// practitioner-supplied filter attributes from the request config, delegates
// the paginated HTTP exchange to readListRemote (which writes diagnostics to
// the same resp and mutates *config), then stores state. The HTTP/pagination
// logic lives in a separate method so it is unit-testable without constructing
// a tfsdk.Config, whose Schema is built from an internal fwschema type that
// generated code cannot instantiate.
func wiredListDataSourceReadBody(modelName string) []ast.Stmt {
	stmts := make([]ast.Stmt, 0, 8)
	stmts = append(stmts,
		astgen.VarDecl("config", modelName, nil),
		astgen.ExprStmt(astgen.Call(
			astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Diagnostics"), "Append"),
			astgen.Ellipsis(astgen.Call(
				astgen.Selector(astgen.Selector(astgen.Ident("req"), "Config"), "Get"),
				astgen.Ident("ctx"),
				astgen.UnaryPtr(astgen.Ident("config")),
			)),
		)),
		astgen.If(
			astgen.Call(astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Diagnostics"), "HasError")),
			astgen.Return(),
		),
		astgen.ExprStmt(astgen.Call(
			astgen.Selector(astgen.Ident("d"), "readListRemote"),
			astgen.Ident("ctx"),
			astgen.UnaryPtr(astgen.Ident("config")),
			astgen.Ident("resp"),
		)),
		astgen.If(
			astgen.Call(astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Diagnostics"), "HasError")),
			astgen.Return(),
		),
		stateSetStmt("config"),
	)
	return stmts
}

// wiredListDataSourceReadHelperBody returns the body of readListRemote: the
// client guard, request path, query parameters, paginated fetch via the
// generated client's ListAllPages helper, and per-page decode/accumulate. It
// writes diagnostics to resp.Diagnostics and mutates *config (setting the
// items attribute), so the framework Read method can call it and then store
// state on success.
func wiredListDataSourceReadHelperBody(ds ir.DataSourceIR, plan crudOperationPlan) []ast.Stmt {
	summary := fmt.Sprintf("Error reading %s", dataSourceTypeName(ds))
	style, pageParam, cursorField, nextLinkRel := listPaginationConfig(ds)

	stmts := make([]ast.Stmt, 0, 20)
	stmts = append(stmts, clientGuardStmt("d"))
	stmts = append(stmts, requestPathStmts(plan, "config")...)
	// The query parameters travel in a url.Values that ListAllPages clones and
	// passes to both the fetch closure (which encodes them onto the request) and
	// the next callback (which mutates them to advance the page).
	stmts = append(stmts, astgen.AssignSingle(
		astgen.Ident("params"),
		astgen.CompositeLit(astgen.QualExpr("url", "Values")),
	))
	for _, p := range plan.queryParams {
		// A scalar query parameter emits a single params.Set; a collection
		// (an array query parameter modeled as a List) emits one params.Add per
		// element (repeated query values). Gate optional parameters on a non-null
		// model value so an unset optional parameter is omitted from the request
		// rather than sent as the zero-value empty string/0, which the API may
		// reject or misinterpret (e.g. a 1-indexed `page=0` or an empty `type=`
		// filter). Required parameters pass through ungated. Mirrors
		// requestHeaderStmts.
		stmts = append(stmts, paramSetStmts(p, "config", astgen.Ident("params"))...)
	}
	if style == ir.PaginationStyleOffset {
		// Offset pagination starts at page 1; the next callback increments it
		// and stops when a page returns no items. Only seed the page param when
		// the practitioner did not already supply one — an explicit config value
		// must win, or every read restarts at page 1 and pages 2+ are silently
		// truncated (N-21).
		stmts = append(stmts, &ast.IfStmt{
			Init: astgen.AssignStmt(
				[]ast.Expr{astgen.Ident("_"), astgen.Ident("ok")},
				[]ast.Expr{astgen.IndexExpr(astgen.Ident("params"), astgen.Lit(pageParam))},
				token.DEFINE,
			),
			Cond: astgen.Unary(token.NOT, astgen.Ident("ok")),
			Body: astgen.Block(
				astgen.ExprStmt(astgen.Call(
					astgen.Selector(astgen.Ident("params"), "Set"),
					astgen.Lit(pageParam),
					astgen.Lit("1"),
				)),
			),
		})
	}
	// nextURL carries the link_header next-page URL from the next callback (which
	// extracts it from the response Link header) to the fetch closure (which
	// applies it). It stays empty for the other styles, which drive pagination
	// through params rather than a response-embedded URL.
	stmts = append(stmts,
		astgen.VarDecl("nextURL", "string", nil),
		listFetchAssign("d", plan, "config"),
	)
	if style != ir.PaginationStyleNone {
		stmts = append(stmts, listNextAssign(style, pageParam, cursorField, nextLinkRel, plan.responseEnvelope))
	}
	// Fetch the pages through the generated client's ListAllPages helper, passing
	// the next callback (or nil when pagination is disabled).
	listArgs := []ast.Expr{astgen.Ident("ctx"), astgen.Ident("params"), astgen.Ident("fetch")}
	if style == ir.PaginationStyleNone {
		listArgs = append(listArgs, astgen.Nil())
	} else {
		listArgs = append(listArgs, astgen.Ident("next"))
	}
	stmts = append(stmts,
		astgen.Assign(
			[]ast.Expr{astgen.Ident("pages"), astgen.Ident("err")},
			[]ast.Expr{astgen.Call(astgen.QualExpr("client", "ListAllPages"), listArgs...)},
		),
		astgen.If(
			astgen.NotEqual(astgen.Ident("err"), astgen.Nil()),
			addErrorfStmt(summary, "Could not read list response: %s", astgen.Ident("err")),
			astgen.Return(),
		),
	)
	stmts = append(stmts, listAccumulateStmts(summary, plan.responseEnvelope)...)
	return stmts
}

// wiredListDataSourceReadHelperDecl emits the readListRemote method declaration
// wired to the generated API client. Emitted only for wired list data sources,
// alongside Read.
func wiredListDataSourceReadHelperDecl(ds ir.DataSourceIR, plan crudOperationPlan, modelName, structName string) *ast.FuncDecl {
	return astgen.MethodDecl(
		"readListRemote", "d", astgen.StarExpr(astgen.Ident(structName)),
		astgen.Params(
			astgen.Field("ctx", astgen.QualExpr("context", "Context"), ""),
			astgen.Field("config", astgen.StarExpr(astgen.Ident(modelName)), ""),
			astgen.Field("resp", astgen.StarExpr(astgen.QualExpr("datasource", "ReadResponse")), ""),
		),
		astgen.Results(),
		astgen.Block(wiredListDataSourceReadHelperBody(ds, plan)...),
	)
}

// listPaginationConfig resolves the pagination strategy for a list data source
// from its IR pagination config, applying the same defaults as the generated
// client's DefaultPagination (style=none, page=page, cursor=cursor, next=next)
// so a list data source with no explicit config fetches a single page. It returns
// the style plus the page parameter name, cursor field, and link-header rel used
// by the next callback. NextLinkHeader is treated as the rel (matching the
// generated client's NextLinkRel config field); the Link header name is fixed.
func listPaginationConfig(ds ir.DataSourceIR) (style, pageParam, cursorField, nextLinkRel string) {
	style = ir.PaginationStyleNone
	pageParam = "page"
	cursorField = "cursor"
	nextLinkRel = "next"
	if ds.Pagination == nil {
		return style, pageParam, cursorField, nextLinkRel
	}
	if ds.Pagination.Style != "" {
		style = ds.Pagination.Style
	}
	if ds.Pagination.PageParam != "" {
		pageParam = ds.Pagination.PageParam
	}
	if ds.Pagination.CursorField != "" {
		cursorField = ds.Pagination.CursorField
	}
	if ds.Pagination.NextLinkHeader != "" {
		nextLinkRel = ds.Pagination.NextLinkHeader
	}
	return style, pageParam, cursorField, nextLinkRel
}

// listFetchAssign emits the `fetch := func(ctx, p) (*http.Response, error) { ... }`
// closure passed to client.ListAllPages. It builds the request from reqPath via
// the generated client (so interceptors and user-agent still apply), then either
// encodes the url.Values query onto it (the first page, and every page for
// offset/cursor styles) or overrides the request URL with the parsed link-header
// next URL (subsequent pages for link_header). Header and cookie parameters are
// applied on every request so they are not lost across pages. receiver is the
// generated method receiver identifier ("d" for data sources, "l" for list
// resources) whose `client` field holds the API client; configVar is the model
// variable header/cookie parameter values are read from.
func listFetchAssign(receiver string, plan crudOperationPlan, configVar string) ast.Stmt {
	fetchBody := []ast.Stmt{ //nolint:prealloc // capacity depends on header/cookie parameter count
		astgen.Assign(
			[]ast.Expr{astgen.Ident("httpReq"), astgen.Ident("err")},
			[]ast.Expr{newRequestCall(receiver, plan, astgen.Nil())},
		),
		astgen.If(
			astgen.NotEqual(astgen.Ident("err"), astgen.Nil()),
			astgen.Block(astgen.Return(astgen.Nil(), astgen.Ident("err"))),
		),
		astgen.IfElse(
			astgen.NotEqual(astgen.Ident("nextURL"), astgen.Lit("")),
			astgen.Block(
				astgen.Assign(
					[]ast.Expr{astgen.Ident("parsed"), astgen.Ident("perr")},
					[]ast.Expr{astgen.Call(astgen.QualExpr("url", "Parse"), astgen.Ident("nextURL"))},
				),
				astgen.If(
					astgen.NotEqual(astgen.Ident("perr"), astgen.Nil()),
					astgen.Block(astgen.Return(astgen.Nil(), astgen.Ident("perr"))),
				),
				astgen.AssignStmt(
					[]ast.Expr{astgen.Selector(astgen.Ident("httpReq"), "URL")},
					[]ast.Expr{astgen.Ident("parsed")},
					token.ASSIGN,
				),
			),
			astgen.Block(
				astgen.AssignStmt(
					[]ast.Expr{astgen.Selector(astgen.Selector(astgen.Ident("httpReq"), "URL"), "RawQuery")},
					[]ast.Expr{astgen.Call(astgen.Selector(astgen.Ident("p"), "Encode"))},
					token.ASSIGN,
				),
			),
		),
	}
	fetchBody = append(fetchBody, requestHeaderStmts(plan, configVar)...)
	fetchBody = append(fetchBody, requestCookieStmts(plan, configVar)...)
	fetchBody = append(fetchBody, astgen.Return(
		astgen.Call(astgen.Selector(astgen.Selector(astgen.Ident(receiver), "client"), "Do"), astgen.Ident("httpReq")),
	))
	return astgen.AssignSingle(
		astgen.Ident("fetch"),
		astgen.FuncLit(
			astgen.FuncType(
				astgen.Params(
					astgen.Field("ctx", astgen.QualExpr("context", "Context"), ""),
					astgen.Field("p", astgen.QualExpr("url", "Values"), ""),
				),
				astgen.Results(
					astgen.Field("", astgen.StarExpr(astgen.QualExpr("http", "Response")), ""),
					astgen.Field("", astgen.Ident("error"), ""),
				),
			),
			astgen.Block(fetchBody...),
		),
	)
}

// listNextAssign emits the `next := func(resp, body, p) bool { ... }` closure
// passed to client.ListAllPages, specialized to the configured pagination
// style. Returning true advances to the next page; false stops iteration.
// envelope is the response-envelope key ("" when the page body is a bare
// array); the offset and cursor callbacks unwrap it before deciding whether
// another page exists, so an enveloped list endpoint does not silently
// truncate to page 1 (H-4).
func listNextAssign(style, pageParam, cursorField, nextLinkRel, envelope string) ast.Stmt {
	var body []ast.Stmt
	switch style {
	case ir.PaginationStyleOffset:
		body = listOffsetNextBody(pageParam, envelope)
	case ir.PaginationStyleCursor:
		body = listCursorNextBody(cursorField, envelope)
	case ir.PaginationStyleLinkHeader:
		body = listLinkHeaderNextBody(nextLinkRel)
	default:
		body = []ast.Stmt{astgen.Return(astgen.BoolLit(false))}
	}
	return astgen.AssignSingle(
		astgen.Ident("next"),
		astgen.FuncLit(
			astgen.FuncType(
				astgen.Params(
					astgen.Field("resp", astgen.StarExpr(astgen.QualExpr("http", "Response")), ""),
					astgen.Field("body", astgen.SliceType(astgen.Ident("byte")), ""),
					astgen.Field("p", astgen.QualExpr("url", "Values"), ""),
				),
				astgen.Results(astgen.Field("", astgen.Ident("bool"), "")),
			),
			astgen.Block(body...),
		),
	)
}

// listOffsetNextBody advances offset pagination by incrementing the page
// parameter, stopping when a page returns no items (decoded from the body so
// trailing whitespace such as a trailing newline does not defeat the check).
// When envelope is non-empty the page body is a JSON object whose envelope key
// holds the item array (e.g. SpaceTraders' {data: [...], meta: ...}); the
// array is extracted before the emptiness check, so an enveloped list endpoint
// does not silently truncate to page 1 (H-4).
func listOffsetNextBody(pageParam, envelope string) []ast.Stmt {
	if envelope == "" {
		return []ast.Stmt{
			astgen.AssignSingle(
				astgen.Ident("pageItems"),
				astgen.CompositeLit(astgen.SliceType(astgen.Ident("any"))),
			),
			&ast.IfStmt{
				Init: astgen.AssignSingle(astgen.Ident("unmarshalErr"), astgen.Call(
					astgen.QualExpr("json", "Unmarshal"), astgen.Ident("body"), astgen.UnaryPtr(astgen.Ident("pageItems")),
				)),
				Cond: astgen.NotEqual(astgen.Ident("unmarshalErr"), astgen.Nil()),
				Body: astgen.Block(astgen.Return(astgen.BoolLit(false))),
			},
			astgen.If(
				astgen.Equal(astgen.Call(astgen.Ident("len"), astgen.Ident("pageItems")), astgen.IntLit(0)),
				astgen.Block(astgen.Return(astgen.BoolLit(false))),
			),
			// page and parseErr are declared at the closure scope (not the if init
			// scope) so page remains visible to the strconv.Itoa call below.
			astgen.Assign(
				[]ast.Expr{astgen.Ident("page"), astgen.Ident("parseErr")},
				[]ast.Expr{astgen.Call(
					astgen.QualExpr("strconv", "Atoi"),
					astgen.Call(astgen.Selector(astgen.Ident("p"), "Get"), astgen.Lit(pageParam)),
				)},
			),
			astgen.If(
				astgen.NotEqual(astgen.Ident("parseErr"), astgen.Nil()),
				astgen.Block(astgen.Return(astgen.BoolLit(false))),
			),
			astgen.ExprStmt(astgen.Call(
				astgen.Selector(astgen.Ident("p"), "Set"),
				astgen.Lit(pageParam),
				astgen.Call(astgen.QualExpr("strconv", "Itoa"), astgen.Binary(astgen.Ident("page"), token.ADD, astgen.IntLit(1))),
			)),
			astgen.Return(astgen.BoolLit(true)),
		}
	}
	return []ast.Stmt{
		astgen.AssignSingle(
			astgen.Ident("pageObj"),
			astgen.CompositeLit(astgen.MapType(astgen.Ident("string"), astgen.Ident("any"))),
		),
		&ast.IfStmt{
			Init: astgen.AssignSingle(astgen.Ident("unmarshalErr"), astgen.Call(
				astgen.QualExpr("json", "Unmarshal"), astgen.Ident("body"), astgen.UnaryPtr(astgen.Ident("pageObj")),
			)),
			Cond: astgen.NotEqual(astgen.Ident("unmarshalErr"), astgen.Nil()),
			Body: astgen.Block(astgen.Return(astgen.BoolLit(false))),
		},
		astgen.Assign(
			[]ast.Expr{astgen.Ident("pageItems"), astgen.Ident("ok")},
			[]ast.Expr{astgen.TypeAssertExpr(
				astgen.IndexExpr(astgen.Ident("pageObj"), astgen.Lit(envelope)),
				astgen.SliceType(astgen.Ident("any")),
			)},
		),
		astgen.If(
			astgen.Unary(token.NOT, astgen.Ident("ok")),
			astgen.Block(astgen.Return(astgen.BoolLit(false))),
		),
		astgen.If(
			astgen.Equal(astgen.Call(astgen.Ident("len"), astgen.Ident("pageItems")), astgen.IntLit(0)),
			astgen.Block(astgen.Return(astgen.BoolLit(false))),
		),
		// page and parseErr are declared at the closure scope (not the if init
		// scope) so page remains visible to the strconv.Itoa call below.
		astgen.Assign(
			[]ast.Expr{astgen.Ident("page"), astgen.Ident("parseErr")},
			[]ast.Expr{astgen.Call(
				astgen.QualExpr("strconv", "Atoi"),
				astgen.Call(astgen.Selector(astgen.Ident("p"), "Get"), astgen.Lit(pageParam)),
			)},
		),
		astgen.If(
			astgen.NotEqual(astgen.Ident("parseErr"), astgen.Nil()),
			astgen.Block(astgen.Return(astgen.BoolLit(false))),
		),
		astgen.ExprStmt(astgen.Call(
			astgen.Selector(astgen.Ident("p"), "Set"),
			astgen.Lit(pageParam),
			astgen.Call(astgen.QualExpr("strconv", "Itoa"), astgen.Binary(astgen.Ident("page"), token.ADD, astgen.IntLit(1))),
		)),
		astgen.Return(astgen.BoolLit(true)),
	}
}

// listCursorNextBody advances cursor pagination by reading the cursor token from
// the response field named by cursorField and sending it back as the query
// parameter of the same name, stopping when the response carries no cursor.
// When envelope is non-empty the cursor is looked up at the top level first
// (the common case: the cursor is a sibling of the envelope key) and, failing
// that, inside the envelope object, so an enveloped cursor-paginated endpoint
// does not silently truncate to page 1 (H-4).
func listCursorNextBody(cursorField, envelope string) []ast.Stmt {
	stmts := []ast.Stmt{
		astgen.AssignSingle(
			astgen.Ident("page"),
			astgen.CompositeLit(astgen.MapType(astgen.Ident("string"), astgen.Ident("any"))),
		),
		&ast.IfStmt{
			Init: astgen.AssignSingle(astgen.Ident("unmarshalErr"), astgen.Call(
				astgen.QualExpr("json", "Unmarshal"), astgen.Ident("body"), astgen.UnaryPtr(astgen.Ident("page")),
			)),
			Cond: astgen.NotEqual(astgen.Ident("unmarshalErr"), astgen.Nil()),
			Body: astgen.Block(astgen.Return(astgen.BoolLit(false))),
		},
		astgen.Assign(
			[]ast.Expr{astgen.Ident("cursor"), astgen.Ident("ok")},
			[]ast.Expr{astgen.TypeAssertExpr(
				astgen.IndexExpr(astgen.Ident("page"), astgen.Lit(cursorField)),
				astgen.Ident("string"),
			)},
		),
	}
	if envelope != "" {
		// The cursor was not a top-level field; look inside the envelope object
		// (e.g. {data: {items: [...], nextCursor: "..."}}). The inner type
		// assertion uses a fresh ok2 so the outer ok is updated by the assignment
		// inside the if body.
		stmts = append(stmts,
			astgen.If(
				astgen.Unary(token.NOT, astgen.Ident("ok")),
				astgen.Block(
					&ast.IfStmt{
						Init: astgen.Assign(
							[]ast.Expr{astgen.Ident("inner"), astgen.Ident("ok2")},
							[]ast.Expr{astgen.TypeAssertExpr(
								astgen.IndexExpr(astgen.Ident("page"), astgen.Lit(envelope)),
								astgen.MapType(astgen.Ident("string"), astgen.Ident("any")),
							)},
						),
						Cond: astgen.Ident("ok2"),
						Body: astgen.Block(
							astgen.AssignStmt(
								[]ast.Expr{astgen.Ident("cursor"), astgen.Ident("ok")},
								[]ast.Expr{astgen.TypeAssertExpr(
									astgen.IndexExpr(astgen.Ident("inner"), astgen.Lit(cursorField)),
									astgen.Ident("string"),
								)},
								token.ASSIGN,
							),
						),
					},
				),
			),
		)
	}
	stmts = append(stmts,
		astgen.If(
			astgen.Binary(
				astgen.Unary(token.NOT, astgen.Ident("ok")),
				token.LOR,
				astgen.Equal(astgen.Ident("cursor"), astgen.Lit("")),
			),
			astgen.Block(astgen.Return(astgen.BoolLit(false))),
		),
		astgen.ExprStmt(astgen.Call(
			astgen.Selector(astgen.Ident("p"), "Set"),
			astgen.Lit(cursorField),
			astgen.Ident("cursor"),
		)),
		astgen.Return(astgen.BoolLit(true)),
	)
	return stmts
}

// listLinkHeaderNextBody advances link_header pagination by extracting the next
// page URL from the response Link header and storing it on the shared nextURL
// variable, which the fetch closure applies on the next request. Iteration
// stops when no next link is present.
func listLinkHeaderNextBody(nextLinkRel string) []ast.Stmt {
	return []ast.Stmt{
		astgen.AssignStmt(
			[]ast.Expr{astgen.Ident("nextURL")},
			[]ast.Expr{astgen.Call(
				astgen.QualExpr("client", "ExtractLinkHeader"),
				astgen.Call(astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Header"), "Get"), astgen.Lit("Link")),
				astgen.Lit(nextLinkRel),
			)},
			token.ASSIGN,
		),
		astgen.Return(astgen.NotEqual(astgen.Ident("nextURL"), astgen.Lit(""))),
	}
}

// listAccumulateStmts emits the loop that decodes each fetched page into []any,
// appends its elements to an accumulator, and applies the accumulated collection
// to the model as the `items` List attribute by wrapping it in an
// {"items": items} object for applyJSONToModel. When the read mapping carries a
// response envelope (e.g. SpaceTraders' {data: [...], meta: ...} list shape), each
// page is decoded as a JSON object and the envelope key is extracted as the item
// array before accumulation.
func listAccumulateStmts(summary, envelope string) []ast.Stmt {
	return []ast.Stmt{
		astgen.AssignSingle(
			astgen.Ident("items"),
			astgen.CompositeLit(astgen.SliceType(astgen.Ident("any"))),
		),
		astgen.RangeStmt(
			astgen.Ident("_"), astgen.Ident("page"), token.DEFINE, astgen.Ident("pages"),
			astgen.Block(listPageDecodeStmts(summary, envelope)...),
		),
		&ast.IfStmt{
			Init: astgen.AssignSingle(astgen.Ident("err"), astgen.Call(
				astgen.Ident("applyJSONToModel"),
				astgen.UnaryPtr(astgen.Ident("config")),
				astgen.CompositeLit(
					astgen.MapType(astgen.Ident("string"), astgen.Ident("any")),
					astgen.KeyValueExpr(astgen.Lit("items"), astgen.Ident("items")),
				),
			)),
			Cond: astgen.NotEqual(astgen.Ident("err"), astgen.Nil()),
			Body: astgen.Block(
				addErrorfStmt(summary, "Could not map response to state: %s", astgen.Ident("err")),
				astgen.Return(),
			),
		},
	}
}

// useNumberDecodePage emits statements that decode the []byte page into target
// using a json.Decoder configured with UseNumber, so JSON numbers decode as
// json.Number rather than float64. applyJSONToModel rejects float64 for
// Int64/Number attributes (its numeric cases type-assert json.Number), so a
// plain json.Unmarshal here breaks every list data source whose items carry a
// numeric field against the live API. The single-object Read path already uses
// this decoder pattern; the list path must match it. errBody is the statement
// list executed when Decode fails (typically an AddError + return).
func useNumberDecodePage(target ast.Expr, errBody []ast.Stmt) []ast.Stmt {
	return []ast.Stmt{
		astgen.AssignSingle(
			astgen.Ident("dec"),
			astgen.Call(
				astgen.QualExpr("json", "NewDecoder"),
				astgen.Call(astgen.QualExpr("bytes", "NewReader"), astgen.Ident("page")),
			),
		),
		astgen.ExprStmt(astgen.Call(astgen.Selector(astgen.Ident("dec"), "UseNumber"))),
		&ast.IfStmt{
			Init: astgen.AssignSingle(
				astgen.Ident("err"),
				astgen.Call(astgen.Selector(astgen.Ident("dec"), "Decode"), astgen.UnaryPtr(target)),
			),
			Cond: astgen.NotEqual(astgen.Ident("err"), astgen.Nil()),
			Body: astgen.Block(errBody...),
		},
	}
}

// listPageDecodeStmts decodes a single fetched page into the pageItems slice and
// appends it to the items accumulator. Without an envelope the page is a bare
// JSON array decoded directly; with an envelope the page is a JSON object whose
// envelope key holds the item array (e.g. SpaceTraders' {data: [...], meta: ...}),
// extracted by type assertion so a malformed page surfaces an error rather than
// silently accumulating nothing. Both branches decode with UseNumber (via
// useNumberDecodePage) so numeric item fields map correctly to Int64/Number
// attributes instead of being rejected as float64.
func listPageDecodeStmts(summary, envelope string) []ast.Stmt {
	if envelope == "" {
		stmts := make([]ast.Stmt, 0, 5)
		stmts = append(stmts, astgen.AssignSingle(
			astgen.Ident("pageItems"),
			astgen.CompositeLit(astgen.SliceType(astgen.Ident("any"))),
		))
		stmts = append(stmts, useNumberDecodePage(astgen.Ident("pageItems"), []ast.Stmt{
			addErrorfStmt(summary, "Could not decode list page: %s", astgen.Ident("err")),
			astgen.Return(),
		})...)
		stmts = append(stmts, astgen.AssignStmt(
			[]ast.Expr{astgen.Ident("items")},
			[]ast.Expr{astgen.Call(astgen.Ident("append"), astgen.Ident("items"), astgen.Ellipsis(astgen.Ident("pageItems")))},
			token.ASSIGN,
		))
		return stmts
	}
	stmts := make([]ast.Stmt, 0, 7)
	stmts = append(stmts, astgen.AssignSingle(
		astgen.Ident("pageObj"),
		astgen.CompositeLit(astgen.MapType(astgen.Ident("string"), astgen.Ident("any"))),
	))
	stmts = append(stmts, useNumberDecodePage(astgen.Ident("pageObj"), []ast.Stmt{
		addErrorfStmt(summary, "Could not decode list page: %s", astgen.Ident("err")),
		astgen.Return(),
	})...)
	stmts = append(stmts,
		astgen.Assign(
			[]ast.Expr{astgen.Ident("pageItems"), astgen.Ident("ok")},
			[]ast.Expr{astgen.TypeAssertExpr(
				astgen.IndexExpr(astgen.Ident("pageObj"), astgen.Lit(envelope)),
				astgen.SliceType(astgen.Ident("any")),
			)},
		),
		astgen.If(
			astgen.Unary(token.NOT, astgen.Ident("ok")),
			astgen.Block(
				addErrorfStmt(summary, "Could not decode list page: missing %q array", astgen.Lit(envelope)),
				astgen.Return(),
			),
		),
		astgen.AssignStmt(
			[]ast.Expr{astgen.Ident("items")},
			[]ast.Expr{astgen.Call(astgen.Ident("append"), astgen.Ident("items"), astgen.Ellipsis(astgen.Ident("pageItems")))},
			token.ASSIGN,
		),
	)
	return stmts
}

// dataSourceConfigureDecl returns the Configure method implementing
// datasource.DataSourceWithConfigure. It type-asserts the provider-configured
// data to the generated API client and stores it on the data source, mirroring
// resourceConfigureDecl over the data-source provider-data channel
// (resp.DataSourceData in the provider's Configure).
func dataSourceConfigureDecl(structName string) *ast.FuncDecl {
	return astgen.MethodDecl(
		"Configure", "d", astgen.StarExpr(astgen.Ident(structName)),
		astgen.Params(
			astgen.Field("_", astgen.QualExpr("context", "Context"), ""),
			astgen.Field("req", astgen.QualExpr("datasource", "ConfigureRequest"), ""),
			astgen.Field("resp", astgen.StarExpr(astgen.QualExpr("datasource", "ConfigureResponse")), ""),
		),
		astgen.Results(),
		astgen.Block(
			astgen.If(
				astgen.Equal(astgen.Selector(astgen.Ident("req"), "ProviderData"), astgen.Nil()),
				astgen.Return(),
			),
			astgen.Assign(
				[]ast.Expr{astgen.Ident("c"), astgen.Ident("ok")},
				[]ast.Expr{astgen.TypeAssertExpr(
					astgen.Selector(astgen.Ident("req"), "ProviderData"),
					astgen.StarExpr(astgen.QualExpr("client", "Client")),
				)},
			),
			astgen.If(
				astgen.Unary(token.NOT, astgen.Ident("ok")),
				astgen.Block(
					addErrorStmt(
						"Unexpected Data Source Configure Type",
						astgen.Call(
							astgen.QualExpr("fmt", "Sprintf"),
							astgen.Lit("Expected *client.Client, got: %T. Please report this issue to the provider developers."),
							astgen.Selector(astgen.Ident("req"), "ProviderData"),
						),
					),
					astgen.Return(),
				),
			),
			astgen.AssignStmt(
				[]ast.Expr{astgen.Selector(astgen.Ident("d"), "client")},
				[]ast.Expr{astgen.Ident("c")},
				token.ASSIGN,
			),
		),
	)
}
