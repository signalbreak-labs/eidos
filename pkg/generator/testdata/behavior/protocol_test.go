// Package provider: this file is copied into generated providers by the tests
// in pkg/generator. It drives a provider through its protocol 6 server the way
// Terraform does, against a test API, and applies the rules by which Terraform
// accepts plans and results.
package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// object is a JSON object, and the attributes of a configuration or state.
type object = map[string]any

// unknown stands for an unknown value.
type unknown struct{}

// request is a request that the test API received.
type request struct {
	Method, Path string
	Header       http.Header
	Query        map[string][]string
	Body         object
	RawBody      string
}

// testAPI answers requests with handle and records them.
type testAPI struct {
	URL    string
	log    []string
	last   request
	handle func(request) (status int, body any)
	// header is added to the responses.
	header http.Header
}

func newTestAPI(t *testing.T, handle func(request) (int, any)) *testAPI {
	t.Helper()
	api := &testAPI{handle: handle, header: http.Header{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		req := request{Method: r.Method, Path: r.URL.EscapedPath(), Header: r.Header, Query: r.URL.Query(), RawBody: string(raw)}
		entry := r.Method + " " + r.URL.EscapedPath()
		if r.URL.RawQuery != "" {
			entry += "?" + r.URL.RawQuery
		}
		if len(raw) > 0 {
			entry += " " + string(raw)
			_ = json.Unmarshal(raw, &req.Body)
		}
		api.log = append(api.log, entry)
		api.last = req
		status, body := api.handle(req)
		for name := range api.header {
			w.Header().Set(name, api.header.Get(name))
		}
		w.WriteHeader(status)
		switch body := body.(type) {
		case nil:
		case string:
			_, _ = io.WriteString(w, body)
		default:
			if err := json.NewEncoder(w).Encode(body); err != nil {
				t.Errorf("encode response: %v", err)
			}
		}
	}))
	t.Cleanup(server.Close)
	api.URL = server.URL
	return api
}

// requests returns the requests since the last call, one per line.
func (a *testAPI) requests() string {
	out := strings.Join(a.log, "\n")
	a.log = nil
	return out
}

// instance is a resource instance as Terraform tracks it.
type instance struct {
	t        *testing.T
	server   tfprotov6.ProviderServer
	typeName string
	schema   *tfprotov6.Schema
	typ      tftypes.Type
	state    tftypes.Value
	private  []byte
	identity *tfprotov6.ResourceIdentityData
	tainted  bool
}

func newInstance(t *testing.T, api *testAPI, typeName string) *instance {
	t.Helper()
	ctx := context.Background()
	server := providerserver.NewProtocol6(New("test")())()
	schemas, err := server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	check(t, err, schemas.Diagnostics)
	configType := schemas.Provider.ValueType()
	config := encode(t, configType, object{"endpoint": api.URL})
	configured, err := server.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{Config: config})
	check(t, err, configured.Diagnostics)
	schema, ok := schemas.ResourceSchemas[typeName]
	if !ok {
		t.Fatalf("no resource %s", typeName)
	}
	typ := schema.ValueType()
	return &instance{t: t, server: server, typeName: typeName, schema: schema, typ: typ, state: tftypes.NewValue(typ, nil)}
}

func check(t *testing.T, err error, diags []*tfprotov6.Diagnostic) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if messages := diagnostics(diags); messages != "" {
		t.Fatal(messages)
	}
}

