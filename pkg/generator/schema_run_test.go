package generator_test

import (
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/generator"
	"github.com/signalbreak-labs/eidos/pkg/pipeline"
)

// schemaRunSpec covers schema constructs whose meaning only shows when a
// provider server plans, validates and applies values.
const schemaRunSpec = `
openapi: 3.1.0
info: {title: mycloud, version: "1"}
paths:
  /widgets:
    post:
      operationId: createWidget
      requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/WidgetInput'}}}}
      responses: {"201": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Widget'}}}}}
  /widgets/{id}:
    parameters: [{name: id, in: path, required: true, schema: {type: string}}]
    get: {operationId: getWidget, responses: {"200": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Widget'}}}}}}
    put:
      operationId: updateWidget
      requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/WidgetInput'}}}}
      responses: {"200": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Widget'}}}}}
    delete: {operationId: deleteWidget, responses: {"204": {description: gone}}}
components:
  schemas:
    Count: {type: integer}
    Cat: {type: object, properties: {name: {type: string}, lives: {type: integer}}}
    Dog: {type: object, properties: {name: {type: string}, tricks: {type: integer}, age: {type: integer}}}
    Common:
      type: object
      properties:
        id: {type: string, readOnly: true}
        zone: {type: string, x-terraform-force-new: true}
        name: {type: string}
        ID: {type: string}
        fooBar: {type: string}
        foo_bar: {type: integer}
        amount: {oneOf: [{type: integer}, {type: number}]}
        pet: {oneOf: [{$ref: '#/components/schemas/Cat'}, {$ref: '#/components/schemas/Dog'}]}
        pets: {type: array, items: {oneOf: [{$ref: '#/components/schemas/Cat'}, {$ref: '#/components/schemas/Dog'}]}}
        nested:
          oneOf:
            - oneOf: [{type: string}, {type: integer}]
            - {type: object, properties: {a: {type: string}}}
        anything: {}
        matrix: {type: array, items: {type: array, items: {type: integer, maximum: 9}}}
        groups: {type: object, additionalProperties: {type: array, items: {$ref: '#/components/schemas/Dog'}}}
        size: {type: integer}
        limited: {type: integer, minimum: 0.5, maximum: 9223372036854775807, multipleOf: 2.5, not: {const: 10}}
        ratio: {type: number, enum: [0.1, 2.5]}
        step: {type: number, multipleOf: 0.1}
        text: {type: string, maxLength: 5}
        word: {type: string, pattern: '^[\u00e0-\u00ff]+$'}
        level: {type: integer, const: 5}
        flag: {type: boolean, enum: [true, null]}
        codes: {type: array, minItems: 1, items: {type: string, pattern: '^[a-z]+$'}}
        labels: {type: object, minProperties: 1, additionalProperties: {type: string}, propertyNames: {pattern: '^[a-z]+$'}}
        rules: {type: array, maxItems: 1, items: {type: object, properties: {port: {type: integer}}}}
        options:
          type: object
          properties: {fast: {type: boolean}, mode: {type: string}}
          dependentRequired: {fast: [mode]}
        note: {anyOf: [{type: string}, {type: 'null'}]}
      dependentRequired: {text: [size]}
    WidgetInput:
      allOf:
        - $ref: '#/components/schemas/Common'
        - type: object
          required: [name]
          properties:
            owner: {type: string}
            access:
              type: object
              properties: {user: {type: string}, password: {type: string}}
            accounts:
              type: array
              items: {type: object, properties: {user: {type: string}, password: {type: string}}}
    Widget:
      allOf:
        - $ref: '#/components/schemas/Common'
        - type: object
          properties:
            owner: {type: object, properties: {id: {type: string}}}
            access:
              type: object
              required: [key]
              properties: {user: {type: string}, key: {type: string, readOnly: true}}
            accounts:
              type: array
              items: {type: object, properties: {user: {type: string}}}
`

