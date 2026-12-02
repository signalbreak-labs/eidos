package pipeline

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/parser"
)

// LoadDocument parses a spec body using the fixed display
// name "request.yaml"/"request.json" — appropriate for the HTTP validate
// endpoint, where the request body has no real filename.
func LoadDocument(body []byte, contentType string) (parser.Node, error) {
	return loadRequestBody(body, contentType, "request.yaml", "request.json", "request body")
}

// LoadNamedDocument parses a spec body, attributing parse errors to name
// (the caller's real spec path or URL) so diagnostics point at the actual file
// rather than the generic "request.yaml". The name is used verbatim for both
// formats: the file's own extension is authoritative.
func LoadNamedDocument(body []byte, contentType, name string) (parser.Node, error) {
	return loadRequestBody(body, contentType, name, name, name)
}

// looksLikeSpecRoot reports whether node is a mapping whose top level carries an
// OpenAPI/Swagger version key. It gates the YAML fallback for bodies that are
// labeled as JSON: almost any text is valid YAML, so without this check a
// broken JSON body could be accepted and fail confusingly during version
// detection instead.
func looksLikeSpecRoot(node parser.Node) bool {
	m, ok := node.(*parser.MapNode)
	if !ok {
		return false
	}
	for _, e := range m.Entries {
		if e.Key == nil {
			continue
		}
		key, ok := e.Key.Value.(string)
		if !ok {
			continue
		}
		if key == "openapi" || key == "swagger" {
			return true
		}
	}
	return false
}

// utf8BOM is the byte order mark that Windows tools often put before a document.
var utf8BOM = []byte("\xef\xbb\xbf")

func loadRequestBody(body []byte, contentType, yamlName, jsonName, emptyName string) (parser.Node, error) {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(body, utf8BOM))
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%s is empty", emptyName)
	}

	opt, err := parserLimits()
	if err != nil {
		return nil, err
	}
	root, err := parseBody(body, trimmed[0], contentType, yamlName, jsonName, opt)
	if errors.Is(err, parser.ErrMemoryBudgetExceeded) {
		return nil, fmt.Errorf("%w; set %s to a higher limit in MiB if the document is legitimate", err, specMemoryEnv)
	}
	return root, err
}

// parseBody parses a body whose first character, apart from a byte order mark
// and whitespace, is first.
func parseBody(body []byte, first byte, contentType, yamlName, jsonName string, opt parser.Option) (parser.Node, error) {
	// The Content-Type and the first character select the parser, whatever the
	// display name says, so that errors can be attributed to the caller's real
	// file name.
	ct := strings.ToLower(strings.TrimSpace(contentType))
	labeledJSON := strings.Contains(ct, "json")
	startsLikeJSON := first == '{' || first == '['
	if strings.Contains(ct, "yaml") || strings.Contains(ct, "yml") || !labeledJSON && !startsLikeJSON {
		return parser.LoadFileAsYAML(yamlName, body, opt)
	}
	root, jsonErr := parser.LoadFileAsJSON(jsonName, body, opt)
	if jsonErr == nil {
		return root, nil
	}
	// A YAML body that is mislabeled as JSON, for example by a client that tags
	// every body that way, is still accepted. YAML can also start with a
	// flow collection, but a body that both starts like JSON and is declared to
	// be JSON must be valid JSON: in YAML, a typo such as an extra comma would
	// go unnoticed.
	declaredJSON := labeledJSON || yamlName == jsonName && strings.EqualFold(filepath.Ext(jsonName), ".json")
	if startsLikeJSON && declaredJSON {
		return nil, jsonErr
	}
	root, yamlErr := parser.LoadFileAsYAML(yamlName, body, opt)
	switch {
	case yamlErr == nil && looksLikeSpecRoot(root):
		return root, nil
	case yamlErr != nil && !startsLikeJSON:
		return nil, yamlErr
	}
	return nil, jsonErr
}

// specMemoryEnv names the environment variable with the limit, in MiB, for the
// memory that reading a spec may use; 0 removes the limit. It is not part of
// generator.yaml, which is read from the request body by the API server: a
// client must not be able to raise the limit of the server.
const specMemoryEnv = "EIDOS_SPEC_MAX_MEMORY_MIB"

// parserLimits returns the parser option for the configured limits.
func parserLimits() (parser.Option, error) {
	limits := parser.DefaultLimits()
	if value := os.Getenv(specMemoryEnv); value != "" {
		mib, err := strconv.ParseUint(value, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("%s must be a whole number of MiB, got %q", specMemoryEnv, value)
		}
		limits.MaxMemoryBytes = int64(mib) << 20
	}
	return parser.WithLimits(limits), nil
}

// ConvertForVersion converts a parsed document into the version-agnostic spec
// model using the converter for the detected OpenAPI version.
func ConvertForVersion(root parser.Node, version parser.Version) (*parser.Spec, diagnostics.Diagnostics, error) {
	opt, err := parserLimits()
	if err != nil {
		return nil, nil, err
	}
	switch version {
	case parser.Version2_0:
		return parser.ConvertV2(root, opt)
	case parser.Version3_0:
		return parser.ConvertV30(root, opt)
	case parser.Version3_1:
		return parser.ConvertV31(root, opt)
	default:
		return nil, nil, fmt.Errorf("unsupported or unknown OpenAPI version %q", version)
	}
}

// refRootEnv names the directory that file references may read when it is
// wider than the entry spec's own. It is deliberately an environment variable:
// only whoever starts the process can set it, whereas a spec, or a
// generator.yaml embedded in or shipped with one, may come from anywhere.
const refRootEnv = "EIDOS_REF_ROOT"

// EnableLocalReferences authorizes relative-file $ref resolution when name is an
// existing regular file. Any other name (a URL, a pipe, or a synthetic display
// name) leaves the spec filesystem-isolated, whatever refRootEnv says. Callers
// pass an empty name for a spec supplied inline, over HTTP or MCP.
func EnableLocalReferences(spec *parser.Spec, root parser.Node, name string, version parser.Version) error {
	if name == "" || strings.Contains(name, "://") {
		return nil
	}
	info, err := os.Stat(name)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	opt, err := parserLimits()
	if err != nil {
		return err
	}
	return parser.EnableLocalReferences(spec, root, name, os.Getenv(refRootEnv), version, opt)
}

// diagnosticDetails renders a slice of diagnostics as a semicolon-separated
// string of summary:detail pairs. It is used to surface parser-produced
// diagnostics alongside command/API errors.
func diagnosticDetails(diags diagnostics.Diagnostics) string {
	parts := make([]string, 0, len(diags))
	for _, d := range diags {
		msg := d.Summary
		if d.Detail != "" {
			msg += ": " + d.Detail
		}
		parts = append(parts, msg)
	}
	return strings.Join(parts, "; ")
}
