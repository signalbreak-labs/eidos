// Package provider: this file is copied into the provider generated from
// bodies.yaml by the tests in pkg/generator. It calls the provider the way
// Terraform does, through the plugin protocol, and answers its requests.
package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// reply is how the test server answers a request.
type reply struct {
	status      int
	body        string
	contentType string
}

// terraformClient is a configured provider and the server it sends its requests to.
type terraformClient struct {
	t      *testing.T
	server tfprotov6.ProviderServer
	schema *tfprotov6.GetProviderSchemaResponse
	// replies has the reply for "METHOD /path". Other requests fail.
	replies map[string]reply
	// requests has the requests so far, as "METHOD /path?query body".
	requests []string
}

func newTerraform(t *testing.T, replies map[string]reply) *terraformClient {
	t.Helper()
	tf := &terraformClient{t: t, replies: replies}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		tf.requests = append(tf.requests, strings.TrimSpace(r.Method+" "+r.URL.RequestURI()+" "+string(body)))
		answer, ok := tf.replies[r.Method+" "+r.URL.RequestURI()]
		if !ok {
			answer, ok = tf.replies[r.Method+" "+r.URL.Path]
		}
		if !ok {
			answer = reply{status: http.StatusTeapot}
		}
		if answer.contentType == "" {
			answer.contentType = "application/json"
		}
		w.Header().Set("Content-Type", answer.contentType)
		w.WriteHeader(answer.status)
		if _, err := io.WriteString(w, answer.body); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(srv.Close)
	server, err := providerserver.NewProtocol6WithError(New("test")())()
	if err != nil {
		t.Fatal(err)
	}
	tf.server = server
	tf.schema, err = server.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	tf.check(err, tf.schema.Diagnostics)
	resp, err := server.ConfigureProvider(context.Background(), &tfprotov6.ConfigureProviderRequest{
		Config: tf.config(tf.schema.Provider, map[string]any{"endpoint": srv.URL}),
	})
	if err != nil {
		t.Fatal(err)
	}
	tf.check(nil, resp.Diagnostics)
	return tf
}

// check fails the test if there are errors.
func (tf *terraformClient) check(err error, diags []*tfprotov6.Diagnostic) {
	tf.t.Helper()
	if err != nil {
		tf.t.Fatal(err)
	}
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			tf.t.Fatalf("%s: %s", d.Summary, d.Detail)
		}
	}
}

// config returns a configuration with the given arguments.
func (tf *terraformClient) config(schema *tfprotov6.Schema, arguments map[string]any) *tfprotov6.DynamicValue {
	tf.t.Helper()
	objectType, ok := schema.ValueType().(tftypes.Object)
	if !ok {
		tf.t.Fatal("the schema is not an object")
	}
	full := make(map[string]any)
	for name := range objectType.AttributeTypes {
		full[name] = arguments[name]
	}
	for name := range arguments {
		if _, ok := objectType.AttributeTypes[name]; !ok {
			tf.t.Fatalf("there is no argument %q in %v", name, objectType)
		}
	}
	encoded, err := json.Marshal(full)
	if err != nil {
		tf.t.Fatal(err)
	}
	value, err := tftypes.ValueFromJSON(encoded, objectType)
	if err != nil {
		tf.t.Fatal(err)
	}
	dynamic, err := tfprotov6.NewDynamicValue(objectType, value)
	if err != nil {
		tf.t.Fatal(err)
	}
	return &dynamic
}

// object returns a value of the schema's type as a map of Go values: string,
// bool, float64, []any and map[string]any. Null values are left out.
func (tf *terraformClient) object(value *tfprotov6.DynamicValue, valueType tftypes.Type) map[string]any {
	tf.t.Helper()
	if value == nil {
		return nil
	}
	decoded, err := value.Unmarshal(valueType)
	if err != nil {
		tf.t.Fatal(err)
	}
	object, _ := tf.plain(decoded).(map[string]any)
	return object
}

