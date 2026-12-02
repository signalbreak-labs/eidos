// Package pipeline turns an OpenAPI document (plus an optional generator.yaml
// config) into the ir.ProviderIR the generator renders.
//
// It is the single orchestration layer shared by every entry point: the CLI
// (eidos generate, eidos generate-config), the HTTP API (pkg/api) and the MCP
// server (pkg/mcp). It owns the stages between the parser and the generator —
// document loading, version conversion, validation, operation filtering, CRUD
// grouping, construct classification, generator.yaml overrides and the
// provider-wide IR passes — and delegates the mechanics of each stage to
// pkg/parser and pkg/transformer.
package pipeline
