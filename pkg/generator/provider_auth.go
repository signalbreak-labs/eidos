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
	"github.com/signalbreak-labs/eidos/pkg/transformer"
)

// This file builds the auth-wiring half of the generated provider Configure
// method. The generated internal/client package ships ready-made request
// interceptors (APIKeyAuth, BasicAuth, BearerAuth, OAuth2ClientCredentials) and
// the transformer maps each security scheme to the provider-config attributes a
// practitioner sets to authenticate (transformer.MapSecuritySchemeToProviderConfig).
// authConfigureStmts connects the two: it emits the AST that reads the decoded
// auth config fields and appends the matching client.WithSchemeInterceptor(...)
// option (keyed by the OpenAPI security scheme name) to the client options
// slice (opts) built by Configure.
//
// The config attribute names are not duplicated here: each scheme is run through
// transformer.MapSecuritySchemeToProviderConfig (the single source of truth) and
// the returned attribute names are translated to model field names via
// goFieldName, so a future change to the attribute-naming mapping propagates
// without a second edit site.
//
// Only scheme types with a generated interceptor are wired (apiKey, HTTP basic,
// HTTP bearer, OAuth2 client_credentials/password/authorization_code, OpenID
// Connect). The OAuth2 implicit flow has no generated interceptor — it requires
// an interactive browser redirect and is deprecated in OAuth 2.1 — and still
// surfaces its config attributes via the transformer mapping but contributes no
// interceptor here, staying fail-loud at runtime. The authorization_code flow
// is wired through its non-interactive refresh path only: the practitioner
// supplies a refresh_token obtained out-of-band and the provider refreshes it
// via the token URL.

// authConfigureStmts builds the AST statements that construct request
// interceptors from the decoded provider config and append them to the opts
// slice. It is emitted inside the Configure method's client-construction
// branch. Each interceptor is guarded on its credentials being set (unknown
// values have been rejected by then), and a scheme with only some of them set
// is reported instead of sending empty ones. Each interceptor is registered as a
// scheme interceptor keyed by its OpenAPI security scheme name, so a
// per-operation client.WithSchemes(...) request option can apply exactly that
// scheme (per-operation AND resolution). Returns nil when no scheme yields a
// supported interceptor, so providers without authenticatable schemes emit no
// dead auth code.
func authConfigureStmts(schemes []ir.SecuritySchemeIR) ([]ast.Stmt, error) {
	var stmts []ast.Stmt
	for _, scheme := range schemes {
		auth, err := schemeAuthFor(scheme, schemes)
		if err != nil {
			return nil, err
		}
		if auth == nil {
			// The scheme exposes provider config attributes (emitted by the
			// transformer) but has no generated interceptor — the OAuth2 implicit
			// flow (interactive redirect, deprecated in OAuth 2.1) or the
			// degenerate no-flows OAuth2 surface. Surface a runtime warning so a
			// practitioner who configures the scheme's attributes is not silently
			// left unauthenticated (fail-loud, per the generation principles),
			// rather than emitting nothing and quietly sending unauthenticated
			// requests.
			stmts = append(stmts, unsupportedAuthSchemeWarning(scheme))
			continue
		}
		stmts = append(stmts, auth.configureStmt(scheme, schemes))
	}
	return stmts, nil
}

// authEnvFallbackStmts builds the Configure statements that fall back to the
// environment variables named by generator.yaml `auth:` entries (env_var,
// client_id_env, client_secret_env) when the practitioner leaves the matching
// provider-config attribute unset:
//
//	if config.BearerToken.IsNull() {
//		if v := os.Getenv("MY_API_KEY"); v != "" {
//			config.BearerToken = types.StringValue(v)
//		}
//	}
//
// The fallbacks run before the interceptor guards so an env-sourced credential
// authenticates exactly like a configured one. A config value (even an empty
// string) always wins over the environment. The binding table is
// transformer.AuthEnvVarBindings, which also documents the variable on the
// attribute's description. Attributes the scheme mapping does not expose (or
// that an earlier scheme already claimed) are skipped, and each attribute is
// bound at most once — the first scheme in declaration order wins.
func authEnvFallbackStmts(schemes []ir.SecuritySchemeIR) ([]ast.Stmt, error) {
	var stmts []ast.Stmt
	bound := map[string]bool{}
	for _, scheme := range schemes {
		attrs, err := transformer.MapSecuritySchemeToProviderConfig(scheme, schemes)
		if err != nil {
			return nil, err
		}
		byName := make(map[string]ir.AttributeIR, len(attrs))
		for _, a := range attrs {
			byName[a.Name] = a
		}
		for _, b := range transformer.AuthEnvVarBindings(scheme, schemes) {
			field, ok := authFieldName(byName, b.Attribute)
			if !ok || bound[field] {
				continue
			}
			bound[field] = true
			stmts = append(stmts, envFallbackStmt(field, b.EnvVar))
		}
	}
	return stmts, nil
}

