package main

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/parser"
	"github.com/signalbreak-labs/eidos/pkg/pipeline"
)

type generateConfigFlags struct {
	spec             string
	output           string
	providerName     string
	force            bool
	noUsePutAsCreate bool
	remote           remoteSpecFlags
}

func newGenerateConfigCmd() *cobra.Command {
	flags := &generateConfigFlags{}

	cmd := &cobra.Command{
		Use:   "generate-config",
		Short: "Generate a starter generator.yaml from an OpenAPI specification",
		Long: `Produces a starter generator.yaml configuration file from the supplied
OpenAPI spec path. The emitted file is a scaffold that can be edited to add
custom overrides and rename resources before running eidos generate.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return recoverCommand(cmd, func() error { return runGenerateConfig(cmd, flags) })
		},
	}

	cmd.Flags().StringVar(&flags.spec, "spec", "", "Path to OpenAPI spec file (JSON or YAML), or an http(s) URL to fetch (required)")
	cmd.Flags().StringVar(&flags.output, "output", "generator.yaml", "Path to write the starter generator.yaml")
	cmd.Flags().StringVar(&flags.providerName, "provider-name", "", "Provider name to use in the generated config (defaults to the spec title)")
	cmd.Flags().BoolVar(&flags.force, "force", false, "Overwrite an existing output file")
	cmd.Flags().BoolVar(&flags.noUsePutAsCreate, "no-use-put-as-create", false,
		"Emit use_put_as_create: false (kill-switch). By default the generated config records use_put_as_create: true, so an instance-path PUT with no collection POST is used as the Create (upsert).")
	flags.remote.register(cmd)

	mustMarkFlagRequired(cmd, "spec")

	return cmd
}

func runGenerateConfig(cmd *cobra.Command, flags *generateConfigFlags) error {
	spec, err := loadSpecInput(cmd.Context(), flags.spec, flags.remote.options(nil), cmd.ErrOrStderr())
	if err != nil {
		return err
	}

	output := flags.output
	if output == "" {
		output = "generator.yaml"
	}
	absOutput, err := filepath.Abs(output)
	if err != nil {
		return fmt.Errorf("failed to resolve output path: %w", err)
	}

	return writeStarterConfig(cmd, spec, starterConfigOptions{
		outputPath:    absOutput,
		providerName:  flags.providerName,
		force:         flags.force,
		noPutAsCreate: flags.noUsePutAsCreate,
	})
}

// starterConfigOptions holds what the two commands that write a starter config
// (generate-config and generate --generate-config) can set.
type starterConfigOptions struct {
	// outputPath is the absolute path of the file to write.
	outputPath string
	// providerName overrides the name derived from the spec title.
	providerName string
	force        bool
	// noPutAsCreate builds the config with PUT-as-create inference off and
	// records that in it (the kill-switch). Inference is on by default.
	noPutAsCreate bool
}

// writeStarterConfig writes a starter config for spec and prints its
// diagnostics and the next step. Diagnostics are printed even when the write is
// refused, since they are the reason.
func writeStarterConfig(cmd *cobra.Command, spec specInput, opts starterConfigOptions) error {
	diags, err := writeStarterConfigFile(cmd.Context(), spec, opts)
	for _, d := range diags {
		printDiagnostic(cmd.ErrOrStderr(), d)
	}
	if err != nil {
		return err
	}
	return writeStarterConfigHint(cmd.OutOrStdout(), opts.outputPath, spec.name)
}

func writeStarterConfigFile(ctx context.Context, spec specInput, opts starterConfigOptions) (diagnostics.Diagnostics, error) {
	cfg, version, convertDiags, err := pipeline.GenerateStarterConfig(ctx, spec.source(), pipeline.StarterOptions{
		ProviderName:       opts.providerName,
		DisablePutAsCreate: opts.noPutAsCreate,
	})
	if err != nil {
		return convertDiags, fmt.Errorf("failed to generate starter config: %w", err)
	}
	// A starter config is never written from a spec that carries error-severity
	// diagnostics (duplicate operationIds, unsupported constructs): the emitted
	// file would be a partial-validity scaffold that misrepresents the IR. This
	// mirrors the MCP generate-config tool.
	if convertDiags.HasErrors() {
		return convertDiags, fmt.Errorf("refusing to write starter config: spec has error-severity diagnostics")
	}

	cfg.Spec = config.SpecConfig{
		Path:   spec.recordedPath(opts.outputPath),
		Format: formatFromVersion(version),
	}

	// Surface config validation warnings (both-schema-and-operation set, env-var
	// collisions) as diagnostics. cfg.Warnings carries yaml:"-" json:"-" so the
	// generated file cannot hold them; without this they would be written by
	// config.Validate and immediately lost.
	for _, w := range cfg.Warnings {
		convertDiags = append(convertDiags, diagnostics.Diagnostic{
			Severity: diagnostics.Warning,
			Summary:  w,
		})
	}

	data, err := yaml.Marshal(cfg)
	if err != nil {
		return convertDiags, fmt.Errorf("failed to marshal starter config: %w", err)
	}

	if err := config.WriteStarterGeneratorConfigBytes(opts.outputPath, data, opts.force); err != nil {
		return convertDiags, err
	}
	return convertDiags, nil
}

func formatFromVersion(v parser.Version) string {
	switch v {
	case parser.Version2_0:
		return "openapi2"
	case parser.Version3_1:
		return "openapi31"
	default:
		return "openapi3"
	}
}
