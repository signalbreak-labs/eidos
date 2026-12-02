package generator_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// TestGeneratedModule_Bodies calls the generated ephemeral resources, actions,
// data sources and list resources through the plugin protocol.
func TestGeneratedModule_Bodies(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping generated-module test in -short mode")
	}
	provider, diags := buildProvider(t, readTestdata(t, "behavior/bodies.yaml"), "")
	checkUnwired(t, diags)
	addBlocks(t, provider)
	suite := strings.ReplaceAll(readTestdata(t, "behavior/bodies_behavior_test.go"),
		"example.com/bodies/", "github.com/bodies/terraform-provider-bodies/")
	dir := generateModuleFromIR(t, provider, map[string]string{"internal/provider/bodies_behavior_test.go": suite})
	runGo(t, dir, "vet", "./...")
	runGo(t, dir, "test", "-skip", "^TestAcc", "./internal/provider")
}

// checkUnwired checks that everything in bodies.yaml that is not wired, and
// nothing else, is reported with the reason.
func checkUnwired(t *testing.T, diags diagnostics.Diagnostics) {
	t.Helper()
	want := map[string]string{
		`Data source "bodies_get_status" is not wired to a remote API endpoint`: "The generated data source for GET /status only returns an error when it is used, because the API description does not say what its response contains",
		`Ephemeral resource "bodies_create_ticket" is never closed`:             `DELETE /tickets/close would close it, but the generated provider does not call it, because no attribute of a suitable type corresponds to the required query parameter "reason"`,
		`Ephemeral resource "bodies_create_ticket" is never renewed`:            "nothing in the response of POST /tickets is known to say when it expires",
		`Function "lookup_values" is not wired to a remote API endpoint`:        "Terraform requires functions to be pure",
		"no list resource is generated for GET /events":                         "no managed resource was inferred from its collection path's CRUD group",
	}
	for _, d := range diags {
		detail, ok := want[d.Summary]
		if !ok {
			for _, text := range []string{"not wired", "never closed", "never renewed", "no list resource"} {
				if strings.Contains(d.Summary, text) {
					t.Errorf("unexpected diagnostic: %s", d.Summary)
				}
			}
			continue
		}
		if d.Severity != diagnostics.Warning || !strings.Contains(d.Detail, detail) {
			t.Errorf("diagnostic %s %q does not contain %q", d.Severity, d.Detail, detail)
		}
		delete(want, d.Summary)
	}
	for summary := range want {
		t.Errorf("missing diagnostic: %s", summary)
	}
}

// addBlocks adds blocks of every nesting mode, which specs do not lead to, to
// a construct of each kind.
func addBlocks(t *testing.T, provider *ir.ProviderIR) {
	t.Helper()
	blocks := make([]ir.BlockIR, 0, 3)
	for _, mode := range []ir.BlockNestingMode{ir.NestingSingle, ir.NestingList, ir.NestingSet} {
		blocks = append(blocks, ir.BlockIR{
			Name:        fmt.Sprintf("%s_block", mode),
			NestingMode: mode,
			Schema: ir.ObjectSchemaIR{Attributes: []ir.AttributeIR{
				{Name: "key_name", WireName: "keyName", Optional: true, Schema: ir.SchemaIR{Type: ir.TypeString}},
			}},
		})
	}
	added := 0
	for i := range provider.DataSources {
		if provider.DataSources[i].Name == "list_widgets" {
			provider.DataSources[i].Schema.Blocks = slices.Clone(blocks)
			added++
		}
	}
	for i := range provider.Actions {
		if provider.Actions[i].Name == "restart_widget" {
			provider.Actions[i].ConfigSchema.Blocks = slices.Clone(blocks)
			added++
		}
	}
	for i := range provider.EphemeralResources {
		if provider.EphemeralResources[i].Name == "create_org_token" {
			provider.EphemeralResources[i].ConfigSchema.Blocks = slices.Clone(blocks)
			added++
		}
	}
	for i := range provider.ListResources {
		if provider.ListResources[i].Name == "widget" {
			provider.ListResources[i].ConfigSchema.Blocks = slices.Clone(blocks)
			added++
		}
	}
	if added != 4 {
		t.Fatalf("added blocks to %d constructs, want 4", added)
	}
}