// envFallbackStmt returns the guarded assignment of an environment variable's
// value to config.<field> when the field is null.
func envFallbackStmt(field, envVar string) ast.Stmt {
	v := astgen.Ident("v")
	inner := &ast.IfStmt{
		Init: astgen.AssignSingle(v, astgen.Call(astgen.QualExpr("os", "Getenv"), astgen.Lit(envVar))),
		Cond: astgen.Binary(astgen.Ident("v"), token.NEQ, astgen.Lit("")),
		Body: astgen.Block(astgen.AssignStmt(
			[]ast.Expr{configField(field)},
			[]ast.Expr{astgen.Call(astgen.QualExpr("types", "StringValue"), astgen.Ident("v"))},
			token.ASSIGN,
		)),
	}
	return astgen.If(astgen.Call(astgen.Selector(configField(field), "IsNull")), inner)
}

// unsupportedAuthSchemeWarning returns the runtime Configure warning emitted
// for a security scheme that contributes no interceptor. The detail is baked in
// as a string literal at generation time (no runtime fmt dependency).
func unsupportedAuthSchemeWarning(scheme ir.SecuritySchemeIR) ast.Stmt {
	detail := fmt.Sprintf(
		"Security scheme %q (type %s) is declared in the OpenAPI spec and exposes provider config attributes, "+
			"but eidos has no generated interceptor for it, so requests will not be authenticated by this scheme. "+
			"Supported schemes: API key, HTTP basic, HTTP bearer, OAuth2 (client_credentials, password, "+
			"authorization_code via a practitioner-supplied refresh_token), and OpenID Connect. "+
			"The OAuth2 implicit flow is intentionally unsupported: it requires an interactive browser "+
			"redirect and is deprecated in OAuth 2.1.",
		scheme.Name, scheme.Type,
	)
	return addWarningStmt("Unsupported authentication scheme", astgen.Lit(detail))
}

// schemeAuth is how a security scheme is wired in Configure.
type schemeAuth struct {
	// credentials are the names of the attributes the scheme needs. All of them
	// must be set or, when anyCredential is true, at least one.
	credentials   []string
	anyCredential bool
	// prepare computes values that interceptor, the scheme's request
	// interceptor, uses.
	prepare     []ast.Stmt
	interceptor ast.Expr
}

// describe names the attributes to set to configure the scheme.
func (a *schemeAuth) describe() string { return strings.Join(a.credentials, " and ") }

// isSet returns the expression that is true when the practitioner set the
// credential.
func isSet(credential string) ast.Expr { return configFieldNonNull(naming.GoFieldName(credential)) }

// configureStmt emits the registration of the scheme's interceptor, guarded on
// its credentials being set. The interceptor is registered under the scheme's
// name, by which client.WithSchemes and client.WithSecurityAlternatives select
// it. Having only some of the credentials is an error, or a warning when
// another scheme uses the same attributes and may be the one that is meant.
func (a *schemeAuth) configureStmt(scheme ir.SecuritySchemeIR, allSchemes []ir.SecuritySchemeIR) ast.Stmt {
	all, some := isSet(a.credentials[0]), isSet(a.credentials[0])
	for _, credential := range a.credentials[1:] {
		all = astgen.Binary(all, token.LAND, isSet(credential))
		some = astgen.Binary(some, token.LOR, isSet(credential))
	}
	body := append([]ast.Stmt{}, a.prepare...)
	body = append(body, appendOpt(astgen.Call(
		astgen.QualExpr("client", "WithSchemeInterceptor"), astgen.Lit(scheme.Name), a.interceptor,
	)))
	if a.anyCredential {
		return astgen.If(some, body...)
	}
	stmt := astgen.If(all, body...)
	if len(a.credentials) > 1 {
		report := "AddError"
		if sharesAttribute(a.credentials, scheme, allSchemes) {
			report = "AddWarning"
		}
		stmt.Else = astgen.If(some, astgen.ExprStmt(astgen.Call(
			astgen.Selector(respDiagnostics(), report),
			astgen.Lit("Incomplete API credentials"),
			astgen.Lit(fmt.Sprintf(
				"Security scheme %q needs %s, but only some of them are set, so requests are not authenticated with it.",
				scheme.Name, a.describe())),
		)))
	}
	return stmt
}