// schemaRunHarness drives the generated provider through the protocol-6 server
// of the framework, the way Terraform does.
const schemaRunHarness = `package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

type harness struct {
	t      *testing.T
	server tfprotov6.ProviderServer
	typ    tftypes.Object
	schema *tfprotov6.Schema
	sent   map[string]any
}

// newHarness starts the provider for an API that returns what it gets, after
// respond changed it.
func newHarness(t *testing.T, respond func(map[string]any)) *harness {
	h := &harness{t: t}
	stored := map[string]any{}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.Method {
		case http.MethodPost, http.MethodPut:
			h.sent, stored = map[string]any{}, map[string]any{}
			dec := json.NewDecoder(req.Body)
			dec.UseNumber()
			if err := dec.Decode(&h.sent); err != nil {
				t.Error(err)
			}
			for name, value := range h.sent {
				stored[name] = value
			}
			stored["id"] = "w1"
			respond(stored)
			if req.Method == http.MethodPost {
				w.WriteHeader(http.StatusCreated)
			}
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_ = json.NewEncoder(w).Encode(stored)
	}))
	t.Cleanup(api.Close)

	var err error
	if h.server, err = providerserver.NewProtocol6WithError(New("test")())(); err != nil {
		t.Fatal(err)
	}
	schemas, err := h.server.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	h.check(err, schemas.Diagnostics)
	configType := schemas.Provider.ValueType().(tftypes.Object)
	config := nulls(configType)
	config["endpoint"] = tftypes.NewValue(tftypes.String, api.URL)
	configured, err := h.server.ConfigureProvider(context.Background(), &tfprotov6.ConfigureProviderRequest{
		Config: h.encode(configType, tftypes.NewValue(configType, config)),
	})
	h.check(err, configured.Diagnostics)
	h.schema = schemas.ResourceSchemas["mycloud_widget"]
	h.typ = h.schema.ValueType().(tftypes.Object)
	return h
}

func nulls(typ tftypes.Object) map[string]tftypes.Value {
	values := map[string]tftypes.Value{}
	for name, t := range typ.AttributeTypes {
		values[name] = tftypes.NewValue(t, nil)
	}
	return values
}

func (h *harness) check(err error, diags []*tfprotov6.Diagnostic) {
	h.t.Helper()
	if err != nil {
		h.t.Fatal(err)
	}
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			h.t.Fatalf("%s: %s (%s)", d.Summary, d.Detail, d.Attribute)
		}
	}
}

func (h *harness) encode(typ tftypes.Type, value tftypes.Value) *tfprotov6.DynamicValue {
	h.t.Helper()
	encoded, err := tfprotov6.NewDynamicValue(typ, value)
	if err != nil {
		h.t.Fatal(err)
	}
	return &encoded
}

// config returns a configuration with the given values, where maps stand for
// objects and maps, and slices for lists.
func (h *harness) config(values map[string]any) tftypes.Value {
	h.t.Helper()
	return h.value(h.typ, values)
}

func (h *harness) value(typ tftypes.Type, v any) tftypes.Value {
	h.t.Helper()
	if v == nil {
		return tftypes.NewValue(typ, nil)
	}
	if value, ok := v.(tftypes.Value); ok {
		return value
	}
	switch typ := typ.(type) {
	case tftypes.Object:
		values := nulls(typ)
		for name, item := range v.(map[string]any) {
			attribute, ok := typ.AttributeTypes[name]
			if !ok {
				h.t.Fatalf("no attribute %q in %s", name, typ)
			}
			values[name] = h.value(attribute, item)
		}
		return tftypes.NewValue(typ, values)
	case tftypes.Map:
		values := map[string]tftypes.Value{}
		for name, item := range v.(map[string]any) {
			values[name] = h.value(typ.ElementType, item)
		}
		return tftypes.NewValue(typ, values)
	case tftypes.List:
		var values []tftypes.Value
		for _, item := range v.([]any) {
			values = append(values, h.value(typ.ElementType, item))
		}
		return tftypes.NewValue(typ, values)
	}
	return tftypes.NewValue(typ, v)
}

// apply plans and applies the change from prior to config, and checks that the
// new state has every value that was planned, as Terraform does.
func (h *harness) apply(prior, config tftypes.Value) (tftypes.Value, []string) {
	h.t.Helper()
	ctx := context.Background()
	proposed := config
	if !prior.IsNull() {
		var before, configured map[string]tftypes.Value
		if prior.As(&before) != nil || config.As(&configured) != nil {
			h.t.Fatal("not an object")
		}
		after := map[string]tftypes.Value{} // configured belongs to config
		for _, attribute := range h.schema.Block.Attributes {
			after[attribute.Name] = configured[attribute.Name]
			if attribute.Computed && after[attribute.Name].IsNull() {
				after[attribute.Name] = before[attribute.Name]
			}
		}
		proposed = tftypes.NewValue(h.typ, after)
	}
	plan, err := h.server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
		TypeName: "mycloud_widget", PriorState: h.encode(h.typ, prior), Config: h.encode(h.typ, config), ProposedNewState: h.encode(h.typ, proposed),
	})
	h.check(err, plan.Diagnostics)
	var replace []string
	for _, path := range plan.RequiresReplace {
		replace = append(replace, path.String())
	}
	result, err := h.server.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
		TypeName: "mycloud_widget", PriorState: h.encode(h.typ, prior), Config: h.encode(h.typ, config),
		PlannedState: plan.PlannedState, PlannedPrivate: plan.PlannedPrivate,
	})
	h.check(err, result.Diagnostics)
	planned, err := plan.PlannedState.Unmarshal(h.typ)
	if err != nil {
		h.t.Fatal(err)
	}
	state, err := result.NewState.Unmarshal(h.typ)
	if err != nil {
		h.t.Fatal(err)
	}
	h.consistent("widget", planned, state)
	return state, replace
}

func (h *harness) consistent(path string, planned, state tftypes.Value) {
	h.t.Helper()
	if !state.IsFullyKnown() {
		h.t.Errorf("%s has unknown values after apply: %s", path, state)
	}
	if !planned.IsKnown() {
		return
	}
	if planned.IsNull() != state.IsNull() || !planned.Type().Equal(state.Type()) {
		h.t.Errorf("%s: planned %s, but got %s", path, planned, state)
		return
	}
	if planned.IsNull() || planned.Equal(state) {
		return
	}
	var object, newObject map[string]tftypes.Value
	var list, newList []tftypes.Value
	switch {
	case planned.As(&object) == nil && state.As(&newObject) == nil && len(object) == len(newObject):
		for name, value := range object {
			h.consistent(path+"."+name, value, newObject[name])
		}
	case planned.As(&list) == nil && state.As(&newList) == nil && len(list) == len(newList):
		for i, value := range list {
			h.consistent(fmt.Sprintf("%s[%d]", path, i), value, newList[i])
		}
	default:
		h.t.Errorf("%s: planned %s, but got %s", path, planned, state)
	}
}

func (h *harness) read(state tftypes.Value) tftypes.Value {
	h.t.Helper()
	resp, err := h.server.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{
		TypeName: "mycloud_widget", CurrentState: h.encode(h.typ, state),
	})
	h.check(err, resp.Diagnostics)
	value, err := resp.NewState.Unmarshal(h.typ)
	if err != nil {
		h.t.Fatal(err)
	}
	return value
}

// invalid returns the attributes that the validation of a configuration
// complains about.
func (h *harness) invalid(values map[string]any) string {
	h.t.Helper()
	if _, ok := values["name"]; !ok {
		values["name"] = "n"
	}
	resp, err := h.server.ValidateResourceConfig(context.Background(), &tfprotov6.ValidateResourceConfigRequest{
		TypeName: "mycloud_widget", Config: h.encode(h.typ, h.config(values)),
	})
	if err != nil {
		h.t.Fatal(err)
	}
	var paths []string
	for _, d := range resp.Diagnostics {
		if strings.Contains(d.Summary, "Invalid Validator Usage") {
			h.t.Errorf("%s: %s", d.Summary, d.Detail)
		}
		paths = append(paths, strings.TrimPrefix(d.Attribute.String(), "AttributeName"))
	}
	return strings.Join(paths, " ")
}

func attribute(t *testing.T, value tftypes.Value, names ...string) tftypes.Value {
	t.Helper()
	for _, name := range names {
		var object map[string]tftypes.Value
		if err := value.As(&object); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		value = object[name]
	}
	return value
}

`

