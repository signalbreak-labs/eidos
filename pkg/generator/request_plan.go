package generator

import (
	"fmt"
	"go/ast"
	"slices"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/generator/astgen"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/naming"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/transformer"
)

// This file plans the requests of data sources, actions, ephemeral resources
// and list resources. Managed resources have their own planning
// (planOperation), because their requests also depend on the prior state.

// requestPlan is the generation plan for one request whose values all come from
// the attributes of one model.
type requestPlan struct {
	crudOperationPlan
	// bodyAttributes names the attributes that are the properties of the JSON
	// request body. When wholeBody is set instead, the value of the attribute
	// it names is the body.
	bodyAttributes []string
	wholeBody      string
}

// planRequest plans op, taking its values from a configuration of the given
// schema. It returns the reason when generated code cannot send the request: some required value has no
// attribute, or the request has a body that cannot be sent. Optional parameters
// without an attribute are left out. Without allowBody, a request with a body
// cannot be sent.
//
// The request never sends less than the practitioner is asked for: it also
// cannot be sent when it would ignore a Required attribute.
func planRequest(op ir.OperationMappingIR, config ir.ObjectSchemaIR, allowBody bool) (requestPlan, string) {
	attrs := config.Attributes
	plan, reason := planLifecycleRequest(op, attrs)
	if reason != "" {
		return requestPlan{}, reason
	}
	if !plan.hasBody {
		for _, attr := range attrs {
			if attr.Required && !plan.sends(attr) {
				return requestPlan{}, fmt.Sprintf("its request does not send the required argument %q", attr.Name)
			}
		}
		return plan, ""
	}
	if !allowBody {
		return requestPlan{}, "its request has a body"
	}
	for _, attr := range attrs {
		switch {
		case attr.ComputedOnly() || plan.sends(attr) || isParameterAttribute(attr, attrs, op):
		case attr.WholeBody:
			plan.wholeBody = attr.Name
		default:
			plan.bodyAttributes = append(plan.bodyAttributes, attr.Name)
		}
	}
	for _, block := range config.Blocks {
		plan.bodyAttributes = append(plan.bodyAttributes, block.Name)
	}
	if plan.wholeBody != "" {
		plan.bodyAttributes = nil
	}
	return plan, ""
}

// planLifecycleRequest plans the parameters of op like planRequest does, but
// the request may ignore Required attributes, and the body is left to the
// caller.
func planLifecycleRequest(op ir.OperationMappingIR, attrs []ir.AttributeIR) (requestPlan, string) {
	plan := requestPlan{crudOperationPlan: crudOperationPlan{
		method:           strings.ToUpper(strings.TrimSpace(op.Method)),
		template:         strings.TrimSpace(op.PathTemplate),
		errorMappings:    errorMappingDescriptions(op.ErrorMappings),
		responseEnvelope: op.ResponseEnvelope,
		// successCodes stays empty, so every 2xx status is a success. Specs
		// often declare one success status and the API returns another, and an
		// error after the API did its work would invite the practitioner to
		// do it again.
	}}
	if plan.method == "" || plan.template == "" {
		return requestPlan{}, "it has no operation to call"
	}
	if len(op.FormDataParams) > 0 {
		return requestPlan{}, "its request sends form data, and this kind of construct can only send JSON"
	}
	if op.BodySchema != nil {
		if transformer.RequestBodyKind(op.MediaType) != "json" {
			return requestPlan{}, fmt.Sprintf("its request body is %s, and this kind of construct can only send JSON", op.MediaType)
		}
		plan.hasBody = true
		plan.bodyEncoding = bodyJSON
	}
	for _, placeholder := range pathPlaceholders(plan.template) {
		sub, ok := resolveDataSourcePathSubstitution(attrs, placeholder)
		if !ok {
			return requestPlan{}, fmt.Sprintf("no string, number or boolean attribute corresponds to the path parameter %q", placeholder)
		}
		plan.subs = append(plan.subs, sub)
	}
	for _, params := range []struct {
		in   string
		from []ir.ParamIR
		to   *[]paramSubstitution
	}{
		{"query", op.QueryParams, &plan.queryParams},
		{"header", op.HeaderParams, &plan.headerParams},
		{"cookie", op.CookieParams, &plan.cookieParams},
	} {
		for _, p := range params.from {
			subs, ok := resolveParamSubstitutions(parameterCandidates(attrs, p), []ir.ParamIR{p})
			if !ok {
				return requestPlan{}, fmt.Sprintf("no attribute of a suitable type corresponds to the required %s parameter %q", params.in, p.Name)
			}
			*params.to = append(*params.to, subs...)
		}
	}
	applySecurityRequirements(&plan.crudOperationPlan, op.SecurityRequirements)
	return plan, ""
}

