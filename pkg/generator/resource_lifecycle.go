package generator

import (
	"fmt"
	"go/ast"
	"go/token"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/generator/astgen"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/naming"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// This file builds the Create, Read, Update and Delete methods of a managed
// resource. Each wired method gets the plan, state or configuration from the
// framework and leaves the HTTP exchange to a helper (createRemote, ...). The
// helpers are separate so that tests can call them: the framework's plan and
// state types have internal parts that generated tests cannot build.
//
// createRemote and updateRemote report whether the API accepted the request.
// From then on the remote object exists or has changed, so the method saves the
// state even when the response could not be used. Without that state, Terraform
// would not track a new object, and the next apply would create another one.

// Identifiers shared by the helpers and their callers.
const (
	createdResult = "created" // result of createRemote
	updatedResult = "updated" // result of updateRemote
	inputVar      = "input"   // the model a request is built from
)

// diagsAppendStmt emits resp.Diagnostics.Append(<call>...).
func diagsAppendStmt(call ast.Expr) ast.Stmt {
	return astgen.ExprStmt(astgen.Call(
		astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Diagnostics"), "Append"),
		astgen.Ellipsis(call),
	))
}

// loadModelStmts emits "var <name> <model>" and the statement that fills it
// from req.<source> (Plan, State or Config).
func loadModelStmts(name, modelName, source string) []ast.Stmt {
	return []ast.Stmt{
		astgen.VarDecl(name, modelName, nil),
		diagsAppendStmt(astgen.Call(
			astgen.Selector(astgen.Selector(astgen.Ident("req"), source), "Get"),
			astgen.Ident("ctx"),
			astgen.UnaryPtr(astgen.Ident(name)),
		)),
	}
}

// returnOnErrorStmt emits if resp.Diagnostics.HasError() { return }.
func returnOnErrorStmt() ast.Stmt {
	return astgen.If(
		astgen.Call(astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Diagnostics"), "HasError")),
		astgen.Return(),
	)
}

// returnOnErrStmt emits if err := <call>; err != nil { AddError; return }. With
// keepGoing it only reports the error.
func returnOnErrStmt(call ast.Expr, summary, format string, keepGoing bool) ast.Stmt {
	body := []ast.Stmt{addErrorfStmt(summary, format, astgen.Ident("err"))}
	if !keepGoing {
		body = append(body, astgen.Return())
	}
	return &ast.IfStmt{
		Init: astgen.AssignSingle(astgen.Ident("err"), call),
		Cond: astgen.NotEqual(astgen.Ident("err"), astgen.Nil()),
		Body: astgen.Block(body...),
	}
}

// stringArgs returns the values as string literals.
func stringArgs(values []string) []ast.Expr {
	args := make([]ast.Expr, len(values))
	for i, v := range values {
		args[i] = astgen.Lit(v)
	}
	return args
}

// requestGuardStmts emits the checks that the attributes op needs to address
// the right object have a value. Without them, a missing path value would send
// the request to another URL: DELETE /widgets/{id} would become
// DELETE /widgets/, whose 404 looks like an object that is already gone. A
// missing required parameter would be sent as an empty one.
func requestGuardStmts(op crudOperationPlan, modelVar, summary string) []ast.Stmt {
	var stmts []ast.Stmt
	checked := map[string]bool{}
	for _, sub := range op.subs {
		if sub.field == "" || checked[sub.field] {
			continue
		}
		checked[sub.field] = true
		detail := "noPathValue"
		if modelVar == "state" {
			detail = "noAddress"
		}
		stmts = append(stmts, astgen.If(
			astgen.Call(astgen.Ident("missingValue"), astgen.Selector(astgen.Ident(modelVar), sub.field)),
			addErrorStmt(summary, astgen.Call(astgen.Ident(detail), astgen.Lit(sub.attr), astgen.Lit(op.template))),
			astgen.Return(),
		))
	}
	for _, params := range [][]paramSubstitution{op.queryParams, op.headerParams, op.cookieParams} {
		for _, p := range params {
			if !p.required || checked[p.field] {
				continue
			}
			checked[p.field] = true
			field := astgen.Selector(astgen.Ident(modelVar), p.field)
			stmts = append(stmts, astgen.If(
				astgen.Binary(
					astgen.Call(astgen.Selector(field, "IsNull")),
					token.LOR,
					astgen.Call(astgen.Selector(field, "IsUnknown")),
				),
				addErrorStmt(summary, astgen.Lit(fmt.Sprintf("The attribute %q has no value, but the API requires the %s parameter %q, so no request was sent.", p.attr, p.in, p.name))),
				astgen.Return(),
			))
		}
	}
	return stmts
}

// responseValueExpr returns the decoded response without its envelope.
func responseValueExpr(op crudOperationPlan) ast.Expr {
	value := ast.Expr(astgen.Ident("value"))
	var properties []string
	for _, p := range []string{op.responseEnvelope, op.responseInnerPath} {
		if p != "" {
			properties = append(properties, p)
		}
	}
	if len(properties) > 0 {
		value = astgen.Call(astgen.Ident("unwrapBody"), append([]ast.Expr{value}, stringArgs(properties)...)...)
	}
	return value
}

// settleStmts emits the statements that turn the plan into state after the
// API accepted a create or update request. prior is the state before an
// update, or nil. Nothing here returns: whatever is wrong with the response,
// the state must be saved.
func settleStmts(op crudOperationPlan, summary string, prior ast.Expr) []ast.Stmt {
	reportErr := func(format string) ast.Stmt {
		return astgen.If(
			astgen.NotEqual(astgen.Ident("err"), astgen.Nil()),
			addErrorfStmt(summary, format, astgen.Ident("err")),
		)
	}
	return []ast.Stmt{
		astgen.Assign(
			[]ast.Expr{astgen.Ident("value"), astgen.Ident("err")},
			[]ast.Expr{astgen.Call(astgen.Ident("decodeBody"), astgen.Selector(astgen.Ident("httpResp"), "Body"))},
		),
		reportErr("The API accepted the request, but its response is not valid. Could not decode response body: %s"),
		astgen.Assign(
			[]ast.Expr{astgen.Ident("data"), astgen.Ident("_"), astgen.Ident("err")},
			[]ast.Expr{astgen.Call(astgen.Ident("selectObject"), responseValueExpr(op), astgen.Ident("false"), astgen.Lit(""))},
		),
		reportErr("The API accepted the request, but its response is not the expected one. Could not decode response body: %s"),
		returnOnErrStmt(
			astgen.Call(astgen.Ident("settleModel"), astgen.Ident("plan"), prior, astgen.Ident("data")),
			summary, "The API accepted the request, but parts of its response do not match the schema. Could not map response to state: %s", true,
		),
	}
}

// unaddressedStmts emits the fallbacks and checks for the attributes that
// address a new object. Its identifier can also come from the Location header,
// for APIs that answer with an empty body. The helper reports an attribute
// that still has no value, and the state is saved anyway: it stops Terraform
// from creating another object before somebody has dealt with this one.
func unaddressedStmts(r ir.ResourceIR, summary string) []ast.Stmt {
	info := resourceIDFieldInfo(r)
	needed := resourceAddressFields(r)
	var stmts []ast.Stmt
	for _, attr := range r.Schema.Attributes {
		field := naming.GoFieldName(attr.Name)
		if !needed[field] || attr.Required {
			continue
		}
		missing := func() ast.Expr {
			return astgen.Call(astgen.Ident("missingValue"), astgen.Selector(astgen.Ident("plan"), field))
		}
		source := "The create response has no value"
		if field == info.field {
			if fallback := locationFallbackStmts(info); fallback != nil {
				stmts = append(stmts, astgen.If(missing(), fallback...))
				source = "The create response has neither a value nor a usable Location header"
			}
		}
		stmts = append(stmts, astgen.If(missing(), addErrorStmt(summary, astgen.Lit(fmt.Sprintf(
			"%s for the attribute %q, which identifies the new object. The object was created, but Terraform cannot manage it. Find it in the API, remove this resource from the state with terraform state rm, and import the object.",
			source, attr.Name,
		)))))
	}
	return stmts
}

// locationFallbackStmts emits the statements that set the identifier from the
// last path segment of the Location header, or nil when its type does not
// allow that.
func locationFallbackStmts(info idFieldInfo) []ast.Stmt {
	id := astgen.Call(astgen.Ident("locationID"), astgen.Call(
		astgen.Selector(astgen.Selector(astgen.Ident("httpResp"), "Header"), "Get"),
		astgen.Lit("Location"),
	))
	assign := func(value ast.Expr) ast.Stmt {
		return astgen.AssignStmt([]ast.Expr{astgen.Selector(astgen.Ident("plan"), info.field)}, []ast.Expr{value}, token.ASSIGN)
	}
	switch info.primitive {
	case ir.TypeString:
		return []ast.Stmt{&ast.IfStmt{
			Init: astgen.AssignSingle(astgen.Ident("id"), id),
			Cond: astgen.NotEqual(astgen.Ident("id"), astgen.Lit("")),
			Body: astgen.Block(assign(astgen.Call(astgen.QualExpr("types", "StringValue"), astgen.Ident("id")))),
		}}
	case ir.TypeInt:
		return []ast.Stmt{&ast.IfStmt{
			Init: astgen.Assign(
				[]ast.Expr{astgen.Ident("id"), astgen.Ident("err")},
				[]ast.Expr{astgen.Call(astgen.QualExpr("strconv", "ParseInt"), id, astgen.IntLit(10), astgen.IntLit(64))},
			),
			Cond: astgen.Equal(astgen.Ident("err"), astgen.Nil()),
			Body: astgen.Block(assign(astgen.Call(astgen.QualExpr("types", "Int64Value"), astgen.Ident("id")))),
		}}
	}
	return nil
}

// wiredCreateBody returns the body of Create.
func wiredCreateBody(r ir.ResourceIR, wiring resourceWiringPlan, modelName string) []ast.Stmt {
	stmts := loadModelStmts("plan", modelName, "Plan")
	if wiring.writeOnly {
		stmts = append(stmts, loadModelStmts("config", modelName, "Config")...)
	}
	stmts = append(stmts, returnOnErrorStmt())
	if r.Timeouts != nil && r.Timeouts.Create != nil {
		stmts = append(stmts, resourceTimeoutWiringStmts(r, "plan", "Create", *r.Timeouts.Create)...)
	}
	stmts = append(stmts, remoteCallStmt(wiring.create, "createRemote", createArgs(wiring), createdResult))
	return append(stmts, saveStateStmts(r, "Error creating "+resourceTypeName(r), createdResult, wiring.create)...)
}

// saveStateStmts emits the end of Create and Update: unless the API refused the
// request, it saves the state, also when there are errors. The state comes
// first because a failure to set the identity must not prevent it.
func saveStateStmts(r ir.ResourceIR, summary, accepted string, op crudOperationPlan) []ast.Stmt {
	stmts := []ast.Stmt{
		astgen.If(astgen.Unary(token.NOT, astgen.Ident(accepted)), astgen.Return()),
		stateSetStmt("plan"),
	}
	if op.captureETag {
		stmts = append(stmts, privateETagWriteStmts()...)
	}
	return append(stmts, identitySetStmts(r, summary, "plan")...)
}

// createArgs returns the arguments of createRemote between ctx and resp.
func createArgs(wiring resourceWiringPlan) []ast.Expr {
	args := []ast.Expr{astgen.UnaryPtr(astgen.Ident("plan"))}
	if wiring.writeOnly {
		args = append(args, astgen.UnaryPtr(astgen.Ident("config")))
	}
	return args
}

// writeOnlyInputStmt emits the statement that adds the write-only values,
// which Terraform only passes in the configuration, to the request input.
func writeOnlyInputStmt(summary string) ast.Stmt {
	return returnOnErrStmt(
		astgen.Call(astgen.Ident("addWriteOnly"), astgen.UnaryPtr(astgen.Ident(inputVar)), astgen.Ident("config")),
		summary, "Could not read the write-only attributes: %s", false,
	)
}

// wiredCreateHelperDecl returns createRemote. It fills the unknown values of
// plan from the response.
func wiredCreateHelperDecl(r ir.ResourceIR, wiring resourceWiringPlan, modelName, structName string) *ast.FuncDecl {
	summary := "Error creating " + resourceTypeName(r)
	op := wiring.create
	stmts := []ast.Stmt{clientGuardStmt("r")}
	modelVar := "plan"
	if wiring.writeOnly {
		// The write-only values go into a copy: plan becomes the state, which
		// must not have them.
		modelVar = inputVar
		stmts = append(stmts,
			astgen.AssignSingle(astgen.Ident(inputVar), astgen.StarExpr(astgen.Ident("plan"))),
			writeOnlyInputStmt(summary),
		)
	}
	stmts = append(stmts, requestGuardStmts(op, modelVar, summary)...)
	stmts = append(stmts, writeRequestStmts(op, summary, modelVar, modelVar)...)
	stmts = append(stmts, astgen.AssignStmt([]ast.Expr{astgen.Ident(createdResult)}, []ast.Expr{astgen.Ident("true")}, token.ASSIGN))
	stmts = append(stmts, settleStmts(op, summary, astgen.Nil())...)
	stmts = append(stmts, unaddressedStmts(r, summary)...)
	stmts = append(stmts, etagCaptureStmts(op, "plan", wiring.etagBodyField, false)...)
	stmts = append(stmts, astgen.Return())

	model := astgen.StarExpr(astgen.Ident(modelName))
	models := []*ast.Field{astgen.Field("plan", model, "")}
	if wiring.writeOnly {
		models = append(models, astgen.Field("config", model, ""))
	}
	return astgen.MethodDecl(
		"createRemote", "r", astgen.StarExpr(astgen.Ident(structName)),
		remoteHelperParams(op, models, "CreateResponse"),
		remoteHelperResults(op, astgen.Field(createdResult, astgen.Ident("bool"), "")),
		astgen.Block(stmts...),
	)
}

// writeRequestStmts emits the request of a create, update or delete: its body
// and parameters come from modelVar, the values in its path from pathVar.
func writeRequestStmts(op crudOperationPlan, summary, modelVar, pathVar string, notFound ...ast.Stmt) []ast.Stmt {
	var stmts []ast.Stmt
	var body ast.Expr
	if op.hasBody {
		stmts, body = requestBodyStmts(op, summary, modelVar, nil)
	}
	stmts = append(stmts, requestPathStmts(op, pathVar)...)
	return append(stmts, sendRequestStmts(op, "r", summary, modelVar, body, notFound)...)
}

// wiredReadBody returns the body of Read. A removed object's identity is set
// before its state is removed: the framework rejects a Read without errors
// that leaves the identity null, even when there is no state anymore.
func wiredReadBody(r ir.ResourceIR, wiring resourceWiringPlan, modelName string) []ast.Stmt {
	summary := "Error reading " + resourceTypeName(r)
	stmts := loadModelStmts("state", modelName, "State")
	stmts = append(stmts, returnOnErrorStmt())
	if r.Timeouts != nil && r.Timeouts.Read != nil {
		stmts = append(stmts, resourceTimeoutWiringStmts(r, "state", "Read", *r.Timeouts.Read)...)
	}
	stmts = append(stmts,
		remoteCallStmt(wiring.read, "readRemote", []ast.Expr{astgen.UnaryPtr(astgen.Ident("state"))}, "removed"),
		astgen.If(
			astgen.Ident("removed"),
			append(identitySetStmts(r, summary, "state"),
				astgen.ExprStmt(astgen.Call(
					astgen.Selector(astgen.Selector(astgen.Ident("resp"), "State"), "RemoveResource"),
					astgen.Ident("ctx"),
				)),
				astgen.Return(),
			)...,
		),
		returnOnErrorStmt(),
	)
	stmts = append(stmts, identitySetStmts(r, summary, "state")...)
	stmts = append(stmts, stateSetStmt("state"))
	if wiring.read.captureETag {
		stmts = append(stmts, privateETagWriteStmts()...)
	}
	return stmts
}

// wiredReadHelperDecl returns readRemote. It updates state, or returns
// removed=true when the object does not exist anymore.
func wiredReadHelperDecl(r ir.ResourceIR, wiring resourceWiringPlan, modelName, structName string) *ast.FuncDecl {
	summary := "Error reading " + resourceTypeName(r)
	op := wiring.read
	removed := []ast.Stmt{
		astgen.AssignStmt([]ast.Expr{astgen.Ident("removed")}, []ast.Expr{astgen.Ident("true")}, token.ASSIGN),
		astgen.Return(),
	}
	stmts := []ast.Stmt{clientGuardStmt("r")}
	stmts = append(stmts, requestGuardStmts(op, "state", summary)...)
	if op.responseIsCollection {
		// The object is looked up in a list, so the same goes for what it is
		// looked up by.
		info := resourceIDFieldInfo(r)
		stmts = append(stmts, requestGuardStmts(crudOperationPlan{
			template: op.template,
			subs:     []pathSubstitution{{attr: info.attr, field: info.field}},
		}, "state", summary)...)
	}
	stmts = append(stmts, requestPathStmts(op, "state")...)
	stmts = append(stmts, sendRequestStmts(op, "r", summary, "state", nil, removed)...)
	stmts = append(stmts,
		astgen.Assign(
			[]ast.Expr{astgen.Ident("value"), astgen.Ident("err")},
			[]ast.Expr{astgen.Call(astgen.Ident("decodeBody"), astgen.Selector(astgen.Ident("httpResp"), "Body"))},
		),
		errCheckStmt(summary, "Could not decode response body: %s"),
	)
	value := responseValueExpr(op)
	if op.nestedCollectionPath != "" {
		stmts = append(stmts,
			astgen.AssignStmt(
				[]ast.Expr{astgen.Ident("value"), astgen.Ident("err")},
				[]ast.Expr{astgen.Call(astgen.Ident("listAt"), append([]ast.Expr{value}, stringArgs(strings.Split(op.nestedCollectionPath, "."))...)...)},
				token.ASSIGN,
			),
			errCheckStmt(summary, "Could not decode response body: %s"),
		)
		value = astgen.Ident("value")
	}
	stmts = append(stmts,
		astgen.Assign(
			[]ast.Expr{astgen.Ident("data"), astgen.Ident("found"), astgen.Ident("err")},
			[]ast.Expr{astgen.Call(astgen.Ident("selectObject"),
				append([]ast.Expr{value, astgen.BoolLit(op.responseIsCollection)}, identifierArgs(r)...)...)},
		),
		errCheckStmt(summary, "Could not decode response body: %s"),
		astgen.If(astgen.Unary(token.NOT, astgen.Ident("found")), removed...),
		returnOnErrStmt(
			astgen.Call(astgen.Ident("readModel"), astgen.Ident("state"), astgen.Ident("data")),
			summary, "Could not map response to state: %s", false,
		),
	)
	stmts = append(stmts, etagCaptureStmts(op, "state", wiring.etagBodyField, false)...)
	stmts = append(stmts, astgen.Return())
	return astgen.MethodDecl(
		"readRemote", "r", astgen.StarExpr(astgen.Ident(structName)),
		remoteHelperParams(op, []*ast.Field{astgen.Field("state", astgen.StarExpr(astgen.Ident(modelName)), "")}, "ReadResponse"),
		remoteHelperResults(op, astgen.Field("removed", astgen.Ident("bool"), "")),
		astgen.Block(stmts...),
	)
}

// identifierArgs returns the identifier in state as text and the path of its
// property in a response object, for selectObject. The identifier is "" when
// the resource has none that can be compared.
func identifierArgs(r ir.ResourceIR) []ast.Expr {
	info := resourceIDFieldInfo(r)
	if !comparableIdentifier(info) {
		return []ast.Expr{astgen.Lit("")}
	}
	args := []ast.Expr{modelFieldStringExpr("state", info.field, info.primitive)}
	if info.wirePath != "" {
		args = append(args, astgen.Lit(info.wirePath))
	}
	return append(args, astgen.Lit(info.wire))
}

// comparableIdentifier reports whether a resource can be found in a list by
// its identifier.
func comparableIdentifier(info idFieldInfo) bool {
	return info.found && isFormEncodablePrimitive(info.primitive)
}

// wiredUpdateBody returns the body of Update.
func wiredUpdateBody(r ir.ResourceIR, wiring resourceWiringPlan, modelName string) []ast.Stmt {
	stmts := loadModelStmts("plan", modelName, "Plan")
	stmts = append(stmts, loadModelStmts("state", modelName, "State")...)
	if wiring.writeOnly {
		stmts = append(stmts, loadModelStmts("config", modelName, "Config")...)
	}
	stmts = append(stmts, returnOnErrorStmt())
	if r.Timeouts != nil && r.Timeouts.Update != nil {
		stmts = append(stmts, resourceTimeoutWiringStmts(r, "plan", "Update", *r.Timeouts.Update)...)
	}
	if wiring.updateOp.ifMatchParam {
		stmts = append(stmts, privateETagReadStmts()...)
	}
	stmts = append(stmts, remoteCallStmt(wiring.updateOp, "updateRemote", updateArgs(wiring), updatedResult))
	return append(stmts, saveStateStmts(r, "Error updating "+resourceTypeName(r), updatedResult, wiring.updateOp)...)
}

// updateArgs returns the arguments of updateRemote between ctx and resp.
func updateArgs(wiring resourceWiringPlan) []ast.Expr {
	args := []ast.Expr{astgen.UnaryPtr(astgen.Ident("plan")), astgen.UnaryPtr(astgen.Ident("state"))}
	if wiring.writeOnly {
		args = append(args, astgen.UnaryPtr(astgen.Ident("config")))
	}
	return args
}

// wiredUpdateHelperDecl returns updateRemote. It fills the unknown values of
// plan from the response and the state. The request goes to the object in the
// state, and has the state's value for what is unknown in the plan, such as a
// version number that the API wants back.
func wiredUpdateHelperDecl(r ir.ResourceIR, wiring resourceWiringPlan, modelName, structName string) *ast.FuncDecl {
	summary := "Error updating " + resourceTypeName(r)
	op := wiring.updateOp
	stmts := []ast.Stmt{
		clientGuardStmt("r"),
		astgen.AssignSingle(astgen.Ident(inputVar), astgen.StarExpr(astgen.Ident("plan"))),
		returnOnErrStmt(
			astgen.Call(astgen.Ident("fillModel"), astgen.UnaryPtr(astgen.Ident(inputVar)), astgen.Ident("state")),
			summary, "Could not build request body: %s", false,
		),
	}
	if wiring.writeOnly {
		stmts = append(stmts, writeOnlyInputStmt(summary))
	}
	pathOnly := crudOperationPlan{template: op.template, subs: op.subs}
	paramsOnly := crudOperationPlan{queryParams: op.queryParams, headerParams: op.headerParams, cookieParams: op.cookieParams}
	stmts = append(stmts, requestGuardStmts(pathOnly, "state", summary)...)
	stmts = append(stmts, requestGuardStmts(paramsOnly, inputVar, summary)...)
	stmts = append(stmts, writeRequestStmts(op, summary, inputVar, "state")...)
	stmts = append(stmts, astgen.AssignStmt([]ast.Expr{astgen.Ident(updatedResult)}, []ast.Expr{astgen.Ident("true")}, token.ASSIGN))
	stmts = append(stmts, settleStmts(op, summary, astgen.Ident("state"))...)
	stmts = append(stmts, etagCaptureStmts(op, "plan", wiring.etagBodyField, true)...)
	stmts = append(stmts, astgen.Return())

	model := astgen.StarExpr(astgen.Ident(modelName))
	models := []*ast.Field{astgen.Field("plan", model, ""), astgen.Field("state", model, "")}
	if wiring.writeOnly {
		models = append(models, astgen.Field("config", model, ""))
	}
	return astgen.MethodDecl(
		"updateRemote", "r", astgen.StarExpr(astgen.Ident(structName)),
		remoteHelperParams(op, models, "UpdateResponse"),
		remoteHelperResults(op, astgen.Field(updatedResult, astgen.Ident("bool"), "")),
		astgen.Block(stmts...),
	)
}

// wiredDeleteBody returns the body of Delete.
func wiredDeleteBody(r ir.ResourceIR, wiring resourceWiringPlan, modelName string) []ast.Stmt {
	stmts := loadModelStmts("state", modelName, "State")
	stmts = append(stmts, returnOnErrorStmt())
	if r.Timeouts != nil && r.Timeouts.Delete != nil {
		stmts = append(stmts, resourceTimeoutWiringStmts(r, "state", "Delete", *r.Timeouts.Delete)...)
	}
	if wiring.delete.ifMatchParam {
		stmts = append(stmts, privateETagReadStmts()...)
	}
	return append(stmts, remoteCallStmt(wiring.delete, "deleteRemote", []ast.Expr{astgen.UnaryPtr(astgen.Ident("state"))}))
}

// wiredDeleteHelperDecl returns deleteRemote. A 404 means that the object is
// already gone; requestGuardStmts makes sure that the request was about it.
func wiredDeleteHelperDecl(r ir.ResourceIR, wiring resourceWiringPlan, modelName, structName string) *ast.FuncDecl {
	summary := "Error deleting " + resourceTypeName(r)
	op := wiring.delete
	stmts := append([]ast.Stmt{clientGuardStmt("r")}, requestGuardStmts(op, "state", summary)...)
	stmts = append(stmts, writeRequestStmts(op, summary, "state", "state", astgen.Return())...)
	return astgen.MethodDecl(
		"deleteRemote", "r", astgen.StarExpr(astgen.Ident(structName)),
		remoteHelperParams(op, []*ast.Field{astgen.Field("state", astgen.StarExpr(astgen.Ident(modelName)), "")}, "DeleteResponse"),
		remoteHelperResults(op),
		astgen.Block(stmts...),
	)
}

// localUpdateBody returns the body of Update for a resource whose API cannot
// update it. Every change that the API would have to know about replaces the
// object, so what arrives here are settings of the provider itself: the
// timeouts. Nothing is sent, and the state takes them over.
func localUpdateBody(r ir.ResourceIR, modelName string) []ast.Stmt {
	summary := "Error updating " + resourceTypeName(r)
	stmts := loadModelStmts("plan", modelName, "Plan")
	stmts = append(stmts, loadModelStmts("state", modelName, "State")...)
	stmts = append(stmts,
		returnOnErrorStmt(),
		returnOnErrStmt(
			astgen.Call(astgen.Ident("fillModel"), astgen.UnaryPtr(astgen.Ident("plan")), astgen.UnaryPtr(astgen.Ident("state"))),
			summary, "Could not update the state: %s", false,
		),
		astgen.If(
			astgen.Unary(token.NOT, astgen.Call(astgen.Ident("sameModel"), astgen.UnaryPtr(astgen.Ident("plan")), astgen.UnaryPtr(astgen.Ident("state")))),
			addErrorStmt(summary, astgen.Lit("Update is not wired to a remote API endpoint. Only the timeouts can change without replacing the object.")),
			astgen.Return(),
		),
		stateSetStmt("plan"),
	)
	return append(stmts, identitySetStmts(r, summary, "plan")...)
}

// scaffoldBody returns the body of a method that is not wired to the API. It
// only reports that: there is no remote object, so there is nothing that could
// be put into the state.
func scaffoldBody(method string) []ast.Stmt {
	return []ast.Stmt{addErrorStmt("Generated provider scaffold", astgen.Lit(method+" is not wired to a remote API endpoint."))}
}
