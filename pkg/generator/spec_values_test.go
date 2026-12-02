package generator_test

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/api"
	"github.com/signalbreak-labs/eidos/pkg/generator"
	"github.com/signalbreak-labs/eidos/pkg/pipeline"
)

// TestSpecValuesReachValidators checks that the enum members and size bounds of
// a spec arrive exactly in the generated validators and example values.
func TestSpecValuesReachValidators(t *testing.T) {
	spec := `
openapi: 3.0.3
info: {title: Values, version: 1.0}
paths:
  /items:
    post:
      operationId: createItem
      requestBody: &body
        content: {application/json: {schema: {$ref: '#/components/schemas/Item'}}}
      responses: {201: &ok {description: OK, content: {application/json: {schema: {$ref: '#/components/schemas/Item'}}}}}
  /items/{id}:
    parameters: [{name: id, in: path, required: true, schema: {type: string}}]
    get: {operationId: getItem, responses: {200: *ok}}
    put: {operationId: updateItem, requestBody: *body, responses: {200: *ok}}
    delete: {operationId: deleteItem, responses: {204: {description: Deleted}}}
components:
  schemas:
    Item:
      type: object
      required: [big, level, ratio, code]
      properties:
        id: {type: string, readOnly: true}
        big: {type: integer, format: int64, enum: [9007199254740993, 9223372036854775807, 18446744073709551615]}
        level: {type: integer, enum: [1, 2.0, 3e0, 4.5]}
        ratio: {type: number, enum: [1, 2.5]}
        code: {type: string, enum: [1.10, 007, 1e3, off, 0x1F, v2]}
        name: {type: string, minLength: 2, maxLength: 9223372036854775807}
        tags: {type: array, items: {type: string}, maxItems: 9223372036854775807}
`
	resp := api.ValidateSpec(context.Background(), pipeline.Source{Data: []byte(spec), Name: "values.yaml"}, nil)
	if !resp.Valid || resp.IRPreview == nil {
		t.Fatalf("invalid spec: %+v", resp.Diagnostics)
	}
	cfg := buildConfigFor(resp.IRPreview)
	files, err := generator.FilesForProviderIR(resp.IRPreview, cfg, generator.DefaultCollectOptions())
	if err != nil {
		t.Fatal(err)
	}
	var resource, docs string
	for _, f := range files {
		var sb strings.Builder
		if err := f.Render(&sb); err != nil {
			t.Fatalf("render %s: %v", f.Path, err)
		}
		switch f.Path {
		case "internal/provider/resource_item.go":
			resource = sb.String()
		case "docs/resources/item.md":
			docs = sb.String()
		}
	}
	for attribute, want := range map[string]string{
		"big":   `int64validator.OneOf(9007199254740993, 9223372036854775807)`,
		"level": `int64validator.OneOf(1, 2, 3)`,
		"ratio": `Float64OneOfValidator(1.0, 2.5)`,
		"code":  `stringvalidator.OneOf("1.10", "007", "1e3", "off", "0x1F", "v2")`,
		"name":  `stringvalidator.UTF8LengthBetween(2, 9223372036854775807)`,
		"tags":  `listvalidator.SizeAtMost(9223372036854775807)`,
	} {
		if !regexp.MustCompile(`"` + attribute + `": +schema\.\w+\{[^\n]*` + regexp.QuoteMeta(want)).MatchString(resource) {
			t.Errorf("attribute %s has no validator %s", attribute, want)
		}
	}
	for _, want := range []string{`big += 9007199254740993\n`, `level += 1\n`, `code += "1\.10"\n`} {
		if !regexp.MustCompile(want).MatchString(docs) {
			t.Errorf("the example in the documentation does not match %q:\n%s", want, docs)
		}
	}
}
