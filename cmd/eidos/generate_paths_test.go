package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/specsource"
)

func mustMkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
}

// run executes a command and returns its combined output and error.
func run(args ...string) (string, error) {
	cmd, out := newTestCommand(args...)
	err := cmd.Execute()
	return out.String(), err
}

func loadTestConfig(t *testing.T, path string) *config.Config {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	cfg, err := config.LoadBytes(data)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	return cfg
}

// A starter config must be usable from any directory and on any machine.
func TestStarterConfig_SpecPathIsPortable(t *testing.T) {
	root := t.TempDir()
	mustMkdir(t, filepath.Join(root, "api"))
	mustMkdir(t, filepath.Join(root, "provider"))
	spec := writeSpecFile(t, filepath.Join(root, "api"), readOnlyIDSpec)
	cfgPath := filepath.Join(root, "provider", "generator.yaml")

	t.Chdir(root)
	if out, err := run("generate-config", "--spec", filepath.Join("api", "spec.yaml"), "--output", cfgPath); err != nil {
		t.Fatalf("generate-config: %v\n%s", err, out)
	}
	if got, want := loadTestConfig(t, cfgPath).Spec.Path, "../api/spec.yaml"; got != want {
		t.Errorf("spec.path = %q, want %q", got, want)
	}
	for _, dir := range []string{root, filepath.Join(root, "provider"), t.TempDir()} {
		t.Chdir(dir)
		if out, err := run("generate", "--config", cfgPath, "--dry-run"); err != nil {
			t.Errorf("generate from %s: %v\n%s", dir, err, out)
		}
	}

	for _, tc := range []struct {
		ref, config, want string
	}{
		{ref: spec, config: filepath.Join(root, "generator.yaml"), want: "api/spec.yaml"},
		{ref: spec, config: cfgPath, want: spec},
		{ref: "https://example.com/spec.yaml", config: cfgPath, want: "https://example.com/spec.yaml"},
	} {
		in := specInput{ref: tc.ref, name: tc.ref}
		if local, ok := specsource.LocalPath(tc.ref); ok {
			in.name = local
		}
		if got := in.recordedPath(tc.config); got != tc.want {
			t.Errorf("recorded path of %s in %s = %q, want %q", tc.ref, tc.config, got, tc.want)
		}
	}
}

