// Package api implements the Eidos feature validation HTTP API.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime"
	"time"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/parser"
	"github.com/signalbreak-labs/eidos/pkg/pipeline"
)

// maxRequestBodySize limits how much data the validate endpoint will read from
// a single request. It is large enough for typical OpenAPI specs while guarding
// against accidental or malicious huge payloads.
const maxRequestBodySize = 10 * 1024 * 1024 // 10 MiB

// maxSchemaNodes bounds how far a request's schemas may expand (see
// transformer.SchemaOptions), also when its config asks for more. A request can
// come from anyone who reaches the server, so this is lower than the CLI
// default. It is still above what nearly every published spec needs, and costs
// a few hundred megabytes at most.
const maxSchemaNodes = 500_000

// maxPreviewSize bounds the serialized ir_preview. A larger one is left out of
// the response.
const maxPreviewSize = 32 * 1024 * 1024 // 32 MiB

// defaultTimeout bounds the processing of one request. It is shorter than the
// write timeout of the eidos server, so there is time left to send the error.
const defaultTimeout = 25 * time.Second

// DiagnosticJSON is a serializable view of a diagnostics.Diagnostic.
type DiagnosticJSON struct {
	Severity       string                      `json:"severity"`
	Summary        string                      `json:"summary"`
	Detail         string                      `json:"detail,omitempty"`
	Hint           string                      `json:"hint,omitempty"`
	SourceLocation *diagnostics.SourceLocation `json:"source_location,omitempty"`
}

// ValidateResponse is the structured JSON returned by POST /api/v1/validate.
type ValidateResponse struct {
	Valid           bool             `json:"valid"`
	Diagnostics     []DiagnosticJSON `json:"diagnostics"`
	Detected        DetectedSummary  `json:"detected"`
	IRPreview       *ir.ProviderIR   `json:"ir_preview,omitempty"`
	SuggestedConfig string           `json:"suggested_config,omitempty"`

	// MatchedResourceOverrides is for the MCP server; see
	// pipeline.BuildResult.
	MatchedResourceOverrides []bool `json:"-"`
}

// errorBody is the stable JSON shape returned for handler-level errors.
type errorBody struct {
	Error string `json:"error"`
	Code  string `json:"code,omitempty"`
}

// HandlerOptions configures NewValidateHandler. The zero value is usable.
type HandlerOptions struct {
	// Logger receives handler errors; nil uses slog.Default.
	Logger *slog.Logger
	// Timeout bounds the processing of one request, including the wait for a
	// free slot; zero uses 25 seconds.
	Timeout time.Duration
	// MaxConcurrent bounds how many requests are processed at once. Others wait
	// until their timeout. Zero uses the number of CPUs, since processing is
	// CPU-bound.
	MaxConcurrent int
}

// errUnreadableBody reports that a request body is empty or is neither JSON nor
// YAML, as opposed to a readable document that is not a valid spec.
var errUnreadableBody = errors.New("the request body cannot be parsed")

// NewValidateHandler returns a net/http HandlerFunc for POST /api/v1/validate.
//
// A document that can be read gets a 200 response, whether or not it is valid.
// An empty or unparseable body gets 400 with the same response shape. All other
// failures have the JSON error shape of WriteJSONError: 405, 413, 503 when the
// request takes too long, and 500.
func NewValidateHandler(opts HandlerOptions) http.HandlerFunc {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Timeout <= 0 {
		opts.Timeout = defaultTimeout
	}
	if opts.MaxConcurrent <= 0 {
		opts.MaxConcurrent = runtime.GOMAXPROCS(0)
	}
	slots := make(chan struct{}, opts.MaxConcurrent)

	fail := func(w http.ResponseWriter, status int, message string) {
		if err := WriteJSONError(w, status, message); err != nil {
			opts.Logger.Error("api: failed to write error response", slog.Int("status", status), slog.String("error", err.Error()))
		}
	}

	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			// Advertise the single allowed method so clients can self-correct.
			w.Header().Set("Allow", http.MethodPost)
			fail(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}

		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBodySize))
		if err != nil {
			// A body exceeding maxRequestBodySize surfaces as
			// *http.MaxBytesError; its text is not sent to clients.
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				fail(w, http.StatusRequestEntityTooLarge, "request body too large")
				return
			}
			fail(w, http.StatusBadRequest, "failed to read request body")
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), opts.Timeout)
		defer cancel()
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		case <-ctx.Done():
			fail(w, http.StatusServiceUnavailable, "the server is busy; try again later")
			return
		}

		resp, err := validateRequest(ctx, body, r.Header.Get("Content-Type"))
		if ctx.Err() != nil {
			// Nobody reads this if the client disconnected; it is for the
			// timeout.
			fail(w, http.StatusServiceUnavailable, "the spec took too long to process; use a smaller spec or the eidos CLI")
			return
		}
		status := http.StatusOK
		if err != nil {
			status = http.StatusBadRequest
		}
		data, err := marshalResponse(&resp)
		if err != nil {
			fail(w, http.StatusInternalServerError, fmt.Sprintf("failed to marshal response: %v", err))
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if _, err := w.Write(data); err != nil { //nolint:gosec // G705: the body is JSON sent as application/json, which browsers do not render as HTML
			opts.Logger.Error("api: failed to write response body", slog.String("error", err.Error()))
		}
	}
}

