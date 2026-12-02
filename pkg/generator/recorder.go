// Package generator emits Terraform provider source code, documentation, tests,
// and release artifacts.
//
// The recorder types in this file implement the "record mode" used by dry-run
// and other preview paths. In record mode the generator plans every file it
// would write and returns a deterministic list of {path, reason} entries
// without touching the filesystem.
package generator

import (
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/naming"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// FileEntry describes a single file the generator intends to emit.
type FileEntry struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// Mode controls whether the generator writes files to disk or only records the
// files it would create.
type Mode int

const (
	// ModeRecord collects the planned file list without writing anything to disk.
	// This is the mode used by dry-run and other preview paths.
	ModeRecord Mode = iota
	// ModeWrite emits files to disk. It requires a non-empty OutputDir and
	// refuses to overwrite existing files unless Force is set.
	ModeWrite
)

// Options configures a single generation run.
type Options struct {
	// Mode selects record-only or write-to-disk behavior.
	Mode Mode
	// OutputDir is the target directory for emitted files in write mode.
	OutputDir string
	// Force allows write mode to overwrite existing files. When false (the
	// default), write mode refuses to overwrite any path that already exists.
	Force bool
	// CollectOptions controls which optional files are included in the plan.
	CollectOptions
	// Limits carries the generator.yaml limits: section (schema/docs/description
	// caps). Nil uses the built-in Terraform platform defaults: generation
	// refuses a provider whose estimated serialized schema exceeds the cap, and
	// write mode refuses docs/ markdown files over the Registry's per-document
	// limit.
	Limits *config.LimitsConfig
	// Report, when set, receives the non-fatal diagnostics of a write-mode run:
	// the stale files that were deleted, and the ones that were kept because
	// eidos could not prove they are its own unmodified output.
	Report func(diagnostics.Diagnostic)
}

// report passes diags to the Report callback, if there is one.
func (o *Options) report(diags ...diagnostics.Diagnostic) {
	if o.Report == nil {
		return
	}
	for _, d := range diags {
		o.Report(d)
	}
}

// buildConfig returns the build configuration of the provider. Record and write
// mode share it, so that a dry run renders exactly what write mode does.
func (o *Options) buildConfig(provider *ir.ProviderIR) BuildConfig {
	cfg := BuildConfigFromIR(provider)
	// The provider.namespace generator.yaml key (or the repository owner it
	// resolves from) overrides the IR-derived default so the README and build
	// scaffolding advertise the registry address the provider actually lives at.
	if ns := strings.TrimSpace(o.RegistryNamespace); ns != "" {
		cfg.Namespace = ns
	}
	if o.BaseConfig != nil {
		cfg.Metadata = o.BaseConfig.Provider
	}
	return cfg
}

// Run executes the generator for the supplied ProviderIR. In ModeRecord it
// returns the deterministic list of {path, reason} entries that would be
// written without creating any files; it renders them all, so it fails for
// every provider that ModeWrite cannot generate. In ModeWrite it emits the files to disk
// and returns the list of entries actually written, built from the files
// passed to Harness.Generate rather than re-running the record-mode collector:
// the returned plan matches disk by construction, so a future optional
// file added to FilesForProviderIR but not the collector is surfaced as a
// written file (with an empty reason) instead of being silently missing.
//
// A ModeWrite run is all-or-nothing: every file is rendered and every conflict
// is checked before the first write, and a write that fails part-way is rolled
// back.
//
// In ModeWrite Run also maintains an internal bookkeeping manifest
// (.eidos-generated.json) at the output root and, when opts.Force is set,
// deletes the files a previous write-mode run recorded that the current run no
// longer produces, provided they are unchanged since eidos wrote them. The
// manifest is deliberately excluded from the returned plan and from record-mode
// collection: it is generator state, not a provider deliverable.
func Run(provider *ir.ProviderIR, opts Options) ([]FileEntry, error) {
	// Refuse to generate a provider whose estimated serialized schema
	// cannot pass `terraform init` (the CLI caps GetProviderSchema responses at
	// 64 MiB). Both record and write modes enforce the cap so a dry run fails
	// the same way a write would. Description truncation (the lever) is applied
	// before the check so a configured limit can bring a provider back under
	// the cap within a single run; it is an explicit author choice recorded in
	// generator.yaml and needs no separate diagnostic.
	ApplyDescriptionLimit(provider, EffectiveDescriptionLimit(opts.Limits))
	if sizeDiags := CheckProviderSchemaSize(provider, opts.Limits); sizeDiags.HasErrors() {
		return nil, fmt.Errorf("%s", sizeDiags)
	}
	switch opts.Mode {
	case ModeRecord:
		if err := checkRenders(provider, opts); err != nil {
			return nil, err
		}
		return CollectFromProviderIR(provider, opts.CollectOptions), nil
	case ModeWrite:
		// Validate the cheap precondition before building the full file set:
		// FilesForProviderIR renders every generated file, which is wasted work
		// when OutputDir is empty and we would reject immediately anyway.
		if opts.OutputDir == "" {
			return nil, fmt.Errorf("write mode requires a non-empty OutputDir")
		}
		cfg := opts.buildConfig(provider)
		files, err := FilesForProviderIR(provider, cfg, opts.CollectOptions)
		if err != nil {
			return nil, fmt.Errorf("prepare files for write mode: %w", err)
		}
		var stale staleFiles
		h := Harness{
			OutputDir:        opts.OutputDir,
			RefuseOverwrite:  !opts.Force,
			MaxDocsFileBytes: EffectiveDocsFileLimit(opts.Limits),
			plan: func(rendered []outputWrite) ([]outputWrite, []string, error) {
				manifest, found, err := planManifest(opts, rendered)
				stale = found
				return append(rendered, manifest), found.remove, err
			},
		}
		if err := h.Generate(files); err != nil {
			return nil, fmt.Errorf("write generated files: %w", err)
		}
		opts.report(stale.diagnostics()...)
		// Build the returned plan from the files actually written. Reasons come
		// from the record-mode plan so they stay identical to dry-run output
		// when record and write modes are in lockstep; a file that FilesForProviderIR
		// emits but the collector does not name is still returned (with an empty
		// reason), making any future drift visible instead of silently dropping
		// the file from the write-mode plan.
		return entriesFromFiles(files, CollectFromProviderIR(provider, opts.CollectOptions)), nil
	default:
		return nil, fmt.Errorf("unknown generator mode %d", opts.Mode)
	}
}

// entriesFromFiles builds the sorted FileEntry plan for the files actually
// written, looking up each file's reason from the record-mode plan. A written
// file with no matching plan entry keeps its path with an empty reason rather
// than being dropped, so a drift between FilesForProviderIR and the collector
// is visible in the returned plan instead of silently producing a plan that
// does not match disk.
func entriesFromFiles(files []File, plan []FileEntry) []FileEntry {
	reasonByPath := make(map[string]string, len(plan))
	for _, e := range plan {
		reasonByPath[e.Path] = e.Reason
	}
	entries := make([]FileEntry, 0, len(files))
	for _, f := range files {
		entries = append(entries, FileEntry{Path: f.Path, Reason: reasonByPath[f.Path]})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].Path < entries[j].Path
	})
	return entries
}

