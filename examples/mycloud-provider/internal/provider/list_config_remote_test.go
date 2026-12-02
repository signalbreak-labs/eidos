package provider

import (
	"context"
	"testing"
)
import (
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// TestConfigListResource_List_Happy exercises ConfigListResource.listRemote against an httptest mock: happy path returns the success status with a JSON array body and no errors.
func TestConfigListResource_List_Happy(t *testing.T) {
	r := &ConfigListResource{client: newMockClient(t, respondTo(t, wantRequest{method: "GET", path: "/workspaces/example-id/configs"}, 200, "[{}]"))}
	m := ConfigListResourceModel{Workspace: types.StringValue("example-id")}
	var diags diag.Diagnostics
	items := 0
	for _, err := range r.listRemote(context.Background(), &m) {
		if err != nil {
			diags.AddError("List error", err.Error())
		}
		items++
	}
	requireNoErrors(t, diags)
	if items != 1 {
		t.Errorf("listed %d objects, want %d", items, 1)
	}
}

// TestConfigListResource_List_APIError exercises ConfigListResource.listRemote against an httptest mock: non-success status is a read list response error carrying the API error status and body.
func TestConfigListResource_List_APIError(t *testing.T) {
	r := &ConfigListResource{client: newMockClientStatus(t, 500, "{\"message\":\"boom\"}")}
	m := ConfigListResourceModel{}
	var diags diag.Diagnostics
	for _, err := range r.listRemote(context.Background(), &m) {
		if err != nil {
			diags.AddError("List error", err.Error())
		}
	}
	hasErrorContaining(t, diags, "read list response")
	hasErrorContaining(t, diags, "{\"message\":\"boom\"}")
}

// TestConfigListResource_List_BuildError exercises ConfigListResource.listRemote against an httptest mock: malformed base URL is a read list response error.
func TestConfigListResource_List_BuildError(t *testing.T) {
	r := &ConfigListResource{client: newMalformedBaseURLClient(t)}
	m := ConfigListResourceModel{}
	var diags diag.Diagnostics
	for _, err := range r.listRemote(context.Background(), &m) {
		if err != nil {
			diags.AddError("List error", err.Error())
		}
	}
	hasErrorContaining(t, diags, "read list response")
}

// TestConfigListResource_List_SendError exercises ConfigListResource.listRemote against an httptest mock: transport error is a read list response error.
func TestConfigListResource_List_SendError(t *testing.T) {
	r := &ConfigListResource{client: newTransportErrorClient(t)}
	m := ConfigListResourceModel{}
	var diags diag.Diagnostics
	for _, err := range r.listRemote(context.Background(), &m) {
		if err != nil {
			diags.AddError("List error", err.Error())
		}
	}
	hasErrorContaining(t, diags, "read list response")
}

// TestConfigListResource_List_InvalidJSON exercises ConfigListResource.listRemote against an httptest mock: success status with a non-array body is a decode list page error.
func TestConfigListResource_List_InvalidJSON(t *testing.T) {
	r := &ConfigListResource{client: newMockClientStatus(t, 200, "{{")}
	m := ConfigListResourceModel{}
	var diags diag.Diagnostics
	for _, err := range r.listRemote(context.Background(), &m) {
		if err != nil {
			diags.AddError("List error", err.Error())
		}
	}
	hasErrorContaining(t, diags, "decode list page")
}
