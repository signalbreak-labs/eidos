package provider

import (
	"context"
	"testing"
)
import (
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// TestNetworkListResource_List_Happy exercises NetworkListResource.listRemote against an httptest mock: happy path returns the success status with a JSON array body and no errors.
func TestNetworkListResource_List_Happy(t *testing.T) {
	r := &NetworkListResource{client: newMockClient(t, respondTo(t, wantRequest{method: "GET", path: "/workspaces/example-id/networks"}, 200, "[{}]"))}
	m := NetworkListResourceModel{Workspace: types.StringValue("example-id")}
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

// TestNetworkListResource_List_APIError exercises NetworkListResource.listRemote against an httptest mock: non-success status is a read list response error carrying the API error status and body.
func TestNetworkListResource_List_APIError(t *testing.T) {
	r := &NetworkListResource{client: newMockClientStatus(t, 500, "{\"message\":\"boom\"}")}
	m := NetworkListResourceModel{}
	var diags diag.Diagnostics
	for _, err := range r.listRemote(context.Background(), &m) {
		if err != nil {
			diags.AddError("List error", err.Error())
		}
	}
	hasErrorContaining(t, diags, "read list response")
	hasErrorContaining(t, diags, "{\"message\":\"boom\"}")
}

// TestNetworkListResource_List_BuildError exercises NetworkListResource.listRemote against an httptest mock: malformed base URL is a read list response error.
func TestNetworkListResource_List_BuildError(t *testing.T) {
	r := &NetworkListResource{client: newMalformedBaseURLClient(t)}
	m := NetworkListResourceModel{}
	var diags diag.Diagnostics
	for _, err := range r.listRemote(context.Background(), &m) {
		if err != nil {
			diags.AddError("List error", err.Error())
		}
	}
	hasErrorContaining(t, diags, "read list response")
}

// TestNetworkListResource_List_SendError exercises NetworkListResource.listRemote against an httptest mock: transport error is a read list response error.
func TestNetworkListResource_List_SendError(t *testing.T) {
	r := &NetworkListResource{client: newTransportErrorClient(t)}
	m := NetworkListResourceModel{}
	var diags diag.Diagnostics
	for _, err := range r.listRemote(context.Background(), &m) {
		if err != nil {
			diags.AddError("List error", err.Error())
		}
	}
	hasErrorContaining(t, diags, "read list response")
}

// TestNetworkListResource_List_InvalidJSON exercises NetworkListResource.listRemote against an httptest mock: success status with a non-array body is a decode list page error.
func TestNetworkListResource_List_InvalidJSON(t *testing.T) {
	r := &NetworkListResource{client: newMockClientStatus(t, 200, "{{")}
	m := NetworkListResourceModel{}
	var diags diag.Diagnostics
	for _, err := range r.listRemote(context.Background(), &m) {
		if err != nil {
			diags.AddError("List error", err.Error())
		}
	}
	hasErrorContaining(t, diags, "decode list page")
}