// Recorder collects planned file entries without writing them to disk. It is
// used when the generator runs in record mode (e.g. eidos generate --dry-run).
type Recorder struct {
	entries []FileEntry
	seen    map[string]struct{}
}

// NewRecorder returns an empty Recorder ready to collect file entries.
func NewRecorder() *Recorder {
	return &Recorder{seen: make(map[string]struct{})}
}

// Record adds a file entry to the recorder. Duplicate paths are ignored so the
// resulting list is deterministic and contains one entry per output path.
func (r *Recorder) Record(path, reason string) {
	if r == nil {
		return
	}
	if path == "" {
		return
	}
	if _, ok := r.seen[path]; ok {
		return
	}
	r.seen[path] = struct{}{}
	r.entries = append(r.entries, FileEntry{Path: path, Reason: reason})
}

// Entries returns the collected file entries in the order they were recorded.
// The returned slice is a copy; callers may modify it without affecting the
// recorder.
func (r *Recorder) Entries() []FileEntry {
	if r == nil {
		return nil
	}
	out := make([]FileEntry, len(r.entries))
	copy(out, r.entries)
	return out
}

// Sort orders the collected entries by path for stable output.
func (r *Recorder) Sort() {
	if r == nil {
		return
	}
	sort.SliceStable(r.entries, func(i, j int) bool {
		return r.entries[i].Path < r.entries[j].Path
	})
}

