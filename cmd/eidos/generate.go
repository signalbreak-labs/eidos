package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"

	"github.com/spf13/cobra"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/generator"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/pipeline"
	"github.com/signalbreak-labs/eidos/pkg/specsource"
)

type generateFlags struct {
	// Spec is the path to the OpenAPI specification file, or an http(s) URL
	// that is fetched with the safeguards of pkg/specsource (https only by
	// default, SSRF guard, size and time limits, credentials only from
	// environment variables). For
	// reproducible generation, pin a remote spec: commit the downloaded copy or
	// use a versioned spec URL — the remote document is not pinned across runs.
	spec string

	// Output is the target directory for the generated provider.
	output string

	// Config is the path to a generator.yaml overrides file.
	config string

	// DryRun prints a preview of the generated files without writing them.
	dryRun bool

	// DryRunOutput is the path to write the dry-run summary (JSON or text).
	dryRunOutput string

	// GenerateConfig writes a starter generator.yaml into the output directory.
	generateConfig bool

	// Force allows --generate-config to overwrite an existing generator.yaml.
	force bool

	// ProviderName is the provider name to use when writing a starter config.
	providerName string

	// GenerateTerraformTests emits native .tftest.hcl files in the output.
	generateTerraformTests bool

	// NoUsePutAsCreate records the PUT-as-create kill-switch in a starter
	// generator.yaml emitted by --generate-config. Default-on otherwise.
	noUsePutAsCreate bool

	// SkipBuild drops the build/CI/release scaffolding files (GNUmakefile,
	// .goreleaser.yml, .github/workflows/release.yml,
	// terraform-registry-manifest.json) from the generation output. Mirrors the
	// generation.skip_build config key; the flag wins when both are set.
	skipBuild bool

	// OnlyBuild inverts the selection: emit only the build/CI/release
	// scaffolding files and nothing else. Useful for checking in the release
	// scaffolding once while the provider code is regenerated dynamically in
	// CI. Mutually exclusive with --skip-build. Requires --output unless
	// --dry-run, like the normal write path.
	onlyBuild bool

	// DynamicRelease opts into also generating a
	// .github/workflows/regenerate-and-release.yml that regenerates the provider
	// from its spec and publishes a release using the eidos CI image. Mirrors
	// generation.dynamic_release.enabled; the flag wins when both are set.
	dynamicRelease bool

	// remote carries the opt-in remote --spec options (URL fetch + auth).
	remote remoteSpecFlags
}

