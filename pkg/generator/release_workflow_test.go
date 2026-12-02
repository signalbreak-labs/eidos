package generator

import (
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

type workflowStep struct {
	Name string            `yaml:"name"`
	Uses string            `yaml:"uses"`
	Env  map[string]string `yaml:"env"`
	Run  string            `yaml:"run"`
}

// workflowSteps returns the steps of all jobs of a generated workflow.
func workflowSteps(t *testing.T, f File) []workflowStep {
	t.Helper()
	h := Harness{OutputDir: t.TempDir()}
	if err := h.Generate([]File{f}); err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Jobs map[string]struct {
			Steps []workflowStep `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(readFile(t, h.OutputDir, f.Path)), &workflow); err != nil {
		t.Fatal(err)
	}
	var steps []workflowStep
	for _, job := range workflow.Jobs {
		steps = append(steps, job.Steps...)
	}
	return steps
}

func stepNamed(t *testing.T, steps []workflowStep, name string) workflowStep {
	t.Helper()
	for _, step := range steps {
		if step.Name == name {
			return step
		}
	}
	t.Fatalf("there is no step %q", name)
	return workflowStep{}
}

// runScript runs a workflow step's script in dir as GitHub Actions does.
func runScript(t *testing.T, dir, script string, env ...string) {
	t.Helper()
	for _, tool := range []string{"bash", "git", "gpg"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	ctx, cancel := contextWithTimeout(t, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", "-e", "-c", script)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("script failed: %v\n%s\nscript:\n%s", err, out, script)
	}
}

func TestReleaseWorkflows_PinActions(t *testing.T) {
	pinned := regexp.MustCompile(`@[0-9a-f]{40}$`)
	for _, f := range []File{
		ReleaseWorkflow(BuildConfig{ProviderName: "mycloud", Namespace: "acme", SignRelease: true}),
		DynamicReleaseWorkflow("", "", true),
	} {
		actions := 0
		for _, step := range workflowSteps(t, f) {
			if step.Uses == "" {
				continue
			}
			actions++
			if !pinned.MatchString(step.Uses) {
				t.Errorf("%s: %s is not pinned to a commit", f.Path, step.Uses)
			}
			if strings.Contains(strings.Join(mapValues(step.Env), " "), "GPG_P") {
				t.Errorf("%s: %s gets the GPG key or its passphrase", f.Path, step.Uses)
			}
		}
		if actions < 3 {
			t.Errorf("%s uses %d actions, want at least 3", f.Path, actions)
		}
	}
}

func mapValues(m map[string]string) []string {
	values := make([]string, 0, len(m))
	for _, v := range m {
		values = append(values, v)
	}
	return values
}

func TestDynamicReleaseWorkflow_QuotesSpecPath(t *testing.T) {
	const specPath = `specs/my api.yaml"; echo injected; #`
	step := stepNamed(t, workflowSteps(t, DynamicReleaseWorkflow("", specPath, true)), "Regenerate provider from spec")
	if got := step.Env["SPEC_PATH"]; got != specPath {
		t.Errorf("SPEC_PATH = %q, want %q", got, specPath)
	}
	dir := t.TempDir()
	runScript(t, dir, `eidos() { printf '%s\n' "$@" > args; }; `+step.Run, "SPEC_PATH="+step.Env["SPEC_PATH"])
	args := strings.Split(strings.TrimSpace(readFile(t, dir, "args")), "\n")
	if got := args[len(args)-1]; got != specPath {
		t.Errorf("eidos got the spec %q, want %q", got, specPath)
	}
}

// TestDynamicReleaseWorkflow_CommitsWhatExists runs the step that tags the
// generated provider in repositories with and without the optional directories.
func TestDynamicReleaseWorkflow_CommitsWhatExists(t *testing.T) {
	step := stepNamed(t, workflowSteps(t, DynamicReleaseWorkflow("", "", true)), "Commit generated code and push tag")
	for _, optional := range []string{"", "docs", "tests"} {
		root := t.TempDir()
		runScript(t, root, `
			git init -q --bare origin.git
			git init -q work
			cd work
			git remote add origin ../origin.git
			printf 'docs/\ngo.mod\ninternal/\n' > .gitignore
			mkdir internal
			touch go.mod go.sum main.go internal/a.go README.md .eidos-generated.json unrelated
			if [ -n "$OPTIONAL" ]; then mkdir "$OPTIONAL"; touch "$OPTIONAL/file"; fi
		`, "OPTIONAL="+optional)
		work := filepath.Join(root, "work")
		runScript(t, work, step.Run, "VERSION=v1.2.3", "GITHUB_OUTPUT="+filepath.Join(root, "output"))
		runScript(t, root, `git -C origin.git ls-tree -r --name-only v1.2.3 > tagged`)
		tagged := " " + strings.Join(strings.Fields(readFile(t, root, "tagged")), " ") + " "
		for path, want := range map[string]bool{
			"go.mod": true, "internal/a.go": true, ".eidos-generated.json": true, "unrelated": false,
			"docs/file": optional == "docs", "tests/file": optional == "tests",
		} {
			if got := strings.Contains(tagged, " "+path+" "); got != want {
				t.Errorf("with %q: %s is tagged = %v, want %v", optional, path, got, want)
			}
		}
		if got := readFile(t, root, "output"); got != "version=v1.2.3\n" {
			t.Errorf("output = %q", got)
		}
	}
}

// TestReleaseWorkflow_ImportedKeySigns runs the step that imports the GPG key
// and then signs with the arguments from .goreleaser.yml, for which gpg must
// not need the passphrase again.
func TestReleaseWorkflow_ImportedKeySigns(t *testing.T) {
	cfg := BuildConfig{ProviderName: "mycloud", Namespace: "acme", SignRelease: true}
	step := stepNamed(t, workflowSteps(t, ReleaseWorkflow(cfg)), "Import GPG key")

	h := Harness{OutputDir: t.TempDir()}
	if err := h.Generate([]File{Goreleaser(cfg)}); err != nil {
		t.Fatal(err)
	}
	var goreleaser goreleaserConfig
	if err := yaml.Unmarshal([]byte(readFile(t, h.OutputDir, ".goreleaser.yml")), &goreleaser); err != nil {
		t.Fatal(err)
	}

	for _, passphrase := range []string{`p w"$x'`, ""} {
		// gpg-agent's socket path must be short, which t.TempDir is not.
		root, err := os.MkdirTemp("", "gpg")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.RemoveAll(root); err != nil {
				t.Log(err)
			}
		})
		source, home := "GNUPGHOME="+filepath.Join(root, "a"), "GNUPGHOME="+filepath.Join(root, "b")
		runScript(t, root, `
			mkdir -m 700 "$GNUPGHOME"
			gpg --batch --pinentry-mode loopback --passphrase "$GPG_PASSPHRASE" --quick-generate-key 'Test <test@example.com>' ed25519 sign never
			gpg --batch --pinentry-mode loopback --passphrase "$GPG_PASSPHRASE" --armor --export-secret-keys > key
			gpgconf --kill gpg-agent
			echo data > file
		`, source, "GPG_PASSPHRASE="+passphrase)
		key := readFile(t, root, "key")
		for _, encoded := range []string{key, base64.StdEncoding.EncodeToString([]byte(key))} {
			output := filepath.Join(root, "output")
			runScript(t, root, step.Run, home, "GPG_PRIVATE_KEY="+encoded, "GPG_PASSPHRASE="+passphrase, "GITHUB_OUTPUT="+output)
			_, fingerprint, _ := strings.Cut(strings.TrimSpace(readFile(t, root, "output")), "=")
			sign := "gpg"
			for _, arg := range goreleaser.Signs[0].Args {
				arg = strings.NewReplacer("{{ .Env.GPG_FINGERPRINT }}", fingerprint, "${signature}", "file.sig", "${artifact}", "file").Replace(arg)
				sign += " " + arg
			}
			runScript(t, root, sign+` </dev/null && gpg --batch --verify file.sig file; gpgconf --kill gpg-agent; rm -rf file.sig output "$GNUPGHOME"`, home)
		}
	}
}

func TestDefaultDynamicReleaseImage(t *testing.T) {
	for version, want := range map[string]string{
		"0.10.1":      "ghcr.io/signalbreak-labs/eidos:v0.10.1",
		"v0.10.1":     "ghcr.io/signalbreak-labs/eidos:v0.10.1",
		"0.1.0-dev":   "ghcr.io/signalbreak-labs/eidos:latest",
		"0.10.1-rc.1": "ghcr.io/signalbreak-labs/eidos:latest",
		"":            "ghcr.io/signalbreak-labs/eidos:latest",
	} {
		if got := defaultDynamicReleaseImage(version); got != want {
			t.Errorf("version %q: image = %s, want %s", version, got, want)
		}
	}
}
