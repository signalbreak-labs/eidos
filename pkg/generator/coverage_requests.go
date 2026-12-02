package generator

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/token"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/generator/astgen"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/naming"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/schema"
	"github.com/signalbreak-labs/eidos/pkg/ir"
	"github.com/signalbreak-labs/eidos/pkg/transformer"
)

// allowsBody reports whether a response with the status can have a body. Go's
// HTTP server does not send one otherwise.
func allowsBody(status int) bool {
	return status >= 200 && status != http.StatusNoContent && status != http.StatusNotModified
}

// withoutImpossibleBodies removes the cases that need a response with a body
// from a read whose successful responses cannot have one. Creates and updates
// also accept other successful statuses.
func withoutImpossibleBodies(cases []coverageCase, plan resourceWiringPlan) []coverageCase {
	if allowsBody(happyStatus(plan.read)) {
		return cases
	}
	return slices.DeleteFunc(cases, func(c coverageCase) bool {
		return c.suffix == "Read_InvalidJSON" || c.suffix == "Read_MapError"
	})
}

// declaredStatus returns the status of the response in a happy case: a declared
// one if it allows a body.
func declaredStatus(op crudOperationPlan, m ir.OperationMappingIR) int {
	if i := slices.IndexFunc(m.SuccessCodes, allowsBody); i >= 0 {
		return m.SuccessCodes[i]
	}
	return happyStatus(op)
}

// addCoverageTests adds the tests of the cases to f.
func addCoverageTests(f *astgen.File, structName string, cases []coverageCase, decl func(coverageCase) *ast.FuncDecl) {
	needsTypes := false
	for _, c := range cases {
		test := decl(c)
		needsTypes = needsTypes || usesPackage(test, "types")
		f.AddCommentf("%s exercises %s.%s against an httptest mock: %s.", c.funcName(structName), structName, c.method, c.intent)
		f.AddDecl(test)
	}
	if needsTypes {
		f.AddImport("github.com/hashicorp/terraform-plugin-framework/types", "")
	}
}

// requestCheckPath is the generated file with the checks of the requests that
// the happy cases send.
const requestCheckPath = "internal/provider/request_check_test.go"

// RequestCheckFile returns the generated request_check_test.go.
func RequestCheckFile() File {
	return helperFile{path: requestCheckPath, source: requestCheckSource}.file()
}

// exchange is the request that a happy case has to send, and what the response
// to it has to change in the model.
type exchange struct {
	// fields are the fields of the model that supply values, and those of which
	// the API decides the value.
	fields map[string]ast.Expr
	want   []ast.Expr // the fields of wantRequest
	body   map[string]any
	// response is the object in the response.
	response map[string]any
	asserts  []ast.Stmt
}

// newExchange returns the exchange for op. Its model has the values of the path
// and of all parameters with a single value, except for those that skip is true
// for.
func newExchange(op crudOperationPlan, skip func(paramSubstitution) bool) *exchange {
	e := &exchange{fields: map[string]ast.Expr{}, body: map[string]any{}, response: map[string]any{}}
	addPathValues(e.fields, op)
	path := op.template
	for _, sub := range op.subs {
		value := sub.literal
		if sub.field != "" {
			value = sub.prefix + fmt.Sprint(exampleJSONValue(sub.primitive))
		}
		path = strings.ReplaceAll(path, "{"+sub.placeholder+"}", value)
	}
	e.want = append(e.want, astgen.KeyValue("method", astgen.Lit(op.method)), astgen.KeyValue("path", astgen.Lit(path)))
	for _, params := range []struct {
		field string
		from  []paramSubstitution
	}{{"query", op.queryParams}, {"headers", op.headerParams}, {"form", op.formDataParams}} {
		values := map[string]string{}
		for _, p := range params.from {
			if params.field == "headers" && !transformer.IsHeaderName(p.name) {
				continue
			}
			if !p.collection && p.objectStyle == "" && isFormEncodablePrimitive(p.primitive) && !skip(p) {
				e.fields[p.field] = exampleValueExpr(p.primitive)
				values[p.name] = fmt.Sprint(exampleJSONValue(p.primitive))
			}
		}
		if len(values) > 0 {
			e.want = append(e.want, astgen.KeyValue(params.field, stringMapExpr(astgen.Ident("string"), values,
				func(s string) ast.Expr { return astgen.Lit(s) })))
		}
	}
	return e
}