func (tf *terraformClient) plain(value tftypes.Value) any {
	tf.t.Helper()
	if value.IsNull() {
		return nil
	}
	if !value.IsKnown() {
		return "(unknown)"
	}
	var err error
	switch {
	case value.Type().Is(tftypes.String):
		var s string
		err = value.As(&s)
		return s
	case value.Type().Is(tftypes.Bool):
		var b bool
		err = value.As(&b)
		return b
	case value.Type().Is(tftypes.Object{}), value.Type().Is(tftypes.Map{}):
		var from map[string]tftypes.Value
		err = value.As(&from)
		to := make(map[string]any)
		for name, v := range from {
			if plain := tf.plain(v); plain != nil {
				to[name] = plain
			}
		}
		return to
	case value.Type().Is(tftypes.List{}), value.Type().Is(tftypes.Set{}), value.Type().Is(tftypes.Tuple{}):
		var from []tftypes.Value
		err = value.As(&from)
		to := make([]any, len(from))
		for i, v := range from {
			to[i] = tf.plain(v)
		}
		return to
	}
	if err != nil {
		tf.t.Fatal(err)
	}
	return strings.TrimSuffix(strings.TrimPrefix(value.String(), "tftypes.Number<\""), "\">")
}

// wantRequests fails the test unless the request log is as expected, and clears it.
func (tf *terraformClient) wantRequests(want ...string) {
	tf.t.Helper()
	if got, want := strings.Join(tf.requests, "\n"), strings.Join(want, "\n"); got != want {
		tf.t.Errorf("requests:\n%s\nwant:\n%s", got, want)
	}
	tf.requests = nil
}

// text renders diagnostics as "SEVERITY Summary: Detail" lines.
func text(diags []*tfprotov6.Diagnostic) string {
	lines := make([]string, 0, len(diags))
	for _, d := range diags {
		lines = append(lines, fmt.Sprintf("%s %s: %s", d.Severity, d.Summary, d.Detail))
	}
	return strings.Join(lines, "\n")
}

// equal fails the test unless got and want have the same JSON encoding.
func equal(t *testing.T, what string, got, want any) {
	t.Helper()
	gotJSON, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	wantJSON, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotJSON) != string(wantJSON) {
		t.Errorf("%s = %s, want %s", what, gotJSON, wantJSON)
	}
}

// openedEphemeral is an opened ephemeral resource.
type openedEphemeral struct {
	*tfprotov6.OpenEphemeralResourceResponse
	result map[string]any
}

// open validates a configuration and opens the ephemeral resource.
func (tf *terraformClient) open(name string, arguments map[string]any) openedEphemeral {
	tf.t.Helper()
	schema := tf.schema.EphemeralResourceSchemas[name]
	if schema == nil {
		tf.t.Fatalf("there is no ephemeral resource %s", name)
	}
	config := tf.config(schema, arguments)
	valid, err := tf.server.ValidateEphemeralResourceConfig(context.Background(), &tfprotov6.ValidateEphemeralResourceConfigRequest{TypeName: name, Config: config})
	if err != nil {
		tf.t.Fatal(err)
	}
	tf.check(nil, valid.Diagnostics)
	resp, err := tf.server.OpenEphemeralResource(context.Background(), &tfprotov6.OpenEphemeralResourceRequest{TypeName: name, Config: config})
	if err != nil {
		tf.t.Fatal(err)
	}
	opened := openedEphemeral{resp, tf.object(resp.Result, schema.ValueType())}
	// Terraform rejects a result that changes a configured value.
	if len(resp.Diagnostics) == 0 {
		for argument, value := range tf.object(config, schema.ValueType()) {
			equal(tf.t, name+" result "+argument, opened.result[argument], value)
		}
	}
	return opened
}

func (tf *terraformClient) renew(name string, private []byte) *tfprotov6.RenewEphemeralResourceResponse {
	tf.t.Helper()
	resp, err := tf.server.RenewEphemeralResource(context.Background(), &tfprotov6.RenewEphemeralResourceRequest{TypeName: name, Private: private})
	if err != nil {
		tf.t.Fatal(err)
	}
	return resp
}

