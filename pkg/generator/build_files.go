package generator

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"sort"
	"strings"
	"text/template"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// DefaultGoVersion is the Go directive written to generated go.mod files when
// BuildConfig.GoVersion is empty. It is the lowest version that the pinned
// indirect dependencies allow (golang.org/x/net v0.62.0 declares go 1.26.0). It
// must not depend on the Go version eidos is built with: every build of an
// eidos release has to generate the same files.
const DefaultGoVersion = "1.26.0"

// DefaultTerraformVersion is the minimum Terraform CLI version stated in a
// generated README when BuildConfig.TerraformVersion is empty. Protocol 6.0
// providers work on Terraform 1.0; constructs with newer CLI requirements
// (ephemeral resources, actions, list resources) raise the stated minimum via
// BuildConfigFromIR.
const DefaultTerraformVersion = "1.0"

// Pinned framework dependency versions emitted in generated provider go.mod
// files. Pinning protects generated providers from unexpected upstream
// breaking changes. Callers can override these per-build via
// BuildConfig.BuildVersions.
const (
	// TerraformPluginFrameworkVersion is pinned to v1.19.0 to include the list
	// resource packages used by generated providers and other recent framework
	// features while remaining a stable release.
	TerraformPluginFrameworkVersion = "v1.19.0"
	TerraformPluginGoVersion        = "v0.31.0"
	TerraformPluginLogVersion       = "v0.10.0"
	// TerraformPluginTestingVersion is pinned to v1.16.0 because the previous
	// pinned value v0.11.0 does not exist as a real release (terraform-plugin-testing
	// jumped from v0.x to v1.x). v1.16.0 is compatible with the framework and
	// plugin-go versions pinned above.
	TerraformPluginTestingVersion = "v1.16.0"
	// TerraformPluginFrameworkValidatorsVersion is pinned to v0.19.0, the
	// release compatible with the framework version pinned above (it requires
	// framework >= v1.16.1). It supplies the standard validators
	// (stringvalidator.OneOf, int64validator.Between, …) emitted for
	// spec-declared enum/range/length/pattern constraints.
	TerraformPluginFrameworkValidatorsVersion = "v0.19.0"
)

// IndirectRequirementFloors are minimum versions of indirect dependencies
// written to generated go.mod files. Without them `go mod tidy` resolves these
// modules to whatever the terraform-plugin-* modules happen to require, which
// lags behind security releases: the floors below are the first releases that
// fix every advisory govulncheck reports against those versions. They are
// written as `// indirect` requirements, so tidy keeps them (it never
// downgrades) and drops none of them while the provider still needs the
// module. A go_module.require entry in generator.yaml overrides a floor.
var IndirectRequirementFloors = map[string]string{
	"golang.org/x/net":       "v0.62.0",
	"golang.org/x/sys":       "v0.49.0", // required by golang.org/x/net
	"golang.org/x/text":      "v0.43.0", // required by golang.org/x/net
	"google.golang.org/grpc": "v1.83.2",
}

// BuildVersions holds optional overrides for the pinned Terraform plugin
// dependency versions. A zero value or empty fields fall back to the package
// constants so that callers only need to specify the versions they want to
// change (for example, to apply a security patch).
type BuildVersions struct {
	FrameworkVersion string
	PluginGoVersion  string
	PluginLogVersion string
	TestingVersion   string
	// ValidatorsVersion pins the terraform-plugin-framework-validators module
	// supplying the standard constraint validators.
	ValidatorsVersion string
}

// NewBuildVersions returns a BuildVersions populated with the package defaults.
// Callers can then override only the fields they care about.
func NewBuildVersions() BuildVersions {
	return BuildVersions{
		FrameworkVersion:  TerraformPluginFrameworkVersion,
		PluginGoVersion:   TerraformPluginGoVersion,
		PluginLogVersion:  TerraformPluginLogVersion,
		TestingVersion:    TerraformPluginTestingVersion,
		ValidatorsVersion: TerraformPluginFrameworkValidatorsVersion,
	}
}

// BuildConfig describes the metadata needed to generate provider build,
// release, and documentation files.
type BuildConfig struct {
	// ProviderName is the provider type, e.g. "mycloud".
	ProviderName string

	// Namespace is the Terraform Registry namespace, e.g. "mycloud".
	Namespace string

	// Metadata is the provider section of generator.yaml, if there is one. The
	// README shows its display name, author, contact address and license.
	Metadata config.ProviderConfig

	// ModulePath is the generated provider's Go module path. If empty, it
	// defaults to github.com/<Namespace>/terraform-provider-<ProviderName>.
	ModulePath string

	// GoVersion is the Go directive written to go.mod. If empty, it defaults
	// to DefaultGoVersion.
	GoVersion string

	// Toolchain, when set, adds a toolchain line (e.g. "go1.26.10") to go.mod.
	Toolchain string

	// Requires maps module paths to versions that override eidos's pins in
	// go.mod: a direct terraform-plugin-* module or an indirect floor takes the
	// given version, and any other module is added as an indirect requirement.
	Requires map[string]string

	// ProtocolVersions lists the Terraform protocol versions supported by
	// the generated provider. If empty, it defaults to ["6.0"].
	ProtocolVersions []string

	// TerraformVersion is the minimum Terraform CLI version stated in the
	// generated README's Requirements section. If empty, it defaults to
	// DefaultTerraformVersion. BuildConfigFromIR raises it to the highest
	// CLI version the provider's constructs require (actions and list
	// resources need 1.14+, ephemeral resources 1.10+), so the README never
	// understates the requirement.
	TerraformVersion string

	// BuildVersions optionally overrides the pinned Terraform plugin
	// dependency versions emitted in go.mod. Empty fields fall back to the
	// package constants.
	BuildVersions *BuildVersions

	// SignRelease enables GPG signing of the checksums file in the
	// generated .goreleaser.yml and both GitHub Actions release workflows.
	// Signed releases are default-on: BuildConfigFromIR sets this true, and the
	// sign_release generator.yaml field (a *bool) opts out by setting it false.
	// When false, unsigned releases are produced and no GPG secrets are
	// required. Operators enabling signed releases must configure
	// GPG_PRIVATE_KEY and GPG_PASSPHRASE repository secrets.
	SignRelease bool
}

