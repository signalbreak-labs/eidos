package api

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestNewValidateHandler_RequestBodyTooLarge covers the 413 branch: a body
// exceeding maxRequestBodySize surfaces as *http.MaxBytesError and returns 413
// rather than a 400 that leaks the reader error.
func TestNewValidateHandler_RequestBodyTooLarge(t *testing.T) {
	h := NewValidateHandler(HandlerOptions{})
	big := bytes.Repeat([]byte("x"), maxRequestBodySize+1)
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/validate", bytes.NewReader(big))
	rec := httptest.NewRecorder()
	h(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("status = %d, want 413", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "request body too large") {
		t.Errorf("body = %q, want the 413 message", rec.Body.String())
	}
}

// erroringReader is an io.Reader that always fails, so the handler's 400
// read-error path is reachable without a MaxBytesError.
type erroringReader struct{}

func (erroringReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }

// TestNewValidateHandler_ErrorPaths covers the handler's error branches that
// require a failing writer or reader: the method-not-allowed write error, the
// 413 write error, the 400 read/write errors, and the response-body write error.
func TestNewValidateHandler_ErrorPaths(t *testing.T) {
	h := NewValidateHandler(HandlerOptions{})

	// Method not allowed with a failing writer → the inner slog error path.
	rec := newFailingResponseWriter(errors.New("write failed"))
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/validate", http.NoBody)
	h(rec, req)
	if rec.status != http.StatusMethodNotAllowed {
		t.Errorf("method-not-allowed status = %d, want 405", rec.status)
	}

	// Oversized body with a failing writer → the 413 inner error path.
	rec2 := newFailingResponseWriter(errors.New("write failed"))
	big := bytes.Repeat([]byte("x"), maxRequestBodySize+1)
	req2 := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/validate", bytes.NewReader(big))
	h(rec2, req2)
	if rec2.status != http.StatusRequestEntityTooLarge {
		t.Errorf("413 status = %d, want 413", rec2.status)
	}

	// Erroring body with a failing writer → the 400 read + write error paths.
	rec3 := newFailingResponseWriter(errors.New("write failed"))
	req3 := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/validate", erroringReader{})
	h(rec3, req3)
	if rec3.status != http.StatusBadRequest {
		t.Errorf("400 status = %d, want 400", rec3.status)
	}

	// Valid request with a failing writer → the response-body write error path.
	rec4 := newFailingResponseWriter(errors.New("write failed"))
	req4 := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/api/v1/validate", bytes.NewReader([]byte(minimalSpec)))
	h(rec4, req4)
	if rec4.status != http.StatusOK {
		t.Errorf("ok status = %d, want 200", rec4.status)
	}
}
