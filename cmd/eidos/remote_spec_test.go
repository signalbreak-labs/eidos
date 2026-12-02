package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadSpecBytes_LocalFile(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "api.yaml")
	if err := os.WriteFile(path, []byte("openapi: 3.0.0"), 0o600); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	data, ct, err := loadSpecBytes(context.Background(), path, remoteSpecOptions{})
	if err != nil {
		t.Fatalf("loadSpecBytes local file: %v", err)
	}
	if string(data) != "openapi: 3.0.0" {
		t.Errorf("got data %q", data)
	}
	if ct != "" {
		t.Errorf("local file should have empty content type, got %q", ct)
	}
}

func TestLoadSpecBytes_MissingLocalFile(t *testing.T) {
	_, _, err := loadSpecBytes(context.Background(), "/nonexistent/api.yaml", remoteSpecOptions{})
	if err == nil || !strings.Contains(err.Error(), "failed to read spec") {
		t.Fatalf("expected file-read error, got %v", err)
	}
}
