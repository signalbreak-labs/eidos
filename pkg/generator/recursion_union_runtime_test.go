package generator_test

import (
	"testing"
)

// ruleSetSpec has a oneOf in a recursive schema, one of whose alternatives
// recurses on its own: Rule.match is oneOf[string, ConditionMap], and
// ConditionMap contains itself.
const ruleSetSpec = `openapi: 3.0.3
info: {title: Rules, version: 1.0.0}
servers: [{url: 'https://api.example.com'}]
paths:
  /v1/rulesets:
    post:
      operationId: createRuleSet
      requestBody: {required: true, content: {application/json: {schema: {$ref: '#/components/schemas/RuleSet'}}}}
      responses: {'201': {description: created, content: {application/json: {schema: {$ref: '#/components/schemas/RuleSet'}}}}}
  /v1/rulesets/{name}:
    parameters: [{in: path, name: name, required: true, schema: {type: string}}]
    get:
      operationId: getRuleSet
      responses: {'200': {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/RuleSet'}}}}}
    put:
      operationId: updateRuleSet
      requestBody: {required: true, content: {application/json: {schema: {$ref: '#/components/schemas/RuleSet'}}}}
      responses: {'200': {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/RuleSet'}}}}}
    delete:
      operationId: deleteRuleSet
      responses: {'204': {description: deleted}}
components:
  schemas:
    RuleSet:
      type: object
      required: [name]
      properties:
        name: {type: string}
        rules: {type: array, items: {$ref: '#/components/schemas/Rule'}}
    Rule:
      type: object
      properties:
        match: {$ref: '#/components/schemas/Condition'}
        rules: {type: array, items: {$ref: '#/components/schemas/Rule'}}
    Condition:
      oneOf:
        - {type: string}
        - {$ref: '#/components/schemas/ConditionMap'}
    ConditionMap:
      type: object
      additionalProperties:
        anyOf:
          - {type: string}
          - {$ref: '#/components/schemas/ConditionMap'}
`

// TestGeneratedModule_CutUnionAlternative covers a oneOf at the depth where
// max_recursion_depth cuts one of its alternatives: match is an object with an
// attribute per alternative at every level, and a response with a value of the
// cut alternative there is read as null instead of failing.
func TestGeneratedModule_CutUnionAlternative(t *testing.T) {
	dir := generateModule(t, ruleSetSpec, "provider: {name: rules, version: 0.1.0}\nmax_recursion_depth: 3\n", map[string]string{
		"internal/provider/cut_union_test.go": cutUnionTest,
	})
	runGo(t, dir, "mod", "tidy")
	runGo(t, dir, "test", "-run", "TestCutUnion", "./internal/provider")
}

const cutUnionTest = `package provider

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
)

func TestCutUnion(t *testing.T) {
	ctx := context.Background()
	var sr resource.SchemaResponse
	(&RulesetResource{}).Schema(ctx, resource.SchemaRequest{}, &sr)
	if d := sr.Schema.ValidateImplementation(ctx); d.HasError() {
		t.Fatalf("schema invalid: %v", d)
	}
	rules := sr.Schema.Attributes["rules"].GetType().(basetypes.ListType)
	level := rules.ElemType.(basetypes.ObjectType)
	for depth := 1; ; depth++ {
		match, ok := level.AttrTypes["match"].(basetypes.ObjectType)
		if !ok {
			t.Fatalf("match at level %d is %s, want an object", depth, level.AttrTypes["match"])
		}
		if _, ok := match.AttrTypes["string"]; !ok {
			t.Fatalf("match at level %d has no string alternative: %s", depth, match)
		}
		next, ok := level.AttrTypes["rules"].(basetypes.ListType)
		if !ok {
			if depth != 3 {
				t.Fatalf("the rules end at level %d, want 3", depth)
			}
			if _, ok := match.AttrTypes["condition_map"]; ok {
				t.Fatalf("match at the deepest level has the cut alternative: %s", match)
			}
			break
		}
		level = next.ElemType.(basetypes.ObjectType)
	}

	body := ` + "`" + `{"name":"r","rules":[{"match":"a","rules":[{"rules":[{"match":{"k":{"x":"y"}}},{"match":"b"}]}]}]}` + "`" + `
	var data map[string]any
	dec := json.NewDecoder(strings.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&data); err != nil {
		t.Fatal(err)
	}
	model := RulesetResourceModel{Name: types.StringNull(), Rules: types.ListNull(rules.ElemType)}
	if err := applyJSONToModel(&model, data); err != nil {
		t.Fatalf("applyJSONToModel: %v", err)
	}
	deepest := model.Rules.Elements()[0].(types.Object).Attributes()["rules"].(types.List).Elements()[0].(types.Object).Attributes()["rules"].(types.List).Elements()
	if got := deepest[0].(types.Object).Attributes()["match"]; !got.IsNull() {
		t.Errorf("a value of the cut alternative = %s, want null", got)
	}
	want := types.StringValue("b")
	if got := deepest[1].(types.Object).Attributes()["match"].(types.Object).Attributes()["string"]; !got.Equal(want) {
		t.Errorf("match = %s, want %s", got, want)
	}
}
`
