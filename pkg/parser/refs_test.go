package parser

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
)

// convertSource parses and converts source with the converter for its version.
func convertSource(t *testing.T, source string) (Node, *Spec, []Diagnostic) {
	t.Helper()
	root, err := LoadFile("spec.yaml", []byte(source))
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	version, _ := DetectVersion(root)
	convert := ConvertV30
	switch version {
	case Version2_0:
		convert = ConvertV2
	case Version3_1:
		convert = ConvertV31
	}
	spec, diags, err := convert(root)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	return root, spec, diags
}

// validateSource returns the conversion and validation diagnostics of source.
func validateSource(t *testing.T, source string) []Diagnostic {
	t.Helper()
	root, spec, diags := convertSource(t, source)
	version, _ := DetectVersion(root)
	return append(diags, Validate(root, spec, version)...)
}

func requireNoErrors(t *testing.T, diags []Diagnostic) {
	t.Helper()
	for _, d := range diags {
		if d.Severity == SeverityError {
			t.Errorf("unexpected error: %s", d)
		}
	}
}

func mustSchema(t *testing.T, spec *Spec, ref string) *Schema {
	t.Helper()
	resolved, diags := spec.ResolveSchemaReference(&Schema{Ref: ref, SourceLocation: spec.SourceLocation})
	if resolved == nil || resolved.Ref != "" || len(diags) != 0 {
		t.Fatalf("%s resolved to %+v (diagnostics %v)", ref, resolved, diags)
	}
	return resolved
}

func TestSchemaReferencesResolveByFullPointer(t *testing.T) {
	_, spec, diags := convertSource(t, `
openapi: 3.1.0
info: {title: T, version: "1"}
paths:
  /pets/{id}:
    get:
      responses:
        200:
          description: ok
          content:
            application/json:
              schema: {type: array, items: {title: from-path}}
components:
  schemas:
    address: {type: boolean}
    items: {type: boolean}
    My Pet: {title: spaced}
    "a/b": {title: slash}
    "50%": {title: percent}
    Owner:
      type: object
      properties:
        address: {title: nested}
      allOf:
        - {title: in-list}
      $defs:
        Tag: {title: def}
x-shared:
  Thing: {title: extension}
`)
	requireNoErrors(t, diags)
	for ref, title := range map[string]string{
		"#/components/schemas/Owner/properties/address":                                     "nested",
		"#/components/schemas/Owner/allOf/0":                                                "in-list",
		"#/components/schemas/Owner/$defs/Tag":                                              "def",
		"#/paths/~1pets~1{id}/get/responses/200/content/application~1json/schema/items":     "from-path",
		"#/paths/~1pets~1%7Bid%7D/get/responses/200/content/application~1json/schema/items": "from-path",
		"#/components/schemas/My%20Pet":                                                     "spaced",
		"#/components/schemas/My Pet":                                                       "spaced",
		"#/components/schemas/a~1b":                                                         "slash",
		"#/components/schemas/50%":                                                          "percent",
		"#/components/schemas/50%25":                                                        "percent",
		"#/x-shared/Thing":                                                                  "extension",
		"#%2Fcomponents%2Fschemas%2FOwner%2Fproperties%2Faddress":                           "nested",
		"#/paths/~1pets~1%7bid%7d/get/responses/200/content/application~1json/schema/items": "from-path",
	} {
		if got := mustSchema(t, spec, ref).Title; got != title {
			t.Errorf("%s resolved to %q, want %q", ref, got, title)
		}
	}

	loc := spec.SourceLocation
	if a, b := spec.ReferenceKey("#/components/schemas/My%20Pet", loc), spec.ReferenceKey("#/components/schemas/My Pet", loc); a != b {
		t.Errorf("two spellings of one reference have keys %q and %q", a, b)
	}
	component, _ := spec.ResolveSchemaReference(&Schema{Ref: "#/components/schemas/My%20Pet"})
	if component != spec.Components.Schemas["My Pet"] {
		t.Error("a component reference must resolve to the component itself, not a copy")
	}
}

