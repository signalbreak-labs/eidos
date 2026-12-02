package generator

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
)

// manifestName is the write-mode bookkeeping file at the output root. It lists
// which relative paths the most recent write-mode run generated, and their
// content checksums, so a subsequent forced run can delete the files that
// generation no longer produces without touching a file eidos did not write.
//
// The manifest lives in the provider's repository, so it can be hand-edited,
// badly merged or supplied by someone else. Nothing in it is trusted: see
// planStaleRemovals.
const manifestName = ".eidos-generated.json"

// generation mode labels stored in the manifest. Stale-file cleanup is scoped
// per mode so a full run never deletes --only-build scaffolding and an
// --only-build run never deletes provider code: the two workflows write
// disjoint file sets on purpose.
const (
	generationModeFull      = "full"
	generationModeOnlyBuild = "only-build"
)

// generationMode returns the manifest label for a run with opts.
func generationMode(opts CollectOptions) string {
	if opts.OnlyBuild {
		return generationModeOnlyBuild
	}
	return generationModeFull
}

// generationManifest is the on-disk shape of .eidos-generated.json. Paths use
// forward slashes on every platform, so the file is the same wherever it is
// written and can be used by a run on another operating system.
type generationManifest struct {
	// Mode is the mode of the most recent write-mode run. It is retained for
	// backward compatibility with manifests written before per-mode tracking;
	// new runs always populate ByMode.
	Mode      string   `json:"mode"`
	Generated []string `json:"generated"`
	// ByMode holds the file list each run kind (full vs only-build) most
	// recently generated, so a full run and an --only-build run each keep their
	// own bookkeeping without clobbering the other's. A full run can therefore
	// still delete stale provider files after an --only-build refresh ran in
	// between, and vice versa.
	ByMode map[string][]string `json:"by_mode,omitempty"`
	// Checksums maps each listed path to the checksum of the content eidos
	// wrote there. A stale file is deleted only while it still matches.
	// Manifests written by older versions have no checksums.
	Checksums map[string]string `json:"checksums,omitempty"`
}

// planManifest reads the manifest of the previous run and returns the one for
// this run, plus (with Force) the stale files of the previous run. It runs
// before anything is written, so a manifest that cannot be used fails the run
// while the output directory is still untouched.
//
// The manifest is write-mode bookkeeping, not a provider deliverable, so it is
// absent from both the returned plan and record-mode collection.
func planManifest(opts Options, rendered []outputWrite) (outputWrite, staleFiles, error) {
	mode := generationMode(opts.CollectOptions)
	prev, err := readGenerationManifest(opts.OutputDir)
	if err != nil {
		return outputWrite{}, staleFiles{}, err
	}
	var stale staleFiles
	if opts.Force {
		stale, err = planStaleRemovals(opts.OutputDir, prev, rendered, mode, opts.IncludeConfig)
		if err != nil {
			return outputWrite{}, staleFiles{}, err
		}
	}
	manifest, err := prev.withRun(mode, rendered).write()
	if err != nil {
		return outputWrite{}, staleFiles{}, fmt.Errorf("encode %s: %w", manifestName, err)
	}
	return manifest, stale, nil
}

// withRun returns a copy of the manifest with the current run's mode, file list
// and checksums recorded, preserving the other mode's bookkeeping. Without
// this, an --only-build refresh would overwrite the full-mode manifest, and the
// next full run would see a mode mismatch, silently skip stale cleanup, and
// leave orphaned provider files in the manifest of no run.
func (m *generationManifest) withRun(mode string, writes []outputWrite) *generationManifest {
	files := make([]string, len(writes))
	for i, w := range writes {
		files[i] = w.path
	}
	next := &generationManifest{
		Mode:      mode,
		Generated: files,
		ByMode:    map[string][]string{},
		Checksums: map[string]string{},
	}
	if m != nil {
		for otherMode, paths := range m.ByMode {
			if otherMode == mode {
				continue
			}
			next.ByMode[otherMode] = paths
			for _, p := range paths {
				if sum, ok := m.Checksums[p]; ok {
					next.Checksums[p] = sum
				}
			}
		}
	}
	next.ByMode[mode] = files
	for _, w := range writes {
		next.Checksums[w.path] = contentChecksum(w.data)
	}
	return next
}