// CollectOptions configures the file list produced by CollectFromProviderIR.
type CollectOptions struct {
	// IncludeTests includes generated unit/acceptance test files.
	IncludeTests bool
	// IncludeTerraformTests includes generated .tftest.hcl files.
	IncludeTerraformTests bool
	// IncludeDocs includes generated Markdown documentation.
	IncludeDocs bool
	// IncludeExamples includes generated HCL example files.
	IncludeExamples bool
	// IncludeConfig emits a generator.yaml file in the output root.
	IncludeConfig bool
	// IncludeBuild emits the build/CI/release scaffolding files: GNUmakefile,
	// .goreleaser.yml, .github/workflows/release.yml, and
	// terraform-registry-manifest.json. These are templated from BuildConfig
	// (provider name, module path, release settings) and are independent of the
	// provider's constructs. When false, a full generation run omits them so a
	// regenerated provider does not touch hand-managed release scaffolding.
	IncludeBuild bool
	// OnlyBuild short-circuits collection to emit exactly the build/CI/release
	// scaffolding files and nothing else — not even the always-on core files
	// (go.mod, README.md, main.go, provider/client packages). This supports a
	// workflow where the provider code is regenerated dynamically in CI and the
	// release scaffolding is checked in once and managed separately. When true
	// it overrides every other Include* flag except IncludeDynamicRelease, which
	// is still honored so --only-build --dynamic-release emits the
	// regenerate-and-release workflow alongside the static scaffolding.
	// OnlyBuild does not imply IncludeBuild; it emits the scaffolding directly.
	OnlyBuild bool
	// IncludeDynamicRelease emits the generated
	// .github/workflows/regenerate-and-release.yml workflow that regenerates the
	// provider from its spec and publishes a release using the eidos CI image.
	// Opt-in (off by default). When true, DynamicReleaseImage and
	// DynamicReleaseSpecPath configure the workflow's image and spec path.
	IncludeDynamicRelease bool
	// DynamicReleaseImage is the eidos CI image the generated
	// regenerate-and-release workflow runs in. Empty means the emitter applies
	// its default.
	DynamicReleaseImage string
	// DynamicReleaseSpecPath is the spec path the generated workflow regenerates
	// from. Empty means the emitter applies its default.
	DynamicReleaseSpecPath string
	// SignRelease overrides the default-on GPG signing of release artifacts.
	// It mirrors the top-level sign_release generator.yaml field (a *bool): nil
	// means "unset" → keep the BuildConfigFromIR default (signed); an explicit
	// false opts out. Applied in FilesForProviderIR before releaseFiles and the
	// dynamic-release workflow are emitted.
	SignRelease *bool
	// GoModule mirrors the go_module generator.yaml section: the go directive,
	// toolchain line and minimum module versions written to the generated
	// go.mod. Nil keeps the built-in defaults.
	GoModule *config.GoModuleConfig
	// BaseConfig is the generator.yaml the current run consumed, if any. When
	// IncludeConfig emits a canonical generator.yaml into the output, its
	// input-only sections (spec:, generation:, provider metadata, client/
	// naming/security/limits, operation filters, feature toggles) are copied
	// from this config so the emitted file is a lossless round-trip instead of
	// silently dropping them. Nil (no --config) generates from the IR
	// alone, as before.
	BaseConfig *config.Config
	// RegistryNamespace overrides the Terraform Registry namespace in the
	// generated README and build scaffolding (BuildConfig.Namespace defaults
	// to the provider name). It carries the resolved provider.namespace — or
	// the repository owner when that key is unset — so the advertised
	// registry address points where the provider actually lives. Empty keeps
	// the IR-derived default.
	RegistryNamespace string
}

