package generator

import (
	"fmt"
	"go/ast"
	"go/token"
	"slices"

	"github.com/signalbreak-labs/eidos/pkg/generator/astgen"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// This file builds the wired Invoke body for actions whose request can be sent
// (see planRequest). An action has no result/output surface — the framework
// InvokeResponse carries only Diagnostics and SendProgress — so a wired
// Invoke makes the real HTTP call, surfaces any error via Diagnostics, and
// returns; there is no response to decode. Other actions keep their honest
// scaffold Invoke body; the decision is made once by planActionWiring so partial
// mappings never produce half-wired actions. ModifyPlan and ValidateConfig are
// wired on the same terms when the action declares an explicit
// modify_plan_operation / validate_config_operation mapping in generator.yaml
// (F3): the generated body calls the preflight/validation endpoint and
// surfaces non-success statuses as diagnostics. The spec does not encode plan
// mutations, so a successful ModifyPlan leaves the plan unchanged.

// actionWiringPlan is how the methods of an action are wired. Each method is
// wired on its own: a plan is nil when the action does not have that method or
// its request cannot be sent, in which case the reason says why. wired is true
// when there is at least one plan, so that the action needs the API client.
type actionWiringPlan struct {
	wired                                                bool
	invoke, modifyPlan, validateConfig                   *requestPlan
	invokeReason, modifyPlanReason, validateConfigReason string
}

// requests returns the requests that are wired.
func (p actionWiringPlan) requests() []*requestPlan {
	return slices.DeleteFunc([]*requestPlan{p.invoke, p.modifyPlan, p.validateConfig}, func(r *requestPlan) bool { return r == nil })
}

func (p actionWiringPlan) sendsBody() bool {
	return p.invoke != nil && p.invoke.hasBody
}

// AnyActionWired reports whether at least one method of an action is wired.
func AnyActionWired(actions []ir.ActionIR) bool {
	return slices.ContainsFunc(actions, func(a ir.ActionIR) bool { return planActionWiring(a).wired })
}

// AnyActionSendsBody reports whether the Invoke method of at least one action
// sends a request body, which takes the JSON conversion helpers to build.
func AnyActionSendsBody(actions []ir.ActionIR) bool {
	return slices.ContainsFunc(actions, func(a ir.ActionIR) bool { return planActionWiring(a).sendsBody() })
}

// planActionWiring plans the methods of an action. Their values come from its
// configuration. Only Invoke can send a body: generator.yaml names the
// operations of ModifyPlan and ValidateConfig, and nothing says how their
// bodies relate to the configuration.
func planActionWiring(a ir.ActionIR) actionWiringPlan {
	var plan actionWiringPlan
	method := func(op *ir.OperationMappingIR, allowBody bool) (*requestPlan, string) {
		if op == nil {
			return nil, ""
		}
		request, reason := planRequest(*op, a.ConfigSchema, allowBody)
		if reason != "" {
			return nil, reason
		}
		plan.wired = true
		return &request, ""
	}
	plan.invoke, plan.invokeReason = method(&a.InvokeMapping, true)
	plan.modifyPlan, plan.modifyPlanReason = method(a.ModifyPlanMapping, false)
	plan.validateConfig, plan.validateConfigReason = method(a.ValidateConfigMapping, false)
	return plan
}

// scaffoldActionInvokeBody returns the honest scaffold Invoke body used when
// the action's InvokeMapping is not resolvable as a bodiless request: it
// decodes the config and reports that Invoke is not wired, so the generated
// provider compiles into a runnable scaffold rather than silently no-op'ing.
func scaffoldActionInvokeBody(modelName string) []ast.Stmt {
	return []ast.Stmt{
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
			astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Diagnostics"), "AddError"),
			astgen.Lit("Generated provider scaffold"),
			astgen.Lit("Invoke is not wired to a remote API endpoint."),
		)),
	}
}

// wiredActionInvokeBody returns the framework Invoke body wired to the
// generated API client: it reads the practitioner-supplied config attributes,
// streams a progress update when progress_messages is set, then delegates the
// HTTP exchange to invokeRemote (which writes diagnostics to the same resp).
// The HTTP logic lives in a separate method so it is unit-testable without
// constructing a tfsdk.Config, whose Schema is built from an internal
// fwschema type that generated code cannot instantiate. An action has no
// result surface, so there is no response to decode and no state/result to
// set; the Invoke succeeds by completing the request without a non-success
// status. The local model variable is named `config`, matching the scaffold
// body and avoiding collision with the helper's internal `data` map.
func wiredActionInvokeBody(a ir.ActionIR, modelName string) []ast.Stmt {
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
	)
	// progress_messages: true streams a progress update to the practitioner
	// before the request is issued. The framework's InvokeResponse carries
	// SendProgress, which takes an InvokeProgressEvent; the action package is
	// already imported by the generated action file, so no new import is needed.
	// SendProgress stays framework-side because it touches resp.SendProgress,
	// which has no analog in the extracted helper's resp.Diagnostics surface.
	if a.ProgressMessages {
		stmts = append(stmts, astgen.ExprStmt(astgen.Call(
			astgen.Selector(astgen.Ident("resp"), "SendProgress"),
			astgen.CompositeLit(
				astgen.QualExpr("action", "InvokeProgressEvent"),
				astgen.KeyValue("Message", astgen.Lit(fmt.Sprintf("Invoking %s", actionTypeName(a)))),
			),
		)))
	}
	stmts = append(stmts, astgen.ExprStmt(astgen.Call(
		astgen.Selector(astgen.Ident("r"), "invokeRemote"),
		astgen.Ident("ctx"),
		astgen.UnaryPtr(astgen.Ident("config")),
		astgen.Ident("resp"),
	)))
	return stmts
}

