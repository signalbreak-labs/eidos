package generator

import (
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/ir"
)

func TestReadme(t *testing.T) {
	cfg := BuildConfig{
		ProviderName: "mycloud",
		Namespace:    "acme",
	}

	h := Harness{OutputDir: t.TempDir()}
	provider := ir.ProviderIR{
		Name:        "mycloud",
		Description: "Manages [MyCloud](https://example.com).\n\nMore.",
		ConfigSchema: ir.ObjectSchemaIR{Attributes: []ir.AttributeIR{{
			Name: "api_key", Optional: true, Sensitive: true, Schema: ir.SchemaIR{Type: ir.TypeString},
			Description: "Key. May also be set with the `MYCLOUD_API_KEY` environment variable.",
		}}},
	}
	if err := h.Generate([]File{Readme(cfg, provider, true)}); err != nil {
		t.Fatalf("Generate() error = %v", err)
	}

	content := readFile(t, h.OutputDir, "README.md")
	for _, want := range []string{
		"# mycloud Terraform Provider",
		"registry.terraform.io/acme/mycloud",
		"\n\nManages MyCloud.\n\n",
		"      source = \"acme/mycloud\"\n",
		"provider \"mycloud\" {\n  api_key = \"example\"\n}\n",
		"* `api_key` (String, optional, sensitive) - Key. May also be set with the \\`MYCLOUD\\_API\\_KEY\\` environment variable.\n",
		"prepared for publication",
		"Registry publishing is left to the operator",
		"does **not** automatically submit or list the provider",
		"make install",
		"dev_overrides",
		"~/.terraformrc",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("README.md missing %q\ncontent:\n%s", want, content)
		}
	}
}

// TestReadme_WithoutBuildFiles checks that the README does not refer to files
// that --skip-build leaves out.
func TestReadme_WithoutBuildFiles(t *testing.T) {
	provider := ir.ProviderIR{Name: "mycloud", TypeName: "mycloud"}
	for _, include := range []bool{true, false} {
		files, err := FilesForProviderIR(&provider, BuildConfigFromIR(&provider), CollectOptions{IncludeBuild: include})
		if err != nil {
			t.Fatal(err)
		}
		generated, readme := map[string]bool{}, ""
		for _, f := range files {
			generated[f.Path] = true
			if f.Path == "README.md" {
				readme = renderDocs(t, f)
			}
		}
		for text, path := range map[string]string{
			"make install": "GNUmakefile", ".goreleaser.yml": ".goreleaser.yml", "release workflow": ".github/workflows/release.yml",
		} {
			if strings.Contains(readme, text) != generated[path] {
				t.Errorf("with build files: %t: README has %q: %t, %s is generated: %t", include, text, !generated[path], path, generated[path])
			}
		}
	}
}

func TestRegistryManifest(t *testing.T) {
	cfg := BuildConfig{
		ProviderName:     "mycloud",
		Namespace:        "mycloud",
		ProtocolVersions: []string{"6.0"},
	}

	h := Harness{OutputDir: t.TempDir()}
	if err := h.Generate([]File{RegistryManifest(cfg)}); err != nil {
		t.Fatalf("Generate() error = %v", err)
	}

	content := readFile(t, h.OutputDir, "terraform-registry-manifest.json")
	for _, want := range []string{
		"\"version\": 1",
		"\"protocol_versions\": [\"6.0\"]",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("terraform-registry-manifest.json missing %q\ncontent:\n%s", want, content)
		}
	}
}

func TestRegistryManifest_Defaults(t *testing.T) {
	cfg := BuildConfig{
		ProviderName: "mycloud",
		Namespace:    "mycloud",
	}

	h := Harness{OutputDir: t.TempDir()}
	if err := h.Generate([]File{RegistryManifest(cfg)}); err != nil {
		t.Fatalf("Generate() error = %v", err)
	}

	content := readFile(t, h.OutputDir, "terraform-registry-manifest.json")
	if !strings.Contains(content, "\"protocol_versions\": [\"6.0\"]") {
		t.Errorf("terraform-registry-manifest.json missing default protocol version\ncontent:\n%s", content)
	}
}
