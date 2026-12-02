package pipeline

import (
	"fmt"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/parser"
)

// Source is an OpenAPI document and where it came from.
type Source struct {
	Data []byte
	// Name is the spec's real path or URL. Diagnostics refer to it, and when it
	// is an existing local file, relative $refs resolve from its directory. It
	// is empty for inline content.
	Name string
	// ContentType is the Content-Type header the spec was served with. It
	// selects the JSON or YAML parser; when empty, the content decides.
	ContentType string
}

// Load parses the document.
func (s Source) Load() (parser.Node, error) {
	if s.Name == "" {
		return LoadDocument(s.Data, s.ContentType)
	}
	return LoadNamedDocument(s.Data, s.ContentType, s.Name)
}

// Parse parses, converts and validates the document without building an IR.
func (s Source) Parse() (*parser.Spec, diagnostics.Diagnostics, error) {
	root, err := s.Load()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to parse spec: %w", err)
	}
	version, versionDiags := parser.DetectVersion(root)
	diags := diagnostics.Diagnostics(versionDiags)
	spec, convertDiags, err := ConvertForVersion(root, version)
	diags = append(diags, convertDiags...)
	if err != nil {
		return nil, diags, err
	}
	if err := EnableLocalReferences(spec, root, s.Name, version); err != nil {
		return nil, diags, err
	}
	diags = append(diags, parser.Validate(root, spec, version)...)
	scoped := spec.ScopeDiagnostics(diags)
	return spec, scoped, nil
}
