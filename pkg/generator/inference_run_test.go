package generator_test

import (
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/generator"
	"github.com/signalbreak-labs/eidos/pkg/pipeline"
)

// inferenceRunSpec covers resources whose operations are only connected
// through the parameters of their paths.
const inferenceRunSpec = `
openapi: 3.0.3
info: {title: mycloud, version: "1"}
servers: [{url: https://api.example.com}]
paths:
  /orgs/{org}/repos:
    parameters: [{$ref: '#/components/parameters/Tenant'}, {name: org, in: path, required: true, schema: {type: string}}]
    post:
      operationId: createRepo
      requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/Repo'}}}}
      responses: {"201": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Repo'}}}}}
  /orgs/{organization}/repos/{repoId}:
    parameters:
      - {$ref: '#/components/parameters/Tenant'}
      - {name: organization, in: path, required: true, schema: {type: string}}
      - {name: repoId, in: path, required: true, schema: {type: string}}
    get: {operationId: getRepo, responses: {"200": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Repo'}}}}}}
    post:
      operationId: modifyRepo
      requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/RepoChange'}}}}
      responses: {"200": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Repo'}}}}}
    delete: {operationId: deleteRepo, responses: {"204": {description: gone}}}
  /teams/{team}/members.json:
    parameters: [{name: team, in: path, required: true, schema: {type: integer}}]
    post:
      operationId: addMember
      requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/Member'}}}}
      responses: {"201": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Member'}}}}}
  /teams/{team}/members/{member}.json:
    parameters:
      - {name: team, in: path, required: true, schema: {type: integer}}
      - {name: member, in: path, required: true, schema: {type: string}}
    get: {operationId: getMember, responses: {"200": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Member'}}}}}}
    delete: {operationId: removeMember, responses: {"204": {description: gone}}}
  /buckets/{bucket}/policy:
    parameters: [{name: bucket, in: path, required: true, schema: {type: string}}]
    get: {operationId: getPolicy, responses: {"200": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Policy'}}}}}}
    put:
      operationId: putPolicy
      requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/Policy'}}}}
      responses: {"200": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Policy'}}}}}
    delete: {operationId: deletePolicy, responses: {"204": {description: gone}}}
  /pets:
    post:
      operationId: createPet
      requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/Pet'}}}}
      responses: {"201": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Pet'}}}}}
  /pets/{id}:
    parameters: [{name: id, in: path, required: true, schema: {type: string}}]
    get: {operationId: getPet, responses: {"200": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Pet'}}}}}}
    delete: {operationId: deletePet, responses: {"204": {description: gone}}}
components:
  parameters:
    Tenant: {name: X-Tenant, in: header, required: true, schema: {type: string}}
  schemas:
    Pet: {oneOf: [{$ref: '#/components/schemas/Cat'}, {$ref: '#/components/schemas/Dog'}], discriminator: {propertyName: petType, mapping: {cat: '#/components/schemas/Cat'}}}
    Cat: {type: object, required: [petType, name], properties: {petType: {type: string}, id: {type: string, readOnly: true}, name: {type: string}}}
    Dog: {type: object, required: [petType, name], properties: {petType: {type: string}, id: {type: string, readOnly: true}, name: {type: string}}}
    Repo: {type: object, required: [name], properties: {id: {type: string, readOnly: true}, name: {type: string}, private: {type: boolean}}}
    RepoChange: {type: object, properties: {private: {type: boolean}}}
    Member: {type: object, required: [name], properties: {name: {type: string}, team: {type: integer, readOnly: true}}}
    Policy: {type: object, properties: {id: {type: string, readOnly: true}, text: {type: string}}}
`

