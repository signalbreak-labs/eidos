package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// RequestInterceptor can inspect or modify an outgoing request before it is sent.
type RequestInterceptor func(*http.Request) error

// Client wraps net/http with a configured base URL, user agent, request interceptors,
// optional retry policy, and optional trace logging.
//
// Interceptors come in two flavors. Flat interceptors added via WithInterceptors
// apply to every request unconditionally. Scheme interceptors added via
// WithSchemeInterceptor are keyed by OpenAPI security scheme name and apply
// selectively: by default every configured scheme interceptor applies
// (inheriting the global security requirement), but a per-operation
// client.WithSchemes(...) request option restricts the applied set to the named
// schemes so an operation declaring a single security requirement authenticates
// with exactly that requirement's schemes (AND resolution). schemeOrder
// preserves registration order so interceptor application is deterministic.
type Client struct {
	httpClient         *http.Client
	baseURL            string
	userAgent          string
	interceptors       []RequestInterceptor
	schemeInterceptors map[string]RequestInterceptor
	schemeOrder        []string
	defaultSecurity    [][]string
	retryPolicy        RetryPolicy
	maxRetries         int
	backoff            BackoffFunc
	maxResponseBytes   int64
	logging            LoggingConfig
	trace              func(context.Context, RequestTrace)
	tlsSkipVerify      bool
}

// ClientOption configures a Client.
type ClientOption func(*Client)

// WithHTTPClient sets the underlying *http.Client.
func WithHTTPClient(httpClient *http.Client) ClientOption {
	return func(c *Client) { c.httpClient = httpClient }
}

// WithBaseURL sets the base URL used for all relative request paths.
func WithBaseURL(baseURL string) ClientOption {
	return func(c *Client) { c.baseURL = baseURL }
}

// WithUserAgent sets the User-Agent header.
func WithUserAgent(userAgent string) ClientOption {
	return func(c *Client) { c.userAgent = userAgent }
}

// WithInterceptors appends flat request interceptors applied to every request.
func WithInterceptors(interceptors ...RequestInterceptor) ClientOption {
	return func(c *Client) { c.interceptors = append(c.interceptors, interceptors...) }
}

// WithSchemeInterceptor registers a request interceptor keyed by OpenAPI
// security scheme name. The scheme name is the key the generated CRUD body
// passes to WithSchemes for per-operation security (AND resolution): an
// operation declaring a single security requirement passes WithSchemes with
// that requirement's scheme names, so only those interceptors apply. Re-registering
// a name replaces its interceptor without duplicating the registration-order
// entry, keeping application deterministic.
func WithSchemeInterceptor(name string, interceptor RequestInterceptor) ClientOption {
	return func(c *Client) {
		if c.schemeInterceptors == nil {
			c.schemeInterceptors = make(map[string]RequestInterceptor)
		}
		if _, exists := c.schemeInterceptors[name]; !exists {
			c.schemeOrder = append(c.schemeOrder, name)
		}
		c.schemeInterceptors[name] = interceptor
	}
}

// RequestOption configures a single request built by NewRequest.
type RequestOption func(*requestOptions)

// requestOptions carries per-request options resolved by NewRequest.
type requestOptions struct {
	// schemes is the named set of security scheme interceptors to apply. When
	// schemesSet is false every configured scheme interceptor applies
	// (inheriting the global security requirement). When schemesSet is true
	// only the named scheme interceptors apply; an empty set marks the
	// operation as unauthenticated and applies no scheme interceptors.
	schemes    []string
	schemesSet bool
	// alternatives is the operation's list of OR'd security requirements,
	// each the AND'd scheme names of one requirement (see
	// WithSecurityAlternatives).
	alternatives    [][]string
	alternativesSet bool
}

// WithSchemes restricts the request to the named security scheme interceptors
// (per-operation AND resolution). Pass no names to mark the operation
// unauthenticated. When no WithSchemes option is passed the request inherits
// the global default and applies every configured scheme interceptor.
func WithSchemes(names ...string) RequestOption {
	return func(ro *requestOptions) {
		ro.schemes = names
		ro.schemesSet = true
	}
}

