package main

import (
	"context"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// authSpecs are specs whose security schemes a starter config has to tell
// apart, or that have no settings to override.
var authSpecs = map[string]string{
	"two-api-keys": `
    aKey: {type: apiKey, in: header, name: X-A-Key}
    bKey: {type: apiKey, in: header, name: X-B-Key}
    cKey: {type: apiKey, in: query, name: key}
    dKey: {type: apiKey, in: cookie, name: session}`,
	"two-oauth2": `
    app: {type: oauth2, flows: {clientCredentials: {tokenUrl: https://a.example.com/token, scopes: {}}}}
    user: {type: oauth2, flows: {authorizationCode: {authorizationUrl: https://a.example.com/auth, tokenUrl: https://b.example.com/token, scopes: {}}}}`,
	"implicit": `
    web: {type: oauth2, flows: {implicit: {authorizationUrl: https://a.example.com/auth, scopes: {read: Read.}}}}`,
	"implicit-and-password": `
    web: {type: oauth2, flows: {implicit: {authorizationUrl: https://a.example.com/auth, scopes: {}}}}
    cli: {type: oauth2, flows: {password: {tokenUrl: https://a.example.com/token, scopes: {}}}}`,
	"open-id": `
    oidc: {type: openIdConnect, openIdConnectUrl: https://a.example.com/.well-known/openid-configuration}`,
	"basic-and-bearer": `
    basic: {type: http, scheme: basic}
    bearer: {type: http, scheme: bearer}
    otherBearer: {type: http, scheme: bearer}`,
}

// swaggerImplicitSpec only has the OAuth2 flow without a token endpoint.
const swaggerImplicitSpec = `swagger: "2.0"
info: {title: Implicit, version: 2.0.0}
host: api.example.com
basePath: /api/v1
schemes: [https]
consumes: [application/json]
produces: [application/json]
securityDefinitions:
  netlifyAuth:
    type: oauth2
    flow: implicit
    authorizationUrl: https://app.example.com/authorize
security: [{netlifyAuth: []}]
paths:
  /sites:
    post:
      operationId: createSite
      parameters: [{name: site, in: body, required: true, schema: {$ref: '#/definitions/site'}}]
      responses: {"201": {description: ok, schema: {$ref: '#/definitions/site'}}}
  /sites/{site_id}:
    parameters: [{name: site_id, in: path, required: true, type: string}]
    get: {operationId: getSite, responses: {"200": {description: ok, schema: {$ref: '#/definitions/site'}}}}
    delete: {operationId: deleteSite, responses: {"204": {description: gone}}}
definitions:
  site: {type: object, properties: {id: {type: string, readOnly: true}, name: {type: string}}}
`

// sharedNamesSpec has nested attributes with the names of others that have
// different flags. The overrides in generator.yaml for these flags are for all
// attributes of a name.
const sharedNamesSpec = `openapi: 3.0.3
info: {title: Names, version: "1"}
servers: [{url: https://api.example.com}]
paths:
  /accounts:
    post:
      operationId: createAccount
      requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/Account'}}}}
      responses: {"201": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Account'}}}}}
  /accounts/{id}:
    parameters: [{name: id, in: path, required: true, schema: {type: string}}]
    get: {operationId: getAccount, responses: {"200": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Account'}}}}}}
    put:
      operationId: updateAccount
      requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/Account'}}}}
      responses: {"200": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Account'}}}}}
    delete: {operationId: deleteAccount, responses: {"204": {description: gone}}}
components:
  schemas:
    Account:
      type: object
      required: [name, label]
      properties:
        id: {type: string, readOnly: true}
        name: {type: string, x-terraform-force-new: true}
        label: {type: string}
        token: {type: string}
        status: {type: string}
        user_name: {type: string, readOnly: true}
        owner:
          type: object
          properties:
            id: {type: string}
            name: {type: string}
            label: {type: string, readOnly: true}
            token: {type: string, x-terraform-sensitive: true}
            username: {type: string}
        history:
          type: array
          items:
            type: object
            properties: {status: {type: string, readOnly: true}, zone: {type: string, x-terraform-force-new: true}}
`

func authSpec(schemes string) string {
	lines := strings.Split(strings.TrimSpace(schemes), "\n")
	names := make([]string, 0, len(lines))
	for _, line := range lines {
		name, _, _ := strings.Cut(strings.TrimSpace(line), ":")
		names = append(names, "{"+name+": []}")
	}
	return `openapi: 3.0.3
info: {title: Keys, version: "1"}
servers: [{url: https://api.example.com}]
security: [` + strings.Join(names, ", ") + `]
paths:
  /widgets:
    post:
      operationId: createWidget
      requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/Widget'}}}}
      responses: {"201": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Widget'}}}}}
  /widgets/{id}:
    parameters: [{name: id, in: path, required: true, schema: {type: string}}]
    get: {operationId: getWidget, responses: {"200": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Widget'}}}}}}
    delete: {operationId: deleteWidget, responses: {"204": {description: gone}}}
components:
  securitySchemes:` + schemes + `
  schemas:
    Widget: {type: object, required: [name], properties: {id: {type: string, readOnly: true}, name: {type: string}}}
`
}

// starterConfigSpecs returns the paths of all reference specs, and of others,
// by name.
func starterConfigSpecs(t *testing.T) map[string]string {
	t.Helper()
	specs := map[string]string{}
	for _, pattern := range []string{
		"../../test/specs/*.yaml", "../../test/specs/*/openapi.yaml", "../../pkg/generator/testdata/behavior/*.yaml",
	} {
		paths, err := filepath.Glob(pattern)
		if err != nil || len(paths) == 0 {
			t.Fatalf("%s: %v, %v", pattern, paths, err)
		}
		for _, path := range paths {
			if !strings.HasSuffix(path, "_config.yaml") {
				specs[strings.TrimPrefix(path, "../../")] = path
			}
		}
	}
	dir := t.TempDir()
	texts := map[string]string{"shared-names": sharedNamesSpec, "swagger-implicit": swaggerImplicitSpec}
	for name, schemes := range authSpecs {
		texts[name] = authSpec(schemes)
	}
	for name, text := range texts {
		path := filepath.Join(dir, name+".yaml")
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		specs[name] = path
	}
	return specs
}

// TestStarterConfigChangesNothing generates a provider from each spec, and then
// again with the unchanged starter config of generate-config and with the
// generator.yaml that generate wrote. All of them must be the same, and the
// configs must not cause any warnings.
func TestStarterConfigChangesNothing(t *testing.T) {
	specs := starterConfigSpecs(t)
	for _, name := range slices.Sorted(maps.Keys(specs)) {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			starter := filepath.Join(dir, "starter.yaml")
			mustRunEidos(t, "generate-config", "--spec", specs[name], "--output", starter)
			plain, plainWarnings := generateFiles(t, filepath.Join(dir, "plain"), "--spec", specs[name])
			written := filepath.Join(dir, "plain", "generator.yaml")
			for _, config := range []string{starter, written} {
				got, warnings := generateFiles(t, filepath.Join(dir, "with-"+filepath.Base(config)), "--spec", specs[name], "--config", config)
				if warnings != plainWarnings {
					t.Errorf("%s changes the warnings from\n%sto\n%s", filepath.Base(config), plainWarnings, warnings)
				}
				for _, path := range slices.Sorted(maps.Keys(plain)) {
					if path == ".eidos-generated.json" || path == "generator.yaml" && config == starter {
						continue // has checksums of other files, or records the spec
					}
					if body, ok := got[path]; !ok {
						t.Errorf("%s: %s is missing", filepath.Base(config), path)
					} else if body != plain[path] {
						t.Errorf("%s changes %s: %s", filepath.Base(config), path, firstDifference(plain[path], body))
					}
				}
				for path := range got {
					if _, ok := plain[path]; !ok {
						t.Errorf("%s adds %s", filepath.Base(config), path)
					}
				}
			}
		})
	}
}

