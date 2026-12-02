package generator

import (
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// TestUnwiredDiagnostics checks that each request that cannot be sent is
// reported once, with its operation and the reason.
func TestUnwiredDiagnostics(t *testing.T) {
	str := ir.SchemaIR{Type: ir.TypeString}
	output := ir.ObjectSchemaIR{Attributes: []ir.AttributeIR{{Name: "name", Computed: true, Schema: str}}}
	get := func(path string) ir.OperationMappingIR {
		return ir.OperationMappingIR{Method: "GET", PathTemplate: path}
	}
	form := ir.OperationMappingIR{Method: "POST", PathTemplate: "/jobs", FormDataParams: []ir.ParamIR{{Name: "file", In: "formData"}}}
	xml := ir.OperationMappingIR{Method: "POST", PathTemplate: "/checks", BodySchema: &ir.SchemaIR{}, MediaType: "application/xml"}
	body := ir.OperationMappingIR{Method: "POST", PathTemplate: "/plans", BodySchema: &ir.SchemaIR{}}

	diags := UnwiredDiagnostics(ir.ProviderIR{
		Resources: []ir.ResourceIR{{Name: "a", TypeName: "t_a"}},
		DataSources: []ir.DataSourceIR{
			{Name: "wired", Schema: output, ReadMapping: get("/things")},
			{Name: "no_output", ReadMapping: get("/status")},
			{Name: "no_parameter", Schema: output, ReadMapping: get("/things/{id}")},
		},
		Actions: []ir.ActionIR{
			{Name: "wired", TypeName: "wired", InvokeMapping: body},
			{Name: "form", TypeName: "form", InvokeMapping: form},
			{Name: "xml", TypeName: "xml", InvokeMapping: xml},
			{Name: "none", TypeName: "none"},
			{Name: "preflight", TypeName: "preflight", InvokeMapping: body, ModifyPlanMapping: &body, ValidateConfigMapping: &xml},
			{Name: "ignored", TypeName: "ignored", InvokeMapping: get("/ignored"), ConfigSchema: ir.ObjectSchemaIR{Attributes: []ir.AttributeIR{{Name: "size", Required: true, Schema: str}}}},
		},
		ListResources: []ir.ListResourceIR{
			{Name: "a", TypeName: "t_a", ListMapping: get("/as")},
			// Not generated, and reported by the pipeline.
			{Name: "b", TypeName: "t_b", ListMapping: get("/bs")},
		},
		Functions: []ir.FunctionIR{{Name: "convert", SourceOperation: "convertUnits"}},
	})
	want := []string{
		`Data source "no_output" is not wired to a remote API endpoint: The generated data source for GET /status only returns an error when it is used, because the API description does not say what its response contains.`,
		`Data source "no_parameter" is not wired to a remote API endpoint: The generated data source for GET /things/{id} only returns an error when it is used, because no string, number or boolean attribute corresponds to the path parameter "id".`,
		`Action "form" is not wired to a remote API endpoint: The generated action for POST /jobs only returns an error when it is used, because its request sends form data, and this kind of construct can only send JSON.`,
		`Action "xml" is not wired to a remote API endpoint: The generated action for POST /checks only returns an error when it is used, because its request body is application/xml, and this kind of construct can only send JSON.`,
		`Action "none" is not wired to a remote API endpoint: The generated action only returns an error when it is used, because it has no operation to call.`,
		`modify_plan_operation of action "preflight" has no effect: The operation is never called, because its request has a body.`,
		`validate_config_operation of action "preflight" has no effect: The operation is never called, because its request body is application/xml, and this kind of construct can only send JSON.`,
		`Action "ignored" is not wired to a remote API endpoint: The generated action for GET /ignored only returns an error when it is used, because its request does not send the required argument "size".`,
		`List resource "t_a" is not wired to a remote API endpoint: The generated list resource for GET /as only returns an error when it is used, because nothing in its response is known to identify the listed objects.`,
		`Function "convert" is not wired to a remote API endpoint: The generated function for convertUnits only returns an error when it is used, because Terraform requires functions to be pure`,
	}
	if len(diags) != len(want) {
		t.Errorf("%d diagnostics, want %d", len(diags), len(want))
	}
	for i, d := range diags[:min(len(diags), len(want))] {
		if got := d.Summary + ": " + d.Detail; d.Severity != diagnostics.Warning || !strings.HasPrefix(got, want[i]) {
			t.Errorf("%s: got\n%s\nwant\n%s", d.Severity, got, want[i])
		}
	}
}
