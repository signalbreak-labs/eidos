package provider

import (
	"context"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/ext/typeexpr"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
	ctyjson "github.com/zclconf/go-cty/cty/json"
	"github.com/zclconf/go-cty/cty/msgpack"
)

// This file does with configurations and acceptance tests what Terraform does,
// but in-process: it reads configurations with the HCL parser and talks to the
// provider's protocol-6 server. It is not Terraform: it imitates how Terraform
// applies a schema, what it proposes as the new state, its checks of planned and
// applied values, and what resource.Test does with the steps.

// runner is the state of one test.
type runner struct {
	server  tfprotov6.ProviderServer
	schemas *tfprotov6.GetProviderSchemaResponse

	typeName string // of the resource
	address  string
	config   cty.Value
	state    cty.Value
	private  []byte
}

func newRunner(server tfprotov6.ProviderServer) (*runner, error) {
	schemas, err := server.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err := failed("schema", err, schemas.Diagnostics); err != nil {
		return nil, err
	}
	return &runner{server: server, schemas: schemas, state: cty.NilVal}, nil
}

// runCase does what resource.Test does with a test case that has Config and
// ImportState steps.
func runCase(tc resource.TestCase, server tfprotov6.ProviderServer) error {
	r, err := newRunner(server)
	if err != nil {
		return err
	}
	for i, step := range tc.Steps {
		run := r.applyStep
		if step.ImportState {
			run = r.importStep
		}
		if err := run(step); err != nil {
			return fmt.Errorf("step %d: %w", i+1, err)
		}
	}
	if err := r.destroy(); err != nil {
		return fmt.Errorf("destroy: %w", err)
	}
	if tc.CheckDestroy != nil {
		if err := tc.CheckDestroy(r.testState(r.state)); err != nil {
			return fmt.Errorf("after destroy: %w", err)
		}
	}
	return nil
}

func (r *runner) applyStep(step resource.TestStep) error {
	if err := r.load(step.Config, nil); err != nil {
		return err
	}
	if err := r.apply(); err != nil {
		return err
	}
	if step.Check != nil {
		if err := step.Check(r.testState(r.state)); err != nil {
			return fmt.Errorf("check: %w", err)
		}
	}
	// The resource must be what the configuration says, also after a refresh.
	refreshed, err := r.read(r.state, r.private)
	if err != nil {
		return err
	}
	if refreshed.IsNull() {
		return fmt.Errorf("the resource is gone after it was applied")
	}
	plan, err := r.plan(refreshed, r.config)
	if err != nil {
		return err
	}
	if !plan.state.RawEquals(refreshed) {
		return fmt.Errorf("the plan is not empty after the step: %s", difference("", refreshed, plan.state))
	}
	r.state = refreshed
	return nil
}

func (r *runner) importStep(step resource.TestStep) error {
	id := step.ImportStateId
	if step.ImportStateIdFunc != nil {
		var err error
		if id, err = step.ImportStateIdFunc(r.testState(r.state)); err != nil {
			return err
		}
	}
	if step.ResourceName != r.address {
		return fmt.Errorf("import of %s, not %s", step.ResourceName, r.address)
	}
	resp, err := r.server.ImportResourceState(context.Background(), &tfprotov6.ImportResourceStateRequest{TypeName: r.typeName, ID: id})
	if err := failed("import "+id, err, resp.Diagnostics); err != nil {
		return err
	}
	imported, err := r.decode(resp.ImportedResources[0].State)
	if err != nil {
		return err
	}
	if imported, err = r.read(imported, resp.ImportedResources[0].Private); err != nil {
		return err
	}
	if imported.IsNull() {
		return fmt.Errorf("cannot import non-existent remote object %q", id)
	}
	if !step.ImportStateVerify {
		return nil
	}
	identifier := step.ImportStateVerifyIdentifierAttribute
	if identifier == "" {
		identifier = "id"
	}
	want, got := r.testState(r.state).RootModule().Resources[r.address], r.testState(imported).RootModule().Resources[r.address]
	if v, ok := got.Primary.Attributes[identifier]; !ok || v != want.Primary.Attributes[identifier] {
		return fmt.Errorf("%s = %q after the import", identifier, v)
	}
	compared := func(attributes map[string]string) map[string]string {
		kept := map[string]string{}
		for name, value := range attributes {
			empty := value == "0" && (strings.HasSuffix(name, ".#") || strings.HasSuffix(name, ".%"))
			ignored := slices.ContainsFunc(append(step.ImportStateVerifyIgnore, "timeouts."), func(prefix string) bool {
				return strings.HasPrefix(name, prefix)
			})
			if !empty && !ignored {
				kept[name] = value
			}
		}
		return kept
	}
	if want, got := compared(want.Primary.Attributes), compared(got.Primary.Attributes); !reflect.DeepEqual(want, got) {
		return fmt.Errorf("the imported state differs: want %v, got %v", want, got)
	}
	return nil
}