// WithSecurityAlternatives selects the request's security from OR'd
// alternatives: OpenAPI lists an operation's security requirements as
// alternatives (any one suffices), each requirement naming the schemes that
// must all be applied together. The first alternative whose schemes are all
// configured is applied — and only its schemes. An empty alternative allows
// unauthenticated access and is used only when no other alternative is
// configured. When none is satisfied the configured schemes of the first
// alternative are applied, so the API reports the missing credential.
func WithSecurityAlternatives(alternatives ...[]string) RequestOption {
	return func(ro *requestOptions) {
		ro.alternatives = alternatives
		ro.alternativesSet = true
	}
}

// WithDefaultSecurity sets the global OR'd security alternatives applied to
// requests that pass no per-operation selection (see WithSecurityAlternatives
// for the resolution rule). Without it every configured scheme applies.
func WithDefaultSecurity(alternatives ...[]string) ClientOption {
	return func(c *Client) { c.defaultSecurity = alternatives }
}

// WithRetry sets how often a failed request is retried (maxRetries is in
// addition to the first attempt), which failures are retried and how long to
// wait in between. See DefaultRetryPolicy for what is safe to retry.
func WithRetry(maxRetries int, policy RetryPolicy, backoff BackoffFunc) ClientOption {
	return func(c *Client) {
		c.maxRetries = maxRetries
		c.retryPolicy = policy
		c.backoff = backoff
	}
}

// WithLogging configures request/response trace logging.
func WithLogging(cfg LoggingConfig) ClientOption {
	return func(c *Client) { c.logging = cfg }
}

// RequestTrace describes one attempt to send a request. URL has its
// credentials and query values removed.
type RequestTrace struct {
	Method     string
	URL        string
	Attempt    int
	StatusCode int
	Duration   time.Duration
	Err        error
}

// WithTrace calls trace after every attempt to send a request, including the
// ones that fail or are retried.
func WithTrace(trace func(context.Context, RequestTrace)) ClientOption {
	return func(c *Client) { c.trace = trace }
}

// WithMaxResponseBytes changes how large a response body may be. Reading past
// the limit fails with an error; zero or less removes the limit.
func WithMaxResponseBytes(limit int64) ClientOption {
	return func(c *Client) { c.maxResponseBytes = limit }
}

// WithTLSSkipVerify disables TLS certificate and hostname verification for all
// requests, including OAuth2 token and OpenID Connect discovery requests, when
// skip is true. Enable it only against endpoints using
// self-signed or otherwise untrusted certificates; leaving verification on is
// the default and the safe choice.
func WithTLSSkipVerify(skip bool) ClientOption {
	return func(c *Client) { c.tlsSkipVerify = skip }
}

// tlsSkipVerifyTransport wraps base with TLS certificate verification
// disabled. The base *http.Transport is cloned — never mutated in place — so a
// shared default transport keeps verifying certificates for every other
// caller. A non-*http.Transport base is returned unchanged because its TLS
// behavior is not configurable through this package.
func tlsSkipVerifyTransport(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	inner, ok := base.(*http.Transport)
	if !ok {
		return base
	}
	clone := inner.Clone()
	if clone.TLSClientConfig == nil {
		clone.TLSClientConfig = &tls.Config{}
	}
	//nolint:gosec // G402: verification is disabled only by explicit practitioner opt-in via the provider's tls_skip_verify attribute.
	clone.TLSClientConfig.InsecureSkipVerify = true
	return clone
}

// New creates a new Client with the supplied options.
func New(opts ...ClientOption) *Client {
	c := &Client{
		httpClient:  &http.Client{Timeout: defaultTimeout},
		baseURL:     defaultBaseURL,
		userAgent:   defaultUserAgent,
		maxRetries:  defaultMaxRetries,
		retryPolicy: DefaultRetryPolicy,
		backoff:     DefaultBackoff,

		maxResponseBytes: defaultMaxResponseBytes,
	}
	for _, opt := range opts {
		opt(c)
	}
	// The caller may use its http.Client for other requests too, so configure
	// a copy.
	httpClient := *c.httpClient
	if c.tlsSkipVerify {
		httpClient.Transport = tlsSkipVerifyTransport(httpClient.Transport)
	}
	if c.logging.LogFile != "" {
		httpClient.Transport = NewLoggingRoundTripper(httpClient.Transport, c.logging)
	}
	httpClient.CheckRedirect = withoutCrossOriginCredentials(httpClient.CheckRedirect)
	c.httpClient = &httpClient
	return c
}

