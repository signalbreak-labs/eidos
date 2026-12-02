package pipeline

import (
	"reflect"
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
)

// securityOf builds the IR of a spec with the schemes key, basic and tok whose
// global and operation-level security are the given YAML (left out when empty),
// and returns the resulting requirements.
func securityOf(t *testing.T, scheme, global, operation string) (defaults, op []map[string][]string, diags diagnostics.Diagnostics) {
	t.Helper()
	spec := `
openapi: 3.0.3
info: {title: T, version: "1"}
servers: [{url: "https://api.test"}]
components:
  securitySchemes:
    key: {type: apiKey, in: header, name: X-Key}
    basic: {type: http, scheme: Basic}
    tok: {$ref: '#/components/securitySchemes/realTok'}
    realTok: {type: http, scheme: Bearer}
`
	if global != "" {
		spec += "security: " + global + "\n"
	}
	spec += `
paths:
  /status:
    get:
      operationId: getStatus
`
	if operation != "" {
		spec += "      security: " + operation + "\n"
	}
	spec += `
      responses:
        "200": {description: ok, content: {application/json: {schema: {type: object, properties: {state: {type: string}}}}}}
`
	var cfg *config.Config
	if scheme != "" {
		cfg = &config.Config{Security: &config.SecurityConfig{Scheme: scheme}}
	}
	provider, _, diags, err := BuildProviderIR([]byte(spec), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(provider.DataSources) != 1 {
		t.Fatalf("data sources = %d, want 1", len(provider.DataSources))
	}
	return provider.SecurityIR.DefaultRequirements, provider.DataSources[0].ReadMapping.SecurityRequirements, diags
}

// schemeNames drops the scopes from requirements.
func schemeNames(requirements []map[string][]string) [][]string {
	if len(requirements) == 0 {
		return nil
	}
	out := make([][]string, 0, len(requirements))
	for _, req := range requirements {
		out = append(out, append([]string{}, SortedKeys(req)...))
	}
	return out
}

func TestSecurityRequirements(t *testing.T) {
	const undeclared = "references undeclared scheme"
	tests := []struct {
		name, scheme, global, operation string
		defaults, op                    [][]string
		diag                            string
	}{
		{name: "nothing required", diag: "never required"},
		{name: "inherited", global: "[{key: []}]", defaults: [][]string{{"key"}}},
		{name: "public operation", global: "[{key: []}]", operation: "[]", defaults: [][]string{{"key"}}, op: [][]string{{}}},
		{name: "optional on operation", global: "[{key: []}]", operation: "[{}]", defaults: [][]string{{"key"}}, op: [][]string{{}}},
		{name: "public API", global: "[]", defaults: [][]string{{}}},
		{name: "undeclared on operation", global: "[{key: []}]", operation: "[{oauth: [read]}]", defaults: [][]string{{"key"}}, diag: undeclared},
		{name: "undeclared alternative", operation: "[{oauth: []}, {key: []}]", op: [][]string{{"key"}}, diag: undeclared},
		{name: "undeclared next to declared", operation: "[{oauth: [], key: []}]", op: [][]string{{"key"}}, diag: undeclared},
		{name: "undeclared or anonymous", operation: "[{oauth: []}, {}]", op: [][]string{{}}, diag: undeclared},
		{name: "undeclared default", global: "[{oauth: []}]", diag: undeclared},
		{
			name: "selected scheme replaces the others", scheme: "key",
			global: "[{tok: []}, {basic: []}]", operation: "[{oauth: []}, {}]",
			defaults: [][]string{{"key"}}, op: [][]string{{"key"}, {}},
		},
		{name: "selected scheme and public operation", scheme: "key", global: "[{tok: []}]", operation: "[]", defaults: [][]string{{"key"}}, op: [][]string{{}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			defaults, op, diags := securityOf(t, tc.scheme, tc.global, tc.operation)
			if got := schemeNames(defaults); !reflect.DeepEqual(got, tc.defaults) {
				t.Errorf("default requirements = %v, want %v", got, tc.defaults)
			}
			if got := schemeNames(op); !reflect.DeepEqual(got, tc.op) {
				t.Errorf("operation requirements = %v, want %v", got, tc.op)
			}
			found := 0
			for _, d := range diags {
				if strings.Contains(strings.ToLower(d.Summary), "security") {
					found++
					if tc.diag == "" || !strings.Contains(d.Summary, tc.diag) {
						t.Errorf("unexpected diagnostic: %s", d)
					}
				}
			}
			if found != min(1, len(tc.diag)) {
				t.Errorf("%d security diagnostics, want %d", found, min(1, len(tc.diag)))
			}
		})
	}
}

func TestUndeclaredSchemes_ReportedOnceInOrder(t *testing.T) {
	for range 5 {
		_, _, diags := securityOf(t, "", "[{delta: [], alpha: [], gamma: []}, {beta: []}]", "[{alpha: []}]")
		var got []string
		for _, d := range diags {
			if strings.Contains(d.Summary, "undeclared scheme") {
				name, _, _ := strings.Cut(strings.TrimPrefix(d.Detail, "Scheme "), " ")
				got = append(got, name)
				if d.SourceLocation == nil || d.SourceLocation.Line == 0 {
					t.Errorf("%s has no source location", name)
				}
				if name == `"alpha"` && !strings.Contains(d.Detail, "GET /status") {
					t.Errorf("the diagnostic does not name the operation: %s", d.Detail)
				}
			}
		}
		if want := `"alpha" "beta" "delta" "gamma"`; strings.Join(got, " ") != want {
			t.Fatalf("reported %v, want %s", got, want)
		}
	}
}

func TestSelectSecurityScheme(t *testing.T) {
	tests := []struct {
		scheme   string
		want     string
		severity diagnostics.Severity
	}{
		{"key", "key", diagnostics.Unset},
		{"apiKey", "key", diagnostics.Info},
		{"basic", "basic", diagnostics.Unset},
		{"BASIC", "basic", diagnostics.Info},
		{"bearer", "", diagnostics.Error}, // tok and realTok
		{"kye", "", diagnostics.Error},
	}
	for _, tc := range tests {
		t.Run(tc.scheme, func(t *testing.T) {
			spec := []byte(`
openapi: 3.0.3
info: {title: T, version: "1"}
security: [{key: []}]
paths: {}
components:
  securitySchemes:
    key: {type: apiKey, in: header, name: X-Key}
    basic: {type: http, scheme: Basic}
    tok: {$ref: '#/components/securitySchemes/realTok'}
    realTok: {type: http, scheme: Bearer}
`)
			provider, _, diags, err := BuildProviderIR(spec, &config.Config{Security: &config.SecurityConfig{Scheme: tc.scheme}})
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, scheme := range provider.SecurityIR.Schemes {
				names = append(names, scheme.Name)
			}
			if got := strings.Join(names, " "); got != tc.want {
				t.Errorf("schemes = %q, want %q", got, tc.want)
			}
			severity := diagnostics.Unset
			for _, d := range diags {
				if strings.Contains(d.Summary, "security.scheme") {
					severity = d.Severity
				}
			}
			if severity != tc.severity {
				t.Errorf("severity = %s, want %s: %v", severity, tc.severity, diags)
			}
		})
	}
}