// load reads a configuration with a provider and a resource block, validates it
// and configures the provider.
func (r *runner) load(source string, variables map[string]cty.Value) error {
	body, err := parse(source)
	if err != nil {
		return err
	}
	evalContext := &hcl.EvalContext{Variables: map[string]cty.Value{"var": cty.ObjectVal(variables)}}
	for _, block := range body.Blocks {
		switch block.Type {
		case "provider":
			config, err := blockValue(r.schemas.Provider.Block, block.Body, evalContext)
			if err != nil {
				return fmt.Errorf("provider: %w", err)
			}
			encoded, err := encodeValue(r.schemas.Provider, config)
			if err != nil {
				return err
			}
			resp, err := r.server.ConfigureProvider(context.Background(), &tfprotov6.ConfigureProviderRequest{Config: encoded})
			if err := failed("configure", err, resp.Diagnostics); err != nil {
				return err
			}
		case "resource":
			r.typeName, r.address = block.Labels[0], strings.Join(block.Labels, ".")
			if r.config, err = r.validate(block, evalContext); err != nil {
				return err
			}
			if r.state == cty.NilVal {
				r.state = cty.NullVal(r.config.Type())
			}
		}
	}
	return nil
}

// validate returns the configuration in a block, or the reason why Terraform or
// the provider reject it.
func (r *runner) validate(block *hclsyntax.Block, evalContext *hcl.EvalContext) (cty.Value, error) {
	var schema *tfprotov6.Schema
	body, name := block.Body, block.Labels[0]
	switch block.Type {
	case "resource":
		schema = r.schemas.ResourceSchemas[name]
	case "data":
		schema = r.schemas.DataSourceSchemas[name]
	case "ephemeral":
		schema = r.schemas.EphemeralResourceSchemas[name]
	case "action":
		if action := r.schemas.ActionSchemas[name]; action != nil {
			schema = action.Schema
		}
		body = body.Blocks[0].Body
	case "list":
		schema = r.schemas.ListResourceSchemas[name]
		config := &hclsyntax.Body{}
		for _, inner := range body.Blocks {
			if inner.Type == "config" {
				config = inner.Body
			}
		}
		body = config
	}
	if schema == nil {
		return cty.NilVal, fmt.Errorf("no %s type %q", block.Type, name)
	}
	value, err := blockValue(schema.Block, body, evalContext)
	if err != nil {
		return cty.NilVal, fmt.Errorf("%s %s: %w", block.Type, name, err)
	}
	config, err := encodeValue(schema, value)
	if err != nil {
		return cty.NilVal, err
	}
	ctx := context.Background()
	var diags []*tfprotov6.Diagnostic
	switch block.Type {
	case "resource":
		var resp *tfprotov6.ValidateResourceConfigResponse
		if resp, err = r.server.ValidateResourceConfig(ctx, &tfprotov6.ValidateResourceConfigRequest{
			TypeName: name, Config: config, ClientCapabilities: &tfprotov6.ValidateResourceConfigClientCapabilities{WriteOnlyAttributesAllowed: true},
		}); err == nil {
			diags = resp.Diagnostics
		}
	case "data":
		var resp *tfprotov6.ValidateDataResourceConfigResponse
		if resp, err = r.server.ValidateDataResourceConfig(ctx, &tfprotov6.ValidateDataResourceConfigRequest{TypeName: name, Config: config}); err == nil {
			diags = resp.Diagnostics
		}
	case "ephemeral":
		var resp *tfprotov6.ValidateEphemeralResourceConfigResponse
		if resp, err = r.server.ValidateEphemeralResourceConfig(ctx, &tfprotov6.ValidateEphemeralResourceConfigRequest{TypeName: name, Config: config}); err == nil {
			diags = resp.Diagnostics
		}
	case "action":
		var resp *tfprotov6.ValidateActionConfigResponse
		if resp, err = r.server.(tfprotov6.ProviderServerWithActions).ValidateActionConfig(ctx, &tfprotov6.ValidateActionConfigRequest{ActionType: name, Config: config}); err == nil {
			diags = resp.Diagnostics
		}
	}
	return value, failed("validate "+block.Type+" "+name, err, diags)
}