// write returns the manifest as a file to be written with the generated output.
func (m *generationManifest) write() (outputWrite, error) {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return outputWrite{}, err
	}
	return outputWrite{path: manifestName, data: append(data, '\n'), replace: true}, nil
}

// contentChecksum identifies file content for the manifest. Line endings are
// normalized so a checkout that converts them (git's autocrlf on Windows) does
// not make every generated file look hand-edited.
func contentChecksum(data []byte) string {
	sum := sha256.Sum256([]byte(strings.ReplaceAll(string(data), "\r\n", "\n")))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// readGenerationManifest loads the write-mode bookkeeping file from dir. A
// missing file yields a nil manifest (nothing to clean up); a present but
// unusable file fails loud rather than silently skipping the cleanup the caller
// asked for with --force.
func readGenerationManifest(dir string) (*generationManifest, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("open output directory: %w", err)
	}
	defer root.Close() //nolint:errcheck // read-only directory handle; nothing to flush

	info, err := lstatNoSymlinks(root, manifestName)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", manifestName, err)
	}
	if info == nil {
		return nil, nil
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("read %s: not a regular file", manifestName)
	}
	data, err := root.ReadFile(manifestName)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", manifestName, err)
	}
	var m generationManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parse %s: %w", manifestName, err)
	}
	m.normalize()
	return &m, nil
}

// normalize converts a manifest written by an older version, or on Windows, to
// the current form: forward-slash paths and per-mode file lists.
func (m *generationManifest) normalize() {
	m.Generated = slashPaths(m.Generated)
	for mode, paths := range m.ByMode {
		m.ByMode[mode] = slashPaths(paths)
	}
	checksums := make(map[string]string, len(m.Checksums))
	for p, sum := range m.Checksums {
		checksums[slashPath(p)] = sum
	}
	m.Checksums = checksums
	if len(m.ByMode) == 0 && m.Mode != "" {
		m.ByMode = map[string][]string{m.Mode: m.Generated}
	}
}

