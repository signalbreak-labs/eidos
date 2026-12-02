package generator

import (
	"fmt"
	"go/ast"
	"go/token"
	"slices"

	"github.com/signalbreak-labs/eidos/pkg/generator/astgen"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/naming"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/schema"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/transformer"
)

// This file builds the wired Read body for data sources whose ReadMapping carries
// enough information to emit a real call against the generated API client
// (internal/client). The others keep their honest scaffold Read body; the
// decision is made once by planDataSourceWiring so partial mappings never produce
// half-wired data sources.

// dataSourceWiringPlan is how the Read method of a data source is wired. list is
// true when the response is an array, whose elements are the items attribute.
// unwiredReason says why Read is not wired.
type dataSourceWiringPlan struct {
	wired         bool
	list          bool
	read          requestPlan
	unwiredReason string
}

// needsURL reports whether Read uses the net/url package: for path parameters,
// or for the query parameters that a list passes to ListAllPages.
func (p dataSourceWiringPlan) needsURL() bool {
	return p.list || len(p.read.subs) > 0
}

// AnyDataSourceWired reports whether the Read method of at least one data
// source is wired.
func AnyDataSourceWired(dataSources []ir.DataSourceIR) bool {
	return slices.ContainsFunc(dataSources, func(ds ir.DataSourceIR) bool { return planDataSourceWiring(ds).wired })
}

// planDataSourceWiring plans the Read method of a data source. Its parameters
// take their values from the configured attributes, and the response has to
// supply at least one attribute.
func planDataSourceWiring(ds ir.DataSourceIR) dataSourceWiringPlan {
	if !slices.ContainsFunc(ds.Schema.Attributes, func(a ir.AttributeIR) bool { return a.Computed }) {
		return dataSourceWiringPlan{unwiredReason: "the API description does not say what its response contains"}
	}
	read, reason := planRequest(ds.ReadMapping, ds.Schema, false)
	if reason != "" {
		return dataSourceWiringPlan{unwiredReason: reason}
	}
	return dataSourceWiringPlan{wired: true, list: ds.IsList, read: read}
}

// resolveDataSourcePathSubstitution resolves a path placeholder to a primitive
// schema attribute by its sanitized or normalized (PascalCase) name. Unlike the resource
// resolver it has no ID-attribute fallback: a data source identifies its target
// through a declared path parameter, so an unresolvable placeholder means the
// schema did not surface that filter and the data source is not wired.
func resolveDataSourcePathSubstitution(attrs []ir.AttributeIR, placeholder string) (pathSubstitution, bool) {
	if sub, ok := placeholderAttributeSubstitution(attrs, placeholder); ok {
		return sub, true
	}
	want, sanitized := naming.GoFieldName(placeholder), transformer.SanitizeAttributeName(placeholder)
	if i := slices.IndexFunc(attrs, func(attr ir.AttributeIR) bool { return attr.Parameter == placeholder }); i >= 0 {
		attrs, sanitized = attrs[i:i+1], attrs[i].Name
	}
	for _, attr := range attrs {
		if attr.Name != sanitized && naming.GoFieldName(attr.Name) != want {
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
	stmts = append(stmts, singlePageWarningStmts(plan)...)
	return append(stmts, stateSetStmt("config"))
}

// singlePageWarningStmts emits a warning for a read that returns one page of a
// paginated operation: without it, practitioners would not know that the result
// is incomplete. It is only shown when they did not select a page themselves.
// It returns nil when no query parameter selects a page.
func singlePageWarningStmts(plan crudOperationPlan) []ast.Stmt {
	for _, p := range plan.queryParams {
		if !transformer.SelectsPage(p.name) {
			continue
		}
		return []ast.Stmt{astgen.If(
			astgen.Call(astgen.Selector(astgen.Selector(astgen.Ident("config"), p.field), "IsNull")),
			addWarningStmt("Single-page result", astgen.Lit(fmt.Sprintf(
				"This data source reads a single page of a paginated API endpoint and does not aggregate results across pages. "+
					"The %q argument is unset, so the default page is returned; set it to retrieve a different page.",
				p.name))),
		)}
	}
	return nil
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
	return append(stmts, decodeResponseStmts(summary, "config", plan.responseEnvelope, ds.Schema)...)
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

// wiredListDataSourceReadBody returns the Read body for a list data source (a read
// whose response is a top-level JSON array). It fetches the collection via the
// generated client's ListAllPages helper, following the configured pagination
// strategy (offset/cursor/link_header) or fetching a single page when pagination
// is disabled (none). Each page body is a JSON array decoded into []any and the
// accumulated elements are exposed as the Computed `items` List attribute by
// applying them to the model through applyJSONToModel with an {"items": ...}
// wrapper, reusing the same JSON-to-attr conversion the single-object Read body
// uses.
// wiredListDataSourceReadBody returns the framework Read body for a wired list
// data source (a read whose response is a top-level JSON array): it reads the
// practitioner-supplied filter attributes from the request config, delegates
// the paginated HTTP exchange to readListRemote (which writes diagnostics to
// the same resp and mutates *config), then stores state. The HTTP/pagination
// logic lives in a separate method so it is unit-testable without constructing
// a tfsdk.Config, whose Schema is built from an internal fwschema type that
// generated code cannot instantiate.
func wiredListDataSourceReadBody(ds ir.DataSourceIR, plan crudOperationPlan, modelName string) []ast.Stmt {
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
	)
	if ds.Pagination == nil {
		stmts = append(stmts, singlePageWarningStmts(plan)...)
	}
	return append(stmts, stateSetStmt("config"))
}

// wiredListDataSourceReadHelperBody returns the body of readListRemote: the
// client guard, request path, query parameters, paginated fetch via the
// generated client's ListAllPages helper, and per-page decode/accumulate. It
// writes diagnostics to resp.Diagnostics and mutates *config (setting the
// items attribute), so the framework Read method can call it and then store
// state on success.
func wiredListDataSourceReadHelperBody(ds ir.DataSourceIR, plan crudOperationPlan) []ast.Stmt {
	summary := fmt.Sprintf("Error reading %s", dataSourceTypeName(ds))
	stmts := make([]ast.Stmt, 0, 20)
	stmts = append(stmts, clientGuardStmt("d"))
	stmts = append(stmts, requestPathStmts(plan, "config")...)
	prepare, call := listPagesCall("ListAllPages", "d", plan, "config", ds.Pagination)
	stmts = append(stmts, prepare...)
	stmts = append(stmts,
		astgen.Assign([]ast.Expr{astgen.Ident("pages"), astgen.Ident("err")}, []ast.Expr{call}),
		errCheckStmt(summary, "Could not read list response: %s"),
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