func parse(source string) (*hclsyntax.Body, error) {
	file, diags := hclsyntax.ParseConfig([]byte(source), "config", hcl.InitialPos)
	if diags.HasErrors() {
		return nil, diags
	}
	return file.Body.(*hclsyntax.Body), nil
}

// blockValue returns the value of a block, which must fit its schema.
func blockValue(schema *tfprotov6.SchemaBlock, body *hclsyntax.Body, evalContext *hcl.EvalContext) (cty.Value, error) {
	values := map[string]cty.Value{}
	for _, attribute := range schema.Attributes {
		typ, err := attributeType(attribute)
		if err != nil {
			return cty.NilVal, err
		}
		argument := body.Attributes[attribute.Name]
		value := cty.NullVal(typ.WithoutOptionalAttributesDeep())
		if argument != nil {
			if !attribute.Required && !attribute.Optional {
				return cty.NilVal, fmt.Errorf("cannot configure %s, which the provider decides", attribute.Name)
			}
			v, diags := argument.Expr.Value(evalContext)
			if diags.HasErrors() {
				return cty.NilVal, diags
			}
			if value, err = convert.Convert(v, typ); err != nil {
				return cty.NilVal, fmt.Errorf("incorrect attribute value type for %s: %w", attribute.Name, err)
			}
		}
		if attribute.Required && value.IsNull() {
			return cty.NilVal, fmt.Errorf("missing required argument %s", attribute.Name)
		}
		values[attribute.Name] = value
	}
	for name := range body.Attributes {
		if _, ok := values[name]; !ok {
			return cty.NilVal, fmt.Errorf("unsupported argument %s", name)
		}
	}
	known := map[string]bool{}
	for _, nested := range schema.BlockTypes {
		known[nested.TypeName] = true
		var elements []cty.Value
		for _, block := range body.Blocks {
			if block.Type == nested.TypeName {
				value, err := blockValue(nested.Block, block.Body, evalContext)
				if err != nil {
					return cty.NilVal, fmt.Errorf("%s: %w", block.Type, err)
				}
				elements = append(elements, value)
			}
		}
		typ, err := ctyType(nested.Block.ValueType())
		if err != nil {
			return cty.NilVal, err
		}
		switch {
		case nested.Nesting == tfprotov6.SchemaNestedBlockNestingModeSingle && len(elements) == 0:
			values[nested.TypeName] = cty.NullVal(typ)
		case nested.Nesting == tfprotov6.SchemaNestedBlockNestingModeSingle:
			values[nested.TypeName] = elements[0]
		case nested.Nesting == tfprotov6.SchemaNestedBlockNestingModeList && len(elements) == 0:
			values[nested.TypeName] = cty.ListValEmpty(typ)
		case nested.Nesting == tfprotov6.SchemaNestedBlockNestingModeList:
			values[nested.TypeName] = cty.ListVal(elements)
		case len(elements) == 0:
			values[nested.TypeName] = cty.SetValEmpty(typ)
		default:
			values[nested.TypeName] = cty.SetVal(elements)
		}
	}
	for _, block := range body.Blocks {
		if !known[block.Type] {
			return cty.NilVal, fmt.Errorf("unsupported block type %s", block.Type)
		}
	}
	return cty.ObjectVal(values), nil
}

