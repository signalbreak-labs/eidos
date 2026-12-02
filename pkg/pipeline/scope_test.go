package pipeline

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
)

const scopeSpec = `
openapi: 3.0.3
info: {title: T, version: "1"}
tags: [just-a-string]
paths:
  /pets:
    get:
      operationId: listPets
      responses:
        "200": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Pet'}, example: 1}}}
        "404": {$ref: '#/components/responses/Missing'}
    head: {operationId: headPets, responses: {"200": {$ref: '#/components/responses/Missing'}}}
  /broken:
    get:
      operationId: getBroken
      parameters: [{in: query}]
      responses:
        "200": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Broken'}}}}
  /shared: {$ref: '#/x-items/Shared'}
x-items:
  Shared:
    get:
      operationId: getShared
      responses: {"200": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Gone'}}}}}
components:
  schemas:
    Pet: {type: object, properties: {name: {type: string}}}
    Broken: {type: object, discriminator: {}, properties: {a: {$ref: '#/components/schemas/Gone'}}}
    Unused: {type: object, properties: {a: {$ref: '#/components/schemas/Gone'}, b: {$ref: 'https://example.com/x'}}}
`

func scopeErrors(t *testing.T, spec string, cfg *config.Config) []string {
	t.Helper()
	_, _, diags, err := BuildProviderIR([]byte(spec), cfg)
	if err != nil {
		t.Fatal(err)
	}
	var errs []string
	for _, d := range diags {
		if d.Severity == diagnostics.Error {
			errs = append(errs, d.Summary+": "+d.Detail)
		}
	}
	return errs
}

func TestErrorsOutsideTheGeneratedOperationsDoNotBlock(t *testing.T) {
	cfg := func(skip, include []string) *config.Config {
		return &config.Config{SkipOperations: skip, IncludeOperations: include}
	}
	for name, tc := range map[string]struct {
		cfg  *config.Config
		want []string
	}{
		"nothing excluded": {nil, []string{
			"Missing required field: Parameter in GET /broken",
			`Unresolvable $ref: Could not resolve token "Gone" at position 3 in "#/components/schemas/Gone". The same problem occurs in 1 more place(s).`,
			"Invalid discriminator",
		}},
		"one skipped": {cfg([]string{"getBroken"}, nil), []string{
			`Unresolvable $ref: Could not resolve token "Gone" at position 3 in "#/components/schemas/Gone".`,
		}},
		"all broken ones skipped":  {cfg([]string{"getBroken", "getShared"}, nil), nil},
		"only a good one included": {cfg(nil, []string{"listPets"}), nil},
		"a broken one included": {cfg(nil, []string{"getShared"}), []string{
			`Unresolvable $ref: Could not resolve token "Gone"`,
		}},
	} {
		t.Run(name, func(t *testing.T) {
			errs := scopeErrors(t, scopeSpec, tc.cfg)
			if len(errs) != len(tc.want) {
				t.Fatalf("errors = %q, want %d", errs, len(tc.want))
			}
			for _, want := range tc.want {
				if !strings.Contains(strings.Join(errs, "\n"), want) {
					t.Errorf("%q missing from %q", want, errs)
				}
			}
		})
	}
}

// What is left out is still reported.
func TestScopedErrorsBecomeWarnings(t *testing.T) {
	_, _, diags, err := BuildProviderIR([]byte(scopeSpec), &config.Config{IncludeOperations: []string{"listPets"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"tags[0] must be an object", "Parameter in GET /broken", "#/components/schemas/Gone",
		"#/components/responses/Missing", "https://example.com/x", "discriminator propertyName must not be empty",
	} {
		found := false
		for _, d := range diags {
			found = found || (d.Severity == diagnostics.Warning && strings.Contains(d.Detail, want) &&
				strings.Contains(d.Detail, "Generation does not use this part of the spec"))
		}
		if !found {
			t.Errorf("no warning mentions %q: %v", want, diags)
		}
	}
}

// Filters select operations by their IDs. Where the operations themselves
// cannot be read, nothing shows that leaving them out is what was asked for.
func TestErrorsThatHideOperationsAlwaysBlock(t *testing.T) {
	for name, item := range map[string]string{
		"broken reference":          "{$ref: '#/x-items/Gone'}",
		"reference to a wrong kind": "{$ref: '#/components/schemas/Pet'}",
		"not an object":             "[1]",
	} {
		spec := strings.Replace(scopeSpec, "{$ref: '#/x-items/Shared'}", item, 1)
		if errs := scopeErrors(t, spec, &config.Config{IncludeOperations: []string{"listPets"}}); len(errs) != 1 {
			t.Errorf("%s: errors = %q, want one", name, errs)
		}
	}
}

// A referenced file is in scope only as far as generated operations use it.
func TestScopeFollowsFileReferences(t *testing.T) {
	dir := t.TempDir()
	entry := writeLocalRefFile(t, dir, "openapi.yaml", `
openapi: 3.0.3
info: {title: T, version: "1"}
paths:
  /pets: {$ref: 'paths.yaml'}
`)
	writeLocalRefFile(t, dir, "paths.yaml", `
get:
  operationId: good
  responses: {"200": {description: ok}}
post:
  operationId: bad
  parameters: [{in: query}]
  requestBody: {content: {application/json: {schema: {$ref: 'missing.yaml'}}}}
  responses: {"200": {description: ok}}
`)
	data, err := os.ReadFile(entry)
	if err != nil {
		t.Fatal(err)
	}
	for skip, want := range map[string]int{"bad": 0, "good": 2} {
		_, _, diags, err := BuildProviderIRContext(t.Context(), Source{Data: data, Name: entry}, &config.Config{SkipOperations: []string{skip}})
		if err != nil {
			t.Fatal(err)
		}
		got := 0
		for _, d := range diags {
			if d.Severity == diagnostics.Error {
				got++
			}
		}
		if got != want {
			t.Errorf("skipping %s: got %d errors, want %d: %v", skip, got, want, fmt.Sprint(diags))
		}
	}
}