func TestReferencesToOtherObjectKindsResolveByFullPointer(t *testing.T) {
	root, spec, _ := convertSource(t, `
openapi: 3.0.3
info: {title: T, version: "1"}
paths:
  /a/{id}:
    get:
      parameters:
        - {name: id, in: path, required: true, schema: {type: string}}
      responses:
        "200": {description: shared}
    post:
      parameters:
        - $ref: '#/paths/~1a~1%7Bid%7D/get/parameters/0'
      requestBody: {description: body, content: {}}
      responses:
        "200": {$ref: '#/paths/~1a~1%7Bid%7D/get/responses/200'}
    put:
      parameters:
        - $ref: '#/paths/~1a~1%7Bid%7D/get/parameters/0'
      requestBody: {$ref: '#/paths/~1a~1%7Bid%7D/post/requestBody'}
      responses: {"200": {description: ok}}
`)
	requireNoErrors(t, Validate(root, spec, Version3_0))
	item := spec.Paths["/a/{id}"]
	if p, _ := spec.ResolveParameterReference(&item.Post.Parameters[0]); p.Name != "id" {
		t.Errorf("parameter = %+v", p)
	}
	if r, _ := spec.ResolveResponseReference(item.Post.Responses["200"]); r.Description != "shared" {
		t.Errorf("response = %+v", r)
	}
	if rb, _ := spec.ResolveRequestBodyReference(item.Put.RequestBody); rb.Description != "body" {
		t.Errorf("request body = %+v", rb)
	}
}

func TestValidateReportsUnusableReferences(t *testing.T) {
	base := `
openapi: 3.1.0
info: {title: T, version: "1"}
paths:
  /pets:
    post:
      requestBody: %s
      responses: {"200": {description: ok}}
components:
  schemas:
    Pet: {type: object, $anchor: pet}
  requestBodies:
    Good: {content: {application/json: {schema: {$ref: '#/components/schemas/Pet'}}}}
`
	for name, tc := range map[string]struct{ body, summary, detail string }{
		"wrong kind":     {"{$ref: '#/components/schemas/Pet'}", "Wrong $ref target", "used as a request body, but it points to a schema"},
		"named map":      {"{$ref: '#/components/requestBodies'}", "Wrong $ref target", "a map of request body objects"},
		"not an object":  {"{$ref: '#/x-none'}", "Unresolvable $ref", "x-none"},
		"scalar":         {"{content: {application/json: {schema: {$ref: '#/info/title'}}}}", "Wrong $ref target", "must point to an object, but it points to a string"},
		"empty":          {"{content: {application/json: {schema: {$ref: ''}}}}", "Invalid $ref", "must not be empty"},
		"whole document": {"{content: {application/json: {schema: {$ref: '#'}}}}", "Wrong $ref target", "the whole document"},
		"anchor":         {"{content: {application/json: {schema: {$ref: '#pet'}}}}", "Invalid JSON Pointer", "$anchor references are not supported"},
		"not a string":   {"{content: {application/json: {schema: {$ref: 12}}}}", "Invalid $ref", "must be a string"},
		"misplaced":      {"{content: {application/json: {$ref: '#/components/schemas/Pet'}}}", "Misplaced $ref", "is not followed"},
		"whole map":      {"{content: {$ref: '#/components/requestBodies/Good/content'}}", "Misplaced $ref", "is not followed"},
		"file":           {"{$ref: './bodies.yaml#/Pet'}", "Non-local $ref", "only followed when the entry spec itself is loaded from a local file"},
		"remote":         {"{$ref: 'https://example.com/x.yaml'}", "Unsupported remote $ref", "https://example.com/x.yaml"},
	} {
		t.Run(name, func(t *testing.T) {
			diags := validateSource(t, fmt.Sprintf(base, tc.body))
			if !hasDiag(diags, SeverityError, tc.summary, tc.detail) {
				t.Fatalf("want %q (%q), got %v", tc.summary, tc.detail, diags)
			}
		})
	}
	requireNoErrors(t, validateSource(t, fmt.Sprintf(base, "{$ref: '#/components/requestBodies/Good'}")))
}

// A $ref key is a reference only where a reference is allowed. Elsewhere it is
// a property name or part of some literal value.
func TestRefKeysThatAreNotReferences(t *testing.T) {
	root, spec, convertDiags := convertSource(t, `
openapi: 3.1.0
info: {title: T, version: "1"}
paths:
  /schemas:
    get:
      responses:
        "200":
          description: ok
          content:
            application/json:
              schema: {$ref: '#/components/schemas/JSONSchemaProps'}
              example: {allOf: [{$ref: '#/definitions/base'}]}
              examples:
                one: {value: {$ref: '#/definitions/base'}}
components:
  schemas:
    JSONSchemaProps:
      type: object
      properties:
        $ref: {type: string, description: a property}
        $schema: {type: string}
      patternProperties:
        $ref: {type: string}
      default: {$ref: 'urn:none'}
      example: {link: {$ref: '#/components/schemas/JSONSchemaProps'}}
      enum: [{$ref: '#/nope'}]
      const: {$ref: 12}
      x-docs: {$ref: 'https://example.com/docs.yaml#/pet'}
  examples:
    Stored: {value: {$ref: '#/definitions/base'}}
`)
	diags := slices.Concat(convertDiags, Validate(root, spec, Version3_1))
	for _, d := range diags {
		if strings.Contains(d.Summary, "$ref") || d.Summary == "Circular schema reference" || d.Severity == SeverityError {
			t.Errorf("unexpected diagnostic: %s", d)
		}
	}
	props := spec.Components.Schemas["JSONSchemaProps"]
	if props.Ref != "" || props.Properties["$ref"] == nil || props.Properties["$ref"].Description != "a property" {
		t.Errorf("property named $ref was not kept: %+v", props.Properties)
	}
}