// mustRunEidos runs the command line and returns its output.
func mustRunEidos(t *testing.T, args ...string) string {
	t.Helper()
	cmd, out := newTestCommand(args...)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("eidos %v: %v\n%s", args, err, out)
	}
	return out.String()
}

// generateFiles generates a provider into dir, and returns its files by path
// and the warnings that were printed.
func generateFiles(t *testing.T, dir string, args ...string) (files map[string]string, warnings string) {
	t.Helper()
	out := mustRunEidos(t, append([]string{"generate", "--output", dir}, args...)...)
	for _, line := range strings.SplitAfter(out, "\n") {
		if strings.HasPrefix(line, "warning: ") || strings.HasPrefix(line, "error: ") {
			warnings += line
		}
	}
	files = map[string]string{}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		files[filepath.ToSlash(rel)] = string(body)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files, warnings
}

// firstDifference returns the first lines that differ.
func firstDifference(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := range min(len(w), len(g)) {
		if w[i] != g[i] {
			return "line " + w[i] + " became " + g[i]
		}
	}
	return "one is longer"
}

// TestDynamicReleaseWorkflowRegenerates runs the command with which the
// regenerate-and-release workflow regenerates the provider, in a repository that
// only has the files that its header says to commit, and the spec. The commands
// write to their working directory, so they are separate processes that run in
// the repository: the test does not depend on its own working directory.
func TestDynamicReleaseWorkflowRegenerates(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping the test that builds eidos in -short mode")
	}
	binary := filepath.Join(t.TempDir(), "eidos")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	runIn(t, ".", "go", "build", "-o", binary, ".")
	for name, tc := range map[string]struct {
		spec   string
		config string // a generator.yaml that is already there
	}{
		"only a spec":                  {spec: "api/spec.yaml"},
		"config without the spec path": {spec: "spec.yaml", config: "provider: {name: mycloud-pets, version: 1.0.0}\n"},
		"config with the spec path":    {spec: "spec.yaml", config: "provider: {name: mycloud-pets, version: 1.0.0}\nspec: {path: spec.yaml}\n"},
	} {
		t.Run(name, func(t *testing.T) {
			spec, err := os.ReadFile("../../test/specs/mycloud-pets.yaml")
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			specPath := filepath.Join(dir, filepath.FromSlash(tc.spec))
			if err := os.MkdirAll(filepath.Dir(specPath), 0o750); err != nil {
				t.Fatal(err)
			}
			//nolint:gosec // The path is inside the test's own temporary directory.
			if err := os.WriteFile(specPath, spec, 0o600); err != nil {
				t.Fatal(err)
			}
			args := []string{"generate", "--spec", "./" + tc.spec, "--output", ".", "--force", "--dynamic-release"}
			if tc.config != "" {
				if err := os.WriteFile(filepath.Join(dir, "generator.yaml"), []byte(tc.config), 0o600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--config", "generator.yaml")
			}
			if out := runIn(t, dir, binary, args...); strings.Contains(out, "cannot find the spec") {
				t.Errorf("unexpected warning:\n%s", out)
			}

			workflow, err := os.ReadFile(filepath.Join(dir, ".github", "workflows", "regenerate-and-release.yml"))
			if err != nil {
				t.Fatal(err)
			}
			var parsed struct {
				Jobs map[string]struct {
					Steps []struct {
						Run string
						Env map[string]string
					}
				}
			}
			if err := yaml.Unmarshal(workflow, &parsed); err != nil {
				t.Fatal(err)
			}
			committed, _, _ := strings.Cut(string(workflow), "# Because the tag")
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				top, _, _ := strings.Cut(tc.spec, "/")
				if entry.Name() != top && !strings.Contains(committed, "#   "+entry.Name()) {
					if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
						t.Fatal(err)
					}
				}
			}
			mainFile := filepath.Join(dir, "main.go")
			if _, err := os.Stat(mainFile); err == nil {
				t.Fatal("main.go is still there")
			}

			regenerated := false
			for _, step := range parsed.Jobs["generate-and-tag"].Steps {
				command, ok := strings.CutPrefix(step.Run, "eidos ")
				if !ok {
					continue
				}
				expanded := os.Expand(strings.ReplaceAll(command, `"`, ""), func(name string) string { return step.Env[name] })
				runIn(t, dir, binary, strings.Fields(expanded)...)
				regenerated = true
			}
			if _, err := os.Stat(mainFile); err != nil || !regenerated {
				t.Errorf("the workflow does not regenerate the provider: %v", err)
			}
		})
	}
}

// runIn runs a command in dir and returns its output.
func runIn(t *testing.T, dir, name string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return string(out)
}

// TestGenerateRecordsOnlySpecsThatComeWithTheProvider checks when generator.yaml
// names the spec.
func TestGenerateRecordsOnlySpecsThatComeWithTheProvider(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		ref, output, want string
	}{
		{filepath.Join(dir, "out", "api", "spec.yaml"), filepath.Join(dir, "out"), "api/spec.yaml"},
		{filepath.Join(dir, "spec.yaml"), filepath.Join(dir, "out"), ""},
		{filepath.Join(dir, "out", "spec.yaml"), "", ""},
		{"https://example.com/spec.yaml", dir, "https://example.com/spec.yaml"},
		{"https://user:secret@example.com/spec.yaml", dir, ""},
		{"https://example.com/spec.yaml?token=secret", dir, ""},
	} {
		in := specInput{ref: tc.ref, name: tc.ref}
		if got, err := in.pathBelow(tc.output); err != nil || got != tc.want {
			t.Errorf("pathBelow(%q) of %s = %q, %v, want %q", tc.output, tc.ref, got, err, tc.want)
		}
	}
}