// Configs written when spec.path was relative to the working directory must
// keep working.
func TestGenerateCommand_ConfigSpecPathFallsBackToWorkingDirectory(t *testing.T) {
	root := t.TempDir()
	writeSpecFile(t, root, readOnlyIDSpec)
	mustMkdir(t, filepath.Join(root, "cfg"))
	cfgPath := filepath.Join(root, "cfg", "generator.yaml")
	if err := os.WriteFile(cfgPath, []byte("provider: {name: things, version: 0.1.0}\nspec: {path: spec.yaml}\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Chdir(root)
	if out, err := run("generate", "--config", cfgPath, "--dry-run"); err != nil {
		t.Errorf("generate: %v\n%s", err, out)
	}
}

func TestGenerateCommand_DynamicReleaseIgnoresMachineLocalSpecPath(t *testing.T) {
	root := t.TempDir()
	spec := writeSpecFile(t, root, readOnlyIDSpec)
	const warning = "dynamic release workflow cannot find the spec"
	// The workflow quotes SPEC_PATH, which doubles the backslashes of a Windows
	// path.
	for name, tc := range map[string]struct {
		config      string
		wantWarning bool
		wantSpec    string
	}{
		"absolute spec.path":     {config: "spec: {path: " + spec + "}", wantWarning: true},
		"relative spec.path":     {config: "spec: {path: spec.yaml}", wantSpec: `SPEC_PATH: "spec.yaml"`},
		"no spec path":           {wantWarning: true},
		"explicit path":          {config: "generation: {dynamic_release: {spec_path: api/spec.yaml}}", wantSpec: `SPEC_PATH: "api/spec.yaml"`},
		"explicit absolute path": {config: "generation: {dynamic_release: {spec_path: " + spec + "}}", wantWarning: true, wantSpec: "SPEC_PATH: " + strconv.Quote(spec)},
	} {
		t.Run(name, func(t *testing.T) {
			cfgPath := filepath.Join(root, "generator.yaml")
			if err := os.WriteFile(cfgPath, []byte("provider: {name: things, version: 0.1.0}\n"+tc.config+"\n"), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			output := filepath.Join(t.TempDir(), "out")
			out, err := run("generate", "--spec", spec, "--config", cfgPath, "--output", output, "--dynamic-release", "--only-build")
			if err != nil {
				t.Fatalf("generate: %v\n%s", err, out)
			}
			if got := strings.Contains(out, warning); got != tc.wantWarning {
				t.Errorf("warning printed = %v, want %v:\n%s", got, tc.wantWarning, out)
			}
			workflow, err := os.ReadFile(filepath.Join(output, filepath.FromSlash(dynamicReleaseWorkflowPath)))
			if err != nil {
				t.Fatalf("read workflow: %v", err)
			}
			if tc.wantSpec != "" && !strings.Contains(string(workflow), tc.wantSpec) {
				t.Errorf("the workflow does not contain %q", tc.wantSpec)
			}
			quotedRoot := strings.Trim(strconv.Quote(root), `"`)
			if tc.wantSpec == "" && (strings.Contains(string(workflow), root) || strings.Contains(string(workflow), quotedRoot)) {
				t.Errorf("the workflow contains the local directory %s", root)
			}
		})
	}
}

// Both commands that write a starter config must produce the same file.
func TestStarterConfig_SameFromBothCommands(t *testing.T) {
	root := t.TempDir()
	writeSpecFile(t, root, readOnlyIDSpec)
	t.Chdir(root)
	if out, err := run("generate-config", "--spec", "spec.yaml", "--output", "a/generator.yaml"); err != nil {
		t.Fatalf("generate-config: %v\n%s", err, out)
	}
	if out, err := run("generate", "--spec", "spec.yaml", "--generate-config", "--output", "b"); err != nil {
		t.Fatalf("generate --generate-config: %v\n%s", err, out)
	}
	a, err := os.ReadFile("a/generator.yaml")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	b, err := os.ReadFile("b/generator.yaml")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(a, b) {
		t.Errorf("generate-config wrote:\n%s\ngenerate --generate-config wrote:\n%s", a, b)
	}
}

func TestGenerateCommand_StarterConfigFlagsRequireGenerateConfig(t *testing.T) {
	spec := writeSpecFile(t, t.TempDir(), readOnlyIDSpec)
	for _, flag := range []string{"--provider-name=foo", "--no-use-put-as-create"} {
		if _, err := run("generate", "--spec", spec, "--dry-run", flag); err == nil || !strings.Contains(err.Error(), "requires --generate-config") {
			t.Errorf("%s: error = %v, want it to require --generate-config", flag, err)
		}
	}
}

func TestGenerateCommand_GenerateConfigSaysConfigIsNotApplied(t *testing.T) {
	root := t.TempDir()
	spec := writeSpecFile(t, root, readOnlyIDSpec)
	cfgPath := filepath.Join(root, "in.yaml")
	if err := os.WriteFile(cfgPath, []byte("provider: {name: other, version: 0.1.0}\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	out, err := run("generate", "--spec", spec, "--config", cfgPath, "--generate-config", "--output", filepath.Join(root, "out"))
	if err != nil {
		t.Fatalf("generate --generate-config: %v\n%s", err, out)
	}
	if !strings.Contains(out, "--config does not affect the starter config") {
		t.Errorf("no warning that --config is not applied:\n%s", out)
	}
}

func TestGenerateCommand_DryRunOutputOverwrite(t *testing.T) {
	root := t.TempDir()
	spec := writeSpecFile(t, root, readOnlyIDSpec)
	cwd := filepath.Join(root, "cwd")
	outside := filepath.Join(root, "outside")
	mustMkdir(t, cwd)
	mustMkdir(t, outside)
	t.Chdir(cwd)
	dryRun := func(path string, extra ...string) error {
		_, err := run(append([]string{"generate", "--spec", spec, "--dry-run", "--dry-run-output", path}, extra...)...)
		return err
	}

	for _, name := range []string{"summary.txt", "summary.json", "new/dir/summary.txt"} {
		for i := range 2 {
			if err := dryRun(name); err != nil {
				t.Errorf("run %d with %s: %v", i+1, name, err)
			}
		}
	}

	for name, content := range map[string]string{"notes.txt": "my notes\n", "data.json": `{"files": []}`} {
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		if err := dryRun(name); err == nil || !strings.Contains(err.Error(), "refusing to overwrite") {
			t.Errorf("%s: error = %v, want a refusal", name, err)
		}
		data, err := os.ReadFile(name)
		if err != nil || string(data) != content {
			t.Errorf("%s changed to %q (%v)", name, data, err)
		}
		if err := dryRun(name, "--force"); err != nil {
			t.Errorf("%s with --force: %v", name, err)
		}
	}

	if err := os.Symlink(outside, "link"); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := dryRun("link/summary.txt", "--force"); err == nil {
		t.Error("the summary was written through a symlink that leaves the working directory")
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Errorf("files outside the working directory: %v (%v)", entries, err)
	}
}

func TestGenerateCommand_InputConfigSurvivesSymlinkedOutput(t *testing.T) {
	root := t.TempDir()
	spec := writeSpecFile(t, root, readOnlyIDSpec)
	realOut := filepath.Join(root, "real")
	mustMkdir(t, realOut)
	cfgPath := filepath.Join(realOut, "generator.yaml")
	const content = "# HANDWRITTEN\nprovider: {name: things, version: 0.1.0}\n"
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(realOut, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if out, err := run("generate", "--spec", spec, "--config", cfgPath, "--output", link, "--force"); err != nil {
		t.Fatalf("generate: %v\n%s", err, out)
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if string(data) != content {
		t.Errorf("the input config was overwritten with:\n%s", data)
	}
}

func TestGenerateCommand_EmptySpecNamesTheFile(t *testing.T) {
	spec := writeSpecFile(t, t.TempDir(), " \n")
	_, err := run("generate", "--spec", spec, "--dry-run")
	if err == nil || !strings.Contains(err.Error(), spec+" is empty") {
		t.Errorf("error = %v, want it to say that %s is empty", err, spec)
	}
}

func TestLoadSpecInput_WarnsAboutCleartextCredentials(t *testing.T) {
	opts := remoteSpecOptions{auth: &specAuth{Scheme: "bearer", TokenEnv: "EIDOS_TEST_UNSET"}}
	for ref, want := range map[string]bool{"http://127.0.0.1/spec": true, "https://127.0.0.1/spec": false} {
		var warnings strings.Builder
		if _, err := loadSpecInput(t.Context(), ref, opts, &warnings); err == nil {
			t.Errorf("%s: expected the fetch to be refused", ref)
		}
		if got := strings.Contains(warnings.String(), "unencrypted"); got != want {
			t.Errorf("%s: warned = %v, want %v", ref, got, want)
		}
	}
}