func newGenerateCmd() *cobra.Command {
	flags := &generateFlags{}

	cmd := &cobra.Command{
		Use:   "generate",
		Short: "Generate a Terraform provider from an OpenAPI specification",
		Long: `Runs the Eidos generation pipeline to turn an OpenAPI spec into a
Terraform provider. Use --dry-run to preview what would be generated.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return recoverCommand(cmd, func() error { return runGenerate(cmd, flags) })
		},
	}

	cmd.Flags().StringVar(&flags.spec, "spec", "", "Path to OpenAPI spec file (JSON or YAML), or an http(s) URL to fetch. Optional when --config points to a generator.yaml with a spec.path; the CLI flag takes precedence")
	cmd.Flags().StringVar(&flags.output, "output", "", "Output directory for generated provider")
	cmd.Flags().StringVar(&flags.config, "config", "", "Path to generator.yaml overrides file")
	cmd.Flags().BoolVar(&flags.dryRun, "dry-run", false, "Run the full pipeline without writing files; print a summary")
	cmd.Flags().StringVar(&flags.dryRunOutput, "dry-run-output", "", "Path to write the dry-run summary (JSON or text)")
	cmd.Flags().BoolVar(&flags.generateConfig, "generate-config", false, "Write a starter generator.yaml into the output directory")
	cmd.Flags().BoolVar(&flags.force, "force", false, "Overwrite an existing generator.yaml when used with --generate-config, generated provider files in write mode, or any existing file with --dry-run-output. Write mode also deletes unmodified files of the previous run that are no longer generated")
	cmd.Flags().StringVar(&flags.providerName, "provider-name", "", "Provider name for the starter config when used with --generate-config (defaults to the spec title)")
	cmd.Flags().BoolVar(&flags.generateTerraformTests, "generate-terraform-tests", false, "Generate native Terraform .tftest.hcl files. Mirrors generate_terraform_tests.")
	cmd.Flags().BoolVar(&flags.noUsePutAsCreate, "no-use-put-as-create", false,
		"With --generate-config, emit use_put_as_create: false (kill-switch). By default the starter config records use_put_as_create: true, so an instance-path PUT with no collection POST is used as the Create (upsert).")
	cmd.Flags().BoolVar(&flags.skipBuild, "skip-build", false,
		"Skip the build/CI/release files (GNUmakefile, .goreleaser.yml, .github/workflows/release.yml, terraform-registry-manifest.json). Mirrors generation.skip_build.")
	cmd.Flags().BoolVar(&flags.onlyBuild, "only-build", false,
		"Generate only the build/CI/release files (GNUmakefile, .goreleaser.yml, .github/workflows/release.yml, terraform-registry-manifest.json) and nothing else. --dynamic-release additionally adds .github/workflows/regenerate-and-release.yml and .gitignore. Mutually exclusive with --skip-build; overrides generation.skip_build.")
	cmd.Flags().BoolVar(&flags.dynamicRelease, "dynamic-release", false,
		"Also generate .github/workflows/regenerate-and-release.yml: a workflow that regenerates the provider from its spec and publishes a release using the eidos CI image. Mirrors generation.dynamic_release.enabled.")
	flags.remote.register(cmd)

	// --spec is NOT marked required: when --config supplies a generator.yaml
	// with a spec.path, the spec is read from the config. runGenerate fails
	// loud when neither --spec nor a config spec.path is present.
	return cmd
}

// printConfigWarnings surfaces non-fatal config validation warnings (both
// schema and operation set on an override, env-var collisions). cfg.Warnings
// carries yaml:"-" so a generator.yaml round-trip cannot hold them; without
// this they would be written by config.Validate and immediately lost.
func printConfigWarnings(cmd *cobra.Command, cfg *config.Config) {
	if cfg == nil {
		return
	}
	for _, w := range cfg.Warnings {
		printDiagnostic(cmd.ErrOrStderr(), diagnostics.Diagnostic{
			Severity: diagnostics.Warning,
			Summary:  w,
		})
	}
}

// recoverCommand converts a panic in a command's RunE body into a returned
// error, so a bug in the generation pipeline fails the CLI with a clean
// non-zero exit (Cobra prints the error) plus a logged stack trace instead of
// crashing the process mid-run. The generator already converts its own panics
// into render errors (renderFileSafely); this is the outer safety net for any
// other panic in the command path.
func recoverCommand(cmd *cobra.Command, run func() error) (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "eidos: internal panic in %q:\n%v\n%s\n", cmd.Name(), rec, debug.Stack()) //nolint:errcheck // best-effort panic log to stderr; the converted error is what matters
			err = fmt.Errorf("internal error in %q: %v", cmd.Name(), rec)
		}
	}()
	return run()
}

func runGenerate(cmd *cobra.Command, flags *generateFlags) error {
	if err := validateDryRunOutput(flags.dryRunOutput, flags.dryRun); err != nil {
		return err
	}
	if flags.onlyBuild && flags.skipBuild {
		return fmt.Errorf("--only-build and --skip-build are mutually exclusive")
	}
	if !flags.generateConfig {
		for _, name := range []string{"provider-name", "no-use-put-as-create"} {
			if cmd.Flags().Changed(name) {
				return fmt.Errorf("--%s only applies to the starter config and requires --generate-config; use provider.name or use_put_as_create in generator.yaml for generation", name)
			}
		}
	}

	// The config is loaded before the spec so a remote --spec fetch can honor
	// the generator.yaml spec.auth section (CLI flags override it).
	cfg, err := loadGeneratorConfig(cmd.Context(), flags.config)
	if err != nil {
		return err
	}
	printConfigWarnings(cmd, cfg)

	spec, err := resolveGenerateSpec(cmd, flags, cfg)
	if err != nil {
		return err
	}

	// In non-dry-run --generate-config mode, handleGenerateConfig builds its
	// own IR from the spec. Building the provider IR here too would parse the
	// spec twice, so defer the main build until after the starter-config path
	// has had a chance to short-circuit.
	if flags.generateConfig {
		if cfg != nil {
			printDiagnostic(cmd.ErrOrStderr(), diagnostics.Diagnostic{
				Severity: diagnostics.Warning,
				Summary:  "--config does not affect the starter config",
				Detail:   "The starter config is derived from the spec alone; only the spec section of the --config file is used, to find the spec.",
			})
		}
		done, err := handleGenerateConfig(cmd, flags, spec)
		if err != nil {
			return err
		}
		if done {
			return nil
		}
	}

	// --output is required for full (non-dry-run) generation. Validate it before
	// running the expensive IR pipeline so a missing flag fails fast instead of
	// after all the parse/transform/generate work. The dry-run and
	// --generate-config short-circuit paths above do not need --output.
	if !flags.dryRun && flags.output == "" {
		return fmt.Errorf("--output is required for full provider generation")
	}

	provider, version, genDiags, err := pipeline.BuildProviderIRContext(cmd.Context(), spec.source(), cfg)
	if err != nil {
		return failBuildProviderIR(cmd, genDiags, err)
	}
	// Error-severity diagnostics (e.g. duplicate construct names from colliding
	// operationIds) mean the spec cannot be generated as-is; fail before the
	// generator runs so the user sees the actionable diagnostic rather than a
	// downstream "duplicate output path" error.
	if genDiags.HasErrors() {
		return failBuildProviderIR(cmd, genDiags, fmt.Errorf("spec cannot be generated: the provider IR contains error diagnostics (see above)"))
	}

	provider, filterDiags, err := generator.FilterFromConfig(provider, cfg)
	if err != nil {
		return err
	}
	genDiags = append(genDiags, filterDiags...)

	// Surface Terraform platform size-limit diagnostics (warning as the
	// estimated serialized schema approaches the 64 MiB GetProviderSchema cap)
	// alongside the pipeline diagnostics. Description truncation — the lever for
	// a provider over the cap — is applied before the check so a configured
	// limit brings the provider under the cap within this run; generator.Run
	// re-applies both (truncation is idempotent) and enforces the hard cap.
	limits := limitsFromConfig(cfg)
	generator.ApplyDescriptionLimit(provider, generator.EffectiveDescriptionLimit(limits))
	genDiags = append(genDiags, generator.CheckProviderSchemaSize(provider, limits)...)
	if genDiags.HasErrors() {
		return failBuildProviderIR(cmd, genDiags, fmt.Errorf("spec cannot be generated: the provider IR contains error diagnostics (see above)"))
	}

	mode := generator.ModeWrite
	if flags.dryRun {
		mode = generator.ModeRecord
	}

	collectOpts := collectOptionsFor(cfg, flags)
	if err := recordSpec(&collectOpts, spec, flags.output, formatFromVersion(version)); err != nil {
		return err
	}
	genDiags = append(genDiags, generator.DynamicReleaseDiagnostics(cfg, collectOpts)...)
	// The generator re-emits a canonical generator.yaml from the IR (round-trip
	// reproducibility). When --output is the same directory as the input --config,
	// that emitted file would clobber the user's hand-written source-of-truth
	// config. Detect the collision and skip the emitted config, warning so the
	// user knows the canonical config was withheld rather than silently dropped.
	// The non-collision case still writes the canonical config into the
	// output directory.
	if collides, err := configOutputCollidesWithInput(flags.config, flags.output); err != nil {
		return err
	} else if collides {
		collectOpts.IncludeConfig = false
		//nolint:errcheck // best-effort warning to stderr; I/O failure is not actionable here.
		fmt.Fprintf(cmd.ErrOrStderr(),
			"warning: skipping generated generator.yaml because --output would overwrite the input --config %q;"+
				" the round-trip canonical config is not written. Use a separate --output directory to retain it.\n",
			flags.config)
	}

	// Last chance to stop: the write itself is quick and all-or-nothing.
	if err := cmd.Context().Err(); err != nil {
		return err
	}
	files, err := generator.Run(provider, generator.Options{
		Mode:           mode,
		OutputDir:      flags.output,
		CollectOptions: collectOpts,
		Force:          flags.force,
		Limits:         limitsFromConfig(cfg),
		Report:         func(d diagnostics.Diagnostic) { genDiags = append(genDiags, d) },
	})
	if err != nil {
		// The pipeline diagnostics often explain the failure (or are the only
		// warnings the user will see for this spec), so print them here too.
		return failBuildProviderIR(cmd, genDiags, fmt.Errorf("generation failed: %w", err))
	}

	return writeGenerateSummary(cmd, flags, spec.ref, provider, files, genDiags)
}

// limitsFromConfig returns the generator.yaml limits: section, or nil when no
// config is in play (the generator then applies its built-in Terraform
// platform defaults).
func limitsFromConfig(cfg *config.Config) *config.LimitsConfig {
	if cfg == nil {
		return nil
	}
	return cfg.Limits
}

// collectOptionsFor returns the options for a run: those of the config, with
// the CLI flags applied on top. --only-build short-circuits to exactly the
// build/CI/release files, overriding every other selection; the full
// parse→transform pipeline still runs because the scaffolding is templated from
// BuildConfig, which is derived from the provider name.
func collectOptionsFor(cfg *config.Config, flags *generateFlags) generator.CollectOptions {
	opts := generator.CollectOptionsFromConfig(cfg)
	if flags.generateTerraformTests {
		opts.IncludeTerraformTests = true
	}
	if flags.skipBuild {
		opts.IncludeBuild = false
	}
	if flags.dynamicRelease {
		opts.IncludeDynamicRelease = true
	}
	if flags.onlyBuild {
		// OnlyBuild emits exactly the build/CI/release scaffolding and nothing
		// else, but still honors an opted-in dynamic release workflow and an
		// explicit sign_release opt-out.
		return generator.CollectOptions{
			OnlyBuild:              true,
			IncludeDynamicRelease:  opts.IncludeDynamicRelease,
			DynamicReleaseImage:    opts.DynamicReleaseImage,
			DynamicReleaseSpecPath: opts.DynamicReleaseSpecPath,
			SignRelease:            opts.SignRelease,
			RegistryNamespace:      opts.RegistryNamespace,
		}
	}
	return opts
}

// recordSpec makes the generated generator.yaml and the dynamic-release workflow
// name the spec, if the config does not and it is also there for whoever uses
// them: it is below the output directory, or a URL. A path to another place
// would only work on this machine, and differ between machines.
func recordSpec(opts *generator.CollectOptions, spec specInput, outputDir, format string) error {
	path, err := spec.pathBelow(outputDir)
	if err != nil || path == "" {
		return err
	}
	if opts.BaseConfig == nil || opts.BaseConfig.Spec.Path == "" {
		var base config.Config
		if opts.BaseConfig != nil {
			base = *opts.BaseConfig
		}
		base.Spec.Path, base.Spec.Format = path, format
		opts.BaseConfig = &base
		if strings.TrimSpace(opts.DynamicReleaseSpecPath) == "" {
			opts.DynamicReleaseSpecPath = path
		}
	}
	return nil
}

// configOutputCollidesWithInput reports whether the generator-emitted
// generator.yaml (written to <outputDir>/generator.yaml) would overwrite the
// user's input --config file. The emitted config is a round-trip canonical
// re-serialization of the IR; when it lands on the input path it clobbers the
// user's hand-written source-of-truth config.
//
// Returns false when either path is empty (no input config, or no write target
// such as a dry-run without --output), so those paths keep emitting/listing the
// canonical config. The files are compared by identity, not just by path, so
// symlinked directories and case-insensitive filesystems are recognized.
func configOutputCollidesWithInput(configPath, outputDir string) (bool, error) {
	if configPath == "" || outputDir == "" {
		return false, nil
	}
	absConfig, err := filepath.Abs(configPath)
	if err != nil {
		return false, fmt.Errorf("failed to resolve config path %q: %w", configPath, err)
	}
	absOutput, err := filepath.Abs(outputDir)
	if err != nil {
		return false, fmt.Errorf("failed to resolve output directory %q: %w", outputDir, err)
	}
	emitted := filepath.Join(absOutput, "generator.yaml")
	if absConfig == emitted {
		return true, nil
	}
	emittedInfo, emittedErr := os.Stat(emitted)
	configInfo, configErr := os.Stat(absConfig)
	if emittedErr != nil || configErr != nil {
		// A file that does not exist cannot be the other one.
		return false, nil
	}
	return os.SameFile(emittedInfo, configInfo), nil
}

// resolveGenerateSpec resolves the spec source for a generation run. --spec is
// optional when --config supplies a generator.yaml with a spec.path; the CLI
// flag takes precedence (consistent with spec.auth, which CLI flags also
// override). Fail loud when neither is set rather than silently producing
// nothing.
func resolveGenerateSpec(cmd *cobra.Command, flags *generateFlags, cfg *config.Config) (specInput, error) {
	ref := flags.spec
	if ref == "" && cfg != nil {
		ref = resolveConfigSpecPath(flags.config, strings.TrimSpace(cfg.Spec.Path))
	}
	if ref == "" {
		return specInput{}, fmt.Errorf("--spec is required (or set spec.path in the generator.yaml passed via --config)")
	}
	return loadSpecInput(cmd.Context(), ref, flags.remote.options(cfg), cmd.ErrOrStderr())
}

func validateDryRunOutput(path string, dryRun bool) error {
	if path == "" {
		return nil
	}
	if !dryRun {
		return fmt.Errorf("--dry-run-output requires --dry-run")
	}
	if !filepath.IsLocal(path) {
		return fmt.Errorf("dry-run output path %q must be a relative path inside the current working directory", path)
	}
	return nil
}

func loadGeneratorConfig(ctx context.Context, configPath string) (*config.Config, error) {
	if configPath == "" {
		return nil, nil
	}
	cfgBytes, err := specsource.LoadConfig(ctx, configPath, specsource.Options{})
	if err != nil {
		return nil, err
	}
	cfg, err := config.LoadBytes(cfgBytes)
	if err != nil {
		return nil, fmt.Errorf("failed to load config %q: %w", configPath, err)
	}
	return cfg, nil
}

// handleGenerateConfig writes or previews the starter generator.yaml. It returns
// done=true when the command should stop after writing (non-dry-run), and
// done=false when generation should continue with the provider dry-run summary
// (dry-run mode).
func handleGenerateConfig(cmd *cobra.Command, flags *generateFlags, spec specInput) (bool, error) {
	outputPath, err := starterConfigPath(flags.output)
	if err != nil {
		return false, err
	}
	if flags.dryRun {
		return false, writeDryRunStarterConfigHint(cmd.OutOrStdout(), outputPath)
	}
	err = writeStarterConfig(cmd, spec, starterConfigOptions{
		outputPath:    outputPath,
		providerName:  flags.providerName,
		force:         flags.force,
		noPutAsCreate: flags.noUsePutAsCreate,
	})
	return err == nil, err
}

// failBuildProviderIR prints the pipeline diagnostics and wraps err so the
// caller returns a single error. It is shared by the build-failure and
// error-diagnostic paths so both surface the same actionable diagnostics.
func failBuildProviderIR(cmd *cobra.Command, genDiags diagnostics.Diagnostics, err error) error {
	for _, d := range genDiags {
		printDiagnostic(cmd.ErrOrStderr(), d)
	}
	return err
}

func printDiagnostic(w io.Writer, d diagnostics.Diagnostic) {
	//nolint:errcheck // diagnostic printing; I/O errors are best-effort
	fmt.Fprintln(w, d.String())
}

func starterConfigPath(outputDir string) (string, error) {
	if outputDir == "" {
		return filepath.Abs("generator.yaml")
	}
	info, err := os.Stat(outputDir)
	if err != nil {
		if os.IsNotExist(err) {
			return filepath.Abs(filepath.Join(outputDir, "generator.yaml"))
		}
		return "", fmt.Errorf("failed to validate output directory %q: %w", outputDir, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("output path %q is not a directory", outputDir)
	}
	return filepath.Abs(filepath.Join(outputDir, "generator.yaml"))
}

// writeStarterConfigHint prints the post-generation next-step message.
func writeStarterConfigHint(w io.Writer, outputPath, absSpec string) error {
	var msg bytes.Buffer
	fmt.Fprintf(&msg, "Wrote starter generator config to %s\n", outputPath)
	fmt.Fprintf(&msg, "Next: edit %s, then run 'eidos generate --config %s' (spec.path is read from the config; pass --spec %q to override)\n", outputPath, outputPath, absSpec)
	fmt.Fprint(&msg, "Specify --output <dir> to choose a target directory for the generated provider.\n")
	_, err := w.Write(msg.Bytes())
	return err
}

// writeDryRunStarterConfigHint prints the preview message when --generate-config
// is used with --dry-run, without writing the config to disk.
func writeDryRunStarterConfigHint(w io.Writer, outputPath string) error {
	_, err := fmt.Fprintf(w, "Would write starter generator config to %s\nRun the command again without --dry-run to write it.\n", outputPath)
	return err
}

func writeGenerateSummary(cmd *cobra.Command, flags *generateFlags, specPath string, provider *ir.ProviderIR, files []generator.FileEntry, genDiags diagnostics.Diagnostics) error {
	allDiags := genDiags
	for _, d := range allDiags {
		printDiagnostic(cmd.ErrOrStderr(), d)
	}

	summary := generator.NewSummary(provider, specPath, flags.config, files, allDiags)
	summary.Written = !flags.dryRun

	var output []byte
	var err error
	if flags.dryRunOutput != "" && strings.EqualFold(filepath.Ext(flags.dryRunOutput), ".json") {
		output, err = generator.FormatJSON(summary)
		if err != nil {
			return fmt.Errorf("failed to format dry-run summary: %w", err)
		}
	} else {
		output = []byte(generator.FormatText(summary))
	}

	if flags.dryRunOutput != "" {
		return writeDryRunOutput(flags.dryRunOutput, output, flags.force)
	}

	_, err = cmd.OutOrStdout().Write(output)
	return err
}

// writeDryRunOutput writes the summary to path, which is relative to the
// working directory. The write goes through os.Root, so a symlink cannot lead
// it out of that directory. An existing file is only replaced if it is an
// earlier summary, unless force is set.
func writeDryRunOutput(path string, summary []byte, force bool) (err error) {
	cwd, err := os.OpenRoot(".")
	if err != nil {
		return fmt.Errorf("failed to write dry-run output: %w", err)
	}
	defer func() { _ = cwd.Close() }() //nolint:errcheck // directory handle; nothing to flush

	if !force {
		existing, err := cwd.ReadFile(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("failed to write dry-run output: %w", err)
		}
		if err == nil && !isDryRunSummary(existing) {
			return fmt.Errorf("refusing to overwrite %s, which is not a dry-run summary; pass --force to overwrite", path)
		}
	}
	if dir := filepath.Dir(path); dir != "." {
		if err := cwd.MkdirAll(dir, 0o750); err != nil {
			return fmt.Errorf("failed to create dry-run output directory: %w", err)
		}
	}
	if err := cwd.WriteFile(path, summary, 0o600); err != nil {
		return fmt.Errorf("failed to write dry-run output: %w", err)
	}
	return nil
}

// isDryRunSummary reports whether data is empty or looks like an earlier
// summary in either format.
func isDryRunSummary(data []byte) bool {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.HasPrefix(trimmed, []byte(generator.DryRunSummaryTitle)) {
		return true
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return false
	}
	for _, key := range []string{"counts", "files", "diagnostics"} {
		if _, ok := fields[key]; !ok {
			return false
		}
	}
	return true
}
