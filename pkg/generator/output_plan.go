package generator

import (
	"fmt"
	"os"
	"slices"
)

// StaleFiles returns the files that a previous run generated in dir, according
// to its manifest, and that are still there although the files in planned do
// not replace them. It only looks at files the manifest names, so it says
// nothing about other content of dir. A directory without a manifest has no
// stale files.
//
// A run with Options.Force deletes the stale files that are unmodified and
// keeps the others.
func StaleFiles(dir string, planned []FileEntry, opts CollectOptions) ([]string, error) {
	if info, err := os.Stat(dir); err == nil && !info.IsDir() {
		return nil, fmt.Errorf("output path %q is not a directory", dir)
	}
	prev, err := readGenerationManifest(dir)
	if err != nil || prev == nil {
		return nil, err
	}
	writes := make([]outputWrite, len(planned))
	for i, e := range planned {
		writes[i].path = e.Path
	}
	stale, err := planStaleRemovals(dir, prev, writes, generationMode(opts), opts.IncludeConfig)
	if err != nil {
		return nil, err
	}
	out := slices.Concat(stale.remove, stale.modified, stale.unverified)
	slices.Sort(out)
	return out, nil
}