// sharesAttribute reports whether another scheme than scheme uses one of the
// attributes.
func sharesAttribute(attributes []string, scheme ir.SecuritySchemeIR, allSchemes []ir.SecuritySchemeIR) bool {
	for _, other := range allSchemes {
		if other.Name == scheme.Name {
			continue
		}
		// A scheme that cannot be mapped is reported when it is wired.
		attrs, err := transformer.MapSecuritySchemeToProviderConfig(other, allSchemes)
		if err != nil {
			continue
		}
		for _, a := range attrs {
			if slices.Contains(attributes, a.Name) {
				return true
			}
		}
	}
	return false
}

// schemeAuthFor returns how a security scheme is wired. allSchemes is the full
// scheme list the provider exposes, so a bearer or API key scheme can resolve
// its (possibly scheme-qualified) config attribute name. It returns nil (no
// error) when the scheme has no generated interceptor or lacks the config
// attributes needed to build one.
func schemeAuthFor(scheme ir.SecuritySchemeIR, allSchemes []ir.SecuritySchemeIR) (*schemeAuth, error) {
	attrs, err := transformer.MapSecuritySchemeToProviderConfig(scheme, allSchemes)
	if err != nil {
		return nil, err
	}
	byName := make(map[string]ir.AttributeIR, len(attrs))
	for _, a := range attrs {
		byName[a.Name] = a
	}

	var auth *schemeAuth
	switch scheme.Type {
	case ir.SecuritySchemeAPIKey:
		auth = apiKeyAuth(scheme, allSchemes)
	case ir.SecuritySchemeHTTP:
		auth = httpAuth(scheme, allSchemes)
	case ir.SecuritySchemeOAuth2:
		auth = oauth2Auth(scheme, byName)
	case ir.SecuritySchemeOpenIDConnect:
		auth = openIDConnectAuth(scheme, byName)
	}
	if auth == nil {
		return nil, nil
	}
	for _, credential := range auth.credentials {
		if _, ok := byName[credential]; !ok {
			return nil, nil
		}
	}
	return auth, nil
}

// configValue returns config.<Field>.ValueString() for an attribute.
func configValue(attribute string) ast.Expr {
	return configFieldValueString(naming.GoFieldName(attribute))
}

// apiKeyAuth wires a client.APIKeyAuth interceptor. The key location and
// header/query/cookie name are those of apiKeyLocation. The config attribute
// name is resolved through transformer.APIKeyAttributeName so a multi-apiKey
// spec reads each scheme's qualified attribute (e.g. the scheme name) instead
// of assuming a single "api_key".
func apiKeyAuth(scheme ir.SecuritySchemeIR, allSchemes []ir.SecuritySchemeIR) *schemeAuth {
	attribute := transformer.APIKeyAttributeName(scheme, allSchemes)
	in, name := apiKeyLocation(scheme)
	return &schemeAuth{
		credentials: []string{attribute},
		interceptor: astgen.Call(
			astgen.QualExpr("client", "APIKeyAuth"), configValue(attribute), astgen.Lit(in), astgen.Lit(name),
		),
	}
}

// apiKeyLocation returns where an API key goes. The defaults (header /
// X-API-Key) match transformer.mapAPIKey.
func apiKeyLocation(scheme ir.SecuritySchemeIR) (in, name string) {
	return stringOr(scheme.In, "header"), stringOr(scheme.NameField, "X-API-Key")
}

// httpAuth wires a BasicAuth or BearerAuth interceptor based on the HTTP
// scheme. Either half of basic credentials may be empty: APIs take a token as
// the user name without a password or the other way around. The bearer
// attribute name is resolved through transformer.BearerTokenAttributeName so a
// multi-bearer spec reads each scheme's qualified attribute (e.g.
// account_token) instead of assuming a single "bearer_token".
func httpAuth(scheme ir.SecuritySchemeIR, allSchemes []ir.SecuritySchemeIR) *schemeAuth {
	// HTTP authentication scheme names are case-insensitive (RFC 9110).
	switch strings.ToLower(scheme.Scheme) {
	case "basic":
		return &schemeAuth{
			credentials:   []string{"username", "password"},
			anyCredential: true,
			interceptor:   astgen.Call(astgen.QualExpr("client", "BasicAuth"), configValue("username"), configValue("password")),
		}
	case "bearer":
		attribute := transformer.BearerTokenAttributeName(scheme, allSchemes)
		return &schemeAuth{
			credentials: []string{attribute},
			interceptor: astgen.Call(astgen.QualExpr("client", "BearerAuth"), configValue(attribute)),
		}
	default:
		return nil
	}
}