func TestPathItemReferences(t *testing.T) {
	_, spec, _ := convertSource(t, `
openapi: 3.1.0
info: {title: T, version: "1"}
paths:
  /pets:
    $ref: '#/components/pathItems/Pets'
    summary: local
    parameters:
      - {name: trace, in: header, description: local}
    delete: {operationId: deletePets}
    get: {operationId: localList}
  /v2/pets: {$ref: '#/paths/~1pets'}
  /more: {$ref: '#/x-items/More'}
  /loop: {$ref: '#/paths/~1loop'}
components:
  pathItems:
    Pets:
      summary: shared
      parameters:
        - {name: trace, in: header, description: shared}
        - {name: trace, in: query}
      get: {operationId: listPets}
      post: {operationId: createPet}
x-items:
  More:
    get: {operationId: more}
`)
	pets, diags := spec.ResolvePathItemReference(spec.Paths["/pets"])
	if pets.Ref != "" || pets.Post == nil || pets.Post.OperationID != "createPet" || pets.Delete == nil || pets.Summary != "local" {
		t.Fatalf("/pets = %+v", pets)
	}
	if pets.Get.OperationID != "localList" || !hasDiag(diags, SeverityWarning, "Operation declared twice", "GET") {
		t.Errorf("GET = %+v, diagnostics = %v; want the local operation and a warning", pets.Get, diags)
	}
	if len(pets.Parameters) != 2 || pets.Parameters[0].Description != "local" || pets.Parameters[1].In != "query" {
		t.Errorf("parameters = %+v, want the local header parameter and the shared query parameter", pets.Parameters)
	}

	alias, _ := spec.ResolvePathItemReference(spec.Paths["/v2/pets"])
	if alias.Post == nil || alias.Delete == nil {
		t.Fatalf("/v2/pets = %+v, want the operations of /pets", alias)
	}
	alias.Post = nil
	if again, _ := spec.ResolvePathItemReference(spec.Paths["/v2/pets"]); again.Post == nil || spec.Components.PathItems["Pets"].Post == nil {
		t.Error("changing one resolved path item changed another")
	}

	if more, _ := spec.ResolvePathItemReference(spec.Paths["/more"]); more.Get == nil || more.Get.OperationID != "more" {
		t.Errorf("/more = %+v, want the operation from the extension", more)
	}
	if loop, _ := spec.ResolvePathItemReference(spec.Paths["/loop"]); loop == nil || loop.Get != nil {
		t.Errorf("/loop = %+v, want it unresolved", loop)
	}
}

func TestReferenceName(t *testing.T) {
	for ref, want := range map[string]string{
		"#/components/schemas/Pet":                         "Pet",
		"#/components/schemas/My%20Pet":                    "My Pet",
		"#/definitions/a~1b":                               "a/b",
		"./schemas/pet.yaml":                               "pet",
		"./schemas/pet.yaml#/Pet":                          "Pet",
		"#/components/schemas/Owner/properties/address":    "address",
		"#/components/schemas/Owner/properties/items":      "items",
		"#/components/schemas/items":                       "items",
		"#/components/schemas/Owner/allOf/0":               "",
		"#/paths/~1a/get/responses/200/content/x/schema":   "",
		"#/components/schemas/Owner/properties/tags/items": "",
		"": "",
	} {
		if got := ReferenceName(ref); got != want {
			t.Errorf("ReferenceName(%q) = %q, want %q", ref, got, want)
		}
	}
}

// writeRefTree writes files below a fresh directory and returns it. Keys are
// slash-separated paths.
func writeRefTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		writeParserRefFile(t, dir, name, content)
	}
	return dir
}

