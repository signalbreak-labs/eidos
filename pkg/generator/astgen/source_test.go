package astgen

import (
	"go/ast"
	"strings"
	"testing"
)

func TestFormatSource(t *testing.T) {
	got, err := FormatSource("package demo\n// f does nothing.\nfunc f(){ /* here */ }\n")
	if err != nil {
		t.Fatal(err)
	}
	if want := "package demo\n\n// f does nothing.\nfunc f() { /* here */ }\n"; string(got) != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if _, err := FormatSource("package demo\nfunc {"); err == nil {
		t.Error("invalid source must be an error")
	}
	// Template actions are not Go.
	if _, err := FormatSource("package demo\nvar x = {{.X}}\n"); err == nil {
		t.Error("a template must be an error")
	}
}

const sourceWithSettings = `// Package demo has settings.
package demo

import "strings"

// The default settings.
const (
	name = "" // replaced
	max  = 0  /* replaced
	too */
)

// T is a type.
type T struct {
	a int // the first field
}

// about comes before get.

// Get is replaced.
func (t *T) Get() string { return "" /* replaced */ } // replaced

// Get is another function.
func Get() string {
	// Inside.
	return strings.TrimSpace(name)
	// At the end.
}

// The end.
`

func TestFormatSource_ReplacesDeclarations(t *testing.T) {
	// Text that would end the literal if it were pasted.
	hostile := "x\"\n)\nfunc init() { panic(1) }\n//`*/ {{.}}"
	settings := ConstDecl(VarSpec("name", nil, Lit(hostile)), VarSpec("max", nil, IntLit(3)))
	settings.Doc = &ast.CommentGroup{List: []*ast.Comment{{Text: "// The settings."}}}
	get := MethodDecl("Get", "t", StarExpr(Ident("T")), nil, Results(Field("", Ident("string"), "")), Block(Return(Ident("name"))))

	want := `// Package demo has settings.
package demo

import "strings"

// T is a type.
type T struct {
	a int // the first field
}

// about comes before get.

// Get is another function.
func Get() string {
	// Inside.
	return strings.TrimSpace(name)
	// At the end.
}

// The end.

// The settings.
const (
	name = ` + `"x\"\n)\nfunc init() { panic(1) }\n//` + "`" + `*/ {{.}}"` + `
	max  = 3
)

func (t *T) Get() string { return name }
`
	for range 2 { // A file can be rendered more than once.
		got, err := FormatSource(sourceWithSettings, settings, get)
		if err != nil {
			t.Fatal(err)
		}
		if normalized := strings.ReplaceAll(string(got), "{\n\treturn name\n}", "{ return name }"); normalized != want {
			t.Errorf("got:\n%s\nwant:\n%s", got, want)
		}
	}
}

func TestFormatSource_RefusesDeclarations(t *testing.T) {
	for name, decl := range map[string]ast.Decl{
		"nothing to replace":      ConstDecl(VarSpec("other", nil, IntLit(1))),
		"only one of the names":   ConstDecl(VarSpec("name", nil, Lit(""))),
		"another function":        FuncDecl("Set", Block()),
		"import":                  &ast.GenDecl{},
		"text instead of a token": ConstDecl(VarSpec("name", nil, Ident("1\nfunc init() {}")), VarSpec("max", nil, IntLit(3))),
	} {
		if got, err := FormatSource(sourceWithSettings, decl); err == nil {
			t.Errorf("%s: got no error, but:\n%s", name, got)
		}
	}
}
