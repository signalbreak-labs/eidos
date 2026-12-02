package client

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

// zeroBackoff makes retry tests instantaneous.
func zeroBackoff(int) time.Duration { return 0 }

// closeResp closes a response body, discarding the error so callers can use it
// in a defer without tripping errcheck. Shared across the package's test files.
func closeResp(r *http.Response) { _ = r.Body.Close() }

// failingReadCloser returns an error on Read to exercise error paths.
type failingReadCloser struct{ closed bool }

func (failingReadCloser) Read([]byte) (int, error) { return 0, errors.New("read boom") }
func (f *failingReadCloser) Close() error          { f.closed = true; return nil }

// trackingCloser records whether Close was called.
type trackingCloser struct {
	body    []byte
	closed  bool
	readErr error
}

func (t *trackingCloser) Read(p []byte) (int, error) {
	if t.readErr != nil {
		return 0, t.readErr
	}
	if len(t.body) == 0 {
		return 0, io.EOF
	}
	n := copy(p, t.body)
	t.body = t.body[n:]
	return n, nil
}

func (t *trackingCloser) Close() error { t.closed = true; return nil }

func TestNew_Defaults(t *testing.T) {
	c := New()
	if c == nil {
		t.Fatal("New() returned nil")
	}
	if c.BaseURL() != wantBaseURL {
		t.Fatalf("BaseURL() = %q, want %q", c.BaseURL(), wantBaseURL)
	}
}