func validateRefFile(t *testing.T, entry, refRoot string) []Diagnostic {
	t.Helper()
	data, err := os.ReadFile(entry)
	if err != nil {
		t.Fatal(err)
	}
	root, err := LoadFile(entry, data)
	if err != nil {
		t.Fatal(err)
	}
	spec, _, err := ConvertV30(root)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan []Diagnostic, 1)
	go func() {
		if enableErr := EnableLocalReferences(spec, root, entry, refRoot, Version3_0); enableErr != nil {
			done <- referenceDiagnostic(SourceLocation{}, "enable", enableErr.Error())
			return
		}
		done <- Validate(root, spec, Version3_0)
	}()
	select {
	case diags := <-done:
		return diags
	case <-time.After(10 * time.Second):
		t.Fatal("resolving the reference blocked")
		return nil
	}
}

const forbiddenPath = "Forbidden $ref path"

func TestFileReferencesAreConfined(t *testing.T) {
	secret := "Secret: {type: string, description: hunter2}\n"
	for name, tc := range map[string]struct {
		ref   string
		setup func(t *testing.T, dir string)
	}{
		"parent traversal":        {ref: "../secret.yaml#/Secret"},
		"traversal through a dir": {ref: "sub/../../secret.yaml#/Secret"},
		"encoded traversal":       {ref: "%2e%2e/secret.yaml#/Secret"},
		"same prefix as the root": {ref: "../api-secret/s.yaml#/Secret"},
		"missing file outside":    {ref: "../does-not-exist.yaml#/Secret"},
		"character device":        {ref: strings.Repeat("../", 20) + "dev/zero#/x"},
		"symlink to a file": {ref: "link.yaml#/Secret", setup: func(t *testing.T, dir string) {
			symlink(t, filepath.Join(dir, "secret.yaml"), filepath.Join(dir, "api", "link.yaml"))
		}},
		"symlink to a directory": {ref: "out/secret.yaml#/Secret", setup: func(t *testing.T, dir string) {
			symlink(t, dir, filepath.Join(dir, "api", "out"))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := writeRefTree(t, map[string]string{
				"secret.yaml":       secret,
				"api-secret/s.yaml": secret,
				"api/sub/x.yaml":    "{}",
				"api/openapi.yaml":  localRefLimitEntry("'" + tc.ref + "'"),
			})
			if tc.setup != nil {
				tc.setup(t, dir)
			}
			diags := validateRefFile(t, filepath.Join(dir, "api", "openapi.yaml"), "")
			if !hasDiag(diags, SeverityError, forbiddenPath, "EIDOS_REF_ROOT") {
				t.Fatalf("diagnostics = %v, want %q", diags, forbiddenPath)
			}
		})
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}
}

func TestFileReferencesReadOnlyRegularFiles(t *testing.T) {
	dir := writeRefTree(t, map[string]string{
		"fifo.yaml": localRefLimitEntry("./pipe.yaml#/x"),
		"dir.yaml":  localRefLimitEntry("./sub#/x"),
		"sub/x":     "",
	})
	makeFIFO(t, filepath.Join(dir, "pipe.yaml"))
	for entry, detail := range map[string]string{"fifo.yaml": "is not a regular file", "dir.yaml": "is a directory"} {
		if diags := validateRefFile(t, filepath.Join(dir, entry), ""); !hasDiag(diags, SeverityError, "Unresolvable $ref", detail) {
			t.Errorf("%s: diagnostics = %v, want %q", entry, diags, detail)
		}
	}
}

// A layout whose entry spec sits next to, not above, its shared files works
// once the operator names a directory that contains both. A root that does not
// contain the entry spec must not widen anything.
func TestReferenceRootWidensConfinement(t *testing.T) {
	dir := writeRefTree(t, map[string]string{
		"project/api/openapi.yaml":   localRefLimitEntry("../schemas/pet.yaml#/Pet"),
		"project/schemas/pet.yaml":   "Pet: {type: object, properties: {up: {$ref: '../../outside.yaml#/X'}}}\n",
		"project/schemas/plain.yaml": "Pet: {type: object}\n",
		"project/api/plain.yaml":     localRefLimitEntry("../schemas/plain.yaml#/Pet"),
		"outside.yaml":               "X: {type: string}\n",
		"elsewhere/placeholder.yaml": "{}",
	})
	project := filepath.Join(dir, "project")
	plain := filepath.Join(project, "api", "plain.yaml")
	if diags := validateRefFile(t, plain, project); len(diags) != 0 {
		t.Errorf("with the project as root: diagnostics = %v, want none", diags)
	}
	for _, root := range []string{"", filepath.Join(dir, "elsewhere"), filepath.Join(project, "schemas")} {
		if diags := validateRefFile(t, plain, root); !hasDiag(diags, SeverityError, forbiddenPath, "") {
			t.Errorf("with root %q: diagnostics = %v, want %q", root, diags, forbiddenPath)
		}
	}
	diags := validateRefFile(t, filepath.Join(project, "api", "openapi.yaml"), project)
	if !hasDiag(diags, SeverityError, forbiddenPath, "../../outside.yaml") {
		t.Errorf("diagnostics = %v, want the reference that leaves the widened root rejected", diags)
	}
}

