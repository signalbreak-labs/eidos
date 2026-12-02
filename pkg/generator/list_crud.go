package generator

import (
	"fmt"
	"go/ast"
	"go/token"
	"slices"

	"github.com/signalbreak-labs/eidos/pkg/generator/astgen"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/naming"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/transformer"
)

// This file builds the wired List body for list resources whose ListMapping
// resolves as a bodiless (GET) collection read with an identity schema, so
// terraform query streams real instances from the generated client instead of
// the honest scaffold's fatal diagnostic. The wiring decision mirrors the data
// source Read gating: path placeholders and required parameters must resolve
// against the list resource's config (filter) schema, and at least one
// identity attribute is required so streamed results can populate
// ListResult.Identity (F1).

// listResourceWiringPlan is how the List method of a list resource is wired.
// unwiredReason says why it is not.
type listResourceWiringPlan struct {
	wired         bool
	read          requestPlan
	unwiredReason string

	// hasConfigModel is true when the list resource has arguments, so that List
	// reads them into a model.
	hasConfigModel bool
}

// AnyListResourceWired reports whether the List method of at least one list
// resource is wired.
func AnyListResourceWired(lrs []ir.ListResourceIR) bool {
	return slices.ContainsFunc(lrs, func(lr ir.ListResourceIR) bool { return planListResourceWiring(lr).wired })
}

// planListResourceWiring plans the List method of a list resource. Results
// without an identity are useless to Terraform, so there has to be one.
func planListResourceWiring(lr ir.ListResourceIR) listResourceWiringPlan {
	if len(lr.IdentitySchema.Attributes) == 0 {
		return listResourceWiringPlan{unwiredReason: "nothing in its response is known to identify the listed objects"}
	}
	read, reason := planRequest(lr.ListMapping, lr.ConfigSchema, false)
	if reason != "" {
		return listResourceWiringPlan{unwiredReason: reason}
	}
	return listResourceWiringPlan{wired: true, read: read, hasConfigModel: len(lr.ConfigSchema.Attributes)+len(lr.ConfigSchema.Blocks) > 0}
}

// wiredListBody returns the body of a wired List. The iterator reads the
// arguments and passes the items of listRemote to the generated listedObjects
// helper, which turns them into results. Each page is only requested when
// Terraform needs its items.
func wiredListBody(lr ir.ListResourceIR, paired *ir.ResourceIR, plan listResourceWiringPlan, modelName string) []ast.Stmt {
	push := func(diags ast.Expr) []ast.Stmt {
		return []ast.Stmt{
			astgen.ExprStmt(astgen.Call(astgen.Ident("push"), astgen.CompositeLit(
				astgen.QualExpr("list", "ListResult"), astgen.KeyValue("Diagnostics", diags)))),
			astgen.Return(),
		}
	}
	body := []ast.Stmt{astgen.If(
		astgen.Equal(astgen.Selector(astgen.Ident("l"), "client"), astgen.Nil()),
		push(astgen.CompositeLit(
			astgen.QualExpr("diag", "Diagnostics"),
			astgen.Call(
				astgen.QualExpr("diag", "NewErrorDiagnostic"),
				astgen.Lit("Client Not Configured"),
				astgen.Lit("The API client was not set on the list resource. The provider Configure method must run before list operations; this is a bug in the generated provider."),
			),
		))...,
	)}
	remoteArgs := []ast.Expr{astgen.Ident("ctx")}
	if plan.hasConfigModel {
		body = append(body,
			astgen.VarDecl("config", modelName, nil),
			&ast.IfStmt{
				Init: astgen.AssignSingle(astgen.Ident("diags"), astgen.Call(
					astgen.Selector(astgen.Selector(astgen.Ident("req"), "Config"), "Get"),
					astgen.Ident("ctx"), astgen.UnaryPtr(astgen.Ident("config")),
				)),
				Cond: astgen.Call(astgen.Selector(astgen.Ident("diags"), "HasError")),
				Body: astgen.Block(push(astgen.Ident("diags"))...),
			},
		)
		remoteArgs = append(remoteArgs, astgen.UnaryPtr(astgen.Ident("config")))
	}
	body = append(body,
		astgen.AssignSingle(astgen.Ident("objects"), listedObjectsLiteral(lr, paired, plan)),
		astgen.ExprStmt(astgen.Call(
			astgen.Selector(astgen.Ident("objects"), "push"),
			astgen.Ident("ctx"), astgen.Ident("req"),
			astgen.Lit(fmt.Sprintf("Error listing %s", listResourceTypeName(lr))),
			astgen.Call(astgen.Selector(astgen.Ident("l"), "listRemote"), remoteArgs...),
			astgen.Ident("push"),
		)),
	)
	return []ast.Stmt{
		astgen.AssignStmt(
			[]ast.Expr{astgen.Selector(astgen.Ident("stream"), "Results")},
			[]ast.Expr{astgen.FuncLit(
				astgen.FuncType(
					astgen.Params(astgen.Field("push", astgen.FuncType(
						astgen.Params(astgen.Field("", astgen.QualExpr("list", "ListResult"), "")),
						astgen.Results(astgen.Field("", astgen.Ident("bool"), "")),
					), "")),
					nil,
				),
				astgen.Block(body...),
			)},
			token.ASSIGN,
		),
	}
}