// diagnostics returns the errors and warnings, one per line.
func diagnostics(diags []*tfprotov6.Diagnostic) string {
	lines := make([]string, 0, len(diags))
	for _, d := range diags {
		line := d.Severity.String() + ": " + d.Summary + ": " + d.Detail
		if d.Attribute != nil {
			line += " (" + d.Attribute.String() + ")"
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func encode(t *testing.T, typ tftypes.Type, v any) *tfprotov6.DynamicValue {
	t.Helper()
	dv, err := tfprotov6.NewDynamicValue(typ, value(typ, v))
	if err != nil {
		t.Fatal(err)
	}
	return &dv
}

func (i *instance) decode(dv *tfprotov6.DynamicValue) tftypes.Value {
	i.t.Helper()
	if dv == nil {
		return tftypes.NewValue(i.typ, nil)
	}
	v, err := dv.Unmarshal(i.typ)
	if err != nil {
		i.t.Fatal(err)
	}
	return v
}

// value converts a Go value to a Terraform value of type typ.
func value(typ tftypes.Type, v any) tftypes.Value {
	switch v := v.(type) {
	case nil:
		return tftypes.NewValue(typ, nil)
	case unknown:
		return tftypes.NewValue(typ, tftypes.UnknownValue)
	case tftypes.Value:
		return v
	case int:
		return tftypes.NewValue(tftypes.Number, big.NewFloat(float64(v)))
	case float64:
		return tftypes.NewValue(tftypes.Number, big.NewFloat(v))
	case bool:
		return tftypes.NewValue(tftypes.Bool, v)
	case string:
		return tftypes.NewValue(tftypes.String, v)
	}
	switch typ := typ.(type) {
	case tftypes.Object:
		values := map[string]tftypes.Value{}
		for name, attributeType := range typ.AttributeTypes {
			values[name] = value(attributeType, v.(object)[name])
		}
		for name := range v.(object) {
			if _, ok := typ.AttributeTypes[name]; !ok {
				panic("no attribute " + name)
			}
		}
		return tftypes.NewValue(typ, values)
	case tftypes.Map:
		values := map[string]tftypes.Value{}
		for key, item := range v.(object) {
			values[key] = value(typ.ElementType, item)
		}
		return tftypes.NewValue(typ, values)
	case tftypes.List:
		return tftypes.NewValue(typ, valueList(typ.ElementType, v.([]any)))
	case tftypes.Set:
		return tftypes.NewValue(typ, valueList(typ.ElementType, v.([]any)))
	}
	panic(fmt.Sprintf("cannot convert %T to %s", v, typ))
}

func valueList(typ tftypes.Type, items []any) []tftypes.Value {
	values := make([]tftypes.Value, len(items))
	for i, item := range items {
		values[i] = value(typ, item)
	}
	return values
}

// text returns a value as JSON without its null attributes. Set elements are
// sorted.
func text(v tftypes.Value) string {
	out, err := json.Marshal(plain(v))
	if err != nil {
		panic(err)
	}
	return string(out)
}

func plain(v tftypes.Value) any {
	if v.IsNull() {
		return nil
	}
	if !v.IsKnown() {
		return "<unknown>"
	}
	switch {
	case v.Type().Is(tftypes.Object{}), v.Type().Is(tftypes.Map{}):
		out := object{}
		for name, child := range members(v) {
			if !child.IsNull() {
				out[name] = plain(child)
			}
		}
		return out
	case v.Type().Is(tftypes.List{}), v.Type().Is(tftypes.Set{}), v.Type().Is(tftypes.Tuple{}):
		out := []any{}
		for _, child := range elements(v) {
			out = append(out, plain(child))
		}
		if v.Type().Is(tftypes.Set{}) {
			sort.Slice(out, func(i, j int) bool { return fmt.Sprint(out[i]) < fmt.Sprint(out[j]) })
		}
		return out
	case v.Type().Is(tftypes.Number):
		var n big.Float
		must(v.As(&n))
		return json.Number(n.Text('g', -1))
	case v.Type().Is(tftypes.Bool):
		var b bool
		must(v.As(&b))
		return b
	}
	var s string
	must(v.As(&s))
	return s
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

// members returns a copy of the members of v: As returns the ones that v uses
// itself, and changing these would change v too.
func members(v tftypes.Value) map[string]tftypes.Value {
	out := map[string]tftypes.Value{}
	if !v.IsNull() && v.IsKnown() {
		must(v.As(&out))
	}
	return maps.Clone(out)
}

// elements returns a copy of the elements of v, like members.
func elements(v tftypes.Value) []tftypes.Value {
	var out []tftypes.Value
	if !v.IsNull() && v.IsKnown() {
		must(v.As(&out))
	}
	return slices.Clone(out)
}

// plan is the result of planning a change.
type plan struct {
	config, planned tftypes.Value
	private         []byte
	replace         []string
}

// plan plans the change from the current state to config, which can be nil to
// destroy the instance. It fails the test when Terraform would not accept the
// configuration or plan.
func (i *instance) plan(config object) plan {
	i.t.Helper()
	ctx := context.Background()
	capabilities := &tfprotov6.ValidateResourceConfigClientCapabilities{WriteOnlyAttributesAllowed: true}
	p := plan{config: tftypes.NewValue(i.typ, nil)}
	proposed := p.config
	if config != nil {
		p.config = value(i.typ, config)
		validated, err := i.server.ValidateResourceConfig(ctx, &tfprotov6.ValidateResourceConfigRequest{
			TypeName: i.typeName, Config: encode(i.t, i.typ, p.config), ClientCapabilities: capabilities,
		})
		check(i.t, err, validated.Diagnostics)
		proposed = proposedObject(i.schema.Block.Attributes, i.typ, i.state, p.config)
		if !p.config.Equal(value(i.typ, config)) {
			i.t.Fatalf("this test changed the configuration to %s", text(p.config))
		}
	}
	resp, err := i.server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
		TypeName:         i.typeName,
		PriorState:       encode(i.t, i.typ, i.state),
		ProposedNewState: encode(i.t, i.typ, proposed),
		Config:           encode(i.t, i.typ, p.config),
		PriorPrivate:     i.private,
		PriorIdentity:    i.identity,
	})
	check(i.t, err, resp.Diagnostics)
	p.planned, p.private = i.decode(resp.PlannedState), resp.PlannedPrivate
	if config != nil {
		if err := validPlan(i.schema.Block.Attributes, i.state, p.config, p.planned); err != nil {
			i.t.Fatalf("provider produced invalid plan: %v\nconfig:  %s\nplanned: %s", err, text(p.config), text(p.planned))
		}
	}
	for _, path := range resp.RequiresReplace {
		p.replace = append(p.replace, strings.NewReplacer(`AttributeName("`, "", `")`, "").Replace(path.String()))
	}
	if i.state.IsNull() || i.state.Equal(p.planned) {
		p.replace = nil
	}
	return p
}

// apply plans and applies config, replacing the instance when the plan says
// so. It returns the diagnostics of the provider, and fails the test when
// Terraform would not accept the result.
func (i *instance) apply(config object) string {
	i.t.Helper()
	var messages []string
	if !i.state.IsNull() && config != nil && (i.tainted || len(i.plan(config).replace) > 0) {
		if message := i.apply(nil); message != "" {
			return message
		}
	}
	p := i.plan(config)
	if p.planned.Equal(i.state) {
		return ""
	}
	creating := i.state.IsNull()
	resp, err := i.server.ApplyResourceChange(context.Background(), &tfprotov6.ApplyResourceChangeRequest{
		TypeName:        i.typeName,
		PriorState:      encode(i.t, i.typ, i.state),
		PlannedState:    encode(i.t, i.typ, p.planned),
		Config:          encode(i.t, i.typ, p.config),
		PlannedPrivate:  p.private,
		PlannedIdentity: i.identity,
	})
	if err != nil {
		i.t.Fatal(err)
	}
	messages = append(messages, diagnostics(resp.Diagnostics))
	result := i.decode(resp.NewState)
	failed := strings.Contains(messages[0], "ERROR")
	if !result.IsFullyKnown() {
		i.t.Errorf("provider returned unknown values after apply: %s", text(result))
	}
	if !failed {
		if err := consistent(p.planned, result); err != nil {
			i.t.Errorf("provider produced inconsistent result after apply: %v\nplanned: %s\nresult:  %s", err, text(p.planned), text(result))
		}
	}
	i.store(result)
	i.private, i.identity = resp.Private, resp.NewIdentity
	i.tainted = creating && failed && !result.IsNull()
	return strings.Join(messages, "\n")
}

// store replaces the state, which must not have write-only values.
func (i *instance) store(state tftypes.Value) {
	i.t.Helper()
	if err := noWriteOnly(i.schema.Block.Attributes, state); err != nil {
		i.t.Errorf("provider returned a write-only value: %v", err)
	}
	i.state = state
}

// refresh reads the instance and returns the diagnostics of the provider.
func (i *instance) refresh() string {
	i.t.Helper()
	resp, err := i.server.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{
		TypeName: i.typeName, CurrentState: encode(i.t, i.typ, i.state), Private: i.private, CurrentIdentity: i.identity,
	})
	if err != nil {
		i.t.Fatal(err)
	}
	if messages := diagnostics(resp.Diagnostics); messages != "" {
		return messages
	}
	i.store(i.decode(resp.NewState))
	i.private, i.identity = resp.Private, resp.NewIdentity
	return ""
}

// expectNoChanges fails the test when planning config would change the state.
func (i *instance) expectNoChanges(config object) {
	i.t.Helper()
	if p := i.plan(config); !p.planned.Equal(i.state) {
		i.t.Errorf("the plan is not empty\nstate:   %s\nplanned: %s", text(i.state), text(p.planned))
	}
}

// importState imports an object by ID, or by identity when that is not nil,
// and reads it like Terraform does. It returns the diagnostics of the
// provider.
func (i *instance) importState(id string, identity object) string {
	i.t.Helper()
	ctx := context.Background()
	req := &tfprotov6.ImportResourceStateRequest{TypeName: i.typeName, ID: id}
	if identity != nil {
		schemas, err := i.server.GetResourceIdentitySchemas(ctx, &tfprotov6.GetResourceIdentitySchemasRequest{})
		check(i.t, err, schemas.Diagnostics)
		req.Identity = &tfprotov6.ResourceIdentityData{
			IdentityData: encode(i.t, schemas.IdentitySchemas[i.typeName].ValueType(), identity),
		}
	}
	resp, err := i.server.ImportResourceState(ctx, req)
	if err != nil {
		i.t.Fatal(err)
	}
	if messages := diagnostics(resp.Diagnostics); messages != "" {
		return messages
	}
	imported := resp.ImportedResources[0]
	i.store(i.decode(imported.State))
	i.private, i.identity = imported.Private, imported.Identity
	return i.refresh()
}

// upgrade replaces the state with one that was stored, as JSON, by another
// schema version. It returns the diagnostics of the provider.
func (i *instance) upgrade(version int64, state string) string {
	i.t.Helper()
	resp, err := i.server.UpgradeResourceState(context.Background(), &tfprotov6.UpgradeResourceStateRequest{
		TypeName: i.typeName, Version: version, RawState: &tfprotov6.RawState{JSON: []byte(state)},
	})
	if err != nil {
		i.t.Fatal(err)
	}
	if resp.UpgradedState != nil {
		i.store(i.decode(resp.UpgradedState))
	}
	return diagnostics(resp.Diagnostics)
}

// expect fails the test when got is not want.
func expect(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s:\n got: %s\nwant: %s", what, got, want)
	}
}

