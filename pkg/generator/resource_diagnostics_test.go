package generator

import (
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// TestResourceDiagnostics checks that each limit of the generated resources is
// reported once, with its cause.
func TestResourceDiagnostics(t *testing.T) {
	str := ir.SchemaIR{Type: ir.TypeString}
	apiVersion := []ir.ParamIR{{Name: "v", In: "path", Schema: ir.SchemaIR{Type: ir.TypeString, EnumValues: []any{"v4", "v5"}}}}
	resource := func(name string, change func(*ir.ResourceIR)) ir.ResourceIR {
		r := ir.ResourceIR{
			TypeName: name,
			Schema:   ir.ObjectSchemaIR{Attributes: []ir.AttributeIR{{Name: "id", Computed: true, Schema: str}}},
			CRUDMapping: ir.CRUDMappingIR{
				Create: ir.OperationMappingIR{Method: "POST", PathTemplate: "/x"},
				Read:   ir.OperationMappingIR{Method: "GET", PathTemplate: "/x/{id}"},
				Update: &ir.OperationMappingIR{Method: "PUT", PathTemplate: "/x/{id}"},
				Delete: ir.OperationMappingIR{Method: "DELETE", PathTemplate: "/x/{id}"},
			},
		}
		change(&r)
		return r
	}
	versioned := func(r *ir.ResourceIR) {
		for _, op := range []*ir.OperationMappingIR{&r.CRUDMapping.Create, &r.CRUDMapping.Read, r.CRUDMapping.Update, &r.CRUDMapping.Delete} {
			op.PathTemplate, op.PathParams = "/{v}"+op.PathTemplate, apiVersion
		}
	}
	diags := ResourceDiagnostics([]ir.ResourceIR{
		resource("fine", func(*ir.ResourceIR) {}),
		resource("no_read", func(r *ir.ResourceIR) { r.CRUDMapping.Read = ir.OperationMappingIR{} }),
		resource("no_parent", func(r *ir.ResourceIR) { r.CRUDMapping.Delete.PathTemplate = "/{a}/x/{b}" }),
		resource("no_param", func(r *ir.ResourceIR) {
			r.CRUDMapping.Update.QueryParams = []ir.ParamIR{{Name: "scope", In: "query", Required: true}}
		}),
		resource("list", func(r *ir.ResourceIR) {
			r.CRUDMapping.Read = ir.OperationMappingIR{Method: "GET", PathTemplate: "/x", ResponseIsCollection: true}
			r.Schema.Attributes[0].Name = "name"
			r.CRUDMapping.Delete.PathTemplate, r.CRUDMapping.Update = "/x", nil
		}),
		resource("block", func(r *ir.ResourceIR) {
			r.Schema.Blocks = []ir.BlockIR{{Name: "rule", NestingMode: ir.NestingList, Schema: ir.ObjectSchemaIR{
				Attributes: []ir.AttributeIR{{Name: "free", Optional: true, Schema: ir.SchemaIR{Type: ir.TypeDynamic}}},
			}}}
		}),
		resource("first", versioned), resource("second", versioned),
	})
	want := []string{
		`Resource "no_read" is not wired to a remote API endpoint|because it has no read operation.`,
		`Resource "no_parent" is not wired to a remote API endpoint|no attribute can fill {a} in the path of DELETE /{a}/x/{b}`,
		`Resource "no_param" cannot be updated|no attribute can supply the required query parameter "scope" of PUT /x/{id}`,
		`Resource "list" is not wired to a remote API endpoint|GET /x returns a list, and the resource has no identifier attribute`,
		`Nested attribute is not generated|"rule.free" of resource "block"`,
		`Path parameter always has its first value|{v} can be one of v4, v5. No attribute supplies it, so the requests of these resources always use "v4": first, second.`,
	}
	if len(diags) != len(want) {
		t.Errorf("got %d diagnostics, want %d:\n%s", len(diags), len(want), diags)
	}
	for i, w := range want {
		summary, detail, _ := strings.Cut(w, "|")
		if i < len(diags) && (diags[i].Summary != summary || !strings.Contains(diags[i].Detail, detail)) {
			t.Errorf("diagnostic %d = %s: %s\nwant %s: ...%s", i, diags[i].Summary, diags[i].Detail, summary, detail)
		}
	}
}