// wiredActionInvokeHelperBody returns the body of invokeRemote: it sends the
// request, with the attributes that are not parameters as the body if it has
// one. Any status other than 2xx is an error. An action has no result, so the
// response body is not used.
func wiredActionInvokeHelperBody(a ir.ActionIR, plan *requestPlan) []ast.Stmt {
	summary := fmt.Sprintf("Error invoking %s", actionTypeName(a))
	stmts := append([]ast.Stmt{clientGuardStmt("r")}, requestPathStmts(plan.crudOperationPlan, "config")...)
	bodyStmts, body := plan.modelBodyStmts(summary, "config")
	stmts = append(stmts, bodyStmts...)
	return append(stmts, sendRequestStmts(plan.crudOperationPlan, "r", summary, "config", body, nil)...)
}

// wiredActionInvokeHelperDecl emits the invokeRemote method declaration wired
// to the generated API client. Emitted only for wired actions, alongside
// Invoke, in the same file so the r.client.NewRequest marker stays put
// (preserving the assertHonestScaffolds golden invariant).
func wiredActionInvokeHelperDecl(a ir.ActionIR, plan *requestPlan, modelName, structName string) *ast.FuncDecl {
	return astgen.MethodDecl(
		"invokeRemote", "r", astgen.StarExpr(astgen.Ident(structName)),
		astgen.Params(
			astgen.Field("ctx", astgen.QualExpr("context", "Context"), ""),
			astgen.Field("config", astgen.StarExpr(astgen.Ident(modelName)), ""),
			astgen.Field("resp", astgen.StarExpr(astgen.QualExpr("action", "InvokeResponse")), ""),
		),
		astgen.Results(),
		astgen.Block(wiredActionInvokeHelperBody(a, plan)...),
	)
}

// wiredActionPreflightBody returns the ModifyPlan or ValidateConfig body wired
// to the action's explicit preflight/validation endpoint (declared via
// generator.yaml modify_plan_operation / validate_config_operation, F3): it
// decodes the config, issues the bodiless request, and surfaces a non-success
// status as error diagnostics. A successful response carries no machine-usable
// payload the spec encodes, so ModifyPlan leaves the plan unchanged and
// ValidateConfig simply returns — the wiring exists so the endpoint performs
// its server-side check. There is no request when it cannot be made yet:
// Terraform also validates with a provider that is not configured, and before
// all values are known.
func wiredActionPreflightBody(plan *requestPlan, modelName, summary string) []ast.Stmt {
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
	)
	cannotRequest := ast.Expr(astgen.Equal(astgen.Selector(astgen.Ident("r"), "client"), astgen.Nil()))
	fields := plan.parameterFields()
	slices.Sort(fields)
	for _, field := range slices.Compact(fields) {
		cannotRequest = astgen.Binary(cannotRequest, token.LOR,
			astgen.Call(astgen.Selector(astgen.Selector(astgen.Ident("config"), field), "IsUnknown")))
	}
	stmts = append(stmts, astgen.If(cannotRequest, astgen.Return()))
	stmts = append(stmts, requestPathStmts(plan.crudOperationPlan, "config")...)
	return append(stmts, sendRequestStmts(plan.crudOperationPlan, "r", summary, "config", nil, nil)...)
}

// actionConfigureDecl returns the Configure method implementing
// action.ActionWithConfigure. It type-asserts the provider-configured data to
// the generated API client and stores it on the action, mirroring the
// resource, data source, and ephemeral Configure paths.
func actionConfigureDecl(structName string) *ast.FuncDecl {
	return astgen.MethodDecl(
		"Configure", "r", astgen.StarExpr(astgen.Ident(structName)),
		astgen.Params(
			astgen.Field("_", astgen.QualExpr("context", "Context"), ""),
			astgen.Field("req", astgen.QualExpr("action", "ConfigureRequest"), ""),
			astgen.Field("resp", astgen.StarExpr(astgen.QualExpr("action", "ConfigureResponse")), ""),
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
						"Unexpected Action Configure Type",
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
				[]ast.Expr{astgen.Selector(astgen.Ident("r"), "client")},
				[]ast.Expr{astgen.Ident("c")},
				token.ASSIGN,
			),
		),
	)
}