// attributeType returns the type that the value of an attribute is converted to.
// Nested attributes that are not required may be missing.
func attributeType(attribute *tfprotov6.SchemaAttribute) (cty.Type, error) {
	if attribute.NestedType == nil {
		return ctyType(attribute.Type)
	}
	types, optional := map[string]cty.Type{}, []string{}
	for _, nested := range attribute.NestedType.Attributes {
		typ, err := attributeType(nested)
		if err != nil {
			return cty.NilType, err
		}
		types[nested.Name] = typ
		if !nested.Required {
			optional = append(optional, nested.Name)
		}
	}
	object := cty.ObjectWithOptionalAttrs(types, optional)
	switch attribute.NestedType.Nesting {
	case tfprotov6.SchemaObjectNestingModeList:
		return cty.List(object), nil
	case tfprotov6.SchemaObjectNestingModeSet:
		return cty.Set(object), nil
	case tfprotov6.SchemaObjectNestingModeMap:
		return cty.Map(object), nil
	}
	return object, nil
}

func ctyType(typ tftypes.Type) (cty.Type, error) {
	data, err := typ.MarshalJSON()
	if err != nil {
		return cty.NilType, err
	}
	return ctyjson.UnmarshalType(data)
}

func encodeValue(schema *tfprotov6.Schema, value cty.Value) (*tfprotov6.DynamicValue, error) {
	typ, err := ctyType(schema.ValueType())
	if err != nil {
		return nil, err
	}
	data, err := msgpack.Marshal(value, typ)
	return &tfprotov6.DynamicValue{MsgPack: data}, err
}

func (r *runner) encode(value cty.Value) *tfprotov6.DynamicValue {
	encoded, err := encodeValue(r.schemas.ResourceSchemas[r.typeName], value)
	if err != nil {
		panic(fmt.Sprintf("encode %s: %v", r.typeName, err))
	}
	return encoded
}

func (r *runner) decode(value *tfprotov6.DynamicValue) (cty.Value, error) {
	typ, err := ctyType(r.schemas.ResourceSchemas[r.typeName].ValueType())
	if err != nil {
		return cty.NilVal, err
	}
	return msgpack.Unmarshal(value.MsgPack, typ)
}

type plannedChange struct {
	state   cty.Value
	private []byte
	replace []*tftypes.AttributePath
}

func (r *runner) plan(prior, config cty.Value) (plannedChange, error) {
	proposed := config
	if !config.IsNull() {
		proposed = proposedState(r.schemas.ResourceSchemas[r.typeName].Block.Attributes, prior, config)
	}
	resp, err := r.server.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{
		TypeName: r.typeName, PriorState: r.encode(prior), Config: r.encode(config),
		ProposedNewState: r.encode(proposed), PriorPrivate: r.private,
	})
	if err := failed("plan", err, resp.Diagnostics); err != nil {
		return plannedChange{}, err
	}
	state, err := r.decode(resp.PlannedState)
	if err != nil {
		return plannedChange{}, err
	}
	return plannedChange{state: state, private: resp.PlannedPrivate, replace: resp.RequiresReplace}, nil
}

// proposedState returns the configuration with the prior values of the computed
// attributes that it does not set.
func proposedState(attributes []*tfprotov6.SchemaAttribute, prior, config cty.Value) cty.Value {
	values := config.AsValueMap()
	for _, a := range attributes {
		value := values[a.Name]
		before := cty.NullVal(value.Type())
		if !prior.IsNull() {
			before = prior.GetAttr(a.Name)
		}
		switch {
		case value.IsNull() && a.Computed:
			values[a.Name] = before
		case a.NestedType != nil && !value.IsNull() && value.IsKnown():
			values[a.Name] = proposedNestedValue(a.NestedType, before, value)
		}
	}
	return cty.ObjectVal(values)
}

