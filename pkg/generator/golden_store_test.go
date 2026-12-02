package generator_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/api"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/generator"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/pipeline"
)

// The snapshots let a reviewer see what a change does to generated files,
// without the same change showing up for every reference spec:
//
//   - <spec>.golden.json lists all files, with the hash of their content.
//   - <spec>/<path>.golden has the content of a file. Go tools ignore it because
//     of its extension.
//   - A file that only differs from the one of an earlier spec in the name and
//     the URL of the provider is not stored again. The list names that spec.
//   - examples/mycloud-provider has the content for goldenSample.
const (
	goldenDir    = "../../testfixtures/golden"
	goldenSuffix = ".golden"
	goldenSample = "mycloud"
	sampleDir    = "../../examples/mycloud-provider"
)

// goldenOutput is what is generated for a reference spec.
type goldenOutput struct {
	provider *ir.ProviderIR
	entries  []generator.FileEntry
	snapshot goldenSnapshot
	bodies   map[string]string // by path
}

// stored returns the content of the snapshot files of the named spec, by their
// paths below goldenDir.
func (o goldenOutput) stored(name string) map[string]string {
	files := map[string]string{}
	if name == goldenSample {
		return files
	}
	for _, e := range o.snapshot.Files {
		if e.SameAs == "" {
			files[path.Join(name, e.Path)+goldenSuffix] = o.bodies[e.Path]
		}
	}
	return files
}

// goldenOutputs returns what is generated for all reference specs. It always
// needs all of them, to know which files are the same as earlier ones.
var goldenOutputs = sync.OnceValues(func() (map[string]goldenOutput, error) {
	outputs := make(map[string]goldenOutput, len(goldenCases))
	first := map[string]string{} // the first spec with a path and content
	for _, tc := range goldenCases {
		out, err := generateGolden(tc.spec)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", tc.name, err)
		}
		names := withoutNames(out.provider)
		for i := range out.snapshot.Files {
			e := &out.snapshot.Files[i]
			key := e.Path + "\x00" + names.Replace(out.bodies[e.Path])
			if spec, ok := first[key]; ok {
				e.SameAs = spec
			} else {
				first[key] = tc.name
			}
		}
		outputs[tc.name] = out
	}
	return outputs, nil
})

// withoutNames returns a replacer for what is different in every provider.
func withoutNames(provider *ir.ProviderIR) *strings.Replacer {
	var pairs []string
	for _, server := range provider.Servers {
		pairs = append(pairs, server.URL, "<URL>")
	}
	if provider.ClientIR.BaseURL != "" {
		pairs = append(pairs, provider.ClientIR.BaseURL, "<URL>")
	}
	return strings.NewReplacer(append(pairs, provider.Name, "<NAME>")...)
}

func generateGolden(spec string) (goldenOutput, error) {
	data, err := os.ReadFile(spec)
	if err != nil {
		return goldenOutput{}, err
	}
	resp := api.ValidateSpec(context.Background(), pipeline.Source{Data: data, Name: spec}, nil)
	if !resp.Valid || resp.IRPreview == nil {
		return goldenOutput{}, fmt.Errorf("the spec is not valid: %+v", resp.Diagnostics)
	}
	out := goldenOutput{provider: resp.IRPreview, bodies: map[string]string{}}
	// Snapshotting the warnings makes a spurious or dropped warning a corpus
	// failure instead of a silent pass.
	for _, d := range resp.Diagnostics {
		if d.Severity == diagnostics.Warning.String() {
			out.snapshot.Warnings = append(out.snapshot.Warnings, d.Summary)
		}
	}

	opts := generator.DefaultCollectOptions()
	out.entries, err = generator.Run(resp.IRPreview, generator.Options{Mode: generator.ModeRecord, CollectOptions: opts})
	if err != nil {
		return goldenOutput{}, err
	}
	// These are the files that write mode would write.
	files, err := generator.FilesForProviderIR(resp.IRPreview, generator.BuildConfigFromIR(resp.IRPreview), opts)
	if err != nil {
		return goldenOutput{}, err
	}
	for _, f := range files {
		var buf bytes.Buffer
		if err := f.Render(&buf); err != nil {
			return goldenOutput{}, fmt.Errorf("render %s: %w", f.Path, err)
		}
		out.bodies[f.Path] = buf.String()
	}
	for _, e := range out.entries {
		out.snapshot.Files = append(out.snapshot.Files, goldenEntry{Path: e.Path, Reason: e.Reason, SHA256: bodyHash(out.bodies[e.Path])})
	}
	return out, nil
}

