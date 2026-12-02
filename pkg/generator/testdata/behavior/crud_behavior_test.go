// Package provider: this file is copied into the provider generated from
// crud.yaml by the tests in pkg/generator. It creates, reads, updates, imports
// and deletes its resources.
package provider

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// store returns a handler for objects at /<collection>/<id>. It sets the
// properties in serverSet, and hides those in hidden.
type store struct {
	objects map[string]object
	nextID  func(n int) any
	set     object
	hidden  []string
}

func (s *store) handle(req request) (int, any) {
	segments := strings.Split(strings.Trim(req.Path, "/"), "/")
	if len(segments) == 1 && req.Method == "POST" {
		id := s.nextID(len(s.objects) + 1)
		created := merge(merge(req.Body, s.set), object{"id": id})
		s.objects[toText(id)] = created
		return 201, without(created, s.hidden...)
	}
	id := segments[len(segments)-1]
	found, ok := s.objects[id]
	if !ok {
		return 404, object{"message": "not found"}
	}
	switch req.Method {
	case "GET":
		return 200, without(found, s.hidden...)
	case "PUT":
		s.objects[id] = merge(merge(req.Body, s.set), object{"id": found["id"]})
		return 200, without(s.objects[id], s.hidden...)
	case "DELETE":
		delete(s.objects, id)
		return 204, nil
	}
	return 405, nil
}

func newStore(nextID func(n int) any) *store {
	return &store{objects: map[string]object{}, nextID: nextID}
}

func stringID(n int) any { return "w" + toText(n) }
func numberID(n int) any { return 70 + n }

func toText(v any) string { return strings.Trim(text(valueOf(v)), `"`) }

// Write-only values come from the configuration, are sent on create and
// update, and are never stored. The version that announces a new value only
// exists in Terraform.
func TestBehavior_WriteOnly(t *testing.T) {
	s := newStore(stringID)
	api := newTestAPI(t, s.handle)
	w := newInstance(t, api, "crud_widget")

	expect(t, "create", w.apply(object{"name": "w", "password_wo": "hunter2", "password_wo_version": 1}), "")
	expect(t, "create request", api.requests(), `POST /widgets {"name":"w","password":"hunter2"}`)
	expect(t, "state", text(w.state), `{"id":"w1","name":"w","password_wo_version":1}`)

	w.expectNoChanges(object{"name": "w", "password_wo": "hunter3", "password_wo_version": 1})
	expect(t, "rotate", w.apply(object{"name": "w", "password_wo": "hunter3", "password_wo_version": 2}), "")
	expect(t, "update request", api.requests(), `PUT /widgets/w1 {"name":"w","password":"hunter3"}`)
	expect(t, "state", text(w.state), `{"id":"w1","name":"w","password_wo_version":2}`)

	// The API would return the password if it was asked for everything.
	expect(t, "refresh", w.refresh(), "")
	expect(t, "state", text(w.state), `{"id":"w1","name":"w","password_wo_version":2}`)
	expect(t, "remote password", toText(s.objects["w1"]["password"]), "hunter3")
}

// Properties that the spec declares as writeOnly are write-only arguments
// wherever Terraform allows them.
func TestBehavior_WriteOnlyProperties(t *testing.T) {
	s := newStore(stringID)
	s.hidden = []string{"password", "recoveryCode", "login", "contacts"}
	api := newTestAPI(t, s.handle)
	a := newInstance(t, api, "crud_account")

	// The API returns profile, so it is computed and cannot have a write-only
	// argument: secret_answer is stored.
	config := object{"name": "a", "password_wo": "p1", "password_wo_version": 1,
		"recovery_code_wo": "r1", "recovery_code_wo_version": 1,
		"login_wo": object{"user": "u", "pins": []any{1, 2}},
		"contacts": []any{object{"email": "x", "pass_code_wo": "c1"}, object{"email": "y", "pass_code_wo": "c2"}},
		"profile":  object{"city": "Rome", "secret_answer": "blue"}}
	expect(t, "create", a.apply(config), "")
	expect(t, "create request", api.requests(), `POST /accounts {"contacts":[{"email":"x","passCode":"c1"},{"email":"y","passCode":"c2"}],`+
		`"login":{"pins":[1,2],"user":"u"},"name":"a","password":"p1","profile":{"city":"Rome","secretAnswer":"blue"},"recoveryCode":"r1"}`)
	expect(t, "state", text(a.state), `{"contacts":[{"email":"x"},{"email":"y"}],"id":"w1","name":"a","password_wo_version":1,`+
		`"profile":{"city":"Rome","secret_answer":"blue"},"recovery_code_wo_version":1}`)

	config["contacts"] = []any{object{"email": "x", "pass_code_wo": "c3", "pass_code_wo_version": 1}, object{"email": "y", "pass_code_wo": "c2"}}
	expect(t, "update", a.apply(config), "")
	expect(t, "update request", api.requests(), `PUT /accounts/w1 {"contacts":[{"email":"x","passCode":"c3"},{"email":"y","passCode":"c2"}],`+
		`"login":{"pins":[1,2],"user":"u"},"name":"a","password":"p1","profile":{"city":"Rome","secretAnswer":"blue"}}`)

	// The update does not accept a recovery code, so a new one needs a new
	// account.
	config["recovery_code_wo_version"] = 2
	expect(t, "replaced by", strings.Join(a.plan(config).replace, ", "), "recovery_code_wo_version")
}