// BuildFiles returns the complete set of build/release files for a generated
// provider. The returned files are intended to be passed to Harness.Generate.
func BuildFiles(cfg BuildConfig) []File {
	return []File{
		GoMod(cfg),
		Readme(cfg, ir.ProviderIR{}, true),
		GNUmakefile(cfg),
		Goreleaser(cfg),
		ReleaseWorkflow(cfg),
		RegistryManifest(cfg),
		MainGoFile(cfg),
	}
}

// releaseFiles returns the build/CI/release scaffolding gated by CollectOptions
// .IncludeBuild / emitted alone by CollectOptions.OnlyBuild: the GNUmakefile,
// .goreleaser.yml, the GitHub Actions release workflow, and the Terraform
// Registry manifest. These are templated from BuildConfig and do not depend on
// the provider's constructs.
func releaseFiles(cfg BuildConfig) []File {
	return []File{
		GNUmakefile(cfg),
		Goreleaser(cfg),
		ReleaseWorkflow(cfg),
		RegistryManifest(cfg),
	}
}

func (cfg BuildConfig) providerName() string {
	return strings.TrimSpace(cfg.ProviderName)
}

func (cfg BuildConfig) namespace() string {
	return strings.TrimSpace(cfg.Namespace)
}

func (cfg BuildConfig) modulePath() string {
	if strings.TrimSpace(cfg.ModulePath) != "" {
		return strings.TrimSpace(cfg.ModulePath)
	}
	return fmt.Sprintf("github.com/%s/terraform-provider-%s", cfg.namespace(), cfg.providerName())
}

func (cfg BuildConfig) goVersion() string {
	if strings.TrimSpace(cfg.GoVersion) != "" {
		return strings.TrimSpace(cfg.GoVersion)
	}
	return DefaultGoVersion
}

// terraformVersion returns the minimum Terraform CLI version stated in the
// generated README's Requirements section.
func (cfg BuildConfig) terraformVersion() string {
	if strings.TrimSpace(cfg.TerraformVersion) != "" {
		return strings.TrimSpace(cfg.TerraformVersion)
	}
	return DefaultTerraformVersion
}

func (cfg BuildConfig) sourceAddress() string {
	return fmt.Sprintf("registry.terraform.io/%s/%s", cfg.namespace(), cfg.providerName())
}

func (cfg BuildConfig) protocolVersions() []string {
	if len(cfg.ProtocolVersions) > 0 {
		return cfg.ProtocolVersions
	}
	return []string{"6.0"}
}

// versions returns the effective Terraform plugin dependency versions for the
// build. Fields set on BuildVersions override the package constants; empty or
// unset fields fall back to the pinned defaults.
func (cfg BuildConfig) versions() BuildVersions {
	defaults := BuildVersions{
		FrameworkVersion:  TerraformPluginFrameworkVersion,
		PluginGoVersion:   TerraformPluginGoVersion,
		PluginLogVersion:  TerraformPluginLogVersion,
		TestingVersion:    TerraformPluginTestingVersion,
		ValidatorsVersion: TerraformPluginFrameworkValidatorsVersion,
	}
	if cfg.BuildVersions == nil {
		return defaults
	}
	v := *cfg.BuildVersions
	if strings.TrimSpace(v.FrameworkVersion) == "" {
		v.FrameworkVersion = defaults.FrameworkVersion
	}
	if strings.TrimSpace(v.PluginGoVersion) == "" {
		v.PluginGoVersion = defaults.PluginGoVersion
	}
	if strings.TrimSpace(v.PluginLogVersion) == "" {
		v.PluginLogVersion = defaults.PluginLogVersion
	}
	if strings.TrimSpace(v.TestingVersion) == "" {
		v.TestingVersion = defaults.TestingVersion
	}
	if strings.TrimSpace(v.ValidatorsVersion) == "" {
		v.ValidatorsVersion = defaults.ValidatorsVersion
	}
	return v
}

// goModRequirement is one require line in a generated go.mod.
type goModRequirement struct {
	Path     string
	Version  string
	Indirect bool
}