func (tf *terraformClient) close(name string, private []byte) []*tfprotov6.Diagnostic {
	tf.t.Helper()
	resp, err := tf.server.CloseEphemeralResource(context.Background(), &tfprotov6.CloseEphemeralResourceRequest{TypeName: name, Private: private})
	if err != nil {
		tf.t.Fatal(err)
	}
	return resp.Diagnostics
}

// wantIn fails the test unless at is in about d.
func wantIn(t *testing.T, what string, at time.Time, d time.Duration) {
	t.Helper()
	if diff := time.Until(at) - d; diff < -time.Minute || diff > time.Second {
		t.Errorf("%s is %s (in %s), want it in %s", what, at, time.Until(at), d)
	}
}

func TestBehavior_EphemeralUsesConfiguredValues(t *testing.T) {
	const name = "bodies_create_credentials"
	for _, role := range []string{"admin", "12345", "true", `a/b "c"`} {
		tf := newTerraform(t, map[string]reply{
			"POST /roles/" + role + "/credentials":         {status: 201, body: `{"accessKey": "AK", "expires_in": 3600}`},
			"POST /roles/" + role + "/credentials/renew":   {status: 204},
			"DELETE /roles/" + role + "/credentials/close": {status: 200},
		})
		opened := tf.open(name, map[string]any{"role": role})
		tf.check(nil, opened.Diagnostics)
		equal(t, "result", opened.result, map[string]any{"role": role, "access_key": "AK", "expires_in": "3600"})
		wantIn(t, "the renewal", opened.RenewAt, 55*time.Minute)

		renewed := tf.renew(name, opened.Private)
		tf.check(nil, renewed.Diagnostics)
		wantIn(t, "the second renewal", renewed.RenewAt, 55*time.Minute)
		tf.check(nil, tf.close(name, opened.Private))
		path, query := "/roles/"+url.PathEscape(role)+"/credentials", "?role="+url.QueryEscape(role)
		tf.wantRequests("POST "+path, "POST "+path+"/renew"+query, "DELETE "+path+"/close")
	}
}

func TestBehavior_EphemeralUsesValuesOfTheResponse(t *testing.T) {
	const name = "bodies_create_lease"
	const lease = `{"leaseId": "l/1", "role": "ADMIN", "ttl": %d, "secret": "s3cr3t"}`
	tf := newTerraform(t, map[string]reply{
		"POST /leases":          {status: 201, body: fmt.Sprintf(lease, 120)},
		"POST /leases/renew":    {status: 200, body: fmt.Sprintf(lease, 7200)},
		"DELETE /leases/revoke": {status: 202, body: "accepted", contentType: "text/plain"},
	})
	opened := tf.open(name, map[string]any{"role": "admin", "ttl": 9000, "tags": []string{"a", "b"}})
	tf.check(nil, opened.Diagnostics)
	equal(t, "result", opened.result, map[string]any{
		"lease_id": "l/1", "role": "admin", "secret": "s3cr3t", "ttl": "9000", "tags": []string{"a", "b"},
	})
	// The API granted less time than the configuration asks for.
	wantIn(t, "the renewal", opened.RenewAt, time.Minute)
	renewed := tf.renew(name, opened.Private)
	tf.check(nil, renewed.Diagnostics)
	wantIn(t, "the second renewal", renewed.RenewAt, 115*time.Minute)
	tf.check(nil, tf.close(name, opened.Private))
	tf.wantRequests(
		`POST /leases {"role":"admin","tags":["a","b"],"ttl":9000}`,
		`POST /leases/renew {"leaseId":"l/1","tags":["a","b"]}`,
		`DELETE /leases/revoke?lease_id=l%2F1&tags=a%2Cb`,
	)

	// Optional values are left out. What is gone does not have to be closed.
	tf.replies["DELETE /leases/revoke"] = reply{status: 404}
	opened = tf.open(name, map[string]any{"role": "admin"})
	tf.check(nil, opened.Diagnostics)
	tf.check(nil, tf.close(name, opened.Private))
	tf.wantRequests(`POST /leases {"role":"admin"}`, `DELETE /leases/revoke?lease_id=l%2F1`)

	// Nothing is closed without knowing what.
	tf.replies["POST /leases"] = reply{status: 200, body: `{"ttl": 1}`}
	opened = tf.open(name, map[string]any{"role": "admin", "ttl": 9000})
	if !opened.RenewAt.IsZero() || !strings.Contains(text(opened.Diagnostics), "WARNING Ephemeral Resource Will Not Be Renewed") {
		t.Errorf("after a TTL of one second: renewal at %s, %s", opened.RenewAt, text(opened.Diagnostics))
	}
	if got := text(tf.close(name, opened.Private)); !strings.Contains(got, "the API did not return its lease_id") {
		t.Errorf("closing without an ID: %s", got)
	}
	if got := text(tf.close(name, nil)); !strings.Contains(got, "the provider has no data about it") {
		t.Errorf("closing without private data: %s", got)
	}
	tf.wantRequests(`POST /leases {"role":"admin","ttl":9000}`)

	// Without a TTL in the response, the one in the configuration says nothing.
	tf.replies["POST /leases"] = reply{status: 200, body: `{"leaseId": "l1"}`}
	if opened = tf.open(name, map[string]any{"role": "admin", "ttl": 9000}); !opened.RenewAt.IsZero() {
		t.Errorf("renewal at %s without a TTL in the response", opened.RenewAt)
	}

	// The API needs the role although it returns one.
	resp, err := tf.server.ValidateEphemeralResourceConfig(context.Background(), &tfprotov6.ValidateEphemeralResourceConfigRequest{
		TypeName: name, Config: tf.config(tf.schema.EphemeralResourceSchemas[name], nil),
	})
	if err != nil || !strings.Contains(text(resp.Diagnostics), "Must set a configuration value for the role attribute") {
		t.Errorf("validation without a role: %v, %v", err, text(resp.Diagnostics))
	}
}

