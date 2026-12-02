package client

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