func TestCyclesAcrossFilesAreReportedAndMarked(t *testing.T) {
	dir := writeRefTree(t, map[string]string{
		"openapi.yaml": localRefLimitEntry("./sub/schemas.yaml#/Pet"),
		"sub/schemas.yaml": `
Pet:
  type: object
  properties:
    parent: {$ref: '#/Pet'}
    friends: {type: array, items: {$ref: 'schemas.yaml#/Pet'}}
    owner: {$ref: '#/Owner'}
    name: {$ref: '#/Name'}
Owner:
  type: object
  properties:
    pets: {type: array, items: {$ref: '#/Pet'}}
Name: {type: string}
`,
	})
	root, spec := parseParserRefEntry(t, filepath.Join(dir, "openapi.yaml"))
	diags := Validate(root, spec, Version3_0)
	if !hasDiag(diags, SeverityInfo, "Circular schema reference", "#/Pet") || !hasDiag(diags, SeverityInfo, "Circular schema reference", "#/Owner") {
		t.Errorf("diagnostics = %v, want both cycles reported", diags)
	}
	pet, _ := spec.ResolveSchemaReference(spec.Components.Schemas["Value"])
	for name, want := range map[string]bool{"parent": true, "owner": true, "name": false} {
		if got := pet.Properties[name].Opaque; got != want {
			t.Errorf("%s: Opaque = %v, want %v", name, got, want)
		}
	}
	if items, ok := pet.Properties["friends"].Items.(*Schema); !ok || !items.Opaque {
		t.Errorf("friends items = %+v, want an Opaque reference", pet.Properties["friends"].Items)
	}
	owner, _ := spec.ResolveSchemaReference(pet.Properties["owner"])
	back, _ := spec.ResolveSchemaReference(owner.Properties["pets"].Items.(*Schema))
	if back != pet {
		t.Error("two spellings of one file reference resolved to different objects")
	}
}

// A discriminator mapping names alternatives of a schema; it does not nest
// them. Whether it is written before or after real references to the same
// schema must not matter.
func TestDiscriminatorMappingIsNotACycle(t *testing.T) {
	const paths = "paths: {}\n"
	const schemas = `components:
  schemas:
    Pet:
      type: object
      discriminator: {propertyName: kind, mapping: {dog: '#/components/schemas/Dog'}}
    Dog:
      allOf: [{$ref: '#/components/schemas/Pet'}, {type: object}]
    Kennel:
      type: object
      properties: {resident: {$ref: '#/components/schemas/Dog'}}
`
	const head = "openapi: 3.0.3\ninfo: {title: T, version: '1'}\n"
	for _, source := range []string{head + paths + schemas, head + schemas + paths} {
		_, spec, diags := convertSource(t, source)
		if hasDiagSummary(diags, "Circular schema reference") || spec.Components.Schemas["Kennel"].Properties["resident"].Opaque {
			t.Errorf("a discriminator mapping was taken for a cycle: %v", diags)
		}
	}
}

func denseSpec(schemas int) string {
	var b strings.Builder
	b.WriteString("openapi: 3.0.3\ninfo: {title: T, version: '1'}\npaths: {}\ncomponents:\n  schemas:\n")
	for i := range schemas {
		fmt.Fprintf(&b, "    S%d:\n      type: object\n      properties:\n", i)
		for j, step := range []int{1, 7, 131} {
			fmt.Fprintf(&b, "        p%d: {$ref: '#/components/schemas/S%d'}\n", j, (i*step+step)%schemas)
		}
	}
	return b.String()
}

// Every schema of a large domain model can reach every other one. Such a spec
// is ordinary: it must be accepted, and quickly. The bound is generous enough
// for a slow machine and still far below what anything quadratic needs.
func TestLargeConnectedSchemaGraph(t *testing.T) {
	start := time.Now()
	diags := validateSource(t, denseSpec(4000))
	if elapsed := time.Since(start); elapsed > 20*time.Second {
		t.Errorf("took %v", elapsed)
	}
	requireNoErrors(t, diags)
}