func TestNew_WithOptions(t *testing.T) {
	hc := &http.Client{Timeout: 5 * time.Second}
	c := New(WithBaseURL("https://example.test/api"), WithUserAgent("test-agent"), WithHTTPClient(hc))
	if c.BaseURL() != "https://example.test/api" {
		t.Fatalf("BaseURL() = %q", c.BaseURL())
	}
	req, err := c.NewRequest(context.Background(), http.MethodGet, "/x", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if got := req.Header.Get("User-Agent"); got != "test-agent" {
		t.Fatalf("User-Agent = %q, want %q", got, "test-agent")
	}
}

func TestNewRequest_MethodPath(t *testing.T) {
	c := New(WithBaseURL("https://example.test"))
	req, err := c.NewRequest(context.Background(), http.MethodGet, "/things/1", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if req.Method != http.MethodGet {
		t.Fatalf("Method = %q", req.Method)
	}
	if req.URL.String() != "https://example.test/things/1" {
		t.Fatalf("URL = %q", req.URL.String())
	}
	if got := req.Header.Get("User-Agent"); got != wantUserAgent {
		t.Fatalf("User-Agent = %q, want %q", got, wantUserAgent)
	}
}

func TestNewRequest_RejectsDotSegmentTraversal(t *testing.T) {
	c := New(WithBaseURL("https://example.test/api"))
	// A path-param value of ".." would address another object, inside or
	// outside of the base path.
	for _, path := range []string{"/things/..", "/things/../..", "/things/../../admin", "/things/./x"} {
		if _, err := c.NewRequest(context.Background(), http.MethodGet, path, nil); err == nil {
			t.Errorf("NewRequest(%q) should fail", path)
		}
	}
}

func TestNewRequest_BaseURL(t *testing.T) {
	c := New(WithBaseURL("https://example.test/api/"))
	req, err := c.NewRequest(context.Background(), http.MethodGet, "/things", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if got := req.URL.String(); got != "https://example.test/api/things" {
		t.Errorf("URL = %q", got)
	}
	for _, baseURL := range []string{"", "/api", "example.test/api", "ftp://example.test", "https://", "https://user:hunter2@exa mple.test"} {
		_, err := New(WithBaseURL(baseURL)).NewRequest(context.Background(), http.MethodGet, "/things", nil)
		if err == nil {
			t.Errorf("NewRequest with base URL %q should fail", baseURL)
		} else if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("the error contains the password: %v", err)
		}
	}
}

func TestNewRequest_AcceptsPathWithinBase(t *testing.T) {
	c := New(WithBaseURL("https://example.test/api"))
	req, err := c.NewRequest(context.Background(), http.MethodGet, "/things/1", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if req.URL.String() != "https://example.test/api/things/1" {
		t.Fatalf("URL = %q", req.URL.String())
	}
	// A sibling prefix is joined under the base path, not treated as a
	// replacement, so it stays within the base path.
	req, err = c.NewRequest(context.Background(), http.MethodGet, "/apix/1", nil)
	if err != nil {
		t.Fatalf("NewRequest with a sibling prefix: %v", err)
	}
	if req.URL.String() != "https://example.test/api/apix/1" {
		t.Fatalf("URL = %q", req.URL.String())
	}
}

func TestNewRequest_WithBody(t *testing.T) {
	c := New(WithBaseURL("https://example.test"))
	body := bytes.NewReader([]byte("payload"))
	req, err := c.NewRequest(context.Background(), http.MethodPost, "/things", body)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if req.Method != http.MethodPost {
		t.Fatalf("Method = %q", req.Method)
	}
	got, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if string(got) != "payload" {
		t.Fatalf("body = %q", got)
	}
}

func TestNewRequest_Interceptors(t *testing.T) {
	c := New(
		WithBaseURL("https://example.test"),
		WithInterceptors(func(r *http.Request) error {
			r.Header.Set("X-Custom", "yes")
			return nil
		}),
	)
	req, err := c.NewRequest(context.Background(), http.MethodGet, "/x", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if got := req.Header.Get("X-Custom"); got != "yes" {
		t.Fatalf("X-Custom = %q", got)
	}
}

func TestNewRequest_InterceptorsError(t *testing.T) {
	c := New(
		WithBaseURL("https://example.test"),
		WithInterceptors(func(*http.Request) error { return errors.New("nope") }),
	)
	if _, err := c.NewRequest(context.Background(), http.MethodGet, "/x", nil); err == nil {
		t.Fatal("expected interceptor error, got nil")
	}
}

func TestNewRequest_SchemeInterceptors(t *testing.T) {
	called := map[string]bool{}
	mk := func(name string) RequestInterceptor {
		return func(r *http.Request) error {
			called[name] = true
			r.Header.Set("X-Scheme", name)
			return nil
		}
	}
	c := New(
		WithBaseURL("https://example.test"),
		WithSchemeInterceptor("bearer", mk("bearer")),
		WithSchemeInterceptor("apiKey", mk("apiKey")),
	)

	// Default: every configured scheme interceptor applies (global security).
	req, err := c.NewRequest(context.Background(), http.MethodGet, "/x", nil)
	if err != nil {
		t.Fatalf("NewRequest default: %v", err)
	}
	if !called["bearer"] || !called["apiKey"] {
		t.Fatalf("expected both scheme interceptors, got %v", called)
	}
	if got := req.Header.Get("X-Scheme"); got != "apiKey" {
		t.Fatalf("last scheme header = %q, want apiKey (registration order)", got)
	}

	// WithSchemes restricts to the named scheme (per-operation AND resolution).
	called = map[string]bool{}
	if _, err := c.NewRequest(context.Background(), http.MethodGet, "/x", nil, WithSchemes("bearer")); err != nil {
		t.Fatalf("NewRequest WithSchemes: %v", err)
	}
	if !called["bearer"] || called["apiKey"] {
		t.Fatalf("expected only bearer, got %v", called)
	}

	// Empty WithSchemes marks the operation unauthenticated.
	called = map[string]bool{}
	if _, err := c.NewRequest(context.Background(), http.MethodGet, "/x", nil, WithSchemes()); err != nil {
		t.Fatalf("NewRequest unauthenticated: %v", err)
	}
	if len(called) != 0 {
		t.Fatalf("expected no scheme interceptors for unauthenticated op, got %v", called)
	}
}

func TestNewRequest_SecurityAlternatives(t *testing.T) {
	called := map[string]bool{}
	mk := func(name string) RequestInterceptor {
		return func(*http.Request) error {
			called[name] = true
			return nil
		}
	}
	c := New(
		WithBaseURL("https://example.test"),
		WithSchemeInterceptor("bearer", mk("bearer")),
		WithSchemeInterceptor("apiKey", mk("apiKey")),
	)
	run := func(opts ...RequestOption) map[string]bool {
		t.Helper()
		called = map[string]bool{}
		if _, err := c.NewRequest(context.Background(), http.MethodGet, "/x", nil, opts...); err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		return called
	}

	// OR: the first fully configured alternative applies, and only it.
	if got := run(WithSecurityAlternatives([]string{"bearer"}, []string{"apiKey"})); !got["bearer"] || got["apiKey"] {
		t.Fatalf("want only bearer, got %v", got)
	}
	// An alternative naming an unconfigured scheme is skipped.
	if got := run(WithSecurityAlternatives([]string{"bearer", "oauth"}, []string{"apiKey"})); got["bearer"] || !got["apiKey"] {
		t.Fatalf("want only apiKey, got %v", got)
	}
	// An empty alternative (anonymous allowed) is used only when nothing else is configured.
	if got := run(WithSecurityAlternatives([]string{}, []string{"apiKey"})); !got["apiKey"] {
		t.Fatalf("want apiKey preferred over anonymous, got %v", got)
	}
	if got := run(WithSecurityAlternatives([]string{"oauth"}, []string{})); len(got) != 0 {
		t.Fatalf("want anonymous, got %v", got)
	}
	// Nothing satisfied: the first alternative's configured schemes apply.
	if got := run(WithSecurityAlternatives([]string{"bearer", "oauth"}, []string{"other"})); !got["bearer"] || got["apiKey"] {
		t.Fatalf("want first alternative's bearer, got %v", got)
	}

	// The global default resolves the same way for requests without a selection.
	d := New(
		WithBaseURL("https://example.test"),
		WithSchemeInterceptor("bearer", mk("bearer")),
		WithSchemeInterceptor("apiKey", mk("apiKey")),
		WithDefaultSecurity([]string{"apiKey"}, []string{"bearer"}),
	)
	called = map[string]bool{}
	if _, err := d.NewRequest(context.Background(), http.MethodGet, "/x", nil); err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if !called["apiKey"] || called["bearer"] {
		t.Fatalf("default security: want only apiKey, got %v", called)
	}
}

func TestNewRequest_UnknownSchemeNoOp(t *testing.T) {
	c := New(
		WithBaseURL("https://example.test"),
		WithSchemeInterceptor("bearer", func(*http.Request) error { return nil }),
	)
	// A WithSchemes naming a scheme that was never registered applies nothing
	// (no error, no interceptor).
	req, err := c.NewRequest(context.Background(), http.MethodGet, "/x", nil, WithSchemes("missing"))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if req.Header.Get("X-Scheme") != "" {
		t.Fatalf("expected no scheme header, got %q", req.Header.Get("X-Scheme"))
	}
}

func TestDo_Success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(srv.Close)
	c := New(WithBaseURL(srv.URL), WithRetry(0, DefaultRetryPolicy, zeroBackoff))
	req, err := c.NewRequest(context.Background(), http.MethodGet, "/", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer closeResp(resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("StatusCode = %d", resp.StatusCode)
	}
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if string(got) != "ok" {
		t.Fatalf("body = %q", got)
	}
}

func TestDo_TransportError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.Close() // closed server -> connection refused
	c := New(WithBaseURL(srv.URL), WithRetry(0, DefaultRetryPolicy, zeroBackoff))
	req, err := c.NewRequest(context.Background(), http.MethodGet, "/", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if _, err := c.Do(req); err == nil {
		t.Fatal("expected transport error, got nil")
	}
}

func TestDo_NonSuccessReturnsResponse(t *testing.T) {
	// Do does not turn 4xx/5xx into errors; constructs own non-success handling
	// via NewAPIError. maxRetries=0 so 404 is not retried.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("nope"))
	}))
	t.Cleanup(srv.Close)
	c := New(WithBaseURL(srv.URL), WithRetry(0, DefaultRetryPolicy, zeroBackoff))
	req, err := c.NewRequest(context.Background(), http.MethodGet, "/", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("Do returned error on 404: %v", err)
	}
	defer closeResp(resp)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("StatusCode = %d, want 404", resp.StatusCode)
	}
}