func proposedNestedValue(nested *tfprotov6.SchemaObject, prior, config cty.Value) cty.Value {
	element := func(prior, config cty.Value) cty.Value { return proposedState(nested.Attributes, prior, config) }
	switch nested.Nesting {
	case tfprotov6.SchemaObjectNestingModeSingle:
		return element(prior, config)
	case tfprotov6.SchemaObjectNestingModeList:
		if config.LengthInt() == 0 {
			return config
		}
		var elements []cty.Value
		for i, value := range config.AsValueSlice() {
			before := cty.NullVal(value.Type())
			if !prior.IsNull() && i < prior.LengthInt() {
				before = prior.Index(cty.NumberIntVal(int64(i)))
			}
			elements = append(elements, element(before, value))
		}
		return cty.ListVal(elements)
	case tfprotov6.SchemaObjectNestingModeMap:
		if config.LengthInt() == 0 {
			return config
		}
		elements := config.AsValueMap()
		for key, value := range elements {
			before := cty.NullVal(value.Type())
			if !prior.IsNull() && prior.HasIndex(cty.StringVal(key)).True() {
				before = prior.Index(cty.StringVal(key))
			}
			elements[key] = element(before, value)
		}
		return cty.MapVal(elements)
	}
	// The elements of a set are matched by their configured values.
	if config.LengthInt() == 0 {
		return config
	}
	var elements []cty.Value
	for _, value := range config.AsValueSlice() {
		if !prior.IsNull() {
			for _, before := range prior.AsValueSlice() {
				if candidate := element(before, value); candidate.RawEquals(before) {
					value = candidate
					break
				}
			}
		}
		elements = append(elements, value)
	}
	return cty.SetVal(elements)
}

// apply makes the resource match the configuration.
func (r *runner) apply() error {
	planned, err := r.plan(r.state, r.config)
	if err != nil {
		return err
	}
	if len(planned.replace) > 0 && !r.state.IsNull() {
		if err := r.destroy(); err != nil {
			return err
		}
		if planned, err = r.plan(r.state, r.config); err != nil {
			return err
		}
	}
	if diff := invalidPlan(r.schemas.ResourceSchemas[r.typeName].Block.Attributes, "", r.config, planned.state); diff != "" {
		return fmt.Errorf("the provider produced an invalid plan: %s", diff)
	}
	return r.applyPlan(r.config, planned)
}

func (r *runner) applyPlan(config cty.Value, planned plannedChange) error {
	resp, err := r.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName: r.typeName, PriorState: r.encode(r.state), Config: r.encode(config),
		PlannedState: r.encode(planned.state), PlannedPrivate: planned.private,
	})
	if err := failed("apply", err, resp.Diagnostics); err != nil {
		return err
	}
	if r.state, err = r.decode(resp.NewState); err != nil {
		return err
	}
	r.private = resp.Private
	if !r.state.IsWhollyKnown() {
		return fmt.Errorf("unknown values after apply: %#v", r.state)
	}
	if diff := difference("", planned.state, r.state); diff != "" {
		return fmt.Errorf("inconsistent result after apply: %s", diff)
	}
	return nil
}

func (r *runner) destroy() error {
	if r.state == cty.NilVal || r.state.IsNull() {
		return nil
	}
	null := cty.NullVal(r.state.Type())
	planned, err := r.plan(r.state, null)
	if err != nil {
		return err
	}
	return r.applyPlan(null, planned)
}

func (r *runner) read(state cty.Value, private []byte) (cty.Value, error) {
	resp, err := r.server.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{
		TypeName: r.typeName, CurrentState: r.encode(state), Private: private,
	})
	if err := failed("read", err, resp.Diagnostics); err != nil {
		return cty.NilVal, err
	}
	r.private = resp.Private
	return r.decode(resp.NewState)
}

// invalidPlan returns the first attribute with a planned value that differs from
// the configuration, although the provider cannot decide it.
func invalidPlan(attributes []*tfprotov6.SchemaAttribute, path string, config, planned cty.Value) string {
	for _, a := range attributes {
		c, p := config.GetAttr(a.Name), planned.GetAttr(a.Name)
		if a.WriteOnly {
			if !p.IsNull() {
				return path + a.Name + " is write-only, but planned"
			}
			continue
		}
		if a.Computed && c.IsNull() || a.NestedType != nil && !c.IsNull() {
			continue
		}
		if !c.RawEquals(p) {
			return fmt.Sprintf("%s%s is %#v, but %#v is planned", path, a.Name, c, p)
		}
	}
	return ""
}

