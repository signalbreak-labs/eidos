package generator

import (
	"bytes"
	"go/parser"
	"go/token"
	"io"
	"strconv"
	"strings"
)

// frameworkModules are the pinned modules that terraform-plugin-framework
// itself requires, so that a provider needs them whether it imports them or
// not.
var frameworkModules = map[string]bool{
	"github.com/hashicorp/terraform-plugin-go":  true,
	"github.com/hashicorp/terraform-plugin-log": true,
}

// withImportedModules returns files with their go.mod replaced by one whose
// direct requirements are the modules that the other files import. Otherwise
// go mod tidy, which the release build runs, would change the generated file.
//
// go.mod can only be rendered after the Go files, so each of those keeps its
// content the first time it is rendered.
func withImportedModules(cfg BuildConfig, files []File) []File {
	out := make([]File, len(files))
	var goFiles []File
	for i, f := range files {
		if strings.HasSuffix(f.Path, ".go") {
			f = renderOnce(f)
			goFiles = append(goFiles, f)
		}
		out[i] = f
	}
	for i, f := range out {
		if f.Path == "go.mod" {
			out[i].Render = func(w io.Writer) error {
				return goModFile(cfg, importedPackages(goFiles)).Render(w)
			}
		}
	}
	return out
}

// renderOnce returns f with its rendered content, or the error of rendering
// it, kept for the next time.
func renderOnce(f File) File {
	var content []byte
	var renderErr error
	rendered := false
	return File{Path: f.Path, syntaxTree: f.syntaxTree, Render: func(w io.Writer) error {
		if !rendered {
			var buf bytes.Buffer
			renderErr = renderFileSafely(f, &buf)
			content, rendered = buf.Bytes(), true
		}
		if renderErr != nil {
			return renderErr
		}
		_, err := w.Write(content)
		return err
	}}
}

// importedPackages returns the packages that the Go files import. Files that
// cannot be rendered or parsed are skipped: they fail on their own when they
// are generated.
func importedPackages(files []File) map[string]bool {
	packages := make(map[string]bool)
	for _, f := range files {
		var buf bytes.Buffer
		if err := f.Render(&buf); err != nil {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), f.Path, buf.Bytes(), parser.ImportsOnly)
		if err != nil {
			continue
		}
		for _, spec := range parsed.Imports {
			if path, err := strconv.Unquote(spec.Path.Value); err == nil {
				packages[path] = true
			}
		}
	}
	return packages
}

// importsModule reports whether packages includes one of the module. A nil
// packages stands for every package.
func importsModule(packages map[string]bool, module string) bool {
	if packages == nil || packages[module] {
		return true
	}
	for path := range packages {
		if strings.HasPrefix(path, module+"/") {
			return true
		}
	}
	return false
}
