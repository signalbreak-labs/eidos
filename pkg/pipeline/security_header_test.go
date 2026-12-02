package pipeline

import (
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
)

// TestInvalidHeaderNamesAreReported checks that a header which Go refuses to
// send is reported when the provider is generated, and valid ones are not.
func TestInvalidHeaderNamesAreReported(t *testing.T) {
	spec := []byte(`
openapi: 3.0.3
info: {title: h, version: "1"}
servers: [{url: https://api.example.com}]
security: [{badKey: []}, {goodKey: []}]
paths:
  /status:
    get:
      operationId: getStatus
      parameters:
        - {name: "X Tenant", in: header, schema: {type: string}}
        - {name: X-Trace, in: header, schema: {type: string}}
      responses: {"200": {description: ok, content: {application/json: {schema: {type: object, properties: {up: {type: boolean}}}}}}}
components:
  securitySchemes:
    badKey: {type: apiKey, in: header, name: "X Api Key"}
    goodKey: {type: apiKey, in: header, name: X-Api-Key}
`)
	_, _, diags, err := BuildProviderIR(spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"X Tenant", "X Api Key"} {
		wantDiagnostic(t, diags, 1, diagnostics.Warning, "Header name is not valid", `"`+name+`"`)
	}
	wantDiagnostic(t, diags, 2, diagnostics.Warning, "Header name is not valid")
	for _, d := range diags {
		if d.Summary == "Header name is not valid" && (d.SourceLocation == nil || d.SourceLocation.Line == 0) {
			t.Errorf("no location: %v", d)
		}
	}

	cfg, err := config.LoadBytes([]byte(`
provider: {name: h, version: 0.1.0}
auth: [{name: badKey, scheme: apiKey, header_name: X-Other-Key}]
`))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, diags, err = BuildProviderIR(spec, cfg); err != nil {
		t.Fatal(err)
	}
	wantDiagnostic(t, diags, 0, diagnostics.Warning, "Header name is not valid", `"X Api Key"`)
}