// difference returns the first known value in planned that differs in actual,
// with its path, or "".
func difference(path string, planned, actual cty.Value) string {
	switch {
	case !planned.IsKnown():
		return ""
	case planned.IsNull() || actual.IsNull() || !actual.IsKnown():
		if planned.RawEquals(actual) {
			return ""
		}
	case planned.Type().IsObjectType() && actual.Type().IsObjectType():
		values := planned.AsValueMap()
		for _, name := range slices.Sorted(maps.Keys(values)) {
			if !actual.Type().HasAttribute(name) {
				return path + "." + name + " is missing"
			}
			if diff := difference(path+"."+name, values[name], actual.GetAttr(name)); diff != "" {
				return diff
			}
		}
		return ""
	case planned.CanIterateElements() && actual.CanIterateElements() && !planned.Type().IsSetType() && planned.LengthInt() == actual.LengthInt():
		a := actual.ElementIterator()
		for p := planned.ElementIterator(); p.Next() && a.Next(); {
			key, want := p.Element()
			_, got := a.Element()
			if diff := difference(fmt.Sprintf("%s[%#v]", path, key), want, got); diff != "" {
				return diff
			}
		}
		return ""
	case planned.RawEquals(actual) || planned.Type().IsSetType() && !planned.IsWhollyKnown():
		return ""
	}
	return fmt.Sprintf("%s: %#v became %#v", path, planned, actual)
}

// testState returns the state in the form that the checks of steps expect.
func (r *runner) testState(value cty.Value) *terraform.State {
	state := terraform.NewState()
	if value != cty.NilVal && !value.IsNull() {
		attributes := map[string]string{}
		flatten(attributes, "", value)
		state.RootModule().Resources[r.address] = &terraform.ResourceState{
			Type: r.typeName, Primary: &terraform.InstanceState{ID: attributes["id"], Attributes: attributes},
		}
	}
	return state
}

func flatten(into map[string]string, path string, value cty.Value) {
	prefix := path + "."
	if path == "" {
		prefix = ""
	}
	typ := value.Type()
	switch {
	case value.IsNull():
	case typ == cty.String:
		into[path] = value.AsString()
	case typ == cty.Bool:
		into[path] = strconv.FormatBool(value.True())
	case typ == cty.Number:
		into[path] = value.AsBigFloat().Text('f', -1)
	case typ.IsObjectType() || typ.IsMapType():
		values := value.AsValueMap()
		if path != "" {
			into[prefix+"%"] = strconv.Itoa(len(values))
		}
		for name, value := range values {
			flatten(into, prefix+name, value)
		}
	default:
		values := value.AsValueSlice()
		into[prefix+"#"] = strconv.Itoa(len(values))
		for i, value := range values {
			flatten(into, prefix+strconv.Itoa(i), value)
		}
	}
}

func failed(what string, err error, diags []*tfprotov6.Diagnostic) error {
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			return fmt.Errorf("%s: %s: %s (%s)", what, d.Summary, d.Detail, d.Attribute)
		}
	}
	return nil
}

func newServer(t *testing.T) tfprotov6.ProviderServer {
	t.Helper()
	server, err := providerserver.NewProtocol6WithError(New("test")())()
	if err != nil {
		t.Fatal(err)
	}
	return server
}