// oauth2Auth wires the OAuth2 interceptor matching the
// scheme's declared flow. When a scheme declares multiple flows the first in
// this priority order wins — client_credentials, password, authorization_code —
// so exactly one interceptor is registered per scheme (a second
// WithSchemeInterceptor for the same name would silently replace the first).
// A generator.yaml `auth:` flow selection (carried on the scheme as
// SelectedFlow) overrides the priority order when the scheme declares that
// flow; an override naming an undeclared flow falls back to the priority order
// (the mismatch is surfaced as a Warning by transformer.ApplyAuthOverrides at
// transform time). The implicit flow has no generated interceptor: it
// requires an interactive browser redirect and is deprecated in OAuth 2.1, so
// it contributes nothing here and stays fail-loud via
// unsupportedAuthSchemeWarning.
func oauth2Auth(scheme ir.SecuritySchemeIR, byName map[string]ir.AttributeIR) *schemeAuth {
	flows := scheme.Flows
	if flows == nil {
		return nil
	}
	switch selected := scheme.SelectedFlow; {
	case selected == "client_credentials" && flows.ClientCredentials != nil:
		return oauth2ClientCredentialsAuth(flows.ClientCredentials, byName)
	case selected == "password" && flows.Password != nil:
		return oauth2PasswordAuth(flows.Password, byName)
	case selected == "authorization_code" && flows.AuthorizationCode != nil:
		return oauth2AuthorizationCodeRefreshAuth(flows.AuthorizationCode, byName)
	case flows.ClientCredentials != nil:
		return oauth2ClientCredentialsAuth(flows.ClientCredentials, byName)
	case flows.Password != nil:
		return oauth2PasswordAuth(flows.Password, byName)
	case flows.AuthorizationCode != nil:
		return oauth2AuthorizationCodeRefreshAuth(flows.AuthorizationCode, byName)
	default:
		return nil
	}
}

// oauth2ClientCredentialsAuth wires an OAuth2ClientCredentials interceptor.
func oauth2ClientCredentialsAuth(flow *ir.OAuthFlowIR, byName map[string]ir.AttributeIR) *schemeAuth {
	tokenURL, prepare := oauth2TokenURLExpr(flow.TokenURL, byName)
	return &schemeAuth{
		credentials: []string{"client_id", "client_secret"},
		prepare:     prepare,
		interceptor: astgen.Call(
			astgen.QualExpr("client", "OAuth2ClientCredentials"),
			tokenURL, configValue("client_id"), configValue("client_secret"), oauth2ScopesExpr(byName),
		),
	}
}

// oauth2PasswordAuth wires an OAuth2Password interceptor for the resource owner
// password credentials flow. The client ID and secret are optional.
func oauth2PasswordAuth(flow *ir.OAuthFlowIR, byName map[string]ir.AttributeIR) *schemeAuth {
	tokenURL, prepare := oauth2TokenURLExpr(flow.TokenURL, byName)
	return &schemeAuth{
		credentials: []string{"username", "password"},
		prepare:     prepare,
		interceptor: astgen.Call(
			astgen.QualExpr("client", "OAuth2Password"),
			tokenURL, configValue("username"), configValue("password"),
			configValue("client_id"), configValue("client_secret"), oauth2ScopesExpr(byName),
		),
	}
}

// oauth2AuthorizationCodeRefreshAuth wires an OAuth2AuthorizationCodeRefresh
// interceptor: the non-interactive refresh path of the authorization_code flow.
// The initial authorization-code exchange requires an interactive browser
// redirect and must happen out-of-band; the practitioner supplies the resulting
// refresh token via the refresh_token config attribute and the provider
// refreshes it via the token URL. The client ID and secret are optional.
func oauth2AuthorizationCodeRefreshAuth(flow *ir.OAuthFlowIR, byName map[string]ir.AttributeIR) *schemeAuth {
	tokenURL, prepare := oauth2TokenURLExpr(flow.TokenURL, byName)
	return &schemeAuth{
		credentials: []string{"refresh_token"},
		prepare:     prepare,
		interceptor: astgen.Call(
			astgen.QualExpr("client", "OAuth2AuthorizationCodeRefresh"),
			tokenURL, configValue("refresh_token"),
			configValue("client_id"), configValue("client_secret"), oauth2ScopesExpr(byName),
		),
	}
}

