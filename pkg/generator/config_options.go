package generator

import (
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// CollectOptionsFromConfig returns the options for a full generation run with
// the given generator.yaml, which may be nil. The CLI and the MCP server both
// start from it, so they generate the same files.
func CollectOptionsFromConfig(cfg *config.Config) CollectOptions {
	opts := DefaultCollectOptions()
	if cfg == nil {
		return opts
	}
	opts.BaseConfig = cfg
	opts.IncludeTests = !cfg.Generation.SkipTests
	opts.IncludeTerraformTests = cfg.GenerateTerraformTests != nil && *cfg.GenerateTerraformTests
	opts.IncludeDocs = !cfg.Generation.SkipDocs
	opts.IncludeBuild = !cfg.Generation.SkipBuild
	opts.SignRelease = cfg.SignRelease
	opts.GoModule = cfg.GoModule
	opts.RegistryNamespace = cfg.Provider.RegistryNamespace()
	if dr := cfg.Generation.DynamicRelease; dr != nil {
		opts.IncludeDynamicRelease = dr.Enabled
		opts.DynamicReleaseImage = dr.Image
		opts.DynamicReleaseSpecPath = dr.SpecPath
	}
	// Fall back to spec.path, unless that is a path on this machine: the
	// workflow runs in the provider repository (see
	// DynamicReleaseDiagnostics).
	if strings.TrimSpace(opts.DynamicReleaseSpecPath) == "" && isRepoPath(cfg.Spec.Path) {
		opts.DynamicReleaseSpecPath = cfg.Spec.Path
	}
	return opts
}

// DynamicReleaseDiagnostics warns when the regenerate-and-release workflow, if
// opts includes it, cannot find the spec. The workflow runs in the provider's
// repository and uses generation.dynamic_release.spec_path, or else the
// spec.path of the generator.yaml there, or else the spec of this run if that is
// in the repository (opts.DynamicReleaseSpecPath has the result).
func DynamicReleaseDiagnostics(cfg *config.Config, opts CollectOptions) diagnostics.Diagnostics {
	if !opts.IncludeDynamicRelease || isRepoPath(strings.TrimSpace(opts.DynamicReleaseSpecPath)) {
		return nil
	}
	key, path := "spec.path", ""
	if cfg != nil {
		path = strings.TrimSpace(cfg.Spec.Path)
		if dr := cfg.Generation.DynamicRelease; dr != nil && strings.TrimSpace(dr.SpecPath) != "" {
			key, path = "generation.dynamic_release.spec_path", strings.TrimSpace(dr.SpecPath)
		}
	}
	var problem string
	switch {
	case path == "":
		problem = "Neither generation.dynamic_release.spec_path nor spec.path is set, so the workflow does not know which spec to use."
	case !isRepoPath(path):
		problem = fmt.Sprintf("%s is %q, which is outside the provider repository, so it will not exist when the workflow runs.", key, path)
	default:
		return nil
	}
	return diagnostics.Diagnostics{{
		Severity: diagnostics.Warning,
		Summary:  "dynamic release workflow cannot find the spec",
		Detail:   problem + " Commit the spec to the provider repository and set generation.dynamic_release.spec_path to its path relative to the repository root, or to a URL.",
	}}
}

// isRepoPath reports whether p is a URL or can name a file in the generated
// provider's repository, as opposed to a path on this machine.
func isRepoPath(p string) bool {
	if u, err := url.Parse(p); err == nil && (strings.EqualFold(u.Scheme, "http") || strings.EqualFold(u.Scheme, "https")) {
		return true
	}
	return filepath.IsLocal(p)
}

// FilterFromConfig drops the constructs that the generation section of cfg,
// which may be nil, excludes. A malformed pattern is an error, since ignoring
// it would silently drop or keep a whole construct family.
func FilterFromConfig(provider *ir.ProviderIR, cfg *config.Config) (*ir.ProviderIR, diagnostics.Diagnostics, error) {
	if cfg == nil {
		return provider, nil, nil
	}
	filter := ProviderFilterFromConfig(cfg.Generation)
	if err := filter.Validate(); err != nil {
		return nil, nil, err
	}
	return FilterProviderIR(provider, filter), FilterDiagnostics(provider, filter), nil
}
