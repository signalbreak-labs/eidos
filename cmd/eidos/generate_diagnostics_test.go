package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/generator"
)

// readOnlyIDSpec has one CRUD resource whose import is suppressed, which the
// pipeline reports as a warning.
const readOnlyIDSpec = `openapi: 3.0.3
info: {title: Things, version: "1"}
paths:
  /things:
    post:
      operationId: createThing
      requestBody:
        content:
          application/json:
            schema: {$ref: '#/components/schemas/Thing'}
      responses:
        "201":
          description: ok
          content:
            application/json:
              schema: {$ref: '#/components/schemas/Thing'}
  /things/{id}:
    parameters:
      - {name: id, in: path, required: true, schema: {type: string}}
    get:
      operationId: getThing
      responses:
        "200":
          description: ok
          content:
            application/json:
              schema: {$ref: '#/components/schemas/Thing'}
    delete:
      operationId: deleteThing
      responses:
        "204": {description: gone}
components:
  schemas:
    Thing:
      type: object
      properties:
        id: {type: string, readOnly: true}
        name: {type: string}
`

func writeSpecFile(t *testing.T, dir, content string) string {
	t.Helper()
	path := filepath.Join(dir, "spec.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	return path
}

func TestGenerateCommand_FailedWriteStillPrintsDiagnostics(t *testing.T) {
	tmp := t.TempDir()
	spec := writeSpecFile(t, tmp, readOnlyIDSpec)
	out := filepath.Join(tmp, "out")
	if err := os.MkdirAll(out, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(out, "README.md"), []byte("mine"), 0o600); err != nil {
		t.Fatalf("write README.md: %v", err)
	}

	cmd, buf := newTestCommand("generate", "--spec", spec, "--output", out)
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "refusing to overwrite") {
		t.Fatalf("error = %v, want an overwrite refusal", err)
	}
	if !strings.Contains(buf.String(), "warning: ") {
		t.Errorf("the pipeline warnings were not printed:\n%s", buf.String())
	}
}

func TestGenerateCommand_ReportsStaleFiles(t *testing.T) {
	tmp := t.TempDir()
	spec := writeSpecFile(t, tmp, readOnlyIDSpec)
	out := filepath.Join(tmp, "out")
	cmd, _ := newTestCommand("generate", "--spec", spec, "--output", out)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("first run: %v", err)
	}

	writeSpecFile(t, tmp, strings.ReplaceAll(readOnlyIDSpec, "thing", "widget"))
	cmd, buf := newTestCommand("generate", "--spec", spec, "--output", out, "--force")
	if err := cmd.Execute(); err != nil {
		t.Fatalf("second run: %v\n%s", err, buf.String())
	}
	if !strings.Contains(buf.String(), `"internal/provider/resource_thing.go"`) {
		t.Errorf("the deleted files were not reported:\n%s", buf.String())
	}
	if _, err := os.Stat(filepath.Join(out, "internal", "provider", "resource_thing.go")); !os.IsNotExist(err) {
		t.Errorf("stale file was not deleted: %v", err)
	}
}

func TestGenerateCommand_DiagnosticsHaveSourceLocations(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)
	spec := writeSpecFile(t, tmp, strings.Replace(readOnlyIDSpec, "paths:", "bogus: 1\npaths:", 1))

	cmd, buf := newTestCommand("generate", "--spec", spec, "--dry-run")
	if err := cmd.Execute(); err != nil {
		t.Fatalf("generate: %v\n%s", err, buf.String())
	}
	// Both the streamed diagnostics and the text summary carry the location.
	if !strings.Contains(buf.String(), spec+":3:") || !strings.Contains(buf.String(), "] "+spec+":3:") {
		t.Errorf("no diagnostic with the location of the unsupported key:\n%s", buf.String())
	}

	cmd, buf = newTestCommand("generate", "--spec", spec, "--dry-run", "--dry-run-output", "summary.json")
	if err := cmd.Execute(); err != nil {
		t.Fatalf("generate: %v\n%s", err, buf.String())
	}
	data, err := os.ReadFile("summary.json")
	if err != nil {
		t.Fatalf("read summary: %v", err)
	}
	var summary generator.Summary
	if err := json.Unmarshal(data, &summary); err != nil {
		t.Fatalf("parse summary: %v", err)
	}
	for _, d := range summary.Diagnostics {
		if d.SourceLocation != nil && d.SourceLocation.File == spec && d.SourceLocation.Line == 3 {
			return
		}
	}
	t.Errorf("no diagnostic has the location of the unsupported key: %+v", summary.Diagnostics)
}
