package client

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
	AccessToken  string `json:"access_token"`
	ExpiresIn    any    `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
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