func TestBehavior_EphemeralWithoutUsableClose(t *testing.T) {
	const name = "bodies_create_ticket"
	tf := newTerraform(t, map[string]reply{
		"POST /tickets":       {status: 200, body: `{"number": 7}`},
		"POST /tickets/renew": {status: 204},
	})
	opened := tf.open(name, nil)
	tf.check(nil, opened.Diagnostics)
	equal(t, "result", opened.result, map[string]any{"number": "7"})
	tf.check(nil, tf.renew(name, opened.Private).Diagnostics)
	tf.check(nil, tf.close(name, opened.Private))
	tf.wantRequests("POST /tickets", "POST /tickets/renew")
}

func TestBehavior_EphemeralWholeResponses(t *testing.T) {
	for _, test := range []struct {
		name  string
		reply reply
		want  any
	}{
		{"create_session", reply{200, `"sess-abc123"`, ""}, "sess-abc123"},
		{"create_session", reply{200, "", ""}, "ERROR Error opening ephemeral resource bodies_create_session: Could not decode response body: the response is empty"},
		{"create_session", reply{200, "null", ""}, "ERROR Error opening ephemeral resource bodies_create_session: Could not decode response body: the response is null"},
		{"create_plain_token", reply{200, "tok-1.2", "text/plain; charset=utf-8"}, "tok-1.2"},
		{"create_plain_token", reply{200, "12345", "text/plain"}, "12345"},
		{"create_plain_token", reply{200, `"quoted"`, "text/plain"}, "quoted"},
		{"create_backup_tokens", reply{200, `["a", "b"]`, ""}, []string{"a", "b"}},
		{"create_credentials", reply{201, "", ""}, "ERROR Error opening ephemeral resource bodies_create_credentials: Could not decode response body: the response is empty"},
		{"create_credentials", reply{201, "null", ""}, "ERROR Error opening ephemeral resource bodies_create_credentials: Could not decode response body: the response is null instead of an object"},
	} {
		path := "POST /" + strings.ReplaceAll(strings.TrimPrefix(test.name, "create_"), "_", "-")
		var arguments map[string]any
		if test.name == "create_credentials" {
			path, arguments = "POST /roles/r/credentials", map[string]any{"role": "r"}
		}
		tf := newTerraform(t, map[string]reply{path: test.reply})
		opened := tf.open("bodies_"+test.name, arguments)
		got := opened.result["result"]
		if len(opened.Diagnostics) > 0 {
			got = text(opened.Diagnostics)
		}
		equal(t, fmt.Sprintf("%s of %q", test.name, test.reply.body), got, test.want)
		for _, attribute := range tf.schema.EphemeralResourceSchemas["bodies_"+test.name].Block.Attributes {
			if attribute.Name == "result" && !attribute.Sensitive {
				t.Errorf("the result of %s is not sensitive", test.name)
			}
		}
	}
}

