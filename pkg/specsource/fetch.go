package specsource

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// maxRedirects is the number of redirects a spec fetch follows, the same limit
// net/http applies by default.
const maxRedirects = 10

// FetchURL downloads a remote spec URL through a hardened HTTP client: an
// https-only scheme allowlist (http is opt-in via Options.AllowHTTP), a guard
// that rejects hosts outside the public internet, a timeout, and a response
// size cap. Credentials are never accepted via the URL (userinfo is rejected);
// use Options.Auth.
//
// The request runs on ctx, and Options.Timeout bounds the whole operation,
// including DNS resolution and the OAuth2 token request. See guard for how
// hosts are validated and dialed.
func FetchURL(ctx context.Context, rawURL string, opts Options) ([]byte, string, error) {
	opts = opts.withDefaults()
	ctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()

	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, "", fmt.Errorf("failed to parse spec URL: %w", err)
	}
	g := newGuard(opts)
	if err := g.checkURL(ctx, "spec URL", u, opts.AllowPrivate); err != nil {
		return nil, "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, http.NoBody)
	if err != nil {
		return nil, "", fmt.Errorf("failed to build spec request: %w", err)
	}
	authHeader, err := applyAuth(req, opts)
	if err != nil {
		return nil, "", err
	}

	// credentialsDropped is the redirect target that ended credential sending.
	var credentialsDropped string
	client := g.client(func(next *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return fmt.Errorf("stopped after %d redirects", maxRedirects)
		}
		if err := g.checkURL(next.Context(), "redirect target", next.URL, false); err != nil {
			return err
		}
		// net/http only drops the standard credential headers, and keeps them
		// when a redirect goes from https to http on the same host. The spec
		// credentials belong to one origin, so any hop away from it drops them
		// for the rest of the chain.
		if authHeader != "" && leftOrigin(via, next) {
			next.Header.Del(authHeader)
			if credentialsDropped == "" {
				credentialsDropped = next.URL.Scheme + "://" + next.URL.Host
			}
		}
		return nil
	})
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("failed to fetch spec URL: %w (you can download the spec and use a local file)", err)
	}
	defer func() { _ = resp.Body.Close() }() //nolint:errcheck // best-effort response body close

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		hint := ""
		if credentialsDropped != "" {
			hint = fmt.Sprintf(" (the request was redirected to %s, and credentials are only sent to the original host)", credentialsDropped)
		}
		return nil, "", fmt.Errorf("failed to fetch spec URL: server returned %s%s; you can download the spec and use a local file", resp.Status, hint)
	}

	// Read one byte past the limit so truncation is reported, not silently used.
	data, err := io.ReadAll(io.LimitReader(resp.Body, opts.MaxBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("failed to read spec URL response: %w", err)
	}
	if int64(len(data)) > opts.MaxBytes {
		return nil, "", fmt.Errorf("spec URL response exceeds the %d-byte maximum; %s", opts.MaxBytes, maxBytesHint)
	}
	return data, resp.Header.Get("Content-Type"), nil
}

// leftOrigin reports whether the redirect chain via, followed by next, contains
// a request to a different origin than the first one.
func leftOrigin(via []*http.Request, next *http.Request) bool {
	origin := via[0].URL
	for _, req := range via[1:] {
		if !sameOrigin(origin, req.URL) {
			return true
		}
	}
	return !sameOrigin(origin, next.URL)
}

// sameOrigin reports whether target has the same scheme, host and port as
// origin. An upgrade from http to https between the default ports also counts:
// it reaches the same host and only makes the request safer.
func sameOrigin(origin, target *url.URL) bool {
	if !strings.EqualFold(origin.Hostname(), target.Hostname()) {
		return false
	}
	from, to := effectivePort(origin), effectivePort(target)
	if strings.EqualFold(origin.Scheme, target.Scheme) {
		return from == to
	}
	return strings.EqualFold(origin.Scheme, "http") && from == "80" && to == "443"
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

// errTokenRedirect refuses redirects from the token endpoint: following one
// would send the client secret in the request body to another address.
var errTokenRedirect = errors.New("the token endpoint redirected the request, which eidos does not follow because it would resend the client secret; use the final URL as the token URL")
