package pipeline

import (
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
)

func TestBaseURL(t *testing.T) {
	const fromFile, fromURL = "openapi.yaml", "https://docs.example.com/specs/openapi.yaml"
	tests := []struct {
		name    string
		source  string
		servers string
		cfg     *config.Config
		want    string
		diag    string // the summary of the only expected diagnostic
	}{
		{name: "absolute", source: fromFile, servers: `[{url: "https://api.example.com/v1/"}, {url: "https://other.example.com"}]`, want: "https://api.example.com/v1/"},
		{
			name: "variables", source: fromFile,
			servers: `[{url: "https://{region}.example.com/{v}/{region}", variables: {v: {default: v2}, region: {default: eu}}}]`,
			want:    "https://eu.example.com/v2/eu", diag: "Server variables are set to their defaults",
		},
		{name: "null variable", source: fromFile, servers: `[{url: "https://{region}.example.com", variables: {region: }}]`, diag: "no default base URL"},
		{name: "unused null variable", source: fromFile, servers: `[{url: "https://example.com", variables: {region: }}]`, want: "https://example.com"},
		{name: "undeclared variable", source: fromFile, servers: `[{url: "https://{region}.example.com"}]`, diag: "no default base URL"},
		{name: "relative", source: fromFile, servers: `[{url: /api}]`, diag: "no default base URL"},
		{name: "relative to the spec", source: fromURL, servers: `[{url: "../api/{v}", variables: {v: {default: v1}}}]`, want: "https://docs.example.com/api/v1", diag: "Server variables"},
		{name: "no servers", source: fromFile, diag: "no default base URL"},
		{name: "other scheme", source: fromFile, servers: `[{url: "wss://example.com"}]`, diag: "no default base URL"},
		{name: "not a URL", source: fromFile, servers: `[{url: "https://exa mple.com"}]`, diag: "no default base URL"},
		{name: "later server", source: fromFile, servers: `[{url: /}, {url: "https://api.example.com"}]`, want: "https://api.example.com", diag: "The first server cannot be"},
		{
			name: "base_url_template", source: fromFile, servers: `[{url: "https://{region}.example.com", variables: {region: {default: eu}}}]`,
			cfg:  &config.Config{Client: &config.ClientConfig{BaseURLTemplate: "https://{region}.example.org/v3"}},
			want: "https://eu.example.org/v3", diag: "Server variables",
		},
		{
			name: "generator.yaml servers", source: fromFile, servers: `[{url: "https://api.example.com"}]`,
			cfg: &config.Config{Servers: []config.ServerConfig{{
				URL:       "https://{env}.example.org",
				Variables: map[string]config.ServerVariableConfig{"env": {Default: "staging"}},
			}}},
			want: "https://staging.example.org", diag: "Server variables",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			spec := `
openapi: 3.0.3
info: {title: T, version: "1"}
paths:
  /status:
    get:
      operationId: getStatus
      responses:
        "200": {description: ok, content: {application/json: {schema: {type: object, properties: {state: {type: string}}}}}}
`
			if tc.servers != "" {
				spec += "servers: " + tc.servers + "\n"
			}
			provider, _, diags, err := BuildProviderIRContext(t.Context(), Source{Data: []byte(spec), Name: tc.source, ContentType: "application/yaml"}, tc.cfg)
			if err != nil {
				t.Fatal(err)
			}
			if got := provider.ClientIR.BaseURL; got != tc.want {
				t.Errorf("base URL = %q, want %q", got, tc.want)
			}
			// There are no resources, only a data source: it needs an endpoint
			// as much, and needs one to be set when there is no default.
			endpoint := provider.ConfigSchema.Attributes[0]
			if endpoint.Name != "endpoint" || endpoint.Required != (tc.want == "") || endpoint.Optional == endpoint.Required {
				t.Errorf("first attribute = %+v", endpoint)
			}
			var got []string
			for _, d := range diags {
				// The parser reports the null variables itself.
				if strings.Contains(d.Summary, "Server") || strings.Contains(d.Summary, "first server") || strings.Contains(d.Summary, "base URL") {
					got = append(got, d.Summary)
					if d.Severity == diagnostics.Error {
						t.Errorf("unexpected error: %s", d)
					}
				}
			}
			if joined := strings.Join(got, "; "); !strings.Contains(joined, tc.diag) || len(got) != min(1, len(tc.diag)) {
				t.Errorf("diagnostics = %q, want %q", joined, tc.diag)
			}
		})
	}
}

// TestEndpoint_OnlyWhenRequestsAreSent checks that a provider that cannot send
// requests has no endpoint and no diagnostics about servers.
func TestEndpoint_OnlyWhenRequestsAreSent(t *testing.T) {
	provider, _, diags, err := BuildProviderIR([]byte(`
openapi: 3.0.3
info: {title: T, version: "1"}
paths:
  /status:
    get: {operationId: getStatus, responses: {"204": {description: nothing}}}
`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(provider.ConfigSchema.Attributes); n != 0 {
		t.Errorf("the provider has %d arguments, want none", n)
	}
	for _, d := range diags {
		if strings.Contains(d.Summary, "base URL") {
			t.Errorf("unexpected diagnostic: %s", d)
		}
	}
}