const settings = `{"nested": {"label": "L", "blob": {"a": [1, "x"]}, "deeper": {"anyList": [true, {"b": null}]}}, "rules": [{"name": "n", "value": {"c": 1}}]}`

var settingsAttributes = map[string]any{
	"nested": map[string]any{
		"label":  "L",
		"blob":   map[string]any{"a": []any{"1", "x"}},
		"deeper": map[string]any{"any_list": []any{true, map[string]any{}}},
	},
	"rules": []any{map[string]any{"name": "n", "value": map[string]any{"c": "1"}}},
}

func TestBehavior_EphemeralFreeFormValues(t *testing.T) {
	tf := newTerraform(t, map[string]reply{"POST /settings/session": {status: 200, body: settings}})
	opened := tf.open("bodies_create_settings_session", nil)
	tf.check(nil, opened.Diagnostics)
	equal(t, "settings", opened.result, settingsAttributes)
}

// blocks returns the blocks that TestGeneratedModule_Bodies adds to a
// construct of each kind.
func blocks() map[string]any {
	block := func(name string) map[string]any { return map[string]any{"key_name": name} }
	return map[string]any{
		"single_block": block("one"),
		"list_block":   []any{block("two"), block("three")},
		"set_block":    []any{block("four")},
	}
}

func TestBehavior_Blocks(t *testing.T) {
	tf := newTerraform(t, map[string]reply{
		"POST /orgs/acme/access-tokens":    {status: 200, body: `{"value": "v"}`},
		"POST /teams/7/widgets/w1/restart": {status: 202},
		"GET /teams/7/widgets":             {status: 200, body: `{"widgets": []}`},
	})
	const body = `"list_block":[{"keyName":"two"},{"keyName":"three"}],"set_block":[{"keyName":"four"}],"single_block":{"keyName":"one"}}`
	with := func(arguments map[string]any) map[string]any {
		all := blocks()
		maps.Copy(all, arguments)
		return all
	}

	tf.check(nil, tf.open("bodies_create_org_token", with(map[string]any{"name": "acme"})).Diagnostics)
	tf.wantRequests("POST /orgs/acme/access-tokens {" + body)
	equal(t, "action", tf.invoke("bodies_restart_widget", with(map[string]any{"team_id": 7, "widget_id": "w1"})), "")
	tf.wantRequests("POST /teams/7/widgets/w1/restart {" + body)
	if results := tf.list("bodies_widget", 0, false, with(map[string]any{"team_id": 7})); len(results) > 0 {
		t.Errorf("list: %v", results)
	}
	tf.wantRequests("GET /teams/7/widgets")
	equal(t, "data source", tf.read("bodies_list_widgets", with(map[string]any{"team_id": 7})),
		with(map[string]any{"team_id": "7", "items": []any{}}))
}

func TestBehavior_BodiesOnlyHaveBodyFields(t *testing.T) {
	tf := newTerraform(t, map[string]reply{
		"POST /orgs/acme/access-tokens": {status: 200, body: `{"value": "v"}`},
	})
	opened := tf.open("bodies_create_org_token", map[string]any{
		"name": "acme", "body_name": "ci", "level": 3, "body_level": "high", "note": "n",
	})
	tf.check(nil, opened.Diagnostics)
	tf.wantRequests(`POST /orgs/acme/access-tokens?level=3 {"level":"high","name":"ci","note":"n"}`)
}