// sample returns a value for attr as JSON and as the expression of a framework
// value. The values of different string attributes differ, so it matters which
// property gets which. It reports false for attributes that are not scalar.
func sample(attr ir.AttributeIR) (value any, expr ast.Expr, ok bool) {
	if schema.IsDynamicAttribute(attr.Schema) || attr.Schema.Collection != nil || attr.Schema.Union != nil || len(attr.Schema.Attributes) > 0 {
		return nil, nil, false
	}
	switch attr.Schema.Type {
	case ir.TypeString:
		text := "value of " + attr.Name
		return text, astgen.Call(astgen.QualExpr("types", "StringValue"), astgen.Lit(text)), true
	case ir.TypeInt, ir.TypeFloat, ir.TypeBool:
		return exampleJSONValue(attr.Schema.Type), exampleValueExpr(attr.Schema.Type), true
	}
	return nil, nil, false
}

// sendInBody expects the value of attr in the JSON body of the request.
func (e *exchange) sendInBody(attr ir.AttributeIR) {
	field := naming.GoFieldName(attr.Name)
	if value, expr, ok := sample(attr); ok && e.fields[field] == nil {
		e.fields[field] = expr
		setJSONProperty(e.body, attributeProperty(attr), value)
	}
}

// receive expects the value that the response has for attr in the model. With
// unknown, the value is unknown until then, as in a plan.
func (e *exchange) receive(attr ir.AttributeIR, unknown bool) {
	field := naming.GoFieldName(attr.Name)
	value, expr, ok := sample(attr)
	if !ok || e.fields[field] != nil {
		return
	}
	if unknown {
		e.fields[field] = unknownValueExpr(attr.Schema.Type)
	}
	setJSONProperty(e.response, attributeProperty(attr), value)
	e.asserts = append(e.asserts, astgen.ExprStmt(astgen.Call(astgen.Ident("requireValue"), astgen.Ident("t"),
		astgen.Lit(attr.Name), astgen.Selector(astgen.Ident("m"), field), expr)))
}

// client returns the client for the case. It checks the request, and its
// response has the object inside the objects and arrays that wrap names.
// Without response, the response is empty.
func (e *exchange) client(status int, wrap []string, response any, repeats bool) ast.Expr {
	want := e.want
	if len(e.body) > 0 {
		want = append(want, astgen.KeyValue("body", astgen.Lit(jsonText(e.body))))
	}
	if repeats {
		want = append(want, astgen.KeyValue("repeats", astgen.BoolLit(true)))
	}
	for _, name := range slices.Backward(wrap) {
		if name == "[]" {
			response = []any{response}
		} else {
			response = map[string]any{name: response}
		}
	}
	return astgen.Call(astgen.Ident("newMockClient"), astgen.Ident("t"), astgen.Call(astgen.Ident("respondTo"),
		astgen.Ident("t"), astgen.CompositeLit(astgen.Ident("wantRequest"), want...), astgen.IntLit(status), astgen.Lit(jsonText(response))))
}

func jsonText(value any) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		return "null"
	}
	return strings.TrimSpace(b.String())
}

// setJSONProperty sets the property at path, whose parent is an object or not
// there.
func setJSONProperty(object map[string]any, path []string, value any) {
	for _, name := range path[:len(path)-1] {
		inner, ok := object[name].(map[string]any)
		if !ok {
			inner = map[string]any{}
			object[name] = inner
		}
		object = inner
	}
	object[path[len(path)-1]] = value
}