// requirements returns the go.mod require lines for the build, sorted by
// module path: the pinned terraform-plugin-* modules, then the
// IndirectRequirementFloors, with Requires overriding either and adding new
// indirect modules. A pinned module is a direct requirement when one of the
// imported packages is in it. Otherwise it is an indirect one if the framework
// needs it, and left out if not.
func (cfg BuildConfig) requirements(imported map[string]bool) (direct, indirect []goModRequirement) {
	versions := cfg.versions()
	directPins := map[string]string{
		"github.com/hashicorp/terraform-plugin-framework":            versions.FrameworkVersion,
		"github.com/hashicorp/terraform-plugin-framework-validators": versions.ValidatorsVersion,
		"github.com/hashicorp/terraform-plugin-go":                   versions.PluginGoVersion,
		"github.com/hashicorp/terraform-plugin-log":                  versions.PluginLogVersion,
		"github.com/hashicorp/terraform-plugin-testing":              versions.TestingVersion,
	}
	indirectPins := make(map[string]string, len(IndirectRequirementFloors)+len(cfg.Requires))
	for path, v := range IndirectRequirementFloors {
		indirectPins[path] = v
	}
	for path, v := range directPins {
		if importsModule(imported, path) {
			continue
		}
		delete(directPins, path)
		if frameworkModules[path] {
			indirectPins[path] = v
		}
	}
	for path, v := range cfg.Requires {
		path, v = strings.TrimSpace(path), strings.TrimSpace(v)
		if path == "" || v == "" {
			continue
		}
		if _, ok := directPins[path]; ok {
			directPins[path] = v
			continue
		}
		indirectPins[path] = v
	}
	collect := func(pins map[string]string, isIndirect bool) []goModRequirement {
		out := make([]goModRequirement, 0, len(pins))
		for path, v := range pins {
			out = append(out, goModRequirement{Path: path, Version: v, Indirect: isIndirect})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
		return out
	}
	return collect(directPins, false), collect(indirectPins, true)
}

// Validate reports missing, whitespace-only, or malformed required fields.
// Callers should validate BuildConfig before generating files to avoid
// malformed output such as an invalid Go module path, goreleaser project name,
// or Terraform registry source address. ProviderName and Namespace flow
// unsanitized into `module <path>`, `project_name:`, and
// `registry.terraform.io/<ns>/<name>`, so they must be safe path/identifier
// segments: no whitespace, colons, or slashes.
func (cfg BuildConfig) Validate() error {
	var msgs []string
	if cfg.providerName() == "" {
		msgs = append(msgs, "ProviderName is required")
	}
	if cfg.namespace() == "" {
		msgs = append(msgs, "Namespace is required")
	}
	if cfg.providerName() != "" && !isValidRegistrySegment(cfg.providerName()) {
		msgs = append(msgs, fmt.Sprintf("ProviderName %q must match %q (no spaces, colons, or slashes)", cfg.providerName(), registrySegmentPattern))
	}
	if cfg.namespace() != "" && !isValidRegistrySegment(cfg.namespace()) {
		msgs = append(msgs, fmt.Sprintf("Namespace %q must match %q (no spaces, colons, or slashes)", cfg.namespace(), registrySegmentPattern))
	}
	if cfg.ModulePath != "" && strings.TrimSpace(cfg.ModulePath) == "" {
		msgs = append(msgs, "ModulePath cannot be whitespace-only")
	}
	if cfg.GoVersion != "" && strings.TrimSpace(cfg.GoVersion) == "" {
		msgs = append(msgs, "GoVersion cannot be whitespace-only")
	}
	for i, v := range cfg.ProtocolVersions {
		if strings.TrimSpace(v) == "" {
			msgs = append(msgs, fmt.Sprintf("ProtocolVersions[%d] cannot be whitespace-only", i))
		}
	}
	if len(msgs) == 0 {
		return nil
	}
	return errors.New(strings.Join(msgs, "; "))
}

// registrySegmentPattern is the set of strings safe to embed in a Go module
// path segment, a goreleaser project_name, and a Terraform registry source
// address: an alphanumeric lead character followed by alphanumerics or hyphens.
// It rejects whitespace, colons, slashes, dots, and underscores. Dots and
// underscores are valid in Go module path segments but are rejected by
// Terraform for provider type names and namespaces (verified against terraform
// v1.14.7), and the generated module path is derived from the same
// namespace/name, so a dash-only name keeps both the module path and the
// registry source address valid.
const registrySegmentPattern = `^[a-zA-Z0-9][a-zA-Z0-9-]*$`

// registrySegmentRe is the compiled form of registrySegmentPattern. The pattern
// is a compile-time constant, so MustCompile is safe and avoids recompiling on
// every isValidRegistrySegment call (and the unchecked error that MatchString
// would otherwise force).
var registrySegmentRe = regexp.MustCompile(registrySegmentPattern)

// isValidRegistrySegment reports whether s is safe to embed as a module path /
// project_name / registry source segment.
func isValidRegistrySegment(s string) bool {
	return registrySegmentRe.MatchString(s)
}

// GoMod returns the generated go.mod file for a provider that uses all of the
// pinned modules.
func GoMod(cfg BuildConfig) File { return goModFile(cfg, nil) }

// goModFile returns the generated go.mod file for a provider that imports the
// given packages; nil stands for any package.
func goModFile(cfg BuildConfig, imported map[string]bool) File {
	direct, indirect := cfg.requirements(imported)
	return Template("go.mod", goModTemplate, map[string]any{
		"ModulePath": cfg.modulePath(),
		"GoVersion":  cfg.goVersion(),
		"Toolchain":  strings.TrimSpace(cfg.Toolchain),
		"Direct":     direct,
		"Indirect":   indirect,
	})
}

const goModTemplate = `module {{.ModulePath}}

go {{.GoVersion}}
{{- if .Toolchain}}

toolchain {{.Toolchain}}
{{- end}}

require (
{{- range .Direct}}
	{{.Path}} {{.Version}}
{{- end}}
)
{{- if .Indirect}}

require (
{{- range .Indirect}}
	{{.Path}} {{.Version}} // indirect
{{- end}}
)
{{- end}}
`

// GNUmakefile returns the generated GNUmakefile for the provider.
func GNUmakefile(_ BuildConfig) File {
	return staticFile("GNUmakefile", gnuMakefile)
}

const gnuMakefile = `default: help

all: fmt lint install generate

build:
	go build -v ./...

install: build
	go install -v ./...

lint:
	golangci-lint run

# Run go generate only when a tools/ directory is present. Eidos does not emit
# one, so on a fresh checkout this target is a no-op rather than a hard failure;
# users who add a tools/ directory for code generation get the usual
# behavior.
generate:
	@if [ -d tools ]; then cd tools && go generate ./...; fi

fmt:
	gofmt -s -w -e .

# Acceptance tests are skipped unless TF_ACC is set.
test:
	go test -v -cover -timeout=120s -parallel=10 ./...

# Acceptance tests run the terraform on PATH and download one if there is none.
# TF_ACC_TERRAFORM_PATH and TF_ACC_TERRAFORM_VERSION select another one.
testacc:
	TF_ACC=1 go test -v -cover -timeout 120m ./...

# help is the default target so a bare "make" prints the available targets
# instead of silently running fmt+lint+install+generate.
help:
	@echo "Eidos-generated Terraform provider Makefile"
	@echo ""
	@echo "Usage: make <target>"
	@echo ""
	@echo "Targets:"
	@echo "  build      Build the provider (go build)"
	@echo "  install    Build and install the provider (go install)"
	@echo "  fmt        Format Go sources (gofmt -s)"
	@echo "  lint       Run golangci-lint"
	@echo "  generate   Run go generate (no-op without a tools/ dir)"
	@echo "  test       Run unit tests (no acceptance tests unless TF_ACC is set)"
	@echo "  testacc    Run all tests with TF_ACC=1 (needs Terraform, downloads it if missing)"
	@echo "  all        fmt, lint, install, and generate in one pass"

.PHONY: default all help build install fmt lint generate test testacc
`

// Goreleaser returns the generated .goreleaser.yml file for the provider.
// The output is valid GoReleaser v2 configuration and produces
// Terraform Registry-compatible artifacts. GPG signing of checksums is
// included only when cfg.SignRelease is true.
func Goreleaser(cfg BuildConfig) File {
	return releaseTemplateFile(".goreleaser.yml", goreleaserYAML, cfg)
}

const goreleaserYAML = `version: 2

project_name: terraform-provider-[[ .ProviderName ]]

before:
  hooks:
    - go mod tidy

builds:
  - id: terraform-provider-[[ .ProviderName ]]
    main: ./
    binary: terraform-provider-[[ .ProviderName ]]_v{{ .Version }}
    env:
      - CGO_ENABLED=0
    flags:
      - -trimpath
      # -buildvcs=false so releases build cleanly in CI/containers where git is
      # absent or the checkout has no VCS metadata to stamp.
      - -buildvcs=false
    ldflags:
      - -s -w -X main.version={{ .Version }} -X main.commit={{ .Commit }} -X main.date={{ .CommitDate }}
    goos:
      - freebsd
      - windows
      - linux
      - darwin
      - openbsd
      - solaris
    goarch:
      - amd64
      - arm
      - arm64
      - "386"
    ignore:
      - goos: darwin
        goarch: "386"
      - goos: darwin
        goarch: arm
      - goos: openbsd
        goarch: arm
      - goos: openbsd
        goarch: arm64
      - goos: solaris
        goarch: "386"
      - goos: solaris
        goarch: arm
      - goos: solaris
        goarch: arm64
      - goos: windows
        goarch: arm64

# The Terraform Registry installs providers only from zip archives; a tar.gz
# package fails terraform init with "zip: not a valid zip file".
archives:
  - formats:
      - zip
    name_template: "{{ .ProjectName }}_{{ .Version }}_{{ .Os }}_{{ .Arch }}"

# The Registry reads the provider's protocol versions from a release asset with
# this name, which must be in the checksums file too. Without it, it assumes
# protocol 5, which this provider does not support.
checksum:
  extra_files:
    - glob: terraform-registry-manifest.json
      name_template: "{{ .ProjectName }}_{{ .Version }}_manifest.json"
  name_template: "{{ .ProjectName }}_{{ .Version }}_SHA256SUMS"
  algorithm: sha256
[[ if .SignRelease ]]
signs:
  - artifacts: checksum
    # The passphrase comes from gpg-agent, which the release workflow gives it
    # when it imports the key. As an argument, every process could read it.
    args:
      - --batch
      - --local-user
      - "{{ .Env.GPG_FINGERPRINT }}"
      - --output
      - "${signature}"
      - --detach-sign
      - "${artifact}"
[[- end ]]

release:
  draft: false
  extra_files:
    - glob: terraform-registry-manifest.json
      name_template: "{{ .ProjectName }}_{{ .Version }}_manifest.json"

changelog:
  use: github
  sort: asc
  filters:
    exclude:
      - "^docs:"
      - "^test:"
      - "^chore:"
`

// ReleaseWorkflow returns the generated .github/workflows/release.yml file for
// the provider. It triggers on version tags and runs GoReleaser. GPG key import
// and signing are included only when cfg.SignRelease is true.
func ReleaseWorkflow(cfg BuildConfig) File {
	return releaseTemplateFile(".github/workflows/release.yml", releaseWorkflowYAML, cfg)
}

// eidosImage is the repository of the eidos CI images. Every release of eidos
// publishes one tagged with its version, such as v1.2.3.
const eidosImage = "ghcr.io/signalbreak-labs/eidos"

// releaseVersion matches the version of a released eidos, with or without the v.
var releaseVersion = regexp.MustCompile(`^v?(\d+\.\d+\.\d+)$`)

// EidosVersion is the version of the running eidos. The command sets it when it
// starts; it is empty when the generator is used as a library.
var EidosVersion string

// defaultDynamicReleaseImage returns the image in which the generated
// dynamic-release workflow regenerates the provider by default. It is the one of
// the given eidos version, so that the workflow runs the eidos that generated it
// and repeating it gives the same provider. Development versions have no image
// of their own; they get the latest one.
func defaultDynamicReleaseImage(version string) string {
	if m := releaseVersion.FindStringSubmatch(version); m != nil {
		return eidosImage + ":v" + m[1]
	}
	return eidosImage + ":latest"
}

// The actions and the GoReleaser version that generated workflows use are the
// ones that eidos's own workflows use. Actions are pinned to a commit because
// they run with a token that can change the repository and publish releases.
// No action ever gets the GPG key: importGPGKeyStep imports it.
const (
	checkoutAction    = "actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7"
	setupGoAction     = "actions/setup-go@b7ad1dad31e06c5925ef5d2fc7ad053ef454303e # v7"
	goreleaserAction  = "goreleaser/goreleaser-action@f06c13b6b1a9625abc9e6e439d9c05a8f2190e94 # v7"
	goreleaserVersion = "v2.17.0"
)

// importGPGKeyStep is the workflow step that imports the signing key and gives
// gpg-agent its passphrase, so that GoReleaser can sign without it. The key can
// be armored or base64-encoded.
const importGPGKeyStep = `      - name: Import GPG key
        id: import_gpg
        shell: bash
        env:
          GPG_PRIVATE_KEY: ${{ secrets.GPG_PRIVATE_KEY }}
          GPG_PASSPHRASE: ${{ secrets.GPG_PASSPHRASE }}
        run: |
          set -euo pipefail
          home="$(gpgconf --list-dirs homedir)"
          mkdir -p -m 700 "$home"
          echo allow-preset-passphrase >> "$home/gpg-agent.conf"
          gpgconf --kill gpg-agent
          case "$GPG_PRIVATE_KEY" in
            -----BEGIN*) printf '%s\n' "$GPG_PRIVATE_KEY" ;;
            *) printf '%s' "$GPG_PRIVATE_KEY" | base64 --decode ;;
          esac | gpg --batch --import
          fingerprint="$(gpg --batch --with-colons --list-secret-keys | awk -F: '$1 == "fpr" && !n++ { print $10 }')"
          if [ -n "$GPG_PASSPHRASE" ]; then
            gpg --batch --with-colons --with-keygrip --list-secret-keys "$fingerprint" |
              awk -F: '$1 == "grp" { print $10 }' |
              while read -r keygrip; do
                printf '%s' "$GPG_PASSPHRASE" |
                  "$(gpgconf --list-dirs libexecdir)/gpg-preset-passphrase" --preset "$keygrip"
              done
          fi
          echo "fingerprint=$fingerprint" >> "$GITHUB_OUTPUT"`

// DynamicReleaseWorkflow returns the generated
// .github/workflows/regenerate-and-release.yml file: a manually-dispatched
// workflow that regenerates the provider from its generator.yaml (which carries
// the spec reference and all overrides) and publishes a release. Regeneration
// runs inside the eidos CI image; GoReleaser runs on a standard Ubuntu runner
// (mirroring the workflow that both published eidos providers use in
// production). When signRelease is true, the workflow imports a GPG key and
// forwards GPG_FINGERPRINT/GPG_PASSPHRASE to GoReleaser so checksums are
// signed, mirroring release.yml.
func DynamicReleaseWorkflow(image, specPath string, signRelease bool) File {
	if strings.TrimSpace(image) == "" {
		image = defaultDynamicReleaseImage(EidosVersion)
	}
	// An empty SpecPath means "regenerate the spec referenced by the
	// generator.yaml passed via --config"; the workflow only appends an explicit
	// --spec override when the user configured generation.dynamic_release.spec_path.
	return releaseTemplateFile(
		".github/workflows/regenerate-and-release.yml",
		dynamicReleaseWorkflowYAML,
		map[string]any{
			"Image":       strings.TrimSpace(image),
			"SpecPath":    strings.TrimSpace(specPath),
			"SignRelease": signRelease,
		})
}

const dynamicReleaseWorkflowYAML = `# Generated by eidos: dynamic regenerate-and-release workflow.
#
# Regenerates this provider from its OpenAPI spec and publishes a release in a
# single manually-dispatched run. Regeneration happens inside the eidos CI
# image (eidos + Go + golangci-lint); the generated code is committed to a
# version tag, and GoReleaser builds the release archives on a standard Ubuntu
# runner. Trigger via Actions → "Regenerate and Release" → Run workflow,
# entering a version like v1.2.3.
#
# The generated provider code is committed to a tag, not to the default branch,
# so the default branch stays clean and keeps only the source-of-truth files:
#
#   generator.yaml
#   .github/workflows/regenerate-and-release.yml
#   .goreleaser.yml
#   terraform-registry-manifest.json
#   GNUmakefile
#   .gitignore
#
# Because the tag is created with the default GITHUB_TOKEN, it does not
# re-trigger a tag-push release workflow. Adjust the container image via
# generation.dynamic_release.image in generator.yaml. Regeneration reads the
# spec and all overrides from generator.yaml; only set
# generation.dynamic_release.spec_path to override the spec. Signed checksums
# are default-on; configure GPG_PRIVATE_KEY and GPG_PASSPHRASE repository
# secrets, or opt out with sign_release: false in generator.yaml.

name: Regenerate and Release

on:
  workflow_dispatch:
    inputs:
      version:
        description: "Release version tag, e.g. v1.2.3"
        required: true
        type: string

permissions:
  contents: write

jobs:
  generate-and-tag:
    name: Generate provider and push tag
    runs-on: ubuntu-latest
    container:
      image: [[ yaml .Image ]]
    outputs:
      version: ${{ steps.tag.outputs.version }}
    steps:
      - name: Install git
        run: |
          apt-get update
          apt-get install -y git

      - name: Checkout
        uses: [[ checkout ]]
        with:
          fetch-depth: 0

      - name: Configure git safe directory
        run: git config --global --add safe.directory "$GITHUB_WORKSPACE"

      - name: Regenerate provider from spec
        # --skip-build keeps the committed build scaffolding (GNUmakefile,
        # .goreleaser.yml, terraform-registry-manifest.json); only the provider
        # code is regenerated into the working tree. --config reads the spec and
        # all overrides from generator.yaml; --force overwrites previously
        # generated files in the working tree. An explicit --spec is appended
        # only when generation.dynamic_release.spec_path overrides the config.
[[- if .SpecPath ]]
        env:
          SPEC_PATH: [[ yaml .SpecPath ]]
[[- end ]]
        run: eidos generate --config generator.yaml --skip-build --output . --force[[ if .SpecPath ]] --spec "$SPEC_PATH"[[ end ]]

      # Acceptance tests need Terraform and are skipped: TF_ACC is not set.
      - name: Build and test
        run: |
          go mod tidy
          go build -buildvcs=false ./...
          go test -buildvcs=false ./...

      - name: Commit generated code and push tag
        id: tag
        env:
          VERSION: ${{ inputs.version }}
        run: |
          git config user.name "github-actions[bot]"
          git config user.email "41898282+github-actions[bot]@users.noreply.github.com"
          # .gitignore ignores generated provider files on the default branch,
          # so force-add them to the release tag commit. generator.yaml decides
          # which of them there are.
          for path in go.mod go.sum main.go internal docs examples tests README.md .eidos-generated.json; do
            if [ -e "$path" ]; then
              git add -f "$path"
            fi
          done
          git commit -m "chore: regenerate provider from spec for ${VERSION}"
          git tag "${VERSION}"
          git push origin "${VERSION}"
          echo "version=${VERSION}" >> "$GITHUB_OUTPUT"

  release:
    name: Release with GoReleaser
    needs: generate-and-tag
    runs-on: ubuntu-latest
    steps:
      - name: Checkout tag
        uses: [[ checkout ]]
        with:
          fetch-depth: 0
          ref: ${{ needs.generate-and-tag.outputs.version }}

      - name: Set up Go
        uses: [[ setupGo ]]
        with:
          go-version-file: 'go.mod'
[[- if .SignRelease ]]

[[ importGPGKey ]]
[[- end ]]

      - name: Release
        uses: [[ goreleaser ]]
        with:
          version: [[ goreleaserVersion ]]
          args: release --clean
        env:
          GITHUB_TOKEN: ${{ secrets.GITHUB_TOKEN }}[[ if .SignRelease ]]
          GPG_FINGERPRINT: ${{ steps.import_gpg.outputs.fingerprint }}[[- end ]]
`

const releaseWorkflowYAML = `# Generated release workflow for terraform-provider-[[ .ProviderName ]].
[[- if .SignRelease ]]
# Set the GPG_PRIVATE_KEY and GPG_PASSPHRASE repository secrets before releasing.
# To release without signed checksums, set sign_release to false in
# generator.yaml and generate this file and .goreleaser.yml again.
[[- else ]]
# Checksums are not signed. The Terraform Registry requires signatures: to add
# them, remove sign_release: false from generator.yaml and generate this file and
# .goreleaser.yml again.
[[- end ]]

name: Release

on:
  push:
    tags:
      - "v*"

permissions:
  contents: write

jobs:
  release:
    name: Release
    runs-on: ubuntu-latest
    steps:
      - name: Checkout
        uses: [[ checkout ]]
        with:
          fetch-depth: 0

      - name: Set up Go
        uses: [[ setupGo ]]
        with:
          go-version-file: go.mod
          cache: true
[[- if .SignRelease ]]

[[ importGPGKey ]]
[[- end ]]

      - name: Run GoReleaser
        uses: [[ goreleaser ]]
        with:
          version: [[ goreleaserVersion ]]
          args: release --clean
        env:
          GITHUB_TOKEN: ${{ secrets.GITHUB_TOKEN }}[[ if .SignRelease ]]
          GPG_FINGERPRINT: ${{ steps.import_gpg.outputs.fingerprint }}[[- end ]]
`

// BuildConfigFromIR derives a BuildConfig from a ProviderIR. It uses the
// provider name as both the provider type and the registry namespace, leaves
// the module path at the default derived value, and raises the minimum
// Terraform CLI version to the highest version the provider's constructs
// require: actions and usable list resources need Terraform 1.14+ (`action` blocks
// and `terraform query`), write-only arguments 1.11+, ephemeral resources
// 1.10+, functions 1.8+.
func BuildConfigFromIR(provider *ir.ProviderIR) BuildConfig {
	name := "generated"
	if provider != nil && strings.TrimSpace(provider.Name) != "" {
		name = provider.Name
	}
	return BuildConfig{
		ProviderName:     name,
		Namespace:        name,
		TerraformVersion: minTerraformVersionForIR(provider),
		// Signed releases are default-on. The sign_release generator.yaml field
		// (a *bool, threaded through CollectOptions.SignRelease) overrides this
		// to false to opt out.
		SignRelease: true,
	}
}

// minTerraformVersionForIR returns the minimum Terraform CLI version the
// provider's construct mix requires: 1.14 for actions or usable list resources,
// 1.11 for write-only arguments, 1.10 for ephemeral resources, 1.8 for
// functions, otherwise the DefaultTerraformVersion floor.
func minTerraformVersionForIR(provider *ir.ProviderIR) string {
	if provider == nil {
		return DefaultTerraformVersion
	}
	if len(provider.Actions) > 0 || len(usableListResources(provider)) > 0 {
		return "1.14"
	}
	if slices.ContainsFunc(provider.Resources, func(r ir.ResourceIR) bool { return hasWriteOnly(r.Schema.Attributes) }) {
		return "1.11"
	}
	if len(provider.EphemeralResources) > 0 {
		return "1.10"
	}
	if len(provider.Functions) > 0 {
		return "1.8"
	}
	return DefaultTerraformVersion
}

// FilesForProviderIR assembles the complete set of generated files for a
// provider according to the supplied collection options. It is the single source
// of truth for the file list produced by both record mode and write mode.
func FilesForProviderIR(provider *ir.ProviderIR, cfg BuildConfig, opts CollectOptions) (files []File, err error) {
	// Some content is generated here already, outside of renderFileSafely, so a
	// panic on an unexpected IR has to become an error here as well.
	defer func() {
		if rec := recover(); rec != nil {
			files, err = nil, recoverRenderPanic(rec)
		}
	}()
	return filesForProviderIR(provider, cfg, opts)
}

func filesForProviderIR(provider *ir.ProviderIR, cfg BuildConfig, opts CollectOptions) ([]File, error) {
	if provider == nil {
		return nil, errors.New("FilesForProviderIR: provider is nil")
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid BuildConfig: %w", err)
	}

	// The sign_release generator.yaml field (a *bool) overrides the default-on
	// signing from BuildConfigFromIR. nil means "unset" → keep the default; an
	// explicit false opts out of GPG signing. Applied before the OnlyBuild
	// short-circuit so scaffolding-only runs honor the override too.
	if opts.SignRelease != nil {
		cfg.SignRelease = *opts.SignRelease
	}
	// The go_module generator.yaml section tunes the generated go.mod.
	if gm := opts.GoModule; gm != nil {
		if v := strings.TrimSpace(gm.GoVersion); v != "" {
			cfg.GoVersion = v
		}
		if v := strings.TrimSpace(gm.Toolchain); v != "" {
			cfg.Toolchain = v
		}
		if len(gm.Require) > 0 {
			merged := make(map[string]string, len(cfg.Requires)+len(gm.Require))
			for path, v := range cfg.Requires {
				merged[path] = v
			}
			for path, v := range gm.Require {
				merged[path] = v
			}
			cfg.Requires = merged
		}
	}

	// OnlyBuild short-circuits to exactly the build/CI/release scaffolding,
	// skipping the always-on core files so write mode emits the same files
	// record mode lists. An opted-in dynamic release workflow is still emitted
	// so --only-build --dynamic-release produces the regenerate-and-release
	// workflow alongside the static scaffolding.
	if opts.OnlyBuild {
		files := releaseFiles(cfg)
		if opts.IncludeDynamicRelease {
			// The dynamic workflow keeps the default branch free of generated
			// provider code, so it needs a .gitignore that marks that code as
			// ignored on the default branch (it is force-added to release tags).
			files = append(files, ProviderGitignore(), DynamicReleaseWorkflow(opts.DynamicReleaseImage, opts.DynamicReleaseSpecPath, cfg.SignRelease))
		}
		return files, nil
	}

	declared := provider
	provider = withUsableLists(provider)
	files := make([]File, 0)
	// Core root files (go module, README, entrypoint) are always emitted; they
	// are part of any compilable provider. The build/CI/release scaffolding
	// (GNUmakefile, .goreleaser.yml, release workflow, registry manifest) is
	// gated by IncludeBuild so a full run can omit it (--skip-build).
	// BuildFiles(cfg) returns the full set and is kept for test callers that
	// assemble a buildable provider directly.
	files = append(files, GoMod(cfg), Readme(cfg, *provider, opts.IncludeBuild), MainGoFile(cfg))
	if opts.IncludeBuild {
		files = append(files, releaseFiles(cfg)...)
	}

	pf, err := ProviderFileWithClient(*provider, cfg.modulePath()+"/internal/client")
	if err != nil {
		return nil, fmt.Errorf("generate provider file: %w", err)
	}
	files = append(files, pf)

	files = append(files, ResourceFiles(provider.Resources, cfg.modulePath()+"/internal/client")...)
	files = append(files, DataSourceFiles(provider.DataSources, cfg.modulePath()+"/internal/client")...)
	files = append(files, ActionFiles(provider.Actions, cfg.modulePath()+"/internal/client")...)
	files = append(files, EphemeralFiles(provider.EphemeralResources, cfg.modulePath()+"/internal/client")...)
	files = append(files, ListResourceFiles(provider.ListResources, provider.Resources, cfg.modulePath()+"/internal/client")...)
	files = append(files, FunctionFiles(provider.Functions)...)
	files = append(files, ClientFiles(*provider)...)

	files = append(files, conversionFiles(provider)...)
	if AnyResourceTracksETag(provider.Resources) {
		// Private-state ETag helpers for resources using If-Match
		// optimistic concurrency.
		files = append(files, ETagHelpersFile())
	}
	for _, helper := range usedHelperFiles(*provider) {
		files = append(files, helper.file())
	}
	files = append(files, ValidatorsFile(*provider))

	if opts.IncludeTests {
		files = append(files, TestFiles(*provider, cfg)...)
	}
	if opts.IncludeDocs {
		files = append(files, ProviderDocsFiles(*provider)...)
	}
	if opts.IncludeExamples {
		files = append(files, ExampleFiles(provider)...)
	}
	if opts.IncludeTerraformTests {
		files = append(files, TerraformTestFiles(*provider, cfg)...)
	}
	if opts.IncludeConfig {
		// The config also has the list resources that are not generated: without
		// them, its overrides would turn those operations into data sources only.
		files = append(files, ConfigFileWithBase(*declared, opts.BaseConfig))
	}
	if opts.IncludeDynamicRelease {
		// The dynamic workflow keeps the default branch free of generated
		// provider code, so it needs a .gitignore that marks that code as
		// ignored on the default branch (it is force-added to release tags).
		files = append(files, ProviderGitignore(), DynamicReleaseWorkflow(opts.DynamicReleaseImage, opts.DynamicReleaseSpecPath, cfg.SignRelease))
	}

	return withImportedModules(cfg, files), nil
}

// staticFile returns a File that writes a fixed string to the output directory
// without running text/template on it.
//
// This helper is intentionally separate from Template because the GNUmakefile
// embeds no provider-specific values and its recipes must be emitted verbatim.
// staticFile does not validate or escape content; callers must ensure the
// provided string is safe to write verbatim to the output path.
func staticFile(path, content string) File {
	return File{
		Path: path,
		Render: func(w io.Writer) error {
			_, err := io.WriteString(w, content)
			return err
		},
	}
}

// releaseTemplateFuncs are the functions available in release templates.
var releaseTemplateFuncs = template.FuncMap{
	"yaml":              yamlString,
	"checkout":          func() string { return checkoutAction },
	"setupGo":           func() string { return setupGoAction },
	"goreleaser":        func() string { return goreleaserAction },
	"goreleaserVersion": func() string { return goreleaserVersion },
	"importGPGKey":      func() string { return importGPGKeyStep },
}

// yamlString returns s as a YAML string in a single line.
func yamlString(s string) (string, error) {
	// JSON strings are valid YAML.
	quoted, err := json.Marshal(s)
	return string(quoted), err
}

// releaseTemplateFile returns a File rendered with Go's text/template package
// using [[ ... ]] delimiters. The alternate delimiters let the generated
// .goreleaser.yml and release workflow retain GoReleaser's own {{ ... }}
// template variables (for example {{ .Version }}) while still substituting
// provider-specific values at generation time.
func releaseTemplateFile(path, text string, data any) File {
	return File{
		Path: path,
		Render: func(w io.Writer) error {
			tmpl, err := template.New(path).Delims("[[", "]]").Funcs(releaseTemplateFuncs).Parse(text)
			if err != nil {
				return fmt.Errorf("failed to parse %s template: %w", path, err)
			}
			return tmpl.Execute(w, data)
		},
	}
}

// conversionFiles returns the helpers with which wired bodies convert between
// JSON and the generated models: the conversions that resource CRUD bodies,
// data source Read bodies, ephemeral resource Open bodies, and body-bearing
// action Invoke bodies share, and the state handling of wired resources.
func conversionFiles(provider *ir.ProviderIR) []File {
	var files []File
	wired := AnyResourceWired(provider.Resources)
	if usesJSONConvert(*provider) {
		files = append(files, JSONConvertFiles(provider)...)
	}
	if wired {
		files = append(files, JSONStateFile(), FieldRulesFile(provider.Resources))
	}
	if AnyResourceUploadsFile(provider.Resources) {
		files = append(files, UploadFile())
	}
	return files
}