// expectContains fails the test when got does not contain want.
func expectContains(t *testing.T, what, got, want string) {
	t.Helper()
	if !strings.Contains(got, want) {
		t.Errorf("%s:\n got: %s\nwant it to contain: %s", what, got, want)
	}
}

// proposedObject merges the prior state and the configuration like Terraform
// does before it asks the provider for a plan: what the configuration leaves
// to the provider keeps its prior value.
func proposedObject(attributes []*tfprotov6.SchemaAttribute, typ tftypes.Type, prior, config tftypes.Value) tftypes.Value {
	if config.IsNull() || !config.IsKnown() {
		return config
	}
	priors, out := members(prior), members(config)
	for _, a := range attributes {
		old, ok := priors[a.Name]
		if !ok {
			old = tftypes.NewValue(a.ValueType(), nil)
		}
		switch configured := out[a.Name]; {
		case a.Computed && configured.IsNull():
			if !setByConfig(a, old) {
				out[a.Name] = old
			}
		case a.NestedType != nil:
			out[a.Name] = proposedNested(a.NestedType, old, configured)
		}
	}
	return tftypes.NewValue(typ, out)
}

// setByConfig reports whether an optional attribute has nested values that
// only a configuration can have set.
func setByConfig(a *tfprotov6.SchemaAttribute, v tftypes.Value) bool {
	if !a.Optional || a.NestedType == nil || a.NestedType.Nesting != tfprotov6.SchemaObjectNestingModeSingle {
		return false
	}
	nested := members(v)
	for _, child := range a.NestedType.Attributes {
		if old, ok := nested[child.Name]; ok && !child.Computed && !old.IsNull() {
			return true
		}
	}
	return false
}

