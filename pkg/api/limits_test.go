package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/pipeline"
)

// fanOutSpec returns a small spec whose schemas expand to fanOut^levels nodes:
// every property of a level refers to the next level.
func fanOutSpec(levels, fanOut int) []byte {
	var b strings.Builder
	b.WriteString("openapi: 3.0.3\ninfo: {title: Fan out, version: '1'}\npaths:\n" +
		"  /things:\n    post:\n      operationId: createThing\n" +
		"      requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/L0'}}}}\n" +
		"      responses: {'201': {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/L0'}}}}}\n" +
		"  /things/{id}:\n    parameters: [{name: id, in: path, required: true, schema: {type: string}}]\n" +
		"    get:\n      operationId: getThing\n" +
		"      responses: {'200': {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/L0'}}}}}\n" +
		"    delete:\n      operationId: deleteThing\n      responses: {'204': {description: gone}}\n" +
		"components:\n  schemas:\n")
	for level := range levels {
		fmt.Fprintf(&b, "    L%d:\n      type: object\n      properties:\n", level)
		for p := range fanOut {
			fmt.Fprintf(&b, "        p%d: {$ref: '#/components/schemas/L%d'}\n", p, level+1)
		}
	}
	fmt.Fprintf(&b, "    L%d: {type: object, properties: {v: {type: string}}}\n", levels)
	return []byte(b.String())
}

func postSpec(t *testing.T, h http.HandlerFunc, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/validate", bytes.NewReader(body)))
	return rec
}

// A few kilobytes must not be able to use up the server's memory, whatever the
// embedded config asks for.
func TestNewValidateHandler_BoundsSchemaExpansion(t *testing.T) {
	h := NewValidateHandler(HandlerOptions{})
	raised := "config: |\n  provider: {name: x, version: 0.1.0}\n  limits: {max_schema_nodes: 2000000000}\n"
	for name, body := range map[string][]byte{
		"default limit": fanOutSpec(40, 6),
		"raised limit":  append([]byte(raised), fanOutSpec(40, 6)...),
	} {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			rec := postSpec(t, h, body)
			if elapsed := time.Since(start); elapsed > 10*time.Second {
				t.Errorf("the request took %v", elapsed)
			}
			var resp ValidateResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("response is not JSON: %v", err)
			}
			if rec.Code != http.StatusOK || resp.Valid {
				t.Errorf("status = %d, valid = %v, want 200 and false", rec.Code, resp.Valid)
			}
			errors := 0
			for _, d := range resp.Diagnostics {
				if d.Severity == "error" && d.Summary == "schemas are too large to expand" {
					errors++
					if d.SourceLocation == nil || !strings.Contains(d.Detail, "POST /things") {
						t.Errorf("diagnostic does not locate the schema: %+v", d)
					}
				}
			}
			if errors != 1 {
				t.Errorf("got %d expansion errors, want 1: %+v", errors, resp.Diagnostics)
			}
			if rec.Body.Len() > 100_000 {
				t.Errorf("the response is %d bytes", rec.Body.Len())
			}
		})
	}
}

// An expansion below the limit still works, and the limit can be lowered.
func TestValidateSpec_SchemaNodeLimitIsConfigurable(t *testing.T) {
	src := pipeline.Source{Data: fanOutSpec(3, 4)}
	if resp := ValidateSpec(t.Context(), src, nil); !resp.Valid {
		t.Errorf("a small expansion was rejected: %+v", resp.Diagnostics)
	}
	cfg := &config.Config{Limits: &config.LimitsConfig{MaxSchemaNodes: 100}}
	if resp := ValidateSpec(t.Context(), src, cfg); resp.Valid {
		t.Error("max_schema_nodes was not applied")
	}
}

func TestMarshalResponse_LeavesOutOversizedPreview(t *testing.T) {
	resp := ValidateResponse{
		Valid:       true,
		Diagnostics: []DiagnosticJSON{},
		IRPreview:   &ir.ProviderIR{Name: "big", Description: strings.Repeat("x", maxPreviewSize)},
	}
	data, err := marshalResponse(&resp)
	if err != nil {
		t.Fatalf("marshalResponse: %v", err)
	}
	var got ValidateResponse
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.IRPreview != nil || !got.Valid || len(got.Diagnostics) != 1 || !strings.Contains(got.Diagnostics[0].Summary, "too large") {
		t.Errorf("preview = %v, valid = %v, diagnostics = %+v; want no preview, valid, and one warning", got.IRPreview != nil, got.Valid, got.Diagnostics)
	}

	resp = ValidateResponse{Diagnostics: []DiagnosticJSON{}, IRPreview: &ir.ProviderIR{Name: "small"}}
	if data, err = marshalResponse(&resp); err != nil {
		t.Fatalf("marshalResponse: %v", err)
	}
	if bytes.Count(data, []byte(`"ir_preview"`)) != 1 || !bytes.Contains(data, []byte(`"small"`)) {
		t.Errorf("a small preview is not in the response: %s", data)
	}
}

