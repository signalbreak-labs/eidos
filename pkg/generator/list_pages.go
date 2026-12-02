package generator

import (
	"go/ast"

	"github.com/signalbreak-labs/eidos/pkg/generator/astgen"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// This file emits the page fetching shared by list data sources and list
// resources. The paging itself is in the generated client (Client.ListPages, see paginationGoSource); the code emitted here tells it how to build the
// operation's request and how the operation is paginated.

// listPagesCall returns the call of method, ListAllPages or ListPages of the
// client, that reads the pages of a list operation, and the statements that
// prepare it. receiver is the generated method receiver whose client field
// holds the API client, configVar the model the parameter values are read from.
// reqPath must already be in scope.
func listPagesCall(method, receiver string, plan crudOperationPlan, configVar string, pagination *ir.PaginationIR) ([]ast.Stmt, *ast.CallExpr) {
	stmts := make([]ast.Stmt, 0, 2+len(plan.queryParams))
	stmts = append(stmts, astgen.AssignSingle(
		astgen.Ident("params"),
		astgen.CompositeLit(astgen.QualExpr("url", "Values")),
	))
	for _, p := range plan.queryParams {
		stmts = append(stmts, paramSetStmts(p, configVar, astgen.Ident("params"))...)
	}
	return append(stmts, newListRequestAssign(receiver, plan, configVar)), astgen.Call(
		astgen.Selector(astgen.Selector(astgen.Ident(receiver), "client"), method),
		astgen.Ident("ctx"),
		astgen.Ident("params"),
		astgen.Ident("newRequest"),
		paginationLiteral(pagination, plan.responseEnvelope),
	)
}

// newListRequestAssign emits the newRequest closure: it builds the operation's
// request with its credentials, headers and cookies, which every page needs.
// The client adds the query parameters.
func newListRequestAssign(receiver string, plan crudOperationPlan, configVar string) ast.Stmt {
	newRequest := newRequestCall(receiver, plan, astgen.Nil())
	headers := append(requestHeaderStmts(plan, configVar), requestCookieStmts(plan, configVar)...)
	body := make([]ast.Stmt, 0, len(headers)+3)
	if len(headers) == 0 {
		body = append(body, astgen.Return(newRequest))
	} else {
		body = append(body,
			astgen.Assign([]ast.Expr{astgen.Ident("httpReq"), astgen.Ident("err")}, []ast.Expr{newRequest}),
			astgen.If(
				astgen.NotEqual(astgen.Ident("err"), astgen.Nil()),
				astgen.Return(astgen.Nil(), astgen.Ident("err")),
			),
		)
		body = append(body, headers...)
		body = append(body, astgen.Return(astgen.Ident("httpReq"), astgen.Nil()))
	}
	return astgen.AssignSingle(astgen.Ident("newRequest"), astgen.FuncLit(
		astgen.FuncType(
			astgen.Params(astgen.Field("ctx", astgen.QualExpr("context", "Context"), "")),
			astgen.Results(
				astgen.Field("", astgen.StarExpr(astgen.QualExpr("http", "Request")), ""),
				astgen.Field("", astgen.Ident("error"), ""),
			),
		),
		astgen.Block(body...),
	))
}

// paginationLiteral renders p as a client.Pagination literal with the fields
// its style uses. The pipeline resolves every setting (see
// pipeline.resolvePagination); the defaults here are for IR built without it.
func paginationLiteral(p *ir.PaginationIR, itemsField string) ast.Expr {
	if p == nil {
		p = &ir.PaginationIR{}
	}
	var fields []ast.Expr
	str := func(field, value string) {
		if value != "" {
			fields = append(fields, astgen.KeyValue(field, astgen.Lit(value)))
		}
	}
	num := func(field string, value int) {
		fields = append(fields, astgen.KeyValue(field, astgen.IntLit(value)))
	}
	flag := func(field string, value bool) {
		if value {
			fields = append(fields, astgen.KeyValue(field, astgen.BoolLit(true)))
		}
	}
	style := func(name string) {
		fields = append(fields, astgen.KeyValue("Style", astgen.QualExpr("client", name)))
		str("ItemsField", itemsField)
	}
	switch p.Style {
	case ir.PaginationStyleOffset:
		style("PaginationStyleOffset")
		str("PageParam", stringOr(p.PageParam, "page"))
		countItems := p.PageUnit == ir.PageUnitItem
		start := 1
		if countItems {
			start = 0
		}
		if p.PageStart != nil {
			start = *p.PageStart
		}
		num("PageStart", start)
		flag("CountItems", countItems)
		flag("PageParamGuessed", p.PageParamGuessed)
		str("TotalCountHeader", p.TotalCountHeader)
	case ir.PaginationStyleCursor:
		style("PaginationStyleCursor")
		cursorField := stringOr(p.CursorField, "cursor")
		str("CursorField", cursorField)
		str("CursorParam", stringOr(p.CursorParam, cursorField))
	case ir.PaginationStyleLinkHeader:
		style("PaginationStyleLinkHeader")
		str("NextLinkRel", stringOr(p.NextLinkHeader, "next"))
	default:
		style("PaginationStyleNone")
		return astgen.CompositeLit(astgen.QualExpr("client", "Pagination"), fields...)
	}
	if p.PerPageParam != "" && p.PageSize > 0 {
		str("PerPageParam", p.PerPageParam)
		num("PageSize", p.PageSize)
	}
	return astgen.CompositeLit(astgen.QualExpr("client", "Pagination"), fields...)
}

func stringOr(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}