// A change of what addresses an object replaces it; it is never sent to
// another object. Updates and deletes go to the object in the state.
func TestBehavior_Identity(t *testing.T) {
	hosts := map[string]object{"/zones/z/hosts/b": {"name": "b", "zone": "z", "image": "theirs"}}
	api := newTestAPI(t, func(req request) (int, any) {
		path := req.Path
		if req.Method == "POST" {
			hosts[path+"/"+toText(req.Body["name"])] = merge(req.Body, object{"address": "10.0.0.1"})
			return 201, req.Body
		}
		host, ok := hosts[path]
		switch {
		case !ok:
			return 404, nil
		case req.Method == "PUT":
			hosts[path] = merge(host, req.Body)
			return 202, nil
		case req.Method == "DELETE":
			delete(hosts, path)
			return 202, nil
		}
		return 200, host
	})
	h := newInstance(t, api, "crud_host")
	expect(t, "create", h.apply(object{"zone": "z", "name": "a", "image": "v1"}), "")
	expect(t, "refresh", h.refresh(), "")
	api.requests()

	// Any success status is accepted, and neither the image nor timeouts
	// replace the host.
	config := object{"zone": "z", "name": "a", "image": "v2", "timeouts": object{"update": 60}}
	expect(t, "replaced by", strings.Join(h.plan(config).replace, ", "), "")
	expect(t, "update", h.apply(config), "")
	expect(t, "update request", api.requests(), `PUT /zones/z/hosts/a {"image":"v2","name":"a","zone":"z"}`)
	expect(t, "state", text(h.state), `{"address":"10.0.0.1","image":"v2","name":"a","timeouts":{"update":60},"zone":"z"}`)

	p := h.plan(object{"zone": "z", "name": "b", "image": "v2"})
	expect(t, "replaced by", strings.Join(p.replace, ", "), "name")

	// Terraform does not get here, because it replaces the host. Even so, the
	// request must not go to another one.
	var path string
	r := &HostResource{client: newMockClient(t, func(w http.ResponseWriter, req *http.Request) { path = req.URL.Path })}
	state := HostResourceModel{Zone: types.StringValue("z"), Name: types.StringValue("a")}
	planned := HostResourceModel{Zone: types.StringValue("y"), Name: types.StringValue("b")}
	r.updateRemote(context.Background(), &planned, &state, &resource.UpdateResponse{})
	expect(t, "update path", path, "/zones/z/hosts/a")
	expect(t, "delete", h.apply(nil), "")
	expect(t, "delete request", api.requests(), "DELETE /zones/z/hosts/a")
	expect(t, "the other host", toText(hosts["/zones/z/hosts/b"]["image"]), "theirs")
}

