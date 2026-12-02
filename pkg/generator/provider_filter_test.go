package generator

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/ir"
)

func TestFilterProviderIR_IncludeExclude(t *testing.T) {
	provider := &ir.ProviderIR{
		Name: "test",
		Resources: []ir.ResourceIR{
			{Name: "pet"},
			{Name: "owner"},
			{Name: "admin_user"},
		},
		DataSources: []ir.DataSourceIR{
			{Name: "pet"},
			{Name: "stats"},
		},
	}

	filter := ProviderFilter{
		Resources: ConstructFilter{
			Include: []string{"pet", "owner"},
			Exclude: []string{"admin_*"},
		},
		DataSources: ConstructFilter{
			Exclude: []string{"stats"},
		},
	}

	got := FilterProviderIR(provider, filter)
	if len(got.Resources) != 2 || got.Resources[0].Name != "pet" || got.Resources[1].Name != "owner" {
		t.Errorf("unexpected resources: %+v", got.Resources)
	}
	if len(got.DataSources) != 1 || got.DataSources[0].Name != "pet" {
		t.Errorf("unexpected data sources: %+v", got.DataSources)
	}

	// Original provider must be unchanged.
	if len(provider.Resources) != 3 {
		t.Errorf("original provider was mutated")
	}
}

func TestConstructFilter_EmptyKeepsAll(t *testing.T) {
	f := ConstructFilter{}
	for _, name := range []string{"a", "b", "c"} {
		if !f.matches(name) {
			t.Errorf("expected %q to match empty filter", name)
		}
	}
}

func TestConstructFilter_ExcludeOnly(t *testing.T) {
	f := ConstructFilter{Exclude: []string{"admin_*"}}
	if !f.matches("pet") {
		t.Error("expected pet to match")
	}
	if f.matches("admin_user") {
		t.Error("expected admin_user to be excluded")
	}
}

func TestConstructFilter_IncludeOnly(t *testing.T) {
	f := ConstructFilter{Include: []string{"pet*"}}
	if !f.matches("pet") {
		t.Error("expected pet to match")
	}
	if !f.matches("pets") {
		t.Error("expected pets to match")
	}
	if f.matches("owner") {
		t.Error("expected owner to be excluded")
	}
}

func TestFilterProviderIR_NilProvider(t *testing.T) {
	if FilterProviderIR(nil, ProviderFilter{}) != nil {
		t.Error("expected nil provider to remain nil")
	}
}

// TestProviderFilter_Validate_RejectsInvalidPattern checks that a
// malformed include/exclude pattern (an unmatched "[") is rejected by Validate
// with a diagnostic naming the family and pattern, instead of silently
// matching nothing and filtering out an entire construct family.
func TestProviderFilter_Validate_RejectsInvalidPattern(t *testing.T) {
	cases := []struct {
		name   string
		filter ProviderFilter
		want   string
	}{
		{
			name:   "invalid include in resources",
			filter: ProviderFilter{Resources: ConstructFilter{Include: []string{"["}}},
			want:   "invalid resources include pattern",
		},
		{
			name:   "invalid exclude in data_sources",
			filter: ProviderFilter{DataSources: ConstructFilter{Exclude: []string{"["}}},
			want:   "invalid data_sources exclude pattern",
		},
		{
			name:   "invalid include in actions",
			filter: ProviderFilter{Actions: ConstructFilter{Include: []string{"a["}}},
			want:   "invalid actions include pattern",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.filter.Validate()
			if err == nil {
				t.Fatal("expected error for invalid pattern, got nil")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error to mention %q, got: %v", tc.want, err)
			}
		})
	}
}

// TestProviderFilter_Validate_AcceptsValidPatterns confirms valid patterns and
// empty patterns do not produce errors.
func TestProviderFilter_Validate_AcceptsValidPatterns(t *testing.T) {
	filter := ProviderFilter{
		Resources:   ConstructFilter{Include: []string{"pet*", "owner"}, Exclude: []string{"admin_*"}},
		DataSources: ConstructFilter{Include: []string{""}},
		Actions:     ConstructFilter{Exclude: []string{"a", "b*"}},
	}
	if err := filter.Validate(); err != nil {
		t.Fatalf("expected no error for valid patterns, got: %v", err)
	}
}