func TestDo_RetryThenSuccess(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(http.StatusBadGateway) // retryable 5xx
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(srv.Close)
	c := New(WithBaseURL(srv.URL), WithRetry(2, DefaultRetryPolicy, zeroBackoff))
	req, err := c.NewRequest(context.Background(), http.MethodGet, "/", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer closeResp(resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("StatusCode = %d, want 200 after retry", resp.StatusCode)
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}
}

func TestDo_RetryExhaustedReturnsLastResponse(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusInternalServerError) // always retryable
	}))
	t.Cleanup(srv.Close)
	c := New(WithBaseURL(srv.URL), WithRetry(1, DefaultRetryPolicy, zeroBackoff))
	req, err := c.NewRequest(context.Background(), http.MethodGet, "/", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer closeResp(resp)
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("StatusCode = %d, want 500", resp.StatusCode)
	}
	if calls != 2 { // initial + 1 retry
		t.Fatalf("calls = %d, want 2", calls)
	}
}

func TestDo_NoRetryPolicyDirect(t *testing.T) {
	// A nil retry policy bypasses DoWithRetry entirely.
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	c := New(WithBaseURL(srv.URL), WithRetry(5, nil, zeroBackoff))
	req, err := c.NewRequest(context.Background(), http.MethodGet, "/", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer closeResp(resp)
	if calls != 1 {
		t.Fatalf("calls = %d, want 1 (no retry with nil policy)", calls)
	}
}

func TestDo_RetryResendsBody(t *testing.T) {
	// A retried request with a body must resend the full body on each attempt.
	var lastBody string
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		b, _ := io.ReadAll(r.Body)
		lastBody = string(b)
		if calls == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	c := New(WithBaseURL(srv.URL), WithRetry(2, DefaultRetryPolicy, zeroBackoff))
	// io.MultiReader hides the reader's type, so the request has no GetBody.
	req, err := c.NewRequest(context.Background(), http.MethodPut, "/", io.MultiReader(strings.NewReader("payload")))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer closeResp(resp)
	if calls != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}
	if lastBody != "payload" {
		t.Fatalf("retry body = %q, want %q", lastBody, "payload")
	}
}

