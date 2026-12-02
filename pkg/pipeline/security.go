package pipeline

import (
	"fmt"
	"sort"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/parser"
	"github.com/signalbreak-labs/eidos/pkg/transformer"
)

// buildSecurityIR assembles the security IR from the spec's declared schemes
// and global security requirements. The schemes populate SecurityIR.Schemes
// (each becomes a provider-config attribute + generated client interceptor); the
// global security requirements populate SecurityIR.DefaultRequirements and are
// resolved by resolveSecurityRequirements, as are those of the operations, which
// are therefore only final after this call.
//
// OpenAPI security semantics: the `security` field is a list of requirement
// objects; multiple objects in the list mean OR (any one suffices), while
// multiple schemes in a single object mean AND (all required). Both are
// modeled at request time: the generated client applies the first
// alternative whose schemes are all configured (client.WithDefaultSecurity for
// the global list, client.WithSecurityAlternatives per operation), and only
// that alternative's schemes.
func buildSecurityIR(spec *parser.Spec, cfg *config.Config, diags *diagnostics.Diagnostics) ir.SecurityIR {
	var security ir.SecurityIR
	selectedScheme, ok := selectSecurityScheme(spec, cfg, diags)
	if !ok {
		return security
	}
	resolveSecurityRequirements(spec, selectedScheme, diags)
	security.DefaultRequirements = copySecurityRequirements(spec.Security)

	if spec.Components == nil {
		return security
	}
	security.Schemes = buildSecuritySchemes(spec, selectedScheme, diags)
	// Apply generator.yaml `auth:` overrides so the documented auth section is
	// actually consumed: header_name, token_url, discovery_url, flow, and the
	// env-var hints override the auto-derived scheme configuration.
	if cfg != nil && len(cfg.Auth) > 0 {
		security.Schemes = transformer.ApplyAuthOverrides(security.Schemes, cfg.Auth, diags)
	}
	reportInvalidHeaders(spec, security.Schemes, diags)
	return security
}

// reportInvalidHeaders reports API keys that cannot be sent. It runs after the
// overrides, which can set another header.
func reportInvalidHeaders(spec *parser.Spec, schemes []ir.SecuritySchemeIR, diags *diagnostics.Diagnostics) {
	for _, scheme := range schemes {
		if scheme.Type != ir.SecuritySchemeAPIKey || !strings.EqualFold(scheme.In, "header") || transformer.IsHeaderName(scheme.NameField) {
			continue
		}
		invalid := diagnostics.Diagnostic{
			Severity: diagnostics.Warning,
			Summary:  "Header name is not valid",
			Detail: fmt.Sprintf("The security scheme %q sends its key in the header %q, which cannot be the name of an HTTP header, "+
				"so every request that uses the scheme fails before it is sent. Correct the name in the spec, or set header_name for the scheme in generator.yaml.",
				scheme.Name, scheme.NameField),
		}
		if declared := spec.Components.SecuritySchemes[scheme.Name]; declared != nil {
			invalid.SourceLocation = &declared.SourceLocation
		}
		*diags = append(*diags, invalid)
	}
}

// copySecurityRequirements carries the global security requirements into the IR
// so they are not silently dropped. Each parser.SecurityRequirement wraps a
// map[schemeName][]scopes; it is copied into a fresh map to avoid aliasing the
// parser's storage. An empty requirement object {} marks the API as allowing
// unauthenticated access; the copy preserves it as an empty map.
func copySecurityRequirements(requirements []parser.SecurityRequirement) []map[string][]string {
	out := make([]map[string][]string, 0, len(requirements))
	for _, req := range requirements {
		reqCopy := make(map[string][]string, len(req.Requirements))
		for schemeName, scopes := range req.Requirements {
			reqCopy[schemeName] = scopes
		}
		out = append(out, reqCopy)
	}
	return out
}

