package astgen

import (
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"strconv"
	"testing"
)

// hostileTexts try to leave the Go token they are put into.
var hostileTexts = []string{
	"x` ; } ; func init() { panic(1) } ; type Injected struct { Z int `",
	"`", "``", "\"", "\\", "\\\"", "a\nfunc init() { panic(1) }", "a\rb", "a\r\nb", "*/ func init() {} /*",
	"\x00", "\ufeff", "\xff\xfe", "\u2028", "x\" json:\"y", "go:generate rm -rf", "",
}

// renderedDecls returns the kinds and names of the declarations in source.
func renderedDecls(t *testing.T, source []byte) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "x.go", source, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("the rendered source does not parse: %v\n%s", err, source)
	}
	var names []string
	for _, decl := range file.Decls {
		switch decl := decl.(type) {
		case *ast.FuncDecl:
			names = append(names, "func "+decl.Name.Name)
		case *ast.GenDecl:
			for _, spec := range decl.Specs {
				switch spec := spec.(type) {
				case *ast.TypeSpec:
					names = append(names, "type "+spec.Name.Name)
				case *ast.ValueSpec:
					names = append(names, "var "+spec.Names[0].Name)
				}
			}
		}
	}
	return names
}

func checkHostileText(t *testing.T, text string) {
	t.Helper()
	tag := "tfsdk:" + strconv.Quote("a") + " json:" + strconv.Quote(text)
	f := NewFile("x")
	f.AddComment("T is " + text)
	f.AddDecl(TypeDecl("T", StructType(Field("A", Ident("string"), tag))))
	f.AddDecl(VarDeclGen(VarSpec("v", nil, Lit(text))))
	source, err := f.Render()
	if err != nil {
		t.Fatalf("%q: %v", text, err)
	}
	if got, want := renderedDecls(t, source), []string{"type T", "var v"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("%q: rendered declarations %v, want %v:\n%s", text, got, want, source)
	}
	file, err := parser.ParseFile(token.NewFileSet(), "x.go", source, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	ast.Inspect(file, func(n ast.Node) bool {
		field, ok := n.(*ast.Field)
		if !ok {
			return true
		}
		value, err := strconv.Unquote(field.Tag.Value)
		if err != nil {
			t.Fatalf("%q: tag %s: %v", text, field.Tag.Value, err)
		}
		// Quoting replaces invalid UTF-8, which no property name contains.
		want, err := strconv.Unquote(strconv.Quote(text))
		if err != nil {
			t.Fatal(err)
		}
		if got := reflect.StructTag(value).Get("json"); got != want {
			t.Errorf("the json tag is %q, want %q", got, want)
		}
		return true
	})
}

func TestHostileTextStaysInsideItsToken(t *testing.T) {
	for _, text := range hostileTexts {
		checkHostileText(t, text)
	}
}

func FuzzHostileTextStaysInsideItsToken(f *testing.F) {
	for _, text := range hostileTexts {
		f.Add(text)
	}
	f.Fuzz(checkHostileText)
}

func TestRenderRefusesTextThatIsNotOneToken(t *testing.T) {
	comment := NewFile("x")
	comment.AddDecl(&ast.GenDecl{
		Tok:   token.VAR,
		Specs: []ast.Spec{VarSpec("v", nil, IntLit(1))},
		Doc:   &ast.CommentGroup{List: []*ast.Comment{{Text: "// v\nfunc init() {}"}}},
	})
	if source, err := comment.Render(); err == nil {
		t.Errorf("a comment that continues as code was rendered:\n%s", source)
	}
	alias := NewFile("x")
	alias.AddImport("fmt", `f "os"; import g`)
	if source, err := alias.Render(); err == nil {
		t.Errorf("an import alias that is not an identifier was rendered:\n%s", source)
	}
	for _, expr := range []ast.Expr{
		Ident("a; func init() {}"), Ident("panic(1)"), Ident("2fa"), Ident(""), Ident("a b"), Ident("\"a\""),
		Ident("interface{ F() }"), Ident("[]int{1}"), Ident("[f()]int"), Ident("func() {}"), Ident("a/**/"),
		BasicLit(token.INT, "1; panic(1)"), BasicLit(token.INT, "--1"), BasicLit(token.INT, "1.5"), BasicLit(token.FLOAT, "NaN"),
		BasicLit(token.STRING, "`a` + `b`"), BasicLit(token.STRING, "`a"), BasicLit(token.STRING, "a"), BasicLit(token.STRING, ""),
		Selector(Ident("a"), "b()"), KeyValue("a: 1, b", IntLit(2)),
	} {
		if source, err := RenderExpr(expr); err == nil {
			t.Errorf("rendered %s", source)
		}
	}
	for _, expr := range []ast.Expr{
		Ident("_"), Ident("größe"), Ident("interface{}"), Ident("diag.Diagnostics"), Ident("map[string][]*a.B"),
		BasicLit(token.INT, "12"), IntLit(-1), BasicLit(token.CHAR, "'a'"), BasicLit(token.STRING, "`a\nb`"),
	} {
		if _, err := RenderExpr(expr); err != nil {
			t.Errorf("%v", err)
		}
	}
}
