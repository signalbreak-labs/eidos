package generator

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/generator/astgen"
)

// TestGenerate_RefusesGoFilesWrittenAsText checks that Go files can only come
// from a syntax tree. The golden tests render all files of every reference
// specification the same way, so they fail if one of them does not.
func TestGenerate_RefusesGoFilesWrittenAsText(t *testing.T) {
	const text = "package demo\n"
	for name, file := range map[string]File{
		"template":         Template("demo.go", text, nil),
		"release template": releaseTemplateFile("demo.go", text, nil),
		"fixed text":       staticFile("demo.go", text),
		"rendered by hand": {Path: "demo.go", Render: func(w io.Writer) error {
			_, err := io.WriteString(w, text)
			return err
		}},
		"rendered once": renderOnce(staticFile("demo.go", text)),
	} {
		t.Run(name, func(t *testing.T) {
			h := Harness{OutputDir: t.TempDir()}
			if err := h.Generate([]File{file}); !errors.Is(err, errNotSyntaxTree) {
				t.Errorf("Generate() = %v, want %v", err, errNotSyntaxTree)
			}
		})
	}
	h := Harness{OutputDir: t.TempDir()}
	if err := h.Generate([]File{
		GoSource("a.go", text),
		GoCodeAST("b.go", astgen.NewFile("demo").AST()),
		renderOnce(GoSource("c.go", text)),
		Template("d.md", "# {{.}}\n", "Demo"),
	}); err != nil {
		t.Errorf("Generate() = %v", err)
	}
}

func isIdent(expr ast.Expr, name string) bool {
	ident, ok := expr.(*ast.Ident)
	return ok && ident.Name == name
}

// TestGoSourceIsConstant checks that nothing is converted to astgen.Source.
// The Go compiler then only accepts constants, so no text that is put together
// while generating can become Go code.
func TestGoSourceIsConstant(t *testing.T) {
	checked := 0
	err := filepath.WalkDir(filepath.Join("..", ".."), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		checked++
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			name, pkg := ast.Unparen(call.Fun), ast.Expr(file.Name)
			if sel, ok := name.(*ast.SelectorExpr); ok {
				name, pkg = sel.Sel, sel.X
			}
			if isIdent(name, "Source") && isIdent(pkg, "astgen") {
				t.Errorf("%s: converts a value to Source; pass what varies as declarations", fset.Position(call.Pos()))
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked < 100 {
		t.Errorf("only checked %d files", checked)
	}
}