const inferenceRunTest = `package provider

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"MODULE/internal/client"
)

func TestInferredRequests(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		got = append(got, strings.TrimSpace(fmt.Sprintf("%s %s %s %s", req.Method, req.URL.Path, req.Header.Get("X-Tenant"), body)))
		if req.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if req.Method == http.MethodPost && !strings.HasSuffix(req.URL.Path, "/r1") {
			w.WriteHeader(http.StatusCreated)
		}
		switch {
		case strings.HasPrefix(req.URL.Path, "/orgs/"):
			_, _ = w.Write([]byte("{\"id\": \"r1\", \"name\": \"site\", \"private\": true}"))
		case strings.HasPrefix(req.URL.Path, "/teams/"):
			_, _ = w.Write([]byte("{\"name\": \"ann\", \"team\": 7}"))
		case strings.HasPrefix(req.URL.Path, "/pets"):
			_, _ = w.Write([]byte("{\"id\": \"d1\", \"name\": \"rex\", \"petType\": \"Dog\"}"))
		default:
			_, _ = w.Write([]byte("{\"id\": \"p1\", \"text\": \"deny\"}"))
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	c := client.New(client.WithBaseURL(srv.URL))
	check := func(step string, diags diag.Diagnostics, want ...string) {
		t.Helper()
		if diags.HasError() || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: sent %q, want %q (%v)", step, got, want, diags)
		}
		got = nil
	}

	repos := &RepoResource{client: c}
	repo := RepoResourceModel{Id: types.StringUnknown(), Organization: types.StringValue("acme"), XTenant: types.StringValue("t1"), Name: types.StringValue("site"), Private: types.BoolValue(true)}
	created := &resource.CreateResponse{}
	repos.createRemote(ctx, &repo, created)
	if created.Diagnostics.HasError() || len(got) != 1 || !strings.HasPrefix(got[0], "POST /orgs/acme/repos t1 {") ||
		!strings.Contains(got[0], "\"name\":\"site\",\"private\":true}") || strings.Contains(got[0], "\"acme\"") {
		t.Errorf("create repo: sent %q (%v)", got, created.Diagnostics)
	}
	got = nil
	if repo.Id.ValueString() != "r1" || repo.Organization.ValueString() != "acme" {
		t.Errorf("created %+v", repo)
	}
	read := &resource.ReadResponse{}
	repos.readRemote(ctx, &repo, read)
	check("read repo", read.Diagnostics, "GET /orgs/acme/repos/r1 t1")
	updated := &resource.UpdateResponse{}
	prior := repo
	repos.updateRemote(ctx, &repo, &prior, updated)
	if len(got) != 1 || !strings.HasPrefix(got[0], "POST /orgs/acme/repos/r1 t1 {") || strings.Contains(got[0], "\"acme\"") {
		t.Errorf("update repo: sent %q", got)
	}
	got = nil
	deleted := &resource.DeleteResponse{}
	repos.deleteRemote(ctx, &repo, deleted)
	check("delete repo", deleted.Diagnostics, "DELETE /orgs/acme/repos/r1 t1")

	members := &MemberResource{client: c}
	member := MemberResourceModel{Team: types.Int64Value(7), Name: types.StringValue("ann")}
	created = &resource.CreateResponse{}
	members.createRemote(ctx, &member, created)
	check("create member", created.Diagnostics, "POST /teams/7/members.json  {\"name\":\"ann\"}")
	read = &resource.ReadResponse{}
	members.readRemote(ctx, &member, read)
	check("read member", read.Diagnostics, "GET /teams/7/members/ann.json")

	policies := &PolicyResource{client: c}
	policy := PolicyResourceModel{Bucket: types.StringValue("b1"), Text: types.StringValue("deny")}
	created = &resource.CreateResponse{}
	policies.createRemote(ctx, &policy, created)
	check("create policy", created.Diagnostics, "PUT /buckets/b1/policy  {\"text\":\"deny\"}")
	deleted = &resource.DeleteResponse{}
	policies.deleteRemote(ctx, &policy, deleted)
	check("delete policy", deleted.Diagnostics, "DELETE /buckets/b1/policy")

	dog := DogResourceModel{Id: types.StringUnknown(), Name: types.StringValue("rex")}
	created = &resource.CreateResponse{}
	(&DogResource{client: c}).createRemote(ctx, &dog, created)
	check("create dog", created.Diagnostics, "POST /pets  {\"name\":\"rex\",\"petType\":\"Dog\"}")
	if dog.Id.ValueString() != "d1" {
		t.Errorf("created %+v", dog)
	}

	for name, r := range map[string]resource.Resource{"organization": repos, "team": members, "bucket": policies} {
		var resp resource.SchemaResponse
		r.Schema(ctx, resource.SchemaRequest{}, &resp)
		attr := resp.Schema.Attributes[name]
		if attr == nil || !attr.IsRequired() {
			t.Errorf("%s is not a required attribute: %v", name, attr)
		}
		var modifiers int
		switch a := attr.(type) {
		case schema.StringAttribute:
			modifiers = len(a.PlanModifiers)
		case schema.Int64Attribute:
			modifiers = len(a.PlanModifiers)
		}
		if modifiers == 0 {
			t.Errorf("a change of %s does not replace the resource", name)
		}
	}
}
`