func proposedNested(nested *tfprotov6.SchemaObject, prior, config tftypes.Value) tftypes.Value {
	if config.IsNull() || !config.IsKnown() {
		return config
	}
	if nested.Nesting == tfprotov6.SchemaObjectNestingModeSingle {
		return proposedObject(nested.Attributes, config.Type(), prior, config)
	}
	if nested.Nesting == tfprotov6.SchemaObjectNestingModeMap {
		priors, out := members(prior), members(config)
		for key, item := range out {
			old, ok := priors[key]
			if !ok {
				old = tftypes.NewValue(item.Type(), nil)
			}
			out[key] = proposedObject(nested.Attributes, item.Type(), old, item)
		}
		return tftypes.NewValue(config.Type(), out)
	}
	priors, out := elements(prior), elements(config)
	for n, item := range out {
		old := tftypes.NewValue(item.Type(), nil)
		if nested.Nesting == tfprotov6.SchemaObjectNestingModeList && n < len(priors) {
			old = priors[n]
		}
		if nested.Nesting == tfprotov6.SchemaObjectNestingModeSet {
			for _, candidate := range priors {
				if proposedObject(nested.Attributes, item.Type(), candidate, item).Equal(candidate) {
					old = candidate
				}
			}
		}
		out[n] = proposedObject(nested.Attributes, item.Type(), old, item)
	}
	return tftypes.NewValue(config.Type(), out)
}

