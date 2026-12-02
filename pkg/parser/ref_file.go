package parser

import (
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const (
	maxReferenceDocuments = 100
	maxReferenceBytes     = 50 << 20
)

// refDocument is one document references can resolve into.
type refDocument struct {
	// id prefixes reference identities. It is empty for the entry document, so
	// a same-document pointer and a file reference back to the entry compare
	// equal.
	id   string
	path string
	root Node
}

// refTarget is what a reference resolves to.
type refTarget struct {
	doc    *refDocument
	tokens []string
	// node is nil when the reference does not resolve.
	node Node
	// typ and named describe the target's location in the OpenAPI object
	// model; typ is empty when the location has no fixed meaning (a schema
	// fragment file, an x-* extension).
	typ   string
	named bool
	// key identifies the target independently of how the reference spells it.
	key string
}

// accepts reports whether a reference held by an object of type typ may
// resolve to this target.
func (t refTarget) accepts(typ string) bool {
	if t.typ == "" {
		return true
	}
	if t.named {
		return false
	}
	return t.typ == typ || (typ == "items" && t.typ == "schema") || (typ == "schema" && t.typ == "items")
}

type resolvedReference struct {
	target refTarget
	diags  []Diagnostic
}

type loadedReferenceFile struct {
	doc   *refDocument
	diags []Diagnostic
}

// refResolver resolves every $ref of one spec. It always knows the entry
// document; files is set only when the entry spec was loaded from a local path
// and its relative file references may be read.
type refResolver struct {
	version Version
	entry   *refDocument
	files   *refFiles

	// byFile maps a node's SourceLocation.File to the document it came from,
	// which is the base a relative reference resolves against.
	byFile   map[string]*refDocument
	resolved map[string]resolvedReference
	typed    map[string]any
	index    map[*MapNode]map[string]Node
	circular map[string]struct{}

	// linkDiags are the findings linkReferences reported while converting the
	// entry document on its own. diags are the ones it added once other files
	// became readable; Validate reports those.
	linkDiags []Diagnostic
	diags     []Diagnostic

	// Swagger 2.0 document defaults, needed to convert operations and
	// responses defined in other files.
	defaults v2Defaults
}

func newRefResolver(root Node, version Version) *refResolver {
	entry := &refDocument{root: root}
	r := &refResolver{
		version: version,
		entry:   entry,
		byFile:  map[string]*refDocument{nodeLoc(root).File: entry},
	}
	r.reset()
	return r
}

// reset drops everything derived from the set of readable documents.
func (r *refResolver) reset() {
	r.resolved = make(map[string]resolvedReference)
	r.typed = make(map[string]any)
	r.index = make(map[*MapNode]map[string]Node)
	r.circular = nil
	r.diags = nil
}

// refFiles reads referenced files. Reads are confined to one directory tree:
// a spec is data and may come from anywhere, so it must not be able to pull
// other files of the machine into the generated provider.
type refFiles struct {
	// root is the canonical directory (symlinks resolved) references may read.
	root       string
	loaded     map[string]loadedReferenceFile
	documents  int
	totalBytes int64
	// budget covers the entry document and all referenced files together.
	budget *Budget
}

// EnableLocalReferences lets spec resolve relative file references from a
// locally loaded entry document. Callers must not enable it for inline or
// remotely fetched documents: the entry path is the trust boundary that makes
// filesystem resolution explicit.
//
// References may only read regular files below refRoot, after symlinks are
// resolved. An empty refRoot, or one that does not contain the entry document,
// means the entry document's own directory. The memory limit that opts select
// applies to the entry document and all referenced files together.
func EnableLocalReferences(spec *Spec, root Node, entryPath, refRoot string, version Version, opts ...Option) error {
	if spec == nil || root == nil {
		return fmt.Errorf("cannot enable local references without a spec and document root")
	}
	canonical, err := canonicalReferencePath(entryPath)
	if err != nil {
		return fmt.Errorf("resolve entry spec path: %w", err)
	}
	confined := filepath.Dir(canonical)
	if refRoot != "" {
		wider, rootErr := canonicalReferencePath(refRoot)
		if rootErr != nil {
			return fmt.Errorf("resolve reference root: %w", rootErr)
		}
		if pathWithin(wider, canonical) {
			confined = wider
		}
	}
	if spec.refs == nil {
		spec.refs = newRefResolver(root, version)
	}
	resolver := spec.refs
	resolver.reset()
	resolver.entry.path = canonical
	budget := newBudget(opts)
	budget.bytes = estimateNodeMemory(root)
	resolver.files = &refFiles{root: confined, loaded: make(map[string]loadedReferenceFile), documents: 1, budget: budget}
	if info, statErr := os.Stat(canonical); statErr == nil {
		resolver.files.totalBytes = info.Size()
	}
	resolver.files.loaded[canonical] = loadedReferenceFile{doc: resolver.entry}

	// Both passes already ran on the entry document during conversion and
	// reported what they found there; only what other files add is new.
	resolver.diags = newDiagnostics(spec.linkReferences(), resolver.linkDiags)
	return nil
}

// resolve resolves ref as written at loc. Diagnostics carry loc, so one
// unresolvable target referenced from several places is reported at each.
func (r *refResolver) resolve(ref string, loc SourceLocation) (refTarget, []Diagnostic) {
	doc := r.document(loc)
	cacheKey := doc.id + "\x00" + ref
	result, ok := r.resolved[cacheKey]
	if !ok {
		result.target, result.diags = r.resolveIn(doc, ref)
		r.resolved[cacheKey] = result
	}
	if len(result.diags) == 0 {
		return result.target, nil
	}
	diags := make([]Diagnostic, len(result.diags))
	for i, d := range result.diags {
		at := loc
		d.SourceLocation = &at
		diags[i] = d
	}
	return result.target, diags
}

// document returns the document a node with location loc belongs to. A node
// without a known file belongs to the entry document.
func (r *refResolver) document(loc SourceLocation) *refDocument {
	if doc := r.byFile[loc.File]; doc != nil {
		return doc
	}
	return r.entry
}

func (r *refResolver) resolveIn(current *refDocument, ref string) (refTarget, []Diagnostic) {
	target := refTarget{key: ref}
	fail := func(summary, format string, args ...any) (refTarget, []Diagnostic) {
		return target, referenceDiagnostic(SourceLocation{}, summary, fmt.Sprintf(format, args...))
	}
	if ref == "" {
		return fail("Invalid $ref", "$ref must not be empty.")
	}
	doc := current
	file, fragment, _ := strings.Cut(ref, "#")
	if file != "" {
		path, summary, detail := r.referencePath(current, ref, file)
		if detail != "" {
			return fail(summary, "%s", detail)
		}
		loaded := r.loadDocument(path)
		if loaded.doc == nil {
			return target, loaded.diags
		}
		doc = loaded.doc
	}
	target.doc = doc
	node, tokens, diags := resolveLocalRef(doc.root, "#"+fragment, SourceLocation{}, r.lookup)
	target.tokens = tokens
	if len(diags) > 0 {
		return target, diags
	}
	target.node = node
	target.key = doc.id + encodePointer(tokens)
	target.typ, target.named = r.objectTypeAt(doc, tokens)
	return target, nil
}

// referencePath turns the file part of a reference into the canonical path of
// the file to load, or explains why the reference must not be followed.
func (r *refResolver) referencePath(current *refDocument, ref, file string) (path, summary, detail string) {
	u, err := url.Parse(file)
	switch {
	case err != nil:
		return "", "Invalid $ref", fmt.Sprintf("Could not parse $ref %q: %v.", ref, err)
	case u.Scheme != "" || u.Host != "":
		return "", "Unsupported remote $ref", fmt.Sprintf("Remote $ref %q is not supported; use a local relative file reference.", ref)
	case r.files == nil:
		return "", "Non-local $ref", fmt.Sprintf("$ref %q names another file. File references are only followed when the entry spec itself is loaded from a local file; only same-document references (\"#/...\") are supported here.", ref)
	case u.RawQuery != "":
		return "", "Invalid $ref", fmt.Sprintf("$ref %q must not contain a query string.", ref)
	case filepath.IsAbs(filepath.FromSlash(u.Path)) || strings.HasPrefix(u.Path, "/"):
		return "", "Unsupported absolute $ref", fmt.Sprintf("$ref %q must use a path relative to the document containing it.", ref)
	}
	outside := func() (string, string, string) {
		return "", "Forbidden $ref path", fmt.Sprintf(
			"$ref %q leads outside %q and was not read: a spec may only reference files in the directory tree of the entry spec. "+
				"Move the entry spec to a directory that contains every referenced file, bundle the spec into one file, "+
				"or set the EIDOS_REF_ROOT environment variable to a directory that contains both.", ref, r.files.root)
	}
	// The first check is purely lexical, so a path that plainly leaves the tree
	// is rejected without touching the filesystem. The second one catches
	// symlinks that lead out of it.
	joined := filepath.Join(filepath.Dir(current.path), filepath.FromSlash(u.Path))
	if !pathWithin(r.files.root, joined) {
		return outside()
	}
	path, err = canonicalReferencePath(joined)
	if err != nil {
		return "", "Unresolvable $ref", fmt.Sprintf("Could not resolve file path in $ref %q: %v.", ref, err)
	}
	if !pathWithin(r.files.root, path) {
		return outside()
	}
	return path, "", ""
}

func (r *refResolver) loadDocument(path string) loadedReferenceFile {
	loaded, ok := r.files.loaded[path]
	if ok {
		return loaded
	}
	root, summary, detail := r.files.load(path)
	if detail != "" {
		loaded.diags = referenceDiagnostic(SourceLocation{}, summary, detail)
	} else {
		loaded.doc = &refDocument{id: path, path: path, root: root}
		r.byFile[path] = loaded.doc
		if file := nodeLoc(root).File; r.byFile[file] == nil {
			r.byFile[file] = loaded.doc
		}
	}
	r.files.loaded[path] = loaded
	return loaded
}

// load reads and parses one referenced file. path is canonical and already
// known to be inside f.root.
func (f *refFiles) load(path string) (root Node, summary, detail string) {
	const unresolvable = "Unresolvable $ref"
	if f.documents >= maxReferenceDocuments {
		return nil, "Reference document limit exceeded", fmt.Sprintf("Local references may load at most %d documents.", maxReferenceDocuments)
	}
	relative, err := filepath.Rel(f.root, path)
	if err != nil {
		return nil, unresolvable, fmt.Sprintf("Could not read referenced file %q: %v.", path, err)
	}
	// os.Root enforces the confinement again when the file is opened, so a
	// symlink swapped in after the checks above still cannot lead outside.
	dir, err := os.OpenRoot(f.root)
	if err != nil {
		return nil, unresolvable, fmt.Sprintf("Could not read referenced file %q: %v.", path, err)
	}
	defer func() {
		_ = dir.Close() //nolint:errcheck // Read-only handle; a close failure loses nothing.
	}()
	// The type is checked before opening: opening a FIFO blocks until someone
	// writes to it.
	info, err := dir.Stat(relative)
	if err != nil {
		return nil, unresolvable, fmt.Sprintf("Could not read referenced file %q: %v.", path, err)
	}
	if info.IsDir() {
		return nil, unresolvable, fmt.Sprintf("Referenced path %q is a directory, not a document.", path)
	}
	if !info.Mode().IsRegular() {
		return nil, unresolvable, fmt.Sprintf("Referenced path %q is not a regular file.", path)
	}
	file, err := dir.Open(relative)
	if err != nil {
		return nil, unresolvable, fmt.Sprintf("Could not read referenced file %q: %v.", path, err)
	}
	defer func() {
		_ = file.Close() //nolint:errcheck // Read-only handle; a close failure loses nothing.
	}()
	remaining := maxReferenceBytes - f.totalBytes
	data, err := io.ReadAll(io.LimitReader(file, max(remaining, 0)+1))
	if err != nil {
		return nil, unresolvable, fmt.Sprintf("Could not read referenced file %q: %v.", path, err)
	}
	if int64(len(data)) > remaining {
		return nil, "Reference byte limit exceeded", fmt.Sprintf("Local reference documents may total at most %d bytes.", maxReferenceBytes)
	}
	f.documents++
	f.totalBytes += int64(len(data))
	root, err = LoadFile(path, data, withBudget(f.budget))
	if err != nil {
		return nil, "Invalid referenced document", fmt.Sprintf("Could not parse referenced file %q: %v.", path, err)
	}
	return root, "", ""
}

// objectTypeAt returns the object type of the location tokens point at. Only
// the entry document, and a referenced file that is itself a complete OpenAPI
// document, have locations with a fixed meaning.
func (r *refResolver) objectTypeAt(doc *refDocument, tokens []string) (string, bool) {
	root, ok := doc.root.(*MapNode)
	if !ok || (doc != r.entry && mapEntry(root, "openapi") == nil && mapEntry(root, "swagger") == nil) {
		return "", false
	}
	typ, named := "root", false
	node := doc.root
	for _, token := range tokens {
		switch n := node.(type) {
		case *SequenceNode:
			typ, named = sequenceItemType(typ), false
			if idx, ok := pointerIndex(token); ok && idx < len(n.Items) {
				node = n.Items[idx]
			}
		case *MapNode:
			typ, named = childState(typ, named, token)
			node, _ = r.lookup(n, token)
		}
		if typ == "" {
			return "", false
		}
	}
	return typ, named
}

// indexedMapSize is the mapping size above which lookup builds a key index:
// resolving every reference into a components map by scanning it would be
// quadratic in the number of components.
const indexedMapSize = 32

func (r *refResolver) lookup(m *MapNode, key string) (Node, bool) {
	if len(m.Entries) < indexedMapSize {
		return lookupMapEntry(m, key)
	}
	index, ok := r.index[m]
	if !ok {
		index = make(map[string]Node, len(m.Entries))
		for _, e := range m.Entries {
			if e.Key != nil {
				index[keyString(e.Key)] = e.Value
			}
		}
		r.index[m] = index
	}
	node, ok := index[key]
	return node, ok
}

func (r *refResolver) converter() *v30Converter {
	return &v30Converter{version: r.version, budget: NewBudget(DefaultLimits())}
}

// pathWithin reports whether path is dir itself or lies below it. Both must be
// absolute and clean.
func pathWithin(dir, path string) bool {
	relative, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(relative)
}

func canonicalReferencePath(path string) (string, error) {
	abs, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return "", err
	}
	if resolved, evalErr := filepath.EvalSymlinks(abs); evalErr == nil {
		return resolved, nil
	}
	return abs, nil
}

func referenceDiagnostic(loc SourceLocation, summary, detail string) []Diagnostic {
	return []Diagnostic{{
		Severity:       SeverityError,
		Summary:        summary,
		Detail:         detail,
		SourceLocation: &loc,
	}}
}
