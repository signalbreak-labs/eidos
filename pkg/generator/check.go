package generator

import (
	"fmt"

	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// checkRenders reports why write mode would fail to generate the provider,
// whatever the output directory: it makes the same checks, and renders every
// file without writing any. A dry run that skips this would report success for
// a spec that cannot be generated.
func checkRenders(provider *ir.ProviderIR, opts Options) error {
	if provider == nil {
		return nil
	}
	cfg := opts.buildConfig(provider)
	files, err := FilesForProviderIR(provider, cfg, opts.CollectOptions)
	if err != nil {
		return fmt.Errorf("prepare files: %w", err)
	}
	h := Harness{MaxDocsFileBytes: EffectiveDocsFileLimit(opts.Limits)}
	if _, err := h.render(files); err != nil {
		return fmt.Errorf("render generated files: %w", err)
	}
	return nil
}