// list returns the results of a list resource.
func (tf *terraformClient) list(name string, limit int64, includeResource bool, arguments map[string]any) []tfprotov6.ListResourceResult {
	tf.t.Helper()
	schema := tf.schema.ListResourceSchemas[name]
	if schema == nil {
		tf.t.Fatalf("there is no list resource %s", name)
	}
	server, ok := tf.server.(tfprotov6.ProviderServerWithListResource)
	if !ok {
		tf.t.Fatal("the provider has no list resources")
	}
	stream, err := server.ListResource(context.Background(), &tfprotov6.ListResourceRequest{
		TypeName: name, Config: tf.config(schema, arguments), Limit: limit, IncludeResource: includeResource,
	})
	if err != nil {
		tf.t.Fatal(err)
	}
	var results []tfprotov6.ListResourceResult
	for result := range stream.Results {
		results = append(results, result)
	}
	return results
}

// describe renders list results for comparisons.
func (tf *terraformClient) describe(name string, results []tfprotov6.ListResourceResult) []string {
	tf.t.Helper()
	identities, err := tf.server.GetResourceIdentitySchemas(context.Background(), &tfprotov6.GetResourceIdentitySchemasRequest{})
	if err != nil {
		tf.t.Fatal(err)
	}
	var out []string
	for _, result := range results {
		if len(result.Diagnostics) > 0 {
			out = append(out, text(result.Diagnostics))
			continue
		}
		line := []any{result.DisplayName, tf.object(result.Identity.IdentityData, identities.IdentitySchemas[name].ValueType())}
		if resource := tf.object(result.Resource, tf.schema.ResourceSchemas[name].ValueType()); len(resource) > 0 {
			line = append(line, resource)
		}
		encoded, err := json.Marshal(line)
		if err != nil {
			tf.t.Fatal(err)
		}
		out = append(out, string(encoded))
	}
	return out
}

func TestBehavior_ListResource(t *testing.T) {
	const name = "bodies_widget"
	tf := newTerraform(t, map[string]reply{
		"GET /teams/7/widgets": {status: 200, body: `{"next_cursor": "c2", "widgets": [
			{"id": "w1", "displayName": "One", "team": {"ownerName": "o"}, "ports": [80]}, {"id": 2}]}`},
		"GET /teams/7/widgets?cursor=c2": {status: 200, body: `{"next_cursor": "c3", "widgets": [
			{"displayName": "no ID"}, "w5", {"id": "w6", "displayName": 6}]}`},
		"GET /teams/7/widgets?cursor=c3": {status: 403, body: "denied"},
	})
	arguments := map[string]any{"team_id": 7}

	// Limit 1 takes one page, and none of the results after the first.
	equal(t, "one widget", tf.describe(name, tf.list(name, 1, false, arguments)), []string{
		`["One",{"id":"w1","team_id":"7"}]`,
	})
	tf.wantRequests("GET /teams/7/widgets")
	equal(t, "two widgets", tf.describe(name, tf.list(name, 2, true, arguments)), []string{
		`["One",{"id":"w1","team_id":"7"},{"display_name":"One","id":"w1","ports":["80"],"team":{"owner_name":"o"},"team_id":"7"}]`,
		// The resource's ID is a string.
		"WARNING Error listing bodies_widget: Could not convert the list item \"2\" to the resource: attribute \"id\": expected JSON string, got json.Number\n" +
			tf.incompleteResult(),
	})
	tf.wantRequests("GET /teams/7/widgets")

	// Without a limit, an error ends the list but the results before it count.
	got := tf.describe(name, tf.list(name, 0, false, arguments))
	if len(got) != 6 || !strings.Contains(got[5], "ERROR Error listing bodies_widget: Could not read list response: API error status=403 body=denied") {
		t.Fatalf("all widgets = %q", got)
	}
	equal(t, "all widgets", got[:5], []string{
		`["One",{"id":"w1","team_id":"7"}]`,
		`["2",{"id":"2","team_id":"7"}]`,
		`ERROR Error listing bodies_widget: Could not identify a list item: it has no value for the identity attribute "id".`,
		`ERROR Error listing bodies_widget: A list item is not an object.`,
		`["w6",{"id":"w6","team_id":"7"}]`,
	})
	tf.wantRequests("GET /teams/7/widgets", "GET /teams/7/widgets?cursor=c2", "GET /teams/7/widgets?cursor=c3")

	// Stopping early does, too.
	for range tf.stream(name, arguments) {
		break
	}
	tf.wantRequests("GET /teams/7/widgets")
}