// DefaultCollectOptions returns the recommended collection options for a full
// generation run: tests, docs, examples, config, and build/CI/release files
// are enabled; native Terraform test files are disabled by default.
func DefaultCollectOptions() CollectOptions {
	return CollectOptions{
		IncludeTests:          true,
		IncludeTerraformTests: false,
		IncludeDocs:           true,
		IncludeExamples:       true,
		IncludeConfig:         true,
		IncludeBuild:          true,
	}
}

// CollectFromProviderIR walks a ProviderIR and records every file the generator
// would create for the provider. The returned entries are sorted by path and
// do not depend on the filesystem.
func CollectFromProviderIR(provider *ir.ProviderIR, opts CollectOptions) []FileEntry {
	rec := NewRecorder()
	// OnlyBuild short-circuits to exactly the build/CI/release scaffolding,
	// skipping the always-on core files so record and write modes emit the
	// same files. An opted-in dynamic release workflow is still recorded so
	// --only-build --dynamic-release stays in lockstep with write mode.
	if opts.OnlyBuild {
		collectBuildFiles(rec)
		if opts.IncludeDynamicRelease {
			rec.Record(".gitignore", "ignore regenerated provider files on the default branch")
			rec.Record(".github/workflows/regenerate-and-release.yml", "dynamic regenerate-and-release workflow (opt-in)")
		}
		rec.Sort()
		return rec.Entries()
	}
	collectProviderCore(rec, opts)
	provider = withUsableLists(provider)

	if provider != nil {
		for _, res := range provider.Resources {
			collectResourceFiles(rec, res, opts)
		}
		for _, ds := range provider.DataSources {
			collectDataSourceFiles(rec, ds, opts)
		}
		for _, act := range provider.Actions {
			collectActionFiles(rec, act, opts)
		}
		for _, er := range provider.EphemeralResources {
			collectEphemeralResourceFiles(rec, er, opts)
		}
		for _, lr := range provider.ListResources {
			collectListResourceFiles(rec, lr, opts)
		}
		for _, fn := range provider.Functions {
			collectFunctionFiles(rec, fn, opts)
		}

		rec.Record("internal/provider/validators.go", "custom schema validators")

		if opts.IncludeTests {
			collectSharedTestFiles(rec, provider)
		}

		collectConversionFiles(rec, provider)
		for _, helper := range usedHelperFiles(*provider) {
			rec.Record(helper.path, helper.description)
		}
		if AnyResourceTracksETag(provider.Resources) {
			rec.Record("internal/provider/etag.go", "ETag private-state helpers for conditional requests")
			if opts.IncludeTests {
				rec.Record("internal/provider/etag_test.go", "unit tests for the ETag helpers")
			}
		}
	}

	collectClientFiles(rec, provider, opts)
	collectRootFiles(rec, provider, opts)

	rec.Sort()
	return rec.Entries()
}

// collectSharedTestFiles records the test files that several tests share. Like
// TestFiles, it leaves out the ones that no test needs.
func collectSharedTestFiles(rec *Recorder, provider *ir.ProviderIR) {
	if anyResourceCoverageEligible(provider.Resources) || anyDataSourceCoverageEligible(provider.DataSources) || anyActionCoverageEligible(provider.Actions) || anyEphemeralCoverageEligible(provider.EphemeralResources) || anyListCoverageEligible(provider.ListResources) {
		rec.Record("internal/provider/testing_helpers_test.go", "shared httptest helpers for coverage tests")
		rec.Record(requestCheckPath, "checks of the requests in coverage tests")
	}
	if slices.ContainsFunc(provider.Resources, hasAcceptanceTest) {
		rec.Record(mockServerPath, "API that the acceptance tests run against")
	}
}

