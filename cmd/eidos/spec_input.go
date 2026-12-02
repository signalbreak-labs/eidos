package main

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/pipeline"
	"github.com/signalbreak-labs/eidos/pkg/specsource"
)

// specInput is a loaded spec and where it came from.
type specInput struct {
	data []byte
	// contentType is the HTTP Content-Type of a remote spec. It is empty for a
	// local file.
	contentType string
	// ref is the reference as the user gave it.
	ref string
	// name identifies the spec in diagnostics and is the base for relative
	// $refs: the absolute path of a local file, or the URL of a remote spec
	// (filepath.Abs would mangle it).
	name string
}

// source returns the spec as pipeline input.
func (in specInput) source() pipeline.Source {
	return pipeline.Source{Data: in.data, Name: in.name, ContentType: in.contentType}
}

// loadSpecInput loads the spec named by ref for any command that takes --spec.
// Warnings about how it is fetched go to warn.
func loadSpecInput(ctx context.Context, ref string, opts remoteSpecOptions, warn io.Writer) (specInput, error) {
	if opts.auth != nil && strings.HasPrefix(strings.ToLower(ref), "http://") {
		printDiagnostic(warn, diagnostics.Diagnostic{
			Severity: diagnostics.Warning,
			Summary:  "spec credentials are sent unencrypted",
			Detail:   "The spec URL uses http, so anyone on the network path can read the spec.auth credentials. Use https if the server supports it.",
		})
	}
	data, contentType, err := loadSpecBytes(ctx, ref, opts)
	if err != nil {
		return specInput{}, err
	}
	in := specInput{data: data, contentType: contentType, ref: ref, name: ref}
	if localPath, ok := specsource.LocalPath(ref); ok {
		in.name = localPath
	}
	return in, nil
}

// resolveConfigSpecPath resolves the spec.path of the generator.yaml at
// configPath. A relative path is relative to the config file, so a config works
// from any directory. When nothing exists there, the path is left relative to
// the working directory.
func resolveConfigSpecPath(configPath, specPath string) string {
	if specPath == "" || filepath.IsAbs(specPath) || strings.HasPrefix(specPath, "~/") || strings.Contains(specPath, "://") {
		return specPath
	}
	candidate := filepath.Join(filepath.Dir(configPath), filepath.FromSlash(specPath))
	if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
		return candidate
	}
	return specPath
}

// recordedPath is the spec.path to write into a starter config at configPath.
// It is relative to the config file whenever the user gave a relative path or
// the spec is below the config's directory, so the config can be committed and
// used on another machine. A URL, and an absolute path elsewhere, are recorded
// as given.
func (in specInput) recordedPath(configPath string) string {
	if specsource.IsURL(in.ref) {
		return in.ref
	}
	rel, err := filepath.Rel(filepath.Dir(configPath), in.name)
	if err != nil {
		return in.name
	}
	givenRelative := !filepath.IsAbs(in.ref) && !strings.HasPrefix(in.ref, "~/") && !strings.Contains(in.ref, "://")
	if givenRelative || filepath.IsLocal(rel) {
		return filepath.ToSlash(rel)
	}
	return in.name
}

// pathBelow returns the path of the spec relative to dir, or its URL. It returns
// "" if the spec is not below dir, and for a URL that may have credentials.
func (in specInput) pathBelow(dir string) (string, error) {
	if specsource.IsURL(in.ref) {
		if u, err := url.Parse(in.ref); err != nil || u.User != nil || u.RawQuery != "" {
			return "", nil
		}
		return in.ref, nil
	}
	if dir == "" {
		return "", nil
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("failed to resolve output path: %w", err)
	}
	rel, err := filepath.Rel(abs, in.name)
	if err != nil || !filepath.IsLocal(rel) {
		return "", nil
	}
	return filepath.ToSlash(rel), nil
}
