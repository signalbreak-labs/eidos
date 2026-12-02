package generator

import (
	"slices"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// TestPlanRequest_ParametersWithSimilarNames checks that each parameter takes
// its value from the attribute that was created for it, although its name
// converts to the name of another attribute, and that a body property with such
// a name is still sent in the body.
func TestPlanRequest_ParametersWithSimilarNames(t *testing.T) {
	text := ir.SchemaIR{Type: ir.TypeString}
	config := ir.ObjectSchemaIR{Attributes: []ir.AttributeIR{
		{Name: "foo_bar", Parameter: "foo_bar", Optional: true, Schema: text},
		{Name: "foo_bar_2", Parameter: "fooBar", Optional: true, Schema: text},
		{Name: "page_size", WireName: "page_size", Optional: true, Schema: text},
		{Name: "page_size_2", Parameter: "pageSize", Optional: true, Schema: text},
	}}
	plan, reason := planRequest(ir.OperationMappingIR{
		Method: "POST", PathTemplate: "/run", MediaType: "application/json", BodySchema: &ir.SchemaIR{},
		QueryParams: []ir.ParamIR{
			{Name: "fooBar", Schema: text}, {Name: "foo_bar", Schema: text}, {Name: "pageSize", Schema: text},
		},
	}, config, true)
	if reason != "" {
		t.Fatal(reason)
	}
	fields := make([]string, 0, len(plan.queryParams))
	for _, p := range plan.queryParams {
		fields = append(fields, p.name+"="+p.field)
	}
	if want := []string{"fooBar=FooBar2", "foo_bar=FooBar", "pageSize=PageSize2"}; !slices.Equal(fields, want) {
		t.Errorf("query parameters = %v, want %v", fields, want)
	}
	if want := []string{"page_size"}; !slices.Equal(plan.bodyAttributes, want) {
		t.Errorf("body attributes = %v, want %v", plan.bodyAttributes, want)
	}
}