// collectConversionFiles records what conversionFiles emits.
func collectConversionFiles(rec *Recorder, provider *ir.ProviderIR) {
	wired := AnyResourceWired(provider.Resources)
	if usesJSONConvert(*provider) {
		rec.Record("internal/provider/json_convert.go", "JSON/model conversion helpers for wired CRUD bodies")
		rec.Record("internal/provider/wire_names.go", "API names of nested attributes")
		if AnyResourceXMLBody(provider.Resources) {
			rec.Record("internal/provider/xml_convert.go", "XML request bodies")
		}
	}
	if wired {
		rec.Record("internal/provider/json_state.go", "request and state helpers for wired resources")
		rec.Record("internal/provider/field_rules.go", "attributes with special treatment in requests and state")
	}
	if AnyResourceUploadsFile(provider.Resources) {
		rec.Record("internal/provider/upload.go", "file uploads of wired resources")
	}
}

func collectProviderCore(rec *Recorder, opts CollectOptions) {
	rec.Record("main.go", "provider server entrypoint")
	rec.Record("internal/provider/provider.go", "provider schema and registration")
	if opts.IncludeTests {
		rec.Record("internal/provider/provider_test.go", "provider-level unit tests")
	}
}

func collectResourceFiles(rec *Recorder, res ir.ResourceIR, opts CollectOptions) {
	name := fileName(res.Name)
	rec.Record(constructGoPath(kindResourceFile, res.Name, ""), fmt.Sprintf("resource %s", displayName(res.Name, res.FullName)))
	if opts.IncludeTests {
		rec.Record(constructGoPath(kindResourceFile, res.Name, unitTestSuffix), fmt.Sprintf("unit tests for resource %s", res.Name))
		// A scaffolded (unwired) resource gets no acceptance test: its CRUD
		// bodies report "is not wired to a remote API endpoint", so a lifecycle
		// test against a mock server could never pass. A resource whose wired
		// create sends a multipart/form-data binary file upload is likewise
		// skipped: the placeholder-driven mock lifecycle cannot round-trip a
		// file path. This mirrors ResourceAcceptanceTestFiles so record and
		// write modes stay in lockstep.
		if hasAcceptanceTest(res) {
			rec.Record(constructGoPath(kindResourceFile, res.Name, acceptanceTestSuffix), fmt.Sprintf("acceptance tests for resource %s", res.Name))
			// Coverage tests exercise the extracted *Remote helpers directly
			// against an httptest mock under the same eligibility gate as the
			// acceptance test, so record and write modes stay in lockstep.
			rec.Record(constructGoPath(kindResourceFile, res.Name, remoteTestSuffix), fmt.Sprintf("coverage tests for resource %s remote helpers", res.Name))
		}
	}
	if opts.IncludeDocs {
		rec.Record(fmt.Sprintf("docs/resources/%s.md", name), fmt.Sprintf("documentation for resource %s", res.Name))
	}
	if opts.IncludeExamples {
		rec.Record(fmt.Sprintf("examples/resources/%s/resource.tf", name), fmt.Sprintf("example for resource %s", res.Name))
	}
}

func collectDataSourceFiles(rec *Recorder, ds ir.DataSourceIR, opts CollectOptions) {
	name := fileName(ds.Name)
	rec.Record(constructGoPath(kindDataSourceFile, ds.Name, ""), fmt.Sprintf("data source %s", displayName(ds.Name, ds.FullName)))
	if opts.IncludeTests {
		rec.Record(constructGoPath(kindDataSourceFile, ds.Name, unitTestSuffix), fmt.Sprintf("unit tests for data source %s", ds.Name))
		// Coverage tests exercise the extracted readRemote/readListRemote helpers
		// directly against an httptest mock under the same eligibility gate as
		// TestFiles (wired data sources), so record and write modes stay in
		// lockstep.
		if planDataSourceWiring(ds).wired {
			rec.Record(constructGoPath(kindDataSourceFile, ds.Name, remoteTestSuffix), fmt.Sprintf("coverage tests for data source %s remote helpers", ds.Name))
		}
	}
	if opts.IncludeDocs {
		rec.Record(fmt.Sprintf("docs/data-sources/%s.md", name), fmt.Sprintf("documentation for data source %s", ds.Name))
	}
	if opts.IncludeExamples {
		rec.Record(fmt.Sprintf("examples/data-sources/%s/data-source.tf", name), fmt.Sprintf("example for data source %s", ds.Name))
	}
}