// validPlan checks the rules for the attributes of a planned object: it has
// what is configured, and the provider only decides what is computed.
func validPlan(attributes []*tfprotov6.SchemaAttribute, prior, config, planned tftypes.Value) error {
	priors, configs, plans := members(prior), members(config), members(planned)
	for _, a := range attributes {
		configured, p := configs[a.Name], plans[a.Name]
		var err error
		switch {
		case a.WriteOnly:
			if !p.IsNull() {
				err = errors.New("a write-only attribute must be null")
			}
		case configured.IsNull():
			if !a.Computed && !p.IsNull() {
				err = errors.New("planned a value for a non-computed attribute")
			}
		case a.NestedType != nil && a.NestedType.Nesting == tfprotov6.SchemaObjectNestingModeSingle:
			err = validPlan(a.NestedType.Attributes, priors[a.Name], configured, p)
		case a.NestedType != nil && a.NestedType.Nesting == tfprotov6.SchemaObjectNestingModeList:
			configs, plans, priors := elements(configured), elements(p), elements(priors[a.Name])
			if len(configs) != len(plans) {
				err = fmt.Errorf("planned %d elements for %d", len(plans), len(configs))
				break
			}
			for n := range configs {
				old := tftypes.NewValue(configs[n].Type(), nil)
				if n < len(priors) {
					old = priors[n]
				}
				if err = validPlan(a.NestedType.Attributes, old, configs[n], plans[n]); err != nil {
					break
				}
			}
		case a.NestedType == nil && configured.IsFullyKnown() && !p.Equal(configured):
			err = errors.New("planned another value than the configured one")
		}
		if err != nil {
			return fmt.Errorf("%s: %w", a.Name, err)
		}
	}
	return nil
}

