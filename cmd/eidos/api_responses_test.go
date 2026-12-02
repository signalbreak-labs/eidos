package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Clients get the same JSON error shape whatever goes wrong.
func TestAPIHandler_ErrorsAreJSON(t *testing.T) {
	handler := newAPIHandler(slog.New(slog.DiscardHandler))
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, "/api/v1/validate", http.StatusMethodNotAllowed},
		{http.MethodDelete, "/api/v1/validate", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/v1/validate/", http.StatusNotFound},
		{http.MethodGet, "/", http.StatusNotFound},
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, strings.NewReader("{}")))
		if rec.Code != tc.want {
			t.Errorf("%s %s: status = %d, want %d", tc.method, tc.path, rec.Code, tc.want)
		}
		if tc.want == http.StatusMethodNotAllowed && rec.Header().Get("Allow") != http.MethodPost {
			t.Errorf("%s %s: Allow = %q, want POST", tc.method, tc.path, rec.Header().Get("Allow"))
		}
		var body struct{ Error, Code string }
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Error == "" || rec.Header().Get("Content-Type") != "application/json" {
			t.Errorf("%s %s: body = %q (%s), want a JSON error", tc.method, tc.path, rec.Body.String(), rec.Header().Get("Content-Type"))
		}
	}
}

type brokenWriter struct{ http.ResponseWriter }

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("connection lost") }

// The log must identify the caller and must not present an undelivered
// response as a success.
func TestAPIHandler_LogsAreStructuredAndAttributable(t *testing.T) {
	var logs bytes.Buffer
	handler := newAPIHandler(slog.New(slog.NewJSONHandler(&logs, nil)))
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/validate", strings.NewReader("openapi: 3.0.3"))
	req.RemoteAddr = "192.0.2.7:1234"
	handler.ServeHTTP(brokenWriter{httptest.NewRecorder()}, req)

	var access map[string]any
	for line := range strings.Lines(logs.String()) {
		entry := map[string]any{}
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("log line is not JSON: %q", line)
		}
		if entry["msg"] == "request handled" {
			access = entry
		}
	}
	for key, want := range map[string]any{
		"remote_addr": "192.0.2.7:1234", "request_bytes": 14.0, "response_bytes": 0.0, "write_error": "connection lost",
	} {
		if access[key] != want {
			t.Errorf("access log %s = %v, want %v", key, access[key], want)
		}
	}
}

func TestIsLoopback(t *testing.T) {
	for ip, want := range map[string]bool{"127.0.0.1": true, "::1": true, "0.0.0.0": false, "::": false, "192.0.2.1": false} {
		if got := isLoopback(&net.TCPAddr{IP: net.ParseIP(ip), Port: 1}); got != want {
			t.Errorf("isLoopback(%s) = %v, want %v", ip, got, want)
		}
	}
}