func collectActionFiles(rec *Recorder, act ir.ActionIR, opts CollectOptions) {
	name := fileName(act.Name)
	rec.Record(constructGoPath(kindActionFile, act.Name, ""), fmt.Sprintf("action %s", displayName(act.Name, act.FullName)))
	if opts.IncludeTests {
		// Coverage tests exercise the extracted invokeRemote helper directly
		// against an httptest mock under the same eligibility gate as
		// TestFiles (wired actions), so record and write modes stay in
		// lockstep.
		if planActionWiring(act).wired {
			rec.Record(constructGoPath(kindActionFile, act.Name, remoteTestSuffix), fmt.Sprintf("coverage tests for action %s remote helper", act.Name))
		}
	}
	if opts.IncludeDocs {
		rec.Record(fmt.Sprintf("docs/actions/%s.md", name), fmt.Sprintf("documentation for action %s", act.Name))
	}
	if opts.IncludeExamples {
		rec.Record(fmt.Sprintf("examples/actions/%s/action.tf", name), fmt.Sprintf("example for action %s", act.Name))
	}
}

func collectEphemeralResourceFiles(rec *Recorder, er ir.EphemeralResourceIR, opts CollectOptions) {
	name := fileName(er.Name)
	rec.Record(constructGoPath(kindEphemeralFile, er.Name, ""), fmt.Sprintf("ephemeral resource %s", displayName(er.Name, er.FullName)))
	if opts.IncludeTests {
		// Coverage tests exercise the extracted openRemote helper directly
		// against an httptest mock under the same eligibility gate as
		// TestFiles (wired ephemeral resources), so record and write modes
		// stay in lockstep.
		if planEphemeralWiring(er).wired {
			rec.Record(constructGoPath(kindEphemeralFile, er.Name, remoteTestSuffix), fmt.Sprintf("coverage tests for ephemeral resource %s remote helper", er.Name))
		}
	}
	if opts.IncludeDocs {
		rec.Record(fmt.Sprintf("docs/ephemeral-resources/%s.md", name), fmt.Sprintf("documentation for ephemeral resource %s", er.Name))
	}
	if opts.IncludeExamples {
		rec.Record(fmt.Sprintf("examples/ephemeral-resources/%s/ephemeral-resource.tf", name), fmt.Sprintf("example for ephemeral resource %s", er.Name))
	}
}

func collectListResourceFiles(rec *Recorder, lr ir.ListResourceIR, opts CollectOptions) {
	name := fileName(lr.Name)
	rec.Record(constructGoPath(kindListFile, lr.Name, ""), fmt.Sprintf("list resource %s", displayName(lr.Name, lr.FullName)))
	if opts.IncludeTests {
		// Coverage tests exercise the extracted listRemote helper directly
		// against an httptest mock under the same eligibility gate as
		// TestFiles (wired list resources), so record and write modes stay in
		// lockstep.
		if planListResourceWiring(lr).wired {
			rec.Record(constructGoPath(kindListFile, lr.Name, remoteTestSuffix), fmt.Sprintf("coverage tests for list resource %s remote helper", lr.Name))
		}
	}
	if opts.IncludeDocs {
		// Docs are suppressed for list resources the provider cannot register
		// (no paired managed resource): terraform query never exposes them, so
		// documenting them would advertise constructs the provider cannot
		// serve. Mirrors ListResourceDocsFiles so record and write modes stay
		// in lockstep.
		if lr.Registerable {
			rec.Record(fmt.Sprintf("docs/list-resources/%s.md", name), fmt.Sprintf("documentation for list resource %s", lr.Name))
		}
	}
	if opts.IncludeExamples {
		// Examples are gated on the same Registerable check as docs, for the
		// same reason; the example is a `list` block consumed by
		// `terraform query`, hence the .tfquery.hcl extension. Mirrors
		// ListResourceExampleFiles so record and write modes stay in lockstep.
		if lr.Registerable {
			rec.Record(fmt.Sprintf("examples/list-resources/%s/list.tfquery.hcl", name), fmt.Sprintf("example for list resource %s", lr.Name))
		}
	}
}

