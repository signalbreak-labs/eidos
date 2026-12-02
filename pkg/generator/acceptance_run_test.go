package generator_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/generator"
)

// acceptanceCaseFunc matches the function with the test case of a generated
// acceptance test.
var acceptanceCaseFunc = regexp.MustCompile(`(?m)^func testAcc(\w+)Case\(server \*mockServer\)`)

// addTerraformRunner adds tests to the generated provider in dir, which are
// named TestBehavior_*. They do what Terraform would do with the generated
// examples, .tftest.hcl files and acceptance tests, but without Terraform. It
// returns the number of acceptance tests.
func addTerraformRunner(t *testing.T, dir string) int {
	t.Helper()
	files := map[string]string{"zz_terraform_test.go": readTestdata(t, "behavior/terraform_test.go")}
	acceptanceFiles, err := filepath.Glob(filepath.Join(dir, "internal", "provider", "*_acceptance_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	var cases strings.Builder
	for _, path := range acceptanceFiles {
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range acceptanceCaseFunc.FindAllSubmatch(source, -1) {
			fmt.Fprintf(&cases, "\t%q: {new%sMockServer, testAcc%sCase},\n", match[1], match[1], match[1])
		}
	}
	if cases.Len() > 0 {
		files["zz_acceptance_test.go"] = readTestdata(t, "behavior/acceptance_behavior_test.go") +
			"\nvar acceptanceTests = map[string]acceptanceTest{\n" + cases.String() + "}\n"
	}
	for name, source := range files {
		if err := os.WriteFile(filepath.Join(dir, "internal", "provider", name), []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return strings.Count(cases.String(), "\n")
}

// TestGeneratedModule_Acceptance runs the generated acceptance tests, Terraform
// tests and examples for resources of many shapes, in-process. It also checks
// that the acceptance tests, and the happy cases of the tests of single
// requests, fail when the provider does not work.
func TestGeneratedModule_Acceptance(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping generated-module test in -short mode")
	}
	provider, _ := buildProvider(t, readTestdata(t, "behavior/acceptance.yaml"), readTestdata(t, "behavior/acceptance_config.yaml"))
	opts := generator.DefaultCollectOptions()
	opts.IncludeTerraformTests = true
	dir := t.TempDir()
	if _, err := generator.Run(provider, generator.Options{Mode: generator.ModeWrite, OutputDir: dir, CollectOptions: opts}); err != nil {
		t.Fatal(err)
	}
	if got := addTerraformRunner(t, dir); got != len(provider.Resources) {
		t.Errorf("%d acceptance tests for %d resources", got, len(provider.Resources))
	}
	defects := filepath.Join(dir, "internal", "provider", "zz_defects_test.go")
	if err := os.WriteFile(defects, []byte(readTestdata(t, "behavior/acceptance_defects_test.go")), 0o600); err != nil {
		t.Fatal(err)
	}
	runGo(t, dir, "mod", "tidy")
	runGo(t, dir, "vet", "./...")
	runGo(t, dir, "test", "-skip", "^TestAcc", "./...")
	checkHappyCases(t, dir)
}
