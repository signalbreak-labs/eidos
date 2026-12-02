package main

import (
	"fmt"
	"log/slog"

	mcp_sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/signalbreak-labs/eidos/pkg/mcp"
)

func newMCPCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "mcp",
		Short: "Start the Eidos MCP server",
		Long: `Starts a Model Context Protocol server over stdio that advertises
seven tools: eidos_generate_config (scaffold a starter generator.yaml from an
OpenAPI specification), eidos_inspect (IR preview with per-resource CRUD
completeness), eidos_generate (run the pipeline, optionally writing the
provider), eidos_validate_schemas (framework-validity of generated schemas),
eidos_override_preview (IR after generator.yaml overrides with a per-entry
match report), eidos_lookup (forward/reverse operation and schema lookup), and
eidos_suggest_resources (CRUD grouping gaps as ready-to-paste
resource_overrides).

Tool arguments can name local files and https URLs, and eidos_generate writes
to any directory you can write to.

One tool call at a time uses the generation pipeline; others wait for it. The
verify step of eidos_generate ("go mod tidy" and "go build ./...", at most 5
minutes) does not hold up other calls. Log messages go to stderr.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			server := mcp.NewServer(cliVersion(), slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelWarn})))
			if err := server.Run(cmd.Context(), &mcp_sdk.StdioTransport{}); err != nil {
				return fmt.Errorf("mcp server failed: %w", err)
			}
			return nil
		},
	}
}
