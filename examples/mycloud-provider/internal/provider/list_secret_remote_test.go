package provider

import (
	"context"
	"testing"
)
import (
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// TestSecretListResource_List_Happy exercises SecretListResource.listRemote against an httptest mock: happy path returns the success status with a JSON array body and no errors.
func TestSecretListResource_List_Happy(t *testing.T) {
	r := &SecretListResource{client: newMockClient(t, respondTo(t, wantRequest{method: "GET", path: "/workspaces/example-id/secrets"}, 200, "[{}]"))}
	m := SecretListResourceModel{Workspace: types.StringValue("example-id")}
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

// TestSecretListResource_List_APIError exercises SecretListResource.listRemote against an httptest mock: non-success status is a read list response error carrying the API error status and body.
func TestSecretListResource_List_APIError(t *testing.T) {
	r := &SecretListResource{client: newMockClientStatus(t, 500, "{\"message\":\"boom\"}")}
	m := SecretListResourceModel{}
	var diags diag.Diagnostics
	for _, err := range r.listRemote(context.Background(), &m) {
		if err != nil {
			diags.AddError("List error", err.Error())
		}
	}
	hasErrorContaining(t, diags, "read list response")
	hasErrorContaining(t, diags, "{\"message\":\"boom\"}")
}

// TestSecretListResource_List_BuildError exercises SecretListResource.listRemote against an httptest mock: malformed base URL is a read list response error.
func TestSecretListResource_List_BuildError(t *testing.T) {
	r := &SecretListResource{client: newMalformedBaseURLClient(t)}
	m := SecretListResourceModel{}
	var diags diag.Diagnostics
	for _, err := range r.listRemote(context.Background(), &m) {
		if err != nil {
			diags.AddError("List error", err.Error())
		}
	}
	hasErrorContaining(t, diags, "read list response")
}

// TestSecretListResource_List_SendError exercises SecretListResource.listRemote against an httptest mock: transport error is a read list response error.
func TestSecretListResource_List_SendError(t *testing.T) {
	r := &SecretListResource{client: newTransportErrorClient(t)}
	m := SecretListResourceModel{}
	var diags diag.Diagnostics
	for _, err := range r.listRemote(context.Background(), &m) {
		if err != nil {
			diags.AddError("List error", err.Error())
		}
	}
	hasErrorContaining(t, diags, "read list response")
}

// TestSecretListResource_List_InvalidJSON exercises SecretListResource.listRemote against an httptest mock: success status with a non-array body is a decode list page error.
func TestSecretListResource_List_InvalidJSON(t *testing.T) {
	r := &SecretListResource{client: newMockClientStatus(t, 200, "{{")}
	m := SecretListResourceModel{}
	var diags diag.Diagnostics
	for _, err := range r.listRemote(context.Background(), &m) {
		if err != nil {
			diags.AddError("List error", err.Error())
		}
	}
	hasErrorContaining(t, diags, "decode list page")
}