// checkResourceExchange makes the happy case c of a resource check its request
// and the values that it takes from the response. c already has the model that
// its operation needs.
func checkResourceExchange(c *coverageCase, r ir.ResourceIR, plan resourceWiringPlan, values map[string]ast.Expr) {
	var op crudOperationPlan
	var mapping ir.OperationMappingIR
	switch c.suffix {
	case "Create_Happy":
		op, mapping = plan.create, r.CRUDMapping.Create
	case "Read_Happy":
		op, mapping = plan.read, r.CRUDMapping.Read
	case "Update_Happy":
		op, mapping = plan.updateOp, *r.CRUDMapping.Update
	case "Delete_Happy":
		op, mapping = plan.delete, r.CRUDMapping.Delete
	default:
		return
	}
	address := addressFields(r)
	e := newExchange(op, func(p paramSubstitution) bool { return !p.required && address[p.field] })
	for field, value := range e.fields {
		// The path of an update comes from the state.
		if values[field] == nil && (c.suffix != "Update_Happy" || !address[field]) {
			values[field] = value
		}
	}
	e.fields = values

	writes := c.suffix == "Create_Happy" || c.suffix == "Update_Happy"
	if writes && opHasJSONBody(op) {
		for _, attr := range r.Schema.Attributes {
			configured := (attr.Required || attr.Optional) && !attr.WriteOnly && attr.VersionOf == "" && attr.WireDirection == ""
			if field := naming.GoFieldName(attr.Name); configured && !address[field] && field != plan.etagBodyField &&
				attr.Parameter == "" && !attr.PathParam && op.sends(attr, nil) {
				e.sendInBody(attr)
			}
		}
	}
	mergeJSON(e.response, e.body) // the API returns what it got
	if c.suffix != "Delete_Happy" && allowsBody(happyStatus(op)) {
		for _, attr := range r.Schema.Attributes {
			returned := !attr.WriteOnly && attr.VersionOf == "" && attr.WireDirection == "" && attr.Parameter == "" && !attr.PathParam
			if field := naming.GoFieldName(attr.Name); returned && !address[field] && field != plan.etagBodyField &&
				(c.suffix == "Read_Happy" || attr.ComputedOnly()) {
				e.receive(attr, writes)
			}
		}
	}

	var identity map[string]any
	info := resourceIDFieldInfo(r)
	identityJSON := idBodyJSON(info)
	if writes {
		identityJSON = createdBodyJSON(r, plan, info, true)
	}
	if err := json.Unmarshal([]byte(identityJSON), &identity); err == nil {
		mergeJSON(e.response, identity)
	}
	c.client = e.client(declaredStatus(op, mapping), mockResponsePath(op), e.response, false)
	c.asserts = append(c.asserts, e.asserts...)
}

// mergeJSON adds the properties of from to object, at all levels.
func mergeJSON(object, from map[string]any) {
	for name, value := range from {
		inner, isObject := value.(map[string]any)
		if existing, ok := object[name].(map[string]any); ok && isObject {
			mergeJSON(existing, inner)
		} else {
			object[name] = value
		}
	}
}

// checkExchange makes the happy case among cases check its request, and the
// values of the computed attributes in outputs. The attributes in config supply
// the JSON body.
func checkExchange(cases []coverageCase, op requestPlan, config, outputs []ir.AttributeIR) {
	i := slices.IndexFunc(cases, func(c coverageCase) bool { return strings.HasSuffix(c.suffix, "_Happy") })
	if i < 0 {
		return
	}
	c := &cases[i]
	e := newExchange(op.crudOperationPlan, func(paramSubstitution) bool { return false })
	for _, attr := range config {
		if slices.Contains(op.bodyAttributes, attr.Name) {
			e.sendInBody(attr)
		}
	}
	if slices.ContainsFunc(outputs, func(attr ir.AttributeIR) bool { return attr.WholeBody }) {
		// The whole response is one value, for which the case has an example.
		var response any
		text, _ := coverageBodies(ir.ObjectSchemaIR{Attributes: outputs})
		if err := json.Unmarshal([]byte(text), &response); err != nil {
			return
		}
		c.client = e.client(happyStatus(op.crudOperationPlan), nil, response, false)
	} else {
		for _, attr := range outputs {
			if attr.ComputedOnly() && attr.WireDirection != ir.WireRequest {
				e.receive(attr, false)
			}
		}
		c.client = e.client(happyStatus(op.crudOperationPlan), mockResponsePath(op.crudOperationPlan), e.response, false)
	}
	c.fields = fieldValueExprs(e.fields)
	c.asserts = append(c.asserts, e.asserts...)
}

