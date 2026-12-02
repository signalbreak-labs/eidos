package transformer

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// MapSecuritySchemeToProviderConfig maps a normalized OpenAPI security scheme to
// the provider-level configuration attributes a practitioner must set to
// authenticate. The mapping follows PROJECT_DESIGN.md Section 11.
//
// All generated attributes are Optional by default; required credentials are
// enforced at runtime by the generated client based on the configured scheme.
//
// allSchemes is the full normalized scheme list the provider exposes, so a
// bearer scheme can qualify its config attribute name when the spec declares
// several bearer schemes (see BearerTokenAttributeName) instead of collapsing
// them all onto "bearer_token".
//
// This function uses the canonical ir package types
// (ir.SecuritySchemeIR, ir.AttributeIR, ir.SchemaIR) rather than package-local
// shadow types, consistent with the rest of the transformer package.
func MapSecuritySchemeToProviderConfig(scheme ir.SecuritySchemeIR, allSchemes []ir.SecuritySchemeIR) ([]ir.AttributeIR, error) {
	var (
		attrs []ir.AttributeIR
		err   error
	)
	switch scheme.Type {
	case ir.SecuritySchemeAPIKey:
		attrs = mapAPIKey(scheme, allSchemes)
	case ir.SecuritySchemeHTTP:
		attrs, err = mapHTTP(scheme, allSchemes)
	case ir.SecuritySchemeOAuth2:
		attrs, err = mapOAuth2(scheme)
	case ir.SecuritySchemeOpenIDConnect:
		attrs = mapOpenIDConnect(scheme)
	default:
		return nil, fmt.Errorf("unsupported security scheme type %q", scheme.Type)
	}
	if err != nil {
		return nil, err
	}
	documentEnvVarFallbacks(attrs, AuthEnvVarBindings(scheme, allSchemes))
	return attrs, nil
}

// AuthEnvVarBinding names an environment variable the generated provider's
// Configure reads as the fallback value of a provider-config auth attribute
// when the practitioner leaves the attribute unset.
type AuthEnvVarBinding struct {
	Attribute string
	EnvVar    string
}

// AuthEnvVarBindings returns the environment-variable fallbacks a security
// scheme declares through its generator.yaml `auth:` entry (carried on the
// scheme by ApplyAuthOverrides), keyed by the provider-config attribute each
// one feeds. It is the single source of truth shared by the attribute
// descriptions (MapSecuritySchemeToProviderConfig) and the generated Configure
// wiring, so the documented variable is always the one the provider reads:
//
//   - apiKey: env_var -> the API key attribute (api_key or the qualified name)
//   - HTTP bearer: env_var -> the bearer token attribute
//   - HTTP basic: env_var -> password
//   - OAuth2: client_id_env -> client_id, client_secret_env -> client_secret,
//     and env_var -> refresh_token for the authorization_code flow
//   - OpenID Connect: client_id_env -> client_id, client_secret_env ->
//     client_secret
//
// Bindings are returned in a fixed order so generation stays deterministic.
func AuthEnvVarBindings(scheme ir.SecuritySchemeIR, allSchemes []ir.SecuritySchemeIR) []AuthEnvVarBinding {
	var out []AuthEnvVarBinding
	add := func(attr, env string) {
		if env = strings.TrimSpace(env); env != "" {
			out = append(out, AuthEnvVarBinding{Attribute: attr, EnvVar: env})
		}
	}
	switch scheme.Type {
	case ir.SecuritySchemeAPIKey:
		add(APIKeyAttributeName(scheme, allSchemes), scheme.EnvVar)
	case ir.SecuritySchemeHTTP:
		switch strings.ToLower(scheme.Scheme) {
		case "bearer":
			add(BearerTokenAttributeName(scheme, allSchemes), scheme.EnvVar)
		case "basic":
			add("password", scheme.EnvVar)
		}
	case ir.SecuritySchemeOAuth2:
		add("client_id", scheme.ClientIDEnv)
		add("client_secret", scheme.ClientSecretEnv)
		if scheme.Flows != nil && scheme.Flows.AuthorizationCode != nil {
			add("refresh_token", scheme.EnvVar)
		}
	case ir.SecuritySchemeOpenIDConnect:
		add("client_id", scheme.ClientIDEnv)
		add("client_secret", scheme.ClientSecretEnv)
	}
	return out
}