// consistent checks that a result has every value that was known in the plan.
func consistent(planned, result tftypes.Value) error {
	if !planned.IsKnown() {
		return nil
	}
	if planned.IsNull() || result.IsNull() {
		if planned.IsNull() && result.IsNull() {
			return nil
		}
		return fmt.Errorf("was %s, but now %s", text(planned), text(result))
	}
	switch typ := planned.Type(); {
	case typ.Is(tftypes.Object{}), typ.Is(tftypes.Map{}):
		plans, results := members(planned), members(result)
		if typ.Is(tftypes.Map{}) && len(plans) != len(results) {
			return fmt.Errorf("was %s, but now %s", text(planned), text(result))
		}
		for name, p := range plans {
			if err := consistent(p, results[name]); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
		}
	case typ.Is(tftypes.List{}), typ.Is(tftypes.Tuple{}):
		plans, results := elements(planned), elements(result)
		if len(plans) != len(results) {
			return fmt.Errorf("was %s, but now %s", text(planned), text(result))
		}
		for n, p := range plans {
			if err := consistent(p, results[n]); err != nil {
				return fmt.Errorf("%d: %w", n, err)
			}
		}
	case typ.Is(tftypes.Set{}):
		plans, results := elements(planned), elements(result)
		if len(plans) != len(results) {
			return fmt.Errorf("was %s, but now %s", text(planned), text(result))
		}
		for _, p := range plans {
			found := false
			for _, r := range results {
				found = found || consistent(p, r) == nil
			}
			if !found {
				return fmt.Errorf("%s is missing in %s", text(p), text(result))
			}
		}
	default:
		if !planned.Equal(result) {
			return fmt.Errorf("was %s, but now %s", text(planned), text(result))
		}
	}
	return nil
}

// noWriteOnly checks that all write-only attributes are null.
func noWriteOnly(attributes []*tfprotov6.SchemaAttribute, v tftypes.Value) error {
	values := members(v)
	for _, a := range attributes {
		child, ok := values[a.Name]
		if !ok {
			continue
		}
		if a.WriteOnly && !child.IsNull() {
			return fmt.Errorf("%s = %s", a.Name, text(child))
		}
		if a.NestedType == nil {
			continue
		}
		children := []tftypes.Value{child}
		switch a.NestedType.Nesting {
		case tfprotov6.SchemaObjectNestingModeList, tfprotov6.SchemaObjectNestingModeSet:
			children = elements(child)
		case tfprotov6.SchemaObjectNestingModeMap:
			children = nil
			for _, item := range members(child) {
				children = append(children, item)
			}
		}
		for _, item := range children {
			if err := noWriteOnly(a.NestedType.Attributes, item); err != nil {
				return fmt.Errorf("%s: %w", a.Name, err)
			}
		}
	}
	return nil
}

// merge returns a copy of base with the members of other.
func merge(base, other object) object {
	out := object{}
	for name, v := range base {
		out[name] = v
	}
	for name, v := range other {
		out[name] = v
	}
	return out
}

// without returns a copy of base without the given members.
func without(base object, names ...string) object {
	out := merge(base, nil)
	for _, name := range names {
		delete(out, name)
	}
	return out
}