// checkListExchange makes the happy case among the cases of a list check its
// request. The response has one element, unless the list is paginated: the
// next page would have it again. It returns the number of elements and the
// fields of the model.
func checkListExchange(cases []coverageCase, op requestPlan, pagination *ir.PaginationIR, element any) (elements int, fields map[string]ast.Expr) {
	paginated := pagination != nil && pagination.Style != "" && pagination.Style != ir.PaginationStyleNone
	e := newExchange(op.crudOperationPlan, func(p paramSubstitution) bool {
		return paginated && slices.Contains([]string{pagination.PageParam, pagination.PerPageParam, pagination.CursorParam}, p.name)
	})
	list := []any{}
	if !paginated && element != nil {
		list = append(list, element)
	}
	var wrap []string
	if op.responseEnvelope != "" {
		wrap = []string{op.responseEnvelope}
	}
	cases[0].client = e.client(happyStatus(op.crudOperationPlan), wrap, list, paginated)
	cases[0].fields = fieldValueExprs(e.fields)
	return len(list), e.fields
}

// checkListDataSource makes the happy case of a list data source check its
// request and that it reads the element of the response.
func checkListDataSource(cases []coverageCase, ds ir.DataSourceIR, plan dataSourceWiringPlan) {
	var element any
	i := slices.IndexFunc(ds.Schema.Attributes, func(attr ir.AttributeIR) bool {
		return attr.ComputedOnly() && wireName(attr) == "items"
	})
	if i >= 0 {
		element = listedElement(ds.Schema.Attributes[i].Schema)
	}
	n, fields := checkListExchange(cases, plan.read, ds.Pagination, element)
	if n > 0 {
		// Reading collections needs their types, which a configuration always
		// has, even for null values.
		model := astgen.Ident("m")
		cases[0].setup = []ast.Stmt{
			astgen.VarDecl("schemaResp", "datasource.SchemaResponse", nil),
			astgen.ExprStmt(astgen.Call(astgen.Selector(astgen.Ident("r"), "Schema"), astgen.Call(astgen.QualExpr("context", "Background")),
				astgen.CompositeLit(astgen.QualExpr("datasource", "SchemaRequest")), astgen.UnaryPtr(astgen.Ident("schemaResp")))),
			astgen.ExprStmt(astgen.Call(astgen.Ident("setNulls"), astgen.Ident("t"),
				astgen.Call(astgen.Selector(astgen.Selector(astgen.Ident("schemaResp"), "Schema"), "Type")), astgen.UnaryPtr(model))),
		}
		for _, name := range slices.Sorted(maps.Keys(fields)) {
			cases[0].setup = append(cases[0].setup,
				astgen.AssignStmt([]ast.Expr{astgen.Selector(model, name)}, []ast.Expr{fields[name]}, token.ASSIGN))
		}
		cases[0].fields = nil

		field := naming.GoFieldName(ds.Schema.Attributes[i].Name)
		elements := astgen.Call(astgen.Ident("len"), astgen.Call(astgen.Selector(astgen.Selector(astgen.Ident("m"), field), "Elements")))
		cases[0].asserts = append(cases[0].asserts, astgen.If(
			astgen.NotEqual(elements, astgen.IntLit(n)),
			astgen.ExprStmt(astgen.Call(astgen.Selector(astgen.Ident("t"), "Errorf"),
				astgen.Lit("read %s, want 1 element"), astgen.Selector(astgen.Ident("m"), field))),
		))
	}
}