// bodyHash returns the SHA-256 hash of a file's content.
func bodyHash(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

// goldenFiles returns the paths of the snapshot files of the named spec, below
// the directory of root.
func goldenFiles(root *os.Root, name string) ([]string, error) {
	var files []string
	err := fs.WalkDir(root.FS(), name, func(file string, entry fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && file == name {
			return fs.SkipAll
		}
		if err == nil && entry.Type().IsRegular() && strings.HasSuffix(file, goldenSuffix) {
			files = append(files, file)
		}
		return err
	})
	return files, err
}

// updateGolden writes the snapshot of the named spec and deletes the snapshot
// files that it no longer has. root is the directory of the snapshots, so
// nothing outside of it can be changed.
func updateGolden(root *os.Root, name string, out goldenOutput) error {
	list, err := json.MarshalIndent(out.snapshot, "", "  ")
	if err != nil {
		return err
	}
	if err := root.WriteFile(name+".golden.json", list, 0o600); err != nil {
		return err
	}
	stored := out.stored(name)
	for _, file := range slices.Sorted(maps.Keys(stored)) {
		if err := root.MkdirAll(path.Dir(file), 0o750); err != nil {
			return err
		}
		if err := root.WriteFile(file, []byte(stored[file]), 0o600); err != nil {
			return err
		}
	}
	existing, err := goldenFiles(root, name)
	if err != nil {
		return err
	}
	for _, file := range existing {
		if _, ok := stored[file]; !ok {
			if err := root.Remove(file); err != nil {
				return err
			}
		}
	}
	return nil
}

// compareGolden returns the differences between the snapshot of the named spec
// and what is generated.
func compareGolden(root *os.Root, name string, out goldenOutput) ([]string, error) {
	data, err := root.ReadFile(name + ".golden.json")
	if err != nil {
		return nil, err
	}
	var want goldenSnapshot
	if err := json.Unmarshal(data, &want); err != nil {
		return nil, err
	}
	diffs := snapshotDifferences(out.snapshot, want)

	stored := out.stored(name)
	for _, file := range slices.Sorted(maps.Keys(stored)) {
		content, err := root.ReadFile(file)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			diffs = append(diffs, file+" is missing")
		case err != nil:
			return nil, err
		case string(content) != stored[file]:
			diffs = append(diffs, file+": "+firstDifference(string(content), stored[file]))
		}
	}
	existing, err := goldenFiles(root, name)
	if err != nil {
		return nil, err
	}
	for _, file := range existing {
		if _, ok := stored[file]; !ok {
			diffs = append(diffs, file+" is not needed any more")
		}
	}
	return diffs, nil
}

// snapshotDifferences returns the differences between two lists of files and
// warnings.
func snapshotDifferences(got, want goldenSnapshot) []string {
	byPath := func(s goldenSnapshot) map[string]goldenEntry {
		entries := make(map[string]goldenEntry, len(s.Files))
		for _, e := range s.Files {
			entries[e.Path] = e
		}
		return entries
	}
	var diffs []string
	gotFiles, wantFiles := byPath(got), byPath(want)
	for _, e := range got.Files {
		if old, ok := wantFiles[e.Path]; !ok {
			diffs = append(diffs, e.Path+" is new")
		} else if old != e {
			diffs = append(diffs, fmt.Sprintf("%s changed from %+v to %+v", e.Path, old, e))
		}
	}
	for _, e := range want.Files {
		if _, ok := gotFiles[e.Path]; !ok {
			diffs = append(diffs, e.Path+" is not generated any more")
		}
	}
	inOrder := func(a, b goldenEntry) bool { return a.Path == b.Path }
	if len(diffs) == 0 && !slices.EqualFunc(got.Files, want.Files, inOrder) {
		diffs = append(diffs, "the order of the files changed")
	}
	if !slices.Equal(got.Warnings, want.Warnings) {
		diffs = append(diffs, fmt.Sprintf("the warnings changed from\n  %s\nto\n  %s", strings.Join(want.Warnings, "\n  "), strings.Join(got.Warnings, "\n  ")))
	}
	return diffs
}

// firstDifference returns the first lines that differ.
func firstDifference(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := range min(len(w), len(g)) {
		if w[i] != g[i] {
			return fmt.Sprintf("line %d changed from\n  %s\nto\n  %s", i+1, w[i], g[i])
		}
	}
	return fmt.Sprintf("%d lines became %d", len(w), len(g))
}