// TestBehavior_Examples validates the example configurations.
func TestBehavior_Examples(t *testing.T) {
	r, err := newRunner(newServer(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range configurationFiles(t, "../../examples", "tf", "hcl") {
		body, err := parse(readText(t, file))
		if err != nil {
			t.Errorf("%s: %v", file, err)
			continue
		}
		for _, block := range body.Blocks {
			if slices.Contains([]string{"resource", "data", "ephemeral", "action", "list"}, block.Type) {
				if _, err := r.validate(block, nil); err != nil {
					t.Errorf("%s: %v", file, err)
				}
			}
		}
	}
}

// TestBehavior_TerraformTests runs the run blocks of the .tftest.hcl files. They
// only plan, so no request may be sent.
func TestBehavior_TerraformTests(t *testing.T) {
	for _, file := range configurationFiles(t, "../../tests", "hcl") {
		if err := runTerraformTest(t, file); err != nil {
			t.Errorf("%s: %v", file, err)
		}
	}
}

func runTerraformTest(t *testing.T, file string) error {
	test, err := parse(readText(t, file))
	if err != nil {
		return err
	}
	if len(test.Blocks) != 1 || test.Blocks[0].Type != "run" {
		return fmt.Errorf("want one run block")
	}
	run := test.Blocks[0].Body
	if command := hcl.ExprAsKeyword(run.Attributes["command"].Expr); command != "plan" {
		return fmt.Errorf("command = %s", command)
	}
	values, source := map[string]cty.Value{}, ""
	for _, block := range run.Blocks {
		switch block.Type {
		case "variables":
			for name, attribute := range block.Body.Attributes {
				value, diags := attribute.Expr.Value(nil)
				if diags.HasErrors() {
					return diags
				}
				values[name] = value
			}
		case "module":
			value, diags := block.Body.Attributes["source"].Expr.Value(nil)
			if diags.HasErrors() {
				return diags
			}
			source = value.AsString()
		}
	}

	text := readText(t, "../../"+source+"/main.tf")
	module, err := parse(text)
	if err != nil {
		return err
	}
	variables := map[string]cty.Value{}
	for _, block := range module.Blocks {
		if block.Type == "variable" {
			name := block.Labels[0]
			if slices.Contains([]string{"source", "version", "providers", "count", "for_each", "lifecycle", "depends_on", "locals"}, name) {
				return fmt.Errorf("the variable name %s is reserved", name)
			}
			typ, diags := typeexpr.TypeConstraint(block.Body.Attributes["type"].Expr)
			if diags.HasErrors() {
				return diags
			}
			if variables[name], err = convert.Convert(values[name], typ); err != nil {
				return fmt.Errorf("variable %s: %w", name, err)
			}
			if strings.Count(text, "var."+name) == 0 {
				return fmt.Errorf("variable %s is not used", name)
			}
		}
	}
	for name := range values {
		if _, ok := variables[name]; !ok {
			return fmt.Errorf("variable %s is not declared", name)
		}
	}
	r, err := newRunner(newServer(t))
	if err != nil {
		return err
	}
	if err := r.load(text, variables); err != nil {
		return err
	}
	planned, err := r.plan(r.state, r.config)
	if err != nil {
		return err
	}
	schema := r.schemas.ResourceSchemas[r.typeName].Block
	if diff := invalidPlan(schema.Attributes, "", r.config, planned.state); diff != "" {
		return fmt.Errorf("invalid plan: %s", diff)
	}

	evalContext := &hcl.EvalContext{Variables: map[string]cty.Value{
		r.typeName: cty.ObjectVal(map[string]cty.Value{"example": planned.state}),
	}}
	outputs := map[string]cty.Value{}
	for _, block := range module.Blocks {
		if block.Type != "output" {
			continue
		}
		value, diags := block.Body.Attributes["value"].Expr.Value(evalContext)
		if diags.HasErrors() {
			return diags
		}
		for _, reference := range block.Body.Attributes["value"].Expr.Variables() {
			name := reference[len(reference)-1].(hcl.TraverseAttr).Name
			for _, attribute := range schema.Attributes {
				if attribute.Name == name && (attribute.Sensitive || attribute.WriteOnly) {
					return fmt.Errorf("output %s has a sensitive value", block.Labels[0])
				}
			}
		}
		outputs[block.Labels[0]] = value
	}
	evalContext.Variables = map[string]cty.Value{"output": cty.ObjectVal(outputs), "var": cty.ObjectVal(variables)}
	for _, block := range run.Blocks {
		if block.Type == "assert" {
			ok, diags := block.Body.Attributes["condition"].Expr.Value(evalContext)
			if diags.HasErrors() || !ok.IsKnown() || ok.False() {
				return fmt.Errorf("the assertion fails: %#v, %v", ok, diags)
			}
		}
	}
	return nil
}

func readText(t *testing.T, path string) string {
	t.Helper()
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

// configurationFiles returns the files below dir with one of the extensions.
func configurationFiles(t *testing.T, dir string, extensions ...string) []string {
	t.Helper()
	var files []string
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, entry := range entries {
		path := dir + "/" + entry.Name()
		if entry.IsDir() {
			files = append(files, configurationFiles(t, path, extensions...)...)
		} else if slices.Contains(extensions, path[strings.LastIndex(path, ".")+1:]) {
			files = append(files, path)
		}
	}
	sort.Strings(files)
	return files
}
