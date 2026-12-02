package generator

import (
	"fmt"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// UnwiredDiagnostics reports what the generated code of the provider's data
// sources, actions, ephemeral resources, list resources and functions does not
// do, and why. Without it, practitioners would only find out when they use
// them.
func UnwiredDiagnostics(provider ir.ProviderIR) diagnostics.Diagnostics {
	var diags diagnostics.Diagnostics
	// scaffold reports a construct whose main method only returns an error.
	scaffold := func(kind, typeName, operation, reason string) {
		if operation != "" {
			operation = " for " + operation
		}
		diags = append(diags, diagnostics.Diagnostic{
			Severity: diagnostics.Warning,
			Summary:  fmt.Sprintf("%s %q is not wired to a remote API endpoint", kind, typeName),
			Detail:   fmt.Sprintf("The generated %s%s only returns an error when it is used, because %s.", strings.ToLower(kind[:1])+kind[1:], operation, reason),
		})
	}
	missing := func(summary, format string, args ...any) {
		diags = append(diags, diagnostics.Diagnostic{
			Severity: diagnostics.Warning,
			Summary:  summary,
			Detail:   fmt.Sprintf(format, args...),
		})
	}
	for _, ds := range provider.DataSources {
		if plan := planDataSourceWiring(ds); !plan.wired {
			scaffold("Data source", dataSourceTypeName(ds), describeOperation(ds.ReadMapping), plan.unwiredReason)
		}
	}
	for _, a := range provider.Actions {
		plan := planActionWiring(a)
		if plan.invoke == nil {
			scaffold("Action", actionTypeName(a), describeOperation(a.InvokeMapping), plan.invokeReason)
		}
		for _, optional := range []struct{ key, reason string }{
			{"modify_plan_operation", plan.modifyPlanReason},
			{"validate_config_operation", plan.validateConfigReason},
		} {
			if optional.reason != "" {
				missing(fmt.Sprintf("%s of action %q has no effect", optional.key, actionTypeName(a)),
					"The operation is never called, because %s.", optional.reason)
			}
		}
	}
	for _, er := range provider.EphemeralResources {
		typeName := ephemeralResourceTypeName(er)
		plan := planEphemeralWiring(er)
		if !plan.wired {
			scaffold("Ephemeral resource", typeName, describeOperation(er.OpenMapping), plan.unwiredReason)
			continue
		}
		if plan.closeReason != "" {
			missing(fmt.Sprintf("Ephemeral resource %q is never closed", typeName),
				"%s would close it, but the generated provider does not call it, because %s. What it opens stays valid until it expires.",
				describeOperation(*er.CloseMapping), plan.closeReason)
		}
		switch {
		case plan.renewReason != "":
			missing(fmt.Sprintf("Ephemeral resource %q is never renewed", typeName),
				"%s would renew it, but the generated provider does not call it, because %s. It can expire before Terraform is done.",
				describeOperation(*er.RenewMapping), plan.renewReason)
		case plan.renew != nil && plan.expiry == nil:
			missing(fmt.Sprintf("Ephemeral resource %q is never renewed", typeName),
				"Terraform only calls Renew when the provider says when, and nothing in the response of %s is known to say when it expires. "+
					"eidos looks for a number of seconds with a name like expires_in, ttl or lease_duration, or a time with a name like expires_at or expiration. "+
					"It can expire before Terraform is done.",
				describeOperation(er.OpenMapping))
		}
	}
	for _, lr := range usableListResources(&provider) {
		if plan := planListResourceWiring(lr); !plan.wired {
			scaffold("List resource", listResourceTypeName(lr), describeOperation(lr.ListMapping), plan.unwiredReason)
		}
	}
	for _, fn := range provider.Functions {
		scaffold("Function", functionName(fn), fn.SourceOperation, functionUnwiredReason+
			". To use the operation, make it a data source with a datasource_overrides entry in generator.yaml; "+
			"keep the function only to write its Run method by hand")
	}
	return diags
}

// functionUnwiredReason says why functions never call the API.
const functionUnwiredReason = "Terraform requires functions to be pure: the same arguments have to give the same result, " +
	"without access to the network or the provider configuration, so a function cannot call the API"

// describeOperation names an operation for a diagnostic. It returns "" if there
// is none.
func describeOperation(op ir.OperationMappingIR) string {
	return strings.TrimSpace(op.Method + " " + op.PathTemplate)
}