func collectFunctionFiles(rec *Recorder, fn ir.FunctionIR, opts CollectOptions) {
	name := fileName(fn.Name)
	rec.Record(constructGoPath(kindFunctionFile, fn.Name, ""), fmt.Sprintf("provider-defined function %s", displayName(fn.Name, fn.FullName)))
	if opts.IncludeDocs {
		rec.Record(fmt.Sprintf("docs/functions/%s.md", name), fmt.Sprintf("documentation for function %s", fn.Name))
	}
	if opts.IncludeExamples {
		rec.Record(fmt.Sprintf("examples/functions/%s/function.tf", name), fmt.Sprintf("example for function %s", fn.Name))
	}
}

// collectClientFiles records the internal/client package file set. It must
// match ClientFiles (client.go) exactly so dry-run output names the same files
// write mode creates: client.go, errors.go, retry.go, pagination.go,
// logging.go, client_test.go, and logging_test.go unconditionally, plus auth.go
// and auth_test.go only when the provider declares security schemes. Previously
// record mode invented auth.go for auth-less APIs and omitted errors.go,
// pagination.go, and logging.go.
func collectClientFiles(rec *Recorder, provider *ir.ProviderIR, _ CollectOptions) {
	rec.Record("internal/client/client.go", "generated HTTP client")
	rec.Record("internal/client/errors.go", "typed API error helpers")
	rec.Record("internal/client/retry.go", "retry logic with exponential backoff")
	rec.Record("internal/client/pagination.go", "pagination helpers")
	rec.Record("internal/client/logging.go", "request/response trace logging")
	rec.Record("internal/client/client_test.go", "generated HTTP client unit tests")
	rec.Record("internal/client/logging_test.go", "trace logging unit tests")
	if provider != nil && len(provider.SecurityIR.Schemes) > 0 {
		rec.Record("internal/client/auth.go", "authentication middleware")
		rec.Record("internal/client/auth_test.go", "authentication middleware unit tests")
	}
}

// collectBuildFiles records the build/CI/release scaffolding: GNUmakefile,
// .goreleaser.yml, the GitHub Actions release workflow, and the Terraform
// Registry manifest. These files are templated from BuildConfig and are
// independent of the provider's constructs, so they can be emitted alone
// (OnlyBuild) or omitted from a full run (!IncludeBuild).
func collectBuildFiles(rec *Recorder) {
	rec.Record("GNUmakefile", "build and test automation")
	rec.Record(".goreleaser.yml", "GoReleaser release configuration")
	rec.Record(".github/workflows/release.yml", "GitHub Actions release workflow")
	rec.Record("terraform-registry-manifest.json", "Terraform Registry manifest")
}

func collectRootFiles(rec *Recorder, provider *ir.ProviderIR, opts CollectOptions) {
	rec.Record("go.mod", "Go module definition")
	rec.Record("README.md", "provider overview and usage guide")
	if opts.IncludeBuild {
		collectBuildFiles(rec)
	}
	if opts.IncludeDynamicRelease {
		rec.Record(".gitignore", "ignore regenerated provider files on the default branch")
		rec.Record(".github/workflows/regenerate-and-release.yml", "dynamic regenerate-and-release workflow (opt-in)")
	}
	if opts.IncludeDocs {
		rec.Record("docs/index.md", "provider overview and authentication guide")
	}
	if opts.IncludeTerraformTests && provider != nil {
		for _, res := range provider.Resources {
			name := fileName(res.Name)
			rec.Record(fmt.Sprintf("tests/%s.tftest.hcl", name), fmt.Sprintf("terraform test suite for resource %s", res.Name))
			rec.Record(fmt.Sprintf("tests/modules/%s/main.tf", name), fmt.Sprintf("terraform test module for resource %s", res.Name))
		}
	}
	if opts.IncludeConfig {
		rec.Record("generator.yaml", "generated generator configuration")
	}
}