// openIDConnectAuth wires an OpenIDConnect interceptor. The generated client
// discovers the token endpoint from the spec's OpenIDConnectURL (baked in),
// unless the practitioner overrides it with the oidc_token_url config attribute
// (unset, it decodes to ""); the token request itself uses the
// client_credentials grant with the configured client_id/client_secret.
func openIDConnectAuth(scheme ir.SecuritySchemeIR, byName map[string]ir.AttributeIR) *schemeAuth {
	return &schemeAuth{
		credentials: []string{"client_id", "client_secret"},
		interceptor: astgen.Call(
			astgen.QualExpr("client", "OpenIDConnect"),
			astgen.Lit(scheme.OpenIDConnectURL), configValue("oidc_token_url"),
			configValue("client_id"), configValue("client_secret"), oauth2ScopesExpr(byName),
		),
	}
}

// oauth2TokenURLExpr returns the expression for an OAuth2 flow's token URL and
// any preceding statements needed to compute it. specTokenURL is the token URL
// the spec declares for the flow ("" when undeclared): when non-empty it is
// baked in as the default and a practitioner-configured token_url attribute
// overrides it at runtime; when the spec omits the token URL the configured
// token_url attribute is the sole source.
func oauth2TokenURLExpr(specTokenURL string, byName map[string]ir.AttributeIR) (ast.Expr, []ast.Stmt) {
	tokenURLField, hasTokenAttr := authFieldName(byName, "token_url")

	if specTokenURL != "" && hasTokenAttr {
		// Bake in the spec's token URL as the default, then let the configured
		// token_url attribute override it when set.
		stmts := []ast.Stmt{
			astgen.AssignSingle(astgen.Ident("tokenURL"), astgen.Lit(specTokenURL)),
			astgen.If(
				configFieldNonNull(tokenURLField),
				astgen.AssignStmt(
					[]ast.Expr{astgen.Ident("tokenURL")},
					[]ast.Expr{configFieldValueString(tokenURLField)},
					token.ASSIGN,
				),
			),
		}
		return astgen.Ident("tokenURL"), stmts
	}
	if specTokenURL != "" {
		return astgen.Lit(specTokenURL), nil
	}
	if hasTokenAttr {
		return configFieldValueString(tokenURLField), nil
	}
	// No token URL available from spec or config. mapOAuth2 always emits a
	// token_url attribute for the token-fetching flows, so this is unreachable
	// in practice; emit an empty literal so a token request fails loudly with a
	// clear client error rather than silently sending an unauthenticated request.
	return astgen.Lit(""), nil
}

// oauth2ScopesExpr returns the expression for the OAuth2 scopes argument. When
// the scheme exposes a scopes config attribute it is parsed from the
// space-separated practitioner input via client.ParseScopes; otherwise nil is
// passed (no scopes requested).
func oauth2ScopesExpr(byName map[string]ir.AttributeIR) ast.Expr {
	scopesField, ok := authFieldName(byName, "scopes")
	if !ok {
		return astgen.Nil()
	}
	return astgen.Call(
		astgen.QualExpr("client", "ParseScopes"),
		configFieldValueString(scopesField),
	)
}

// authFieldName resolves the Go model field name for a named auth config
// attribute produced by transformer.MapSecuritySchemeToProviderConfig. It
// returns ok=false when the attribute is absent, so callers can skip building
// an interceptor that would read a non-existent field.
func authFieldName(byName map[string]ir.AttributeIR, attr string) (string, bool) {
	a, ok := byName[attr]
	if !ok {
		return "", false
	}
	return naming.GoFieldName(a.Name), true
}

// configField returns the config.<field> selector expression.
func configField(field string) *ast.SelectorExpr {
	return astgen.Selector(astgen.Ident("config"), field)
}

// configFieldNonNull returns the guard expression !config.<field>.IsNull(), used
// to skip what the practitioner left unset. Configure has rejected unknown
// values before.
func configFieldNonNull(field string) ast.Expr {
	return astgen.Unary(token.NOT, astgen.Call(astgen.Selector(configField(field), "IsNull")))
}

// configFieldValueString returns the config.<field>.ValueString() call
// expression used to feed a typed config value into an interceptor.
func configFieldValueString(field string) *ast.CallExpr {
	return astgen.Call(astgen.Selector(configField(field), "ValueString"))
}