// An object can be imported by its ID or by its identity. Both have all the
// values that address it.
func TestBehavior_Import(t *testing.T) {
	api := newTestAPI(t, func(req request) (int, any) {
		if req.Path != "/zones/z/hosts/a%2Fb" {
			return 404, nil
		}
		return 200, object{"zone": "z", "name": "a/b", "image": "v1"}
	})
	const imported = `{"image":"v1","name":"a/b","zone":"z"}`
	byID := newInstance(t, api, "crud_host")
	expect(t, "import by ID", byID.importState("z:a/b", nil), "")
	expect(t, "state", text(byID.state), imported)

	byIdentity := newInstance(t, api, "crud_host")
	expect(t, "import by identity", byIdentity.importState("", object{"zone": "z", "name": "a/b"}), "")
	expect(t, "state", text(byIdentity.state), imported)
	expect(t, "requests", api.requests(), "GET /zones/z/hosts/a%2Fb\nGET /zones/z/hosts/a%2Fb")

	for _, id := range []string{"z", "z:", ":a", ":"} {
		expectContains(t, "import "+id, newInstance(t, api, "crud_host").importState(id, nil), "Unexpected Import Identifier")
	}
	expect(t, "requests", api.requests(), "")
}

// A resource that the API cannot update is replaced by changes, but not by a
// change of its timeouts.
func TestBehavior_WithoutUpdate(t *testing.T) {
	s := newStore(numberID)
	s.set = object{"size": 5, "options": object{"color": "red", "weight": 2}}
	api := newTestAPI(t, s.handle)
	g := newInstance(t, api, "crud_gadget")
	config := object{"name": "g", "options": object{"color": "red"}}
	expect(t, "create", g.apply(config), "")
	api.requests()

	config["timeouts"] = object{"delete": 30}
	p := g.plan(config)
	expect(t, "replaced by", strings.Join(p.replace, ", "), "")
	expect(t, "planned", text(p.planned), `{"id":71,"name":"g","options":{"color":"red","weight":2},"size":5,"timeouts":{"delete":30}}`)
	expect(t, "update", g.apply(config), "")
	expect(t, "requests", api.requests(), "")
	expect(t, "state", text(g.state), text(p.planned))

	for name, change := range map[string]object{
		"name":                {"name": "h"},
		"size":                {"size": 6},
		"options":             {"options": object{"color": "blue"}},
		"unknown value":       {"options": object{"color": unknown{}}},
		"nested other weight": {"options": object{"color": "red", "weight": 3}},
	} {
		if replace := g.plan(merge(config, change)).replace; len(replace) == 0 {
			t.Errorf("a change of %s does not replace the gadget", name)
		}
	}
	expect(t, "replace", g.apply(merge(config, object{"name": "h"})), "")
	expect(t, "requests", api.requests(), `DELETE /gadgets/71
POST /gadgets {"name":"h","options":{"color":"red"}}`)
}

// A state of any version keeps its values, also when several steps renamed
// them. What was removed is dropped whatever its type is, and an old plain
// password does not get into the write-only argument that replaced it.
func TestBehavior_StateUpgrades(t *testing.T) {
	api := newTestAPI(t, func(request) (int, any) { return 500, nil })
	const current = `{"description":"d","id":"w1","name":"n","tags":["a"],"timeouts":{"create":7}}`
	for version, state := range []string{
		`{"id":"w1","title":"n","desc":"d","legacy":"x","flavors":[{"a":1},2],"password":"old","tags":["a"],"timeouts":{"create":7}}`,
		`{"id":"w1","label":"n","desc":"d","password":"old","tags":["a"],"timeouts":{"create":7}}`,
		`{"id":"w1","name":"n","description":"d","tags":["a"],"timeouts":{"create":7}}`,
	} {
		w := newInstance(t, api, "crud_widget")
		expect(t, "upgrade", w.upgrade(int64(version), state), "")
		expect(t, "upgraded state", text(w.state), current)
	}
	expect(t, "requests", api.requests(), "")
}

// A read that returns a list finds the object in it by its identifier, and
// only says that it is gone when the list does not have it.
func TestBehavior_ReadFromList(t *testing.T) {
	var answer any = []any{object{"id": "r1", "name": "a"}, object{"id": "r2", "name": "b2"}}
	api := newTestAPI(t, func(req request) (int, any) {
		if req.Method == "POST" {
			return 201, object{"id": "r2", "name": "b"}
		}
		return 200, answer
	})
	r := newInstance(t, api, "crud_rule")
	expect(t, "create", r.apply(object{"name": "b"}), "")
	expect(t, "refresh", r.refresh(), "")
	expect(t, "state", text(r.state), `{"id":"r2","name":"b2"}`)
	for _, wrong := range []any{nil, object{"message": "try again"}, []any{"r2"}} {
		answer = wrong
		expectContains(t, "refresh", r.refresh(), "Could not decode response body")
		expect(t, "state", text(r.state), `{"id":"r2","name":"b2"}`)
	}
	answer = []any{object{"id": "r1", "name": "a"}}
	expect(t, "refresh", r.refresh(), "")
	expect(t, "state", text(r.state), "null")
}