// TestDo_PostIsNotRepeated verifies that a POST that may have created an object
// is not sent again.
func TestDo_PostIsNotRepeated(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(srv.Close)
	c := New(WithBaseURL(srv.URL), WithRetry(3, DefaultRetryPolicy, zeroBackoff))
	req, err := c.NewRequest(context.Background(), http.MethodPost, "/", strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer closeResp(resp)
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
}

func TestDo_LimitsResponseSize(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("0123456789"))
	}))
	t.Cleanup(srv.Close)
	for limit, wantErr := range map[int64]bool{9: true, 10: false, 0: false} {
		c := New(WithBaseURL(srv.URL), WithMaxResponseBytes(limit))
		req, err := c.NewRequest(context.Background(), http.MethodGet, "/", nil)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatalf("Do: %v", err)
		}
		if _, err := io.ReadAll(resp.Body); (err != nil) != wantErr {
			t.Errorf("limit %d: read error = %v, want an error = %v", limit, err, wantErr)
		}
		closeResp(resp)
	}
}

func TestDo_ErrorHidesSecrets(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.Close()
	baseURL := strings.Replace(srv.URL, "http://", "http://user:hunter2@", 1)
	c := New(WithBaseURL(baseURL), WithRetry(0, DefaultRetryPolicy, zeroBackoff), WithInterceptors(func(r *http.Request) error {
		r.URL.RawQuery = "api_key=sw0rdfish"
		return nil
	}))
	req, err := c.NewRequest(context.Background(), http.MethodGet, "/things/1", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if _, err = c.Do(req); err == nil {
		t.Fatal("expected an error")
	}
	if text := err.Error(); strings.Contains(text, "hunter2") || strings.Contains(text, "sw0rdfish") || !strings.Contains(text, "/things/1") {
		t.Errorf("error = %q, want the path but no secrets", text)
	}
}

func TestDo_CrossOriginRedirect(t *testing.T) {
	var got http.Header
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.Header }))
	t.Cleanup(other.Close)
	srv := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	t.Cleanup(srv.Close)
	c := New(WithBaseURL(srv.URL), WithInterceptors(func(r *http.Request) error {
		r.Header.Set("Authorization", "Bearer secret")
		r.Header.Set("X-Custom-Key", "secret")
		r.URL.RawQuery = "api_key=secret"
		return nil
	}))

	req, err := c.NewRequest(context.Background(), http.MethodGet, "/", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	closeResp(resp)
	for name, values := range got {
		if strings.Contains(strings.Join(values, " "), "secret") {
			t.Errorf("%s was sent to another origin", name)
		}
	}

	got = nil
	req, err = c.NewRequest(context.Background(), http.MethodPost, "/", strings.NewReader("secret"))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if resp, err := c.Do(req); err == nil {
		closeResp(resp)
		t.Error("a redirect that sends the body to another origin should fail")
	}
	if got != nil {
		t.Error("the body was sent to another origin")
	}
}

