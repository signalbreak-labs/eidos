package mcp

import (
	"log/slog"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

// NewServer returns an MCP server that advertises the eidos tools:
// eidos_generate_config, eidos_inspect, eidos_generate, eidos_validate_schemas,
// eidos_override_preview, eidos_lookup and eidos_suggest_resources. It can be
// connected to a reference MCP host or run over stdio by the command wiring in
// cmd/eidos. The SDK reports its problems (invalid tool definitions, session
// errors) to logger.
func NewServer(version string, logger *slog.Logger) *sdkmcp.Server {
	server := sdkmcp.NewServer(
		&sdkmcp.Implementation{Name: "eidos", Version: version},
		&sdkmcp.ServerOptions{Logger: logger},
	)

	sdkmcp.AddTool(server, GenerateConfigTool(), HandleGenerateConfig)
	sdkmcp.AddTool(server, InspectTool(), HandleInspect)
	sdkmcp.AddTool(server, GenerateTool(), HandleGenerate)
	sdkmcp.AddTool(server, ValidateSchemasTool(), HandleValidateSchemas)
	sdkmcp.AddTool(server, OverridePreviewTool(), HandleOverridePreview)
	sdkmcp.AddTool(server, LookupTool(), HandleLookup)
	sdkmcp.AddTool(server, SuggestResourcesTool(), HandleSuggestResources)

	return server
}