func TestExtensionsAreNotEntries(t *testing.T) {
	const operation = `{get: {operationId: sneaky, responses: {"200": {description: ok}}}}`
	for _, version := range []string{"openapi: 3.0.3", "openapi: 3.1.0", `swagger: "2.0"`} {
		t.Run(version, func(t *testing.T) {
			components := ""
			if strings.HasPrefix(version, "openapi") {
				components = "components:\n  x-note: 1\n  schemas: {x-real: {type: string}}\n"
			}
			root, spec, diags := convertSource(t, version+`
info: {title: T, version: "1"}
paths:
  x-scalar: 1
  x-item: `+operation+`
  X-Upper: `+operation+`
  /widgets:
    get:
      operationId: listWidgets
      responses:
        x-responses: {a: 1}
        "200": {description: ok}
`+components)
			detected, _ := DetectVersion(root)
			diags = append(diags, Validate(root, spec, detected)...)
			if len(diags) != 0 {
				t.Errorf("diagnostics = %v, want none", diags)
			}
			if len(spec.Paths) != 1 || len(spec.Paths["/widgets"].Get.Responses) != 1 {
				t.Errorf("paths = %v, responses = %v", spec.Paths, spec.Paths["/widgets"].Get.Responses)
			}
			if components != "" && spec.Components.Schemas["x-real"] == nil {
				t.Error("a component may be named x-…")
			}
		})
	}
}

// Diagnostics come out in document order on every run.
func TestDiagnosticOrderIsStable(t *testing.T) {
	var b strings.Builder
	b.WriteString("openapi: 3.0.3\ninfo: {title: T, version: '1'}\npaths:\n")
	for i := range 12 {
		fmt.Fprintf(&b, "  /r%d:\n    get:\n      parameters: [{in: query}, {name: n, in: nowhere}]\n      responses: {'200': {}, '404': {}, abc: {description: x}}\n", i)
	}
	want := fmt.Sprint(validateSource(t, b.String()))
	if !strings.Contains(want, `Response "404" in GET /r11`) {
		t.Fatalf("the response code is missing from %s", want)
	}
	for range 10 {
		if got := fmt.Sprint(validateSource(t, b.String())); got != want {
			t.Fatalf("diagnostics differ between runs:\n%s\n%s", want, got)
		}
	}
	if first, last := strings.Index(want, "GET /r0 "), strings.Index(want, "GET /r11 "); first < 0 || last < first {
		t.Error("diagnostics are not in document order")
	}
}

func TestValidateSemanticChecks(t *testing.T) {
	diags := validateSource(t, `
openapi: 3.0.3
info: {title: T, version: "1"}
paths:
  /pets/{id}/{tag}:
    parameters:
      - $ref: '#/components/parameters/ID'
    get:
      operationId: same
      responses: {"200": {description: ok}, "2XX": {description: ok}, default: {description: ok}}
    put:
      operationId: other
      parameters:
        - {name: tag, in: path, required: true}
        - {name: extra, in: path, required: true}
        - {name: b, in: body}
      responses: {"999": {description: no}, abc: {description: no}}
  /owners:
    get:
      operationId: same
      responses: {"200": {description: ok}}
components:
  parameters:
    ID: {name: id, in: path, required: true}
`)
	for _, want := range []struct {
		severity        Severity
		summary, detail string
	}{
		{SeverityWarning, "Duplicate operationId", `"same" is used by both GET /pets/{id}/{tag} and GET /owners`},
		{SeverityError, "Invalid parameter location", `"b" in PUT /pets/{id}/{tag} has in: "body"`},
		{SeverityWarning, "Invalid response code", `"999"`},
		{SeverityWarning, "Invalid response code", `"abc"`},
		{SeverityWarning, "Undeclared path parameter", "GET /pets/{id}/{tag} has the placeholder {tag}"},
		{SeverityWarning, "Unused path parameter", `PUT /pets/{id}/{tag} declares the path parameter "extra"`},
	} {
		if !hasDiag(diags, want.severity, want.summary, want.detail) {
			t.Errorf("missing %s %q (%s) in %v", want.severity, want.summary, want.detail, diags)
		}
	}
	if len(diags) != 6 {
		t.Errorf("got %d diagnostics, want 6: %v", len(diags), diags)
	}
}