// documentEnvVarFallbacks appends the environment-variable fallback to the
// description of each attribute a binding feeds, so the provider docs and the
// schema's MarkdownDescription tell the practitioner which variable is read.
func documentEnvVarFallbacks(attrs []ir.AttributeIR, bindings []AuthEnvVarBinding) {
	for _, b := range bindings {
		for i := range attrs {
			if attrs[i].Name != b.Attribute {
				continue
			}
			note := fmt.Sprintf("May also be set with the `%s` environment variable.", b.EnvVar)
			if attrs[i].Description == "" {
				attrs[i].Description = note
			} else {
				attrs[i].Description += " " + note
			}
		}
	}
}

func mapAPIKey(scheme ir.SecuritySchemeIR, allSchemes []ir.SecuritySchemeIR) []ir.AttributeIR {
	loc := scheme.In
	if loc == "" {
		loc = "header"
	}
	name := scheme.NameField
	if name == "" {
		name = "X-API-Key"
	}

	desc := fmt.Sprintf("API key used for authentication. Sent in the %s as %q.", loc, name)
	if scheme.Description != "" {
		desc = fmt.Sprintf("%s Sent in the %s as %q.", scheme.Description, loc, name)
	}

	return []ir.AttributeIR{
		{
			Name:        APIKeyAttributeName(scheme, allSchemes),
			Description: desc,
			// AttributeIR is the single source of truth for the Optional/
			// Sensitive flags; the embedded SchemaIR carries only the type.
			Schema:    ir.SchemaIR{Type: ir.TypeString},
			Optional:  true,
			Sensitive: true,
		},
	}
}

// APIKeyAttributeName returns the provider-config attribute name for an API key
// security scheme. A spec that declares a single apiKey scheme maps to the
// canonical "api_key"; a spec that declares several apiKey schemes (e.g. one in
// a header and one in a query) qualifies each attribute with the scheme name so
// practitioners can set distinct keys and per-operation client.WithSchemes
// selection stays meaningful instead of collapsing every apiKey scheme onto one
// attribute.
func APIKeyAttributeName(scheme ir.SecuritySchemeIR, allSchemes []ir.SecuritySchemeIR) string {
	if apiKeySchemeCount(allSchemes) <= 1 {
		return "api_key"
	}
	name := strings.TrimSpace(scheme.Name)
	if name == "" {
		return "api_key"
	}
	return SanitizeAttributeName(name)
}

// apiKeySchemeCount counts the API key schemes among allSchemes.
func apiKeySchemeCount(schemes []ir.SecuritySchemeIR) int {
	n := 0
	for _, s := range schemes {
		if s.Type == ir.SecuritySchemeAPIKey {
			n++
		}
	}
	return n
}

func mapHTTP(scheme ir.SecuritySchemeIR, allSchemes []ir.SecuritySchemeIR) ([]ir.AttributeIR, error) {
	switch strings.ToLower(scheme.Scheme) {
	case "basic":
		return []ir.AttributeIR{
			stringAttr("username", "Username for HTTP basic authentication."),
			sensitiveStringAttr("password", "Password for HTTP basic authentication."),
		}, nil
	case "bearer":
		desc := "Bearer token used for HTTP bearer authentication."
		if scheme.BearerFormat != "" {
			desc = fmt.Sprintf("Bearer token used for HTTP bearer authentication. Expected format: %s.", scheme.BearerFormat)
		}
		return []ir.AttributeIR{sensitiveStringAttr(BearerTokenAttributeName(scheme, allSchemes), desc)}, nil
	default:
		return nil, fmt.Errorf("unsupported HTTP security scheme %q", scheme.Scheme)
	}
}