// BaseURL returns the client's configured base URL.
func (c *Client) BaseURL() string { return c.baseURL }

// ValidateBaseURL reports why baseURL cannot be used to reach the API, or nil
// when it can: it must be an absolute http or https URL. The error never
// repeats the URL, which may contain a password.
func ValidateBaseURL(baseURL string) error {
	_, err := parseBaseURL(baseURL)
	return err
}

func parseBaseURL(baseURL string) (*url.URL, error) {
	if baseURL == "" {
		return nil, errors.New("no API base URL is configured")
	}
	u, err := url.Parse(baseURL)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return nil, fmt.Errorf("the API base URL is not a valid URL: %w", err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("the API base URL must be an absolute http or https URL, such as https://api.example.com/v1")
	}
	return u, nil
}

// DefaultSecuritySatisfied reports whether the configured credentials meet one
// of the API's default security alternatives. It is true when the API has no
// default security.
func (c *Client) DefaultSecuritySatisfied() bool {
	for _, alternative := range c.defaultSecurity {
		if c.configured(alternative) {
			return true
		}
	}
	return len(c.defaultSecurity) == 0
}

// configured reports whether every named scheme has an interceptor. A scheme
// gets one only when its credentials are configured.
func (c *Client) configured(schemes []string) bool {
	for _, name := range schemes {
		if _, ok := c.schemeInterceptors[name]; !ok {
			return false
		}
	}
	return true
}

// httpClientKey is the context key under which NewRequest hands the API's HTTP
// client to the interceptors, so that the token requests they make share its
// TLS settings, redirect policy and trace log.
type httpClientKey struct{}

// NewRequest builds an HTTP request relative to the client's base URL and
// applies the request interceptors. Pass client.WithSchemes(...) or
// client.WithSecurityAlternatives(...) for an operation that declares its own
// security; without either the API's default security applies (see
// WithDefaultSecurity).
func (c *Client) NewRequest(ctx context.Context, method, path string, body io.Reader, opts ...RequestOption) (*http.Request, error) {
	base, err := parseBaseURL(c.baseURL)
	if err != nil {
		return nil, err
	}
	// JoinPath resolves "." and ".." segments, so a path parameter with one of
	// these values would address another object. No URL can address an object
	// with such a name, so reject them.
	for _, segment := range strings.Split(path, "/") {
		if segment == "." || segment == ".." {
			return nil, fmt.Errorf("request path %q contains the segment %q", path, segment)
		}
	}
	full := base.JoinPath(path)
	ctx = context.WithValue(ctx, httpClientKey{}, c.httpClient)
	req, err := http.NewRequestWithContext(ctx, method, full.String(), body)
	if err != nil {
		return nil, redactRequestError(method, full, err)
	}
	if c.userAgent != "" {
		req.Header.Set("User-Agent", c.userAgent)
	}
	for _, interceptor := range c.resolveInterceptors(opts) {
		if err := interceptor(req); err != nil {
			return nil, err
		}
	}
	return req, nil
}

// resolveInterceptors selects the request interceptors to apply. With no
// per-operation scheme selection (the default) every configured scheme
// interceptor applies, in registration order, followed by any flat
// interceptors added via WithInterceptors. When a caller passes WithSchemes
// (per-operation AND resolution) only the named scheme interceptors apply, in
// registration order; an empty set marks the operation as unauthenticated and
// applies no scheme interceptors. Flat interceptors added via WithInterceptors
// always apply regardless of a per-operation scheme selection, so non-auth
// middleware is never silently dropped.
func (c *Client) resolveInterceptors(opts []RequestOption) []RequestInterceptor {
	var ro requestOptions
	for _, opt := range opts {
		opt(&ro)
	}
	scheme := c.schemeInterceptorsFor(ro)
	if len(c.interceptors) == 0 {
		return scheme
	}
	out := make([]RequestInterceptor, 0, len(scheme)+len(c.interceptors))
	out = append(out, scheme...)
	out = append(out, c.interceptors...)
	return out
}

