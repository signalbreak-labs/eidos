package pipeline

import (
	"fmt"
	"slices"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/transformer"
)

// dropUnsupportedSchemes removes the security schemes that the generated client
// cannot use, such as mutual TLS or HTTP digest, and the alternatives that need
// them. An operation with another alternative uses that one. It is an error
// when a request of the provider has none: without the scheme, it would be sent
// without authentication. It runs when all constructs are final, so that
// operations which are left out of the provider do not matter.
func dropUnsupportedSchemes(preview *ir.ProviderIR, diags *diagnostics.Diagnostics) {
	reasons := make(map[string]string)
	security := &preview.SecurityIR
	for _, scheme := range security.Schemes {
		if _, err := transformer.MapSecuritySchemeToProviderConfig(scheme, security.Schemes); err != nil {
			reasons[scheme.Name] = err.Error()
		}
	}
	if len(reasons) == 0 {
		return
	}
	security.Schemes = slices.DeleteFunc(security.Schemes, func(s ir.SecuritySchemeIR) bool { return reasons[s.Name] != "" })

	blocked := make(map[string][]string) // requests by scheme
	defaults, missingDefaults := usableAlternatives(security.DefaultRequirements, reasons)
	for _, m := range requestMappings(preview) {
		missing := missingDefaults
		if m.SecurityRequirements != nil {
			var usable []map[string][]string
			usable, missing = usableAlternatives(m.SecurityRequirements, reasons)
			if len(usable) > 0 {
				m.SecurityRequirements = usable
			}
		}
		for _, name := range missing {
			request := m.Method + " " + m.PathTemplate
			if !slices.Contains(blocked[name], request) {
				blocked[name] = append(blocked[name], request)
			}
		}
	}
	security.DefaultRequirements = defaults

	for _, name := range SortedKeys(reasons) {
		*diags = append(*diags, unsupportedSchemeDiagnostic(name, reasons[name], blocked[name]))
	}
}

// usableAlternatives returns the alternatives without an unsupported scheme, or,
// if there is none, the unsupported schemes of all of them.
func usableAlternatives(alternatives []map[string][]string, unsupported map[string]string) (usable []map[string][]string, missing []string) {
	for _, alternative := range alternatives {
		found := len(missing)
		for _, name := range SortedKeys(alternative) {
			if unsupported[name] != "" {
				missing = append(missing, name)
			}
		}
		if len(missing) == found {
			usable = append(usable, alternative)
		}
	}
	if len(usable) > 0 {
		missing = nil
	}
	return usable, missing
}

// unsupportedSchemeDiagnostic reports an unsupported scheme and the requests
// that have no other way to authenticate.
func unsupportedSchemeDiagnostic(name, reason string, requests []string) diagnostics.Diagnostic {
	if len(requests) == 0 {
		return diagnostics.Diagnostic{
			Severity: diagnostics.Warning,
			Summary:  fmt.Sprintf("security scheme %q is not supported and left out", name),
			Detail:   reason + ". Every request of the provider can do without it.",
		}
	}
	const most = 5
	listed := strings.Join(requests[:min(len(requests), most)], ", ")
	if len(requests) > most {
		listed += fmt.Sprintf(" and %d more", len(requests)-most)
	}
	return diagnostics.Diagnostic{
		Severity: diagnostics.Error,
		Summary:  fmt.Sprintf("security scheme %q is not supported, but requests need it", name),
		Detail: fmt.Sprintf("%s. These requests have no other way to authenticate: %s. "+
			"Exclude their operations with skip_operations, or choose a supported scheme that the API accepts with security.scheme.",
			reason, listed),
	}
}

// requestMappings returns the mappings of all requests that a provider sends.
func requestMappings(preview *ir.ProviderIR) []*ir.OperationMappingIR {
	var mappings []*ir.OperationMappingIR
	add := func(candidates ...*ir.OperationMappingIR) {
		for _, m := range candidates {
			if m != nil && m.PathTemplate != "" {
				mappings = append(mappings, m)
			}
		}
	}
	for i := range preview.Resources {
		m := &preview.Resources[i].CRUDMapping
		add(&m.Create, &m.Read, m.Update, &m.Delete)
	}
	for i := range preview.DataSources {
		add(&preview.DataSources[i].ReadMapping)
	}
	for i := range preview.Actions {
		a := &preview.Actions[i]
		add(&a.InvokeMapping, a.ModifyPlanMapping, a.ValidateConfigMapping)
	}
	for i := range preview.EphemeralResources {
		e := &preview.EphemeralResources[i]
		add(&e.OpenMapping, e.RenewMapping, e.CloseMapping)
	}
	for i := range preview.ListResources {
		add(&preview.ListResources[i].ListMapping)
	}
	return mappings
}