// Keywords and types are checked wherever a schema can appear, including
// response bodies, headers, and files a reference leads to.
func TestValidateChecksEveryObject(t *testing.T) {
	const bad = `{type: strng, bogusKeyword: 1}`
	dir := writeRefTree(t, map[string]string{
		"shared.yaml": "Bad: " + bad + "\n",
		"openapi.yaml": `
openapi: 3.0.3
info: {title: T, version: "1"}
paths:
  /pets:
    post:
      requestBody: {content: {application/json: {schema: ` + bad + `}}}
      responses:
        "200":
          description: ok
          headers: {X-Rate: {schema: ` + bad + `, bogusHeaderKey: 1}}
          content:
            application/json:
              schema: ` + bad + `
              bogusMediaKey: 1
              examples: {one: {value: {bogus: 1}, bogusExampleKey: 1}}
    get:
      responses:
        "200": {description: ok, content: {application/json: {schema: {$ref: './shared.yaml#/Bad'}}}}
`,
	})
	diags := validateRefFile(t, filepath.Join(dir, "openapi.yaml"), "")
	counts := map[string]int{}
	for _, d := range diags {
		counts[d.Summary]++
		if d.SourceLocation == nil || !strings.HasPrefix(d.SourceLocation.Path, "#/") {
			t.Errorf("no JSON Pointer on %s", d)
		}
	}
	if counts["Unsupported schema type"] != 4 || counts["Unsupported keyword"] != 7 {
		t.Errorf("counts = %v in %v", counts, diags)
	}

	v2 := validateSource(t, `
swagger: "2.0"
info: {title: T, version: "1"}
paths:
  /pets:
    get:
      parameters:
        - {name: a, in: query, type: strng}
        - {name: b, in: query, type: array, collectionFormat: multi, items: {type: intger, collectionFormat: csv}}
      responses:
        "200": {description: ok, headers: {X: {type: nmber}}}
`)
	for _, typ := range []string{"strng", "intger", "nmber"} {
		if !hasDiag(v2, SeverityWarning, "Unsupported schema type", typ) {
			t.Errorf("type %q not reported in %v", typ, v2)
		}
	}
	if len(v2) != 3 {
		t.Errorf("diagnostics = %v, want exactly the three type warnings", v2)
	}
}

func TestIgnoredRefSiblingsAreReported(t *testing.T) {
	const body = `
info: {title: T, version: "1"}
paths:
  /pets: {$ref: '#/x-items/Pets', summary: allowed}
x-items:
  Pets:
    get:
      responses:
        "200": {$ref: '#/%[1]s/responses/OK', description: harmless, headers: {}}
%[2]s
`
	const components = `schemas:
  Name: {type: string}
  Pet:
    type: object
    properties:
      a: {$ref: '#/%[1]s/Name', readOnly: true, minLength: 1}
      b: {$ref: '#/%[1]s/Name', minLength: 2, readOnly: true, description: harmless}
      c: {$ref: '#/%[1]s/Name', deprecated: true}
      d: {$ref: '#/%[1]s/Name', description: harmless, x-vendor: 1}
      e: {$ref: '#/%[1]s/Name', x-terraform-force-new: true}
`
	indent := func(s string) string { return "  " + strings.ReplaceAll(strings.TrimSpace(s), "\n", "\n  ") }
	v3 := fmt.Sprintf(body, "components", "components:\n"+
		indent(fmt.Sprintf(components, "components/schemas"))+"\n  responses:\n    OK: {description: ok}\n")
	v2 := fmt.Sprintf(strings.ReplaceAll(body, "#/%[1]s/responses", "#/responses"), "",
		"responses:\n  OK: {description: ok}\n"+strings.Replace(fmt.Sprintf(components, "definitions"), "schemas:", "definitions:", 1))
	v2 = strings.ReplaceAll(v2, ", summary: allowed", "")

	const summary = "Keywords next to $ref are ignored"
	for version, source := range map[string]string{"3.0": "openapi: 3.0.3" + v3, "2.0": `swagger: "2.0"` + v2} {
		diags := validateSource(t, source)
		for _, want := range []string{
			"2 reference(s) declare minLength, readOnly",
			"1 reference(s) declare deprecated",
			"1 reference(s) declare x-terraform-force-new",
			"1 reference(s) declare headers",
			"OpenAPI " + version,
		} {
			if !hasDiag(diags, SeverityWarning, summary, want) {
				t.Errorf("%s: %q not reported in %v", version, want, diags)
			}
		}
		if len(diags) != 4 {
			t.Errorf("%s: got %d diagnostics, want 4: %v", version, len(diags), diags)
		}
	}
	// In 3.1 they apply to a schema reference, so only the response's remain.
	if diags := validateSource(t, "openapi: 3.1.0"+v3); len(diags) != 1 || !hasDiag(diags, SeverityWarning, summary, "headers") {
		t.Errorf("3.1: diagnostics = %v, want only the ignored headers", diags)
	}
}

