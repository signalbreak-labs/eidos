package generator

import (
	"fmt"
	"go/ast"
	"go/token"
	"slices"
	"strings"

	"github.com/signalbreak-labs/eidos/pkg/generator/astgen"
	"github.com/signalbreak-labs/eidos/pkg/generator/internal/naming"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// mockServerPath is the generated file with the API that the acceptance tests
// of all resources use. Each of them only says what its operations look like.
const mockServerPath = "internal/provider/mock_server_test.go"

// MockServerFile returns the generated mock_server_test.go.
func MockServerFile() File {
	return helperFile{path: mockServerPath, source: mockServerSource}.file()
}

// hasAcceptanceTest reports whether a resource gets an acceptance test. One
// whose CRUD operations are not wired could never pass it, and neither could
// one whose create uploads a file, since the placeholder in the configuration
// is not the path of one.
func hasAcceptanceTest(r ir.ResourceIR) bool {
	return planResourceWiring(r).wired && !resourceCreateHasBinaryUpload(r)
}

// mockAuthExpectedCredential is the credential that acceptance-test
// configurations have for every scheme: the placeholder of a string attribute.
const mockAuthExpectedCredential = "example"

// mockOAuth2Token is the token that the token endpoint of the mock server
// returns. It differs from mockAuthExpectedCredential, so a configured
// credential cannot pass for a fetched token.
const mockOAuth2Token = "example-token"

// mockServerFunc returns the function that starts the mock API of a resource.
func mockServerFunc(pir ir.ProviderIR, r ir.ResourceIR, name string) *ast.FuncDecl {
	wiring := planResourceWiring(r)
	server := astgen.Ident("server")
	set := func(field string, value ast.Expr) ast.Stmt {
		return astgen.AssignStmt([]ast.Expr{astgen.Selector(server, field)}, []ast.Expr{value}, token.ASSIGN)
	}
	body := []ast.Stmt{astgen.AssignSingle(server, astgen.Call(astgen.Ident("newMockServer")))}

	// The declared codes, not those that the provider accepts.
	crud := r.CRUDMapping
	update := ir.OperationMappingIR{}
	if crud.Update != nil {
		update = *crud.Update
	}
	operations := []struct {
		field  string
		op     crudOperationPlan
		wrap   []string
		status int
	}{
		{"create", wiring.create, mockResponsePath(wiring.create), firstSuccessCode(crud.Create.SuccessCodes, 201)},
		{"read", wiring.read, mockResponsePath(wiring.read), firstSuccessCode(crud.Read.SuccessCodes, 200)},
		{"update", wiring.updateOp, mockResponsePath(wiring.updateOp), firstSuccessCode(update.SuccessCodes, 200)},
		{"remove", wiring.delete, nil, firstSuccessCode(crud.Delete.SuccessCodes, 204)},
	}
	var schemes []string
	for _, o := range operations {
		if o.field == "update" && !wiring.update {
			continue
		}
		security := mockSecurity(pir, o.op)
		for _, alternative := range security {
			schemes = append(schemes, alternative...)
		}
		body = append(body, set(o.field, mockOperationExpr(o.op, o.wrap, o.status, security)))
	}

	info := resourceIDFieldInfo(r)
	properties := mockProperties(r)
	if info.found {
		property := properties[info.attr]
		if property == nil {
			property = []string{info.wire}
		}
		body = append(body,
			set("identifier", stringSliceExpr(property)),
			set("newIdentifier", mockIDValue(info.primitive)))
	}
	if len(properties) > 0 {
		body = append(body, set("properties", stringMapExpr(astgen.SliceType(astgen.Ident("string")), properties, stringSliceExpr)))
	}
	if kinds := mockKinds(r, wiring, properties); len(kinds) > 0 {
		body = append(body, set("kinds", stringMapExpr(astgen.Ident("string"), kinds, func(s string) ast.Expr { return astgen.Lit(s) })))
	}
	if hidden := requestOnlyProperties(r); len(hidden) > 0 {
		body = append(body, set("hidden", stringSliceExpr(hidden)))
	}
	if wiring.trackETag && wiring.create.captureETag && !wiring.read.responseIsCollection && wiring.read.nestedCollectionPath == "" {
		body = append(body, set("etags", astgen.BoolLit(true)))
	}
	if checks := mockCredentialChecks(pir.SecurityIR.Schemes, schemes); len(checks) > 0 {
		body = append(body, set("credentials", stringMapExpr(astgen.Ident("credentialCheck"), checks, func(e ast.Expr) ast.Expr { return e })))
	}
	fn := astgen.FuncDeclFull(name, nil,
		astgen.Results(astgen.Field("", astgen.StarExpr(astgen.Ident("mockServer")), "")),
		astgen.Block(append(body, astgen.Return(server))...))
	fn.Doc = &ast.CommentGroup{List: []*ast.Comment{
		{Text: fmt.Sprintf("// %s starts an API with the operations of %s.", name, resourceStructName(r))},
	}}
	return fn
}

// mockOperationExpr returns the description of an operation for the mock API.
func mockOperationExpr(op crudOperationPlan, wrap []string, status int, security [][]string) ast.Expr {
	elems := []ast.Expr{
		astgen.KeyValue("method", astgen.Lit(op.method)),
		astgen.KeyValue("path", astgen.Lit(mockPath(op))),
		astgen.KeyValue("status", astgen.IntLit(status)),
	}
	if len(wrap) > 0 {
		elems = append(elems, astgen.KeyValue("wrap", stringSliceExpr(wrap)))
	}
	if query := requiredParameters(op.queryParams); len(query) > 0 {
		elems = append(elems, astgen.KeyValue("query", stringSliceExpr(query)))
	}
	if headers := requiredParameters(op.headerParams); len(headers) > 0 {
		elems = append(elems, astgen.KeyValue("headers", stringSliceExpr(headers)))
	}
	if op.ifMatchParam {
		elems = append(elems, astgen.KeyValue("ifMatch", astgen.BoolLit(true)))
	}
	if len(security) > 0 {
		alternatives := make([]ast.Expr, len(security))
		for i, alternative := range security {
			alternatives[i] = astgen.CompositeLit(nil, stringLits(alternative)...)
		}
		elems = append(elems, astgen.KeyValue("security", astgen.CompositeLit(astgen.SliceType(astgen.SliceType(astgen.Ident("string"))), alternatives...)))
	}
	return astgen.CompositeLit(astgen.Ident("mockOperation"), elems...)
}

// requiredParameters returns the names of the parameters that every request has
// to have.
func requiredParameters(params []paramSubstitution) []string {
	var names []string
	for _, p := range params {
		if p.required {
			names = append(names, p.name)
		}
	}
	return names
}

// mockPath returns the path of an operation, in which the placeholders are the
// names of the attributes that fill them. A placeholder without a name stands
// for a value that is not the one of its attribute.
func mockPath(op crudOperationPlan) string {
	path := op.template
	for _, sub := range op.subs {
		value := sub.literal
		switch {
		case sub.field == "":
		case sub.transform != "":
			value = "{}"
		default:
			value = "{" + sub.attr + "}"
		}
		path = strings.ReplaceAll(path, "{"+sub.placeholder+"}", sub.prefix+value)
	}
	return path
}

// mockResponsePath returns where the object is in the response of an operation:
// the names of the objects around it, and "[]" for an array.
func mockResponsePath(op crudOperationPlan) []string {
	var path []string
	if op.responseEnvelope != "" {
		path = append(path, op.responseEnvelope)
	}
	switch {
	case op.nestedCollectionPath != "":
		for _, name := range strings.Split(op.nestedCollectionPath, ".") {
			if name == "*" {
				name = "items" // any name will do
			}
			path = append(path, name)
		}
		return append(path, "[]")
	case op.responseIsCollection:
		return append(path, "[]")
	case op.responseInnerPath != "":
		return append(path, op.responseInnerPath)
	}
	return path
}

// mockProperties returns, for the attributes that identify or address the
// object, the property with the same value.
func mockProperties(r ir.ResourceIR) map[string][]string {
	fields := addressFields(r)
	properties := map[string][]string{}
	for _, attr := range r.Schema.Attributes {
		if !fields[naming.GoFieldName(attr.Name)] || attr.PathParam || attr.Parameter != "" {
			continue
		}
		properties[attr.Name] = attributeProperty(attr)
	}
	return properties
}

// addressFields returns the fields of the generated model that identify the
// object or fill the path of any request, including the one that creates it.
func addressFields(r ir.ResourceIR) map[string]bool {
	fields := resourceIdentityFields(r)
	for _, sub := range planResourceWiring(r).create.subs {
		fields[sub.field] = true
	}
	return fields
}

// attributeProperty returns the path of the property that a top-level attribute
// is for.
func attributeProperty(attr ir.AttributeIR) []string {
	if attr.WirePath != "" {
		return []string{attr.WirePath, wireName(attr)}
	}
	return []string{wireName(attr)}
}

func wireName(attr ir.AttributeIR) string {
	if attr.WireName != "" {
		return attr.WireName
	}
	return attr.Name
}

// requestOnlyProperties returns the properties that the API takes but does not
// return.
func requestOnlyProperties(r ir.ResourceIR) []string {
	var names []string
	for _, attr := range r.Schema.Attributes {
		if (attr.WriteOnly || attr.WireDirection == ir.WireRequest) && attr.WirePath == "" {
			names = append(names, wireName(attr))
		}
	}
	return names
}

// mockKinds returns the kinds of the properties that are not strings, by their
// path: the ones whose value can be in a request path, and all of them if a
// request has a body whose encoding does not say them.
func mockKinds(r ir.ResourceIR, wiring resourceWiringPlan, inPath map[string][]string) map[string]string {
	untyped := false
	for _, op := range []crudOperationPlan{wiring.create, wiring.updateOp} {
		untyped = untyped || opHasFormBody(op) || opHasMultipartBody(op) || opHasXMLBody(op)
	}
	kinds := map[string]string{}
	var add func(path string, s ir.SchemaIR)
	add = func(path string, s ir.SchemaIR) {
		switch {
		case s.Collection != nil && s.Collection.Kind == ir.Map:
			kinds[path] = "object"
			add(path+".*", s.Collection.ElementType)
		case s.Collection != nil:
			kinds[path] = "list"
			add(path+".*", s.Collection.ElementType)
		case len(s.Attributes) > 0:
			kinds[path] = "object"
			for _, attr := range s.Attributes {
				add(path+"."+wireName(attr), attr.Schema)
			}
		case s.Type == ir.TypeInt || s.Type == ir.TypeFloat:
			kinds[path] = "number"
		case s.Type == ir.TypeBool:
			kinds[path] = "boolean"
		}
	}
	for _, attr := range r.Schema.Attributes {
		if untyped || inPath[attr.Name] != nil {
			add(strings.Join(attributeProperty(attr), "."), attr.Schema)
		}
	}
	return kinds
}

// mockIDValue returns the identifier that the mock API assigns.
func mockIDValue(t ir.PrimitiveType) ast.Expr {
	switch t {
	case ir.TypeInt, ir.TypeFloat:
		return astgen.IntLit(1)
	case ir.TypeBool:
		return astgen.BoolLit(true)
	default: // TypeString, TypeDynamic, TypeNull, unknown
		return astgen.Lit("example-id")
	}
}

// mockSecurity returns the alternative sets of schemes for an operation, each
// of which the generated client may use.
func mockSecurity(pir ir.ProviderIR, op crudOperationPlan) [][]string {
	switch {
	case len(op.securityAlternatives) > 0:
		return op.securityAlternatives
	case op.securitySchemesSet:
		return [][]string{op.securitySchemes}
	case len(pir.SecurityIR.DefaultRequirements) > 0:
		return securityAlternatives(pir.SecurityIR.DefaultRequirements)
	case len(pir.SecurityIR.Schemes) > 0:
		// Without any requirement, the client sends all credentials.
		all := make([]string, len(pir.SecurityIR.Schemes))
		for i, s := range pir.SecurityIR.Schemes {
			all[i] = s.Name
		}
		slices.Sort(all)
		return [][]string{all}
	}
	return nil
}

// mockCredentialChecks returns the checks of the credentials of the used
// schemes that the generated client can send.
func mockCredentialChecks(schemes []ir.SecuritySchemeIR, used []string) map[string]ast.Expr {
	checks := map[string]ast.Expr{}
	for _, s := range schemes {
		if !slices.Contains(used, s.Name) {
			continue
		}
		switch {
		case s.Type == ir.SecuritySchemeAPIKey:
			in, name := s.In, s.NameField
			if in == "" {
				in = "header"
			}
			if name == "" {
				name = "X-API-Key"
			}
			checks[s.Name] = astgen.Call(astgen.Ident("apiKeyCheck"), astgen.Lit(in), astgen.Lit(name), astgen.Lit(mockAuthExpectedCredential))
		case s.Type == ir.SecuritySchemeHTTP && strings.EqualFold(s.Scheme, "basic"):
			checks[s.Name] = astgen.Call(astgen.Ident("basicCheck"), astgen.Lit(mockAuthExpectedCredential), astgen.Lit(mockAuthExpectedCredential))
		case s.Type == ir.SecuritySchemeHTTP && strings.EqualFold(s.Scheme, "bearer"):
			checks[s.Name] = astgen.Call(astgen.Ident("bearerCheck"), astgen.Lit(mockAuthExpectedCredential))
		case fetchesToken(s):
			checks[s.Name] = astgen.Call(astgen.Ident("bearerCheck"), astgen.Ident("mockToken"))
		}
	}
	return checks
}

// fetchesToken reports whether the generated client fetches a token for the
// scheme. It does not for the implicit OAuth2 flow.
func fetchesToken(s ir.SecuritySchemeIR) bool {
	switch s.Type {
	case ir.SecuritySchemeOAuth2:
		return s.Flows != nil && (s.Flows.ClientCredentials != nil || s.Flows.Password != nil || s.Flows.AuthorizationCode != nil)
	case ir.SecuritySchemeOpenIDConnect:
		return true
	}
	return false
}

func stringSliceExpr(values []string) ast.Expr {
	return astgen.CompositeLit(astgen.SliceType(astgen.Ident("string")), stringLits(values)...)
}

// stringMapExpr returns a map literal with the entries in the order of their
// keys.
func stringMapExpr[V any](valueType ast.Expr, values map[string]V, expr func(V) ast.Expr) ast.Expr {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	elems := make([]ast.Expr, len(keys))
	for i, key := range keys {
		elems[i] = astgen.KeyValueExpr(astgen.Lit(key), expr(values[key]))
	}
	return astgen.CompositeLit(astgen.MapType(astgen.Ident("string"), valueType), elems...)
}

const mockServerSource = `package provider

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// mockToken is the token that the mock server's /oauth/token returns.
const mockToken = "` + mockOAuth2Token + `"

// mockServer is an API with one resource, for acceptance tests. It stores one
// object the way the requests describe it, and only answers requests for that
// object: a request with another method or path, or for another object, fails.
type mockServer struct {
	*httptest.Server

	create, read, update, remove mockOperation

	// identifier is the property that identifies the object, and newIdentifier
	// the value that it gets when the request to create the object has none.
	identifier    []string
	newIdentifier any
	// properties maps placeholders in paths to the properties of the object
	// with the same value.
	properties map[string][]string
	// kinds has the kinds of properties that are not strings, for values in
	// paths, forms and XML, which do not say them. "*" stands for any element.
	kinds map[string]string
	// hidden are the properties that responses do not have.
	hidden []string
	// etags makes responses carry an ETag, which changes with the object.
	etags bool
	// credentials has the checks of the credentials of the security schemes.
	credentials map[string]credentialCheck

	mu      sync.Mutex
	object  map[string]any    // nil when it does not exist
	path    map[string]string // values of the placeholders that address it
	version int
}

// mockOperation is an operation of a mockServer.
type mockOperation struct {
	method string
	path   string // a placeholder without a name stands for any value
	status int
	// wrap has the names of the objects around the object in the response. "[]"
	// is an array.
	wrap []string
	// query and headers are the required parameters.
	query, headers []string
	// ifMatch makes the operation require the current ETag.
	ifMatch bool
	// security has the schemes whose credentials a request needs. A request
	// needs those of one of the elements.
	security [][]string
}

func newMockServer() *mockServer {
	s := &mockServer{path: map[string]string{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.handle))
	return s
}

// checkDestroy returns an error if the API still has the object.
func (s *mockServer) checkDestroy(*terraform.State) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.object != nil {
		return fmt.Errorf("the API still has the object %v", s.object)
	}
	return nil
}

func (s *mockServer) handle(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.URL.Path == "/oauth/token" {
		respond(w, http.StatusOK, map[string]any{"access_token": mockToken, "token_type": "Bearer", "expires_in": 3600})
		return
	}
	// The same request can create the object or update it.
	first, second := &s.create, &s.update
	if s.object != nil {
		first, second = second, first
	}
	for _, op := range []*mockOperation{first, second, &s.read, &s.remove} {
		if path, ok := op.match(r); ok {
			if status, err := s.serve(w, r, op, path); err != nil {
				http.Error(w, err.Error(), status)
			}
			return
		}
	}
	http.Error(w, "no operation for "+r.Method+" "+r.URL.Path, http.StatusNotFound)
}

// serve handles a request for op, or returns the status and the reason why it
// does not.
func (s *mockServer) serve(w http.ResponseWriter, r *http.Request, op *mockOperation, path map[string]string) (int, error) {
	if !s.authorized(r, op) {
		return http.StatusUnauthorized, errors.New("the request does not have the required credentials")
	}
	for _, name := range op.query {
		if !r.URL.Query().Has(name) {
			return http.StatusBadRequest, fmt.Errorf("missing query parameter %q", name)
		}
	}
	for _, name := range op.headers {
		if len(r.Header.Values(name)) == 0 {
			return http.StatusBadRequest, fmt.Errorf("missing header %q", name)
		}
	}
	if op == &s.create {
		if s.object != nil {
			return http.StatusConflict, errors.New("the object already exists")
		}
	} else {
		if s.object == nil {
			return http.StatusNotFound, errors.New("the object does not exist")
		}
		for name, value := range path {
			if want, ok := s.path[name]; ok && value != want {
				return http.StatusNotFound, fmt.Errorf("no object with %s %q: it is %q", name, value, want)
			}
		}
	}
	if op.ifMatch && s.etags && r.Header.Get("If-Match") != s.etag() {
		return http.StatusPreconditionFailed, errors.New("If-Match is not the current ETag")
	}

	switch op {
	case &s.create, &s.update:
		body, err := s.decode(r)
		if err != nil {
			return http.StatusBadRequest, err
		}
		if op == &s.create {
			s.object, s.path = nil, map[string]string{}
		}
		s.store(body, path, r.Method == http.MethodPatch)
		s.version++
	case &s.remove:
		s.object = nil
		w.WriteHeader(op.status)
		return 0, nil
	}
	maps.Copy(s.path, path)
	if s.etags {
		w.Header().Set("ETag", s.etag())
	}
	if op == &s.create && len(s.identifier) > 0 {
		w.Header().Set("Location", s.URL+r.URL.EscapedPath()+"/"+url.PathEscape(fmt.Sprint(property(s.object, s.identifier))))
	}
	respond(w, op.status, op.wrapped(s.response()))
	return 0, nil
}

func (s *mockServer) etag() string { return fmt.Sprintf("\"v%d\"", s.version) }

// store replaces the object, or only the properties that body has.
func (s *mockServer) store(body map[string]any, path map[string]string, merge bool) {
	before := s.object
	if merge && before != nil {
		for name, value := range before {
			if _, ok := body[name]; !ok {
				body[name] = value
			}
		}
	}
	s.object = body
	for name, value := range path {
		if key, ok := s.properties[name]; ok && property(body, key) == nil {
			setProperty(body, key, s.typed(strings.Join(key, "."), value))
		}
	}
	if len(s.identifier) > 0 && property(body, s.identifier) == nil {
		id := property(before, s.identifier)
		if id == nil {
			id = s.newIdentifier
		}
		setProperty(body, s.identifier, id)
	}
	for name, key := range s.properties {
		if value := property(body, key); value != nil {
			s.path[name] = fmt.Sprint(value)
		}
	}
}

// response returns the object the way the API returns it.
func (s *mockServer) response() map[string]any {
	object := maps.Clone(s.object)
	for _, name := range s.hidden {
		delete(object, name)
	}
	return object
}

// wrapped returns the response with the object.
func (op *mockOperation) wrapped(object map[string]any) any {
	var response any = object
	for i := len(op.wrap) - 1; i >= 0; i-- {
		if op.wrap[i] == "[]" {
			response = []any{response}
		} else {
			response = map[string]any{op.wrap[i]: response}
		}
	}
	return response
}

var placeholderPattern = regexp.MustCompile("{[^}]*}")

// match reports whether the request is for the operation, and returns the
// values of the placeholders in its path.
func (op *mockOperation) match(r *http.Request) (map[string]string, bool) {
	if r.Method != op.method {
		return nil, false
	}
	var pattern strings.Builder
	var names []string
	end := 0
	literal := func(text string) {
		pattern.WriteString(regexp.QuoteMeta((&url.URL{Path: text}).EscapedPath()))
	}
	for _, loc := range placeholderPattern.FindAllStringIndex(op.path, -1) {
		literal(op.path[end:loc[0]])
		pattern.WriteString("([^/]+)")
		names = append(names, op.path[loc[0]+1:loc[1]-1])
		end = loc[1]
	}
	literal(op.path[end:])
	found := regexp.MustCompile("^" + pattern.String() + "$").FindStringSubmatch(r.URL.EscapedPath())
	if found == nil {
		return nil, false
	}
	path := map[string]string{}
	for i, name := range names {
		value, err := url.PathUnescape(found[i+1])
		if err != nil {
			return nil, false
		}
		if name != "" {
			path[name] = value
		}
	}
	return path, true
}

// respond sends value as JSON, unless the status does not allow a body.
func respond(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if status != http.StatusNoContent && status != http.StatusNotModified {
		_ = json.NewEncoder(w).Encode(value)
	}
}

func property(object map[string]any, path []string) any {
	var value any = object
	for _, name := range path {
		object, _ := value.(map[string]any)
		value = object[name]
	}
	return value
}

func setProperty(object map[string]any, path []string, value any) {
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

// decode returns the properties in the body of a request.
func (s *mockServer) decode(r *http.Request) (map[string]any, error) {
	body := map[string]any{}
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	switch {
	case mediaType == "application/x-www-form-urlencoded" || mediaType == "multipart/form-data":
		if err := r.ParseMultipartForm(1 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
			return nil, err
		}
		for name, values := range r.PostForm {
			body[name] = s.typed(name, values[0])
		}
		return body, nil
	case strings.HasSuffix(mediaType, "xml"):
		decoder := xml.NewDecoder(r.Body)
		for {
			token, err := decoder.Token()
			if err != nil {
				return nil, err
			}
			if _, ok := token.(xml.StartElement); ok {
				break
			}
		}
		value, err := s.decodeXML(decoder, "")
		if object, ok := value.(map[string]any); ok {
			body = object
		}
		return body, err
	}
	decoder := json.NewDecoder(r.Body)
	decoder.UseNumber()
	if err := decoder.Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return body, nil
}

// decodeXML returns the content of the element of the property at path.
func (s *mockServer) decodeXML(decoder *xml.Decoder, path string) (any, error) {
	kind := s.kinds[path]
	object, list, text := map[string]any{}, []any{}, ""
	for {
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		switch token := token.(type) {
		case xml.StartElement:
			name := token.Name.Local
			inner := strings.TrimPrefix(path+"."+name, ".")
			if kind == "list" || s.kinds[path+".*"] != "" {
				inner = path + ".*"
			}
			value, err := s.decodeXML(decoder, inner)
			if err != nil {
				return nil, err
			}
			object[name], list = value, append(list, value)
		case xml.CharData:
			text += string(token)
		case xml.EndElement:
			switch {
			case kind == "list":
				return list, nil
			case kind == "object" || len(object) > 0 || path == "":
				return object, nil
			}
			return s.typed(path, text), nil
		}
	}
}

// typed returns the value of the property at path that text stands for.
func (s *mockServer) typed(path, text string) any {
	switch s.kinds[path] {
	case "number":
		return json.Number(text)
	case "boolean":
		return text == "true"
	}
	return text
}

// credentialCheck reports whether a request has the credential of a security
// scheme. header is the header with the credential, if any.
type credentialCheck struct {
	header string
	ok     func(*http.Request) bool
}

// authorized reports whether the request has the credentials of one of the
// alternatives of op.
func (s *mockServer) authorized(r *http.Request, op *mockOperation) bool {
	for _, schemes := range op.security {
		// Of several credentials in the same header, only one is sent.
		headers := map[string]int{}
		for _, name := range schemes {
			headers[s.credentials[name].header]++
		}
		ok := true
		for _, name := range schemes {
			check := s.credentials[name]
			if check.ok != nil && (check.header == "" || headers[check.header] == 1) {
				ok = ok && check.ok(r)
			}
		}
		if ok {
			return true
		}
	}
	return len(op.security) == 0
}

func apiKeyCheck(in, name, key string) credentialCheck {
	switch in {
	case "query":
		return credentialCheck{ok: func(r *http.Request) bool { return r.URL.Query().Get(name) == key }}
	case "cookie":
		return credentialCheck{ok: func(r *http.Request) bool {
			cookie, err := r.Cookie(name)
			return err == nil && cookie.Value == key
		}}
	}
	return credentialCheck{header: http.CanonicalHeaderKey(name), ok: func(r *http.Request) bool { return r.Header.Get(name) == key }}
}

func basicCheck(username, password string) credentialCheck {
	return credentialCheck{header: "Authorization", ok: func(r *http.Request) bool {
		u, p, ok := r.BasicAuth()
		return ok && u == username && p == password
	}}
}

func bearerCheck(token string) credentialCheck {
	return credentialCheck{header: "Authorization", ok: func(r *http.Request) bool { return r.Header.Get("Authorization") == "Bearer "+token }}
}

// importID returns the import ID of the resource at address: the values of the
// attributes.
func importID(address, separator string, attributes ...string) resource.ImportStateIdFunc {
	return func(state *terraform.State) (string, error) {
		rs, ok := state.RootModule().Resources[address]
		if !ok {
			return "", fmt.Errorf("%s is not in the state", address)
		}
		values := make([]string, len(attributes))
		for i, name := range attributes {
			if values[i], ok = rs.Primary.Attributes[name]; !ok {
				return "", fmt.Errorf("%s has no value for %s", address, name)
			}
		}
		return strings.Join(values, separator), nil
	}
}
`