// listedElement returns an element of the list or set s that can be read, or nil.
func listedElement(s ir.SchemaIR) any {
	if s.Collection == nil || s.Collection.Kind == ir.Map || schema.IsDynamicAttribute(s) {
		return nil
	}
	element := s.Collection.ElementType
	if schema.IsObjectLike(element) && !element.VariantUnion {
		return map[string]any{}
	}
	if value, _, ok := sample(ir.AttributeIR{Name: "element", Schema: element}); ok {
		return value
	}
	return nil
}

const requestCheckSource = `package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// wantRequest is the request that a test expects.
type wantRequest struct {
	method, path string
	// query, headers and form have the values that it must have.
	query, headers, form map[string]string
	// body is a JSON object with the properties that the body must have.
	body string
	// repeats allows more than one request, for more pages.
	repeats bool
}

// respondTo returns a handler for the expected request. It fails the test for
// other requests, or if there is none or more than one.
func respondTo(t *testing.T, want wantRequest, status int, response string) http.HandlerFunc {
	t.Helper()
	var requests atomic.Int32
	t.Cleanup(func() {
		if n := requests.Load(); n == 0 || n > 1 && !want.repeats {
			t.Errorf("sent %d requests, want 1", n)
		}
	})
	return func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != want.method || r.URL.Path != want.path {
			t.Errorf("sent %s %s, want %s %s", r.Method, r.URL.Path, want.method, want.path)
		}
		for name, value := range want.query {
			if got := r.URL.Query().Get(name); got != value {
				t.Errorf("query parameter %s = %q, want %q", name, got, value)
			}
		}
		for name, value := range want.headers {
			if got := r.Header.Get(name); got != value {
				t.Errorf("header %s = %q, want %q", name, got, value)
			}
		}
		for name, value := range want.form {
			if got := r.PostFormValue(name); got != value {
				t.Errorf("form field %s = %q, want %q", name, got, value)
			}
		}
		if want.body != "" {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}
			if !containsJSON(parseJSON(t, string(body)), parseJSON(t, want.body)) {
				t.Errorf("sent %s, want %s", body, want.body)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if status != http.StatusNoContent && status != http.StatusNotModified {
			_, _ = io.WriteString(w, response)
		}
	}
}

func parseJSON(t *testing.T, text string) any {
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		t.Errorf("%q is not JSON: %v", text, err)
	}
	return value
}

// containsJSON reports whether got has all properties of want, at all levels.
func containsJSON(got, want any) bool {
	wanted, ok := want.(map[string]any)
	if !ok {
		return reflect.DeepEqual(got, want)
	}
	object, ok := got.(map[string]any)
	for name, value := range wanted {
		ok = ok && containsJSON(object[name], value)
	}
	return ok
}

// setNulls sets all fields of a model to null values of the type of its schema.
func setNulls(t *testing.T, schemaType attr.Type, model any) {
	t.Helper()
	ctx := context.Background()
	objectType, ok := schemaType.TerraformType(ctx).(tftypes.Object)
	if !ok {
		t.Fatalf("the schema has the type %s", schemaType)
	}
	nulls := map[string]tftypes.Value{}
	for name, attributeType := range objectType.AttributeTypes {
		nulls[name] = tftypes.NewValue(attributeType, nil)
	}
	value, err := schemaType.ValueFromTerraform(ctx, tftypes.NewValue(objectType, nulls))
	if err != nil {
		t.Fatal(err)
	}
	object, ok := value.(basetypes.ObjectValue)
	if !ok {
		t.Fatalf("the model is %s", value)
	}
	requireNoErrors(t, object.As(ctx, model, basetypes.ObjectAsOptions{}))
}

// requireValue fails the test if an attribute does not have the wanted value.
func requireValue(t *testing.T, name string, got, want attr.Value) {
	t.Helper()
	if !want.Equal(got) {
		t.Errorf("%s = %s, want %s", name, got, want)
	}
}
`
