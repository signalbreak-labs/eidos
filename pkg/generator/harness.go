package generator

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"text/template"

	"github.com/signalbreak-labs/eidos/pkg/generator/astgen"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/schema"
)

// ErrDuplicatePath is returned when two generated files target the same
// relative output path.
var ErrDuplicatePath = errors.New("duplicate output path")

// errNotSyntaxTree reports a Go file that was written as text. Text from a
// specification could end up in such a file as code.
var errNotSyntaxTree = errors.New("a Go file must be created with GoCodeAST or GoSource")

// File describes a single generated output file inside an output directory.
type File struct {
	// Path is the relative path, using forward slashes, where the file is
	// written inside the output directory.
	Path string

	// Render writes the file content to w. It is called once per Generate call.
	Render func(w io.Writer) error

	// syntaxTree says that Render prints a Go syntax tree. Only GoCodeAST and
	// GoSource set it, and Generate refuses every other .go file.
	syntaxTree bool
}

// Harness coordinates deterministic emission of generated files to an output
// directory. Go files come from the standard-library astgen package (see
// GoCodeAST and GoSource), other files from text/template or fixed text.
//
// The zero value is not usable: OutputDir must be set before calling Generate.
//
// Generate is not safe for concurrent use on the same OutputDir. Callers that
// run generation in parallel should use distinct output directories or provide
// external synchronization.
//
// Default permissions are 0750 for directories and 0640 for files, subject to
// the process umask.
type Harness struct {
	// OutputDir is the root directory where generated files are written.
	OutputDir string

	// RefuseOverwrite, when true, causes Generate to fail, before writing
	// anything, if any target file already exists. Files are also created with
	// O_EXCL, so one that appears after that check is not overwritten either.
	RefuseOverwrite bool

	// MaxDocsFileBytes caps the rendered size of docs/ markdown files. A docs
	// file at or above the cap fails generation naming the file and its size:
	// the Terraform Registry truncates oversize documents with only a
	// viewer-facing note, silently losing the tail of the schema
	// documentation, so an oversize file must not be written unnoticed.
	// Zero disables the check.
	MaxDocsFileBytes int

	// plan, when set, receives the rendered files before anything is written.
	// It returns the complete list of files to write and the paths to delete in
	// the same all-or-nothing step.
	plan func(rendered []outputWrite) (writes []outputWrite, removals []string, err error)
}

// Generate writes all files to the output directory, creating intermediate
// directories as needed. Files are processed in lexicographic order by their
// cleaned relative path so that the resulting directory layout is deterministic
// and idempotent across runs with the same input.
//
// Generate is all-or-nothing. All files are rendered into memory (which uses
// O(total-output-size) memory) and every conflict is checked before any file is
// written, and a write that fails part-way is rolled back, so an error leaves
// the output directory as it was.
func (h *Harness) Generate(files []File) error {
	if h.OutputDir == "" {
		return errors.New("generator.Harness.OutputDir is empty")
	}
	writes, err := h.render(files)
	if err != nil {
		return err
	}
	var removals []string
	if h.plan != nil {
		if writes, removals, err = h.plan(writes); err != nil {
			return err
		}
	}
	return commitOutput(h.OutputDir, writes, removals)
}