// TestSampleProvider checks that examples/mycloud-provider is up to date. It
// has the content that the snapshot of its spec only has the hashes of.
func TestSampleProvider(t *testing.T) {
	outputs, err := goldenOutputs()
	if err != nil {
		t.Fatal(err)
	}
	const hint = "regenerate it: rm -rf examples/mycloud-provider && go run ./cmd/eidos generate --spec test/specs/mycloud.yaml --output examples/mycloud-provider"
	bodies := outputs[goldenSample].bodies
	for _, file := range slices.Sorted(maps.Keys(bodies)) {
		content, err := os.ReadFile(filepath.Join(sampleDir, filepath.FromSlash(file)))
		if err != nil {
			t.Errorf("%v; %s", err, hint)
		} else if string(content) != bodies[file] {
			t.Errorf("examples/mycloud-provider/%s: %s\n%s", file, firstDifference(string(content), bodies[file]), hint)
		}
	}
}

// TestGoldenStore checks that updating writes the content of new files, deletes
// only the snapshot files that are not needed any more, and that comparing
// finds each kind of change.
func TestGoldenStore(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	}()
	output := func(bodies map[string]string, sameAs string) goldenOutput {
		out := goldenOutput{bodies: bodies, snapshot: goldenSnapshot{Warnings: []string{"w"}}}
		for _, file := range slices.Sorted(maps.Keys(bodies)) {
			e := goldenEntry{Path: file, Reason: "r", SHA256: bodyHash(bodies[file])}
			if file == "client.go" {
				e.SameAs = sameAs
			}
			out.snapshot.Files = append(out.snapshot.Files, e)
		}
		return out
	}
	compare := func(out goldenOutput) string {
		t.Helper()
		diffs, err := compareGolden(root, "pets", out)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(diffs, "\n")
	}
	write := func(file, body string) {
		t.Helper()
		if err := root.MkdirAll(path.Dir(file), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := root.WriteFile(file, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	first := output(map[string]string{".github/a.yml": "a", "internal/b.go": "package b\n", "client.go": "package c\n"}, "mycloud")
	write("pets/internal/gone.go.golden", "old")
	write("pets/notes.txt", "not a snapshot")
	write("other/internal/b.go.golden", "of another spec")
	if err := updateGolden(root, "pets", first); err != nil {
		t.Fatal(err)
	}
	if diff := compare(first); diff != "" {
		t.Errorf("different after an update: %s", diff)
	}
	var files []string
	if err := fs.WalkDir(root.FS(), ".", func(file string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			files = append(files, file)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	want := []string{"other/internal/b.go.golden", "pets/.github/a.yml.golden", "pets/internal/b.go.golden", "pets/notes.txt", "pets.golden.json"}
	if !slices.Equal(files, want) {
		t.Errorf("files after the update: %q, want %q", files, want)
	}

	for _, tc := range []struct {
		name string
		out  goldenOutput
		want []string
	}{
		{"content", output(map[string]string{".github/a.yml": "a", "internal/b.go": "package x\n", "client.go": "package c\n"}, "mycloud"),
			[]string{"internal/b.go changed from", "line 1 changed from\n  package b\nto\n  package x"}},
		{"content that is not stored", output(map[string]string{".github/a.yml": "a", "internal/b.go": "package b\n", "client.go": "package x\n"}, "mycloud"),
			[]string{"client.go changed from"}},
		{"no longer the same", output(map[string]string{".github/a.yml": "a", "internal/b.go": "package b\n", "client.go": "package c\n"}, ""),
			[]string{"client.go changed from", "pets/client.go.golden is missing"}},
		{"new and removed files", output(map[string]string{"internal/b.go": "package b\n", "client.go": "package c\n", "z.go": ""}, "mycloud"),
			[]string{"z.go is new", ".github/a.yml is not generated any more", "pets/z.go.golden is missing", "pets/.github/a.yml.golden is not needed any more"}},
	} {
		got := compare(tc.out)
		for _, text := range tc.want {
			if !strings.Contains(got, text) {
				t.Errorf("%s: missing %q in\n%s", tc.name, text, got)
			}
		}
	}

	if err := updateGolden(root, "../outside", first); err == nil {
		t.Error("a snapshot was written outside of its directory")
	}
}