func TestNewAPIError_ValidJSON(t *testing.T) {
	resp := &http.Response{
		StatusCode: http.StatusBadRequest,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader([]byte("{\"message\":\"bad input\"}"))),
	}
	apiErr, err := NewAPIError(resp)
	if err != nil {
		t.Fatalf("NewAPIError: %v", err)
	}
	if apiErr.StatusCode != http.StatusBadRequest {
		t.Fatalf("StatusCode = %d", apiErr.StatusCode)
	}
	if !strings.Contains(apiErr.Error(), "bad input") {
		t.Fatalf("Error() = %q, want it to contain body", apiErr.Error())
	}
	if !strings.Contains(apiErr.Error(), "status=400") {
		t.Fatalf("Error() = %q, want status=400", apiErr.Error())
	}
}

func TestNewAPIError_ClosesBody(t *testing.T) {
	body := &trackingCloser{body: []byte("x")}
	resp := &http.Response{StatusCode: http.StatusNotFound, Body: body}
	if _, err := NewAPIError(resp); err != nil {
		t.Fatalf("NewAPIError: %v", err)
	}
	if !body.closed {
		t.Fatal("response body was not closed")
	}
}

func TestNewAPIError_ReadError(t *testing.T) {
	resp := &http.Response{
		StatusCode: http.StatusNotFound,
		Body:       &failingReadCloser{},
	}
	if _, err := NewAPIError(resp); err == nil {
		t.Fatal("expected read error, got nil")
	}
}

func TestNewAPIError_TruncatesDisplay(t *testing.T) {
	big := strings.Repeat("x", maxAPIErrorDisplayBytes+50)
	resp := &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(bytes.NewReader([]byte(big)))}
	apiErr, err := NewAPIError(resp)
	if err != nil {
		t.Fatalf("NewAPIError: %v", err)
	}
	if !strings.Contains(apiErr.Error(), "[truncated]") {
		t.Fatalf("Error() should truncate display, got len=%d", len(apiErr.Error()))
	}
}

func TestNewAPIError_BodyTruncatedOverLimit(t *testing.T) {
	// Bodies larger than maxAPIErrorBodyBytes are capped and tagged with a
	// truncation marker so enormous payloads are not retained in full.
	big := strings.Repeat("x", maxAPIErrorBodyBytes+100)
	resp := &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(bytes.NewReader([]byte(big)))}
	apiErr, err := NewAPIError(resp)
	if err != nil {
		t.Fatalf("NewAPIError: %v", err)
	}
	wantLen := maxAPIErrorBodyBytes + len("\n... truncated ...")
	if len(apiErr.Body) != wantLen {
		t.Fatalf("len(Body) = %d, want %d", len(apiErr.Body), wantLen)
	}
	if !strings.HasSuffix(string(apiErr.Body), "\n... truncated ...") {
		t.Fatalf("Body missing truncation marker, suffix=%q", string(apiErr.Body)[maxAPIErrorBodyBytes-10:])
	}
}

func TestNewAPIError_BodyAtLimitNotTruncated(t *testing.T) {
	// A body exactly at the cap is stored in full without a truncation marker.
	body := strings.Repeat("x", maxAPIErrorBodyBytes)
	resp := &http.Response{StatusCode: http.StatusBadRequest, Body: io.NopCloser(bytes.NewReader([]byte(body)))}
	apiErr, err := NewAPIError(resp)
	if err != nil {
		t.Fatalf("NewAPIError: %v", err)
	}
	if len(apiErr.Body) != maxAPIErrorBodyBytes {
		t.Fatalf("len(Body) = %d, want %d", len(apiErr.Body), maxAPIErrorBodyBytes)
	}
	if strings.HasSuffix(string(apiErr.Body), "\n... truncated ...") {
		t.Fatalf("body at limit should not be truncated")
	}
}

func TestIsNotFound(t *testing.T) {
	if !IsNotFound(&APIError{StatusCode: http.StatusNotFound}) {
		t.Error("404 APIError should be not-found")
	}
	if IsNotFound(&APIError{StatusCode: http.StatusInternalServerError}) {
		t.Error("500 APIError should not be not-found")
	}
	if IsNotFound(errors.New("plain")) {
		t.Error("non-APIError should not be not-found")
	}
}

