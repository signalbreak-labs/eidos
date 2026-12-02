package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// A request body has no file of its own, so it can never reference one: not
// even when the server's directory holds a file with the body's display name,
// or its operator has widened file references for local specs.
func TestValidateHandlerNeverReadsReferencedFiles(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("EIDOS_REF_ROOT", dir)
	const spec = `{"openapi": "3.0.3", "info": {"title": "T", "version": "1"},
"paths": {"/s": {"get": {"operationId": "getS", "responses": {"200": {"description": "ok",
"content": {"application/json": {"schema": {"$ref": "./secret.yaml#/Secret"}}}}}}}}}`
	for name, content := range map[string]string{
		"secret.yaml":  "Secret: {type: string, description: hunter2}\n",
		"request.yaml": spec,
		"request.json": spec,
	} {
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, contentType := range []string{"application/json", ""} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/validate", strings.NewReader(spec))
		req.Header.Set("Content-Type", contentType)
		rec := httptest.NewRecorder()
		NewValidateHandler(HandlerOptions{}).ServeHTTP(rec, req)
		body := rec.Body.String()
		if strings.Contains(body, "hunter2") || !strings.Contains(body, "Non-local $ref") || !strings.Contains(body, `"valid":false`) {
			t.Errorf("Content-Type %q: %s", contentType, body)
		}
	}
}
