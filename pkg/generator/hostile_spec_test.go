package generator_test

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/signalbreak-labs/eidos/pkg/generator"
	"github.com/signalbreak-labs/eidos/pkg/pipeline"
)

const (
	// hostileName ends a raw string and continues as Go code.
	hostileName = "x` ; } ; func init() { panic(\"injected\") } ; type Injected struct { Z int `"
	// hostileText also tries to leave Markdown, YAML, HCL and fmt strings.
	hostileText = hostileName + "\n---\nresource \"x\" \"y\" {}\n```\n<!--\n\"\\ ${file(\"/etc/passwd\")} %{ if true } 100% */ " +
		"{{ .Version }} {{ template \"x\" }} [[ .ProviderName ]]\r\nfunc init() { panic(\"injected\") }\n\x00\ufeff\u2028evil: true"
)

// hostileSpec returns a specification with hostile text in every place that
// takes free text, such as names, descriptions, enums, patterns and defaults.
func hostileSpec(t *testing.T) []byte {
	t.Helper()
	type m = map[string]any
	str := func(more m) m {
		out := m{"type": "string"}
		for k, v := range more {
			out[k] = v
		}
		return out
	}
	ref := func(name string) m { return m{"$ref": "#/components/schemas/" + name} }
	content := func(schema m) m { return m{"application/json": m{"schema": schema}} }
	op := func(id string, schema m, more m) m {
		out := m{
			"operationId": id + " `\"", "summary": hostileText, "description": hostileText, "tags": []any{hostileText},
			"responses": m{
				"200": m{"description": hostileText, "content": content(schema)},
				"404": m{"description": hostileText},
			},
		}
		for k, v := range more {
			out[k] = v
		}
		return out
	}
	body := m{"requestBody": m{"description": hostileText, "content": content(ref("Item"))}}
	id := m{"name": "id", "in": "path", "required": true, "description": hostileText, "schema": str(nil)}
	query := m{"name": hostileName, "in": "query", "required": true, "description": hostileText, "schema": str(nil)}
	header := m{"name": "X-`\"\n", "in": "header", "description": hostileText, "schema": str(nil)}
	spec, err := json.Marshal(m{
		"openapi":  "3.1.0",
		"info":     m{"title": "Hostile", "version": hostileText, "description": hostileText},
		"servers":  []any{m{"url": "https://example.com/`\"${x}", "description": hostileText}},
		"security": []any{m{"key`\"": []any{}}},
		"paths": m{
			"/items": m{
				"post": op("create item", ref("Item"), body),
				"get":  op("list items", m{"type": "array", "items": ref("Item")}, m{"parameters": []any{query, header}}),
			},
			"/items/{id}": m{
				"parameters": []any{id},
				"get":        op("get item", ref("Item"), nil),
				"put":        op("update item", ref("Item"), body),
				"delete":     op("delete item", ref("Item"), nil),
			},
			"/items/{id}/restart`": m{"post": op("restart item", ref("Item"), m{"parameters": []any{id}, "requestBody": body["requestBody"]})},
			"/status`\"":           m{"get": op("get status", ref("Item"), nil)},
			"/tokens":              m{"post": op("create token", ref("Item"), body)},
			"/search":              m{"get": op("search things", ref("Item"), m{"parameters": []any{query}})},
		},
		"components": m{
			"securitySchemes": m{"key`\"": m{"type": "apiKey", "in": "header", "name": "X-Key`\"\\", "description": hostileText}},
			"schemas": m{
				"Item": m{
					"type": "object", "description": hostileText, "required": []any{"name", hostileName},
					"properties": m{
						"id":        str(m{"readOnly": true}),
						"name":      str(m{"description": hostileText}),
						hostileName: str(m{"description": hostileText}),
						"a\nb`\"\\": str(m{"enum": []any{hostileName, hostileText, "\"", "`", "\\", "${x}", "%{x}"}}),
						"pattern":   str(m{"pattern": "^[`\"\\\\\n${}]*$", "description": hostileText}),
						"default":   str(m{"default": hostileText, "example": hostileText}),
						"const":     str(m{"const": hostileText}),
						"größe":     m{"type": "integer"},
						"nested`": m{"type": "object", "description": hostileText, "properties": m{
							hostileName: m{"type": "object", "properties": m{hostileName: m{"type": "integer"}}},
							"名前":        str(nil),
							"$":         str(nil),
						}},
						"list`": m{"type": "array", "items": m{"type": "object", "properties": m{hostileName: str(m{"enum": []any{hostileText}})}}},
						"union": m{"oneOf": []any{ref("Variant"), str(nil)}},
						"discriminated": m{
							"oneOf": []any{ref("One"), ref("Two")},
							"discriminator": m{"propertyName": "kind`\"", "mapping": m{
								hostileName: "#/components/schemas/One", hostileText: "#/components/schemas/Two",
							}},
						},
					},
				},
				"Variant": m{"type": "object", "properties": m{hostileName: str(nil)}},
				"One":     m{"type": "object", "properties": m{"kind`\"": str(nil), "one": str(nil)}},
				"Two":     m{"type": "object", "properties": m{"kind`\"": str(nil), "two": str(nil)}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

// hostileProviderTest runs inside the generated module, whose dependencies
// include the real HCL parser.
const hostileProviderTest = `package provider

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

func TestHostileText(t *testing.T) {
	files := 0
	check := func(name, source string) {
		file, diags := hclsyntax.ParseConfig([]byte(source), name, hcl.InitialPos)
		if diags.HasErrors() {
			t.Errorf("%s: %v\n%s", name, diags, source)
			return
		}
		files++
		hclsyntax.VisitAll(file.Body.(*hclsyntax.Body), func(node hclsyntax.Node) hcl.Diagnostics {
			call, ok := node.(*hclsyntax.FunctionCallExpr)
			if ok && !strings.HasPrefix(call.Name, "provider::") {
				t.Errorf("%s calls %s", name, call.Name)
			}
			if _, ok := node.(*hclsyntax.ConditionalExpr); ok {
				t.Errorf("%s has a template condition", name)
			}
			return nil
		})
	}
	for _, dir := range []string{"../../examples", "../../tests"} {
		_ = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || filepath.Ext(path) == ".sh" {
				return nil
			}
			source, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			check(path, string(source))
			return nil
		})
	}
	if files < 5 {
		t.Errorf("only %d configuration files were checked", files)
	}

	// Evaluating the strings, without any functions or variables, must give
	// exactly the text of the specification.
	value := func(source, name string) string {
		file, diags := hclsyntax.ParseConfig([]byte(source), "config", hcl.InitialPos)
		if diags.HasErrors() {
			t.Fatalf("%v\n%s", diags, source)
		}
		for _, block := range file.Body.(*hclsyntax.Body).Blocks {
			if attribute := block.Body.Attributes[name]; block.Type == "resource" && attribute != nil {
				v, diags := attribute.Expr.Value(nil)
				if diags.HasErrors() {
					t.Fatalf("%s: %v", name, diags)
				}
				return v.AsString()
			}
		}
		t.Fatalf("no attribute %q in %s", name, source)
		return ""
	}
	example, err := os.ReadFile("../../examples/resources/item/resource.tf")
	if err != nil {
		t.Fatal(err)
	}
	if got := value(string(example), "const"); got != HOSTILE_TEXT {
		t.Errorf("const = %q", got)
	}
	if got := value(string(example), "a_b"); got != HOSTILE_NAME {
		t.Errorf("a_b = %q", got)
	}

	// The steps of the acceptance test are checked here without running it.
	tests, err := parser.ParseFile(token.NewFileSet(), "resource_item_acceptance_test.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	var configured []string
	ast.Inspect(tests, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 2 {
			return true
		}
		if function, ok := call.Fun.(*ast.Ident); ok && function.Name == "testAccItemResourceConfig" {
			argument, err := strconv.Unquote(call.Args[1].(*ast.BasicLit).Value)
			if err != nil {
				t.Fatal(err)
			}
			config := testAccItemResourceConfig("http://localhost", argument)
			check("acceptance test", config)
			if got := value(config, "const"); got != HOSTILE_TEXT {
				t.Errorf("const = %q", got)
			}
			configured = append(configured, value(config, "a_b"))
		}
		return true
	})
	if len(configured) != 2 || configured[0] != HOSTILE_NAME || configured[1] != HOSTILE_TEXT {
		t.Errorf("the steps configure %q", configured)
	}

	server, err := providerserver.NewProtocol6WithError(New("test")())()
	if err != nil {
		t.Fatal(err)
	}
	schema, err := server.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, diag := range schema.Diagnostics {
		t.Errorf("schema: %s: %s", diag.Summary, diag.Detail)
	}
}
`

// TestHostileSpecTextStaysData checks that no text of a specification becomes
// part of the generated code, configuration or documentation structure.
func TestHostileSpecTextStaysData(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping the generated-provider test in -short mode")
	}
	provider, _, diags, err := pipeline.BuildProviderIR(hostileSpec(t), nil)
	if err != nil || diags.HasErrors() {
		t.Fatalf("BuildProviderIR() error = %v, diagnostics = %v", err, diags)
	}
	dir := t.TempDir()
	if _, err := generator.Run(provider, generator.Options{
		Mode: generator.ModeWrite, OutputDir: dir, CollectOptions: generator.DefaultCollectOptions(),
	}); err != nil {
		t.Fatal(err)
	}
	err = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		switch filepath.Ext(path) {
		case ".go":
			checkNoInjectedDecls(t, rel, source)
		case ".md":
			checkMarkdown(t, rel, string(source))
		case ".yml", ".yaml":
			var document map[string]any
			if err := yaml.Unmarshal(source, &document); err != nil || document["evil"] != nil {
				t.Errorf("%s: %v, evil = %v", rel, err, document["evil"])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	source := strings.NewReplacer(
		"HOSTILE_TEXT", strconv.Quote(hostileText), "HOSTILE_NAME", strconv.Quote(hostileName),
	).Replace(hostileProviderTest)
	runGeneratedProviderTest(t, dir, "TestHostileText", source)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	for _, args := range [][]string{{"vet", "./..."}, {"test", "./...", "-skip", "^TestAcc"}} {
		cmd := exec.CommandContext(ctx, "go", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("go %v: %v\n%s", args, err, out)
		}
	}
}

func checkNoInjectedDecls(t *testing.T, path string, source []byte) {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, source, parser.SkipObjectResolution)
	if err != nil {
		t.Errorf("%s does not parse: %v", path, err)
		return
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncDecl:
			if n.Name.Name == "init" {
				t.Errorf("%s declares func init", path)
			}
		case *ast.TypeSpec:
			if n.Name.Name == "Injected" {
				t.Errorf("%s declares type Injected", path)
			}
		}
		return true
	})
}

// checkMarkdown checks that the front matter is intact and that the schema
// section is outside code fences and comments.
func checkMarkdown(t *testing.T, path, source string) {
	t.Helper()
	if !strings.HasPrefix(source, "---\n") {
		return // not a documentation page
	}
	front, body, ok := strings.Cut(strings.TrimPrefix(source, "---\n"), "\n---\n")
	var meta map[string]any
	if err := yaml.Unmarshal([]byte(front), &meta); !ok || err != nil || len(meta) != 3 {
		t.Errorf("%s: front matter %v: %v", path, meta, err)
	}
	fence, comment := false, false
	for _, line := range strings.Split(strings.ReplaceAll(body, "\\<!--", ""), "\n") {
		if strings.HasPrefix(line, "```") {
			fence = !fence
		}
		if fence {
			continue
		}
		if opened, closed := strings.LastIndex(line, "<!--"), strings.LastIndex(line, "-->"); opened != closed {
			comment = opened > closed
		}
		if comment && strings.HasPrefix(line, "## ") {
			t.Errorf("%s: %q is inside a comment", path, line)
		}
	}
	if fence || comment || !strings.Contains(body, "\n## ") {
		t.Errorf("%s ends inside a code fence (%t) or a comment (%t)", path, fence, comment)
	}
}