// parameterCandidates returns the attributes that can supply a parameter. The
// attribute that was created for it is the only candidate. Other attributes can
// have its name, in Terraform or on the wire: names that collide are numbered,
// and a body property of the same name gets an attribute with another name.
// Without such an attribute, one that is named after the parameter is the only
// candidate, unless it was created for another parameter.
func parameterCandidates(attrs []ir.AttributeIR, p ir.ParamIR) []ir.AttributeIR {
	name := transformer.SanitizeAttributeName(p.Name)
	for _, matches := range []func(ir.AttributeIR) bool{
		func(a ir.AttributeIR) bool { return a.Parameter == p.Name },
		func(a ir.AttributeIR) bool { return a.Parameter == "" && a.Name == name },
	} {
		if i := slices.IndexFunc(attrs, matches); i >= 0 {
			return attrs[i : i+1]
		}
	}
	return attrs
}

// isParameterAttribute reports whether attr, which is one of attrs, stands for
// a parameter of op. Such an attribute is not a property of the request body,
// even when its parameter cannot be sent. Its name only tells if no attribute
// was created for the parameter.
func isParameterAttribute(attr ir.AttributeIR, attrs []ir.AttributeIR, op ir.OperationMappingIR) bool {
	if attr.Parameter != "" {
		return true
	}
	named := func(name string) bool {
		return transformer.SanitizeAttributeName(name) == attr.Name &&
			!slices.ContainsFunc(attrs, func(a ir.AttributeIR) bool { return a.Parameter == name })
	}
	if slices.ContainsFunc(pathPlaceholders(op.PathTemplate), named) {
		return true
	}
	for _, params := range [][]ir.ParamIR{op.PathParams, op.QueryParams, op.HeaderParams, op.CookieParams} {
		if slices.ContainsFunc(params, func(p ir.ParamIR) bool { return named(p.Name) }) {
			return true
		}
	}
	return false
}

// sends reports whether a parameter of the request takes its value from attr.
func (p requestPlan) sends(attr ir.AttributeIR) bool {
	return slices.Contains(p.parameterFields(), naming.GoFieldName(attr.Name))
}

// parameterFields returns the model fields that supply the request's
// parameters.
func (p requestPlan) parameterFields() []string {
	params := p.params()
	fields := make([]string, 0, len(p.subs)+len(params))
	for _, sub := range p.subs {
		fields = append(fields, sub.field)
	}
	for _, param := range params {
		fields = append(fields, param.field)
	}
	return fields
}

// params returns the parameters other than the path's.
func (p requestPlan) params() []paramSubstitution {
	return slices.Concat(p.queryParams, p.headerParams, p.cookieParams)
}

// needsStrconv reports whether a parameter has to be formatted.
func (p requestPlan) needsStrconv() bool {
	return slices.ContainsFunc(p.subs, func(s pathSubstitution) bool { return s.primitive != ir.TypeString }) ||
		slices.ContainsFunc(p.params(), func(s paramSubstitution) bool { return s.primitive != ir.TypeString })
}

// modelBodyStmts emits the statements that encode the request body from the
// model in modelVar, and returns the body's reader.
func (p requestPlan) modelBodyStmts(summary, modelVar string) ([]ast.Stmt, ast.Expr) {
	if !p.hasBody {
		return nil, nil
	}
	helper, names, content := "requestBody", p.bodyAttributes, ast.Expr(astgen.Ident("body"))
	if p.wholeBody != "" {
		helper, names = "modelValues", []string{p.wholeBody}
		content = astgen.IndexExpr(content, astgen.Lit(p.wholeBody))
	}
	args := append([]ast.Expr{astgen.Ident(modelVar)}, stringLits(names)...)
	return append([]ast.Stmt{
		astgen.Assign(
			[]ast.Expr{astgen.Ident("body"), astgen.Ident("err")},
			[]ast.Expr{astgen.Call(astgen.Ident(helper), args...)},
		),
		errCheckStmt(summary, "Could not build request body: %s"),
	}, marshalBodyStmts(summary, content)...), bodyReader()
}

// stringLits returns string literals with the given values.
func stringLits(values []string) []ast.Expr {
	lits := make([]ast.Expr, len(values))
	for i, value := range values {
		lits[i] = astgen.Lit(value)
	}
	return lits
}

// marshalBodyStmts emits the statements that encode content as the JSON
// request body that bodyReader reads.
func marshalBodyStmts(summary string, content ast.Expr) []ast.Stmt {
	return []ast.Stmt{
		astgen.Assign(
			[]ast.Expr{astgen.Ident("payload"), astgen.Ident("err")},
			[]ast.Expr{astgen.Call(astgen.QualExpr("json", "Marshal"), content)},
		),
		errCheckStmt(summary, "Could not encode request body: %s"),
	}
}

func bodyReader() ast.Expr {
	return astgen.Call(astgen.QualExpr("bytes", "NewReader"), astgen.Ident("payload"))
}