// selectSecurityScheme returns the name of the only scheme that generator.yaml's
// security.scheme exposes, or "" when it is not set. Besides the name of a
// declared scheme, security.scheme can be a type (apiKey, oauth2,
// openIdConnect, or the HTTP schemes basic and bearer) of which the spec
// declares a single scheme. Anything else is an error, and ok is false: going
// on would generate a provider without authentication.
func selectSecurityScheme(spec *parser.Spec, cfg *config.Config, diags *diagnostics.Diagnostics) (name string, ok bool) {
	if cfg == nil || cfg.Security == nil || strings.TrimSpace(cfg.Security.Scheme) == "" {
		return "", true
	}
	selected := strings.TrimSpace(cfg.Security.Scheme)
	var declared map[string]*parser.SecurityScheme
	if spec.Components != nil {
		declared = spec.Components.SecuritySchemes
	}
	if _, isName := declared[selected]; isName {
		return selected, true
	}
	var ofType []string
	names := SortedKeys(declared)
	for _, n := range names {
		scheme, _ := spec.ResolveSecuritySchemeReference(declared[n])
		if scheme == nil {
			continue
		}
		kind := scheme.Type
		if strings.EqualFold(kind, string(ir.SecuritySchemeHTTP)) {
			kind = scheme.Scheme
		}
		if strings.EqualFold(kind, selected) {
			ofType = append(ofType, n)
		}
	}
	if len(ofType) == 1 {
		*diags = append(*diags, diagnostics.Diagnostic{
			Severity: diagnostics.Info,
			Summary:  "security.scheme selects a scheme by its type",
			Detail: fmt.Sprintf(
				"The spec declares no security scheme named %q, so generator.yaml's security.scheme selects its only scheme of that type, %q.",
				selected, ofType[0]),
		})
		return ofType[0], true
	}
	detail := "The spec declares no security schemes."
	switch {
	case len(ofType) > 1:
		detail = fmt.Sprintf("It is the type of several schemes; use the name of one of them: %s.", strings.Join(ofType, ", "))
	case len(names) > 0:
		detail = fmt.Sprintf("The spec declares these schemes: %s.", strings.Join(names, ", "))
	}
	*diags = append(*diags, diagnostics.Diagnostic{
		Severity: diagnostics.Error,
		Summary:  "security.scheme does not match a declared security scheme",
		Detail: fmt.Sprintf(
			"generator.yaml's security.scheme is %q, but the spec declares no security scheme with that name. %s",
			selected, detail),
	})
	return "", false
}

// resolveSecurityRequirements rewrites the security requirements of the spec
// and its operations into what the generated client can apply:
//
//   - An empty list, which says that no credentials are needed, becomes a
//     single empty requirement. Further on, "no requirements" means that none
//     were declared and the default applies.
//   - When selected is set, it takes the place of the schemes a requirement
//     names: the client has no other credentials.
//   - Otherwise, alternatives that name a scheme that is not declared, which
//     could never be met, are dropped. If no alternative is left, only the
//     names are dropped, and if nothing is left at all, the requirement is:
//     an operation then falls back to the default. Each undeclared scheme is
//     reported once.
func resolveSecurityRequirements(spec *parser.Spec, selected string, diags *diagnostics.Diagnostics) {
	r := securityResolver{selected: selected, undeclared: make(map[string]*undeclaredScheme)}
	if spec.Components != nil {
		r.declared = spec.Components.SecuritySchemes
	}
	required := spec.Security != nil
	spec.Security = r.resolve(spec.Security, "the spec's default security")
	for _, path := range SortedKeys(spec.Paths) {
		item := spec.Paths[path]
		if item == nil {
			continue
		}
		for _, o := range []struct {
			method string
			op     *parser.Operation
		}{
			{"GET", item.Get}, {"PUT", item.Put}, {"POST", item.Post}, {"DELETE", item.Delete}, {"PATCH", item.Patch},
		} {
			if o.op != nil {
				required = required || o.op.Security != nil
				o.op.Security = r.resolve(o.op.Security, o.method+" "+path)
			}
		}
	}
	for _, name := range SortedKeys(r.undeclared) {
		*diags = append(*diags, r.undeclared[name].diagnostic(name))
	}
	if !required && len(r.declared) > 0 {
		*diags = append(*diags, diagnostics.Diagnostic{
			Severity: diagnostics.Info,
			Summary:  "Security schemes are declared but never required",
			Detail: "Neither the spec nor any of its operations has a security requirement, so there is no telling which " +
				"requests need credentials. The generated provider sends all configured credentials with every request.",
		})
	}
}

type securityResolver struct {
	selected   string
	declared   map[string]*parser.SecurityScheme
	undeclared map[string]*undeclaredScheme
}