// BearerTokenAttributeName returns the provider-config attribute name for an
// HTTP bearer security scheme. A spec that declares a single bearer scheme maps
// to the canonical "bearer_token"; a spec that declares several bearer schemes
// (e.g. SpaceTraders' AccountToken and AgentToken) qualifies each attribute
// with the scheme name (account_token, agent_token) so practitioners can set
// distinct tokens and per-operation client.WithSchemes selection stays
// meaningful instead of collapsing every bearer scheme onto one attribute.
func BearerTokenAttributeName(scheme ir.SecuritySchemeIR, allSchemes []ir.SecuritySchemeIR) string {
	if bearerSchemeCount(allSchemes) <= 1 {
		return "bearer_token"
	}
	name := strings.TrimSpace(scheme.Name)
	if name == "" {
		return "bearer_token"
	}
	return SanitizeAttributeName(name)
}

// bearerSchemeCount counts the HTTP bearer schemes among allSchemes.
func bearerSchemeCount(schemes []ir.SecuritySchemeIR) int {
	n := 0
	for _, s := range schemes {
		if s.Type == ir.SecuritySchemeHTTP && strings.EqualFold(s.Scheme, "bearer") {
			n++
		}
	}
	return n
}

func mapOAuth2(scheme ir.SecuritySchemeIR) ([]ir.AttributeIR, error) {
	attrs := make(map[string]ir.AttributeIR)

	if scheme.Flows == nil {
		// No flows defined: emit the common client credentials set as a
		// reasonable default so the provider still has a configurable auth
		// surface.
		attrs["client_id"] = stringAttr("client_id", "Client ID for OAuth2 authentication.")
		attrs["client_secret"] = sensitiveStringAttr("client_secret", "Client secret for OAuth2 authentication.")
		return sortedAttrs(attrs), nil
	}

	// Flows present but every flow nil means the spec declares an OAuth2
	// scheme with no usable grant — surface an error instead of silently
	// returning an empty attribute list (no auth surface, no diagnostic).
	flows := scheme.Flows
	if flows.Implicit == nil && flows.Password == nil &&
		flows.ClientCredentials == nil && flows.AuthorizationCode == nil {
		return nil, fmt.Errorf("OAuth2 scheme %q declares flows but no grant flow is defined", scheme.Name)
	}

	if flows.ClientCredentials != nil {
		attrs["client_id"] = stringAttr("client_id", "Client ID for OAuth2 client credentials authentication.")
		attrs["client_secret"] = sensitiveStringAttr("client_secret", "Client secret for OAuth2 client credentials authentication.")
		attrs["token_url"] = stringAttr("token_url", "Token URL for OAuth2 client credentials authentication.")
		if len(flows.ClientCredentials.Scopes) > 0 {
			attrs["scopes"] = stringAttr("scopes", fmt.Sprintf("Space-separated OAuth2 scopes. Available scopes: %s.", scopeNames(flows.ClientCredentials.Scopes)))
		}
	}

	if flows.AuthorizationCode != nil {
		attrs["client_id"] = stringAttr("client_id", "Client ID for OAuth2 authorization code authentication.")
		attrs["client_secret"] = sensitiveStringAttr("client_secret", "Client secret for OAuth2 authorization code authentication.")
		attrs["auth_url"] = stringAttr("auth_url", "Authorization URL for OAuth2 authorization code authentication.")
		attrs["token_url"] = stringAttr("token_url", "Token URL for OAuth2 authorization code authentication.")
		attrs["refresh_token"] = sensitiveStringAttr("refresh_token", "Refresh token for OAuth2 authorization code authentication. The initial authorization-code exchange requires an interactive browser redirect and must happen out-of-band; the provider refreshes this token via the token URL. The provider cannot save a replacement, so if the server replaces the refresh token each time it is used, the configured one only works for a single run: turn refresh token rotation off for this client.")
		if len(flows.AuthorizationCode.Scopes) > 0 {
			attrs["scopes"] = stringAttr("scopes", fmt.Sprintf("Space-separated OAuth2 scopes. Available scopes: %s.", scopeNames(flows.AuthorizationCode.Scopes)))
		}
	}

	if flows.Implicit != nil {
		attrs["auth_url"] = stringAttr("auth_url", "Authorization URL for OAuth2 implicit authentication.")
		if len(flows.Implicit.Scopes) > 0 {
			attrs["scopes"] = stringAttr("scopes", fmt.Sprintf("Space-separated OAuth2 scopes. Available scopes: %s.", scopeNames(flows.Implicit.Scopes)))
		}
	}

	if flows.Password != nil {
		attrs["username"] = stringAttr("username", "Username for OAuth2 password grant authentication.")
		attrs["password"] = sensitiveStringAttr("password", "Password for OAuth2 password grant authentication.")
		attrs["client_id"] = stringAttr("client_id", "Client ID for OAuth2 password grant authentication.")
		attrs["client_secret"] = sensitiveStringAttr("client_secret", "Client secret for OAuth2 password grant authentication.")
		attrs["token_url"] = stringAttr("token_url", "Token URL for OAuth2 password grant authentication.")
		if len(flows.Password.Scopes) > 0 {
			attrs["scopes"] = stringAttr("scopes", fmt.Sprintf("Space-separated OAuth2 scopes. Available scopes: %s.", scopeNames(flows.Password.Scopes)))
		}
	}

	return sortedAttrs(attrs), nil
}

