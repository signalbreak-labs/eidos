package generator_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/generator"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/pipeline"
)

// generateModule generates the provider for spec (configured by the
// generator.yaml text cfgYAML, which may be empty) into a temporary directory,
// adds the extra files, resolves the module graph and returns the directory.
func generateModule(t *testing.T, spec, cfgYAML string, extra map[string]string) string {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping generated-module test in -short mode")
	}
	provider, _ := buildProvider(t, spec, cfgYAML)
	return generateModuleFromIR(t, provider, extra)
}

// buildProvider returns the IR for spec and the diagnostics.
func buildProvider(t *testing.T, spec, cfgYAML string) (*ir.ProviderIR, diagnostics.Diagnostics) {
	t.Helper()
	var cfg *config.Config
	if cfgYAML != "" {
		var err error
		if cfg, err = config.LoadBytes([]byte(cfgYAML)); err != nil {
			t.Fatalf("load generator.yaml: %v", err)
		}
	}
	provider, _, diags, err := pipeline.BuildProviderIR([]byte(spec), cfg)
	if err != nil {
		t.Fatalf("build provider IR: %v", err)
	}
	if diags.HasErrors() {
		t.Fatalf("provider IR has errors: %s", diags)
	}
	return provider, diags
}

// generateModuleFromIR is generateModule for a provider that has been built.
func generateModuleFromIR(t *testing.T, provider *ir.ProviderIR, extra map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	if _, err := generator.Run(provider, generator.Options{
		Mode:           generator.ModeWrite,
		OutputDir:      dir,
		CollectOptions: generator.DefaultCollectOptions(),
	}); err != nil {
		t.Fatalf("generate: %v", err)
	}
	for name, body := range extra {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	runGo(t, dir, "mod", "tidy")
	return dir
}

// runGo runs the go command in dir and fails the test with its output when it
// fails.
func runGo(t *testing.T, dir string, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go %v: %v\n%s", args, err, out)
	}
}

// readTestdata returns the contents of a file below testdata.
func readTestdata(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestGeneratedModule_AwkwardNamesCompile type-checks a provider (tests
// included) whose construct names end in words that mean something to the go
// command when they end a file name.
func TestGeneratedModule_AwkwardNamesCompile(t *testing.T) {
	dir := generateModule(t, readTestdata(t, "behavior/awkward_names.yaml"), "", nil)
	runGo(t, dir, "vet", "./...")
}

// TestGeneratedModule_Paging reads paginated lists through generated data
// sources and a list resource.
func TestGeneratedModule_Paging(t *testing.T) {
	suite := strings.ReplaceAll(readTestdata(t, "behavior/paging_behavior_test.go"),
		"example.com/paging/", "github.com/paging/terraform-provider-paging/")
	dir := generateModule(t, readTestdata(t, "behavior/paging.yaml"), `
provider: {name: paging, version: 1.0.0}
list_resource_overrides:
  - operation: listWidgets
    pagination: {style: offset, page_param: pageNumber}
`, map[string]string{"internal/provider/paging_behavior_test.go": suite})
	runGo(t, dir, "vet", "./...")
	runGo(t, dir, "test", "-run", "TestBehavior_", "./internal/provider")
}

// TestGeneratedModule_Configure configures a generated provider and checks its
// diagnostics, the credentials its requests carry and what it logs.
func TestGeneratedModule_Configure(t *testing.T) {
	suite := strings.ReplaceAll(readTestdata(t, "behavior/configure_behavior_test.go"),
		"example.com/configured/", "github.com/configured/terraform-provider-configured/")
	dir := generateModule(t, readTestdata(t, "behavior/configure.yaml"), "",
		map[string]string{"internal/provider/configure_behavior_test.go": suite})
	runGo(t, dir, "vet", "./...")
	runGo(t, dir, "test", "-run", "TestBehavior_", "./internal/provider")
}

// TestGeneratedModule_GoModIsTidy checks that go mod tidy keeps the generated
// direct requirements, and all generated indirect ones, as they are.
func TestGeneratedModule_GoModIsTidy(t *testing.T) {
	for name, opts := range map[string]generator.CollectOptions{
		"with tests":    generator.DefaultCollectOptions(),
		"without tests": {},
	} {
		for _, spec := range []string{"behavior/paging.yaml", "behavior/configure.yaml"} {
			provider, _, _, err := pipeline.BuildProviderIR([]byte(readTestdata(t, spec)), nil)
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			if _, err := generator.Run(provider, generator.Options{Mode: generator.ModeWrite, OutputDir: dir, CollectOptions: opts}); err != nil {
				t.Fatal(err)
			}
			generated := requirements(t, dir)
			runGo(t, dir, "mod", "tidy")
			tidied := requirements(t, dir)
			for line := range generated {
				if !tidied[line] {
					t.Errorf("%s, %s: go mod tidy changed or removed %q", spec, name, line)
				}
			}
			for line := range tidied {
				if !strings.Contains(line, "// indirect") && !generated[line] {
					t.Errorf("%s, %s: go mod tidy added %q", spec, name, line)
				}
			}
		}
	}
}

// requirements returns the require lines of the go.mod file in dir.
func requirements(t *testing.T, dir string) map[string]bool {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	lines := make(map[string]bool)
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "\t") {
			lines[line] = true
		}
	}
	return lines
}
