package generator

import (
	"go/ast"
	"go/token"
	"strconv"
	"strings"
	"time"

	"github.com/signalbreak-labs/eidos/pkg/generator/astgen"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// ClientFiles returns the generated internal/client package files for a provider.
// It emits client.go, auth.go, errors.go, retry.go, pagination.go and logging.go
// (and their tests) using the provider-level client and security configuration from the IR.
func ClientFiles(p ir.ProviderIR) []File {
	cfg := clientConfigFromIR(p)
	files := []File{
		clientGoFile(cfg),
		GoSource("internal/client/errors.go", errorsGoSource),
		retryGoFile(cfg),
		GoSource("internal/client/pagination.go", paginationGoSource),
		LoggingFile(),
		clientTestGoFile(cfg),
		loggingTestGoFile(),
	}
	// Only generate auth middleware when the provider declares security schemes.
	if len(p.SecurityIR.Schemes) > 0 {
		files = append(files, GoSource("internal/client/auth.go", authGoSource), authTestGoFile())
	}
	return files
}

// clientConfig has the settings of the generated client that differ between
// providers.
type clientConfig struct {
	BaseURL      string
	UserAgent    string
	Timeout      time.Duration
	RetryMax     int
	RetryWaitMin time.Duration
	RetryWaitMax time.Duration
}

// Default bounds of the wait between attempts.
const (
	shortestDefaultWait = time.Second
	longestDefaultWait  = 30 * time.Second
)

func clientConfigFromIR(p ir.ProviderIR) clientConfig {
	cfg := clientConfig{
		BaseURL:   p.ClientIR.BaseURL,
		UserAgent: "eidos-generated-client",
		Timeout:   30 * time.Second,
		RetryMax:  3,
	}

	if p.ClientIR.UserAgent != "" {
		// The provider replaces this default with one that has its version.
		cfg.UserAgent = strings.ReplaceAll(p.ClientIR.UserAgent, "{version}", "dev")
	}
	if p.ClientIR.Timeout != nil {
		cfg.Timeout = *p.ClientIR.Timeout
	}
	if p.ClientIR.RetryMax != nil {
		cfg.RetryMax = *p.ClientIR.RetryMax
	}
	// Only one of the waits may be configured, so either default may have to
	// give way to the configured value of the other.
	minWait, maxWait := shortestDefaultWait, longestDefaultWait
	if p.ClientIR.RetryWaitMax > 0 {
		maxWait = p.ClientIR.RetryWaitMax
		minWait = min(minWait, maxWait)
	}
	if p.ClientIR.RetryWaitMin > 0 {
		minWait = p.ClientIR.RetryWaitMin
		maxWait = max(minWait, maxWait)
	}
	cfg.RetryWaitMin, cfg.RetryWaitMax = minWait, maxWait

	return cfg
}

// durationExpr returns a time.Duration as an expression in the largest unit
// that keeps it a whole number, such as 3 * time.Second.
func durationExpr(d time.Duration) ast.Expr {
	unit, name := time.Nanosecond, "Nanosecond"
	switch {
	case d == 0:
		return astgen.IntLit(0)
	case d%time.Hour == 0:
		unit, name = time.Hour, "Hour"
	case d%time.Minute == 0:
		unit, name = time.Minute, "Minute"
	case d%time.Second == 0:
		unit, name = time.Second, "Second"
	case d%time.Millisecond == 0:
		unit, name = time.Millisecond, "Millisecond"
	case d%time.Microsecond == 0:
		unit, name = time.Microsecond, "Microsecond"
	}
	return astgen.Binary(astgen.BasicLit(token.INT, strconv.FormatInt(int64(d/unit), 10)), token.MUL, astgen.QualExpr("time", name))
}

// clientGoFile returns internal/client/client.go with the settings of cfg.
func clientGoFile(cfg clientConfig) File {
	return GoSource("internal/client/client.go", clientGoSource, documented("What New uses without options.", astgen.ConstDecl(
		astgen.VarSpec("defaultBaseURL", nil, astgen.Lit(cfg.BaseURL)),
		astgen.VarSpec("defaultUserAgent", nil, astgen.Lit(cfg.UserAgent)),
		astgen.VarSpec("defaultTimeout", nil, durationExpr(cfg.Timeout)),
		astgen.VarSpec("defaultMaxRetries", nil, astgen.IntLit(cfg.RetryMax)),
	)))
}

// retryGoFile returns internal/client/retry.go with the waits of cfg.
func retryGoFile(cfg clientConfig) File {
	return GoSource("internal/client/retry.go", retryGoSource, documented("Bounds of the computed wait between attempts.", astgen.ConstDecl(
		astgen.VarSpec("minRetryWait", nil, durationExpr(cfg.RetryWaitMin)),
		astgen.VarSpec("maxRetryWait", nil, durationExpr(cfg.RetryWaitMax)),
	)))
}

// documented returns decl with a one-line comment.
func documented(comment string, decl *ast.GenDecl) *ast.GenDecl {
	decl.Doc = &ast.CommentGroup{List: []*ast.Comment{{Text: "// " + comment}}}
	return decl
}

// clientGoSource is internal/client/client.go. clientGoFile replaces its
// constants.
const clientGoSource = `package client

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

const (
	defaultBaseURL    = ""
	defaultUserAgent  = ""
	defaultTimeout    = 0
	defaultMaxRetries = 0
)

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
	httpClient        *http.Client
	baseURL           string
	userAgent         string
	interceptors       []RequestInterceptor
	schemeInterceptors map[string]RequestInterceptor
	schemeOrder       []string
	defaultSecurity   [][]string
	retryPolicy       RetryPolicy
	maxRetries        int
	backoff           BackoffFunc
	maxResponseBytes  int64
	logging           LoggingConfig
	trace             func(context.Context, RequestTrace)
	tlsSkipVerify     bool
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
`

const authGoSource = `package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// authTimeout bounds a token or discovery request made without the API's
	// own HTTP client.
	authTimeout = 30 * time.Second
	// maxAuthResponseBytes caps a token or discovery response.
	maxAuthResponseBytes = 1 << 20 // 1 MiB
	// tokenRefreshMargin is how long before it expires a token is replaced. A
	// token that lives less than twice as long is replaced halfway through.
	tokenRefreshMargin = 30 * time.Second
	// defaultTokenLifetime is assumed when the server does not say how long a
	// token lives: long enough not to request one for every API call, short
	// enough to be replaced before servers usually expire it.
	defaultTokenLifetime = 5 * time.Minute
	// maxTokenLifetime caps how long a token is reused.
	maxTokenLifetime = 24 * time.Hour
)

// APIKeyAuth returns an interceptor that injects an API key as a header, query, or cookie.
func APIKeyAuth(apiKey, in, name string) RequestInterceptor {
	return func(req *http.Request) error {
		switch strings.ToLower(in) {
		case "header":
			req.Header.Set(name, apiKey)
		case "query":
			q := req.URL.Query()
			q.Set(name, apiKey)
			req.URL.RawQuery = q.Encode()
		case "cookie":
			req.AddCookie(&http.Cookie{Name: name, Value: apiKey})
		default:
			return fmt.Errorf("unsupported API key location %q", in)
		}
		return nil
	}
}

// BasicAuth returns an interceptor that injects an Authorization: Basic header.
func BasicAuth(username, password string) RequestInterceptor {
	return func(req *http.Request) error {
		req.SetBasicAuth(username, password)
		return nil
	}
}

// BearerAuth returns an interceptor that injects an Authorization: Bearer <token> header.
func BearerAuth(token string) RequestInterceptor {
	return func(req *http.Request) error {
		req.Header.Set("Authorization", "Bearer "+token)
		return nil
	}
}

// OAuth2ClientCredentials returns an interceptor that obtains and caches an access
// token using the OAuth2 client_credentials flow. Token requests use the API
// client's HTTP client; use OAuth2ClientCredentialsWithHTTPClient for another one.
func OAuth2ClientCredentials(tokenURL, clientID, clientSecret string, scopes []string) RequestInterceptor {
	return OAuth2ClientCredentialsWithHTTPClient(tokenURL, clientID, clientSecret, scopes, nil)
}

// OAuth2ClientCredentialsWithHTTPClient returns an interceptor like
// OAuth2ClientCredentials but uses the provided *http.Client for token requests.
// If httpClient is nil, the API client's is used.
func OAuth2ClientCredentialsWithHTTPClient(tokenURL, clientID, clientSecret string, scopes []string, httpClient *http.Client) RequestInterceptor {
	return bearerFromTokenSource(&oauth2TokenSource{
		tokenURL:     tokenURL,
		clientID:     clientID,
		clientSecret: clientSecret,
		httpClient:   httpClient,
		form:         clientCredentialsForm(scopes),
	})
}

// OAuth2Password returns an interceptor that obtains and caches an access token
// using the OAuth2 resource owner password credentials flow. Token requests use
// the API client's HTTP client; use OAuth2PasswordWithHTTPClient for another one.
func OAuth2Password(tokenURL, username, password, clientID, clientSecret string, scopes []string) RequestInterceptor {
	return OAuth2PasswordWithHTTPClient(tokenURL, username, password, clientID, clientSecret, scopes, nil)
}

// OAuth2PasswordWithHTTPClient returns an interceptor like OAuth2Password but
// uses the provided *http.Client for token requests. If httpClient is nil, the
// API client's is used.
func OAuth2PasswordWithHTTPClient(tokenURL, username, password, clientID, clientSecret string, scopes []string, httpClient *http.Client) RequestInterceptor {
	return bearerFromTokenSource(&oauth2TokenSource{
		tokenURL:     tokenURL,
		clientID:     clientID,
		clientSecret: clientSecret,
		httpClient:   httpClient,
		form: func() url.Values {
			data := url.Values{}
			data.Set("grant_type", "password")
			data.Set("username", username)
			data.Set("password", password)
			if len(scopes) > 0 {
				data.Set("scope", strings.Join(scopes, " "))
			}
			return data
		},
	})
}

// OAuth2AuthorizationCodeRefresh returns an interceptor that obtains and caches
// an access token by refreshing a practitioner-supplied refresh token via the
// OAuth2 authorization_code flow's token endpoint. The initial authorization-
// code exchange requires an interactive browser redirect and must happen
// out-of-band; this interceptor only exercises the non-interactive refresh
// path. When the token endpoint rotates refresh tokens, the new refresh token
// from each response replaces the stored one for as long as the provider runs;
// it is not saved anywhere, so the next run starts with the configured one
// again. Token requests use the API client's HTTP client; use
// OAuth2AuthorizationCodeRefreshWithHTTPClient for another one.
func OAuth2AuthorizationCodeRefresh(tokenURL, refreshToken, clientID, clientSecret string, scopes []string) RequestInterceptor {
	return OAuth2AuthorizationCodeRefreshWithHTTPClient(tokenURL, refreshToken, clientID, clientSecret, scopes, nil)
}

// OAuth2AuthorizationCodeRefreshWithHTTPClient returns an interceptor like
// OAuth2AuthorizationCodeRefresh but uses the provided *http.Client for token
// requests. If httpClient is nil, the API client's is used.
func OAuth2AuthorizationCodeRefreshWithHTTPClient(tokenURL, refreshToken, clientID, clientSecret string, scopes []string, httpClient *http.Client) RequestInterceptor {
	ts := &oauth2TokenSource{
		tokenURL:     tokenURL,
		clientID:     clientID,
		clientSecret: clientSecret,
		httpClient:   httpClient,
		refreshToken: refreshToken,
	}
	// form reads ts.refreshToken under the token source's lock, so it
	// always sends the latest refresh token after a rotation.
	ts.form = func() url.Values {
		data := url.Values{}
		data.Set("grant_type", "refresh_token")
		data.Set("refresh_token", ts.refreshToken)
		if len(scopes) > 0 {
			data.Set("scope", strings.Join(scopes, " "))
		}
		return data
	}
	return bearerFromTokenSource(ts)
}

// OpenIDConnect returns an interceptor that obtains and caches an access token
// using the OAuth2 client_credentials flow against the token endpoint of an
// OpenID Connect provider. When tokenURL is non-empty it is used directly and
// no discovery is performed; otherwise the token endpoint is discovered (once,
// then cached) from the discovery document at discoveryURL. Both requests use
// the API client's HTTP client; use OpenIDConnectWithHTTPClient for another one.
func OpenIDConnect(discoveryURL, tokenURL, clientID, clientSecret string, scopes []string) RequestInterceptor {
	return OpenIDConnectWithHTTPClient(discoveryURL, tokenURL, clientID, clientSecret, scopes, nil)
}

// OpenIDConnectWithHTTPClient returns an interceptor like OpenIDConnect but
// uses the provided *http.Client for discovery and token requests. If
// httpClient is nil, the API client's is used.
func OpenIDConnectWithHTTPClient(discoveryURL, tokenURL, clientID, clientSecret string, scopes []string, httpClient *http.Client) RequestInterceptor {
	ts := &oidcTokenSource{
		discoveryURL: discoveryURL,
		tokenURL:     tokenURL,
		clientID:     clientID,
		clientSecret: clientSecret,
		scopes:       scopes,
		httpClient:   httpClient,
	}
	return func(req *http.Request) error {
		token, err := ts.Token(req.Context())
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		return nil
	}
}

// clientCredentialsForm returns the grant form for the OAuth2
// client_credentials flow.
func clientCredentialsForm(scopes []string) func() url.Values {
	return func() url.Values {
		data := url.Values{}
		data.Set("grant_type", "client_credentials")
		if len(scopes) > 0 {
			data.Set("scope", strings.Join(scopes, " "))
		}
		return data
	}
}

// bearerFromTokenSource returns an interceptor that injects an
// Authorization: Bearer header carrying a token obtained from ts.
func bearerFromTokenSource(ts *oauth2TokenSource) RequestInterceptor {
	return func(req *http.Request) error {
		token, err := ts.Token(req.Context())
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		return nil
	}
}

// oidcTokenSource resolves the token endpoint for an OpenID Connect provider
// (from a configured token URL override or, on first use, the discovery
// document) and delegates token acquisition to an inner client-credentials
// token source. It is safe for concurrent use.
type oidcTokenSource struct {
	discoveryURL string
	tokenURL     string
	clientID     string
	clientSecret string
	scopes       []string
	httpClient   *http.Client

	mu    sync.Mutex
	inner *oauth2TokenSource
}

func (ts *oidcTokenSource) Token(ctx context.Context) (string, error) {
	inner, err := ts.resolve(ctx)
	if err != nil {
		return "", err
	}
	return inner.Token(ctx)
}

// resolve returns the inner client-credentials token source, discovering the
// token endpoint from the OpenID Connect discovery document on first use. A
// configured token URL override skips discovery entirely.
func (ts *oidcTokenSource) resolve(ctx context.Context) (*oauth2TokenSource, error) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if ts.inner != nil {
		return ts.inner, nil
	}
	tokenURL := ts.tokenURL
	if tokenURL == "" {
		endpoint, err := ts.discoverTokenEndpoint(ctx)
		if err != nil {
			return nil, err
		}
		tokenURL = endpoint
	}
	ts.inner = &oauth2TokenSource{
		tokenURL:     tokenURL,
		clientID:     ts.clientID,
		clientSecret: ts.clientSecret,
		httpClient:   ts.httpClient,
		form:         clientCredentialsForm(ts.scopes),
	}
	return ts.inner, nil
}

// discoverTokenEndpoint fetches the OpenID Connect discovery document and
// returns its token_endpoint.
func (ts *oidcTokenSource) discoverTokenEndpoint(ctx context.Context) (string, error) {
	if ts.discoveryURL == "" {
		return "", fmt.Errorf("openid connect: no discovery URL configured and no token URL override set")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.discoveryURL, nil)
	if err != nil {
		return "", err
	}
	status, body, err := authExchange(ts.httpClient, req)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("openid connect discovery returned status %d", status)
	}
	// Decoded into a map rather than a struct so this template needs no struct
	// tags.
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		return "", fmt.Errorf("decode openid connect discovery document: %w", err)
	}
	endpoint, _ := doc["token_endpoint"].(string)
	if endpoint == "" {
		return "", fmt.Errorf("openid connect discovery document missing token_endpoint")
	}
	if strings.HasPrefix(ts.discoveryURL, "https://") && !strings.HasPrefix(endpoint, "https://") {
		return "", fmt.Errorf("openid connect discovery document names a token_endpoint that does not use https; refusing to send it the client secret")
	}
	return endpoint, nil
}

// oauth2TokenSource obtains and caches an access token by POSTing a
// grant-specific form to the token endpoint. It is safe for concurrent use.
// form builds the grant-specific request body and runs under the lock, so it
// can read mutable source state (the current refresh token). When the token
// endpoint rotates refresh tokens, the new refresh token from the response
// replaces the stored one.
type oauth2TokenSource struct {
	tokenURL     string
	clientID     string
	clientSecret string
	httpClient   *http.Client
	form         func() url.Values

	mu           sync.Mutex
	token        string
	refreshAt    time.Time
	refreshToken string
	authStyle    clientAuthStyle
}

// clientAuthStyle is how the client ID and secret are sent to the token
// endpoint.
type clientAuthStyle int

const (
	clientAuthUnknown clientAuthStyle = iota
	clientAuthHeader                  // client_secret_basic
	clientAuthForm                    // client_secret_post
)

type tokenResponse struct {
	AccessToken  string ` + "`json:\"access_token\"`" + `
	ExpiresIn    any    ` + "`json:\"expires_in\"`" + `
	RefreshToken string ` + "`json:\"refresh_token\"`" + `
}

// tokenError is a token endpoint's refusal.
type tokenError struct {
	status      int
	code        string
	description string
}

func (e *tokenError) Error() string {
	text := fmt.Sprintf("oauth2 token request returned status %d", e.status)
	for _, part := range []string{e.code, e.description} {
		if part != "" {
			text += ": " + part
		}
	}
	return text
}

// Token returns the cached access token, or a new one when it is about to
// expire. Concurrent callers wait for a single token request.
func (ts *oauth2TokenSource) Token(ctx context.Context) (string, error) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if ts.token != "" && time.Now().Before(ts.refreshAt) {
		return ts.token, nil
	}
	tr, err := ts.requestToken(ctx)
	if err != nil {
		return "", err
	}
	lifetime := tokenLifetime(tr.ExpiresIn)
	ts.token = tr.AccessToken
	ts.refreshAt = time.Now().Add(lifetime - min(tokenRefreshMargin, lifetime/2))
	if tr.RefreshToken != "" {
		ts.refreshToken = tr.RefreshToken
	}
	return ts.token, nil
}

// tokenLifetime interprets expires_in. Servers send a number or a string and
// may leave it out.
func tokenLifetime(expiresIn any) time.Duration {
	var text string
	switch value := expiresIn.(type) {
	case json.Number:
		text = value.String()
	case string:
		text = value
	}
	seconds, err := strconv.ParseFloat(text, 64)
	if err != nil || !(seconds > 0) {
		return defaultTokenLifetime
	}
	if seconds >= maxTokenLifetime.Seconds() {
		return maxTokenLifetime
	}
	return time.Duration(seconds * float64(time.Second))
}

// requestToken requests a token. Servers must accept the client's credentials
// in the Authorization header, but some accept them only in the form: the form
// is tried when the header is refused, and what works is remembered. A client
// without a secret has nothing to authenticate with, so it only identifies
// itself, in the form.
func (ts *oauth2TokenSource) requestToken(ctx context.Context) (*tokenResponse, error) {
	if ts.clientSecret == "" {
		return ts.requestTokenWith(ctx, clientAuthForm)
	}
	if ts.authStyle != clientAuthUnknown {
		return ts.requestTokenWith(ctx, ts.authStyle)
	}
	tr, err := ts.requestTokenWith(ctx, clientAuthHeader)
	if err == nil {
		ts.authStyle = clientAuthHeader
		return tr, nil
	}
	var refused *tokenError
	if !errors.As(err, &refused) || (refused.status != http.StatusUnauthorized && refused.code != "invalid_client" && refused.code != "invalid_request") {
		return nil, err
	}
	tr, err = ts.requestTokenWith(ctx, clientAuthForm)
	if err == nil {
		ts.authStyle = clientAuthForm
	}
	return tr, err
}

func (ts *oauth2TokenSource) requestTokenWith(ctx context.Context, style clientAuthStyle) (*tokenResponse, error) {
	if ts.tokenURL == "" {
		return nil, errors.New("no oauth2 token URL is configured")
	}
	data := ts.form()
	if style == clientAuthForm {
		if ts.clientID != "" {
			data.Set("client_id", ts.clientID)
		}
		if ts.clientSecret != "" {
			data.Set("client_secret", ts.clientSecret)
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ts.tokenURL, strings.NewReader(data.Encode()))
	if err != nil {
		return nil, errors.New("the oauth2 token URL is not a valid URL")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if style == clientAuthHeader {
		// RFC 6749 section 2.3.1: the ID and secret are form-encoded first.
		req.SetBasicAuth(url.QueryEscape(ts.clientID), url.QueryEscape(ts.clientSecret))
	}
	status, body, err := authExchange(ts.httpClient, req)
	if err != nil {
		return nil, err
	}
	secrets := []string{ts.clientSecret, data.Get("password"), data.Get("refresh_token")}
	if status < 200 || status > 299 {
		return nil, newTokenError(status, body, secrets)
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var tr tokenResponse
	if err := decoder.Decode(&tr); err != nil {
		return nil, fmt.Errorf("decode oauth2 token response: %w", err)
	}
	if tr.AccessToken == "" {
		return nil, fmt.Errorf("oauth2 token response missing access_token")
	}
	return &tr, nil
}

// newTokenError reports the error code and description from a token endpoint's
// response. The rest of the response is left out and the given secrets are
// removed, because servers may echo the request.
func newTokenError(status int, body []byte, secrets []string) *tokenError {
	const maxDescription = 500
	var fields map[string]any
	if err := json.Unmarshal(body, &fields); err != nil {
		// Not an RFC 6749 error response: there is only the status to report.
		fields = nil
	}
	field := func(name string) string {
		text, _ := fields[name].(string)
		text = redactValues(text, secrets...)
		if len(text) > maxDescription {
			text = text[:maxDescription] + "..."
		}
		return text
	}
	return &tokenError{status: status, code: field("error"), description: field("error_description")}
}

// authExchange sends a token or discovery request and returns the status and
// body of the response. It uses httpClient or, when that is nil, the HTTP
// client of the API request the credentials are for, so that the API's TLS
// settings and trace log apply. The log leaves the bodies out: they are made up
// of credentials.
func authExchange(httpClient *http.Client, req *http.Request) (int, []byte, error) {
	if httpClient == nil {
		httpClient, _ = req.Context().Value(httpClientKey{}).(*http.Client)
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: authTimeout, CheckRedirect: withoutCrossOriginCredentials(nil)}
	}
	req = req.WithContext(context.WithValue(req.Context(), omitBodiesKey{}, true))
	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, nil, redactRequestError(req.Method, req.URL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAuthResponseBytes+1))
	if err != nil {
		return 0, nil, err
	}
	if len(body) > maxAuthResponseBytes {
		return 0, nil, fmt.Errorf("the response to %s %s is larger than the limit of %d bytes", req.Method, redactURL(req.URL), maxAuthResponseBytes)
	}
	return resp.StatusCode, body, nil
}

// ParseScopes splits a space-separated OAuth2 scope string into a slice of
// individual scope tokens. It is used by the generated provider Configure to
// translate the practitioner-configured scopes attribute into the []string the
// OAuth2 interceptors expect. Empty input yields an empty (non-nil) slice.
func ParseScopes(s string) []string {
	return strings.Fields(s)
}
`

const errorsGoSource = `package client

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// maxAPIErrorBodyBytes limits how much of a response body is stored in an
// APIError, preventing enormous payloads from being retained in memory.
const maxAPIErrorBodyBytes = 1 << 20 // 1 MiB

// maxAPIErrorDisplayBytes limits how much of the stored body is rendered in
// APIError.Error(), keeping logs and error messages readable.
const maxAPIErrorDisplayBytes = 1024

// APIError represents an HTTP error response from the API.
// Callers should construct APIError values through NewAPIError rather than
// directly populating this struct, so that response bodies are capped at
// maxAPIErrorBodyBytes and the response body is always closed.
type APIError struct {
	StatusCode int
	Header     http.Header
	Body       []byte
}

func (e *APIError) Error() string {
	body := string(e.Body)
	if len(body) > maxAPIErrorDisplayBytes {
		body = body[:maxAPIErrorDisplayBytes] + "... [truncated]"
	}
	return fmt.Sprintf("API error status=%d body=%s", e.StatusCode, body)
}

// NewAPIError reads an HTTP response body into an APIError, truncating bodies
// larger than maxAPIErrorBodyBytes to protect against unbounded memory use.
func NewAPIError(resp *http.Response) (*APIError, error) {
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIErrorBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxAPIErrorBodyBytes {
		body = append(body[:maxAPIErrorBodyBytes], []byte("\n... truncated ...")...)
	}
	return &APIError{
		StatusCode: resp.StatusCode,
		Header:     resp.Header.Clone(),
		Body:       body,
	}, nil
}

// IsNotFound reports whether err is an API error with a 404 status code.
func IsNotFound(err error) bool {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode == http.StatusNotFound
	}
	return false
}

// requestError is the error of a request that got no response, with the
// secrets removed from its text. Unwrap gives the cause without the *url.Error
// around it, whose text includes the full URL.
type requestError struct {
	text string
	err  error
}

func (e *requestError) Error() string { return e.text }
func (e *requestError) Unwrap() error { return e.err }

// redactRequestError rewrites err, returned for a request to u, so that it can
// be shown to practitioners and logged.
func redactRequestError(method string, u *url.URL, err error) error {
	cause := err
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		cause = urlErr.Err
	}
	// The cause can quote what the server sent, which may echo the query.
	text := cause.Error()
	for _, values := range u.Query() {
		text = redactValues(text, values...)
	}
	return &requestError{text: method + " " + redactURL(u) + ": " + text, err: cause}
}

// redactValues replaces every occurrence of the given secrets in text. Very
// short values are left alone: replacing them would garble the text without
// hiding anything worth hiding.
func redactValues(text string, secrets ...string) string {
	for _, secret := range secrets {
		if len(secret) < 4 {
			continue
		}
		for _, form := range []string{secret, url.QueryEscape(secret)} {
			text = strings.ReplaceAll(text, form, redacted)
		}
	}
	return text
}
`

const retryGoSource = `package client

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"math/rand"
	"net"
	"net/http"
	"strconv"
	"time"
)

// RetryPolicy decides whether req, which ended in resp or err, is sent again.
type RetryPolicy func(req *http.Request, resp *http.Response, err error) bool

// BackoffFunc returns the duration to wait before the next attempt.
type BackoffFunc func(attempt int) time.Duration

// DefaultRetryPolicy retries only when sending the request again cannot repeat
// its effect.
//
// GET, HEAD, OPTIONS, PUT and DELETE requests, and any request with an
// Idempotency-Key header, can safely be repeated. They are retried after a
// network error, a 429 response and any 5xx response except 501 Not
// Implemented.
//
// Other requests, such as a POST that creates an object, may already have taken
// effect when they fail. They are retried only when the API cannot have
// processed them: when no connection could be made, or when it answered 429 or
// 503 with a Retry-After header, which asks for the same request later.
//
// Errors that another attempt cannot fix, such as an invalid certificate, a
// refused redirect or a canceled context, are never retried.
func DefaultRetryPolicy(req *http.Request, resp *http.Response, err error) bool {
	if err != nil {
		if isPermanentError(err) {
			return false
		}
		return isRepeatable(req) || isConnectError(err)
	}
	if resp == nil {
		return false
	}
	switch resp.StatusCode {
	case http.StatusTooManyRequests, http.StatusServiceUnavailable:
		return isRepeatable(req) || resp.Header.Get("Retry-After") != ""
	case http.StatusNotImplemented:
		return false
	default:
		return resp.StatusCode >= http.StatusInternalServerError && isRepeatable(req)
	}
}

// isRepeatable reports whether sending req twice has the effect of sending it
// once.
func isRepeatable(req *http.Request) bool {
	switch req.Method {
	case "", http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace, http.MethodPut, http.MethodDelete:
		return true
	}
	return req.Header.Get("Idempotency-Key") != "" || req.Header.Get("X-Idempotency-Key") != ""
}

// isConnectError reports whether err means that no connection was made, to the
// API or to a proxy, so nothing of the request was sent.
func isConnectError(err error) bool {
	var opErr *net.OpError
	return errors.As(err, &opErr) && (opErr.Op == "dial" || opErr.Op == "proxyconnect")
}

// isPermanentError reports whether another attempt would fail in the same way.
func isPermanentError(err error) bool {
	var (
		certErr   *tls.CertificateVerificationError
		authority x509.UnknownAuthorityError
		hostname  x509.HostnameError
		invalid   x509.CertificateInvalidError
		notTLS    tls.RecordHeaderError
	)
	return errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, errUnsafeRedirect) ||
		errors.Is(err, http.ErrSchemeMismatch) ||
		errors.As(err, &certErr) ||
		errors.As(err, &authority) ||
		errors.As(err, &hostname) ||
		errors.As(err, &invalid) ||
		errors.As(err, &notTLS)
}

const (
	minRetryWait = 1 * time.Second
	maxRetryWait = 30 * time.Second
)

// maxRetryAfter is the longest wait asked for by a Retry-After header that is
// honored. A response that asks for more is returned instead of retried: the
// practitioner should see it rather than a run that seems to hang, and an
// earlier attempt would only be refused.
const maxRetryAfter = max(2*time.Minute, maxRetryWait)

// DefaultBackoff returns an exponentially growing, randomized wait. It starts
// between minRetryWait and twice that, doubles with every attempt and always
// stays between minRetryWait and maxRetryWait.
func DefaultBackoff(attempt int) time.Duration {
	longest := maxRetryWait
	if attempt < 30 {
		// Compare before shifting: the shift could overflow.
		if limit := maxRetryWait >> (attempt + 1); minRetryWait < limit {
			longest = minRetryWait << (attempt + 1)
		}
	}
	shortest := max(longest/2, min(minRetryWait, longest))
	return shortest + time.Duration(rand.Int63n(int64(longest-shortest)+1))
}

// DoWithRetry calls do, which sends req, until the policy accepts the outcome,
// maxRetries retries have been made or req's context ends. It waits as long as
// backoff says between attempts, or as long as a Retry-After header asks for
// when that is longer. When there is no time left for another attempt it
// returns the last outcome, so that the reason for the failure is not lost.
func DoWithRetry(req *http.Request, do func() (*http.Response, error), maxRetries int, policy RetryPolicy, backoff BackoffFunc) (*http.Response, error) {
	ctx := req.Context()
	for attempt := 0; ; attempt++ {
		resp, err := do()
		if attempt >= maxRetries || !policy(req, resp, err) {
			return resp, err
		}
		wait := backoff(attempt)
		if resp != nil {
			wait = max(wait, retryAfter(resp))
			if wait > maxRetryAfter {
				return resp, err
			}
		}
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= wait {
			return resp, err
		}
		if resp != nil && resp.Body != nil {
			// Reading what is left of a small body lets the connection be reused.
			_, _ = io.CopyN(io.Discard, resp.Body, 64<<10)
			_ = resp.Body.Close()
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// retryAfter returns the wait a response's Retry-After header asks for, as a
// number of seconds or as a date, or zero when it has none.
func retryAfter(resp *http.Response) time.Duration {
	value := resp.Header.Get("Retry-After")
	if value == "" {
		return 0
	}
	if seconds, err := strconv.ParseInt(value, 10, 32); err == nil {
		return max(0, time.Duration(seconds)*time.Second)
	}
	if at, err := http.ParseTime(value); err == nil {
		return max(0, time.Until(at))
	}
	return 0
}
`

const paginationGoSource = `package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// PaginationStyle enumerates supported pagination strategies.
type PaginationStyle string

const (
	// PaginationStyleOffset selects pages with a page number or item offset.
	PaginationStyleOffset PaginationStyle = "offset"
	// PaginationStyleCursor requests pages using a cursor from the previous page.
	PaginationStyleCursor PaginationStyle = "cursor"
	// PaginationStyleLinkHeader follows RFC 8288 Link headers to the next page.
	PaginationStyleLinkHeader PaginationStyle = "link_header"
	// PaginationStyleNone reads a single page.
	PaginationStyleNone PaginationStyle = "none"
)

// Pagination says how to read the pages of one list operation. Only the fields
// of its style, and ItemsField, are used.
type Pagination struct {
	Style PaginationStyle
	// ItemsField is the property of a page that holds its items. It is empty
	// when a page is the JSON array of items itself.
	ItemsField string

	// PageParam is the query parameter that selects the page (offset style)
	// and PageStart its value for the first page. It is a page number, or with
	// CountItems the number of items to skip.
	PageParam  string
	PageStart  int
	CountItems bool
	// PageParamGuessed is set when the API description does not declare
	// PageParam for the operation. An API that then answers a second page with
	// the first one again does not paginate the operation; normally that is an
	// error.
	PageParamGuessed bool
	// TotalCountHeader is a response header with the total number of items.
	TotalCountHeader string

	// CursorField is the property of a page with the cursor of the next one.
	// It can be nested ("meta.next_cursor"), and its value can also be the
	// URL of the next page. CursorParam is the query parameter it is sent in.
	CursorField string
	CursorParam string

	// NextLinkRel is the relation of the Link to the next page.
	NextLinkRel string

	// PerPageParam asks for PageSize items per page unless the practitioner
	// asked for another number. It applies to every style.
	PerPageParam string
	PageSize     int
}

const (
	// maxPages bounds how many pages are read, so that a server that always
	// returns another page cannot keep that running forever.
	maxPages = 1000
	// maxListBytes bounds how much ListAllPages keeps in memory.
	maxListBytes = 256 << 20 // 256 MiB
)

// ListAllPages reads every page of a list operation and returns their bodies.
// It never returns an incomplete list. See ListPages for the parameters.
func (c *Client) ListAllPages(ctx context.Context, params url.Values, newRequest func(context.Context) (*http.Request, error), pagination Pagination) ([][]byte, error) {
	var pages [][]byte
	size := 0
	for body, err := range c.ListPages(ctx, params, newRequest, pagination) {
		if err != nil {
			return nil, err
		}
		if size += len(body); size > maxListBytes {
			return nil, fmt.Errorf("the list is larger than the limit of %d bytes", maxListBytes)
		}
		pages = append(pages, body)
	}
	return pages, nil
}

// ListPages returns the bodies of the pages of a list operation. It requests a
// page when the one before it has been used, so stopping early saves requests.
// An error is the last value. There also is one when ListPages cannot tell
// whether there is another page, so a list without an error is complete.
//
// newRequest builds the operation's request, with its credentials but without
// its query parameters, which are in params. A status other than 2xx is
// returned as an *APIError.
//
// The server chooses the URL of the next page when it uses Link headers (or
// puts URLs in cursors). Such a URL can be relative. It is followed only on the
// origin (scheme, host and port) of the API's base URL: following it elsewhere
// would send the credentials to, or put the items of, a server the practitioner
// did not configure. An http URL on an https API's host, which APIs behind a
// TLS proxy return by mistake, is requested with https.
func (c *Client) ListPages(ctx context.Context, params url.Values, newRequest func(context.Context) (*http.Request, error), pagination Pagination) iter.Seq2[[]byte, error] {
	return func(yield func([]byte, error) bool) {
		w, err := newPageWalker(params, pagination, c.baseURL)
		if err != nil {
			yield(nil, err)
			return
		}
		for n := 1; n <= maxPages; n++ {
			req, err := newRequest(ctx)
			if err != nil {
				yield(nil, err)
				return
			}
			w.apply(req)
			resp, body, err := c.fetchPage(req)
			if err != nil {
				yield(nil, err)
				return
			}
			if w.repeated(body) {
				if !w.PageParamGuessed {
					yield(nil, fmt.Errorf("the API returned the same page for %s=%s as for the page before it, so it seems to ignore the %[1]q parameter", w.PageParam, w.params.Get(w.PageParam)))
				}
				return
			}
			if !yield(body, nil) {
				return
			}
			more, err := w.advance(resp, body)
			if err != nil {
				yield(nil, fmt.Errorf("find the page after page %d: %w", n, err))
				return
			}
			if !more {
				return
			}
		}
		yield(nil, fmt.Errorf("pagination exceeded %d pages; the server keeps returning a next page", maxPages))
	}
}

// fetchPage sends req and reads the whole response.
func (c *Client) fetchPage(req *http.Request) (*http.Response, []byte, error) {
	resp, err := c.Do(req)
	if err != nil {
		return nil, nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		apiErr, err := NewAPIError(resp)
		if err != nil {
			return nil, nil, err
		}
		return nil, nil, apiErr
	}
	body, err := io.ReadAll(resp.Body)
	if closeErr := resp.Body.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, nil, err
	}
	return resp, body, nil
}

// pageWalker tracks where ListPages is.
type pageWalker struct {
	Pagination
	// base is the API's base URL. It is nil when that is not usable, in which
	// case newRequest has failed before it is needed.
	base *url.URL
	// params holds the next request's query parameters. When next is set it
	// is the next page's whole URL and params is not used.
	params url.Values
	next   *url.URL

	position int             // value of PageParam for the current page
	items    int             // items on the pages so far, plus any skipped ones
	previous json.RawMessage // items of the previous page
	visited  map[string]bool // cursors and URLs already followed
}

func newPageWalker(params url.Values, pagination Pagination, baseURL string) (*pageWalker, error) {
	w := &pageWalker{Pagination: pagination, params: url.Values{}, visited: map[string]bool{}}
	w.base, _ = parseBaseURL(baseURL)
	for name, values := range params {
		w.params[name] = append([]string(nil), values...)
	}
	if w.Style != PaginationStyleNone && w.PerPageParam != "" && w.PageSize > 0 && !w.params.Has(w.PerPageParam) {
		w.params.Set(w.PerPageParam, strconv.Itoa(w.PageSize))
	}
	if w.Style == PaginationStyleOffset {
		w.position = w.PageStart
		if w.params.Has(w.PageParam) {
			position, err := strconv.Atoi(w.params.Get(w.PageParam))
			if err != nil {
				return nil, fmt.Errorf("%s must be a whole number to read the pages after it", w.PageParam)
			}
			if position != w.PageStart {
				// The number of items on the skipped pages is not known.
				w.TotalCountHeader = ""
			}
			w.position = position
		}
		w.params.Set(w.PageParam, strconv.Itoa(w.position))
	}
	return w, nil
}

// apply points req, as built by newRequest, at the current page. Query
// parameters that are already on it, such as an API key, are kept, also when
// the server supplied the URL.
func (w *pageWalker) apply(req *http.Request) {
	own := req.URL.Query()
	if w.next == nil {
		for name, values := range w.params {
			own[name] = values
		}
		req.URL.RawQuery = own.Encode()
		return
	}
	next := *w.next
	next.User = req.URL.User
	query := next.Query()
	overlap := false
	for name := range own {
		overlap = overlap || query.Has(name)
	}
	switch {
	case len(own) == 0 || next.RawQuery == "":
		// Nothing to merge. Not re-encoding the query keeps it exactly as the
		// server wrote it.
		next.RawQuery += own.Encode()
	case !overlap:
		next.RawQuery += "&" + own.Encode()
	default:
		for name, values := range own {
			query[name] = values
		}
		next.RawQuery = query.Encode()
	}
	req.URL = &next
	req.Host = next.Host
}

// repeated reports whether an offset-style page has the same items as the one
// before it. advance reports pages it cannot decode.
func (w *pageWalker) repeated(body []byte) bool {
	if w.Style != PaginationStyleOffset {
		return false
	}
	items, err := w.rawItems(body)
	if err != nil {
		return false
	}
	same := w.previous != nil && bytes.Equal(w.previous, items)
	w.previous = items
	return same
}

// advance moves to the page after the given one and reports whether there is
// one.
func (w *pageWalker) advance(resp *http.Response, body []byte) (bool, error) {
	switch w.Style {
	case PaginationStyleOffset:
		return w.advanceOffset(resp, body)
	case PaginationStyleCursor:
		return w.advanceCursor(resp, body)
	case PaginationStyleLinkHeader:
		link := ExtractLinkHeader(strings.Join(resp.Header.Values("Link"), ", "), w.NextLinkRel)
		if link == "" {
			return false, nil
		}
		return w.follow(resp, link)
	default:
		return false, nil
	}
}

// advanceOffset moves to the next page number or item offset. Only an empty
// page or the total count ends the list: servers may return fewer items than
// asked for on any page, for example because they cap the page size.
func (w *pageWalker) advanceOffset(resp *http.Response, body []byte) (bool, error) {
	count, err := w.countItems(body)
	if err != nil || count == 0 {
		return false, err
	}
	w.items += count
	if w.TotalCountHeader != "" {
		if total, err := strconv.Atoi(resp.Header.Get(w.TotalCountHeader)); err == nil && w.items >= total {
			return false, nil
		}
	}
	if w.CountItems {
		w.position += count
	} else {
		w.position++
	}
	w.params.Set(w.PageParam, strconv.Itoa(w.position))
	return true, nil
}

// rawItems returns the JSON array of a page's items, or nil when the page has no
// ItemsField property.
func (w *pageWalker) rawItems(body []byte) (json.RawMessage, error) {
	if w.ItemsField == "" {
		return body, nil
	}
	var page map[string]json.RawMessage
	if err := json.Unmarshal(body, &page); err != nil {
		return nil, fmt.Errorf("decode page: %w", err)
	}
	return page[w.ItemsField], nil
}

// countItems returns the number of items on a page.
func (w *pageWalker) countItems(body []byte) (int, error) {
	raw, err := w.rawItems(body)
	if err != nil || raw == nil {
		return 0, err
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return 0, fmt.Errorf("decode the items of the page: %w", err)
	}
	return len(items), nil
}

func (w *pageWalker) advanceCursor(resp *http.Response, body []byte) (bool, error) {
	cursor, err := w.cursor(body)
	if err != nil || cursor == "" {
		return false, err
	}
	if strings.HasPrefix(cursor, "http://") || strings.HasPrefix(cursor, "https://") {
		return w.follow(resp, cursor)
	}
	if cursor == w.params.Get(w.CursorParam) {
		// The cursor did not move: some APIs keep returning the last one.
		return false, nil
	}
	if w.visited[cursor] {
		return false, errors.New("the API returned a cursor it had returned before")
	}
	w.visited[cursor] = true
	w.next = nil
	w.params.Set(w.CursorParam, cursor)
	return true, nil
}

// cursor returns the cursor in a page, or "" on the last page. CursorField is
// looked up in the page and then, for APIs that keep it next to the items, in
// the ItemsField object.
func (w *pageWalker) cursor(body []byte) (string, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var page any
	if err := decoder.Decode(&page); err != nil {
		return "", fmt.Errorf("decode page: %w", err)
	}
	object, ok := page.(map[string]any)
	if !ok {
		return "", fmt.Errorf("the page is not a JSON object, so it cannot have the cursor property %q", w.CursorField)
	}
	value := lookupField(object, w.CursorField)
	if inner, ok := object[w.ItemsField].(map[string]any); ok && value == nil {
		value = lookupField(inner, w.CursorField)
	}
	switch value := value.(type) {
	case nil, bool:
		return "", nil
	case string:
		return value, nil
	case json.Number:
		return value.String(), nil
	default:
		return "", fmt.Errorf("the cursor property %q is not a string or number", w.CursorField)
	}
}

// lookupField returns the value of a property: the one with the given name or,
// when there is none, the one at the dotted path.
func lookupField(object map[string]any, path string) any {
	if value, ok := object[path]; ok {
		return value
	}
	name, rest, nested := strings.Cut(path, ".")
	if !nested {
		return nil
	}
	inner, _ := object[name].(map[string]any)
	return lookupField(inner, rest)
}

// follow moves to the page at a URL from the server's response.
func (w *pageWalker) follow(resp *http.Response, link string) (bool, error) {
	if w.base == nil || resp.Request == nil || resp.Request.URL == nil {
		return false, errors.New("the URL of the current page is not known")
	}
	next, err := resp.Request.URL.Parse(link)
	if err != nil {
		return false, errors.New("the URL of the next page is not valid")
	}
	next.Fragment = ""
	if w.base.Scheme == "https" && next.Scheme == "http" && (next.Port() == "" || next.Port() == "80") {
		next.Scheme, next.Host = "https", hostWithoutPort(next)
	}
	if !sameOrigin(w.base, next) {
		return false, fmt.Errorf("the next page is at %s://%s, not at the API's %s://%s; refusing to send the request and its credentials there", next.Scheme, next.Host, w.base.Scheme, w.base.Host)
	}
	if w.visited[next.String()] {
		return false, errors.New("the API returned a next page it had returned before")
	}
	w.visited[next.String()] = true
	w.next = next
	return true, nil
}

// hostWithoutPort returns u's host without the port, keeping the brackets of an
// IPv6 address.
func hostWithoutPort(u *url.URL) string {
	return strings.TrimSuffix(u.Host, ":"+u.Port())
}

// ExtractLinkHeader returns the target of the first link with the relation rel
// in a Link header (RFC 8288), or "". The target can be a relative URL.
func ExtractLinkHeader(header string, rel string) string {
	for _, link := range splitUnquoted(header, ',') {
		target, params, ok := strings.Cut(strings.TrimSpace(link), ">")
		if !ok || !strings.HasPrefix(target, "<") {
			continue
		}
		for _, param := range splitUnquoted(params, ';') {
			name, value, _ := strings.Cut(param, "=")
			if !strings.EqualFold(strings.TrimSpace(name), "rel") {
				continue
			}
			// A link can have several relations.
			for _, r := range strings.Fields(strings.Trim(strings.TrimSpace(value), "\"")) {
				if strings.EqualFold(r, rel) {
					return strings.TrimSpace(target[1:])
				}
			}
			// Only a link's first rel parameter counts.
			break
		}
	}
	return ""
}

// splitUnquoted splits s at every sep outside of <...> and "...".
func splitUnquoted(s string, sep byte) []string {
	var parts []string
	start, inURL, inQuotes := 0, false, false
	for i := 0; i < len(s); i++ {
		switch ch := s[i]; {
		case inQuotes && ch == '\\':
			i++
		case ch == '"' && !inURL:
			inQuotes = !inQuotes
		case inQuotes:
		case ch == '<':
			inURL = true
		case ch == '>':
			inURL = false
		case ch == sep && !inURL:
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	return append(parts, s[start:])
}
`