// render validates the output paths and renders every file into memory, in the
// order the files will be written.
func (h *Harness) render(files []File) ([]outputWrite, error) {
	type entry struct {
		file  File
		clean string
	}

	entries := make([]entry, 0, len(files))
	for _, f := range files {
		clean, err := safeRelPath(f.Path)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry{file: f, clean: clean})
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].clean < entries[j].clean
	})

	seen := make(map[string]struct{}, len(entries))
	for _, e := range entries {
		key := strings.ToLower(e.clean)
		if _, ok := seen[key]; ok {
			return nil, fmt.Errorf("%w: %q", ErrDuplicatePath, e.file.Path)
		}
		seen[key] = struct{}{}
	}

	// Render every file into memory first so a render error cannot leave a
	// partially-written output directory. A panic during Render is recovered via
	// renderFileSafely and returned as an error; a panic during File construction
	// is recovered by the per-file wrappers (e.g. ResourceFile, ProviderFile) and
	// surfaced as an ErrorFile. Either way an unexpected IR shape crashes a
	// single file rather than the whole process.
	writes := make([]outputWrite, 0, len(entries))
	var oversize []string
	for _, e := range entries {
		var buf bytes.Buffer
		if err := renderFileSafely(e.file, &buf); err != nil {
			return nil, fmt.Errorf("render %q: %w", e.file.Path, err)
		}
		if strings.HasSuffix(e.clean, ".go") && !e.file.syntaxTree {
			return nil, fmt.Errorf("render %q: %w", e.file.Path, errNotSyntaxTree)
		}
		content := buf.Bytes()
		if h.MaxDocsFileBytes > 0 && isDocsMarkdownPath(e.clean) && len(content) > h.MaxDocsFileBytes {
			oversize = append(oversize, fmt.Sprintf("%q (%s)", e.file.Path, humanBytes(int64(len(content)))))
		}
		writes = append(writes, outputWrite{path: e.clean, data: content, replace: !h.RefuseOverwrite})
	}
	// The Registry truncates docs files over its per-document limit with
	// only a viewer-facing note, so refuse to write oversize files instead of
	// letting the documentation tail vanish at publish time. All of them are
	// reported, because they need the same remedy.
	if len(oversize) > 0 {
		return nil, fmt.Errorf(
			"%d docs files are over the %s cap: %s (the Terraform Registry truncates oversize documents; reduce descriptions, or raise limits.max_docs_file_bytes to accept the truncation)",
			len(oversize), humanBytes(int64(h.MaxDocsFileBytes)), strings.Join(oversize, ", "))
	}

	return writes, nil
}

// recoverRenderPanic converts a recovered panic value into a render error.
// A panic whose error wraps schema.ErrInvalidValidatorConstraint is surfaced as
// an invalid-constraint failure (a spec problem, e.g. multipleOf: 2.5 on an
// integer or an RE2-invalid patternProperties pattern) rather than a generic
// "renderer panic" that reads like a generator bug. Any other panic is
// wrapped with %w when it is an error (so errors.Is/errors.As work through the
// render boundary) and %v otherwise.
func recoverRenderPanic(rec any) error {
	if recErr, ok := rec.(error); ok {
		if errors.Is(recErr, schema.ErrInvalidValidatorConstraint) {
			return fmt.Errorf("invalid validator constraint: %w", recErr)
		}
		return fmt.Errorf("renderer panic: %w", recErr)
	}
	return fmt.Errorf("renderer panic: %v", rec)
}

// renderFileSafely invokes file.Render while recovering from panics so that
// generator bugs on unexpected IR shapes are surfaced as render errors instead
// of crashing the caller. Panics are classified via recoverRenderPanic.
func renderFileSafely(file File, w io.Writer) (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = recoverRenderPanic(rec)
		}
	}()
	return file.Render(w)
}

// renderEntitySafely runs an entity AST-construction function while recovering
// from panics, so generator bugs on unexpected IR shapes are surfaced as
// construction errors instead of crashing the whole generate run. It is the
// construction-phase sibling of renderFileSafely: every entity file (resource,
// data source, action, ephemeral, list resource, provider, function) routes its
// generate*File call through this wrapper and turns the resulting error into an
// ErrorFile (FunctionFile was the sole outlier without this contract).
func renderEntitySafely(build func() (f *ast.File, err error)) (file *ast.File, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = recoverRenderPanic(rec)
		}
	}()
	return build()
}

