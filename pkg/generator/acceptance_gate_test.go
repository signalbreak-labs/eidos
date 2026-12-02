package generator_test

import (
	"bytes"
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/api"
	"github.com/signalbreak-labs/eidos/pkg/generator"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/pipeline"
)

// tfAccAssignment matches TF_ACC=1 in shell and make, and TF_ACC: "1" in YAML.
var tfAccAssignment = regexp.MustCompile(`TF_ACC["']?\s*[=:]`)

// TestGeneratedCode_LeavesTFACCToTheUser checks that a plain "go test ./..." in a
// generated provider never runs its acceptance tests, which download and run
// Terraform: the generated code neither sets TF_ACC nor uses a way around it,
// and only the testacc target of the makefile sets it.
func TestGeneratedCode_LeavesTFACCToTheUser(t *testing.T) {
	opts := generator.DefaultCollectOptions()
	opts.IncludeTerraformTests = true
	opts.IncludeDynamicRelease = true

	acceptanceTests, testaccTargets := 0, 0
	for _, tc := range goldenCases {
		for path, body := range renderAll(t, referenceProvider(t, tc.spec), opts) {
			if strings.HasSuffix(path, ".go") {
				acceptanceTests += checkAcceptanceGate(t, tc.name+"/"+path, body)
				continue
			}
			for _, line := range strings.Split(body, "\n") {
				if !tfAccAssignment.MatchString(line) || strings.Contains(line, "@echo") {
					continue
				}
				if path != "GNUmakefile" || line != "\tTF_ACC=1 go test -v -cover -timeout 120m ./..." {
					t.Errorf("%s/%s sets TF_ACC: %s", tc.name, path, line)
					continue
				}
				testaccTargets++
			}
			if path == "GNUmakefile" && !strings.Contains(body, "\ntestacc:\n\tTF_ACC=1 go test ") {
				t.Errorf("%s: the testacc target does not set TF_ACC", tc.name)
			}
		}
	}
	if acceptanceTests == 0 || testaccTargets != len(goldenCases) {
		t.Errorf("checked %d acceptance tests and %d makefiles, want some and %d", acceptanceTests, testaccTargets, len(goldenCases))
	}
}

// checkAcceptanceGate reports the ways in which a generated Go file would run
// Terraform without TF_ACC, and returns the number of its acceptance tests.
func checkAcceptanceGate(t testing.TB, path, body string) int {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, body, parser.SkipObjectResolution)
	if err != nil {
		t.Errorf("parse %s: %v", path, err)
		return 0
	}
	tests := 0
	for _, decl := range file.Decls {
		name := ""
		if fn, ok := decl.(*ast.FuncDecl); ok {
			name = fn.Name.Name
		}
		ast.Inspect(decl, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.BasicLit:
				if n.Kind == token.STRING && strings.Contains(n.Value, "TF_ACC") {
					t.Errorf("%s: %s names TF_ACC: %s", path, name, n.Value)
				}
			case *ast.Ident:
				switch n.Name {
				case "EnvTfAcc", "TestEnvVar", "UnitTest", "IsUnitTest":
					t.Errorf("%s: %s uses %s", path, name, n.Name)
				}
			case *ast.SelectorExpr:
				pkg, ok := n.X.(*ast.Ident)
				if !ok || pkg.Name != "resource" || (n.Sel.Name != "Test" && n.Sel.Name != "ParallelTest") {
					return true
				}
				tests++
				if !strings.HasPrefix(name, "TestAcc") {
					t.Errorf("%s: %s runs an acceptance test, but -skip '^TestAcc' does not skip it", path, name)
				}
			}
			return true
		})
	}
	return tests
}

// TestCheckAcceptanceGate checks that each way around TF_ACC is found.
func TestCheckAcceptanceGate(t *testing.T) {
	for _, tc := range []struct {
		body string
		ok   bool
	}{
		{"func TestAccX(t *testing.T) { resource.Test(t, resource.TestCase{}) }", true},
		{`func TestAccX(t *testing.T) { t.Setenv("TF_ACC", "1"); resource.Test(t, resource.TestCase{}) }`, false},
		{`func init() { os.Setenv(resource.EnvTfAcc, "1") }`, false},
		{"func TestAccX(t *testing.T) { resource.UnitTest(t, resource.TestCase{}) }", false},
		{"func TestAccX(t *testing.T) { resource.Test(t, resource.TestCase{IsUnitTest: true}) }", false},
		{"func TestX(t *testing.T) { resource.ParallelTest(t, resource.TestCase{}) }", false},
	} {
		sub := &captureT{T: t}
		checkAcceptanceGate(sub, "x_test.go", "package x\n\n"+tc.body)
		if sub.failed == tc.ok {
			t.Errorf("checkAcceptanceGate(%s): reported %q, want a report: %t", tc.body, sub.errText, !tc.ok)
		}
	}
}

// referenceProvider returns the provider that is generated from a reference spec
// without a generator.yaml.
func referenceProvider(t *testing.T, spec string) *ir.ProviderIR {
	t.Helper()
	data, err := os.ReadFile(spec)
	if err != nil {
		t.Fatal(err)
	}
	resp := api.ValidateSpec(context.Background(), pipeline.Source{Data: data, Name: spec}, nil)
	if !resp.Valid || resp.IRPreview == nil {
		t.Fatalf("%s: %v", spec, resp.Diagnostics)
	}
	return resp.IRPreview
}

// renderAll returns the generated files by path.
func renderAll(t *testing.T, provider *ir.ProviderIR, opts generator.CollectOptions) map[string]string {
	t.Helper()
	files, err := generator.FilesForProviderIR(provider, buildConfigFor(provider), opts)
	if err != nil {
		t.Fatal(err)
	}
	rendered := make(map[string]string, len(files))
	for _, f := range files {
		var buf bytes.Buffer
		if err := f.Render(&buf); err != nil {
			t.Fatalf("render %s: %v", f.Path, err)
		}
		rendered[f.Path] = buf.String()
	}
	return rendered
}
