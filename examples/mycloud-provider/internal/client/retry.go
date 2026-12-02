package client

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

// Bounds of the computed wait between attempts.
const (
	minRetryWait = 1 * time.Second
	maxRetryWait = 30 * time.Second
)