// safeFile returns the file that build returns, or a file that fails to render
// with the error if build panics. It is for files whose content is put together
// before they are rendered, so that the error names the file.
func safeFile(path string, build func() File) (file File) {
	defer func() {
		if rec := recover(); rec != nil {
			file = ErrorFile(path, recoverRenderPanic(rec))
		}
	}()
	return build()
}

// templateKey identifies a cached parsed template.
type templateKey struct {
	path string
	text string
}

// parsedTemplateCache stores *template.Template values keyed by the path and
// template text. It avoids re-parsing the same template string on repeated
// Generate calls. The cache is unbounded and intended for bounded template
// sets; use ClearTemplateCache to reclaim memory when a batch of generation is
// complete.
var parsedTemplateCache sync.Map

// Template returns a text file that is rendered using Go's text/template
// package. It is not for Go files, see GoCodeAST and GoSource.
// The template string is parsed once per unique (path, text) pair and cached,
// so repeated Generate calls with the same template only pay the parse cost
// once. The supplied data is evaluated fresh on each render.
//
// The template cache is package-level and unbounded; use ClearTemplateCache to
// reclaim memory after a batch of generation. Concurrent calls with the same
// (path, text) may parse the template more than once, but the result is still
// deterministic.
func Template(path, text string, data any) File {
	return File{
		Path: path,
		Render: func(w io.Writer) error {
			key := templateKey{path: path, text: text}
			tmpl, ok := parsedTemplateCache.Load(key)
			if !ok {
				parsed, err := template.New(path).Parse(text)
				if err != nil {
					return err
				}
				tmpl, _ = parsedTemplateCache.LoadOrStore(key, parsed)
			}
			t, ok := tmpl.(*template.Template)
			if !ok {
				return errors.New("internal: template cache value has wrong type")
			}
			var buf bytes.Buffer
			if err := t.Execute(&buf, data); err != nil {
				return err
			}
			_, err := w.Write(buf.Bytes())
			return err
		},
	}
}

// ErrorFile returns a File whose Render always returns err. It is useful when
// an earlier validation step detects a problem and the caller still needs to
// return a File (for example, to preserve an existing API contract).
func ErrorFile(path string, err error) File {
	return File{
		Path: path,
		Render: func(_ io.Writer) error {
			return err
		},
	}
}

// GoCodeAST returns a File that is rendered from a standard-library go/ast.File.
func GoCodeAST(path string, file *ast.File) File {
	return File{
		Path:       path,
		syntaxTree: true,
		Render: func(w io.Writer) error {
			if file == nil {
				return errors.New("GoCodeAST: nil ast.File")
			}
			out, err := astgen.FormatGoFile(file)
			if err != nil {
				return err
			}
			_, err = w.Write(out)
			return err
		},
	}
}

// GoSource returns a Go file whose source is the same for every provider,
// except for decls, which take the place of the declarations with the same
// names (see astgen.FormatSource).
func GoSource(path string, src astgen.Source, decls ...ast.Decl) File {
	return File{
		Path:       path,
		syntaxTree: true,
		Render: func(w io.Writer) error {
			out, err := astgen.FormatSource(src, decls...)
			if err != nil {
				return err
			}
			_, err = w.Write(out)
			return err
		},
	}
}

// safeRelPath validates that p is a relative path that does not escape the
// output directory via ".." segments or an absolute prefix, and returns it
// cleaned and with forward slashes, so paths compare and serialize the same on
// every platform. Symlinks are handled where files are accessed; see
// commitOutput.
func safeRelPath(p string) (string, error) {
	rel := filepath.FromSlash(p)
	if filepath.IsAbs(rel) {
		return "", fmt.Errorf("absolute output path %q is not allowed", p)
	}

	clean := filepath.Clean(rel)
	if clean == "" || clean == "." {
		return "", fmt.Errorf("empty output path %q is not allowed", p)
	}
	if !filepath.IsLocal(clean) {
		return "", fmt.Errorf("output path %q escapes output directory", p)
	}

	return filepath.ToSlash(clean), nil
}