// TestConstructFilter_MatchesInvalidPatternIsFalse confirms matchPattern's
// defensive fallback: even without Validate, a malformed pattern returns
// false rather than panicking.
func TestConstructFilter_MatchesInvalidPatternIsFalse(t *testing.T) {
	f := ConstructFilter{Include: []string{"["}}
	defer func() {
		if rec := recover(); rec != nil {
			t.Fatalf("matches panicked on invalid pattern: %v", rec)
		}
	}()
	if f.matches("pet") {
		t.Error("expected invalid include pattern to not match")
	}
}

// TestFilter_OrphanedListResource checks that a list resource is neither
// registered nor documented without its managed resource, which would make the
// whole provider fail to load, and that this is reported.
func TestFilter_OrphanedListResource(t *testing.T) {
	provider := &ir.ProviderIR{
		Name:          "mycloud",
		Resources:     []ir.ResourceIR{{Name: "pet", TypeName: "mycloud_pet"}, {Name: "toy", TypeName: "mycloud_toy"}},
		ListResources: []ir.ListResourceIR{{Name: "pet", TypeName: "mycloud_pet", Registerable: true}, {Name: "toy", TypeName: "mycloud_toy", Registerable: true}},
	}
	filter := ProviderFilter{Resources: ConstructFilter{Exclude: []string{"pet"}}}
	filtered := FilterProviderIR(provider, filter)
	if len(filtered.ListResources) != 1 || filtered.ListResources[0].Name != "toy" {
		t.Errorf("list resources = %+v, want only toy", filtered.ListResources)
	}
	if len(provider.ListResources) != 2 {
		t.Error("the original provider was modified")
	}
	f, err := ProviderFile(*filtered)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := f.Render(&buf); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "PetListResource") || !strings.Contains(buf.String(), "ToyListResource") {
		t.Errorf("provider.go registers the wrong list resources:\n%s", buf.String())
	}

	diags := FilterDiagnostics(provider, filter)
	if len(diags) != 1 || diags[0].Summary != "List resource is not generated" || !strings.Contains(diags[0].Detail, "mycloud_pet") {
		t.Errorf("diagnostics = %v", diags)
	}
	filter.ListResources.Exclude = []string{"pet"}
	if diags := FilterDiagnostics(provider, filter); len(diags) != 0 {
		t.Errorf("unexpected diagnostics: %v", diags)
	}
}

func TestFilterDiagnostics_PatternsWithoutEffect(t *testing.T) {
	provider := &ir.ProviderIR{
		Resources:   []ir.ResourceIR{{Name: "pet"}},
		DataSources: []ir.DataSourceIR{{Name: "list_pets"}},
	}
	diags := FilterDiagnostics(provider, ProviderFilter{
		Resources:   ConstructFilter{Include: []string{"p*"}, Exclude: []string{"dog", "cat*"}},
		DataSources: ConstructFilter{Include: []string{"typo*"}},
		Actions:     ConstructFilter{Exclude: []string{"reboot"}},
	})
	got := make([]string, 0, len(diags))
	for _, d := range diags {
		got = append(got, d.Summary+": "+d.Detail)
	}
	want := []string{
		`Filter pattern matches nothing: These patterns in generation.resources of generator.yaml match none of its 1 constructs: "dog", "cat*".`,
		`Filter pattern matches nothing: These patterns in generation.datasources of generator.yaml match none of its 1 constructs: "typo*".`,
		`Filter excludes a whole construct family: generation.datasources of generator.yaml excludes all 1 of its constructs.`,
		`Filter pattern matches nothing: These patterns in generation.actions of generator.yaml match none of its 0 constructs: "reboot".`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("diagnostics =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestFilterProviderIR_EndpointNeedsRequests checks that endpoint goes away
// together with the last construct that sends requests.
func TestFilterProviderIR_EndpointNeedsRequests(t *testing.T) {
	provider := sampleProviderWithDataSourceIR(listDataSourceIR())
	provider.ConfigSchema.Attributes = []ir.AttributeIR{{Name: EndpointAttribute, Optional: true, Schema: ir.SchemaIR{Type: ir.TypeString}}}
	if got := FilterProviderIR(&provider, ProviderFilter{}); len(got.ConfigSchema.Attributes) != 1 {
		t.Errorf("attributes = %v, want endpoint", got.ConfigSchema.Attributes)
	}
	if got := FilterProviderIR(&provider, ProviderFilter{DataSources: ConstructFilter{Exclude: []string{"*"}}}); len(got.ConfigSchema.Attributes) != 0 {
		t.Errorf("attributes = %v, want none", got.ConfigSchema.Attributes)
	}
	if len(provider.ConfigSchema.Attributes) != 1 {
		t.Error("the original provider was modified")
	}
}