// schemeInterceptorsFor returns the scheme interceptors selected by the
// per-request options. With no scheme selection every registered scheme
// interceptor applies in schemeOrder; with a selection only the named
// interceptors apply, iterated in schemeOrder so the result is deterministic.
func (c *Client) schemeInterceptorsFor(ro requestOptions) []RequestInterceptor {
	if !ro.schemesSet && ro.alternativesSet {
		ro.schemes, ro.schemesSet = c.selectAlternative(ro.alternatives), true
	}
	if !ro.schemesSet && len(c.defaultSecurity) > 0 {
		ro.schemes, ro.schemesSet = c.selectAlternative(c.defaultSecurity), true
	}
	if !ro.schemesSet {
		out := make([]RequestInterceptor, 0, len(c.schemeOrder))
		for _, name := range c.schemeOrder {
			if ic, ok := c.schemeInterceptors[name]; ok {
				out = append(out, ic)
			}
		}
		return out
	}
	want := make(map[string]bool, len(ro.schemes))
	for _, s := range ro.schemes {
		want[s] = true
	}
	out := make([]RequestInterceptor, 0, len(ro.schemes))
	for _, name := range c.schemeOrder {
		if want[name] {
			if ic, ok := c.schemeInterceptors[name]; ok {
				out = append(out, ic)
			}
		}
	}
	return out
}

// selectAlternative resolves OR'd security alternatives to the scheme names
// to apply: the first non-empty alternative whose schemes all have a
// registered interceptor (a scheme is registered only when its credential is
// configured), else an empty alternative (unauthenticated access allowed),
// else the first alternative, whose configured schemes are then applied.
func (c *Client) selectAlternative(alternatives [][]string) []string {
	allowAnonymous := false
	for _, alt := range alternatives {
		if len(alt) == 0 {
			allowAnonymous = true
			continue
		}
		if c.configured(alt) {
			return alt
		}
	}
	if allowAnonymous || len(alternatives) == 0 {
		return nil
	}
	return alternatives[0]
}

// Do sends the request, retrying it as the retry policy allows. The errors it
// returns never contain the URL's credentials or query values, and reading more
// than the configured limit from the response body fails.
func (c *Client) Do(req *http.Request) (*http.Response, error) {
	if c.retryPolicy == nil {
		return c.send(req, 1)
	}
	// Every attempt needs the whole body. http.NewRequest provides GetBody for
	// in-memory readers; buffer anything else.
	if req.Body != nil && req.Body != http.NoBody && req.GetBody == nil {
		body, err := io.ReadAll(req.Body)
		if closeErr := req.Body.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return nil, fmt.Errorf("read request body for retry: %w", err)
		}
		req.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(body)), nil
		}
	}
	attempt := 0
	return DoWithRetry(req, func() (*http.Response, error) {
		attempt++
		attemptReq := req.Clone(req.Context())
		if attemptReq.GetBody != nil {
			body, err := attemptReq.GetBody()
			if err != nil {
				return nil, err
			}
			attemptReq.Body = body
		}
		return c.send(attemptReq, attempt)
	}, c.maxRetries, c.retryPolicy, c.backoff)
}

// send makes one attempt to send req.
func (c *Client) send(req *http.Request, attempt int) (*http.Response, error) {
	start := time.Now()
	resp, err := c.httpClient.Do(req)
	if err != nil {
		// A refused redirect returns a response (with a closed body) as well.
		resp, err = nil, redactRequestError(req.Method, req.URL, err)
	} else if c.maxResponseBytes > 0 {
		resp.Body = &limitedBody{ReadCloser: resp.Body, limit: c.maxResponseBytes, left: c.maxResponseBytes}
	}
	if c.trace != nil {
		event := RequestTrace{
			Method:   req.Method,
			URL:      redactURL(req.URL),
			Attempt:  attempt,
			Duration: time.Since(start),
			Err:      err,
		}
		if resp != nil {
			event.StatusCode = resp.StatusCode
		}
		c.trace(req.Context(), event)
	}
	return resp, err
}

