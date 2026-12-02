package specsource

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
)

// applyAuth attaches the credentials configured in opts.Auth to the spec
// request and returns the name of the header that carries them, or "" when no
// authentication is configured. Credential values are read from environment
// variables immediately before the request. An unset variable fails loud rather
// than sending a request without (or with half of) its credentials.
func applyAuth(req *http.Request, opts Options) (string, error) {
	auth := opts.Auth
	if auth == nil || strings.TrimSpace(auth.Scheme) == "" {
		return "", nil
	}
	const authorization = "Authorization"
	switch strings.ToLower(strings.TrimSpace(auth.Scheme)) {
	case "bearer":
		tok, err := requireEnv("bearer", "token", auth.TokenEnv)
		if err != nil {
			return "", err
		}
		req.Header.Set(authorization, "Bearer "+tok)
		return authorization, nil
	case "basic":
		user, userErr := requireEnv("basic", "username", auth.UsernameEnv)
		pass, passErr := requireEnv("basic", "password", auth.PasswordEnv)
		if err := errors.Join(userErr, passErr); err != nil {
			return "", err
		}
		req.SetBasicAuth(user, pass)
		return authorization, nil
	case "apikey":
		key, err := requireEnv("apiKey", "key", auth.KeyEnv)
		if err != nil {
			return "", err
		}
		header := strings.TrimSpace(auth.HeaderName)
		if header == "" {
			return "", fmt.Errorf("spec auth scheme apiKey requires a header_name")
		}
		req.Header.Set(header, key)
		return header, nil
	case "oauth2-client-credentials":
		id, idErr := requireEnv("oauth2-client-credentials", "client ID", auth.ClientIDEnv)
		secret, secretErr := requireEnv("oauth2-client-credentials", "client secret", auth.ClientSecretEnv)
		if err := errors.Join(idErr, secretErr); err != nil {
			return "", err
		}
		tok, err := fetchClientCredentialsToken(req.Context(), auth.TokenURL, id, secret, opts)
		if err != nil {
			return "", fmt.Errorf("failed to obtain spec auth token: %w", err)
		}
		req.Header.Set(authorization, "Bearer "+tok)
		return authorization, nil
	default:
		return "", fmt.Errorf("unknown spec auth scheme %q (want bearer, basic, apiKey, or oauth2-client-credentials)", auth.Scheme)
	}
}

// requireEnv returns the value of the environment variable called name, which
// holds the given credential of an auth scheme.
func requireEnv(scheme, credential, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("spec auth scheme %s requires the name of the environment variable that holds the %s", scheme, credential)
	}
	value := os.Getenv(name)
	if value == "" {
		return "", fmt.Errorf("spec auth scheme %s requires env var %s (the %s) to be set", scheme, name, credential)
	}
	return value, nil
}

// fetchClientCredentialsToken performs an OAuth2 client-credentials grant
// against tokenURL. The request carries the client secret, so it goes through
// the same scheme, host, timeout and size checks as the spec fetch, and follows
// no redirects.
func fetchClientCredentialsToken(ctx context.Context, tokenURL, clientID, clientSecret string, opts Options) (string, error) {
	opts = opts.withDefaults()
	ctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()

	if strings.TrimSpace(tokenURL) == "" {
		return "", fmt.Errorf("oauth2-client-credentials requires a token_url")
	}
	u, err := url.Parse(tokenURL)
	if err != nil {
		return "", fmt.Errorf("failed to parse token URL: %w", err)
	}
	g := newGuard(opts)
	if err := g.checkURL(ctx, "token URL", u, opts.AllowPrivate); err != nil {
		return "", err
	}
	form := url.Values{}
	form.Set("grant_type", "client_credentials")
	form.Set("client_id", clientID)
	form.Set("client_secret", clientSecret)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("failed to build token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := g.client(func(*http.Request, []*http.Request) error { return errTokenRedirect })
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("token request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }() //nolint:errcheck // best-effort response body close
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("token endpoint returned %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, opts.MaxBytes+1))
	if err != nil {
		return "", fmt.Errorf("failed to read token response: %w", err)
	}
	if int64(len(body)) > opts.MaxBytes {
		return "", fmt.Errorf("token response exceeds the %d-byte maximum", opts.MaxBytes)
	}
	// Extract the access_token field. A tiny inline parser avoids a heavy
	// dependency for one field; the response shape is the standard OAuth2
	// JSON object.
	token, err := jsonField(body, "access_token")
	if err != nil {
		return "", fmt.Errorf("token response has no access_token: %w", err)
	}
	if strings.TrimSpace(token) == "" {
		return "", fmt.Errorf("token response access_token is empty")
	}
	return token, nil
}

// jsonField extracts a top-level string field from a JSON object. It is used
// for the OAuth2 token response (access_token); the body is small and the
// structure is the standard OAuth2 JSON object.
func jsonField(body []byte, name string) (string, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return "", fmt.Errorf("token response is not a JSON object: %w", err)
	}
	raw, ok := m[name]
	if !ok {
		return "", fmt.Errorf("field %q not found", name)
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", fmt.Errorf("field %q is not a string", name)
	}
	return s, nil
}
