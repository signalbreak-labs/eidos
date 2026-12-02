package main

import (
	"bufio"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/pflag"
	"gopkg.in/yaml.v3"

	"github.com/signalbreak-labs/eidos/pkg/api"
	"github.com/signalbreak-labs/eidos/pkg/config"
)

// These tests compare the documentation with what eidos does.

const repoRoot = "../.."

func readDoc(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// codeBlocks returns the code blocks of a Markdown document in a language.
func codeBlocks(doc, language string) []string {
	var blocks []string
	var current strings.Builder
	inside, wanted := false, false
	for line := range strings.Lines(doc) {
		fence, isFence := strings.CutPrefix(line, "```")
		switch {
		case isFence && inside:
			if wanted {
				blocks = append(blocks, current.String())
			}
			inside = false
		case isFence:
			inside, wanted = true, strings.TrimSpace(fence) == language
			current.Reset()
		case inside:
			current.WriteString(line)
		}
	}
	return blocks
}

// The sample generator.yaml describes what eidos infers without it, so it must
// not change or report anything.
func TestDocs_SampleConfig(t *testing.T) {
	t.Chdir(repoRoot)
	cfg := loadTestConfig(t, "generator.yaml")
	if len(cfg.Warnings) > 0 {
		t.Errorf("warnings: %q", cfg.Warnings)
	}
	if filepath.IsAbs(cfg.Spec.Path) {
		t.Errorf("spec.path %q only exists on one machine", cfg.Spec.Path)
	}
	with, err := run("generate", "--config", "generator.yaml", "--dry-run")
	if err != nil {
		t.Fatalf("generate: %v\n%s", err, with)
	}
	// The spec path from generator.yaml is printed with the separators of the
	// system, so the command line must use them too.
	without, err := run("generate", "--spec", filepath.FromSlash(cfg.Spec.Path), "--dry-run")
	if err != nil {
		t.Fatalf("generate: %v\n%s", err, without)
	}
	if got := strings.Replace(with, "Config: generator.yaml\n", "", 1); got != without {
		t.Errorf("with generator.yaml:\n%s\nwithout:\n%s", got, without)
	}
}

// Every example of generator.yaml must load without errors and warnings.
func TestDocs_ConfigExamples(t *testing.T) {
	keys := yamlKeys(reflect.TypeFor[config.Config](), false)
	for _, doc := range []string{"README.md", "docs/usage.md", "docs/PROJECT_DESIGN.md"} {
		examples := 0
		for _, block := range codeBlocks(readDoc(t, doc), "yaml") {
			var top map[string]any
			if yaml.Unmarshal([]byte(block), &top) != nil || len(top) == 0 || slices.ContainsFunc(sortedKeys(top), func(key string) bool {
				return !slices.Contains(keys, key)
			}) {
				continue // Not a generator.yaml.
			}
			if top["provider"] == "ProviderConfig" {
				continue // The list of sections; see TestDocs_ConfigKeys.
			}
			examples++
			if _, ok := top["provider"]; !ok {
				block = "provider: {name: mycloud, version: 0.1.0}\n" + block
			}
			cfg, err := config.LoadBytes([]byte(block))
			if err != nil {
				t.Errorf("%s: %v in this example:\n%s", doc, err, block)
			} else if len(cfg.Warnings) > 0 {
				t.Errorf("%s: warnings %q in this example:\n%s", doc, cfg.Warnings, block)
			}
		}
		t.Logf("%s: %d examples", doc, examples)
	}
}

// The usage guide must describe every key of generator.yaml.
func TestDocs_ConfigKeys(t *testing.T) {
	usage := readDoc(t, "docs/usage.md")
	var sections string
	for _, block := range codeBlocks(usage, "yaml") {
		if strings.Contains(block, "ProviderConfig") {
			sections = block
		}
	}
	for _, key := range yamlKeys(reflect.TypeFor[config.Config](), false) {
		if !regexp.MustCompile(`(?m)^` + key + `:`).MatchString(sections) {
			t.Errorf("docs/usage.md: %q is missing in the list of top-level fields", key)
		}
	}
	for _, key := range yamlKeys(reflect.TypeFor[config.Config](), true) {
		if !regexp.MustCompile(`\b` + key + `\b`).MatchString(usage) {
			t.Errorf("docs/usage.md does not mention the setting %q", key)
		}
	}
}

// yamlKeys returns the YAML keys of a struct and, if nested is set, of the
// structs in it.
func yamlKeys(typ reflect.Type, nested bool) []string {
	keys := map[string]any{}
	seen := map[reflect.Type]bool{}
	var collect func(reflect.Type)
	collect = func(typ reflect.Type) {
		for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice || typ.Kind() == reflect.Map {
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct || seen[typ] {
			return
		}
		seen[typ] = true
		for i := range typ.NumField() {
			field := typ.Field(i)
			key, options, _ := strings.Cut(field.Tag.Get("yaml"), ",")
			if key != "" && key != "-" {
				keys[key] = nil
			}
			if options == "inline" || nested && key != "-" {
				collect(field.Type)
			}
		}
	}
	collect(typ)
	return sortedKeys(keys)
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// The usage guide must list every command and flag.
func TestDocs_CommandsAndFlags(t *testing.T) {
	usage := readDoc(t, "docs/usage.md")
	help, err := run("--help")
	if err != nil {
		t.Fatal(err)
	}
	_, help, _ = strings.Cut(help, "\n\n")
	if !strings.Contains(usage, "```text\n"+help+"```") {
		t.Errorf("docs/usage.md does not have the current output of eidos --help:\n%s", help)
	}
	for _, cmd := range newRootCmd().Commands() {
		_, section, ok := strings.Cut(usage, "\n## `eidos "+cmd.Name()+"`\n")
		if !ok {
			if cmd.Runnable() && !cmd.Hidden && cmd.Name() != "help" {
				t.Errorf("docs/usage.md has no section for eidos %s", cmd.Name())
			}
			continue
		}
		section, _, _ = strings.Cut(section, "\n## ")
		cmd.Flags().VisitAll(func(flag *pflag.Flag) {
			if !strings.Contains(section, "\n| `--"+flag.Name+"` |") {
				t.Errorf("docs/usage.md does not describe eidos %s --%s", cmd.Name(), flag.Name)
			}
		})
	}
}

// The usage guide must describe the environment variables that eidos reads, and
// the usage guide and the README all MCP tools.
func TestDocs_VariablesAndTools(t *testing.T) {
	usage, readme := readDoc(t, "docs/usage.md"), readDoc(t, "README.md")
	variable, tool := regexp.MustCompile(`"(EIDOS_\w+)"`), regexp.MustCompile(`Name: +"(eidos_\w+)"`)
	found := 0
	err := filepath.WalkDir(filepath.Join(repoRoot, "pkg"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range variable.FindAllStringSubmatch(string(data), -1) {
			found++
			if !strings.Contains(usage, m[1]) {
				t.Errorf("docs/usage.md does not describe %s", m[1])
			}
		}
		for _, m := range tool.FindAllStringSubmatch(string(data), -1) {
			found++
			if !strings.Contains(usage, "\n### `"+m[1]+"`\n") || !strings.Contains(readme, "`"+m[1]+"`") {
				t.Errorf("docs/usage.md or README.md does not describe the tool %s", m[1])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if found < 12 {
		t.Errorf("only found %d variables and tools", found)
	}
}

// The samples of dry-run summaries must match the real summary of the reference
// spec. "..." stands for lines that are left out.
func TestDocs_DryRunSamples(t *testing.T) {
	t.Chdir(repoRoot)
	const spec = "test/specs/mycloud.yaml"
	text, err := run("generate", "--spec", spec, "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	summaryPath := filepath.Join("cmd", "eidos", "docs_test_summary.json")
	t.Cleanup(func() {
		if err := os.Remove(summaryPath); err != nil {
			t.Error(err)
		}
	})
	if out, err := run("generate", "--spec", spec, "--dry-run", "--dry-run-output", summaryPath); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	data, err := os.ReadFile(summaryPath)
	if err != nil {
		t.Fatal(err)
	}
	var want struct{ Counts map[string]int }
	if err := json.Unmarshal(data, &want); err != nil {
		t.Fatal(err)
	}

	samples := 0
	for _, doc := range []string{"README.md", "docs/usage.md", "docs/PROJECT_DESIGN.md"} {
		content, err := os.ReadFile(doc)
		if err != nil {
			t.Fatal(err)
		}
		for _, block := range append(codeBlocks(string(content), ""), codeBlocks(string(content), "text")...) {
			if !strings.HasPrefix(block, "Eidos dry-run summary") {
				continue
			}
			samples++
			rest := bufio.NewScanner(strings.NewReader(text))
			rest.Buffer(nil, 1<<20)
			for _, line := range strings.Split(strings.TrimSpace(block), "\n") {
				found := strings.TrimSpace(line) == "..." || line == ""
				for !found && rest.Scan() {
					found = rest.Text() == line
				}
				if !found {
					t.Errorf("%s: the real summary does not have this line, or has it earlier: %q", doc, line)
					break
				}
			}
		}
		for _, block := range codeBlocks(string(content), "json") {
			var sample struct {
				ConfigPath string `json:"config_path"`
				Spec       string
				Counts     map[string]int
			}
			if json.Unmarshal([]byte(block), &sample) == nil && sample.Spec == spec && sample.ConfigPath == "" {
				samples++
				if !reflect.DeepEqual(sample.Counts, want.Counts) {
					t.Errorf("%s: counts are %v, want %v", doc, sample.Counts, want.Counts)
				}
			}
		}
	}
	if samples < 3 {
		t.Errorf("only found %d samples", samples)
	}
}

// The examples of requests to the HTTP API must be valid, without diagnostics.
func TestDocs_APIExamples(t *testing.T) {
	for _, doc := range []string{"docs/usage.md", "docs/PROJECT_DESIGN.md"} {
		examples := 0
		for _, block := range codeBlocks(readDoc(t, doc), "json") {
			var request struct{ OpenAPI, Config string }
			if json.Unmarshal([]byte(block), &request) != nil || request.OpenAPI == "" {
				continue
			}
			examples++
			if resp := api.Validate([]byte(block)); !resp.Valid || len(resp.Diagnostics) > 0 {
				t.Errorf("%s: valid = %t, diagnostics = %+v for this example:\n%s", doc, resp.Valid, resp.Diagnostics, block)
			}
		}
		if examples == 0 {
			t.Errorf("%s: found no example of a request", doc)
		}
	}
}

// Links between the documents must work.
func TestDocs_Links(t *testing.T) {
	link := regexp.MustCompile(`\]\(([^)\s:]*?)(#[^)\s]*)?\)`)
	notAnchor := regexp.MustCompile(`[^\p{L}\p{N}_ -]`)
	anchors := func(doc string) []string {
		headings := regexp.MustCompile(`(?m)^#+ +(.*)$`).FindAllStringSubmatch(doc, -1)
		found := make([]string, 0, len(headings))
		for _, m := range headings {
			anchor := notAnchor.ReplaceAllString(strings.ToLower(m[1]), "")
			found = append(found, "#"+strings.ReplaceAll(anchor, " ", "-"))
		}
		return found
	}
	for _, name := range []string{
		"README.md", "AGENTS.md", "CONTRIBUTING.md", "SECURITY.md",
		"docs/usage.md", "docs/PROJECT_DESIGN.md", "docs/standards.md",
	} {
		for _, m := range link.FindAllStringSubmatch(readDoc(t, name), -1) {
			target := name
			if m[1] != "" {
				target = filepath.Join(filepath.Dir(name), m[1])
			}
			if _, err := os.Stat(filepath.Join(repoRoot, target)); err != nil {
				t.Errorf("%s: %s does not exist", name, m[0])
			} else if m[2] != "" && !slices.Contains(anchors(readDoc(t, target)), m[2]) {
				t.Errorf("%s: %s names no heading", name, m[0])
			}
		}
	}
}