// slashPath converts backslashes whatever the current platform is, unlike
// filepath.ToSlash. Generated paths never contain a literal backslash, so one
// in a manifest is always a Windows separator.
func slashPath(p string) string {
	return strings.ReplaceAll(p, `\`, "/")
}

func slashPaths(paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = slashPath(p)
	}
	return out
}

// staleFiles is the outcome of comparing a previous run's manifest with the
// files the current run writes.
type staleFiles struct {
	// remove lists the stale files that are safe to delete.
	remove []string
	// modified lists stale files whose content is not what eidos wrote.
	modified []string
	// unverified lists stale files an older manifest recorded without a
	// checksum.
	unverified []string
	// rejected lists manifest entries that do not name a regular file inside
	// the output directory.
	rejected []string
}

// planStaleRemovals selects the files the previous run of the same kind (full
// vs only-build) recorded that the current run does not write. It changes
// nothing.
//
// Manifest entries are untrusted input. An entry is only deleted when it is a
// clean relative path below dir with no symlink in it, names a regular file,
// and that file still has the content eidos recorded writing. Anything else is
// kept and reported, so a hand-edited file or a tampered entry never costs the
// user data. Kept files are no longer listed in the new manifest: eidos stops
// treating them as its own.
//
// includeConfig guards the generator.yaml path: when the current run is not
// configured to emit it (IncludeConfig=false, e.g. the MCP generate tool, which
// deliberately omits it), a generator.yaml recorded by a previous run is never
// deleted. The config is the caller's source-of-truth input, not a provider
// deliverable, and removing it would silently destroy the very config the
// current run was invoked with.
func planStaleRemovals(dir string, prev *generationManifest, writes []outputWrite, currentMode string, includeConfig bool) (staleFiles, error) {
	var stale staleFiles
	if prev == nil || len(prev.ByMode[currentMode]) == 0 {
		return stale, nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return stale, fmt.Errorf("open output directory: %w", err)
	}
	defer root.Close() //nolint:errcheck // read-only directory handle; nothing to flush

	// keep holds the paths that are not stale: the ones being written now, the
	// ones the other run kind still owns, and duplicates already handled.
	keep := map[string]struct{}{manifestName: {}}
	for _, w := range writes {
		keep[w.path] = struct{}{}
	}
	if !includeConfig {
		keep["generator.yaml"] = struct{}{}
	}
	for mode, paths := range prev.ByMode {
		if mode == currentMode {
			continue
		}
		for _, p := range paths {
			keep[p] = struct{}{}
		}
	}
	for _, p := range prev.ByMode[currentMode] {
		if _, ok := keep[p]; ok {
			continue
		}
		keep[p] = struct{}{}
		stale.classify(root, p, prev.Checksums[p])
	}
	return stale, nil
}

// classify decides what happens to one stale manifest entry. A path with
// nothing at it needs no action: the file was already cleaned up.
func (s *staleFiles) classify(root *os.Root, p, checksum string) {
	// fs.ValidPath rejects absolute paths, "..", "." and empty elements;
	// filepath.IsLocal adds the Windows cases (drive letters, device names).
	if p == "." || !fs.ValidPath(p) || !filepath.IsLocal(filepath.FromSlash(p)) || inGitDir(p) {
		s.rejected = append(s.rejected, p)
		return
	}
	info, err := lstatNoSymlinks(root, p)
	if err != nil {
		s.rejected = append(s.rejected, p)
		return
	}
	if info == nil {
		return
	}
	if !info.Mode().IsRegular() {
		s.rejected = append(s.rejected, p)
		return
	}
	if checksum == "" {
		s.unverified = append(s.unverified, p)
		return
	}
	data, err := root.ReadFile(filepath.FromSlash(p))
	if err != nil || contentChecksum(data) != checksum {
		s.modified = append(s.modified, p)
		return
	}
	s.remove = append(s.remove, p)
}

// inGitDir reports whether p is inside a git metadata directory, which eidos
// never writes to. Git treats the name case-insensitively on some platforms.
func inGitDir(p string) bool {
	for _, part := range strings.Split(p, "/") {
		if strings.EqualFold(part, ".git") {
			return true
		}
	}
	return false
}

// diagnostics reports what happened to the stale files.
func (s *staleFiles) diagnostics() diagnostics.Diagnostics {
	var diags diagnostics.Diagnostics
	if len(s.remove) > 0 {
		diags = append(diags, diagnostics.Diagnostic{
			Severity: diagnostics.Info,
			Summary:  "stale generated files deleted",
			Detail:   "Generated by a previous run, unmodified since, and no longer produced: " + quotedPathList(s.remove) + ".",
		})
	}
	if len(s.modified) > 0 {
		diags = append(diags, diagnostics.Diagnostic{
			Severity: diagnostics.Warning,
			Summary:  "stale generated files kept because they were modified",
			Detail:   "Generated by a previous run and no longer produced, but their content has changed since: " + quotedPathList(s.modified) + ". Delete them if they are not needed; eidos no longer tracks them.",
		})
	}
	if len(s.unverified) > 0 {
		diags = append(diags, diagnostics.Diagnostic{
			Severity: diagnostics.Warning,
			Summary:  "stale generated files kept because they cannot be verified",
			Detail:   "Listed as generated by a previous run and no longer produced, but " + manifestName + " was written by an older eidos version and has no checksum for them: " + quotedPathList(s.unverified) + ". Delete them if they are not needed; eidos no longer tracks them.",
		})
	}
	if len(s.rejected) > 0 {
		diags = append(diags, diagnostics.Diagnostic{
			Severity: diagnostics.Warning,
			Summary:  "unsafe entries in " + manifestName + " ignored",
			Detail:   "These entries do not name a regular file inside the output directory, so eidos did not write them and nothing was deleted: " + quotedPathList(s.rejected) + ". The manifest may have been edited or badly merged.",
		})
	}
	return diags
}