// listedObjectsLiteral returns the listedObjects value of a list resource.
func listedObjectsLiteral(lr ir.ListResourceIR, paired *ir.ResourceIR, plan listResourceWiringPlan) ast.Expr {
	configured := configuredIdentity(lr, plan.read)
	properties := make([]ast.Expr, 0, len(lr.IdentitySchema.Attributes))
	configuredElems := make([]ast.Expr, 0, len(configured))
	attributes := make([]ast.Expr, 0, len(lr.IdentitySchema.Attributes))
	for _, attr := range lr.IdentitySchema.Attributes {
		resourceAttr, hasResourceAttr := pairedAttribute(paired, attr)
		if hasResourceAttr {
			attributes = append(attributes, astgen.KeyValueExpr(astgen.Lit(attr.Name), astgen.Lit(resourceAttr.Name)))
		}
		if argument, ok := configured[attr.Name]; ok {
			configuredElems = append(configuredElems, astgen.KeyValueExpr(astgen.Lit(attr.Name), astgen.Lit(argument)))
			continue
		}
		names := []string{attr.WireName, resourceAttr.WireName, resourceAttr.Name, attr.Name}
		declared := lr.ResourceSchema != nil && slices.ContainsFunc(lr.ResourceSchema.Attributes, func(a ir.AttributeIR) bool {
			return a.Name == transformer.SanitizeAttributeName(attr.WireName)
		})
		if !declared && len(lr.IdentitySchema.Attributes)-len(configured) == 1 {
			// The only value that tells the objects apart is probably their ID.
			names = append(names, "id")
		}
		var elems []ast.Expr
		for i, name := range names {
			if name != "" && !slices.Contains(names[:i], name) {
				elems = append(elems, astgen.Lit(name))
			}
		}
		properties = append(properties, astgen.KeyValueExpr(astgen.Lit(attr.Name), &ast.CompositeLit{Elts: elems}))
	}
	stringType := astgen.Ident("string")
	var fields []ast.Expr
	if len(configuredElems) > 0 {
		fields = append(fields,
			astgen.KeyValue("configured", astgen.CompositeLit(astgen.MapType(stringType, stringType), configuredElems...)),
			astgen.KeyValue("config", astgen.UnaryPtr(astgen.Ident("config"))),
		)
	}
	if len(properties) > 0 {
		fields = append(fields, astgen.KeyValue("properties",
			astgen.CompositeLit(astgen.MapType(stringType, astgen.SliceType(stringType)), properties...)))
	}
	if paired != nil {
		fields = append(fields, astgen.KeyValue("resource", astgen.FuncLit(
			astgen.FuncType(astgen.Params(), astgen.Results(astgen.Field("", astgen.Ident("any"), ""))),
			astgen.Block(astgen.Return(astgen.UnaryPtr(astgen.CompositeLit(astgen.Ident(resourceModelName(*paired)))))),
		)))
		if len(attributes) > 0 {
			fields = append(fields, astgen.KeyValue("attributes", astgen.CompositeLit(astgen.MapType(stringType, stringType), attributes...)))
		}
	}
	return astgen.CompositeLit(astgen.Ident("listedObjects"), fields...)
}