// incompleteResult is the warning of the framework about a missing resource.
func (tf *terraformClient) incompleteResult() string {
	return "WARNING Incomplete List Result: When listing resources, an implementation issue was found. This is always a problem with the provider. " +
		"Please report this to the provider developers.\n\nThe \"IncludeResource\" field in the ListRequest is true, but the \"Resource\" field in the ListResult is nil.\n\n"
}

func (tf *terraformClient) stream(name string, arguments map[string]any) iter.Seq[tfprotov6.ListResourceResult] {
	tf.t.Helper()
	stream, err := tf.server.(tfprotov6.ProviderServerWithListResource).ListResource(context.Background(), &tfprotov6.ListResourceRequest{
		TypeName: name, Config: tf.config(tf.schema.ListResourceSchemas[name], arguments),
	})
	if err != nil {
		tf.t.Fatal(err)
	}
	return stream.Results
}

func TestBehavior_ListResourceOfRenamedParent(t *testing.T) {
	const name = "bodies_member"
	tf := newTerraform(t, map[string]reply{
		"GET /projects/p1/members":    {status: 200, body: `[{"id": "m1", "user_id": "u1", "level": 3}]`},
		"GET /projects/p1/members/u1": {status: 200, body: `{"id": "m1", "user_id": "u1", "level": 3}`},
	})
	results := tf.list(name, 0, true, map[string]any{"id": "p1"})
	equal(t, "members", tf.describe(name, results), []string{
		`["u1",{"id":"p1","user_id":"u1"},{"id":"m1","level":"3","project_id":"p1","user_id":"u1"}]`,
	})
	// Reading the listed resource gives it the same identity.
	read, err := tf.server.ReadResource(context.Background(), &tfprotov6.ReadResourceRequest{
		TypeName: name, CurrentState: results[0].Resource, CurrentIdentity: results[0].Identity,
	})
	if err != nil {
		t.Fatal(err)
	}
	tf.check(nil, read.Diagnostics)
	equal(t, "the read member", tf.describe(name, []tfprotov6.ListResourceResult{{
		DisplayName: "u1", Identity: read.NewIdentity, Resource: read.NewState,
	}}), tf.describe(name, results))
}

func TestBehavior_NoListResourceWithoutManagedResource(t *testing.T) {
	tf := newTerraform(t, nil)
	if len(tf.schema.ListResourceSchemas) != 2 {
		t.Errorf("list resources: %v", tf.schema.ListResourceSchemas)
	}
}

// invoke invokes an action and returns its diagnostics.
func (tf *terraformClient) invoke(name string, arguments map[string]any) string {
	tf.t.Helper()
	server, ok := tf.server.(tfprotov6.ProviderServerWithActions)
	if !ok {
		tf.t.Fatal("the provider has no actions")
	}
	schema := tf.schema.ActionSchemas[name]
	if schema == nil {
		tf.t.Fatalf("there is no action %s", name)
	}
	stream, err := server.InvokeAction(context.Background(), &tfprotov6.InvokeActionRequest{
		ActionType: name, Config: tf.config(schema.Schema, arguments),
	})
	if err != nil {
		tf.t.Fatal(err)
	}
	for event := range stream.Events {
		if completed, ok := event.Type.(tfprotov6.CompletedInvokeActionEventType); ok {
			return text(completed.Diagnostics)
		}
	}
	tf.t.Fatal("the action did not complete")
	return ""
}

