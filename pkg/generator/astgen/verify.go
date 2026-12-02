package astgen

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"strings"
)

// verifyTokens checks that every leaf of file prints as the one token it stands
// for. go/printer writes identifiers, literals and comments verbatim, so text
// from a specification that reached one of them unescaped could end the token
// early and continue as code of its own. Such a file must never be written,
// even when it happens to be valid Go.
func verifyTokens(file *ast.File) error {
	var err error
	ast.Inspect(file, func(n ast.Node) bool {
		if err != nil {
			return false
		}
		switch n := n.(type) {
		case *ast.Ident:
			if !isIdentifier(n.Name) && !isTypeExpr(n.Name) {
				err = fmt.Errorf("%q is not a Go identifier or type", n.Name)
			}
		case *ast.BasicLit:
			if !isLiteral(n.Kind, n.Value) {
				err = fmt.Errorf("%q is not a single Go %s literal", n.Value, n.Kind)
			}
		case *ast.Comment:
			if !strings.HasPrefix(n.Text, "//") || strings.ContainsAny(n.Text, "\n\r") {
				err = fmt.Errorf("%q is not a one-line Go comment", n.Text)
			}
		}
		return err == nil
	})
	return err
}

// isIdentifier reports whether s prints as one identifier, the blank one
// included.
func isIdentifier(s string) bool {
	return token.IsIdentifier(s)
}

// isLiteral reports whether value is exactly one literal of the given kind,
// where a number may have a minus sign.
func isLiteral(kind token.Token, value string) bool {
	if kind == token.INT || kind == token.FLOAT {
		value = strings.TrimPrefix(value, "-")
	}
	var s scanner.Scanner
	var failed bool
	fset := token.NewFileSet()
	src := []byte(value)
	s.Init(fset.AddFile("", fset.Base(), len(src)), src, func(token.Position, string) { failed = true }, scanner.ScanComments)
	_, tok, lit := s.Scan()
	return tok == kind && lit == value && !failed
}

// isTypeExpr reports whether s is a type that a caller wrote as text, such as
// interface{} or diag.Diagnostics. Nothing in such a type can hold a statement,
// a literal or a call.
func isTypeExpr(s string) bool {
	expr, err := parser.ParseExpr(s)
	if err != nil || strings.ContainsAny(s, "\n\r/") {
		return false
	}
	ok := true
	ast.Inspect(expr, func(n ast.Node) bool {
		switch n := n.(type) {
		case nil, *ast.Ident, *ast.SelectorExpr, *ast.StarExpr, *ast.ArrayType, *ast.MapType:
		case *ast.InterfaceType:
			ok = ok && len(n.Methods.List) == 0
		case *ast.FieldList:
		default:
			ok = false
		}
		return ok
	})
	return ok
}
