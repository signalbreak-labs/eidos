package generator

import (
	"bytes"
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// TestWireNamesFile verifies that wireNamesFile emits a deterministic,
// sorted wire-name map covering nested objects, lists of objects, and maps of
// objects, keyed by the generated model struct name.
func TestWireNamesFile(t *testing.T) {
	p := ir.ProviderIR{
		DataSources: []ir.DataSourceIR{
			{
				Name: "get_ship",
				Schema: ir.ObjectSchemaIR{
					Attributes: []ir.AttributeIR{
						{
							Name:     "ship_symbol",
							WireName: "shipSymbol",
							Schema:   ir.SchemaIR{Type: ir.TypeString},
						},
						{
							Name: "nav",
							Schema: ir.SchemaIR{
								Attributes: []ir.AttributeIR{
									{Name: "system_symbol", WireName: "systemSymbol", Schema: ir.SchemaIR{Type: ir.TypeString}},
									{Name: "flight_mode", WireName: "flightMode", Schema: ir.SchemaIR{Type: ir.TypeString}},
									{Name: "status", Schema: ir.SchemaIR{Type: ir.TypeString}},
								},
							},
						},
						{
							Name: "modules",
							Schema: ir.SchemaIR{
								Collection: &ir.CollectionType{
									Kind: ir.List,
									ElementType: ir.SchemaIR{
										Attributes: []ir.AttributeIR{
											{Name: "capacity", Schema: ir.SchemaIR{Type: ir.TypeInt}},
											{Name: "module_symbol", WireName: "moduleSymbol", Schema: ir.SchemaIR{Type: ir.TypeString}},
										},
									},
								},
							},
						},
						{
							Name: "labels",
							Schema: ir.SchemaIR{
								Collection: &ir.CollectionType{
									Kind: ir.Map,
									ElementType: ir.SchemaIR{
										Attributes: []ir.AttributeIR{
											{Name: "display_name", WireName: "displayName", Schema: ir.SchemaIR{Type: ir.TypeString}},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}

	body := renderFile(t, wireNamesFile(&p))

	// The model key is present and sorted.
	if !strings.Contains(body, `"GetShipDataSourceModel": {`) {
		t.Fatalf("wireNamesFile missing model key:\n%s", body)
	}

	// Nested object attributes use their wire names.
	for _, want := range []string{
		`"nav.flight_mode": "flightMode"`,
		`"nav.system_symbol": "systemSymbol"`,
		`"ship_symbol": "shipSymbol"`,
		`"modules.*.module_symbol": "moduleSymbol"`,
		`"labels.*.display_name": "displayName"`,
	} {
		if !strings.Contains(strings.Join(strings.Fields(body), " "), want) {
			t.Errorf("wireNamesFile missing %q:\n%s", want, body)
		}
	}

	// Attributes whose wire name matches the tfsdk name are omitted.
	for _, notWant := range []string{
		`"nav.status"`,
		`"modules.*.capacity"`,
	} {
		if strings.Contains(body, notWant) {
			t.Errorf("wireNamesFile should omit %q:\n%s", notWant, body)
		}
	}

	// Paths are sorted within a model.
	navIdx := strings.Index(body, `"nav.flight_mode"`)
	sysIdx := strings.Index(body, `"nav.system_symbol"`)
	if navIdx == -1 || sysIdx == -1 || navIdx > sysIdx {
		t.Errorf("wireNamesFile paths not sorted (flight_mode before system_symbol):\n%s", body)
	}
}

// renderFile returns the contents of a generated file.
func renderFile(t *testing.T, f File) string {
	t.Helper()
	var buf bytes.Buffer
	if err := f.Render(&buf); err != nil {
		t.Fatalf("render %s: %v", f.Path, err)
	}
	return buf.String()
}

// TestWireNamesFile_Empty verifies that models with no wire-name differences
// are omitted entirely.
func TestWireNamesFile_Empty(t *testing.T) {
	p := ir.ProviderIR{
		Actions: []ir.ActionIR{
			{
				Name: "dock_ship",
				ConfigSchema: ir.ObjectSchemaIR{
					Attributes: []ir.AttributeIR{
						{Name: "ship_symbol", Schema: ir.SchemaIR{Type: ir.TypeString}},
					},
				},
			},
		},
	}
	body := renderFile(t, wireNamesFile(&p))
	if strings.Contains(body, "DockShipActionModel") {
		t.Errorf("wireNamesFile should omit models with no wire-name differences:\n%s", body)
	}
}