func TestBehavior_Actions(t *testing.T) {
	const request = "POST /teams/7/widgets/w1/restart"
	tf := newTerraform(t, map[string]reply{"POST /teams/7/notify": {status: 204}})
	for _, test := range []struct {
		reply reply
		want  string
	}{
		{reply{202, "", ""}, ""},
		{reply{200, "restarting", "text/plain"}, ""},
		{reply{204, "", ""}, ""},
		{reply{409, `{"by": "bob"}`, ""}, `ERROR Error invoking bodies_restart_widget: The widget is busy: API error status=409 body={"by": "bob"}`},
		{reply{400, "no", ""}, `ERROR Error invoking bodies_restart_widget: API error status=400 body=no`},
	} {
		tf.replies[request] = test.reply
		equal(t, fmt.Sprintf("status %d", test.reply.status), tf.invoke("bodies_restart_widget", map[string]any{
			"team_id": 7, "widget_id": "w1", "restart_mode": "soft",
		}), test.want)
		tf.wantRequests(request + ` {"restartMode":"soft"}`)
	}
	equal(t, "notify", tf.invoke("bodies_notify_team", map[string]any{"team_id": 7, "body": []string{"a", "b"}}), "")
	tf.wantRequests(`POST /teams/7/notify ["a","b"]`)
}

// read reads a data source and returns its attributes or diagnostics.
func (tf *terraformClient) read(name string, arguments map[string]any) any {
	tf.t.Helper()
	schema := tf.schema.DataSourceSchemas[name]
	if schema == nil {
		tf.t.Fatalf("there is no data source %s", name)
	}
	resp, err := tf.server.ReadDataSource(context.Background(), &tfprotov6.ReadDataSourceRequest{
		TypeName: name, Config: tf.config(schema, arguments),
	})
	if err != nil {
		tf.t.Fatal(err)
	}
	if len(resp.Diagnostics) > 0 {
		return text(resp.Diagnostics)
	}
	return tf.object(resp.State, schema.ValueType())
}

func TestBehavior_DataSources(t *testing.T) {
	tf := newTerraform(t, nil)
	const reportError = "ERROR Error reading bodies_get_report: "
	for _, test := range []struct {
		request, name string
		arguments     map[string]any
		reply         reply
		want          any
	}{
		{"GET /reports/r1", "get_report", map[string]any{"report_id": "r1"}, reply{200, `{"title": "T"}`, ""}, map[string]any{"report_id": "r1", "title": "T"}},
		{"GET /reports/r1", "get_report", map[string]any{"report_id": "r1"}, reply{200, "", ""}, reportError + "Could not decode response body: the response is empty"},
		{"GET /reports/r1", "get_report", map[string]any{"report_id": "r1"}, reply{204, "", ""}, reportError + "Could not decode response body: the response is empty"},
		{"GET /reports/r1", "get_report", map[string]any{"report_id": "r1"}, reply{200, "null", ""}, reportError + "Could not decode response body: the response is null instead of an object"},
		{"GET /reports/r1", "get_report", map[string]any{"report_id": "r1"}, reply{404, "", ""}, reportError + "The requested resource was not found."},
		{"GET /versions/v1", "get_version", map[string]any{"version_id": "v1"}, reply{200, `"1.2.3"`, ""}, map[string]any{"version_id": "v1", "result": "1.2.3"}},
		{"GET /quota", "get_quota", nil, reply{200, `{"cpu": 4}`, ""}, map[string]any{"result": map[string]any{"cpu": "4"}}},
		{"GET /settings", "get_settings", nil, reply{200, settings, ""}, settingsAttributes},
		{"", "get_status", nil, reply{}, "ERROR Generated provider scaffold: Read is not wired to a remote API endpoint."},
	} {
		tf.replies = map[string]reply{test.request: test.reply}
		equal(t, fmt.Sprintf("%s of %d %q", test.name, test.reply.status, test.reply.body), tf.read("bodies_"+test.name, test.arguments), test.want)
		if test.request != "" {
			tf.wantRequests(test.request)
		}
	}
}

func TestBehavior_FunctionDoesNotCallTheAPI(t *testing.T) {
	tf := newTerraform(t, nil)
	argument, err := tfprotov6.NewDynamicValue(tftypes.String, tftypes.NewValue(tftypes.String, "x"))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := tf.server.CallFunction(context.Background(), &tfprotov6.CallFunctionRequest{
		Name: "lookup_values", Arguments: []*tfprotov6.DynamicValue{&argument},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Error == nil || !strings.Contains(resp.Error.Text, "Run is not wired to a remote API endpoint. Terraform requires functions to be pure") {
		t.Errorf("error = %v", resp.Error)
	}
	tf.wantRequests()
}
