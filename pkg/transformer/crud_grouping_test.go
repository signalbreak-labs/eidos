package transformer

import (
	"fmt"
	"strings"
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/diagnostics"
)

// pathOperations builds an operation map from "METHOD /path" strings. Every
// operation accepts and returns an object with a name.
func pathOperations(operations ...string) map[string]map[HTTPMethod]Operation {
	out := map[string]map[HTTPMethod]Operation{}
	for _, operation := range operations {
		method, path, _ := strings.Cut(operation, " ")
		if out[path] == nil {
			out[path] = map[HTTPMethod]Operation{}
		}
		object := &SchemaSpec{Type: "object", Properties: map[string]SchemaSpec{"name": {Type: "string"}}}
		out[path][HTTPMethod(method)] = Operation{
			Method: HTTPMethod(method), Path: path, RequestBody: true, RequestSchema: object, ResponseSchema: object,
		}
	}
	return out
}

// describeResources renders the complete groups as
// "name: create | read | update | delete".
func describeResources(groups []ResourceCRUD) string {
	var out []string
	for _, g := range groups {
		if !g.Complete() {
			continue
		}
		steps := make([]string, 0, 4)
		for _, op := range []*Operation{g.Create, g.Read, g.Update, g.Delete} {
			if op == nil {
				steps = append(steps, "-")
			} else {
				steps = append(steps, fmt.Sprintf("%s %s", op.Method, op.Path))
			}
		}
		out = append(out, g.Name+": "+strings.Join(steps, " | "))
	}
	return strings.Join(out, "\n")
}

