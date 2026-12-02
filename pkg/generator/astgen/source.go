package astgen

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"slices"
	"strings"
)

// Source is the Go source of a file that is the same for every provider, such
// as the HTTP client. It must be a constant, which Go converts to a Source by
// itself. A conversion like Source(text) would let values from a specification
// reach the file as code; what varies between providers is passed to
// FormatSource as declarations instead.
type Source string

// FormatSource parses src and renders it to gofmt-canonical bytes, comments
// included. Each of the declarations takes the place of the one in src that
// declares the same names, and is rendered at the end of the file. One that
// src does not have is an error, because nothing in src would use it.
func FormatSource(src Source, decls ...ast.Decl) ([]byte, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "", string(src), parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("parse source: %w", err)
	}
	for _, decl := range decls {
		if err := removeDecl(fset, file, declaredNames(decl)); err != nil {
			return nil, err
		}
	}
	if err := appendDecls(fset, file, len(src), decls); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := format.Node(&buf, fset, file); err != nil {
		return nil, fmt.Errorf("format source: %w", err)
	}
	return buf.Bytes(), nil
}

// removeDecl removes the declaration of names from file, with its comments.
func removeDecl(fset *token.FileSet, file *ast.File, names []string) error {
	i := slices.IndexFunc(file.Decls, func(decl ast.Decl) bool {
		return slices.Equal(declaredNames(decl), names)
	})
	if i < 0 || len(names) == 0 {
		return fmt.Errorf("the source has no declaration of %q to replace", names)
	}
	decl := file.Decls[i]
	start := decl.Pos()
	if doc := declDoc(decl); doc != nil {
		start = doc.Pos()
	}
	lastLine := fset.Position(decl.End()).Line
	file.Comments = slices.DeleteFunc(file.Comments, func(c *ast.CommentGroup) bool {
		return c.Pos() >= start && fset.Position(c.Pos()).Line <= lastLine
	})
	file.Decls = slices.Delete(file.Decls, i, i+1)
	return nil
}

// appendDecls adds decls to the end of file, which is size bytes long. A file
// with comments is printed in the order of its positions, which built nodes do
// not have. So the declarations are rendered, with the same checks as any
// other, and parsed again at positions after the rest of the file.
func appendDecls(fset *token.FileSet, file *ast.File, size int, decls []ast.Decl) error {
	if len(decls) == 0 {
		return nil
	}
	rendered, err := (&File{Package: file.Name.Name, Decls: decls}).Render()
	if err != nil {
		return err
	}
	added, err := parser.ParseFile(fset, "", strings.Repeat("\n", size)+string(rendered), parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return fmt.Errorf("parse declarations: %w", err)
	}
	file.Decls = append(file.Decls, added.Decls...)
	file.Comments = append(file.Comments, added.Comments...)
	return nil
}

// declaredNames returns the names that decl declares. The name of a method
// includes its receiver type.
func declaredNames(decl ast.Decl) []string {
	var names []string
	switch decl := decl.(type) {
	case *ast.FuncDecl:
		name := decl.Name.Name
		if decl.Recv != nil && len(decl.Recv.List) == 1 {
			recv := decl.Recv.List[0].Type
			if star, ok := recv.(*ast.StarExpr); ok {
				recv = star.X
			}
			if ident, ok := recv.(*ast.Ident); ok {
				name = ident.Name + "." + name
			}
		}
		names = append(names, name)
	case *ast.GenDecl:
		for _, spec := range decl.Specs {
			switch spec := spec.(type) {
			case *ast.TypeSpec:
				names = append(names, spec.Name.Name)
			case *ast.ValueSpec:
				for _, ident := range spec.Names {
					names = append(names, ident.Name)
				}
			}
		}
	}
	return names
}

// declDoc returns the doc comment of decl, if it has one.
func declDoc(decl ast.Decl) *ast.CommentGroup {
	switch decl := decl.(type) {
	case *ast.FuncDecl:
		return decl.Doc
	case *ast.GenDecl:
		return decl.Doc
	}
	return nil
}