// defaultMaxResponseBytes is far above any real API response and far below
// what would exhaust memory.
const defaultMaxResponseBytes = 64 << 20 // 64 MiB

// limitedBody is a response body that fails, rather than ending early, when
// more than limit bytes are read: a silently shortened body could still parse.
type limitedBody struct {
	io.ReadCloser
	limit int64
	left  int64
}

func (b *limitedBody) Read(p []byte) (int, error) {
	if b.left <= 0 {
		var extra [1]byte
		if n, err := b.ReadCloser.Read(extra[:]); n == 0 {
			return 0, err
		}
		return 0, fmt.Errorf("the response body is larger than the limit of %d bytes", b.limit)
	}
	if int64(len(p)) > b.left {
		p = p[:b.left]
	}
	n, err := b.ReadCloser.Read(p)
	b.left -= int64(n)
	return n, err
}

// Close releases resources held by the client. When trace logging is enabled,
// this closes the underlying log file.
func (c *Client) Close() error {
	if closer, ok := c.httpClient.Transport.(io.Closer); ok {
		return closer.Close()
	}
	return nil
}

// maxRedirects is the number of redirects net/http follows by default.
const maxRedirects = 10

// crossOriginHeaders are the request headers that are still sent after a
// redirect to another origin. It lists the harmless ones because a credential
// can be in a header of any name.
var crossOriginHeaders = map[string]bool{
	"Accept":       true,
	"Content-Type": true,
	"User-Agent":   true,
}

// withoutCrossOriginCredentials returns a redirect policy that never sends
// credentials to another origin (scheme, host and port). net/http alone keeps
// custom headers such as X-API-Key on every redirect, keeps Authorization for
// other ports, subdomains and plain http, and repeats the previous URL, query
// included, in Referer.
//
// Redirects to another origin are still followed, because APIs redirect
// downloads to storage hosts, but without those headers. One that would resend
// the request body is refused: the body can hold secrets from the
// configuration. Once a redirect has left the API's origin the headers stay
// off, even if a later one returns to it.
func withoutCrossOriginCredentials(next func(*http.Request, []*http.Request) error) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		crossed := !sameOrigin(via[0].URL, req.URL)
		for _, hop := range via[1:] {
			crossed = crossed || !sameOrigin(via[0].URL, hop.URL)
		}
		if crossed {
			if req.Body != nil && req.Body != http.NoBody {
				return fmt.Errorf("%w: it would send the request body to %s://%s", errUnsafeRedirect, req.URL.Scheme, req.URL.Host)
			}
			for name := range req.Header {
				if !crossOriginHeaders[http.CanonicalHeaderKey(name)] {
					delete(req.Header, name)
				}
			}
		}
		if next != nil {
			return next(req, via)
		}
		if len(via) >= maxRedirects {
			return fmt.Errorf("%w: stopped after %d redirects", errUnsafeRedirect, maxRedirects)
		}
		return nil
	}
}

// errUnsafeRedirect marks a redirect the client does not follow. Retrying the
// request would only be redirected again.
var errUnsafeRedirect = errors.New("redirect refused")

// sameOrigin reports whether a and b have the same scheme, host and port.
func sameOrigin(a, b *url.URL) bool {
	return strings.EqualFold(a.Scheme, b.Scheme) &&
		strings.EqualFold(a.Hostname(), b.Hostname()) &&
		effectivePort(a) == effectivePort(b)
}

func effectivePort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	if strings.EqualFold(u.Scheme, "https") {
		return "443"
	}
	return "80"
}

// What New uses without options.
const (
	defaultBaseURL    = "https://api.mycloud.example/v1"
	defaultUserAgent  = "eidos-generated-client"
	defaultTimeout    = 30 * time.Second
	defaultMaxRetries = 3
)
