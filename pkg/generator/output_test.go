package generator

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatalf("create directory for %q: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %q: %v", path, err)
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %q: %v", path, err)
	}
	return string(data)
}

func writeTestManifest(t *testing.T, dir string, m generationManifest) {
	t.Helper()
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	writeTestFile(t, filepath.Join(dir, manifestName), string(data))
}

// forceRun regenerates an empty provider into out and returns the reported
// diagnostics.
func forceRun(t *testing.T, out string) diagnostics.Diagnostics {
	t.Helper()
	var diags diagnostics.Diagnostics
	_, err := Run(&ir.ProviderIR{Name: "test"}, Options{
		Mode:      ModeWrite,
		OutputDir: out,
		Force:     true,
		Report:    func(d diagnostics.Diagnostic) { diags = append(diags, d) },
	})
	if err != nil {
		t.Fatalf("forced write run: %v", err)
	}
	return diags
}

func hasDiagnostic(diags diagnostics.Diagnostics, summary, detail string) bool {
	for _, d := range diags {
		if strings.Contains(d.Summary, summary) && strings.Contains(d.Detail, detail) {
			return true
		}
	}
	return false
}

// The manifest travels with the provider repository, so every entry is hostile
// input: matching checksums must not be enough to delete a file outside the
// output directory.
func TestRun_ForceCleanupNeverLeavesOutputDirectory(t *testing.T) {
	const content = "precious\n"
	parent := t.TempDir()
	out := filepath.Join(parent, "out")
	outside := filepath.Join(parent, "outside")
	victims := []string{
		filepath.Join(parent, "victim.txt"),
		filepath.Join(parent, "victimdir", "sub", "f.txt"),
		filepath.Join(outside, "linked.txt"),
		filepath.Join(out, ".git", "config"),
		filepath.Join(out, "target.txt"),
	}
	for _, v := range victims {
		writeTestFile(t, v, content)
	}
	if err := os.Symlink(outside, filepath.Join(out, "linkdir")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(filepath.Join(parent, "victim.txt"), filepath.Join(out, "link.txt")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if err := os.Symlink("target.txt", filepath.Join(out, "inside-link.txt")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	entries := []string{
		"../victim.txt",
		"a/../../victim.txt",
		`..\victim.txt`,
		filepath.ToSlash(filepath.Join(parent, "victim.txt")),
		"../victimdir/sub/f.txt",
		"linkdir/linked.txt",
		"link.txt",
		"inside-link.txt",
		".git/config",
		".",
		"",
		"./target.txt",
	}
	sums := map[string]string{}
	for _, e := range entries {
		sums[e] = contentChecksum([]byte(content))
	}
	writeTestManifest(t, out, generationManifest{
		Mode: generationModeFull, Generated: entries,
		ByMode: map[string][]string{generationModeFull: entries}, Checksums: sums,
	})

	diags := forceRun(t, out)

	for _, v := range victims {
		if got := readTestFile(t, v); got != content {
			t.Errorf("%q changed to %q", v, got)
		}
	}
	for _, link := range []string{"linkdir", "link.txt", "inside-link.txt"} {
		if _, err := os.Lstat(filepath.Join(out, link)); err != nil {
			t.Errorf("symlink %q was removed: %v", link, err)
		}
	}
	if !hasDiagnostic(diags, "unsafe entries", "../victim.txt") {
		t.Errorf("no warning about the unsafe manifest entries: %v", diags)
	}
	if hasDiagnostic(diags, "deleted", "") {
		t.Errorf("a deletion was reported: %v", diags)
	}
}

func TestRun_ForceCleanupOnlyDeletesUnmodifiedOutput(t *testing.T) {
	out := t.TempDir()
	files := map[string]string{
		"docs/unmodified.md": "generated\n",
		"docs/crlf.md":       "generated\r\n",
		"docs/edited.md":     "generated\nand edited by hand\n",
		"docs/unknown.md":    "generated\n",
	}
	paths := make([]string, 0, len(files))
	for p, content := range files {
		writeTestFile(t, filepath.Join(out, filepath.FromSlash(p)), content)
		paths = append(paths, p)
	}
	sum := contentChecksum([]byte("generated\n"))
	writeTestManifest(t, out, generationManifest{
		Mode: generationModeFull, Generated: paths,
		ByMode: map[string][]string{generationModeFull: paths},
		// docs/unknown.md has no checksum, as in a manifest from an older version.
		Checksums: map[string]string{"docs/unmodified.md": sum, "docs/crlf.md": sum, "docs/edited.md": sum},
	})

	diags := forceRun(t, out)

	for p, wantKept := range map[string]bool{
		"docs/unmodified.md": false, "docs/crlf.md": false,
		"docs/edited.md": true, "docs/unknown.md": true,
	} {
		_, err := os.Stat(filepath.Join(out, filepath.FromSlash(p)))
		if kept := err == nil; kept != wantKept {
			t.Errorf("%s: kept = %v, want %v", p, kept, wantKept)
		}
	}
	for summary, path := range map[string]string{
		"deleted":                              "docs/unmodified.md",
		"kept because they were modified":      "docs/edited.md",
		"kept because they cannot be verified": "docs/unknown.md",
	} {
		if !hasDiagnostic(diags, summary, path) {
			t.Errorf("no %q diagnostic naming %s: %v", summary, path, diags)
		}
	}
	if more := forceRun(t, out); len(more) != 0 {
		t.Errorf("kept files are still tracked after the first run: %v", more)
	}
}

// A path both run kinds generate is stale for one of them only.
func TestRun_ForceCleanupKeepsFilesOfTheOtherMode(t *testing.T) {
	out := t.TempDir()
	provider := &ir.ProviderIR{Name: "test"}
	for _, collect := range []CollectOptions{
		{IncludeBuild: true},
		{OnlyBuild: true},
		{IncludeBuild: false},
	} {
		if _, err := Run(provider, Options{Mode: ModeWrite, OutputDir: out, Force: true, CollectOptions: collect}); err != nil {
			t.Fatalf("run with %+v: %v", collect, err)
		}
	}
	if _, err := os.Stat(filepath.Join(out, "GNUmakefile")); err != nil {
		t.Errorf("GNUmakefile from the --only-build run was deleted: %v", err)
	}
}

// A manifest written on Windows by an older version has backslash paths.
func TestReadGenerationManifest_NormalizesPaths(t *testing.T) {
	out := t.TempDir()
	stale := "docs/resources/pet.md"
	writeTestFile(t, filepath.Join(out, filepath.FromSlash(stale)), "generated\n")
	writeTestManifest(t, out, generationManifest{
		Mode: generationModeFull, Generated: []string{`docs\resources\pet.md`, `internal\provider\provider.go`},
		Checksums: map[string]string{`docs\resources\pet.md`: contentChecksum([]byte("generated\n"))},
	})

	diags := forceRun(t, out)
	if !hasDiagnostic(diags, "deleted", stale) {
		t.Errorf("stale file was not deleted: %v", diags)
	}

	m, err := readGenerationManifest(out)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	for _, p := range m.Generated {
		if strings.Contains(p, `\`) {
			t.Errorf("manifest path %q uses a backslash", p)
		}
	}
}

func TestRun_RefusedOverwriteWritesNothing(t *testing.T) {
	out := t.TempDir()
	writeTestFile(t, filepath.Join(out, "README.md"), "mine\n")
	writeTestFile(t, filepath.Join(out, "main.go"), "package main\n")

	_, err := Run(&ir.ProviderIR{Name: "test"}, Options{Mode: ModeWrite, OutputDir: out, CollectOptions: DefaultCollectOptions()})
	if err == nil {
		t.Fatal("expected the run to be refused")
	}
	for _, want := range []string{`"README.md"`, `"main.go"`, "refusing to overwrite"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %s", err, want)
		}
	}
	if got, want := collectPaths(t, out), []string{"README.md", "main.go"}; !reflect.DeepEqual(got, want) {
		t.Errorf("files after the refused run = %v, want %v", got, want)
	}
}

func TestRun_UnusableManifestWritesNothing(t *testing.T) {
	out := t.TempDir()
	writeTestFile(t, filepath.Join(out, manifestName), "<<<<<<< HEAD\n")
	if _, err := Run(&ir.ProviderIR{Name: "test"}, Options{Mode: ModeWrite, OutputDir: out, Force: true}); err == nil {
		t.Fatal("expected a corrupt manifest to fail the run")
	}
	if got := collectPaths(t, out); len(got) != 1 {
		t.Errorf("files after the failed run = %v, want only the manifest", got)
	}
}

func TestRun_ForceRefusesToWriteThroughSymlinks(t *testing.T) {
	for name, link := range map[string]string{"file": "go.mod", "directory": "internal"} {
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			out := filepath.Join(parent, "out")
			target := filepath.Join(parent, "target")
			if name == "file" {
				writeTestFile(t, target, "precious\n")
			} else if err := os.MkdirAll(target, 0o750); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			if err := os.MkdirAll(out, 0o750); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			if err := os.Symlink(target, filepath.Join(out, link)); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			_, err := Run(&ir.ProviderIR{Name: "test"}, Options{Mode: ModeWrite, OutputDir: out, Force: true})
			if err == nil || !strings.Contains(err.Error(), "symbolic link") {
				t.Fatalf("error = %v, want a symbolic link refusal", err)
			}
			if name == "file" {
				if got := readTestFile(t, target); got != "precious\n" {
					t.Errorf("target changed to %q", got)
				}
			} else if got := collectPaths(t, target); len(got) != 0 {
				t.Errorf("files written outside the output directory: %v", got)
			}
		})
	}
}

// The second write needs a directory where the first one puts a file, so it
// passes the conflict check and then fails half-way.
func TestCommitOutput_RollsBackFailedRun(t *testing.T) {
	out := t.TempDir()
	writeTestFile(t, filepath.Join(out, "a.txt"), "old a\n")
	writeTestFile(t, filepath.Join(out, "stale.txt"), "stale\n")
	if err := os.Chmod(filepath.Join(out, "a.txt"), 0o755); err != nil { //nolint:gosec // the mode is what the test checks
		t.Fatalf("chmod: %v", err)
	}

	err := commitOutput(out, []outputWrite{
		{path: "a.txt", data: []byte("new a\n"), replace: true},
		{path: "new/dir/b.txt", data: []byte("b\n"), replace: true},
		{path: "x", data: []byte("x\n"), replace: true},
		{path: "x/y", data: []byte("y\n"), replace: true},
	}, []string{"stale.txt"})
	if err == nil {
		t.Fatal("expected the run to fail")
	}
	if got, want := collectPaths(t, out), []string{"a.txt", "stale.txt"}; !reflect.DeepEqual(got, want) {
		t.Errorf("files after the failed run = %v, want %v", got, want)
	}
	if got := readTestFile(t, filepath.Join(out, "a.txt")); got != "old a\n" {
		t.Errorf("a.txt = %q, want the original content", got)
	}
	for _, leftover := range []string{"new", backupDirName} {
		if _, err := os.Stat(filepath.Join(out, leftover)); !os.IsNotExist(err) {
			t.Errorf("%s was left behind: %v", leftover, err)
		}
	}

	if err := commitOutput(out, []outputWrite{{path: "a.txt", data: []byte("new a\n"), replace: true}}, nil); err != nil {
		t.Fatalf("commitOutput: %v", err)
	}
	info, err := os.Stat(filepath.Join(out, "a.txt"))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Errorf("mode after replacing = %v, want the original 0755", info.Mode().Perm())
	}
}

func TestCommitOutput_RefusesToRunOverInterruptedBackup(t *testing.T) {
	out := t.TempDir()
	kept := filepath.Join(out, backupDirName, "main.go")
	writeTestFile(t, kept, "only copy\n")
	err := commitOutput(out, []outputWrite{{path: "main.go", data: []byte("new\n"), replace: true}}, nil)
	if err == nil || !strings.Contains(err.Error(), backupDirName) {
		t.Fatalf("error = %v, want it to name %s", err, backupDirName)
	}
	if got := readTestFile(t, kept); got != "only copy\n" {
		t.Errorf("backup changed to %q", got)
	}
}

func TestCommitOutput_FailedRunRemovesDirectoryItCreated(t *testing.T) {
	out := filepath.Join(t.TempDir(), "new-provider")
	err := commitOutput(out, []outputWrite{{path: "x", data: []byte("x")}, {path: "x/y", data: []byte("y")}}, nil)
	if err == nil {
		t.Fatal("expected the run to fail")
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Errorf("output directory was left behind: %v", err)
	}
}