func mapOpenIDConnect(scheme ir.SecuritySchemeIR) []ir.AttributeIR {
	// Surface the spec's OpenID Connect discovery URL so practitioners do
	// not have to manually configure oidc_token_url when the spec already
	// provides it. The URL is carried in the attribute description (the provider
	// config surface does not support computed defaults here).
	desc := "OpenID Connect discovery/token URL."
	if scheme.OpenIDConnectURL != "" {
		desc = fmt.Sprintf("OpenID Connect discovery/token URL. Spec declares %q.", scheme.OpenIDConnectURL)
	}

	attrs := map[string]ir.AttributeIR{
		"oidc_token_url": stringAttr("oidc_token_url", desc),
		"client_id":      stringAttr("client_id", "Client ID for OpenID Connect authentication."),
		"client_secret":  sensitiveStringAttr("client_secret", "Client secret for OpenID Connect authentication."),
		"scopes":         stringAttr("scopes", "Space-separated scopes to request, for servers that require one."),
	}
	return sortedAttrs(attrs)
}

func stringAttr(name, description string) ir.AttributeIR {
	return ir.AttributeIR{
		Name:        name,
		Description: description,
		// AttributeIR carries the Optional flag; the embedded SchemaIR
		// carries only the type.
		Schema:   ir.SchemaIR{Type: ir.TypeString},
		Optional: true,
	}
}

func sensitiveStringAttr(name, description string) ir.AttributeIR {
	return ir.AttributeIR{
		Name:        name,
		Description: description,
		// AttributeIR carries the Optional/Sensitive flags; the embedded
		// SchemaIR carries only the type.
		Schema:    ir.SchemaIR{Type: ir.TypeString},
		Optional:  true,
		Sensitive: true,
	}
}