// marshalResponse serializes resp. It leaves out an ir_preview over
// maxPreviewSize and says so in the diagnostics. The preview is serialized on
// its own first, so the limit does not depend on the rest of the response.
func marshalResponse(resp *ValidateResponse) ([]byte, error) {
	if resp.IRPreview == nil {
		return json.Marshal(resp)
	}
	preview, err := json.Marshal(resp.IRPreview)
	if err != nil {
		return nil, err
	}
	// Reuse the serialized preview: encoding/json only validates and compacts
	// a json.RawMessage. The outer field hides the embedded one.
	out := struct {
		*ValidateResponse
		IRPreview json.RawMessage `json:"ir_preview,omitempty"`
	}{ValidateResponse: resp, IRPreview: preview}
	if len(preview) > maxPreviewSize {
		out.IRPreview = nil
		resp.Diagnostics = append(resp.Diagnostics, DiagnosticJSON{
			Severity: diagnostics.Warning.String(),
			Summary:  "ir_preview left out because it is too large",
			Detail:   fmt.Sprintf("The preview is %d bytes and the limit is %d. Use skip_operations or include_operations in the config to preview part of the spec, or the eidos CLI.", len(preview), maxPreviewSize),
		})
	}
	return json.Marshal(out)
}

// WriteJSONError writes a JSON error object with the given HTTP status and
// returns any error encountered while serializing or writing the response body.
// It is used for all handler-level errors so clients always receive
// application/json responses. It is exported so the CLI server middleware can
// reuse the same error shape when recovering from panics.
func WriteJSONError(w http.ResponseWriter, status int, message string) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	body, err := json.Marshal(errorBody{Error: message, Code: http.StatusText(status)})
	if err != nil {
		return fmt.Errorf("marshal error body: %w", err)
	}
	if _, err := w.Write(body); err != nil {
		return fmt.Errorf("write error body: %w", err)
	}
	return nil
}

// Validate runs the pipeline on a request body, as POST /api/v1/validate does.
// The body is a JSON or YAML spec with an optional top-level "config" string.
// All failures are reported in the diagnostics of the response.
func Validate(body []byte) ValidateResponse {
	return ValidateWithContentType(body, "")
}

// ValidateWithContentType is Validate with the Content-Type the body was sent
// with, which selects the JSON or YAML parser. Without it, flow-style YAML that
// starts with '{' or '[' is tried as JSON first.
func ValidateWithContentType(body []byte, contentType string) ValidateResponse {
	resp, _ := validateRequest(context.Background(), body, contentType) //nolint:errcheck // the diagnostics describe the same failure
	return resp
}

// ValidateSpec runs the pipeline on a spec and an already parsed config, which
// may be nil. Unlike Validate, it uses the spec exactly as it is and leaves
// limits to the caller's config. When src.Name is an existing local file,
// relative references resolve from its directory.
//
// Cancellation of ctx stops the pipeline and is reported as an error
// diagnostic.
func ValidateSpec(ctx context.Context, src pipeline.Source, cfg *config.Config) ValidateResponse {
	resp := ValidateResponse{Diagnostics: []DiagnosticJSON{}}
	root, err := src.Load()
	if err != nil {
		resp.addError("Failed to parse spec", err)
		return resp
	}
	resp.run(ctx, root, src.Name, cfg, 0)
	return resp
}

// validateRequest processes a request body. The error is errUnreadableBody when
// the body is not a document at all, and nil otherwise; the response describes
// every failure.
func validateRequest(ctx context.Context, body []byte, contentType string) (ValidateResponse, error) {
	// A nil slice would be serialized as null, and clients expect a list.
	resp := ValidateResponse{Diagnostics: []DiagnosticJSON{}}
	root, err := pipeline.LoadDocument(body, contentType)
	if err != nil {
		resp.addError("Failed to parse request body", err)
		return resp, errUnreadableBody
	}
	cfgYAML, root, configDiags := extractConfig(root)
	resp.Diagnostics = append(resp.Diagnostics, configDiags...)

	var cfg *config.Config
	if cfgYAML != "" {
		if cfg, err = config.LoadBytes([]byte(cfgYAML)); err != nil {
			resp.addError("Invalid generator.yaml config", err)
		}
	}
	resp.run(ctx, root, "", cfg, maxSchemaNodes)
	return resp, nil
}

// addError appends an error diagnostic.
func (r *ValidateResponse) addError(summary string, err error) {
	r.Diagnostics = append(r.Diagnostics, DiagnosticJSON{
		Severity: diagnostics.Error.String(),
		Summary:  summary,
		Detail:   err.Error(),
	})
}