// A parameter without a value is not sent, and free-form values inside an
// object are configurable, sent with their nulls, and read.
func TestBehavior_ParametersAndFreeForm(t *testing.T) {
	s := newStore(stringID)
	api := newTestAPI(t, func(req request) (int, any) {
		req.Path = strings.TrimPrefix(req.Path, "/v4")
		return s.handle(req)
	})
	r := newInstance(t, api, "crud_thing")
	extra := tftypes.Object{AttributeTypes: map[string]tftypes.Type{"a": tftypes.String, "b": tftypes.String}}
	config := object{"name": "t", "limits": object{"extra": tftypes.NewValue(extra, map[string]tftypes.Value{
		"a": tftypes.NewValue(tftypes.String, "x"), "b": tftypes.NewValue(tftypes.String, nil),
	})}}
	expect(t, "create", r.apply(config), "")
	expect(t, "create request", api.requests(), `POST /v4/things {"limits":{"extra":{"a":"x","b":null}},"name":"t"}`)
	expect(t, "refresh", r.refresh(), "")
	expect(t, "state", text(r.state), `{"id":"w1","limits":{"extra":{"a":"x"}},"name":"t"}`)

	other := newInstance(t, api, "crud_thing")
	api.requests()
	expect(t, "create", other.apply(object{"name": "u", "region": "eu"}), "")
	expect(t, "create request", api.requests(), `POST /v4/things?region=eu {"name":"u","region":"eu"}`)
}

// Every input goes where the spec says, and nowhere else: cookies, object
// parameters, path styles and the body of a delete.
func TestBehavior_Inputs(t *testing.T) {
	s := newStore(stringID)
	api := newTestAPI(t, func(req request) (int, any) {
		if cookie := req.Header.Get("Cookie"); cookie != "session=s1" {
			t.Errorf("%s %s: Cookie = %q", req.Method, req.Path, cookie)
		}
		req.Path = strings.Replace(req.Path, ";noteId=", "", 1)
		return s.handle(req)
	})
	n := newInstance(t, api, "crud_note")
	config := object{"title": "t", "text": "x", "api_version": "2024-01", "session": "s1", "reason": "done",
		"filter": object{"a": "x y", "b": "1", "c": nil}, "options": object{"sort": "asc"}}
	expect(t, "create", n.apply(config), "")
	expect(t, "create request", api.requests(), `POST /notes?api-version=2024-01 {"text":"x","title":"t"}`)
	expect(t, "refresh", n.refresh(), "")
	expect(t, "read request", api.requests(), "GET /notes/;noteId=w1?api-version=2024-01&filter%5Ba%5D=x+y&filter%5Bb%5D=1&sort=asc")
	n.expectNoChanges(config)
	expect(t, "delete", n.apply(nil), "")
	expect(t, "delete request", api.requests(), `DELETE /notes/;noteId=w1?api-version=2024-01 {"reason":"done","title":"t"}`)
}