// anyResourceCoverageEligible reports whether at least one resource would
// produce a coverage test file (wired and not a binary file-upload create). It
// mirrors the gate in ResourceCoverageTestFiles so the shared helpers file is
// recorded exactly when it is emitted.
func anyResourceCoverageEligible(resources []ir.ResourceIR) bool {
	for _, res := range resources {
		if planResourceWiring(res).wired && !resourceCreateHasBinaryUpload(res) {
			return true
		}
	}
	return false
}

// anyDataSourceCoverageEligible reports whether at least one data source would
// produce a coverage test file (wired). It mirrors the gate in
// DataSourceCoverageTestFiles so the shared helpers file is recorded exactly
// when it is emitted.
func anyDataSourceCoverageEligible(dataSources []ir.DataSourceIR) bool {
	for _, ds := range dataSources {
		if planDataSourceWiring(ds).wired {
			return true
		}
	}
	return false
}

// anyActionCoverageEligible reports whether at least one action would produce a
// coverage test file (wired). It mirrors the gate in ActionCoverageTestFiles so
// the shared helpers file is recorded exactly when it is emitted.
func anyActionCoverageEligible(actions []ir.ActionIR) bool {
	for _, a := range actions {
		if planActionWiring(a).wired {
			return true
		}
	}
	return false
}

// anyEphemeralCoverageEligible reports whether at least one ephemeral resource
// would produce a coverage test file (wired). It mirrors the gate in
// EphemeralCoverageTestFiles so the shared helpers file is recorded exactly
// when it is emitted.
func anyEphemeralCoverageEligible(ers []ir.EphemeralResourceIR) bool {
	for _, er := range ers {
		if planEphemeralWiring(er).wired {
			return true
		}
	}
	return false
}

// anyListCoverageEligible reports whether at least one list resource would
// produce a coverage test file (wired). It mirrors the gate in
// ListCoverageTestFiles so the shared helpers file is recorded exactly when it
// is emitted.
func anyListCoverageEligible(lrs []ir.ListResourceIR) bool {
	for _, lr := range lrs {
		if planListResourceWiring(lr).wired {
			return true
		}
	}
	return false
}

// fileName converts an IR construct name into a safe file name segment. It
// uses the same naming.SnakeCase helper the writers use (resource.go, datasource.go,
// action.go, ...) so record mode and write mode agree on every output path.
// It explicitly neutralizes path separators and ".." segments as
// defense in depth so a future write mode cannot escape the configured
// OutputDir.
func fileName(name string) string {
	name = strings.TrimSpace(name)
	name = naming.SnakeCase(name)
	// Defense in depth for future write mode: replace any path separator and
	// any ".." segment that may have survived as literal text. naming.SnakeCase
	// already splits on every non-alphanumeric rune, so these are no-ops today,
	// but they guard against a future change to naming.SnakeCase.
	name = strings.ReplaceAll(name, string(filepath.Separator), "_")
	name = strings.ReplaceAll(name, "/", "_")
	name = strings.ReplaceAll(name, "\\", "_")
	for strings.Contains(name, "..") {
		name = strings.ReplaceAll(name, "..", "_")
	}
	if name == "" {
		return "unnamed"
	}
	return name
}

// displayName returns a human-readable construct name, falling back to the raw
// name when no full name is present.
func displayName(name, fullName string) string {
	if strings.TrimSpace(fullName) != "" {
		return fullName
	}
	if strings.TrimSpace(name) != "" {
		return name
	}
	return "unnamed"
}