// run converts, validates and builds a parsed spec, and fills in the response.
// Every stage that can take long stops when ctx is canceled. Valid is decided
// last, so it always agrees with the diagnostics.
func (r *ValidateResponse) run(ctx context.Context, root parser.Node, name string, cfg *config.Config, maxNodes int) {
	defer func() { r.Valid = !hasErrors(r.Diagnostics) }()
	if err := ctx.Err(); err != nil {
		r.addError("Request canceled", err)
		return
	}

	// cfg.Warnings is not part of the serialized config, so this is the only
	// place it is reported.
	if cfg != nil {
		for _, w := range cfg.Warnings {
			r.Diagnostics = append(r.Diagnostics, DiagnosticJSON{Severity: diagnostics.Warning.String(), Summary: w})
		}
	}

	version, versionDiags := parser.DetectVersion(root)
	r.Diagnostics = append(r.Diagnostics, toDiagnosticJSON(versionDiags)...)
	spec, specDiags, err := pipeline.ConvertForVersion(root, version)
	if err != nil {
		r.addError("Failed to convert OpenAPI document", err)
		return
	}
	if err := pipeline.EnableLocalReferences(spec, root, name, version); err != nil {
		r.addError("Failed to initialize local $ref resolution", err)
	}
	specDiags = append(specDiags, parser.Validate(root, spec, version)...)

	result, err := pipeline.BuildIR(ctx, spec, version, cfg, maxNodes)
	if err != nil {
		r.addError("Request canceled", err)
		return
	}
	preview := result.Provider
	r.IRPreview = preview
	r.MatchedResourceOverrides = result.MatchedResourceOverrides
	// Only now is it known which parts of the spec the provider depends on, and
	// so which of the errors found earlier matter.
	r.Diagnostics = append(r.Diagnostics, toDiagnosticJSON(spec.ScopeDiagnostics(specDiags))...)
	r.Diagnostics = append(r.Diagnostics, toDiagnosticJSON(spec.ScopeDiagnostics(result.Diagnostics))...)
	// The construct counts come from the IR (after overrides and
	// classification), so `detected` and `ir_preview` agree.
	r.Detected = buildDetectedSummary(spec, cfg, preview)
	suggested, err := suggestConfig(spec, preview)
	if err != nil {
		// The spec itself may be fine, so this does not make it invalid.
		r.Diagnostics = append(r.Diagnostics, DiagnosticJSON{
			Severity: diagnostics.Warning.String(),
			Summary:  "No generator.yaml could be suggested",
			Detail:   err.Error(),
		})
		return
	}
	r.SuggestedConfig = suggested
}

// extractConfig removes an optional top-level "config" string from the parsed
// OpenAPI AST and returns it along with any diagnostics. Removing the key
// prevents the validator from warning about an unsupported OpenAPI keyword and
// keeps source locations for the real document intact. If the "config" key is
// present but its value is not a string scalar, an Error diagnostic is
// emitted so the user knows their generator settings were ignored.
func extractConfig(root parser.Node) (string, parser.Node, []DiagnosticJSON) {
	var diags []DiagnosticJSON
	m, ok := root.(*parser.MapNode)
	if !ok {
		return "", root, diags
	}
	kept := make([]parser.MapEntry, 0, len(m.Entries))
	var cfg string
	for _, e := range m.Entries {
		if e.Key == nil {
			continue
		}
		key, ok := e.Key.Value.(string)
		if !ok {
			continue
		}
		if key == "config" {
			if s, ok := e.Value.(*parser.ScalarNode); ok {
				if v, ok2 := s.Value.(string); ok2 {
					cfg = v
					continue
				}
			}
			var got string
			switch e.Value.(type) {
			case *parser.MapNode:
				got = "mapping/object"
			case *parser.SequenceNode:
				got = "array"
			case *parser.ScalarNode:
				got = "non-string scalar"
			default:
				got = fmt.Sprintf("%T", e.Value)
			}
			sloc := e.Value.GetSourceLocation()
			diags = append(diags, DiagnosticJSON{
				Severity:       diagnostics.Error.String(),
				Summary:        "Invalid config field type",
				Detail:         fmt.Sprintf("top-level \"config\" must be a YAML/JSON string scalar; got %s", got),
				Hint:           "Provide the generator.yaml configuration as a single string scalar under the top-level \"config\" key.",
				SourceLocation: &sloc,
			})
			continue
		}
		kept = append(kept, e)
	}
	if len(kept) == len(m.Entries) {
		return "", root, diags
	}
	return cfg, &parser.MapNode{Entries: kept, SourceLocation: m.SourceLocation}, diags
}

func toDiagnosticJSON(ds diagnostics.Diagnostics) []DiagnosticJSON {
	out := make([]DiagnosticJSON, 0, len(ds))
	for _, d := range ds {
		out = append(out, DiagnosticJSON{
			Severity:       d.Severity.String(),
			Summary:        d.Summary,
			Detail:         d.Detail,
			SourceLocation: d.SourceLocation,
		})
	}
	return out
}

func hasErrors(diags []DiagnosticJSON) bool {
	for _, d := range diags {
		if d.Severity == diagnostics.Error.String() {
			return true
		}
	}
	return false
}
