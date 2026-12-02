package generator

import (
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// awkwardConstructNames are names whose naive file name would be a test file,
// carry a build constraint, or equal a sibling's test file.
var awkwardConstructNames = []string{
	"test", "widget", "widget_test", "widget_remote", "widget_remote_test",
	"widget_acceptance", "widget_impl", "widget_test_impl", "impl",
	"linux", "vm_windows", "vm_arm64", "vm_darwin_arm64", "host_386", "js", "wasm",
}

// TestConstructGoPath_NeverConstrained asks go/build itself whether each
// generated file name is part of a package on a platform no name can match, so
// an implicit GOOS/GOARCH constraint or an accidental _test suffix shows up
// whatever the reserved word list says.
func TestConstructGoPath_NeverConstrained(t *testing.T) {
	ctxt := build.Default
	ctxt.GOOS, ctxt.GOARCH = "nonesuch", "nonesuch"
	dir := t.TempDir()
	for _, kind := range []constructKind{kindResourceFile, kindDataSourceFile, kindActionFile, kindEphemeralFile, kindListFile, kindFunctionFile} {
		for _, word := range append(append([]string{}, awkwardConstructNames...), wordList(reservedLastWords)...) {
			for _, suffix := range []string{"", unitTestSuffix, acceptanceTestSuffix, remoteTestSuffix} {
				name := path.Base(constructGoPath(kind, word, suffix))
				if err := os.WriteFile(filepath.Join(dir, name), []byte("package provider\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				match, err := ctxt.MatchFile(dir, name)
				if err != nil {
					t.Fatalf("MatchFile(%s): %v", name, err)
				}
				if !match {
					t.Errorf("%s is excluded from the build by its name", name)
				}
				if got, want := strings.HasSuffix(name, "_test.go"), suffix != ""; got != want {
					t.Errorf("%s: is a test file = %v, want %v", name, got, want)
				}
			}
		}
	}
}

// TestConstructGoPath_Distinct checks that no two constructs, and no construct
// and another's tests, share a path.
func TestConstructGoPath_Distinct(t *testing.T) {
	owner := map[string]string{}
	for _, name := range awkwardConstructNames {
		for _, suffix := range []string{"", unitTestSuffix, acceptanceTestSuffix, remoteTestSuffix} {
			p := constructGoPath(kindResourceFile, name, suffix)
			if prev, dup := owner[p]; dup {
				t.Errorf("%s is generated for both %s and %s", p, prev, name+suffix)
			}
			owner[p] = name + suffix
		}
	}
}

// TestRecordedPathsMatchWrittenPaths_AwkwardNames checks the dry-run plan and
// the written files agree for every construct kind with an awkward name.
func TestRecordedPathsMatchWrittenPaths_AwkwardNames(t *testing.T) {
	provider := &ir.ProviderIR{Name: "awkward", TypeName: "awkward"}
	for _, name := range awkwardConstructNames {
		provider.Resources = append(provider.Resources, ir.ResourceIR{Name: name, TypeName: "awkward_" + name})
		provider.DataSources = append(provider.DataSources, ir.DataSourceIR{Name: name, TypeName: "awkward_" + name})
		provider.Actions = append(provider.Actions, ir.ActionIR{Name: name, TypeName: "awkward_" + name})
		provider.EphemeralResources = append(provider.EphemeralResources, ir.EphemeralResourceIR{Name: name, TypeName: "awkward_" + name})
		provider.ListResources = append(provider.ListResources, ir.ListResourceIR{Name: name, TypeName: "awkward_" + name})
		provider.Functions = append(provider.Functions, ir.FunctionIR{Name: name, TypeName: name})
	}
	opts := DefaultCollectOptions()
	files, err := FilesForProviderIR(provider, BuildConfigFromIR(provider), opts)
	if err != nil {
		t.Fatal(err)
	}
	written := map[string]bool{}
	for _, f := range files {
		if written[f.Path] {
			t.Errorf("%s is written twice", f.Path)
		}
		written[f.Path] = true
	}
	planned := CollectFromProviderIR(provider, opts)
	for _, e := range planned {
		if !written[e.Path] {
			t.Errorf("%s is planned but not written", e.Path)
		}
		delete(written, e.Path)
	}
	for p := range written {
		t.Errorf("%s is written but not planned", p)
	}
}

// TestConstructTypeNames_Distinct checks that no two declarations in the
// generated provider package have the same name, for constructs whose names,
// prefixes and suffixes add up to the same letters.
func TestConstructTypeNames_Distinct(t *testing.T) {
	provider := &ir.ProviderIR{Name: "names", TypeName: "names"}
	schema := func(names ...string) ir.ObjectSchemaIR {
		var s ir.ObjectSchemaIR
		for _, name := range names {
			s.Attributes = append(s.Attributes, ir.AttributeIR{Name: name, Optional: true, Computed: true, Schema: ir.SchemaIR{Type: ir.TypeString}})
		}
		return s
	}
	for _, name := range []string{
		"ip", "ip_list", "ip_list_impl", "ip_impl", "ip_impl_impl", "ip_ephemeral", "ip_ephemeral_impl", "ip_list_list",
		"list", "impl", "ephemeral", "new", "new_ip", "new_new_ip", "newip", "news", "x", "x_new_ip", "xnew", "x_x_ip",
		"ip2", "ip_2", "i_p2", "2fa", "x2fa", "x_2fa", "new2", "new_2", "model", "ip_model", "ip_resource", "ip_data_source", "data", "acc_ip",
	} {
		read := ir.OperationMappingIR{Method: "GET", PathTemplate: "/things"}
		remove := ir.OperationMappingIR{Method: "DELETE", PathTemplate: "/things"}
		provider.Resources = append(provider.Resources, ir.ResourceIR{
			Name: name, TypeName: "names_" + name, Schema: schema("id"), IDAttribute: "id",
			CRUDMapping: ir.CRUDMappingIR{Create: ir.OperationMappingIR{Method: "POST", PathTemplate: "/things"}, Read: read, Delete: remove},
		})
		provider.DataSources = append(provider.DataSources, ir.DataSourceIR{Name: name, TypeName: "names_" + name, Schema: schema("id"), ReadMapping: read})
		provider.Actions = append(provider.Actions, ir.ActionIR{Name: name, TypeName: "names_" + name, InvokeMapping: remove})
		provider.EphemeralResources = append(provider.EphemeralResources, ir.EphemeralResourceIR{Name: name, TypeName: "names_" + name, ResultSchema: schema("id"), OpenMapping: read})
		provider.ListResources = append(provider.ListResources, ir.ListResourceIR{
			Name: name, TypeName: "names_" + name, ConfigSchema: schema("filter"), IdentitySchema: schema("id"), ListMapping: read, Registerable: true,
		})
		provider.Functions = append(provider.Functions, ir.FunctionIR{Name: name, TypeName: name})
	}
	files, err := FilesForProviderIR(provider, BuildConfigFromIR(provider), DefaultCollectOptions())
	if err != nil {
		t.Fatal(err)
	}
	declared := map[string]string{}
	declare := func(name, path string) {
		if prev, dup := declared[name]; dup {
			t.Errorf("%s is declared in %s and %s", name, prev, path)
		}
		declared[name] = path
	}
	for _, f := range files {
		if !strings.HasPrefix(f.Path, "internal/provider/") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), f.Path, renderDocs(t, f), 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range parsed.Decls {
			switch decl := decl.(type) {
			case *ast.FuncDecl:
				if decl.Recv == nil {
					declare(decl.Name.Name, f.Path)
				}
			case *ast.GenDecl:
				for _, spec := range decl.Specs {
					if spec, ok := spec.(*ast.TypeSpec); ok {
						declare(spec.Name.Name, f.Path)
					}
				}
			}
		}
	}
	if len(declared) < 34*6 {
		t.Errorf("only %d declarations were checked", len(declared))
	}
}

func wordList(set map[string]struct{}) []string {
	words := make([]string, 0, len(set))
	for w := range set {
		words = append(words, w)
	}
	return words
}
