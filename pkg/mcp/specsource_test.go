package mcp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sampleConfig = "provider:\n  name: petapi\n  version: \"0.1.0\"\n"

// TestNormalizeConfig_InlineContentNotTreatedAsPath ensures a config body (not
// a file path or URL) is returned verbatim as inline content. This is the path
// LLMs took: passing inline YAML worked, but passing a path silently
// failed to parse.
func TestNormalizeConfig_InlineContentNotTreatedAsPath(t *testing.T) {
	got, err := normalizeConfig(context.Background(), sampleConfig)
	if err != nil {
		t.Fatalf("normalizeConfig inline: %v", err)
	}
	if got != sampleConfig {
		t.Errorf("expected inline config content, got %q", got)
	}
}

// TestNormalizeConfig_EmptyIsNoop ensures an empty config resolves to empty
// (no config).
func TestNormalizeConfig_EmptyIsNoop(t *testing.T) {
	got, err := normalizeConfig(context.Background(), "")
	if err != nil {
		t.Fatalf("normalizeConfig empty: %v", err)
	}
	if got != "" {
		t.Errorf("expected empty config, got %q", got)
	}
}

// TestNormalizeConfig_AbsoluteFilePath verifies an absolute local file path is
// read, so an LLM can pass a config by path the same way it passes a spec.
func TestNormalizeConfig_AbsoluteFilePath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "generator.yaml")
	if err := os.WriteFile(path, []byte(sampleConfig), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	got, err := normalizeConfig(context.Background(), path)
	if err != nil {
		t.Fatalf("normalizeConfig file path: %v", err)
	}
	if got != sampleConfig {
		t.Errorf("expected file contents, got %q", got)
	}
}

// TestNormalizeConfig_FileURL verifies a file:// URL is read from disk. This is
// the exact shape the LLM passed to override-preview that previously failed with
// a YAML unmarshal error.
func TestNormalizeConfig_FileURL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "generator.yaml")
	if err := os.WriteFile(path, []byte(sampleConfig), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	got, err := normalizeConfig(context.Background(), "file://"+path)
	if err != nil {
		t.Fatalf("normalizeConfig file URL: %v", err)
	}
	if got != sampleConfig {
		t.Errorf("expected file contents, got %q", got)
	}
}

// TestNormalizeConfig_RelativeFilePath verifies a bare relative filename that
// exists is read as a config file reference.
func TestNormalizeConfig_RelativeFilePath(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "generator.yaml"), []byte(sampleConfig), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Chdir(dir)
	got, err := normalizeConfig(context.Background(), "generator.yaml")
	if err != nil {
		t.Fatalf("normalizeConfig relative file: %v", err)
	}
	if got != sampleConfig {
		t.Errorf("expected file contents, got %q", got)
	}
}

// TestNormalizeConfig_MissingFilePathClearError ensures a path that cannot be
// read produces a clear "failed to read config file" error rather than being
// silently treated as inline content (which would then fail YAML parsing far
// from the cause).
func TestNormalizeConfig_MissingFilePathClearError(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist.yaml")
	_, err := normalizeConfig(context.Background(), missing)
	if err == nil {
		t.Fatal("expected an error for a missing config file path")
	}
	if !strings.Contains(err.Error(), "failed to read config file") {
		t.Errorf("expected a clear file-read error, got %q", err.Error())
	}
}

// TestHandleOverridePreview_ConfigFilePathResolves verifies override-preview
// resolves a file:// config reference (previously it unmarshaled the literal
// "file://..." string as YAML and failed) and reports the override.
func TestHandleOverridePreview_ConfigFilePathResolves(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "generator.yaml")
	if err := os.WriteFile(path, []byte(requiresConfigOverride), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	_, out, err := HandleOverridePreview(context.Background(), nil, OverridePreviewArgs{
		Spec:   requiresConfigSpec,
		Config: "file://" + path,
	})
	if err != nil {
		t.Fatalf("override-preview with file:// config: %v", err)
	}
	if len(out.Resources) != 1 {
		t.Errorf("expected the config to promote 1 resource, got %d: %+v", len(out.Resources), out.Resources)
	}
	if len(out.Overrides) != 1 {
		t.Errorf("expected 1 override report, got %d: %+v", len(out.Overrides), out.Overrides)
	}
	for _, d := range out.Diagnostics {
		if d.Summary == "Invalid generator.yaml config" {
			t.Errorf("config file reference should resolve, not produce a parse diagnostic: %+v", d)
		}
	}
}

// TestHandleOverridePreview_MalformedConfigSurfacesDiagnostic verifies that when
// the config cannot be parsed, override-preview surfaces a warning diagnostic
// instead of silently returning an empty override report.
func TestHandleOverridePreview_MalformedConfigSurfacesDiagnostic(t *testing.T) {
	_, out, err := HandleOverridePreview(context.Background(), nil, OverridePreviewArgs{
		Spec:   requiresConfigSpec,
		Config: "this: is: not: valid: yaml: mapping: [",
	})
	if err != nil {
		t.Fatalf("override-preview with malformed config: %v", err)
	}
	var found bool
	for _, d := range out.Diagnostics {
		if d.Summary == "Invalid generator.yaml config" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected an invalid-config diagnostic, got: %+v", out.Diagnostics)
	}
}

func TestHandleInspect_LocalMultiFileSpec(t *testing.T) {
	dir := t.TempDir()
	entry := filepath.Join(dir, "openapi.yaml")
	paths := filepath.Join(dir, "paths.yaml")
	schema := filepath.Join(dir, "pet.json")
	if err := os.WriteFile(entry, []byte(`
openapi: 3.0.3
info: {title: Pets, version: 1.0.0}
paths:
  /pets:
    $ref: ./paths.yaml#/pets
`), 0o600); err != nil {
		t.Fatalf("write entry spec: %v", err)
	}
	if err := os.WriteFile(paths, []byte(`
pets:
  get:
    operationId: listPets
    responses:
      '200':
        description: pets
        content:
          application/json:
            schema:
              type: array
              items:
                $ref: ./pet.json#/$defs/Pet
`), 0o600); err != nil {
		t.Fatalf("write path item: %v", err)
	}
	if err := os.WriteFile(schema, []byte(`{"$defs":{"Pet":{"type":"object","properties":{"name":{"type":"string"}}}}}`), 0o600); err != nil {
		t.Fatalf("write schema: %v", err)
	}

	_, out, err := HandleInspect(context.Background(), nil, InspectArgs{Spec: entry})
	if err != nil {
		t.Fatalf("HandleInspect() error = %v", err)
	}
	if !out.Valid || out.Counts.DataSources != 1 {
		t.Fatalf("inspect result = %+v, want one valid data source", out)
	}

	_, lookup, err := HandleLookup(context.Background(), nil, LookupArgs{Spec: entry, OperationID: "listPets"})
	if err != nil {
		t.Fatalf("HandleLookup() error = %v", err)
	}
	if !lookup.Valid || lookup.Operation == nil || lookup.Operation.Path != "/pets" {
		t.Fatalf("lookup result = %+v, operation = %+v; want resolved /pets operation", lookup, lookup.Operation)
	}
}