// A value that is not a usable number must not become a bound of 0, which the
// generated provider would enforce.
func TestUnusableConstraintsAreDropped(t *testing.T) {
	const keywords = `type: number, minimum: none, maximum: .inf, multipleOf: {}, exclusiveMinimum: no-bound, minLength: 1.5, maxLength: -1, minItems: many, maxItems: [1]`
	for version, source := range map[string]string{
		"3.1": "openapi: 3.1.0\ncomponents: {schemas: {S: {" + keywords + "}}}\n",
		"3.0": "openapi: 3.0.3\npaths: {}\ncomponents: {schemas: {S: {" + keywords + "}}}\n",
		"2.0": "swagger: '2.0'\npaths: {}\ndefinitions: {S: {" + keywords + "}}\n",
	} {
		_, spec, diags := convertSource(t, source)
		s := spec.Components.Schemas["S"]
		if s.Minimum != nil || s.Maximum != nil || s.MultipleOf != nil || s.ExclusiveMinimum != nil ||
			s.MinLength != nil || s.MaxLength != nil || s.MinItems != nil || s.MaxItems != nil {
			t.Errorf("%s: a constraint was made up: %+v", version, s)
		}
		warnings := 0
		for _, d := range diags {
			if d.Severity == SeverityWarning && strings.Contains(d.Detail, "it is ignored (at #/") {
				warnings++
			}
		}
		if warnings != 8 {
			t.Errorf("%s: got %d warnings, want one per keyword (8): %v", version, warnings, diags)
		}
	}
	_, spec, diags := convertSource(t, "openapi: 3.1.0\ncomponents: {schemas: {S: {minimum: 0, maxLength: 0, exclusiveMaximum: 5}}}\n")
	s := spec.Components.Schemas["S"]
	if len(diags) != 0 || s.Minimum == nil || *s.Minimum != "0" || s.MaxLength == nil || *s.MaxLength != 0 || s.ExclusiveMaximum != json.Number("5") {
		t.Errorf("declared bounds were lost: %+v, %v", s, diags)
	}
}

func TestDiagnosticsNameTheOffendingValue(t *testing.T) {
	_, _, diags := convertSource(t, `
openapi: 3.0.3
paths: {}
components:
  schemas:
    Pet:
      type: object
      properties:
        tags: {type: array, items: [{type: string}]}
    All: {allOf: {type: object}}
`)
	for _, want := range []string{
		"expected a schema object, got an array; it is ignored (at #/components/schemas/Pet/properties/tags/items)",
		"expected an array of schemas, got an object; it is ignored (at #/components/schemas/All/allOf)",
	} {
		if !hasDiag(diags, SeverityWarning, "", want) {
			t.Errorf("missing %q in %v", want, diags)
		}
	}
	if diagnostics.Diagnostics(diags).HasErrors() || strings.Contains(fmt.Sprint(diags), "parser.") {
		t.Errorf("diagnostics mention Go types or block generation: %v", diags)
	}
}

// explodes reports whether p explicitly sets explode: true.
func explodes(p *Parameter) bool { return p.Explode != nil && *p.Explode }

func TestQueryArraySeparator(t *testing.T) {
	yes, no := true, false
	for _, tc := range []struct {
		style   string
		explode *bool
		want    string
		ok      bool
	}{
		{"", nil, "", true}, {"form", nil, "", true}, {"form", &yes, "", true}, {"form", &no, ",", true}, {"", &no, ",", true},
		{"spaceDelimited", nil, " ", true}, {"pipeDelimited", nil, "|", true}, {"pipeDelimited", &no, "|", true}, {"pipeDelimited", &yes, "", true},
		{"deepObject", &yes, "", false}, {"exotic", nil, "", false},
	} {
		if got, ok := QueryArraySeparator(tc.style, tc.explode); got != tc.want || ok != tc.ok {
			t.Errorf("QueryArraySeparator(%q, %v) = %q, %v; want %q, %v", tc.style, tc.explode, got, ok, tc.want, tc.ok)
		}
	}
	_, spec, _ := convertSource(t, `
swagger: "2.0"
paths:
  /a:
    get:
      parameters:
        - {name: ",", in: query, type: array, items: {type: string}}
        - {name: ",", in: query, type: array, collectionFormat: csv, items: {type: string}}
        - {name: " ", in: query, type: array, collectionFormat: ssv, items: {type: string}}
        - {name: "\t", in: query, type: array, collectionFormat: tsv, items: {type: string}}
        - {name: "|", in: query, type: array, collectionFormat: pipes, items: {type: string}}
        - {name: "", in: query, type: array, collectionFormat: multi, items: {type: string}}
`)
	for i, p := range spec.Paths["/a"].Get.Parameters {
		if got, ok := QueryArraySeparator(p.Style, p.Explode); got != p.Name || !ok {
			t.Errorf("parameter %d: separator = %q, %v; want %q", i, got, ok, p.Name)
		}
	}
}
