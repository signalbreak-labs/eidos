package transformer

import (
	"slices"
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// attrSignature captures the structural properties of a mapped provider config
// attribute. Generated descriptions are intentionally ignored in tests because
// they are implementation details of the mapping; the contract is the set of
// attributes, their types, optionality, and sensitivity.
type attrSignature struct {
	Name      string
	Type      ir.PrimitiveType
	Optional  bool
	Sensitive bool
}

func signAttr(a ir.AttributeIR) attrSignature {
	return attrSignature{
		Name:      a.Name,
		Type:      a.Schema.Type,
		Optional:  a.Optional,
		Sensitive: a.Sensitive,
	}
}

func signAttrs(attrs []ir.AttributeIR) []attrSignature {
	out := make([]attrSignature, len(attrs))
	for i, a := range attrs {
		out[i] = signAttr(a)
	}
	return out
}

func TestMapSecuritySchemeToProviderConfig(t *testing.T) {
	tests := []struct {
		name    string
		scheme  ir.SecuritySchemeIR
		want    []attrSignature
		wantErr bool
	}{
		{
			name: "apiKey header",
			scheme: ir.SecuritySchemeIR{
				Name:      "api_key",
				Type:      ir.SecuritySchemeAPIKey,
				In:        "header",
				NameField: "X-API-Key",
			},
			want: []attrSignature{
				{Name: "api_key", Type: ir.TypeString, Optional: true, Sensitive: true},
			},
		},
		{
			name: "apiKey query",
			scheme: ir.SecuritySchemeIR{
				Name:      "api_key",
				Type:      ir.SecuritySchemeAPIKey,
				In:        "query",
				NameField: "api_key",
			},
			want: []attrSignature{
				{Name: "api_key", Type: ir.TypeString, Optional: true, Sensitive: true},
			},
		},
		{
			name: "apiKey cookie",
			scheme: ir.SecuritySchemeIR{
				Name:      "api_key",
				Type:      ir.SecuritySchemeAPIKey,
				In:        "cookie",
				NameField: "api_key",
			},
			want: []attrSignature{
				{Name: "api_key", Type: ir.TypeString, Optional: true, Sensitive: true},
			},
		},
		{
			name: "apiKey default header name",
			scheme: ir.SecuritySchemeIR{
				Name: "api_key",
				Type: ir.SecuritySchemeAPIKey,
				In:   "header",
			},
			want: []attrSignature{
				{Name: "api_key", Type: ir.TypeString, Optional: true, Sensitive: true},
			},
		},
		{
			name: "HTTP basic",
			scheme: ir.SecuritySchemeIR{
				Name:   "basic_auth",
				Type:   ir.SecuritySchemeHTTP,
				Scheme: "basic",
			},
			want: []attrSignature{
				{Name: "username", Type: ir.TypeString, Optional: true, Sensitive: false},
				{Name: "password", Type: ir.TypeString, Optional: true, Sensitive: true},
			},
		},
		{
			name: "HTTP bearer",
			scheme: ir.SecuritySchemeIR{
				Name:         "bearer_auth",
				Type:         ir.SecuritySchemeHTTP,
				Scheme:       "bearer",
				BearerFormat: "JWT",
			},
			want: []attrSignature{
				{Name: "bearer_token", Type: ir.TypeString, Optional: true, Sensitive: true},
			},
		},
		{
			name: "OAuth2 client credentials",
			scheme: ir.SecuritySchemeIR{
				Name: "oauth2",
				Type: ir.SecuritySchemeOAuth2,
				Flows: &ir.OAuthFlowsIR{
					ClientCredentials: &ir.OAuthFlowIR{
						TokenURL: "https://example.com/oauth/token",
						Scopes: map[string]string{
							"read":  "Read access",
							"write": "Write access",
						},
					},
				},
			},
			want: []attrSignature{
				{Name: "client_id", Type: ir.TypeString, Optional: true, Sensitive: false},
				{Name: "client_secret", Type: ir.TypeString, Optional: true, Sensitive: true},
				{Name: "scopes", Type: ir.TypeString, Optional: true, Sensitive: false},
				{Name: "token_url", Type: ir.TypeString, Optional: true, Sensitive: false},
			},
		},
		{
			name: "OAuth2 authorization code",
			scheme: ir.SecuritySchemeIR{
				Name: "oauth2",
				Type: ir.SecuritySchemeOAuth2,
				Flows: &ir.OAuthFlowsIR{
					AuthorizationCode: &ir.OAuthFlowIR{
						AuthorizationURL: "https://example.com/oauth/authorize",
						TokenURL:         "https://example.com/oauth/token",
					},
				},
			},
			want: []attrSignature{
				{Name: "auth_url", Type: ir.TypeString, Optional: true, Sensitive: false},
				{Name: "client_id", Type: ir.TypeString, Optional: true, Sensitive: false},
				{Name: "client_secret", Type: ir.TypeString, Optional: true, Sensitive: true},
				{Name: "refresh_token", Type: ir.TypeString, Optional: true, Sensitive: true},
				{Name: "token_url", Type: ir.TypeString, Optional: true, Sensitive: false},
			},
		},
		{
			name: "OAuth2 implicit",
			scheme: ir.SecuritySchemeIR{
				Name: "oauth2",
				Type: ir.SecuritySchemeOAuth2,
				Flows: &ir.OAuthFlowsIR{
					Implicit: &ir.OAuthFlowIR{
						AuthorizationURL: "https://example.com/oauth/authorize",
						Scopes: map[string]string{
							"read": "Read access",
						},
					},
				},
			},
			want: []attrSignature{
				{Name: "auth_url", Type: ir.TypeString, Optional: true, Sensitive: false},
				{Name: "scopes", Type: ir.TypeString, Optional: true, Sensitive: false},
			},
		},
		{
			name: "OAuth2 password",
			scheme: ir.SecuritySchemeIR{
				Name: "oauth2",
				Type: ir.SecuritySchemeOAuth2,
				Flows: &ir.OAuthFlowsIR{
					Password: &ir.OAuthFlowIR{
						TokenURL: "https://example.com/oauth/token",
					},
				},
			},
			want: []attrSignature{
				{Name: "client_id", Type: ir.TypeString, Optional: true, Sensitive: false},
				{Name: "client_secret", Type: ir.TypeString, Optional: true, Sensitive: true},
				{Name: "password", Type: ir.TypeString, Optional: true, Sensitive: true},
				{Name: "token_url", Type: ir.TypeString, Optional: true, Sensitive: false},
				{Name: "username", Type: ir.TypeString, Optional: true, Sensitive: false},
			},
		},
		{
			name: "OAuth2 merges flows without duplicates",
			scheme: ir.SecuritySchemeIR{
				Name: "oauth2",
				Type: ir.SecuritySchemeOAuth2,
				Flows: &ir.OAuthFlowsIR{
					ClientCredentials: &ir.OAuthFlowIR{
						TokenURL: "https://example.com/oauth/token",
						Scopes: map[string]string{
							"read": "Read access",
						},
					},
					AuthorizationCode: &ir.OAuthFlowIR{
						AuthorizationURL: "https://example.com/oauth/authorize",
						TokenURL:         "https://example.com/oauth/token",
						Scopes: map[string]string{
							"write": "Write access",
						},
					},
				},
			},
			want: []attrSignature{
				{Name: "auth_url", Type: ir.TypeString, Optional: true, Sensitive: false},
				{Name: "client_id", Type: ir.TypeString, Optional: true, Sensitive: false},
				{Name: "client_secret", Type: ir.TypeString, Optional: true, Sensitive: true},
				{Name: "refresh_token", Type: ir.TypeString, Optional: true, Sensitive: true},
				{Name: "scopes", Type: ir.TypeString, Optional: true, Sensitive: false},
				{Name: "token_url", Type: ir.TypeString, Optional: true, Sensitive: false},
			},
		},
		{
			name: "OpenID Connect",
			scheme: ir.SecuritySchemeIR{
				Name:             "oidc",
				Type:             ir.SecuritySchemeOpenIDConnect,
				OpenIDConnectURL: "https://example.com/.well-known/openid-configuration",
			},
			want: []attrSignature{
				{Name: "client_id", Type: ir.TypeString, Optional: true, Sensitive: false},
				{Name: "client_secret", Type: ir.TypeString, Optional: true, Sensitive: true},
				{Name: "oidc_token_url", Type: ir.TypeString, Optional: true, Sensitive: false},
				{Name: "scopes", Type: ir.TypeString, Optional: true, Sensitive: false},
			},
		},
		{
			name: "unsupported scheme type",
			scheme: ir.SecuritySchemeIR{
				Name: "unknown",
				Type: ir.SecuritySchemeType("unknown"),
			},
			wantErr: true,
		},
		{
			name: "unsupported HTTP scheme",
			scheme: ir.SecuritySchemeIR{
				Name:   "digest",
				Type:   ir.SecuritySchemeHTTP,
				Scheme: "digest",
			},
			wantErr: true,
		},
		// OAuth2 with flows present but every grant nil must error rather
		// than silently returning an empty auth surface.
		{
			name: "OAuth2 all-nil flows errors",
			scheme: ir.SecuritySchemeIR{
				Name:  "oauth2",
				Type:  ir.SecuritySchemeOAuth2,
				Flows: &ir.OAuthFlowsIR{},
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// A single-scheme spec: the allSchemes list is just this scheme, so a
			// bearer scheme keeps the canonical "bearer_token" attribute name.
			got, err := MapSecuritySchemeToProviderConfig(tt.scheme, []ir.SecuritySchemeIR{tt.scheme})
			if (err != nil) != tt.wantErr {
				t.Fatalf("MapSecuritySchemeToProviderConfig() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if !slicesEqual(signAttrs(got), tt.want) {
				t.Errorf("MapSecuritySchemeToProviderConfig() = %+v, want %+v", signAttrs(got), tt.want)
			}
		})
	}
}

// TestBearerTokenAttributeName covers the scheme-qualification rule: a single
// bearer scheme keeps the canonical "bearer_token" attribute, while a spec with
// several bearer schemes qualifies each attribute with the scheme name so
// practitioners can set distinct tokens per scheme.
func TestBearerTokenAttributeName(t *testing.T) {
	bearer := func(name string) ir.SecuritySchemeIR {
		return ir.SecuritySchemeIR{Name: name, Type: ir.SecuritySchemeHTTP, Scheme: "bearer"}
	}

	single := []ir.SecuritySchemeIR{bearer("AccountToken")}
	if got := BearerTokenAttributeName(bearer("AccountToken"), single); got != "bearer_token" {
		t.Errorf("single bearer scheme: BearerTokenAttributeName = %q, want bearer_token", got)
	}

	multi := []ir.SecuritySchemeIR{bearer("AccountToken"), bearer("AgentToken")}
	if got := BearerTokenAttributeName(bearer("AccountToken"), multi); got != "account_token" {
		t.Errorf("multi-bearer: BearerTokenAttributeName(AccountToken) = %q, want account_token", got)
	}
	if got := BearerTokenAttributeName(bearer("AgentToken"), multi); got != "agent_token" {
		t.Errorf("multi-bearer: BearerTokenAttributeName(AgentToken) = %q, want agent_token", got)
	}

	// A non-bearer scheme in the list must not change the count.
	mixed := []ir.SecuritySchemeIR{bearer("AccountToken"), bearer("AgentToken"), {Name: "api_key", Type: ir.SecuritySchemeAPIKey, In: "header"}}
	if got := BearerTokenAttributeName(bearer("AccountToken"), mixed); got != "account_token" {
		t.Errorf("mixed schemes: BearerTokenAttributeName(AccountToken) = %q, want account_token", got)
	}

	// A multi-bearer spec with a nameless scheme falls back to the canonical name.
	nameless := []ir.SecuritySchemeIR{bearer(""), bearer("AgentToken")}
	if got := BearerTokenAttributeName(bearer(""), nameless); got != "bearer_token" {
		t.Errorf("nameless scheme: BearerTokenAttributeName = %q, want bearer_token", got)
	}
}

// TestMapSecuritySchemeToProviderConfig_MultiBearerQualifies asserts that two
// bearer schemes map to distinct, scheme-qualified config attributes rather than
// collapsing onto one bearer_token (the SpaceTraders AccountToken/AgentToken
// case).
func TestMapSecuritySchemeToProviderConfig_MultiBearerQualifies(t *testing.T) {
	schemes := []ir.SecuritySchemeIR{
		{Name: "AccountToken", Type: ir.SecuritySchemeHTTP, Scheme: "bearer"},
		{Name: "AgentToken", Type: ir.SecuritySchemeHTTP, Scheme: "bearer"},
	}
	attrs, err := MapSecuritySchemeToProviderConfig(schemes[0], schemes)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(attrs) != 1 {
		t.Fatalf("expected 1 attribute, got %d: %+v", len(attrs), attrs)
	}
	if attrs[0].Name != "account_token" {
		t.Errorf("attribute name = %q, want account_token", attrs[0].Name)
	}
	if !attrs[0].Sensitive {
		t.Error("bearer token attribute must be sensitive")
	}
}

// TestMapSecuritySchemeToProviderConfig_MultiAPIKeyQualifies locks in the
// fix: a spec that declares several apiKey schemes (e.g. one in a header and one
// in a query) maps each to a distinct, scheme-qualified config attribute instead
// of collapsing every apiKey scheme onto one api_key attribute. A single apiKey
// scheme keeps the canonical api_key name (the existing single-scheme cases
// cover that).
func TestMapSecuritySchemeToProviderConfig_MultiAPIKeyQualifies(t *testing.T) {
	schemes := []ir.SecuritySchemeIR{
		{Name: "ApiKeyAuth", Type: ir.SecuritySchemeAPIKey, In: "header", NameField: "X-API-Key"},
		{Name: "apiKeyQuery", Type: ir.SecuritySchemeAPIKey, In: "query", NameField: "api_key"},
	}
	headerAttrs, err := MapSecuritySchemeToProviderConfig(schemes[0], schemes)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(headerAttrs) != 1 {
		t.Fatalf("expected 1 attribute, got %d: %+v", len(headerAttrs), headerAttrs)
	}
	if headerAttrs[0].Name != "api_key_auth" {
		t.Errorf("header scheme attribute name = %q, want api_key_auth (scheme-qualified)", headerAttrs[0].Name)
	}
	if !headerAttrs[0].Sensitive {
		t.Error("apiKey attribute must be sensitive")
	}

	queryAttrs, err := MapSecuritySchemeToProviderConfig(schemes[1], schemes)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(queryAttrs) != 1 {
		t.Fatalf("expected 1 attribute, got %d: %+v", len(queryAttrs), queryAttrs)
	}
	if queryAttrs[0].Name != "api_key_query" {
		t.Errorf("query scheme attribute name = %q, want api_key_query (scheme-qualified)", queryAttrs[0].Name)
	}
	if queryAttrs[0].Name == headerAttrs[0].Name {
		t.Errorf("the two apiKey schemes must not collapse onto one attribute name (%q)", queryAttrs[0].Name)
	}
}

// TestMapOpenIDConnectSurfacesDiscoveryURL checks that when the
// spec declares an OpenIDConnectURL, it is carried into the oidc_token_url
// attribute description so practitioners do not have to look it up manually.
func TestMapOpenIDConnectSurfacesDiscoveryURL(t *testing.T) {
	scheme := ir.SecuritySchemeIR{
		Name:             "oidc",
		Type:             ir.SecuritySchemeOpenIDConnect,
		OpenIDConnectURL: "https://example.com/.well-known/openid-configuration",
	}
	got, err := MapSecuritySchemeToProviderConfig(scheme, []ir.SecuritySchemeIR{scheme})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var found bool
	for _, a := range got {
		if a.Name == "oidc_token_url" {
			found = true
			if !strings.Contains(a.Description, scheme.OpenIDConnectURL) {
				t.Errorf("oidc_token_url description = %q, want it to contain the discovery URL %q", a.Description, scheme.OpenIDConnectURL)
			}
		}
	}
	if !found {
		t.Fatalf("expected oidc_token_url attribute, got %v", got)
	}
}

func slicesEqual(a, b []attrSignature) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestApplyAuthOverrides checks that generator.yaml `auth:` entries
// are consumed by the transform pipeline and override the auto-derived security
// scheme configuration. Before the fix the auth section was validated and
// round-tripped but never read, so header_name, token_url, discovery_url, and
// flow had no effect on the generated provider.
// TestApplyAuthOverrides_SeveralSchemesOfAType checks that each entry changes
// the scheme it names, and that the others share out the schemes that are left.
func TestApplyAuthOverrides_SeveralSchemesOfAType(t *testing.T) {
	key := func(name string) ir.SecuritySchemeIR {
		return ir.SecuritySchemeIR{Name: name, Type: ir.SecuritySchemeAPIKey, In: "header", NameField: "X-" + name}
	}
	schemes := []ir.SecuritySchemeIR{
		key("a"), key("b"), key("c"), {Name: "bearer", Type: ir.SecuritySchemeHTTP, Scheme: "Bearer"},
		{Name: "oidc", Type: ir.SecuritySchemeOpenIDConnect},
	}
	for _, tc := range []struct {
		name     string
		auth     []config.AuthConfig
		want     []string // the header or environment variable of each scheme
		warnings []string
	}{
		{"named in another order",
			[]config.AuthConfig{{Name: "b", Scheme: "apiKey", HeaderName: "B"}, {Name: "a", Scheme: "apiKey", HeaderName: "A"}},
			[]string{"A", "B", "X-c", "", ""}, nil},
		{"unnamed ones in order",
			[]config.AuthConfig{{Scheme: "apiKey", HeaderName: "1"}, {Scheme: "apiKey", HeaderName: "2"}},
			[]string{"1", "2", "X-c", "", ""}, nil},
		{"a named one chooses first",
			[]config.AuthConfig{{Scheme: "apiKey", HeaderName: "1"}, {Name: "a", Scheme: "apiKey", HeaderName: "A"}},
			[]string{"A", "1", "X-c", "", ""}, nil},
		{"more than there are schemes",
			[]config.AuthConfig{{Scheme: "bearer", EnvVar: "ONE"}, {Scheme: "bearer", EnvVar: "TWO"}},
			[]string{"X-a", "X-b", "X-c", "ONE", ""}, []string{"other entries are already for every"}},
		{"the same name twice",
			[]config.AuthConfig{{Name: "a", Scheme: "apiKey", HeaderName: "1"}, {Name: "a", Scheme: "apiKey", HeaderName: "2"}},
			[]string{"1", "X-b", "X-c", "", ""}, []string{"not the first one"}},
		{"unknown name and wrong type",
			[]config.AuthConfig{{Name: "x", Scheme: "apiKey", HeaderName: "1"}, {Name: "a", Scheme: "bearer", EnvVar: "TWO"}},
			[]string{"X-a", "X-b", "X-c", "", ""}, []string{`"x" does not match any`, "is of another type"}},
		{"OpenID Connect by name",
			[]config.AuthConfig{{Name: "oidc", Scheme: "oauth2", EnvVar: "ID"}},
			[]string{"X-a", "X-b", "X-c", "", "ID"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var diags diagnostics.Diagnostics
			got := make([]string, len(schemes))
			for i, s := range ApplyAuthOverrides(schemes, tc.auth, &diags) {
				got[i] = s.NameField + s.EnvVar
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("schemes = %q, want %q", got, tc.want)
			}
			if len(diags) != len(tc.warnings) {
				t.Fatalf("diagnostics = %v, want %q", diags, tc.warnings)
			}
			for i, want := range tc.warnings {
				if !strings.Contains(diags[i].Detail, want) {
					t.Errorf("diagnostic %d = %s, want %q", i, diags[i].Detail, want)
				}
			}
		})
	}
}

func TestApplyAuthOverrides(t *testing.T) {
	apiKey := ir.SecuritySchemeIR{
		Name:      "api_key",
		Type:      ir.SecuritySchemeAPIKey,
		In:        "header",
		NameField: "X-API-Key",
	}
	oauth2 := ir.SecuritySchemeIR{
		Name: "oauth2",
		Type: ir.SecuritySchemeOAuth2,
		Flows: &ir.OAuthFlowsIR{
			ClientCredentials: &ir.OAuthFlowIR{TokenURL: "https://spec.example/token"},
			Password:          &ir.OAuthFlowIR{TokenURL: "https://spec.example/password"},
		},
	}
	oidc := ir.SecuritySchemeIR{
		Name:             "oidc",
		Type:             ir.SecuritySchemeOpenIDConnect,
		OpenIDConnectURL: "https://spec.example/.well-known/openid-configuration",
	}

	t.Run("apiKey header_name and env_var", func(t *testing.T) {
		var diags diagnostics.Diagnostics
		got := ApplyAuthOverrides([]ir.SecuritySchemeIR{apiKey}, []config.AuthConfig{
			{Scheme: "apiKey", HeaderName: "X-Custom-Key", EnvVar: "MY_CUSTOM_KEY"},
		}, &diags)
		if len(got) != 1 {
			t.Fatalf("got %d schemes, want 1", len(got))
		}
		if got[0].NameField != "X-Custom-Key" {
			t.Errorf("NameField = %q, want %q (header_name override)", got[0].NameField, "X-Custom-Key")
		}
		if got[0].EnvVar != "MY_CUSTOM_KEY" {
			t.Errorf("EnvVar = %q, want %q (env_var preserved)", got[0].EnvVar, "MY_CUSTOM_KEY")
		}
		if len(diags) != 0 {
			t.Errorf("unexpected diagnostics: %v", diags)
		}
	})

	t.Run("oauth2 token_url and flow selection", func(t *testing.T) {
		var diags diagnostics.Diagnostics
		got := ApplyAuthOverrides([]ir.SecuritySchemeIR{oauth2}, []config.AuthConfig{
			{Scheme: "oauth2", Flow: "password", TokenURL: "https://override.example/token", ClientIDEnv: "MY_CLIENT_ID", ClientSecretEnv: "MY_CLIENT_SECRET"},
		}, &diags)
		if len(got) != 1 {
			t.Fatalf("got %d schemes, want 1", len(got))
		}
		if got[0].SelectedFlow != "password" {
			t.Errorf("SelectedFlow = %q, want %q", got[0].SelectedFlow, "password")
		}
		if got[0].Flows.Password.TokenURL != "https://override.example/token" {
			t.Errorf("password flow TokenURL = %q, want %q (token_url override)", got[0].Flows.Password.TokenURL, "https://override.example/token")
		}
		if got[0].Flows.ClientCredentials.TokenURL != "https://spec.example/token" {
			t.Errorf("client_credentials flow TokenURL = %q, want spec value unchanged", got[0].Flows.ClientCredentials.TokenURL)
		}
		if got[0].ClientIDEnv != "MY_CLIENT_ID" || got[0].ClientSecretEnv != "MY_CLIENT_SECRET" {
			t.Errorf("env hints = %q/%q, want MY_CLIENT_ID/MY_CLIENT_SECRET", got[0].ClientIDEnv, got[0].ClientSecretEnv)
		}
		if len(diags) != 0 {
			t.Errorf("unexpected diagnostics: %v", diags)
		}
	})

	t.Run("oauth2 token_url without flow targets priority flow", func(t *testing.T) {
		var diags diagnostics.Diagnostics
		got := ApplyAuthOverrides([]ir.SecuritySchemeIR{oauth2}, []config.AuthConfig{
			{Scheme: "oauth2", TokenURL: "https://override.example/token"},
		}, &diags)
		if got[0].Flows.ClientCredentials.TokenURL != "https://override.example/token" {
			t.Errorf("client_credentials flow TokenURL = %q, want override (priority flow)", got[0].Flows.ClientCredentials.TokenURL)
		}
		if len(diags) != 0 {
			t.Errorf("unexpected diagnostics: %v", diags)
		}
	})

	t.Run("oidc discovery_url override", func(t *testing.T) {
		var diags diagnostics.Diagnostics
		got := ApplyAuthOverrides([]ir.SecuritySchemeIR{oidc}, []config.AuthConfig{
			{Scheme: "oauth2", Flow: "openIdConnect", DiscoveryURL: "https://override.example/discovery"},
		}, &diags)
		if got[0].OpenIDConnectURL != "https://override.example/discovery" {
			t.Errorf("OpenIDConnectURL = %q, want %q (discovery_url override)", got[0].OpenIDConnectURL, "https://override.example/discovery")
		}
		if len(diags) != 0 {
			t.Errorf("unexpected diagnostics: %v", diags)
		}
	})

	t.Run("unmatched scheme warns", func(t *testing.T) {
		var diags diagnostics.Diagnostics
		got := ApplyAuthOverrides([]ir.SecuritySchemeIR{apiKey}, []config.AuthConfig{
			{Scheme: "bearer", EnvVar: "MY_TOKEN"},
		}, &diags)
		if len(got) != 1 {
			t.Fatalf("got %d schemes, want 1", len(got))
		}
		if got[0].EnvVar != "" {
			t.Errorf("EnvVar = %q, want empty (override must not apply)", got[0].EnvVar)
		}
		if len(diags) != 1 || diags[0].Severity != diagnostics.Warning {
			t.Fatalf("want 1 warning for unmatched override, got %v", diags)
		}
	})

	t.Run("undeclared flow warns and falls back", func(t *testing.T) {
		var diags diagnostics.Diagnostics
		got := ApplyAuthOverrides([]ir.SecuritySchemeIR{oauth2}, []config.AuthConfig{
			{Scheme: "oauth2", Flow: "authorization_code", TokenURL: "https://override.example/token"},
		}, &diags)
		if got[0].SelectedFlow != "authorization_code" {
			t.Errorf("SelectedFlow = %q, want %q", got[0].SelectedFlow, "authorization_code")
		}
		// The token_url override targets the priority flow (client_credentials)
		// because the named flow is not declared.
		if got[0].Flows.ClientCredentials.TokenURL != "https://override.example/token" {
			t.Errorf("client_credentials flow TokenURL = %q, want override on priority flow", got[0].Flows.ClientCredentials.TokenURL)
		}
		if len(diags) != 1 || diags[0].Severity != diagnostics.Warning {
			t.Fatalf("want 1 warning for undeclared flow, got %v", diags)
		}
	})

	t.Run("empty auth is a no-op", func(t *testing.T) {
		var diags diagnostics.Diagnostics
		got := ApplyAuthOverrides([]ir.SecuritySchemeIR{apiKey}, nil, &diags)
		if len(got) != 1 || got[0].NameField != "X-API-Key" {
			t.Errorf("empty auth must not mutate schemes, got %+v", got)
		}
		if len(diags) != 0 {
			t.Errorf("unexpected diagnostics: %v", diags)
		}
	})

	t.Run("input slice is not mutated", func(t *testing.T) {
		var diags diagnostics.Diagnostics
		orig := []ir.SecuritySchemeIR{apiKey}
		got := ApplyAuthOverrides(orig, []config.AuthConfig{
			{Scheme: "apiKey", HeaderName: "X-Custom-Key"},
		}, &diags)
		if orig[0].NameField != "X-API-Key" {
			t.Errorf("input slice mutated: NameField = %q, want %q", orig[0].NameField, "X-API-Key")
		}
		if got[0].NameField != "X-Custom-Key" {
			t.Errorf("returned slice NameField = %q, want %q", got[0].NameField, "X-Custom-Key")
		}
	})
}