func TestInferResourceCRUD_Grouping(t *testing.T) {
	for name, tt := range map[string]struct {
		operations []string
		want       string
		infos      int
	}{
		"a deeper path does not replace the instance path": {
			operations: []string{"POST /files", "GET /files/{id}", "DELETE /files/{id}", "GET /files/{id}/{version}"},
			want:       "file: POST /files | GET /files/{id} | - | DELETE /files/{id}",
		},
		"the deeper path is used when only it is complete": {
			operations: []string{"POST /packages", "GET /packages/{name}", "GET /packages/{name}/{version}", "DELETE /packages/{name}/{version}"},
			want:       "package: POST /packages | GET /packages/{name}/{version} | - | DELETE /packages/{name}/{version}",
			infos:      1,
		},
		"parameter names do not matter": {
			operations: []string{"POST /users/{id}/keys", "GET /users/{userId}/keys/{keyId}", "DELETE /users/{user}/keys/{key}"},
			want:       "key: POST /users/{id}/keys | GET /users/{userId}/keys/{keyId} | - | DELETE /users/{user}/keys/{key}",
		},
		"response formats do not matter": {
			operations: []string{
				"POST /Calls.json", "GET /Calls/{Sid}.json", "POST /Calls/{Sid}.json", "DELETE /Calls/{Sid}.json",
				"POST /notes.{format}", "GET /notes/{id}.{format}", "PUT /notes/{id}.{format}", "DELETE /notes/{id}.{format}",
			},
			want: "call: POST /Calls.json | GET /Calls/{Sid}.json | POST /Calls/{Sid}.json | DELETE /Calls/{Sid}.json\n" +
				"note: POST /notes.{format} | GET /notes/{id}.{format} | PUT /notes/{id}.{format} | DELETE /notes/{id}.{format}",
		},
		"a custom method is not an instance": {
			operations: []string{"POST /jobs", "GET /jobs/{id}", "DELETE /jobs/{id}", "POST /jobs/{id}:cancel", "GET /jobs/{id}:cancel", "DELETE /jobs/{id}:cancel"},
			want:       "job: POST /jobs | GET /jobs/{id} | - | DELETE /jobs/{id}",
		},
		"of several writes PUT wins, then PATCH, then POST": {
			operations: []string{
				"POST /a", "GET /a/{id}", "DELETE /a/{id}", "POST /a/{id}", "PATCH /a/{id}", "PUT /a/{id}",
				"POST /b", "GET /b/{id}", "DELETE /b/{id}", "POST /b/{id}", "PATCH /b/{id}",
				"POST /c", "GET /c/{id}", "DELETE /c/{id}", "POST /c/{id}",
			},
			want: "a: POST /a | GET /a/{id} | PUT /a/{id} | DELETE /a/{id}\n" +
				"b: POST /b | GET /b/{id} | PATCH /b/{id} | DELETE /b/{id}\n" +
				"c: POST /c | GET /c/{id} | POST /c/{id} | DELETE /c/{id}",
		},
		"one object per parent": {
			operations: []string{"PUT /buckets/{bucket}/policy", "GET /buckets/{bucket}/policy", "DELETE /buckets/{bucket}/policy"},
			want:       "policy: PUT /buckets/{bucket}/policy | GET /buckets/{bucket}/policy | PUT /buckets/{bucket}/policy | DELETE /buckets/{bucket}/policy",
		},
		"names that only differ in their spelling are kept apart": {
			operations: []string{
				"POST /alert-policies", "GET /alert-policies/{id}", "DELETE /alert-policies/{id}",
				"POST /v2/alertPolicies", "GET /v2/alertPolicies/{id}", "DELETE /v2/alertPolicies/{id}",
			},
			want: "alert_policy: POST /alert-policies | GET /alert-policies/{id} | - | DELETE /alert-policies/{id}\n" +
				"v2_alert_policy: POST /v2/alertPolicies | GET /v2/alertPolicies/{id} | - | DELETE /v2/alertPolicies/{id}",
			infos: 1,
		},
		"an incomplete group does not take the name of a resource": {
			operations: []string{
				"POST /a/pets", "GET /a/pets", "GET /a/pets/{id}", "PUT /a/pets/{id}",
				"POST /b/pets", "GET /b/pets/{id}", "DELETE /b/pets/{id}",
			},
			want: "pet: POST /b/pets | GET /b/pets/{id} | - | DELETE /b/pets/{id}",
		},
	} {
		t.Run(name, func(t *testing.T) {
			var diags diagnostics.Diagnostics
			got := describeResources(InferResourceCRUDWithDiagnostics(pathOperations(tt.operations...), true, &diags))
			if got != tt.want {
				t.Errorf("resources:\n%s\nwant:\n%s", got, tt.want)
			}
			if len(diags) != tt.infos {
				t.Errorf("%d diagnostics, want %d: %v", len(diags), tt.infos, diags)
			}
		})
	}
}

func TestInferResourceCRUD_WhatIsNotAResource(t *testing.T) {
	collection := pathOperations("PUT /tags", "GET /tags", "DELETE /tags")
	get := collection["/tags"][MethodGet]
	get.ResponseSchema = &SchemaSpec{Type: "array", Items: get.ResponseSchema}
	collection["/tags"][MethodGet] = get
	if got := describeResources(InferResourceCRUDWithDiagnostics(collection, true, nil)); got != "" {
		t.Errorf("a list became a resource: %s", got)
	}

	// A POST that accepts nothing of the object is an action on it.
	action := pathOperations("POST /servers", "GET /servers/{id}", "DELETE /servers/{id}", "POST /servers/{id}")
	post := action["/servers/{id}"][MethodPost]
	post.RequestSchema = &SchemaSpec{Type: "object", Properties: map[string]SchemaSpec{"command": {Type: "string"}}}
	action["/servers/{id}"][MethodPost] = post
	want := "server: POST /servers | GET /servers/{id} | - | DELETE /servers/{id}"
	if got := describeResources(InferResourceCRUDWithDiagnostics(action, true, nil)); got != want {
		t.Errorf("got %s, want %s", got, want)
	}

	if got := describeResources(InferResourceCRUDWithDiagnostics(pathOperations("PUT /a/b", "GET /a/b", "DELETE /a/b"), false, nil)); got != "" {
		t.Errorf("use_put_as_create: false still inferred %s", got)
	}
}
