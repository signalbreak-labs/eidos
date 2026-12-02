package provider

import (
	"context"
	"testing"
)
import (
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// TestProjectListResource_List_Happy exercises ProjectListResource.listRemote against an httptest mock: happy path returns the success status with a JSON array body and no errors.
func TestProjectListResource_List_Happy(t *testing.T) {
	r := &ProjectListResource{client: newMockClient(t, respondTo(t, wantRequest{method: "GET", path: "/organizations/example-id/projects"}, 200, "[{}]"))}
	m := ProjectListResourceModel{Organization: types.StringValue("example-id")}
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

// TestProjectListResource_List_APIError exercises ProjectListResource.listRemote against an httptest mock: non-success status is a read list response error carrying the API error status and body.
func TestProjectListResource_List_APIError(t *testing.T) {
	r := &ProjectListResource{client: newMockClientStatus(t, 500, "{\"message\":\"boom\"}")}
	m := ProjectListResourceModel{}
	var diags diag.Diagnostics
	for _, err := range r.listRemote(context.Background(), &m) {
		if err != nil {
			diags.AddError("List error", err.Error())
		}
	}
	hasErrorContaining(t, diags, "read list response")
	hasErrorContaining(t, diags, "{\"message\":\"boom\"}")
}

// TestProjectListResource_List_BuildError exercises ProjectListResource.listRemote against an httptest mock: malformed base URL is a read list response error.
func TestProjectListResource_List_BuildError(t *testing.T) {
	r := &ProjectListResource{client: newMalformedBaseURLClient(t)}
	m := ProjectListResourceModel{}
	var diags diag.Diagnostics
	for _, err := range r.listRemote(context.Background(), &m) {
		if err != nil {
			diags.AddError("List error", err.Error())
		}
	}
	hasErrorContaining(t, diags, "read list response")
}

// TestProjectListResource_List_SendError exercises ProjectListResource.listRemote against an httptest mock: transport error is a read list response error.
func TestProjectListResource_List_SendError(t *testing.T) {
	r := &ProjectListResource{client: newTransportErrorClient(t)}
	m := ProjectListResourceModel{}
	var diags diag.Diagnostics
	for _, err := range r.listRemote(context.Background(), &m) {
		if err != nil {
			diags.AddError("List error", err.Error())
		}
	}
	hasErrorContaining(t, diags, "read list response")
}

// TestProjectListResource_List_InvalidJSON exercises ProjectListResource.listRemote against an httptest mock: success status with a non-array body is a decode list page error.
func TestProjectListResource_List_InvalidJSON(t *testing.T) {
	r := &ProjectListResource{client: newMockClientStatus(t, 200, "{{")}
	m := ProjectListResourceModel{}
	var diags diag.Diagnostics
	for _, err := range r.listRemote(context.Background(), &m) {
		if err != nil {
			diags.AddError("List error", err.Error())
		}
	}
	hasErrorContaining(t, diags, "decode list page")
}