func TestExtractLinkHeader(t *testing.T) {
	header := "<https://example.test/page2>; rel=\"next\", <https://example.test/page1>; rel=\"prev\""
	if got := ExtractLinkHeader(header, "next"); got != "https://example.test/page2" {
		t.Fatalf("next = %q", got)
	}
	if got := ExtractLinkHeader(header, "prev"); got != "https://example.test/page1" {
		t.Fatalf("prev = %q", got)
	}
	if got := ExtractLinkHeader(header, "missing"); got != "" {
		t.Fatalf("missing = %q, want empty", got)
	}
	if got := ExtractLinkHeader("", "next"); got != "" {
		t.Fatalf("empty header = %q, want empty", got)
	}
}

// listAll reads every page that handler serves at /things.
func listAll(t *testing.T, params url.Values, pagination Pagination, handler http.HandlerFunc) ([]string, error) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c := New(WithBaseURL(srv.URL), WithRetry(0, DefaultRetryPolicy, zeroBackoff))
	pages, err := c.ListAllPages(context.Background(), params, func(ctx context.Context) (*http.Request, error) {
		return c.NewRequest(ctx, http.MethodGet, "/things", nil)
	}, pagination)
	var out []string
	for _, page := range pages {
		out = append(out, string(page))
	}
	return out, err
}

func TestListAllPages_SinglePage(t *testing.T) {
	var queries []string
	pages, err := listAll(t, url.Values{"q": {"x"}}, Pagination{}, func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		_, _ = w.Write([]byte("[1]"))
	})
	if err != nil {
		t.Fatalf("ListAllPages: %v", err)
	}
	if got := strings.Join(pages, " "); got != "[1]" {
		t.Errorf("pages = %s, want [1]", got)
	}
	if got := strings.Join(queries, " "); got != "q=x" {
		t.Errorf("queries = %s, want q=x", got)
	}
}

func TestListAllPages_Offset(t *testing.T) {
	tests := []struct {
		name       string
		params     url.Values
		pagination Pagination
		total      string
		want       string
	}{
		{"pages", nil, Pagination{PageParam: "page", PageStart: 1}, "", "page=1 page=2 page=3"},
		{"later page", url.Values{"page": {"2"}}, Pagination{PageParam: "page", PageStart: 1}, "", "page=2 page=3"},
		{"items", nil, Pagination{PageParam: "skip", CountItems: true}, "", "skip=0 skip=2 skip=3"},
		{"page size", nil, Pagination{PageParam: "page", PageStart: 1, PerPageParam: "size", PageSize: 2}, "", "page=1&size=2 page=2&size=2 page=3&size=2"},
		{"total", nil, Pagination{PageParam: "page", PageStart: 1, TotalCountHeader: "X-Total"}, "3", "page=1 page=2"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.pagination.Style = PaginationStyleOffset
			var queries []string
			_, err := listAll(t, tc.params, tc.pagination, func(w http.ResponseWriter, r *http.Request) {
				queries = append(queries, r.URL.RawQuery)
				w.Header().Set("X-Total", tc.total)
				body := "[]"
				switch r.URL.Query().Get(tc.pagination.PageParam) {
				case strconv.Itoa(tc.pagination.PageStart):
					body = "[1,2]"
				case "2":
					body = "[3]"
				}
				_, _ = w.Write([]byte(body))
			})
			if err != nil {
				t.Fatalf("ListAllPages: %v", err)
			}
			if got := strings.Join(queries, " "); got != tc.want {
				t.Errorf("queries = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestListAllPages_IgnoredPageParam(t *testing.T) {
	handler := func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("[1]")) }
	pagination := Pagination{Style: PaginationStyleOffset, PageParam: "page", PageStart: 1}
	if _, err := listAll(t, nil, pagination, handler); err == nil {
		t.Error("expected an error when the API ignores a declared page parameter")
	}
	pagination.PageParamGuessed = true
	pages, err := listAll(t, nil, pagination, handler)
	if err != nil {
		t.Fatalf("ListAllPages: %v", err)
	}
	if len(pages) != 1 {
		t.Errorf("pages = %v, want the items once", pages)
	}
}

func TestListAllPages_Cursor(t *testing.T) {
	var queries []string
	_, err := listAll(t, nil, Pagination{Style: PaginationStyleCursor, CursorField: "meta.next", CursorParam: "after"}, func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		next := map[string]string{"": "\"a b\"", "a b": "7"}[r.URL.Query().Get("after")]
		if next == "" {
			next = "null"
		}
		_, _ = w.Write([]byte("{\"meta\":{\"next\":" + next + "}}"))
	})
	if err != nil {
		t.Fatalf("ListAllPages: %v", err)
	}
	if got := strings.Join(queries, " "); got != " after=a+b after=7" {
		t.Errorf("queries = %q", got)
	}
	if _, err := listAll(t, nil, Pagination{Style: PaginationStyleCursor, CursorField: "next", CursorParam: "after"}, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("[1]"))
	}); err == nil {
		t.Error("expected an error for a page that cannot have a cursor")
	}
}

