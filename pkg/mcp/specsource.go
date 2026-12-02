package mcp

import (
	"context"
	"errors"

	"github.com/signalbreak-labs/eidos/pkg/specsource"
)

// The MCP tools accept the same `spec` reference shapes the CLI's --spec flag
// accepts (cmd/eidos/remote_spec.go): inline JSON/YAML content, a local file
// path, a file:// URL, or an http(s):// URL. loadSpecRef first tries to load
// the string as a source reference; if it is not one, it falls back to treating
// the string as inline content so existing callers that pass the spec body keep
// working.
//
// The resolution and the hardened remote fetch live in pkg/specsource, shared
// with the CLI so the two entry points cannot drift apart. A tool argument is
// model-supplied, so unlike the CLI the tools only read regular files. The
// EIDOS_SPEC_* environment variables let the operator relax the limits (see
// specsource.Options.ApplyEnv). Credentials are never accepted via the spec
// reference; pass inline content or a local file instead.

// errNotASourceRef signals that a string is not a file path or URL and should be
// treated as inline spec content by the caller. It aliases the shared sentinel
// so errors.Is works across the delegation boundary.
var errNotASourceRef = specsource.ErrNotASourceRef

// loadSpecRef loads spec bytes from a local file path, a file:// URL, or an
// http(s):// URL, returning errNotASourceRef when the string is not a source
// reference so the caller can fall back to inline-content handling. It runs on
// ctx so an aborted request cancels an in-flight remote fetch.
func loadSpecRef(ctx context.Context, ref string) ([]byte, string, string, error) {
	opts, err := mcpSpecOptions()
	if err != nil {
		return nil, "", "", err
	}
	data, contentType, err := specsource.LoadSpec(ctx, ref, opts)
	if errors.Is(err, specsource.ErrNotASourceRef) {
		return nil, "", "", errNotASourceRef
	}
	if err != nil {
		return nil, "", "", err
	}
	name := ref
	if localPath, ok := specsource.LocalPath(ref); ok {
		name = localPath
	}
	return data, contentType, name, nil
}

// loadConfigRef loads generator.yaml bytes from a local file path or a file://
// URL. It returns errNotASourceRef when the string is not a file reference so
// the caller can fall back to inline-content handling. Unlike spec references,
// remote http(s):// config URLs are not resolved: a generator.yaml is small and
// local, and accepting remote URLs would widen the SSRF surface for no real
// benefit — pass inline content or a local path instead (this mirrors the CLI's
// loadSpecBytes so an LLM can hand the `config` argument the same ways it hands
// the `spec` argument).
func loadConfigRef(ctx context.Context, ref string) ([]byte, error) {
	opts, err := mcpSpecOptions()
	if err != nil {
		return nil, err
	}
	data, err := specsource.LoadConfig(ctx, ref, opts)
	if errors.Is(err, specsource.ErrNotASourceRef) {
		return nil, errNotASourceRef
	}
	return data, err
}

// mcpSpecOptions builds the shared specsource options for the MCP tools. A
// string that is not a source reference falls back to inline content.
func mcpSpecOptions() (specsource.Options, error) {
	opts := specsource.Options{InlineFallback: true, RegularFilesOnly: true}
	if err := opts.ApplyEnv(); err != nil {
		return specsource.Options{}, err
	}
	return opts, nil
}