// Several files are sent in one request, under their base names.
func TestBehavior_Uploads(t *testing.T) {
	api := newTestAPI(t, func(request) (int, any) { return 201, object{"id": "p1", "title": "t"} })
	dir := t.TempDir()
	for name, content := range map[string]string{"front.txt": "FRONT", "back.txt": "BACK"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p := newInstance(t, api, "crud_paper")
	config := object{"title": "t", "front": filepath.Join(dir, "front.txt"), "back": filepath.Join(dir, "back.txt")}
	expect(t, "create", p.apply(config), "")
	for _, want := range []string{`name="title"`, `name="front"; filename="front.txt"`, "FRONT", `name="back"; filename="back.txt"`, "BACK"} {
		expectContains(t, "create request", api.last.RawBody, want)
	}
	if strings.Contains(api.last.RawBody, dir) {
		t.Error("the request has the path of the files")
	}

	api.requests()
	missing := newInstance(t, api, "crud_paper")
	config["back"] = filepath.Join(dir, "missing")
	expectContains(t, "create", missing.apply(config), "Could not add the file to the request")
	expect(t, "requests", api.requests(), "")
	expect(t, "state", text(missing.state), "null")
}

// A resource that is not wired reports that, and puts nothing into the state.
func TestBehavior_NotWired(t *testing.T) {
	api := newTestAPI(t, func(request) (int, any) { return 500, nil })
	b := newInstance(t, api, "crud_blob")
	expectContains(t, "create", b.apply(object{}), "Create is not wired to a remote API endpoint.")
	expect(t, "state", text(b.state), "null")
	expect(t, "requests", api.requests(), "")
}

// Whatever is wrong with the response to a create request, the object exists
// and the state tracks it, so that applying again does not create another one.
func TestBehavior_FailureAfterCreate(t *testing.T) {
	t.Run("response that does not match the schema", func(t *testing.T) {
		s := newStore(stringID)
		s.set = object{"count": "3"}
		api := newTestAPI(t, s.handle)
		w := newInstance(t, api, "crud_widget")
		expectContains(t, "create", w.apply(object{"name": "w", "description": "d"}), `attribute "count_": expected JSON number, got string`)
		expect(t, "state", text(w.state), `{"description":"d","id":"w1","name":"w"}`)

		s.set = nil
		expect(t, "apply again", w.apply(object{"name": "w", "description": "d"}), "")
		expect(t, "requests", api.requests(), `POST /widgets {"description":"d","name":"w"}
DELETE /widgets/w1
POST /widgets {"description":"d","name":"w"}`)
		if len(s.objects) != 1 {
			t.Errorf("there are %d objects, want 1", len(s.objects))
		}
	})
	t.Run("response that is not JSON", func(t *testing.T) {
		api := newTestAPI(t, func(request) (int, any) { return 201, "<html>" })
		api.header.Set("Location", "https://api.example.com/widgets/a%20b/?page=1")
		w := newInstance(t, api, "crud_widget")
		expectContains(t, "create", w.apply(object{"name": "w"}), "The API accepted the request, but its response is not valid")
		expect(t, "state", text(w.state), `{"id":"a b","name":"w"}`)
	})
	t.Run("response without a body", func(t *testing.T) {
		api := newTestAPI(t, func(request) (int, any) { return 201, nil })
		api.header.Set("Location", "/gadgets/71")
		g := newInstance(t, api, "crud_gadget")
		expect(t, "create", g.apply(object{"name": "g"}), "")
		expect(t, "state", text(g.state), `{"id":71,"name":"g"}`)
	})
	t.Run("response without an identifier", func(t *testing.T) {
		api := newTestAPI(t, func(request) (int, any) { return 201, nil })
		g := newInstance(t, api, "crud_gadget")
		expectContains(t, "create", g.apply(object{"name": "g"}), `for the attribute "id", which identifies the new object`)
		expect(t, "state", text(g.state), `{"name":"g"}`)
		expect(t, "create request", api.requests(), `POST /gadgets {"name":"g"}`)

		// Neither refreshing nor destroying it reaches the collection, and
		// nothing is created until somebody has dealt with the object.
		expectContains(t, "refresh", g.refresh(), `the request path "/gadgets/{gadgetId}" is incomplete and no request was sent`)
		expectContains(t, "apply", g.apply(object{"name": "g"}), "import the object")
		expect(t, "requests", api.requests(), "")
		expect(t, "state", text(g.state), `{"name":"g"}`)
	})
	t.Run("refused request", func(t *testing.T) {
		api := newTestAPI(t, func(request) (int, any) { return 409, object{"message": "no"} })
		w := newInstance(t, api, "crud_widget")
		expectContains(t, "create", w.apply(object{"name": "w"}), "Quota exceeded: 100% of the limit is used, %d left: ")
		expect(t, "state", text(w.state), "null")
	})
}

// Request bodies only have what the operation accepts and what has a value, at
// any depth.
func TestBehavior_RequestBodies(t *testing.T) {
	s := newStore(stringID)
	s.set = object{"createdAt": "2020", "settings": object{"mode": "fast", "maxRetries": 3, "computedVal": "c"}}
	api := newTestAPI(t, s.handle)
	w := newInstance(t, api, "crud_widget")

	config := object{"name": "w", "force": true, "x_trace": "t", "revision": 7,
		"settings": object{"mode": "fast"},
		"rules":    []any{object{"name": "r"}}}
	expect(t, "create", w.apply(config), "")
	expect(t, "create request", api.requests(), `POST /widgets {"name":"w","revision":7,"rules":[{"name":"r"}],"settings":{"mode":"fast"}}`)
	expect(t, "header", api.last.Header.Get("X-Trace"), "t")
	expect(t, "state", text(w.state), `{"created_at":"2020","force":true,"id":"w1","name":"w","revision":7,`+
		`"rules":[{"name":"r"}],"settings":{"computed_val":"c","max_retries":3,"mode":"fast"},"x_trace":"t"}`)

	// An update sends back what the API set, when its body accepts it.
	delete(config, "revision")
	config["name"] = "w2"
	expect(t, "update", w.apply(config), "")
	expect(t, "update request", api.requests(), `PUT /widgets/w1 {"name":"w2","revision":7,"rules":[{"name":"r"}],"settings":{"maxRetries":3,"mode":"fast"}}`)

	expect(t, "delete", w.apply(nil), "")
	expect(t, "delete request", api.requests(), "DELETE /widgets/w1?force=true")
}

// After an apply, planned values are unchanged and unknown ones are settled,
// whatever the response has.
func TestBehavior_StateAfterApply(t *testing.T) {
	config := object{"name": "w",
		"settings": object{"mode": "fast", "api_secret": "s3cr3t"},
		"rules":    []any{object{"name": "a", "secret_key": "ka"}, object{"name": "b", "secret_key": "kb"}}}
	remote := object{"id": "w1", "name": "W", "settings": object{"mode": "FAST", "computedVal": "c"},
		"rules": []any{object{"id": 2, "name": "b"}, object{"id": 1, "name": "a"}}}
	answer := any(remote)
	api := newTestAPI(t, func(req request) (int, any) {
		if req.Method == "POST" {
			return 201, answer
		}
		return 200, answer
	})
	w := newInstance(t, api, "crud_widget")

	// The response has other spellings, another order, and no secrets.
	expect(t, "create", w.apply(config), "")
	settled := `"rules":[{"id":1,"name":"a","secret_key":"ka"},{"id":2,"name":"b","secret_key":"kb"}],` +
		`"settings":{"api_secret":"s3cr3t","computed_val":"c","mode":"fast"}}`
	expect(t, "state", text(w.state), `{"id":"w1","name":"w",`+settled)

	// Without a response, the last known values stay.
	answer = nil
	config["description"] = "d"
	expect(t, "update", w.apply(config), "")
	expect(t, "state", text(w.state), `{"description":"d","id":"w1","name":"w",`+settled)

	// A response that cannot be used does not undo the update.
	answer = object{"id": "w1", "name": "w", "count": "many", "settings": "none"}
	config["description"] = "e"
	message := w.apply(config)
	expectContains(t, "update", message, `attribute "count_": expected JSON number, got string`)
	expectContains(t, "update", message, `attribute "settings": expected JSON object, got string`)
	expect(t, "state", text(w.state), `{"description":"e","id":"w1","name":"w",`+settled)
}

// A read detects what was removed, but does not mistake an incomplete response
// for that.
func TestBehavior_Drift(t *testing.T) {
	s := newStore(stringID)
	s.hidden = []string{"token"}
	api := newTestAPI(t, s.handle)
	w := newInstance(t, api, "crud_widget")
	config := object{"name": "w", "description": "old", "enabled": false, "count_": 0, "tags": []any{"a"}, "token": "secret",
		"settings": object{"mode": "fast", "max_retries": 2, "api_secret": "s"},
		"rules":    []any{object{"name": "a", "priority": 1, "secret_key": "ka"}, object{"name": "b", "secret_key": "kb"}}}
	expect(t, "create", w.apply(config), "")
	before := text(w.state)
	full := s.objects["w1"]

	expect(t, "refresh", w.refresh(), "")
	expect(t, "unchanged object", text(w.state), before)
	w.expectNoChanges(config)

	for what, partial := range map[string]any{
		"no body":          nil,
		"empty object":     object{},
		"no identifier":    object{"name": "w"},
		"no required name": object{"id": "w1"},
	} {
		api.handle = func(request) (int, any) { return 200, partial }
		expect(t, what, w.refresh(), "")
		expect(t, what, text(w.state), before)
	}

	// The API leaves out false, 0 and secrets, also in nested objects. The
	// rules come back in another order.
	api.handle = s.handle
	s.objects["w1"] = object{"id": "w1", "name": "w", "description": "old", "tags": []any{"a"},
		"settings": object{"mode": "fast", "maxRetries": 2},
		"rules":    []any{object{"id": 2, "name": "b"}, object{"id": 1, "name": "a", "priority": 1}}}
	expect(t, "refresh", w.refresh(), "")
	expect(t, "reordered rules", text(w.state), `{"count_":0,"description":"old","enabled":false,"id":"w1","name":"w",`+
		`"rules":[{"id":2,"name":"b","secret_key":"kb"},{"id":1,"name":"a","priority":1,"secret_key":"ka"}],`+
		`"settings":{"api_secret":"s","max_retries":2,"mode":"fast"},"tags":["a"],"token":"secret"}`)

	// Somebody removes values.
	s.objects["w1"] = object{"id": "w1", "name": "w", "settings": object{"mode": "fast"},
		"rules": []any{object{"id": 1, "name": "a"}, object{"id": 2, "name": "b"}}}
	expect(t, "refresh", w.refresh(), "")
	expect(t, "removed values", text(w.state), `{"count_":0,"enabled":false,"id":"w1","name":"w",`+
		`"rules":[{"id":1,"name":"a","secret_key":"ka"},{"id":2,"name":"b","secret_key":"kb"}],`+
		`"settings":{"api_secret":"s","mode":"fast"},"token":"secret"}`)

	// The next apply restores them.
	api.requests()
	expect(t, "apply", w.apply(config), "")
	restored := s.objects["w1"]
	expect(t, "restored description", toText(restored["description"]), toText(full["description"]))
	expectContains(t, "update request", api.requests(), `"settings":{"apiSecret":"s","maxRetries":2,"mode":"fast"}`)

	s.objects = map[string]object{}
	expect(t, "refresh", w.refresh(), "")
	expect(t, "deleted object", text(w.state), "null")
}

// valueOf returns v as a Terraform value.
func valueOf(v any) tftypes.Value {
	switch v := v.(type) {
	case float64:
		return value(tftypes.Number, v)
	case int:
		return value(tftypes.Number, v)
	case nil:
		return tftypes.NewValue(tftypes.String, nil)
	}
	return value(tftypes.String, v)
}

// ownershipModel has attributes whose names are the API names of others.
type ownershipModel struct {
	First  types.String `tfsdk:"first" jsonname:"renamed"`
	Second types.String `tfsdk:"second" jsonname:"first"`
	Nested types.Object `tfsdk:"nested"`
}

// TestBehavior_ReadUsesOwnProperties checks that a property is only read into
// the attribute it belongs to, also when the response lacks the property of
// another attribute with that name, and that values which only requests have
// survive a read. Both hold at the top level and in nested objects.
func TestBehavior_ReadUsesOwnProperties(t *testing.T) {
	wireNames["ownershipModel"] = map[string]string{
		"nested.first": "renamed", "nested.second": "first",
		"nested.secret": "hidden", "nested.secret#request": "true",
	}
	t.Cleanup(func() { delete(wireNames, "ownershipModel") })
	nested := func(first, second, secret string) types.Object {
		text := types.StringType
		return types.ObjectValueMust(
			map[string]attr.Type{"first": text, "second": text, "secret": text},
			map[string]attr.Value{"first": types.StringValue(first), "second": types.StringValue(second), "secret": types.StringValue(secret)})
	}
	state := ownershipModel{First: types.StringValue("a"), Second: types.StringValue("b"), Nested: nested("c", "d", "s")}
	err := readModel(&state, map[string]any{
		"first":  "new",
		"nested": map[string]any{"first": "new", "hidden": "masked", "secret": "masked"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := ownershipModel{First: types.StringValue("a"), Second: types.StringValue("new"), Nested: nested("c", "new", "s")}
	if !state.First.Equal(want.First) || !state.Second.Equal(want.Second) || !state.Nested.Equal(want.Nested) {
		t.Errorf("state = %+v, want %+v", state, want)
	}
}
