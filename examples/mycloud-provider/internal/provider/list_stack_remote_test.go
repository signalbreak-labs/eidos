package provider

import (
	"context"
	"testing"
)
import (
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// TestStackListResource_List_Happy exercises StackListResource.listRemote against an httptest mock: happy path returns the success status with a JSON array body and no errors.
func TestStackListResource_List_Happy(t *testing.T) {
	r := &StackListResource{client: newMockClient(t, respondTo(t, wantRequest{method: "GET", path: "/workspaces/example-id/stacks"}, 200, "[{}]"))}
	m := StackListResourceModel{Workspace: types.StringValue("example-id")}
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

// TestStackListResource_List_APIError exercises StackListResource.listRemote against an httptest mock: non-success status is a read list response error carrying the API error status and body.
func TestStackListResource_List_APIError(t *testing.T) {
	r := &StackListResource{client: newMockClientStatus(t, 500, "{\"message\":\"boom\"}")}
	m := StackListResourceModel{}
	var diags diag.Diagnostics
	for _, err := range r.listRemote(context.Background(), &m) {
		if err != nil {
			diags.AddError("List error", err.Error())
		}
	}
	hasErrorContaining(t, diags, "read list response")
	hasErrorContaining(t, diags, "{\"message\":\"boom\"}")
}

// TestStackListResource_List_BuildError exercises StackListResource.listRemote against an httptest mock: malformed base URL is a read list response error.
func TestStackListResource_List_BuildError(t *testing.T) {
	r := &StackListResource{client: newMalformedBaseURLClient(t)}
	m := StackListResourceModel{}
	var diags diag.Diagnostics
	for _, err := range r.listRemote(context.Background(), &m) {
		if err != nil {
			diags.AddError("List error", err.Error())
		}
	}
	hasErrorContaining(t, diags, "read list response")
}

// TestStackListResource_List_SendError exercises StackListResource.listRemote against an httptest mock: transport error is a read list response error.
func TestStackListResource_List_SendError(t *testing.T) {
	r := &StackListResource{client: newTransportErrorClient(t)}
	m := StackListResourceModel{}
	var diags diag.Diagnostics
	for _, err := range r.listRemote(context.Background(), &m) {
		if err != nil {
			diags.AddError("List error", err.Error())
		}
	}
	hasErrorContaining(t, diags, "read list response")
}

// TestStackListResource_List_InvalidJSON exercises StackListResource.listRemote against an httptest mock: success status with a non-array body is a decode list page error.
func TestStackListResource_List_InvalidJSON(t *testing.T) {
	r := &StackListResource{client: newMockClientStatus(t, 200, "{{")}
	m := StackListResourceModel{}
	var diags diag.Diagnostics
	for _, err := range r.listRemote(context.Background(), &m) {
		if err != nil {
			diags.AddError("List error", err.Error())
		}
	}
	hasErrorContaining(t, diags, "decode list page")
}