const schemaRoundTripTest = `
func TestSchemaRoundTrip(t *testing.T) {
	tuple := func(types []tftypes.Type, values ...tftypes.Value) tftypes.Value {
		return tftypes.NewValue(tftypes.Tuple{ElementTypes: types}, values)
	}
	str := func(s string) tftypes.Value { return tftypes.NewValue(tftypes.String, s) }
	strs := tftypes.List{ElementType: tftypes.String}
	twoStrings := []tftypes.Type{tftypes.String, tftypes.String}
	for name, values := range map[string]map[string]any{
		"integral number":            {"amount": map[string]any{"number": 2}},
		"integer":                    {"amount": map[string]any{"integer": 2}},
		"fraction":                   {"amount": map[string]any{"number": 2.5}},
		"second object":              {"pet": map[string]any{"dog": map[string]any{"name": "a"}}},
		"first object":               {"pet": map[string]any{"cat": map[string]any{"name": "a"}}},
		"union elements":             {"pets": []any{map[string]any{"dog": map[string]any{"name": "a"}}, map[string]any{"cat": map[string]any{"name": "a"}}}},
		"string in a nested union":   {"nested": map[string]any{"object": map[string]any{"string": "hello"}}},
		"integer in a nested union":  {"nested": map[string]any{"object": map[string]any{"integer": 7}}},
		"object next to that union":  {"nested": map[string]any{"object_2": map[string]any{"a": "x"}}},
		"dynamic string":             {"anything": str("a")},
		"dynamic number":             {"anything": tftypes.NewValue(tftypes.Number, decimal("0.1"))},
		"dynamic tuple":              {"anything": tuple(twoStrings, str("a"), str("b"))},
		"dynamic empty tuple":        {"anything": tuple([]tftypes.Type{})},
		"dynamic nested tuple":       {"anything": tuple([]tftypes.Type{tftypes.Tuple{ElementTypes: twoStrings}}, tuple(twoStrings, str("a"), str("b")))},
		"dynamic list":               {"anything": tftypes.NewValue(strs, []tftypes.Value{str("a"), str("b")})},
		"dynamic empty list":         {"anything": tftypes.NewValue(strs, []tftypes.Value{})},
		"dynamic set":                {"anything": tftypes.NewValue(tftypes.Set{ElementType: tftypes.String}, []tftypes.Value{str("a"), str("b")})},
		"dynamic map":                {"anything": tftypes.NewValue(tftypes.Map{ElementType: tftypes.String}, map[string]tftypes.Value{"a": str("b")})},
		"dynamic object with null": {"anything": tftypes.NewValue(
			tftypes.Object{AttributeTypes: map[string]tftypes.Type{"a": tftypes.Number, "b": tftypes.Bool}},
			map[string]tftypes.Value{"a": tftypes.NewValue(tftypes.Number, nil), "b": tftypes.NewValue(tftypes.Bool, true)},
		)},
		"list of lists":              {"matrix": []any{[]any{1, 2}, []any{}, []any{3}}},
		"map of lists of objects":    {"groups": map[string]any{"a": []any{map[string]any{"name": "x"}}}},
		"colliding names":            {"id_2": "upper", "foo_bar": 1, "foo_bar_2": "camel"},
		"request and response types": {"owner": "o1"},
		"nested secret":              {"access": map[string]any{"user": "u", "password": "p"}},
		"secrets in a list":          {"accounts": []any{map[string]any{"user": "u", "password": "p"}, map[string]any{"user": "v", "password": "q"}}},
		"nullable value":             {"note": "text"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, func(stored map[string]any) {
				if access, ok := stored["access"].(map[string]any); ok {
					stored["access"] = map[string]any{"user": access["user"], "key": "k"}
				}
				if accounts, ok := stored["accounts"].([]any); ok {
					for i, account := range accounts {
						accounts[i] = map[string]any{"user": account.(map[string]any)["user"]}
					}
				}
				if owner, ok := stored["owner"].(string); ok {
					stored["owner"] = map[string]any{"id": owner}
				}
				dropNulls(stored)
			})
			values["name"] = "n"
			config := h.config(values)
			state, _ := h.apply(tftypes.NewValue(h.typ, nil), config)
			if read := h.read(state); !read.Equal(state) {
				diff, _ := state.Diff(read)
				t.Errorf("reading the resource changes the state: %s", diff)
			}
			values["name"] = "m"
			updated, _ := h.apply(state, h.config(values))
			if got := attribute(t, updated, "name"); !got.Equal(tftypes.NewValue(tftypes.String, "m")) {
				t.Errorf("name = %s", got)
			}
			if h.sent["owner_response"] != nil {
				t.Errorf("the response value was sent: %v", h.sent)
			}
			if values["owner"] != nil {
				if got := attribute(t, updated, "owner_response", "id"); h.sent["owner"] != "o1" || !got.Equal(str("o1")) {
					t.Errorf("sent owner %v, got owner %s", h.sent["owner"], got)
				}
			}
			if values["id_2"] != nil && (h.sent["ID"] != "upper" || h.sent["fooBar"] != "camel" || fmt.Sprint(h.sent["foo_bar"]) != "1") {
				t.Errorf("sent %v", h.sent)
			}
			if values["access"] != nil && h.sent["access"].(map[string]any)["password"] != "p" {
				t.Errorf("sent %v", h.sent)
			}
		})
	}
}

// dropNulls removes null properties at all levels, as many APIs do.
func dropNulls(v any) {
	switch v := v.(type) {
	case map[string]any:
		for name, value := range v {
			if value == nil {
				delete(v, name)
			}
			dropNulls(value)
		}
	case []any:
		for _, value := range v {
			dropNulls(value)
		}
	}
}

func TestIntegralNumbers(t *testing.T) {
	for literal, want := range map[string]int64{"3.0": 3, "1e3": 1000, "-2.50e1": -25, "9223372036854775807": 9223372036854775807, "0e99": 0} {
		if got, ok := jsonInteger(json.Number(literal)); !ok || got != want {
			t.Errorf("jsonInteger(%s) = %d, %t", literal, got, ok)
		}
	}
	for _, literal := range []string{"3.5", "9223372036854775808", "1e400", "1e-400", "1e-5", "1e999999999", "-1e19"} {
		if got, ok := jsonInteger(json.Number(literal)); ok {
			t.Errorf("jsonInteger(%s) = %d", literal, got)
		}
	}
	h := newHarness(t, func(stored map[string]any) { stored["size"] = json.Number("3.0") })
	state, _ := h.apply(tftypes.NewValue(h.typ, nil), h.config(map[string]any{"name": "n"}))
	if got := attribute(t, state, "size"); !got.Equal(tftypes.NewValue(tftypes.Number, 3)) {
		t.Errorf("size = %s", got)
	}
}

func TestReplacement(t *testing.T) {
	h := newHarness(t, func(stored map[string]any) {
		if stored["zone"] == nil {
			stored["zone"] = "eu-1"
		}
	})
	state, _ := h.apply(tftypes.NewValue(h.typ, nil), h.config(map[string]any{"name": "a"}))
	state, replace := h.apply(state, h.config(map[string]any{"name": "b"}))
	if len(replace) > 0 {
		t.Errorf("renaming replaces the resource because of %v", replace)
	}
	if zone := attribute(t, state, "zone"); !zone.Equal(tftypes.NewValue(tftypes.String, "eu-1")) {
		t.Errorf("zone = %s", zone)
	}
	if _, replace = h.apply(state, h.config(map[string]any{"name": "b", "zone": "us-1"})); len(replace) != 1 {
		t.Errorf("changing the zone replaces the resource because of %v", replace)
	}
}

func TestSchemaValidation(t *testing.T) {
	h := newHarness(t, func(map[string]any) {})
	for _, tt := range []struct {
		name  string
		value any
		valid bool
	}{
		{"limited", 5, true}, {"limited", int64(9223372036854775805), true}, {"limited", 0, false}, {"limited", 6, false}, {"limited", 10, false},
		{"ratio", big.NewFloat(0.1), true}, {"ratio", decimal("0.1"), true}, {"ratio", decimal("0.2"), false},
		{"step", decimal("0.3"), true}, {"step", decimal("-0.3"), true}, {"step", -1, true}, {"step", decimal("10000000000.5"), true},
		{"step", 0, true}, {"step", decimal("0.35"), false}, {"step", decimal("0.00000000001"), false},
		{"word", "é", true}, {"word", "e", false},
		{"level", 5, true}, {"level", 4, false},
		{"flag", true, true}, {"flag", false, false},
		{"codes", []any{"a"}, true}, {"codes", []any{}, false}, {"codes", []any{"a", "B"}, false},
		{"matrix", []any{[]any{9}}, true}, {"matrix", []any{[]any{1}, []any{10}}, false},
		{"labels", map[string]any{"a": "B"}, true}, {"labels", map[string]any{}, false}, {"labels", map[string]any{"A": "b"}, false},
		{"rules", []any{map[string]any{"port": 1}}, true}, {"rules", []any{map[string]any{}, map[string]any{}}, false},
		{"pets", []any{map[string]any{"cat": map[string]any{}}}, true},
		{"pets", []any{map[string]any{"cat": map[string]any{}, "dog": map[string]any{}}}, false}, {"pets", []any{map[string]any{}}, false},
		{"options", map[string]any{"mode": "a"}, true}, {"options", map[string]any{"fast": true, "mode": "a"}, true},
		{"options", map[string]any{"fast": true}, false},
	} {
		if got := h.invalid(map[string]any{tt.name: tt.value}); (got == "") != tt.valid {
			t.Errorf("%s = %v: invalid attributes %q", tt.name, tt.value, got)
		}
	}
	if got := h.invalid(map[string]any{"text": "héllo", "size": 1}); got != "" {
		t.Errorf("5 characters: invalid attributes %q", got)
	}
	if got := h.invalid(map[string]any{"text": "hélloo", "size": 1}); got == "" {
		t.Error("6 characters are valid")
	}
	if got := h.invalid(map[string]any{"text": "a"}); got == "" {
		t.Error("text is valid without size")
	}
}

// decimal returns a number the way Terraform sends it, with 512 bits.
func decimal(s string) *big.Float {
	f, _, err := big.ParseFloat(s, 10, 512, big.ToNearestEven)
	if err != nil {
		panic(err)
	}
	return f
}
`

func TestGeneratedSchemasWork(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping the generated-provider test in -short mode")
	}
	provider, _, diags, err := pipeline.BuildProviderIR([]byte(schemaRunSpec), nil)
	if err != nil || diags.HasErrors() {
		t.Fatalf("BuildProviderIR() error = %v, diagnostics = %v", err, diags)
	}
	dir := t.TempDir()
	if _, err := generator.Run(provider, generator.Options{
		Mode: generator.ModeWrite, OutputDir: dir, CollectOptions: generator.DefaultCollectOptions(),
	}); err != nil {
		t.Fatal(err)
	}
	source := schemaRunHarness + schemaRoundTripTest
	runGeneratedProviderTest(t, dir, "(TestSchemaRoundTrip|TestIntegralNumbers|TestReplacement|TestSchemaValidation)", source)
}
