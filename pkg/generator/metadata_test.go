package generator

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

func TestRun_UsesProviderMetadata(t *testing.T) {
	run := func(cfg *config.Config) (readme, emitted string) {
		t.Helper()
		out := t.TempDir()
		if _, err := Run(&ir.ProviderIR{Name: "things", FullName: "terraform-provider-things"}, Options{
			Mode: ModeWrite, OutputDir: out, CollectOptions: CollectOptionsFromConfig(cfg),
		}); err != nil {
			t.Fatalf("Run: %v", err)
		}
		return readTestFile(t, filepath.Join(out, "README.md")), readTestFile(t, filepath.Join(out, "generator.yaml"))
	}

	readme, emitted := run(&config.Config{Provider: config.ProviderConfig{
		Name: "things", Version: "0.1.0", DisplayName: "Acme Things", Author: "Jo Doe", ContactEmail: "jo@example.com", License: "MPL-2.0",
	}})
	for _, want := range []string{"# Acme Things Terraform Provider\n", "\n## Maintainer\n\nJo Doe (jo@example.com)\n", "\n## License\n\nMPL-2.0\n"} {
		if !strings.Contains(readme, want) {
			t.Errorf("README.md does not contain %q:\n%s", want, readme)
		}
	}
	if !strings.Contains(emitted, "display_name: Acme Things\n") {
		t.Errorf("the emitted generator.yaml lost the display name:\n%s", emitted)
	}

	plain, _ := run(nil)
	// Starter configs contain this display name, so it must not change the title.
	starter, _ := run(&config.Config{Provider: config.ProviderConfig{Name: "things", Version: "0.1.0", DisplayName: "terraform-provider-things"}})
	for name, readme := range map[string]string{"no config": plain, "starter config": starter} {
		if !strings.HasPrefix(readme, "# things Terraform Provider\n") || strings.Contains(readme, "## Maintainer") || strings.Contains(readme, "## License") {
			t.Errorf("%s: unexpected README.md:\n%s", name, readme)
		}
	}
}

func TestCollectOptionsFromConfig_TerraformTests(t *testing.T) {
	enabled := true
	if !CollectOptionsFromConfig(&config.Config{GenerateTerraformTests: &enabled}).IncludeTerraformTests {
		t.Error("generate_terraform_tests: true did not enable the tests")
	}
	if CollectOptionsFromConfig(nil).IncludeTerraformTests || CollectOptionsFromConfig(&config.Config{}).IncludeTerraformTests {
		t.Error("the Terraform tests must be off by default")
	}
}
