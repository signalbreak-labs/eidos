package pipeline

import (
	"context"
	"fmt"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/generator"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/parser"
)

// StarterOptions configures GenerateStarterConfig. The zero value derives
// everything from the spec.
type StarterOptions struct {
	// ProviderName overrides the provider name derived from the spec title.
	ProviderName string
	// DisablePutAsCreate turns off PUT-as-create inference, for the overrides
	// in the config as well as for later runs that use it.
	DisablePutAsCreate bool
	// SkipOperations and IncludeOperations filter the operations the config
	// covers. They are also recorded in the config.
	SkipOperations    []string
	IncludeOperations []string
}

// GenerateStarterConfig builds a ProviderIR from an OpenAPI document and
// returns a validated generator.yaml Config for it. It is the single source of
// starter configs for the CLI and the MCP server.
//
// The options are applied to the IR as well as recorded on the Config, so the
// overrides in the Config always match its settings, and using it with
// `eidos generate` gives the same provider.
//
// The returned diagnostics are those of the build. Callers should surface them,
// and check them for errors, even when err is nil.
func GenerateStarterConfig(ctx context.Context, src Source, opts StarterOptions) (*config.Config, parser.Version, diagnostics.Diagnostics, error) {
	usePutAsCreate := !opts.DisablePutAsCreate
	preview, version, diags, err := BuildProviderIRContext(ctx, src, &config.Config{
		UsePutAsCreate:    &usePutAsCreate,
		SkipOperations:    opts.SkipOperations,
		IncludeOperations: opts.IncludeOperations,
	})
	if err != nil {
		return nil, version, diags, err
	}
	if name := strings.TrimSpace(opts.ProviderName); name != "" {
		preview.Name = name
		preview.FullName = "terraform-provider-" + name
		preview.TypeName = name
	}
	cfg, err := StarterConfigFromIR(preview)
	if err != nil {
		return nil, version, diags, err
	}
	cfg.UsePutAsCreate = &usePutAsCreate
	cfg.SkipOperations = opts.SkipOperations
	cfg.IncludeOperations = opts.IncludeOperations
	return cfg, version, diags, nil
}

// StarterConfigFromIR returns the starter generator.yaml for an IR that has
// already been built. Settings with a non-obvious default (PUT-as-create
// inference and release signing) are written out, so the file shows them as
// something to change.
func StarterConfigFromIR(preview *ir.ProviderIR) (*config.Config, error) {
	cfg, err := generator.GenerateConfig(*preview)
	if err != nil {
		return nil, fmt.Errorf("failed to generate starter config: %w", err)
	}
	enabled := true
	cfg.UsePutAsCreate = &enabled
	cfg.SignRelease = &enabled
	return cfg, nil
}