func TestListAllPages_LinkHeader(t *testing.T) {
	var queries []string
	_, err := listAll(t, nil, Pagination{Style: PaginationStyleLinkHeader, NextLinkRel: "next"}, func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		if r.URL.RawQuery == "" {
			w.Header().Set("Link", "</things?cursor=b%2Fc&flag>; rel=\"next\"")
		}
		_, _ = w.Write([]byte("[1]"))
	})
	if err != nil {
		t.Fatalf("ListAllPages: %v", err)
	}
	if got := strings.Join(queries, " "); got != " cursor=b%2Fc&flag" {
		t.Errorf("queries = %q", got)
	}
}

// TestListAllPages_OtherOrigin verifies that a next page elsewhere is refused
// rather than requested with the API's credentials.
func TestListAllPages_OtherOrigin(t *testing.T) {
	contacted := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { contacted = true }))
	t.Cleanup(other.Close)
	_, err := listAll(t, nil, Pagination{Style: PaginationStyleLinkHeader, NextLinkRel: "next"}, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Link", "<"+other.URL+"/things?page=2>; rel=\"next\"")
		_, _ = w.Write([]byte("[1]"))
	})
	if err == nil {
		t.Error("expected an error")
	}
	if contacted {
		t.Error("the other origin was contacted")
	}
}

// TestListAllPages_ErrorStatus verifies that an error response is not a page:
// it is returned as an *APIError with the server's error body.
func TestListAllPages_ErrorStatus(t *testing.T) {
	pages, err := listAll(t, nil, Pagination{}, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("{\"code\":\"0x800f0012\"}"))
	})
	if pages != nil {
		t.Errorf("pages = %v, want nil", pages)
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error is %T, want *APIError", err)
	}
	if apiErr.StatusCode != http.StatusBadRequest || !bytes.Contains(apiErr.Body, []byte("0x800f0012")) {
		t.Errorf("error = %v, want the status and the server's payload", apiErr)
	}
}

// TestListAllPages_Endless verifies that a server which never stops returning a
// next page is bounded.
func TestListAllPages_Endless(t *testing.T) {
	calls := 0
	_, err := listAll(t, nil, Pagination{Style: PaginationStyleCursor, CursorField: "next", CursorParam: "after"}, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		_, _ = w.Write([]byte("{\"next\":" + strconv.Itoa(calls) + "}"))
	})
	if err == nil {
		t.Fatal("expected an error")
	}
	if calls != maxPages {
		t.Errorf("calls = %d, want %d", calls, maxPages)
	}
}

func TestDefaultRetryPolicy(t *testing.T) {
	dialError := &net.OpError{Op: "dial", Err: errors.New("refused")}
	withRetryAfter := http.Header{"Retry-After": {"1"}}
	tests := []struct {
		name string
		resp *http.Response
		err  error
		get  bool
		post bool
	}{
		{"200", &http.Response{StatusCode: 200}, nil, false, false},
		{"404", &http.Response{StatusCode: 404}, nil, false, false},
		{"500", &http.Response{StatusCode: 500}, nil, true, false},
		{"501", &http.Response{StatusCode: 501}, nil, false, false},
		{"502 with Retry-After", &http.Response{StatusCode: 502, Header: withRetryAfter}, nil, true, false},
		{"503", &http.Response{StatusCode: 503}, nil, true, false},
		{"503 with Retry-After", &http.Response{StatusCode: 503, Header: withRetryAfter}, nil, true, true},
		{"429", &http.Response{StatusCode: 429}, nil, true, false},
		{"429 with Retry-After", &http.Response{StatusCode: 429, Header: withRetryAfter}, nil, true, true},
		{"not connected", nil, dialError, true, true},
		{"connection lost", nil, io.ErrUnexpectedEOF, true, false},
		{"bad certificate", nil, x509.UnknownAuthorityError{}, false, false},
		{"canceled", nil, context.Canceled, false, false},
		{"deadline", nil, context.DeadlineExceeded, false, false},
		{"nothing", nil, nil, false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := DefaultRetryPolicy(&http.Request{Method: http.MethodGet}, tc.resp, tc.err); got != tc.get {
				t.Errorf("GET: retry = %v, want %v", got, tc.get)
			}
			if got := DefaultRetryPolicy(&http.Request{Method: http.MethodPost}, tc.resp, tc.err); got != tc.post {
				t.Errorf("POST: retry = %v, want %v", got, tc.post)
			}
			keyed := &http.Request{Method: http.MethodPost, Header: http.Header{"Idempotency-Key": {"k"}}}
			if got := DefaultRetryPolicy(keyed, tc.resp, tc.err); got != tc.get {
				t.Errorf("POST with an Idempotency-Key: retry = %v, want %v", got, tc.get)
			}
		})
	}
}