// undeclaredScheme records where a scheme that is not declared is required.
type undeclaredScheme struct {
	location parser.SourceLocation
	usedBy   []string
}

func (u *undeclaredScheme) diagnostic(name string) diagnostics.Diagnostic {
	const maxNamed = 10
	usedBy, more := u.usedBy, ""
	if len(usedBy) > maxNamed {
		usedBy, more = usedBy[:maxNamed], fmt.Sprintf(" and %d more", len(usedBy)-maxNamed)
	}
	d := diagnostics.Diagnostic{
		Severity: diagnostics.Warning,
		Summary:  "Security requirement references undeclared scheme",
		Detail: fmt.Sprintf(
			"Scheme %q is not declared in components.securitySchemes, so the generated provider cannot apply it and "+
				"ignores it where it is required: %s%s. Operations left without a requirement use the default security. "+
				"Declare the scheme or remove it from the requirements.",
			name, strings.Join(usedBy, ", "), more),
	}
	if u.location != (parser.SourceLocation{}) {
		d.SourceLocation = &u.location
	}
	return d
}

func (r *securityResolver) resolve(requirements []parser.SecurityRequirement, where string) []parser.SecurityRequirement {
	if requirements == nil {
		return nil
	}
	if len(requirements) == 0 {
		return []parser.SecurityRequirement{{Requirements: map[string][]string{}}}
	}
	if r.selected != "" {
		return r.resolveSelected(requirements)
	}
	var possible, stripped []parser.SecurityRequirement
	for _, req := range requirements {
		known := make(map[string][]string, len(req.Requirements))
		for _, name := range SortedKeys(req.Requirements) {
			if _, ok := r.declared[name]; ok {
				known[name] = req.Requirements[name]
				continue
			}
			u := r.undeclared[name]
			if u == nil {
				u = &undeclaredScheme{location: req.SourceLocation}
				r.undeclared[name] = u
			}
			if len(u.usedBy) == 0 || u.usedBy[len(u.usedBy)-1] != where {
				u.usedBy = append(u.usedBy, where)
			}
		}
		switch {
		case len(known) == len(req.Requirements):
			possible = append(possible, req)
		case len(known) > 0:
			req.Requirements = known
			stripped = append(stripped, req)
		}
	}
	if len(possible) > 0 {
		return possible
	}
	return stripped
}

// resolveSelected replaces the schemes in the requirements with the selected
// one, keeping at most one requirement for it and one that allows anonymous
// access.
func (r *securityResolver) resolveSelected(requirements []parser.SecurityRequirement) []parser.SecurityRequirement {
	out := make([]parser.SecurityRequirement, 0, 2)
	seen := make(map[int]bool, 2)
	for _, req := range requirements {
		schemes := map[string][]string{}
		if len(req.Requirements) > 0 {
			schemes[r.selected] = req.Requirements[r.selected]
		}
		if !seen[len(schemes)] {
			seen[len(schemes)] = true
			req.Requirements = schemes
			out = append(out, req)
		}
	}
	return out
}

// buildSecuritySchemes converts every declared security scheme (optionally
// filtered to the generator.yaml-selected scheme) into its IR form, sorted by
// name for deterministic output.
func buildSecuritySchemes(spec *parser.Spec, selectedScheme string, diags *diagnostics.Diagnostics) []ir.SecuritySchemeIR {
	var schemes []ir.SecuritySchemeIR
	for _, name := range SortedKeys(spec.Components.SecuritySchemes) {
		if selectedScheme != "" && name != selectedScheme {
			continue
		}
		scheme, refDiags := spec.ResolveSecuritySchemeReference(spec.Components.SecuritySchemes[name])
		*diags = append(*diags, refDiags...)
		spec.Components.SecuritySchemes[name] = scheme
		if scheme == nil {
			continue
		}
		irScheme := ir.SecuritySchemeIR{
			Name:             name,
			Type:             ir.SecuritySchemeType(scheme.Type),
			Description:      scheme.Description,
			In:               scheme.In,
			NameField:        scheme.Name,
			Scheme:           scheme.Scheme,
			BearerFormat:     scheme.BearerFormat,
			OpenIDConnectURL: scheme.OpenIDConnectURL,
		}
		if scheme.Flows != nil {
			irScheme.Flows = &ir.OAuthFlowsIR{}
			if scheme.Flows.Implicit != nil {
				irScheme.Flows.Implicit = oauthFlowToIR(scheme.Flows.Implicit)
			}
			if scheme.Flows.Password != nil {
				irScheme.Flows.Password = oauthFlowToIR(scheme.Flows.Password)
			}
			if scheme.Flows.ClientCredentials != nil {
				irScheme.Flows.ClientCredentials = oauthFlowToIR(scheme.Flows.ClientCredentials)
			}
			if scheme.Flows.AuthorizationCode != nil {
				irScheme.Flows.AuthorizationCode = oauthFlowToIR(scheme.Flows.AuthorizationCode)
			}
		}
		schemes = append(schemes, irScheme)
	}
	sort.Slice(schemes, func(i, j int) bool {
		return schemes[i].Name < schemes[j].Name
	})
	return schemes
}