func TestNewValidateHandler_TimesOut(t *testing.T) {
	h := NewValidateHandler(HandlerOptions{Timeout: time.Nanosecond})
	rec := postSpec(t, h, []byte(minimalSpec))
	var body errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("response is not JSON: %v", err)
	}
	if rec.Code != http.StatusServiceUnavailable || body.Error == "" {
		t.Errorf("status = %d, body = %+v, want 503 with an error", rec.Code, body)
	}
}

// A canceled request must stop the pipeline rather than run to the end.
func TestValidateSpec_StopsWhenCanceled(t *testing.T) {
	// Every path is checked, so a context that ends on the third check stops
	// the conversion early. The result must not look like a finished run.
	ctx := &cancelAfterCalls{Context: context.Background(), remaining: 3}
	resp := ValidateSpec(ctx, pipeline.Source{Data: fanOutSpec(3, 3)}, nil)
	if resp.Valid || resp.IRPreview != nil {
		t.Errorf("valid = %v, preview = %v, want neither", resp.Valid, resp.IRPreview != nil)
	}
}

func TestNewValidateHandler_StatusCodes(t *testing.T) {
	h := NewValidateHandler(HandlerOptions{})
	for name, tc := range map[string]struct {
		body string
		want int
	}{
		"valid spec":      {minimalSpec, http.StatusOK},
		"invalid spec":    {"openapi: 4.0.0\n", http.StatusOK},
		"empty":           {"", http.StatusBadRequest},
		"whitespace":      {" \n", http.StatusBadRequest},
		"unparseable":     {"{not json or yaml", http.StatusBadRequest},
		"invalid config":  {"config: 'bogus: 1'\n" + minimalSpec, http.StatusOK},
		"config is a map": {"config: {provider: {}}\n" + minimalSpec, http.StatusOK},
	} {
		rec := postSpec(t, h, []byte(tc.body))
		if rec.Code != tc.want {
			t.Errorf("%s: status = %d, want %d", name, rec.Code, tc.want)
		}
		if !json.Valid(rec.Body.Bytes()) {
			t.Errorf("%s: body is not JSON: %s", name, rec.Body.String())
		}
	}
}

// Clients iterate over the list, so a clean spec must not yield null.
func TestNewValidateHandler_DiagnosticsIsAlwaysAList(t *testing.T) {
	rec := postSpec(t, NewValidateHandler(HandlerOptions{}), []byte("openapi: 3.0.3\ninfo: {title: Clean, version: '1'}\npaths: {}\n"))
	var resp map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response is not JSON: %v", err)
	}
	if got := string(resp["diagnostics"]); got != "[]" {
		t.Errorf("diagnostics = %s, want []", got)
	}
}

func TestDetected_AgreesWithPreview(t *testing.T) {
	data, err := os.ReadFile("../../test/specs/mycloud.yaml")
	if err != nil {
		t.Fatalf("read spec: %v", err)
	}
	resp := Validate(data)
	importable := 0
	for _, r := range resp.IRPreview.Resources {
		if r.Importable {
			importable++
		}
	}
	if importable == 0 || resp.Detected.ImportableResources != importable {
		t.Errorf("importable_resources = %d, want %d (and more than 0)", resp.Detected.ImportableResources, importable)
	}

	resp = Validate([]byte(`openapi: 3.1.0
info: {title: Nullable, version: "1"}
paths: {}
components:
  schemas:
    Thing:
      type: object
      properties:
        note: {type: [string, "null"]}
        name: {type: string}
      additionalProperties: {type: [integer, "null"]}
`))
	if resp.Detected.NullableAttributes != 2 {
		t.Errorf("nullable_attributes = %d, want 2", resp.Detected.NullableAttributes)
	}
}

// Every entry point must suggest the same starter config.
func TestSuggestedConfig_MatchesStarterConfig(t *testing.T) {
	data, err := os.ReadFile("../../test/specs/mycloud.yaml")
	if err != nil {
		t.Fatalf("read spec: %v", err)
	}
	starter, _, _, err := pipeline.GenerateStarterConfig(t.Context(), pipeline.Source{Data: data}, pipeline.StarterOptions{})
	if err != nil {
		t.Fatalf("GenerateStarterConfig: %v", err)
	}
	// The pagination section is the one documented difference.
	suggested, err := config.LoadBytes([]byte(Validate(data).SuggestedConfig))
	if err != nil {
		t.Fatalf("the suggested config does not load: %v", err)
	}
	suggested.Pagination, starter.Pagination = nil, nil
	want, err := yaml.Marshal(starter)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	got, err := yaml.Marshal(suggested)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("suggested config:\n%s\nstarter config:\n%s", got, want)
	}
}