func TestDefaultBackoff_Bounded(t *testing.T) {
	for attempt := 0; attempt <= 100; attempt++ {
		if d := DefaultBackoff(attempt); d < minRetryWait || d > maxRetryWait {
			t.Fatalf("attempt %d: backoff %s is not between %s and %s", attempt, d, minRetryWait, maxRetryWait)
		}
	}
}

func TestRetryAfter(t *testing.T) {
	for value, want := range map[string]time.Duration{
		"":                              0,
		"7":                             7 * time.Second,
		"-7":                            0,
		"soon":                          0,
		"Mon, 02 Jan 2006 15:04:05 GMT": 0,
	} {
		if got := retryAfter(&http.Response{Header: http.Header{"Retry-After": {value}}}); got != want {
			t.Errorf("Retry-After %q: wait %s, want %s", value, got, want)
		}
	}
	at := time.Now().Add(time.Hour).UTC().Format(http.TimeFormat)
	if got := retryAfter(&http.Response{Header: http.Header{"Retry-After": {at}}}); got < 59*time.Minute || got > time.Hour {
		t.Errorf("Retry-After %q: wait %s, want about an hour", at, got)
	}
}

// retryRequest returns a request whose context is ctx.
func retryRequest(ctx context.Context, t *testing.T) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.test", nil)
	if err != nil {
		t.Fatal(err)
	}
	return req
}

func TestDoWithRetry_StopsOnSuccess(t *testing.T) {
	var calls int
	do := func() (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(nil))}, nil
	}
	resp, err := DoWithRetry(retryRequest(context.Background(), t), do, 3, DefaultRetryPolicy, zeroBackoff)
	if err != nil {
		t.Fatalf("DoWithRetry: %v", err)
	}
	defer closeResp(resp)
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
}

// TestDoWithRetry_LongWait verifies that a wait that cannot or should not be
// made returns the response instead.
func TestDoWithRetry_LongWait(t *testing.T) {
	short, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	tests := []struct {
		name       string
		ctx        context.Context
		retryAfter time.Duration
	}{
		{"after the deadline", short, maxRetryAfter},
		{"too long", context.Background(), maxRetryAfter + time.Second},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			resp, err := DoWithRetry(retryRequest(tc.ctx, t), func() (*http.Response, error) {
				calls++
				header := http.Header{"Retry-After": {strconv.Itoa(int(tc.retryAfter.Seconds()))}}
				return &http.Response{StatusCode: 503, Header: header, Body: io.NopCloser(bytes.NewReader(nil))}, nil
			}, 3, DefaultRetryPolicy, zeroBackoff)
			if err != nil {
				t.Fatalf("DoWithRetry: %v", err)
			}
			defer closeResp(resp)
			if resp.StatusCode != 503 || calls != 1 {
				t.Errorf("status = %d after %d calls, want 503 after 1", resp.StatusCode, calls)
			}
		})
	}
}

func TestDoWithRetry_ContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	do := func() (*http.Response, error) {
		return &http.Response{StatusCode: 500, Body: io.NopCloser(bytes.NewReader(nil))}, nil
	}
	// A small non-zero backoff makes the select deterministic: the already-closed
	// ctx.Done() is immediately ready while the timer is not.
	slowBackoff := func(int) time.Duration { return 10 * time.Millisecond }
	if _, err := DoWithRetry(retryRequest(ctx, t), do, 3, DefaultRetryPolicy, slowBackoff); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

// What New should use without options.
const (
	wantBaseURL   = "https://api.mycloud.example/v1"
	wantUserAgent = "eidos-generated-client"
)
