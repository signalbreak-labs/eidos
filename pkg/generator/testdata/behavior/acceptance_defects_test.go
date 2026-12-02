package provider

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

// These tests are for the provider of acceptance.yaml.

// brokenServer is the generated provider with one operation that does not do
// what it should.
type brokenServer struct {
	tfprotov6.ProviderServer
	broken string
}

func (s brokenServer) ApplyResourceChange(ctx context.Context, req *tfprotov6.ApplyResourceChangeRequest) (*tfprotov6.ApplyResourceChangeResponse, error) {
	isNull := func(value *tfprotov6.DynamicValue) bool {
		null, err := value.IsNull()
		return err == nil && null
	}
	operation := "update"
	switch {
	case isNull(req.PriorState):
		operation = "create"
	case isNull(req.PlannedState):
		operation = "delete"
	}
	if operation == s.broken {
		// Pretend that it worked without sending a request.
		return &tfprotov6.ApplyResourceChangeResponse{NewState: req.PlannedState, Private: req.PlannedPrivate}, nil
	}
	return s.ProviderServer.ApplyResourceChange(ctx, req)
}

func (s brokenServer) ImportResourceState(ctx context.Context, req *tfprotov6.ImportResourceStateRequest) (*tfprotov6.ImportResourceStateResponse, error) {
	if s.broken == "import" {
		wrong := *req
		wrong.ID = "0" + req.ID
		req = &wrong
	}
	return s.ProviderServer.ImportResourceState(ctx, req)
}

func (s brokenServer) ReadResource(ctx context.Context, req *tfprotov6.ReadResourceRequest) (*tfprotov6.ReadResourceResponse, error) {
	if s.broken == "read" {
		return &tfprotov6.ReadResourceResponse{NewState: req.CurrentState, Private: req.Private}, nil
	}
	return s.ProviderServer.ReadResource(ctx, req)
}

// TestBehavior_AcceptanceTestsFindDefects checks that the acceptance tests fail
// for a provider that does not create, read, update, delete or import.
func TestBehavior_AcceptanceTestsFindDefects(t *testing.T) {
	for broken, names := range map[string][]string{
		"create": {"LabelResource", "CounterResource", "ShipResource"},
		"read":   {"LabelResource", "CounterResource", "DocumentResource"},
		"update": {"LabelResource", "CounterResource", "DocumentResource", "LimitResource"},
		"delete": {"LabelResource", "CounterResource", "ShipResource"},
		"import": {"LabelResource", "DocumentResource"},
	} {
		for _, name := range names {
			if err := acceptanceTests[name].run(brokenServer{newServer(t), broken}); err == nil {
				t.Errorf("the acceptance test of %s passes although %s does not work", name, broken)
			}
		}
	}
	err := acceptanceTests["LabelResource"].run(brokenServer{newServer(t), "delete"})
	if err == nil || !strings.Contains(err.Error(), "the API still has the object") {
		t.Errorf("delete that sends no request: %v", err)
	}
}

// TestBehavior_MockServerChecksCredentials checks that the API needs all
// credentials of one of the alternatives.
func TestBehavior_MockServerChecksCredentials(t *testing.T) {
	label, counter := newLabelResourceMockServer(), newCounterResourceMockServer()
	defer label.Close()
	defer counter.Close()
	key := func(r *http.Request) { r.Header.Set("X-Key", "example") }
	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer example") }
	wrongBearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer other") }
	cookie := func(r *http.Request) { r.AddCookie(&http.Cookie{Name: "session", Value: "example"}) }
	query := func(r *http.Request) { r.URL.RawQuery = "access=example" }
	basic := func(r *http.Request) { r.SetBasicAuth("example", "example") }
	for _, tt := range []struct {
		name, method, url string
		credentials       []func(*http.Request)
		authorized        bool
	}{
		{"nothing", "GET", label.URL + "/groups/g/labels/l", nil, false},
		{"first alternative", "GET", label.URL + "/groups/g/labels/l", []func(*http.Request){key}, true},
		{"second alternative", "GET", label.URL + "/groups/g/labels/l", []func(*http.Request){bearer}, true},
		{"wrong credential", "GET", label.URL + "/groups/g/labels/l", []func(*http.Request){wrongBearer}, false},
		{"other scheme", "POST", label.URL + "/groups/g/labels", []func(*http.Request){key}, false},
		{"its own scheme", "POST", label.URL + "/groups/g/labels", []func(*http.Request){basic}, true},
		{"one of two", "PUT", counter.URL + "/counters/1", []func(*http.Request){cookie}, false},
		{"both", "PUT", counter.URL + "/counters/1", []func(*http.Request){cookie, query}, true},
		{"optional", "POST", counter.URL + "/counters", nil, true},
		{"configured instead of fetched token", "GET", counter.URL + "/counters/1", []func(*http.Request){bearer}, false},
	} {
		req, err := http.NewRequestWithContext(context.Background(), tt.method, tt.url, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		for _, set := range tt.credentials {
			set(req)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if (resp.StatusCode != http.StatusUnauthorized) != tt.authorized {
			t.Errorf("%s: status %d", tt.name, resp.StatusCode)
		}
	}
}
