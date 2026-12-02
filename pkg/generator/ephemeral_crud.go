package generator

import (
	"fmt"
	"go/ast"
	"go/token"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/generator/astgen"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/naming"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// This file builds the bodies of the Open, Renew and Close methods of ephemeral
// resources. planEphemeralWiring decides which of them can send their requests:
//
//   - Open takes its values from the configuration, and stores the response in
//     the result. When it cannot be wired, the ephemeral resource only has a
//     scaffold Open that reports an error.
//   - Renew and Close get neither the configuration nor the result, so Open
//     leaves the attributes they need (of either) in the private data. When one
//     of them cannot be wired, the generated type does not implement it:
//     Terraform calls Close after every use, so a Close that reports an error
//     would make an ephemeral resource unusable whose Open works.
//
// UnwiredDiagnostics reports everything that is not wired.

// ephemeralWiringPlan is how the methods of an ephemeral resource are wired.
type ephemeralWiringPlan struct {
	wired bool
	open  requestPlan
	// renew and close are nil when the API has no such operation, or when it
	// cannot be wired. Then renewReason and closeReason say why. Neither is
	// wired unless Open is.
	renew, close             *lifecyclePlan
	renewReason, closeReason string
	// expiry says when Renew has to be called. It is nil when the response of
	// Open does not say when it expires.
	expiry *expiryAttribute
	// unwiredReason says why Open is not wired.
	unwiredReason string
}

// lifecyclePlan is the generation plan for the request of Renew or Close.
type lifecyclePlan struct {
	requestPlan
	// attributes maps the model fields that supply parameters to their
	// attribute names.
	attributes map[string]string
	// body maps the properties of the JSON request body to the attributes that
	// supply them.
	body map[string]string
	// required names the attributes without which the request cannot be sent.
	required []string
}

// expiryAttribute is the result attribute that says when an opened ephemeral
// resource expires: a time or, with seconds, a number of seconds.
type expiryAttribute struct {
	name, property string
	seconds        bool
}

// loads reports whether Renew or Close, whichever plan is for, uses what Open
// saves: values for its request or, to schedule the next renewal, the time of
// the first one.
func (p ephemeralWiringPlan) loads(plan *lifecyclePlan) bool {
	return plan != nil && (len(plan.attributes)+len(plan.body) > 0 || (plan == p.renew && p.expiry != nil))
}

// saves reports whether Open has to save anything.
func (p ephemeralWiringPlan) saves() bool {
	return p.loads(p.renew) || p.loads(p.close)
}

// savedAttributes returns the names of the attributes that Open leaves for
// Renew and Close, sorted.
func (p ephemeralWiringPlan) savedAttributes() []string {
	var names []string
	for _, plan := range []*lifecyclePlan{p.renew, p.close} {
		if plan != nil {
			names = slices.AppendSeq(names, maps.Values(plan.attributes))
			names = slices.AppendSeq(names, maps.Values(plan.body))
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// AnyEphemeralWired reports whether the Open method of at least one ephemeral
// resource is wired.
func AnyEphemeralWired(ers []ir.EphemeralResourceIR) bool {
	return slices.ContainsFunc(ers, func(er ir.EphemeralResourceIR) bool { return planEphemeralWiring(er).wired })
}

// planEphemeralWiring plans the methods of an ephemeral resource.
func planEphemeralWiring(er ir.EphemeralResourceIR) ephemeralWiringPlan {
	if len(er.ResultSchema.Attributes) == 0 {
		return ephemeralWiringPlan{unwiredReason: "the API description does not say what its response contains"}
	}
	merged := ephemeralMergedAttributes(er)
	config := ir.ObjectSchemaIR{Blocks: er.ConfigSchema.Blocks}
	for _, attr := range merged {
		if slices.ContainsFunc(er.ConfigSchema.Attributes, func(a ir.AttributeIR) bool { return a.Name == attr.Name }) {
			config.Attributes = append(config.Attributes, attr)
		}
	}
	open, reason := planRequest(er.OpenMapping, config, true)
	if reason != "" {
		return ephemeralWiringPlan{unwiredReason: reason}
	}
	plan := ephemeralWiringPlan{wired: true, open: open}
	if er.RenewMapping != nil {
		plan.renew, plan.renewReason = planEphemeralLifecycle(*er.RenewMapping, merged)
	}
	if er.CloseMapping != nil {
		plan.close, plan.closeReason = planEphemeralLifecycle(*er.CloseMapping, merged)
	}
	if plan.renew != nil {
		plan.expiry = findExpiry(er.ResultSchema.Attributes)
	}
	return plan
}

// planEphemeralLifecycle plans the request of Renew or Close, taking its values
// from the attributes of the configuration and the result. It returns the
// reason when it cannot be sent.
func planEphemeralLifecycle(op ir.OperationMappingIR, attrs []ir.AttributeIR) (*lifecyclePlan, string) {
	request, reason := planLifecycleRequest(op, attrs)
	if reason != "" {
		return nil, reason
	}
	plan := &lifecyclePlan{requestPlan: request, attributes: map[string]string{}, body: map[string]string{}}
	requireField := map[string]bool{}
	for _, sub := range request.subs {
		requireField[sub.field] = true
	}
	for _, param := range request.params() {
		requireField[param.field] = requireField[param.field] || param.required
	}
	for _, attr := range attrs {
		field := naming.GoFieldName(attr.Name)
		if required, used := requireField[field]; used {
			plan.attributes[field] = attr.Name
			if required {
				plan.required = append(plan.required, attr.Name)
			}
		}
	}
	if !plan.hasBody {
		return plan, ""
	}
	if len(op.BodyParams) == 0 {
		return nil, "its request body is not an object with known properties"
	}
	for _, property := range op.BodyParams {
		attr, ok := findBodyAttribute(parameterCandidates(attrs, property), property)
		switch {
		case ok:
			plan.body[property.Name] = attr.Name
			if property.Required {
				plan.required = append(plan.required, attr.Name)
			}
		case property.Required:
			return nil, fmt.Sprintf("no attribute corresponds to the required property %q of its request body", property.Name)
		}
	}
	slices.Sort(plan.required)
	plan.required = slices.Compact(plan.required)
	return plan, ""
}

// findBodyAttribute returns the attribute that supplies a property of a request
// body.
func findBodyAttribute(attrs []ir.AttributeIR, property ir.ParamIR) (ir.AttributeIR, bool) {
	name := naming.GoFieldName(property.Name)
	for _, attr := range attrs {
		if naming.GoFieldName(attr.Name) == name || attr.WireName == property.Name {
			return attr, true
		}
	}
	return ir.AttributeIR{}, false
}

// expiryNames lists the attribute names that say when something expires, most
// reliable first. Only exact names count: a response can also have the expiry
// of other things (refresh_token_expires_in).
var expiryNames = []struct {
	name    string
	seconds bool
}{
	{"expires_in_seconds", true}, {"expires_in", true},
	{"lease_duration_seconds", true}, {"lease_duration", true},
	{"ttl_seconds", true}, {"ttl", true}, {"lifetime_seconds", true},
	{"expires_at", false}, {"expire_at", false}, {"expires_on", false}, {"expires", false},
	{"expiry", false}, {"expiry_time", false}, {"expiry_date", false}, {"expire_time", false},
	{"expiration", false}, {"expiration_time", false}, {"expiration_date", false},
	{"valid_until", false}, {"not_after", false},
}

var (
	otherTimeUnits = regexp.MustCompile(`(?i)\b(milliseconds?|millis|ms|minutes?|mins?|hours?|days?)\b`)
	secondsUnit    = regexp.MustCompile(`(?i)\b(seconds?|secs?)\b`)
)

// findExpiry returns the result attribute that says when an opened ephemeral
// resource expires, or nil if there is none. A number of seconds is better than
// a time, because it does not depend on the clocks.
func findExpiry(result []ir.AttributeIR) *expiryAttribute {
	for _, candidate := range expiryNames {
		for _, attr := range result {
			if attr.Name != candidate.name {
				continue
			}
			number := attr.Schema.Type == ir.TypeInt || attr.Schema.Type == ir.TypeFloat
			if candidate.seconds {
				other := otherTimeUnits.MatchString(attr.Description) && !secondsUnit.MatchString(attr.Description)
				if !number || (other && !strings.HasSuffix(attr.Name, "_seconds")) {
					continue
				}
			} else if !number && (attr.Schema.Type != ir.TypeString || attr.Schema.Format == "date") {
				continue
			}
			property := attr.WireName
			if property == "" {
				property = attr.Name
			}
			return &expiryAttribute{name: attr.Name, property: property, seconds: candidate.seconds}
		}
	}
	return nil
}

// scaffoldEphemeralOpenBody returns the honest scaffold Open body used when the
// ephemeral resource's OpenMapping is not resolvable against the config schema
// or declares a non-JSON body: it
// decodes the config, reports that Open is not wired, and still stores the
// config as the result so the generated provider compiles into a runnable
// scaffold.
func scaffoldEphemeralOpenBody(modelName string) []ast.Stmt {
	return []ast.Stmt{
		astgen.VarDecl("data", modelName, nil),
		astgen.AssignSingle(
			astgen.Ident("diags"),
			astgen.Call(
				astgen.Selector(astgen.Selector(astgen.Ident("req"), "Config"), "Get"),
				astgen.Ident("ctx"),
				astgen.UnaryPtr(astgen.Ident("data")),
			),
		),
		astgen.ExprStmt(astgen.Call(
			astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Diagnostics"), "Append"),
			astgen.Ellipsis(astgen.Ident("diags")),
		)),
		astgen.If(
			astgen.Call(astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Diagnostics"), "HasError")),
			astgen.Return(),
		),
		astgen.ExprStmt(astgen.Call(
			astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Diagnostics"), "AddError"),
			astgen.Lit("Generated provider scaffold"),
			astgen.Lit("Open is not wired to a remote API endpoint."),
		)),
		astgen.ExprStmt(astgen.Call(
			astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Diagnostics"), "Append"),
			astgen.Ellipsis(astgen.Call(
				astgen.Selector(astgen.Selector(astgen.Ident("resp"), "Result"), "Set"),
				astgen.Ident("ctx"),
				astgen.UnaryPtr(astgen.Ident("data")),
			)),
		)),
	}
}

// wiredEphemeralOpenBody returns the body of a wired Open. The HTTP exchange is
// in openRemote, which tests can call without a tfsdk.Config. Open itself
// restores the configured values that the response has changed, saves what
// Renew and Close need, and sets the result.
func wiredEphemeralOpenBody(wiring ephemeralWiringPlan, modelName string) []ast.Stmt {
	resp := func(field string) ast.Expr { return astgen.Selector(astgen.Ident("resp"), field) }
	ref := func(name string) ast.Expr { return astgen.UnaryPtr(astgen.Ident(name)) }
	appendDiags := func(diags ast.Expr) ast.Stmt {
		return astgen.ExprStmt(astgen.Call(astgen.Selector(resp("Diagnostics"), "Append"), astgen.Ellipsis(diags)))
	}
	returnOnError := astgen.If(astgen.Call(astgen.Selector(resp("Diagnostics"), "HasError")), astgen.Return())

	stmts := []ast.Stmt{
		astgen.VarDecl("config", modelName, nil),
		appendDiags(astgen.Call(
			astgen.Selector(astgen.Selector(astgen.Ident("req"), "Config"), "Get"), astgen.Ident("ctx"), ref("config"))),
		returnOnError,
		astgen.AssignSingle(astgen.Ident("result"), astgen.Ident("config")),
		astgen.ExprStmt(astgen.Call(
			astgen.Selector(astgen.Ident("e"), "openRemote"), astgen.Ident("ctx"), ref("result"), astgen.Ident("resp"))),
		returnOnError,
	}
	stmts = append(stmts, astgen.ExprStmt(astgen.Call(astgen.Ident("keepConfigured"), ref("result"), ref("config"))))
	if wiring.saves() {
		args := append([]ast.Expr{astgen.Ident("ctx"), resp("Private"), resp("RenewAt"), ref("result")}, stringLits(wiring.savedAttributes())...)
		stmts = append(stmts, appendDiags(astgen.Call(astgen.Ident("saveOpenedResource"), args...)))
	}
	return append(stmts, appendDiags(astgen.Call(
		astgen.Selector(resp("Result"), "Set"), astgen.Ident("ctx"), ref("result"))))
}

// wiredEphemeralOpenHelperBody returns the body of openRemote: it sends the
// request, with the attributes that are not parameters as the body if it has
// one, decodes the response into the model, and schedules the renewal. Any
// status other than 2xx is an error.
func wiredEphemeralOpenHelperBody(er ir.EphemeralResourceIR, wiring ephemeralWiringPlan) []ast.Stmt {
	plan := wiring.open
	summary := fmt.Sprintf("Error opening ephemeral resource %s", ephemeralResourceTypeName(er))
	stmts := append([]ast.Stmt{clientGuardStmt("e")}, requestPathStmts(plan.crudOperationPlan, "config")...)
	bodyStmts, body := plan.modelBodyStmts(summary, "config")
	stmts = append(stmts, bodyStmts...)
	stmts = append(stmts, sendRequestStmts(plan.crudOperationPlan, "e", summary, "config", body, nil)...)
	stmts = append(stmts, decodeResponseStmts(summary, "config", plan.responseEnvelope, er.ResultSchema)...)
	if expiry := wiring.expiry; expiry != nil {
		// This takes the value of the response, since the model can have
		// another one from the configuration.
		stmts = append(stmts, setRenewAt(astgen.Call(astgen.Ident("renewalTime"),
			astgen.IndexExpr(astgen.Ident("data"), astgen.Lit(expiry.property)), astgen.BoolLit(expiry.seconds), diagnosticsRef())))
	}
	return stmts
}

func setRenewAt(value ast.Expr) ast.Stmt {
	return astgen.AssignStmt([]ast.Expr{astgen.Selector(astgen.Ident("resp"), "RenewAt")}, []ast.Expr{value}, token.ASSIGN)
}

func diagnosticsRef() ast.Expr {
	return astgen.UnaryPtr(astgen.Selector(astgen.Ident("resp"), "Diagnostics"))
}

// decodeResponseStmts emits the statements that decode a response into the
// model in modelVar. An attribute of outputs can stand for the whole response.
func decodeResponseStmts(summary, modelVar, envelope string, outputs ir.ObjectSchemaIR) []ast.Stmt {
	decode := astgen.Call(astgen.Ident("decodeResponse"), astgen.Ident("httpResp"), astgen.Lit(envelope))
	for _, attr := range outputs.Attributes {
		if attr.WholeBody && attr.Computed {
			decode = astgen.Call(astgen.Ident("decodeWholeResponse"), astgen.Ident("httpResp"), astgen.Lit(envelope),
				astgen.Lit(attr.Name), astgen.BoolLit(attr.Schema.Type == ir.TypeString))
		}
	}
	return []ast.Stmt{
		astgen.Assign([]ast.Expr{astgen.Ident("data"), astgen.Ident("err")}, []ast.Expr{decode}),
		errCheckStmt(summary, "Could not decode response body: %s"),
		astgen.AssignStmt(
			[]ast.Expr{astgen.Ident("err")},
			[]ast.Expr{astgen.Call(astgen.Ident("applyJSONToModel"), astgen.UnaryPtr(astgen.Ident(modelVar)), astgen.Ident("data"))},
			token.ASSIGN,
		),
		errCheckStmt(summary, "Could not map response to state: %s"),
	}
}

// wiredEphemeralOpenHelperDecl emits the openRemote method declaration wired
// to the generated API client. Emitted only for wired ephemeral resources,
// alongside Open, in the same file so the e.client.NewRequest marker stays put
// (preserving the assertHonestScaffolds golden invariant).
func wiredEphemeralOpenHelperDecl(er ir.EphemeralResourceIR, wiring ephemeralWiringPlan, modelName, structName string) *ast.FuncDecl {
	return astgen.MethodDecl(
		"openRemote", "e", astgen.StarExpr(astgen.Ident(structName)),
		astgen.Params(
			astgen.Field("ctx", astgen.QualExpr("context", "Context"), ""),
			astgen.Field("config", astgen.StarExpr(astgen.Ident(modelName)), ""),
			astgen.Field("resp", astgen.StarExpr(astgen.QualExpr("ephemeral", "OpenResponse")), ""),
		),
		astgen.Results(),
		astgen.Block(wiredEphemeralOpenHelperBody(er, wiring)...),
	)
}

// wiredEphemeralLifecycleBody returns the body of a wired Renew or Close: it
// sends the request with the values that Open saved. kind is "renewing" or
// "closing".
func wiredEphemeralLifecycleBody(er ir.EphemeralResourceIR, wiring ephemeralWiringPlan, plan *lifecyclePlan, kind string) []ast.Stmt {
	summary := fmt.Sprintf("Error %s ephemeral resource %s", kind, ephemeralResourceTypeName(er))
	ident := astgen.Ident
	respDiagnostics := astgen.Selector(ident("resp"), "Diagnostics")
	// saved returns a call of a method of opened for the attribute of a field.
	saved := func(method, field string) *ast.CallExpr {
		return astgen.Call(astgen.Selector(ident("opened"), method), astgen.Lit(plan.attributes[field]))
	}
	// each emits a loop over the values of a parameter.
	each := func(p paramSubstitution, do ast.Expr) ast.Stmt {
		return astgen.RangeStmt(ident("_"), ident("value"), token.DEFINE, saved("texts", p.field), astgen.Block(astgen.ExprStmt(do)))
	}

	loadArgs := append([]ast.Expr{ident("ctx"), astgen.Selector(ident("req"), "Private")}, stringLits(plan.required)...)
	stmts := []ast.Stmt{clientGuardStmt("e")}
	if wiring.loads(plan) {
		stmts = append(stmts,
			astgen.Assign([]ast.Expr{ident("opened"), ident("diags")}, []ast.Expr{astgen.Call(ident("loadOpenedResource"), loadArgs...)}),
			astgen.ExprStmt(astgen.Call(astgen.Selector(respDiagnostics, "Append"), astgen.Ellipsis(ident("diags")))),
			astgen.If(astgen.Call(astgen.Selector(respDiagnostics, "HasError")), astgen.Return()),
		)
	}
	stmts = append(stmts, astgen.AssignSingle(ident("reqPath"), astgen.Lit(plan.template)))
	for _, sub := range plan.subs {
		stmts = append(stmts, astgen.AssignStmt(
			[]ast.Expr{ident("reqPath")},
			[]ast.Expr{astgen.Call(
				astgen.QualExpr("strings", "ReplaceAll"), ident("reqPath"), astgen.Lit("{"+sub.placeholder+"}"),
				astgen.Call(astgen.QualExpr("url", "PathEscape"), saved("text", sub.field)),
			)},
			token.ASSIGN,
		))
	}
	body := ast.Expr(astgen.Nil())
	if plan.hasBody {
		properties := make([]ast.Expr, 0, len(plan.body))
		for _, property := range slices.Sorted(maps.Keys(plan.body)) {
			properties = append(properties, astgen.KeyValueExpr(astgen.Lit(property), astgen.Lit(plan.body[property])))
		}
		stmts = append(stmts, marshalBodyStmts(summary, astgen.Call(
			astgen.Selector(ident("opened"), "body"),
			astgen.CompositeLit(astgen.MapType(ident("string"), ident("string")), properties...),
		))...)
		body = bodyReader()
	}
	stmts = append(stmts,
		astgen.Assign([]ast.Expr{ident("httpReq"), ident("err")}, []ast.Expr{newRequestCall("e", plan.crudOperationPlan, body)}),
		errCheckStmt(summary, "Could not build request: %s"),
	)
	header := astgen.Selector(ident("httpReq"), "Header")
	if plan.hasBody {
		stmts = append(stmts, astgen.ExprStmt(astgen.Call(
			astgen.Selector(header, "Set"), astgen.Lit("Content-Type"), astgen.Lit("application/json"))))
	}
	stmts = append(stmts, lifecycleQueryStmts(plan, saved, each)...)
	for _, p := range plan.headerParams {
		stmts = append(stmts, each(p, astgen.Call(astgen.Selector(header, "Set"), astgen.Lit(p.name), ident("value"))))
	}
	for _, p := range plan.cookieParams {
		stmts = append(stmts, each(p, astgen.Call(
			astgen.Selector(ident("httpReq"), "AddCookie"),
			astgen.UnaryPtr(astgen.CompositeLit(
				astgen.QualExpr("http", "Cookie"),
				astgen.KeyValue("Name", astgen.Lit(p.name)),
				astgen.KeyValue("Value", ident("value")),
			)),
		)))
	}
	stmts = append(stmts,
		astgen.Assign(
			[]ast.Expr{ident("httpResp"), ident("err")},
			[]ast.Expr{astgen.Call(astgen.Selector(astgen.Selector(ident("e"), "client"), "Do"), ident("httpReq"))},
		),
		errCheckStmt(summary, "Could not send request: %s"),
		astgen.Defer(astgen.Call(astgen.Selector(astgen.Selector(ident("httpResp"), "Body"), "Close"))),
	)
	status := astgen.Selector(ident("httpResp"), "StatusCode")
	if kind == "closing" {
		// What is gone does not have to be closed. It can have expired.
		stmts = append(stmts, astgen.If(astgen.Binary(
			astgen.Equal(status, astgen.QualExpr("http", "StatusNotFound")), token.LOR,
			astgen.Equal(status, astgen.QualExpr("http", "StatusGone")),
		), astgen.Return()))
	}
	stmts = append(stmts, astgen.If(
		astgen.Unary(token.NOT, successCondition(plan.crudOperationPlan)),
		nonSuccessBlock(plan.crudOperationPlan, summary)...,
	))
	if kind == "renewing" && wiring.expiry != nil {
		stmts = append(stmts, setRenewAt(astgen.Call(
			astgen.Selector(ident("opened"), "nextRenewalTime"), ident("httpResp"),
			astgen.Lit(plan.responseEnvelope), astgen.Lit(wiring.expiry.property), astgen.BoolLit(wiring.expiry.seconds), diagnosticsRef(),
		)))
	}
	return stmts
}

// lifecycleQueryStmts emits the statements that add the query parameters of a
// Renew or Close request.
func lifecycleQueryStmts(plan *lifecyclePlan, saved func(method, field string) *ast.CallExpr, each func(paramSubstitution, ast.Expr) ast.Stmt) []ast.Stmt {
	if len(plan.queryParams) == 0 {
		return nil
	}
	query := astgen.Ident("query")
	requestURL := astgen.Selector(astgen.Ident("httpReq"), "URL")
	stmts := []ast.Stmt{astgen.AssignSingle(query, astgen.Call(astgen.Selector(requestURL, "Query")))}
	for _, p := range plan.queryParams {
		if p.separator == "" {
			stmts = append(stmts, each(p, astgen.Call(astgen.Selector(query, "Add"), astgen.Lit(p.name), astgen.Ident("value"))))
			continue
		}
		stmts = append(stmts, &ast.IfStmt{
			Init: astgen.AssignSingle(astgen.Ident("values"), saved("texts", p.field)),
			Cond: astgen.Binary(astgen.Call(astgen.Ident("len"), astgen.Ident("values")), token.GTR, astgen.IntLit(0)),
			Body: astgen.Block(astgen.ExprStmt(astgen.Call(
				astgen.Selector(query, "Set"), astgen.Lit(p.name),
				astgen.Call(astgen.QualExpr("strings", "Join"), astgen.Ident("values"), astgen.Lit(p.separator)),
			))),
		})
	}
	return append(stmts, astgen.AssignStmt(
		[]ast.Expr{astgen.Selector(requestURL, "RawQuery")},
		[]ast.Expr{astgen.Call(astgen.Selector(query, "Encode"))},
		token.ASSIGN,
	))
}

// ephemeralConfigureDecl returns the Configure method implementing
// ephemeral.EphemeralResourceWithConfigure. It type-asserts the
// provider-configured data to the generated API client and stores it on the
// ephemeral resource.
func ephemeralConfigureDecl(structName string) *ast.FuncDecl {
	return astgen.MethodDecl(
		"Configure", "e", astgen.StarExpr(astgen.Ident(structName)),
		astgen.Params(
			astgen.Field("_", astgen.QualExpr("context", "Context"), ""),
			astgen.Field("req", astgen.QualExpr("ephemeral", "ConfigureRequest"), ""),
			astgen.Field("resp", astgen.StarExpr(astgen.QualExpr("ephemeral", "ConfigureResponse")), ""),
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
						"Unexpected Ephemeral Resource Configure Type",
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
				[]ast.Expr{astgen.Selector(astgen.Ident("e"), "client")},
				[]ast.Expr{astgen.Ident("c")},
				token.ASSIGN,
			),
		),
	)
}