// applySecurityConfigAttributes maps each declared security scheme to the
// provider-config attributes a practitioner must set to authenticate (via
// transformer.MapSecuritySchemeToProviderConfig) and merges them into the
// provider config schema. All generated auth attributes are Optional; required
// credentials are enforced at runtime by the generated client. Duplicate
// attribute names across schemes (for example two OAuth2 schemes both
// contributing client_id) are collapsed to the first declaration so the config
// schema stays valid; the dropped duplicate is surfaced as a warning rather
// than silently discarded. Scheme-mapping errors surface as diagnostics
// rather than being dropped silently.
func applySecurityConfigAttributes(preview *ir.ProviderIR, diags *diagnostics.Diagnostics) {
	if preview == nil || len(preview.SecurityIR.Schemes) == 0 {
		return
	}
	seen := make(map[string]struct{}, len(preview.ConfigSchema.Attributes))
	for _, a := range preview.ConfigSchema.Attributes {
		seen[a.Name] = struct{}{}
	}
	for _, scheme := range preview.SecurityIR.Schemes {
		attrs, err := transformer.MapSecuritySchemeToProviderConfig(scheme, preview.SecurityIR.Schemes)
		if err != nil {
			continue // dropUnsupportedSchemes reports it
		}
		for _, a := range attrs {
			if _, dup := seen[a.Name]; dup {
				*diags = append(*diags, diagnostics.Diagnostic{
					Severity: diagnostics.Warning,
					Summary:  "Security scheme config attribute dropped",
					Detail: fmt.Sprintf(
						"scheme %q maps to provider config attribute %q, which another scheme already declares; the duplicate is dropped and this scheme's credential cannot be set independently. Qualify the scheme name in the spec so eidos can emit a distinct attribute.",
						scheme.Name, a.Name,
					),
				})
				continue
			}
			seen[a.Name] = struct{}{}
			preview.ConfigSchema.Attributes = append(preview.ConfigSchema.Attributes, a)
		}
	}
}

func oauthFlowToIR(flow *parser.OAuthFlow) *ir.OAuthFlowIR {
	if flow == nil {
		return nil
	}
	return &ir.OAuthFlowIR{
		AuthorizationURL: flow.AuthorizationURL,
		TokenURL:         flow.TokenURL,
		RefreshURL:       flow.RefreshURL,
		Scopes:           flow.Scopes,
	}
}

// securityRequirementsFromOp carries the operation's resolved security
// requirements (see resolveSecurityRequirements) into the IR as a list of
// alternatives, each a map of security scheme name to scopes. An operation that
// declares no security returns nil, which the generator interprets as
// "inherit the global default" (apply all configured interceptors). An
// operation declaring exactly one requirement gets per-operation AND resolution
// (only that requirement's scheme interceptors apply); more than one is a list
// of OR'd alternatives resolved by the generated client.
func securityRequirementsFromOp(op *parser.Operation) []map[string][]string {
	if op == nil || len(op.Security) == 0 {
		return nil
	}
	out := make([]map[string][]string, 0, len(op.Security))
	for _, req := range op.Security {
		if req.Requirements == nil {
			// An empty requirement object {} marks the operation as allowing
			// unauthenticated access; preserve it as an empty map.
			out = append(out, map[string][]string{})
			continue
		}
		c := make(map[string][]string, len(req.Requirements))
		for schemeName, scopes := range req.Requirements {
			c[schemeName] = scopes
		}
		out = append(out, c)
	}
	return out
}
