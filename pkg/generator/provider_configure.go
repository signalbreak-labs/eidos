package generator

import (
	"fmt"
	"go/ast"
	"go/token"
	"slices"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/generator/astgen"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/naming"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// This file builds the part of the generated provider's Configure method that
// turns the decoded configuration into an API client, and the functions it
// uses. The credentials are handled in provider_auth.go.

// EndpointAttribute is the provider argument that overrides the base URL.
const EndpointAttribute = "endpoint"

// exampleEndpoint is a value for EndpointAttribute in examples.
const exampleEndpoint = "https://api.example.com"

// RemoveEndpoint removes the endpoint argument from the provider's schema.
func RemoveEndpoint(pir *ir.ProviderIR) {
	pir.ConfigSchema.Attributes = slices.DeleteFunc(slices.Clone(pir.ConfigSchema.Attributes), func(a ir.AttributeIR) bool {
		return a.Name == EndpointAttribute
	})
}

// ProviderUsesClient reports whether any construct of the provider makes
// requests with the generated API client.
func ProviderUsesClient(pir ir.ProviderIR) bool {
	return AnyResourceWired(pir.Resources) ||
		AnyDataSourceWired(pir.DataSources) ||
		AnyEphemeralWired(pir.EphemeralResources) ||
		AnyActionWired(pir.Actions) ||
		AnyListResourceWired(usableListResources(&pir))
}

// clientConfigureStmts emits the statements that build the API client from
// config and hand it to the provider's constructs, and adds the imports and
// functions they need to f.
func clientConfigureStmts(f *astgen.File, pir ir.ProviderIR) ([]ast.Stmt, error) {
	f.AddImport("github.com/hashicorp/terraform-plugin-framework/attr", "attr")
	f.AddImport("github.com/hashicorp/terraform-plugin-framework/diag", "diag")
	f.AddImport("github.com/hashicorp/terraform-plugin-framework/path", "path")
	f.AddImport("github.com/hashicorp/terraform-plugin-log/tflog", "tflog")

	var stmts []ast.Stmt
	for _, a := range providerConfigAttributes(pir) {
		stmts = append(stmts, astgen.ExprStmt(astgen.Call(
			astgen.Ident("requireKnown"),
			astgen.UnaryPtr(respDiagnostics()),
			astgen.Lit(a.Name),
			configField(naming.GoFieldName(a.Name)),
		)))
	}
	stmts = append(stmts,
		returnIfErrors(),
		astgen.AssignSingle(astgen.Ident("opts"), astgen.CompositeLit(
			astgen.SliceType(astgen.QualExpr("client", "ClientOption")),
			astgen.Call(astgen.QualExpr("client", "WithUserAgent"), userAgentExpr(pir)),
			astgen.Call(astgen.QualExpr("client", "WithTrace"), astgen.Ident("traceRequest")),
		)),
	)
	if providerHasEndpointAttr(pir) {
		stmts = append(stmts, endpointStmt())
	}

	// generator.yaml `auth:` env-var hints become fallbacks for unset
	// credential attributes, read before the credentials are used.
	envStmts, err := authEnvFallbackStmts(pir.SecurityIR.Schemes)
	if err != nil {
		return nil, err
	}
	if len(envStmts) > 0 {
		f.AddImport("os", "")
		stmts = append(stmts, envStmts...)
	}
	authStmts, err := authConfigureStmts(pir.SecurityIR.Schemes)
	if err != nil {
		return nil, err
	}
	if len(authStmts) > 0 {
		stmts = append(stmts, authStmts...)
		stmts = append(stmts, returnIfErrors())
	}
	missing, err := missingCredentialsStmt(pir.SecurityIR)
	if err != nil {
		return nil, err
	}
	// The global security requirements are OR'd alternatives (any one
	// suffices). Hand them to the client so requests without a per-operation
	// selection apply the first fully configured alternative rather than every
	// configured scheme.
	if len(pir.SecurityIR.DefaultRequirements) > 0 && len(authStmts) > 0 {
		stmts = append(stmts, appendOpt(astgen.Call(
			astgen.QualExpr("client", "WithDefaultSecurity"),
			securityAlternativesArgs(securityAlternatives(pir.SecurityIR.DefaultRequirements))...,
		)))
	}
	stmts = append(stmts, loggingConfigureStmts(pir)...)
	stmts = append(stmts, tlsConfigureStmts(pir)...)
	stmts = append(stmts, astgen.AssignSingle(astgen.Ident("c"), astgen.Call(
		astgen.QualExpr("client", "New"),
		astgen.Ellipsis(astgen.Ident("opts")),
	)))
	if missing != nil {
		stmts = append(stmts, missing)
	}
	for _, field := range []string{"DataSourceData", "ResourceData", "EphemeralResourceData", "ActionData", "ListResourceData"} {
		stmts = append(stmts, astgen.AssignStmt(
			[]ast.Expr{astgen.Selector(astgen.Ident("resp"), field)},
			[]ast.Expr{astgen.Ident("c")},
			token.ASSIGN,
		))
	}
	return stmts, nil
}

func respDiagnostics() ast.Expr {
	return astgen.Selector(astgen.Ident("resp"), "Diagnostics")
}

func returnIfErrors() ast.Stmt {
	return astgen.If(astgen.Call(astgen.Selector(respDiagnostics(), "HasError")), astgen.Return())
}

// appendOpt emits opts = append(opts, opt).
func appendOpt(opt ast.Expr) ast.Stmt {
	return astgen.AssignStmt(
		[]ast.Expr{astgen.Ident("opts")},
		[]ast.Expr{astgen.Call(astgen.Ident("append"), astgen.Ident("opts"), opt)},
		token.ASSIGN,
	)
}

// userAgentExpr returns the User-Agent the provider sends:
// "terraform-provider-<name>/<version>" or the one configured in
// generator.yaml, in which {version} stands for the provider's version. The
// version is only known at run time, when the release build has set it.
func userAgentExpr(pir ir.ProviderIR) ast.Expr {
	userAgent := pir.ClientIR.UserAgent
	if userAgent == "" {
		userAgent = "terraform-provider-" + providerTypeName(pir) + "/{version}"
	}
	var expr ast.Expr
	add := func(operand ast.Expr) {
		if expr == nil {
			expr = operand
		} else {
			expr = astgen.Binary(expr, token.ADD, operand)
		}
	}
	for i, text := range strings.Split(userAgent, "{version}") {
		if i > 0 {
			add(astgen.Selector(astgen.Ident("p"), "version"))
		}
		if text != "" {
			add(astgen.Lit(text))
		}
	}
	return expr
}

// endpointStmt emits the statement that makes the endpoint attribute the base
// URL.
func endpointStmt() ast.Stmt {
	endpoint := configField("Endpoint")
	value := astgen.Call(astgen.Selector(endpoint, "ValueString"))
	return astgen.If(
		astgen.Unary(token.NOT, astgen.Call(astgen.Selector(endpoint, "IsNull"))),
		&ast.IfStmt{
			Init: astgen.AssignSingle(astgen.Ident("err"), astgen.Call(astgen.QualExpr("client", "ValidateBaseURL"), value)),
			Cond: astgen.NotEqual(astgen.Ident("err"), astgen.Nil()),
			Body: astgen.Block(
				astgen.ExprStmt(astgen.Call(
					astgen.Selector(respDiagnostics(), "AddAttributeError"),
					astgen.Call(astgen.QualExpr("path", "Root"), astgen.Lit(EndpointAttribute)),
					astgen.Lit("Invalid endpoint"),
					astgen.Call(astgen.Selector(astgen.Ident("err"), "Error")),
				)),
				astgen.Return(),
			),
		},
		appendOpt(astgen.Call(astgen.QualExpr("client", "WithBaseURL"), value)),
	)
}

// clientConfigureDecls returns the functions that clientConfigureStmts uses,
// with their doc comments.
func clientConfigureDecls() []documentedDecl {
	unknownDetail := "The provider cannot be configured because the value of its %q argument is not known yet. " +
		"It may depend on a resource that has not been applied: apply that first (for example with -target), " +
		"or set the argument to a value that does not depend on it."
	prefix, suffix, _ := strings.Cut(unknownDetail, "%q")

	field := func(name, value string) ast.Expr {
		return astgen.KeyValueExpr(astgen.Lit(name), astgen.Selector(astgen.Ident("t"), value))
	}
	fields := astgen.Ident("fields")
	return []documentedDecl{
		{
			doc: "requireKnown reports an error when a configuration value is unknown. Ignoring it instead would silently " +
				"send requests to the default endpoint or without credentials.",
			decl: astgen.FuncDeclFull("requireKnown",
				astgen.Params(
					astgen.Field("diags", astgen.StarExpr(astgen.QualExpr("diag", "Diagnostics")), ""),
					astgen.Field("name", astgen.Ident("string"), ""),
					astgen.Field("value", astgen.QualExpr("attr", "Value"), ""),
				),
				astgen.Results(),
				astgen.Block(astgen.If(
					astgen.Call(astgen.Selector(astgen.Ident("value"), "IsUnknown")),
					astgen.ExprStmt(astgen.Call(
						astgen.Selector(astgen.Ident("diags"), "AddAttributeError"),
						astgen.Call(astgen.QualExpr("path", "Root"), astgen.Ident("name")),
						astgen.Lit("Unknown provider configuration value"),
						astgen.Binary(
							astgen.Binary(astgen.Lit(prefix), token.ADD, astgen.Ident("name")),
							token.ADD, astgen.Lit(suffix),
						),
					)),
				)),
			),
		},
		{
			doc: "traceRequest logs an attempt to send an API request for TF_LOG=DEBUG. Headers and bodies are left out, " +
				"and the URL has its credentials and query values removed.",
			decl: astgen.FuncDeclFull("traceRequest",
				astgen.Params(
					astgen.Field("ctx", astgen.QualExpr("context", "Context"), ""),
					astgen.Field("t", astgen.QualExpr("client", "RequestTrace"), ""),
				),
				astgen.Results(),
				astgen.Block(
					astgen.AssignSingle(fields, astgen.CompositeLit(
						astgen.MapType(astgen.Ident("string"), astgen.Ident("any")),
						field("method", "Method"),
						field("url", "URL"),
						field("attempt", "Attempt"),
						field("status", "StatusCode"),
						astgen.KeyValueExpr(
							astgen.Lit("duration_ms"),
							astgen.Call(astgen.Selector(astgen.Selector(astgen.Ident("t"), "Duration"), "Milliseconds")),
						),
					)),
					astgen.If(
						astgen.NotEqual(astgen.Selector(astgen.Ident("t"), "Err"), astgen.Nil()),
						astgen.AssignStmt(
							[]ast.Expr{astgen.IndexExpr(fields, astgen.Lit("error"))},
							[]ast.Expr{astgen.Call(astgen.Selector(astgen.Selector(astgen.Ident("t"), "Err"), "Error"))},
							token.ASSIGN,
						),
					),
					astgen.ExprStmt(astgen.Call(
						astgen.QualExpr("tflog", "Debug"), astgen.Ident("ctx"), astgen.Lit("API request"), fields,
					)),
				),
			),
		},
	}
}

// documentedDecl is a declaration with its doc comment.
type documentedDecl struct {
	doc  string
	decl ast.Decl
}

// missingCredentialsStmt emits a warning for a configuration that meets none of
// the API's default security alternatives. It returns nil when there is nothing
// the practitioner could be told to set: no default security, one that allows
// anonymous access, or no alternative whose schemes are all supported.
//
// It is a warning because the operations in use may not need credentials.
func missingCredentialsStmt(security ir.SecurityIR) (ast.Stmt, error) {
	schemes := make(map[string]ir.SecuritySchemeIR, len(security.Schemes))
	for _, scheme := range security.Schemes {
		schemes[scheme.Name] = scheme
	}
	var choices []string
	for _, alternative := range securityAlternatives(security.DefaultRequirements) {
		var attrs []string
		supported := true
		for _, name := range alternative {
			scheme, declared := schemes[name]
			if !declared {
				supported = false
				break
			}
			auth, err := schemeAuthFor(scheme, security.Schemes)
			if err != nil {
				return nil, err
			}
			if auth == nil {
				supported = false
				break
			}
			attrs = append(attrs, auth.describe())
		}
		if len(alternative) == 0 {
			return nil, nil
		}
		if supported {
			choices = append(choices, strings.Join(attrs, " and "))
		}
	}
	if len(choices) == 0 {
		return nil, nil
	}
	return astgen.If(
		astgen.Unary(token.NOT, astgen.Call(astgen.Selector(astgen.Ident("c"), "DefaultSecuritySatisfied"))),
		addWarningStmt("Missing API credentials", astgen.Lit(fmt.Sprintf(
			"The API requires credentials for most requests, but they are not configured, so requests may be refused. Set %s.",
			strings.Join(choices, ", or ")))),
	), nil
}
