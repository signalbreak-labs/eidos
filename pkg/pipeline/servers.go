package pipeline

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/generator"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/parser"
)

// serverVariable matches a variable in a server URL template.
var serverVariable = regexp.MustCompile(`\{[^{}]*\}`)

// resolveBaseURL returns the URL that the generated client sends requests to
// unless the practitioner sets the provider's endpoint, or "" when there is no
// usable one. It is generator.yaml's client.base_url_template or else the first
// usable one of its servers or, when it has none, the spec's: an absolute http or https URL once its
// variables have their default values and, when it is relative and the spec was
// read from a URL, it is resolved against that.
//
// Everything that makes the result differ from what the spec says is reported.
func resolveBaseURL(spec *parser.Spec, cfg *config.Config, diags *diagnostics.Diagnostics) string {
	report := func(severity diagnostics.Severity, location parser.SourceLocation, summary, detail string) {
		d := diagnostics.Diagnostic{Severity: severity, Summary: summary, Detail: detail}
		if location != (parser.SourceLocation{}) {
			d.SourceLocation = &location
		}
		*diags = append(*diags, d)
	}

	servers := effectiveServers(spec, cfg)
	if cfg != nil && cfg.Client != nil && cfg.Client.BaseURLTemplate != "" {
		configured := parser.Server{URL: cfg.Client.BaseURLTemplate}
		if len(servers) > 0 {
			configured.Variables = servers[0].Variables
		}
		servers = []parser.Server{configured}
	}
	var problems []string
	for i := range servers {
		server := &servers[i]
		resolved, defaults, err := resolveServerURL(server)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s (%s)", server.URL, err))
			continue
		}
		if i > 0 {
			report(diagnostics.Warning, server.SourceLocation, "The first server cannot be the default base URL",
				fmt.Sprintf("The generated provider uses %s by default, because these servers before it cannot be used: %s.",
					resolved, strings.Join(problems, ", ")))
		}
		if len(defaults) > 0 {
			report(diagnostics.Info, server.SourceLocation, "Server variables are set to their defaults",
				fmt.Sprintf("The generated provider uses %s by default, which is %s with %s. "+
					"Practitioners can set the provider's endpoint to use other values.",
					resolved, server.URL, strings.Join(defaults, ", ")))
		}
		return resolved
	}
	reason := "The spec declares no servers"
	if len(problems) > 0 {
		reason = "None of the server URLs can be used: " + strings.Join(problems, ", ")
	}
	report(diagnostics.Warning, spec.SourceLocation, "The generated provider has no default base URL",
		reason+". The provider's endpoint argument is therefore required. To give it a default, add an absolute URL to the "+
			"spec's servers or set client.base_url_template in generator.yaml.")
	return ""
}

// effectiveServers returns generator.yaml's servers or, when it has none, the
// spec's.
func effectiveServers(spec *parser.Spec, cfg *config.Config) []parser.Server {
	if cfg == nil || len(cfg.Servers) == 0 {
		return spec.Servers
	}
	servers := make([]parser.Server, 0, len(cfg.Servers))
	for _, s := range cfg.Servers {
		server := parser.Server{URL: s.URL, Description: s.Description}
		if len(s.Variables) > 0 {
			server.Variables = make(map[string]*parser.ServerVariable, len(s.Variables))
			for name, v := range s.Variables {
				server.Variables[name] = &parser.ServerVariable{Default: v.Default, Enum: v.Enum, Description: v.Description}
			}
		}
		servers = append(servers, server)
	}
	return servers
}

// resolveServerURL returns the absolute URL of server and a description of each
// variable in it, or an error when it has none.
func resolveServerURL(server *parser.Server) (resolved string, defaults []string, err error) {
	raw := serverVariable.ReplaceAllStringFunc(strings.TrimSpace(server.URL), func(match string) string {
		name := match[1 : len(match)-1]
		variable := server.Variables[name]
		if variable == nil || variable.Default == "" {
			if err == nil {
				err = fmt.Errorf("variable %s has no default", match)
			}
			return match
		}
		description := fmt.Sprintf("%s = %q", name, variable.Default)
		if len(defaults) == 0 || defaults[len(defaults)-1] != description {
			defaults = append(defaults, description)
		}
		return variable.Default
	})
	if err != nil {
		return "", nil, err
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", nil, fmt.Errorf("not a valid URL")
	}
	if u.Scheme == "" {
		source, parseErr := url.Parse(server.SourceLocation.File)
		if parseErr != nil || (source.Scheme != "http" && source.Scheme != "https") {
			return "", nil, fmt.Errorf("relative to an unknown URL")
		}
		u = source.ResolveReference(u)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", nil, fmt.Errorf("not an http or https URL")
	}
	return u.String(), defaults, nil
}

// endpointAttribute returns the provider argument that overrides the base URL,
// or sets it when there is no default.
func endpointAttribute(baseURL string) ir.AttributeIR {
	endpoint := ir.AttributeIR{
		Name:     generator.EndpointAttribute,
		Schema:   ir.SchemaIR{Type: ir.TypeString},
		Optional: true,
		Description: "Overrides the default API base URL derived from the OpenAPI servers. " +
			"Useful for directing the provider at a test or mock server.",
	}
	if baseURL == "" {
		endpoint.Optional, endpoint.Required = false, true
		endpoint.Description = "Base URL of the API, such as https://api.example.com/v1."
	}
	return endpoint
}