func TestGeneratedInference(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping the generated-provider test in -short mode")
	}
	provider, _, diags, err := pipeline.BuildProviderIR([]byte(inferenceRunSpec), nil)
	if err != nil || diags.HasErrors() {
		t.Fatalf("BuildProviderIR() error = %v, diagnostics = %v", err, diags)
	}
	dir := t.TempDir()
	if _, err := generator.Run(provider, generator.Options{
		Mode: generator.ModeWrite, OutputDir: dir, CollectOptions: generator.DefaultCollectOptions(),
	}); err != nil {
		t.Fatal(err)
	}
	runGeneratedProviderTest(t, dir, "TestInferredRequests", inferenceRunTest)
}

// nestedWriteOnlyTest checks the schema in the same way as the framework's
// server, which rejects a write-only attribute inside a Computed object.
const nestedWriteOnlyTest = `package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
)

func TestNestedWriteOnlySchema(t *testing.T) {
	ctx := context.Background()
	var resp resource.SchemaResponse
	(&PetResource{}).Schema(ctx, resource.SchemaRequest{}, &resp)
	if diags := resp.Schema.ValidateImplementation(ctx); diags.HasError() {
		t.Fatal(diags)
	}
	owner, ok := resp.Schema.Attributes["owner"].(schema.SingleNestedAttribute)
	if !ok || owner.Attributes["password_wo"] == nil || !owner.Attributes["password_wo"].IsWriteOnly() {
		t.Errorf("owner.password_wo is not write-only: %+v", resp.Schema.Attributes["owner"])
	}
}
`

func TestGeneratedNestedWriteOnly(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping the generated-provider test in -short mode")
	}
	cfg, err := config.LoadBytes([]byte(`
provider: {name: acme, version: 0.1.0}
resource_overrides:
  - {schema: pet, write_only_attributes: [{name: password, path: owner.password, sensitive: true}]}
`))
	if err != nil {
		t.Fatal(err)
	}
	provider, _, diags, err := pipeline.BuildProviderIR([]byte(`
openapi: 3.0.3
info: {title: acme, version: "1"}
servers: [{url: https://api.example.com}]
paths:
  /pets:
    post:
      operationId: createPet
      requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/Pet'}}}}
      responses: {"201": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Pet'}}}}}
  /pets/{id}:
    parameters: [{name: id, in: path, required: true, schema: {type: string}}]
    get: {operationId: getPet, responses: {"200": {description: ok, content: {application/json: {schema: {$ref: '#/components/schemas/Pet'}}}}}}
    delete: {operationId: deletePet, responses: {"204": {description: gone}}}
components:
  schemas:
    Pet: {type: object, required: [name], properties: {id: {type: string, readOnly: true}, name: {type: string}, owner: {type: object, properties: {email: {type: string}, password: {type: string}}}}}
`), cfg)
	if err != nil || diags.HasErrors() {
		t.Fatalf("BuildProviderIR() error = %v, diagnostics = %v", err, diags)
	}
	dir := t.TempDir()
	if _, err := generator.Run(provider, generator.Options{
		Mode: generator.ModeWrite, OutputDir: dir, CollectOptions: generator.DefaultCollectOptions(),
	}); err != nil {
		t.Fatal(err)
	}
	runGeneratedProviderTest(t, dir, "TestNestedWriteOnlySchema", nestedWriteOnlyTest)
}