// configuredIdentity maps the identity attributes that are parameters of the
// collection's path to the arguments that supply these. The collection and its
// objects can name the same parameter differently, but have them in the same
// order.
func configuredIdentity(lr ir.ListResourceIR, read requestPlan) map[string]string {
	arguments := make([]string, 0, len(read.subs))
	for _, sub := range read.subs {
		i := slices.IndexFunc(lr.ConfigSchema.Attributes, func(a ir.AttributeIR) bool { return naming.GoFieldName(a.Name) == sub.field })
		if i < 0 {
			return nil
		}
		arguments = append(arguments, lr.ConfigSchema.Attributes[i].Name)
	}
	var parents []string
	for _, attr := range lr.IdentitySchema.Attributes {
		if attr.PathPlaceholder != "" {
			parents = append(parents, attr.Name)
		}
	}
	configured := make(map[string]string, len(parents))
	for i, parent := range parents {
		if len(parents) == len(arguments) {
			configured[parent] = arguments[i]
		} else if slices.Contains(arguments, parent) {
			configured[parent] = parent
		}
	}
	return configured
}

// pairedAttribute returns the attribute of the managed resource, which can be
// nil, that has the value of an identity attribute.
func pairedAttribute(paired *ir.ResourceIR, identity ir.AttributeIR) (ir.AttributeIR, bool) {
	if paired == nil {
		return ir.AttributeIR{}, false
	}
	field := identityModelField(*paired, identity)
	i := slices.IndexFunc(paired.Schema.Attributes, func(a ir.AttributeIR) bool { return naming.GoFieldName(a.Name) == field })
	if field == "" || i < 0 {
		return ir.AttributeIR{}, false
	}
	return paired.Schema.Attributes[i], true
}

// wiredListHelperDecl returns the declaration of listRemote, which returns the
// items of the list. Tests can call it without a list.ListRequest.
func wiredListHelperDecl(lr ir.ListResourceIR, plan listResourceWiringPlan, modelName, structName string) *ast.FuncDecl {
	params := []*ast.Field{astgen.Field("ctx", astgen.QualExpr("context", "Context"), "")}
	if plan.hasConfigModel {
		params = append(params, astgen.Field("config", astgen.StarExpr(astgen.Ident(modelName)), ""))
	}
	request := plan.read.crudOperationPlan
	stmts := requestPathStmts(request, "config")
	prepare, pages := listPagesCall("ListPages", "l", request, "config", lr.Pagination)
	stmts = append(stmts, prepare...)
	stmts = append(stmts, astgen.Return(astgen.Call(astgen.Ident("listedItems"), pages, astgen.Lit(request.responseEnvelope))))
	return astgen.MethodDecl(
		"listRemote", "l", astgen.StarExpr(astgen.Ident(structName)),
		astgen.Params(params...),
		astgen.Results(astgen.Field("", &ast.IndexListExpr{
			X: astgen.QualExpr("iter", "Seq2"), Indices: []ast.Expr{astgen.Ident("any"), astgen.Ident("error")},
		}, "")),
		astgen.Block(stmts...),
	)
}

// listResourceConfigureDecl returns the Configure method implementing
// list.ListResourceWithConfigure. It type-asserts the provider-configured data
// to the generated API client and stores it on the list resource. The request/
// response types are the resource package's, matching the interface.
func listResourceConfigureDecl(structName string) *ast.FuncDecl {
	return astgen.MethodDecl(
		"Configure", "l", astgen.StarExpr(astgen.Ident(structName)),
		astgen.Params(
			astgen.Field("_", astgen.QualExpr("context", "Context"), ""),
			astgen.Field("req", astgen.QualExpr("resource", "ConfigureRequest"), ""),
			astgen.Field("resp", astgen.StarExpr(astgen.QualExpr("resource", "ConfigureResponse")), ""),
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
						"Unexpected List Resource Configure Type",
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
				[]ast.Expr{astgen.Selector(astgen.Ident("l"), "client")},
				[]ast.Expr{astgen.Ident("c")},
				token.ASSIGN,
			),
		),
	)
}
