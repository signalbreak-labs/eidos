package provider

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
const mockToken = "example-token"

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
