package provider

import (
	"context"
	"testing"
)
import "github.com/hashicorp/terraform-plugin-framework/diag"

// TestWorkspaceListResource_List_Happy exercises WorkspaceListResource.listRemote against an httptest mock: happy path returns the success status with a JSON array body and no errors.
func TestWorkspaceListResource_List_Happy(t *testing.T) {
	r := &WorkspaceListResource{client: newMockClient(t, respondTo(t, wantRequest{method: "GET", path: "/workspaces"}, 200, "[{}]"))}
	var diags diag.Diagnostics
	items := 0
	for _, err := range r.listRemote(context.Background()) {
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

// TestWorkspaceListResource_List_APIError exercises WorkspaceListResource.listRemote against an httptest mock: non-success status is a read list response error carrying the API error status and body.
func TestWorkspaceListResource_List_APIError(t *testing.T) {
	r := &WorkspaceListResource{client: newMockClientStatus(t, 500, "{\"message\":\"boom\"}")}
	var diags diag.Diagnostics
	for _, err := range r.listRemote(context.Background()) {
		if err != nil {
			diags.AddError("List error", err.Error())
		}
	}
	hasErrorContaining(t, diags, "read list response")
	hasErrorContaining(t, diags, "{\"message\":\"boom\"}")
}

// TestWorkspaceListResource_List_BuildError exercises WorkspaceListResource.listRemote against an httptest mock: malformed base URL is a read list response error.
func TestWorkspaceListResource_List_BuildError(t *testing.T) {
	r := &WorkspaceListResource{client: newMalformedBaseURLClient(t)}
	var diags diag.Diagnostics
	for _, err := range r.listRemote(context.Background()) {
		if err != nil {
			diags.AddError("List error", err.Error())
		}
	}
	hasErrorContaining(t, diags, "read list response")
}

// TestWorkspaceListResource_List_SendError exercises WorkspaceListResource.listRemote against an httptest mock: transport error is a read list response error.
func TestWorkspaceListResource_List_SendError(t *testing.T) {
	r := &WorkspaceListResource{client: newTransportErrorClient(t)}
	var diags diag.Diagnostics
	for _, err := range r.listRemote(context.Background()) {
		if err != nil {
			diags.AddError("List error", err.Error())
		}
	}
	hasErrorContaining(t, diags, "read list response")
}

// TestWorkspaceListResource_List_InvalidJSON exercises WorkspaceListResource.listRemote against an httptest mock: success status with a non-array body is a decode list page error.
func TestWorkspaceListResource_List_InvalidJSON(t *testing.T) {
	r := &WorkspaceListResource{client: newMockClientStatus(t, 200, "{{")}
	var diags diag.Diagnostics
	for _, err := range r.listRemote(context.Background()) {
		if err != nil {
			diags.AddError("List error", err.Error())
		}
	}
	hasErrorContaining(t, diags, "decode list page")
}