func scopeNames(scopes map[string]string) string {
	names := make([]string, 0, len(scopes))
	for name := range scopes {
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

func sortedAttrs(attrs map[string]ir.AttributeIR) []ir.AttributeIR {
	names := make([]string, 0, len(attrs))
	for name := range attrs {
		names = append(names, name)
	}
	sort.Strings(names)

	result := make([]ir.AttributeIR, 0, len(names))
	for _, name := range names {
		result = append(result, attrs[name])
	}
	return result
}

// ApplyAuthOverrides applies generator.yaml `auth:` entries to the normalized
// security schemes. The auth section is the practitioner-facing override for
// the auto-derived auth configuration: header_name overrides the apiKey
// header name, token_url overrides the OAuth2 token endpoint, discovery_url
// overrides the OIDC discovery URL, flow selects the OAuth2 flow, and the
// env-var hints (env_var, client_id_env, client_secret_env) are carried on the
// scheme so the config round-trip preserves user edits instead of recomputing
// them from the provider prefix.
//
// An entry with a name is for the scheme of that name. The others are matched by
// scheme type (apiKey, basic, bearer, oauth2): each is for the first scheme of
// its type in the supplied order that no other entry is for. An override that
// matches no scheme, or that names an OAuth2 flow the scheme does not declare,
// is surfaced as a Warning rather than silently dropped (fail-loud). The input
// slice is not mutated; a new slice is returned.
func ApplyAuthOverrides(schemes []ir.SecuritySchemeIR, auth []config.AuthConfig, diags *diagnostics.Diagnostics) []ir.SecuritySchemeIR {
	if len(auth) == 0 {
		return schemes
	}
	out := make([]ir.SecuritySchemeIR, len(schemes))
	copy(out, schemes)
	targets, problems := authTargets(out, auth)
	for i, ac := range auth {
		idx := targets[i]
		if idx < 0 {
			if diags != nil {
				*diags = append(*diags, diagnostics.Diagnostic{
					Severity: diagnostics.Warning,
					Summary:  "auth override did not match a security scheme",
					Detail:   fmt.Sprintf("generator.yaml `auth:` entry %s; the override is ignored.", problems[i]),
				})
			}
			continue
		}
		if ac.Flow != "" && out[idx].Type == ir.SecuritySchemeOAuth2 && !declaresOAuth2Flow(&out[idx], ac.Flow) {
			if diags != nil {
				*diags = append(*diags, diagnostics.Diagnostic{
					Severity: diagnostics.Warning,
					Summary:  "auth override names an undeclared OAuth2 flow",
					Detail: fmt.Sprintf(
						"generator.yaml `auth:` entry selects flow %q for scheme %q, which the spec does not declare; the generated provider falls back to its default flow priority.",
						ac.Flow, out[idx].Name,
					),
				})
			}
		}
		applyAuthOverride(&out[idx], ac)
	}
	return out
}

// authTargets returns the index of the scheme that each auth entry is for. It is
// -1 if there is none, for the reason in problems. Entries with a name choose
// first, so that the others do not take their schemes.
func authTargets(schemes []ir.SecuritySchemeIR, auth []config.AuthConfig) (targets []int, problems []string) {
	targets, problems = make([]int, len(auth)), make([]string, len(auth))
	taken := map[int]bool{}
	for i, ac := range auth {
		targets[i] = -1
		if ac.Name == "" {
			continue
		}
		idx := slices.IndexFunc(schemes, func(s ir.SecuritySchemeIR) bool { return s.Name == ac.Name })
		switch {
		case idx < 0:
			problems[i] = fmt.Sprintf("with name %q does not match any declared security scheme", ac.Name)
		case !authFits(schemes[idx], ac):
			problems[i] = fmt.Sprintf("with name %q has scheme %q, but the security scheme of that name is of another type", ac.Name, ac.Scheme)
		case taken[idx]:
			problems[i] = fmt.Sprintf("with name %q is not the first one for that security scheme", ac.Name)
		default:
			targets[i], taken[idx] = idx, true
		}
	}
	for i, ac := range auth {
		if ac.Name != "" {
			continue
		}
		problems[i] = fmt.Sprintf("with scheme %q does not match any declared security scheme", ac.Scheme)
		for idx, s := range schemes {
			switch {
			case !authFits(s, ac):
			case taken[idx]:
				problems[i] = fmt.Sprintf("with scheme %q has no name, and other entries are already for every declared security scheme of that type", ac.Scheme)
			case targets[i] < 0:
				targets[i] = idx
			}
		}
		if targets[i] >= 0 {
			taken[targets[i]] = true
		}
	}
	return targets, problems
}

// authFits reports whether an auth entry can be for a security scheme of this
// type. An oauth2 entry with the flow openIdConnect is for OpenID Connect; a
// named one does not need the flow.
func authFits(s ir.SecuritySchemeIR, ac config.AuthConfig) bool {
	switch ac.Scheme {
	case "apiKey":
		return s.Type == ir.SecuritySchemeAPIKey
	case "basic", "bearer":
		return s.Type == ir.SecuritySchemeHTTP && strings.EqualFold(s.Scheme, ac.Scheme)
	case "oauth2":
		if ac.Flow == config.OpenIDConnectFlow || ac.Flow == "" && ac.Name != "" && s.Type == ir.SecuritySchemeOpenIDConnect {
			return s.Type == ir.SecuritySchemeOpenIDConnect
		}
		return s.Type == ir.SecuritySchemeOAuth2
	}
	return false
}

// applyAuthOverride mutates a single scheme with the runtime-affecting fields
// of an auth entry. The env-var hints are carried on the scheme so the config
// round-trip preserves them.
func applyAuthOverride(scheme *ir.SecuritySchemeIR, ac config.AuthConfig) {
	switch scheme.Type {
	case ir.SecuritySchemeAPIKey:
		if ac.HeaderName != "" {
			scheme.NameField = ac.HeaderName
		}
		if ac.EnvVar != "" {
			scheme.EnvVar = ac.EnvVar
		}
	case ir.SecuritySchemeHTTP:
		if ac.EnvVar != "" {
			scheme.EnvVar = ac.EnvVar
		}
	case ir.SecuritySchemeOAuth2:
		if ac.EnvVar != "" {
			scheme.EnvVar = ac.EnvVar
		}
		if ac.ClientIDEnv != "" {
			scheme.ClientIDEnv = ac.ClientIDEnv
		}
		if ac.ClientSecretEnv != "" {
			scheme.ClientSecretEnv = ac.ClientSecretEnv
		}
		if ac.Flow != "" {
			scheme.SelectedFlow = ac.Flow
		}
		if ac.TokenURL != "" {
			if flow := activeOAuth2Flow(scheme, ac.Flow); flow != nil {
				flow.TokenURL = ac.TokenURL
			}
		}
	case ir.SecuritySchemeOpenIDConnect:
		if ac.DiscoveryURL != "" {
			scheme.OpenIDConnectURL = ac.DiscoveryURL
		}
		if ac.ClientIDEnv != "" {
			scheme.ClientIDEnv = ac.ClientIDEnv
		}
		if ac.ClientSecretEnv != "" {
			scheme.ClientSecretEnv = ac.ClientSecretEnv
		}
		if ac.EnvVar != "" {
			scheme.EnvVar = ac.EnvVar
		}
	}
}

// activeOAuth2Flow returns the OAuth2 flow the generated provider will use for
// a scheme: the flow named by flowName when the scheme declares it, otherwise
// the priority-order first declared flow (client_credentials, password,
// authorization_code — matching the generated provider's oauth2Stmts). Returns
// nil when no flow is usable.
func activeOAuth2Flow(scheme *ir.SecuritySchemeIR, flowName string) *ir.OAuthFlowIR {
	if scheme.Flows == nil {
		return nil
	}
	switch flowName {
	case "client_credentials":
		return scheme.Flows.ClientCredentials
	case "password":
		return scheme.Flows.Password
	case "authorization_code":
		return scheme.Flows.AuthorizationCode
	case "implicit":
		return scheme.Flows.Implicit
	}
	switch {
	case scheme.Flows.ClientCredentials != nil:
		return scheme.Flows.ClientCredentials
	case scheme.Flows.Password != nil:
		return scheme.Flows.Password
	case scheme.Flows.AuthorizationCode != nil:
		return scheme.Flows.AuthorizationCode
	}
	return nil
}

// declaresOAuth2Flow reports whether the scheme declares the named OAuth2 flow.
func declaresOAuth2Flow(scheme *ir.SecuritySchemeIR, flowName string) bool {
	if scheme.Flows == nil {
		return false
	}
	switch flowName {
	case "client_credentials":
		return scheme.Flows.ClientCredentials != nil
	case "password":
		return scheme.Flows.Password != nil
	case "authorization_code":
		return scheme.Flows.AuthorizationCode != nil
	case "implicit":
		return scheme.Flows.Implicit != nil
	}
	return false
}
