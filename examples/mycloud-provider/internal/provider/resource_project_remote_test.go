package provider

import (
	"context"
	"testing"
)
import (
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// TestProjectResource_Create_Happy exercises ProjectResource.createRemote against an httptest mock: happy path returns the success status and an identifier in the body.
func TestProjectResource_Create_Happy(t *testing.T) {
	r := &ProjectResource{client: newMockClient(t, respondTo(t, wantRequest{method: "POST", path: "/organizations/example-id/projects", body: "{\"default_branch\":\"value of default_branch\",\"description\":\"value of description\",\"full_name\":\"value of full_name\",\"html_url\":\"value of html_url\",\"name\":\"value of name\",\"private\":true}"}, 201, "{\"default_branch\":\"value of default_branch\",\"description\":\"value of description\",\"full_name\":\"value of full_name\",\"html_url\":\"value of html_url\",\"id\":1,\"name\":\"value of name\",\"private\":true,\"project\":\"example-id\"}"))}
	m := ProjectResourceModel{DefaultBranch: types.StringValue("value of default_branch"), Description: types.StringValue("value of description"), FullName: types.StringValue("value of full_name"), HtmlUrl: types.StringValue("value of html_url"), Id: types.Int64Unknown(), Name: types.StringValue("value of name"), Organization: types.StringValue("example-id"), Private: types.BoolValue(true), Project: types.StringUnknown()}
	resp := &resource.CreateResponse{}
	r.createRemote(context.Background(), &m, resp)
	requireNoErrors(t, resp.Diagnostics)
}

// TestProjectResource_Create_NilClient exercises ProjectResource.createRemote against an httptest mock: nil client surfaces the Client Not Configured diagnostic.
func TestProjectResource_Create_NilClient(t *testing.T) {
	r := &ProjectResource{}
	m := ProjectResourceModel{Id: types.Int64Unknown(), Organization: types.StringValue("example-id"), Project: types.StringUnknown()}
	resp := &resource.CreateResponse{}
	r.createRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Client Not Configured")
}

// TestProjectResource_Create_BuildError exercises ProjectResource.createRemote against an httptest mock: malformed base URL surfaces Could not build request.
func TestProjectResource_Create_BuildError(t *testing.T) {
	r := &ProjectResource{client: newMalformedBaseURLClient(t)}
	m := ProjectResourceModel{Id: types.Int64Unknown(), Organization: types.StringValue("example-id"), Project: types.StringUnknown()}
	resp := &resource.CreateResponse{}
	r.createRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not build request")
}

// TestProjectResource_Create_SendError exercises ProjectResource.createRemote against an httptest mock: transport error surfaces Could not send request.
func TestProjectResource_Create_SendError(t *testing.T) {
	r := &ProjectResource{client: newTransportErrorClient(t)}
	m := ProjectResourceModel{Id: types.Int64Unknown(), Organization: types.StringValue("example-id"), Project: types.StringUnknown()}
	resp := &resource.CreateResponse{}
	r.createRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not send request")
}

// TestProjectResource_Create_APIError exercises ProjectResource.createRemote against an httptest mock: non-success status surfaces the API error summary.
func TestProjectResource_Create_APIError(t *testing.T) {
	r := &ProjectResource{client: newMockClientStatus(t, 500, "{\"message\":\"boom\"}")}
	m := ProjectResourceModel{Id: types.Int64Unknown(), Organization: types.StringValue("example-id"), Project: types.StringUnknown()}
	resp := &resource.CreateResponse{}
	r.createRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Error creating mycloud_project")
}

// TestProjectResource_Create_APIErrorReadBody exercises ProjectResource.createRemote against an httptest mock: non-success status whose error body cannot be read surfaces Could not read error response.
func TestProjectResource_Create_APIErrorReadBody(t *testing.T) {
	r := &ProjectResource{client: newMockClientReadErrorBody(t, 500)}
	m := ProjectResourceModel{Id: types.Int64Unknown(), Organization: types.StringValue("example-id"), Project: types.StringUnknown()}
	resp := &resource.CreateResponse{}
	r.createRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not read error response")
}

// TestProjectResource_Create_InvalidJSON exercises ProjectResource.createRemote against an httptest mock: success status with a malformed body surfaces Could not decode response body.
func TestProjectResource_Create_InvalidJSON(t *testing.T) {
	r := &ProjectResource{client: newMockClientStatus(t, 200, "{{")}
	m := ProjectResourceModel{Id: types.Int64Unknown(), Organization: types.StringValue("example-id"), Project: types.StringUnknown()}
	resp := &resource.CreateResponse{}
	created := r.createRemote(context.Background(), &m, resp)
	if !created {
		t.Fatalf("the API accepted the request, so created must be true")
	}
	hasErrorContaining(t, resp.Diagnostics, "Could not decode response body")
}

// TestProjectResource_Create_MissingPathValue exercises ProjectResource.createRemote against an httptest mock: a missing value for the request path is reported instead of sending the request.
func TestProjectResource_Create_MissingPathValue(t *testing.T) {
	r := &ProjectResource{client: newMockClientStatus(t, 404, "")}
	m := ProjectResourceModel{Id: types.Int64Unknown(), Project: types.StringUnknown()}
	resp := &resource.CreateResponse{}
	r.createRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "so the request path")
}

// TestProjectResource_Create_MapError exercises ProjectResource.createRemote against an httptest mock: a wrong-typed identifier surfaces Could not map response to state, and the object still counts as created.
func TestProjectResource_Create_MapError(t *testing.T) {
	r := &ProjectResource{client: newMockClientStatus(t, 200, "{\"id\":\"not-valid\"}")}
	m := ProjectResourceModel{Id: types.Int64Unknown(), Organization: types.StringValue("example-id"), Project: types.StringUnknown()}
	resp := &resource.CreateResponse{}
	created := r.createRemote(context.Background(), &m, resp)
	if !created {
		t.Fatalf("the API accepted the request, so created must be true")
	}
	hasErrorContaining(t, resp.Diagnostics, "Could not map response to state")
}

// TestProjectResource_Read_Happy exercises ProjectResource.readRemote against an httptest mock: happy path returns the success status and reports removed=false with no errors.
func TestProjectResource_Read_Happy(t *testing.T) {
	r := &ProjectResource{client: newMockClient(t, respondTo(t, wantRequest{method: "GET", path: "/organizations/example-id/projects/example-id"}, 200, "{\"default_branch\":\"value of default_branch\",\"description\":\"value of description\",\"full_name\":\"value of full_name\",\"html_url\":\"value of html_url\",\"id\":1,\"name\":\"value of name\",\"private\":true}"))}
	m := ProjectResourceModel{Organization: types.StringValue("example-id"), Project: types.StringValue("example-id")}
	resp := &resource.ReadResponse{}
	removed := r.readRemote(context.Background(), &m, resp)
	if removed {
		t.Fatalf("expected removed=false on happy path")
	}
	requireNoErrors(t, resp.Diagnostics)
	requireValue(t, "default_branch", m.DefaultBranch, types.StringValue("value of default_branch"))
	requireValue(t, "description", m.Description, types.StringValue("value of description"))
	requireValue(t, "full_name", m.FullName, types.StringValue("value of full_name"))
	requireValue(t, "html_url", m.HtmlUrl, types.StringValue("value of html_url"))
	requireValue(t, "name", m.Name, types.StringValue("value of name"))
	requireValue(t, "private", m.Private, types.BoolValue(true))
}

// TestProjectResource_Read_NilClient exercises ProjectResource.readRemote against an httptest mock: nil client surfaces the Client Not Configured diagnostic.
func TestProjectResource_Read_NilClient(t *testing.T) {
	r := &ProjectResource{}
	m := ProjectResourceModel{Organization: types.StringValue("example-id"), Project: types.StringValue("example-id")}
	resp := &resource.ReadResponse{}
	r.readRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Client Not Configured")
}

// TestProjectResource_Read_BuildError exercises ProjectResource.readRemote against an httptest mock: malformed base URL surfaces Could not build request.
func TestProjectResource_Read_BuildError(t *testing.T) {
	r := &ProjectResource{client: newMalformedBaseURLClient(t)}
	m := ProjectResourceModel{Organization: types.StringValue("example-id"), Project: types.StringValue("example-id")}
	resp := &resource.ReadResponse{}
	r.readRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not build request")
}

// TestProjectResource_Read_SendError exercises ProjectResource.readRemote against an httptest mock: transport error surfaces Could not send request.
func TestProjectResource_Read_SendError(t *testing.T) {
	r := &ProjectResource{client: newTransportErrorClient(t)}
	m := ProjectResourceModel{Organization: types.StringValue("example-id"), Project: types.StringValue("example-id")}
	resp := &resource.ReadResponse{}
	r.readRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not send request")
}

// TestProjectResource_Read_NotFound exercises ProjectResource.readRemote against an httptest mock: 404 reports removed=true with no error so the framework drops the resource from state.
func TestProjectResource_Read_NotFound(t *testing.T) {
	r := &ProjectResource{client: newMockClientStatus(t, 404, "")}
	m := ProjectResourceModel{Organization: types.StringValue("example-id"), Project: types.StringValue("example-id")}
	resp := &resource.ReadResponse{}
	removed := r.readRemote(context.Background(), &m, resp)
	if !removed {
		t.Fatalf("expected removed=true on 404")
	}
	requireNoErrors(t, resp.Diagnostics)
}

// TestProjectResource_Read_APIError exercises ProjectResource.readRemote against an httptest mock: non-success status surfaces the API error summary.
func TestProjectResource_Read_APIError(t *testing.T) {
	r := &ProjectResource{client: newMockClientStatus(t, 500, "{\"message\":\"boom\"}")}
	m := ProjectResourceModel{Organization: types.StringValue("example-id"), Project: types.StringValue("example-id")}
	resp := &resource.ReadResponse{}
	r.readRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Error reading mycloud_project")
}

// TestProjectResource_Read_APIErrorReadBody exercises ProjectResource.readRemote against an httptest mock: non-success status whose error body cannot be read surfaces Could not read error response.
func TestProjectResource_Read_APIErrorReadBody(t *testing.T) {
	r := &ProjectResource{client: newMockClientReadErrorBody(t, 500)}
	m := ProjectResourceModel{Organization: types.StringValue("example-id"), Project: types.StringValue("example-id")}
	resp := &resource.ReadResponse{}
	r.readRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not read error response")
}

// TestProjectResource_Read_InvalidJSON exercises ProjectResource.readRemote against an httptest mock: success status with a malformed body surfaces Could not decode response body.
func TestProjectResource_Read_InvalidJSON(t *testing.T) {
	r := &ProjectResource{client: newMockClientStatus(t, 200, "{{")}
	m := ProjectResourceModel{Organization: types.StringValue("example-id"), Project: types.StringValue("example-id")}
	resp := &resource.ReadResponse{}
	r.readRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not decode response body")
}

// TestProjectResource_Read_MapError exercises ProjectResource.readRemote against an httptest mock: success status with a wrong-typed identifier surfaces Could not map response to state.
func TestProjectResource_Read_MapError(t *testing.T) {
	r := &ProjectResource{client: newMockClientStatus(t, 200, "{\"id\":\"not-valid\"}")}
	m := ProjectResourceModel{Organization: types.StringValue("example-id"), Project: types.StringValue("example-id")}
	resp := &resource.ReadResponse{}
	r.readRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not map response to state")
}

// TestProjectResource_Read_MissingPathValue exercises ProjectResource.readRemote against an httptest mock: a missing value for the request path is reported instead of sending the request.
func TestProjectResource_Read_MissingPathValue(t *testing.T) {
	r := &ProjectResource{client: newMockClientStatus(t, 404, "")}
	m := ProjectResourceModel{}
	resp := &resource.ReadResponse{}
	r.readRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "so the request path")
}

// TestProjectResource_Update_MissingPathValue exercises ProjectResource.updateRemote against an httptest mock: a missing value for the request path is reported instead of sending the request.
func TestProjectResource_Update_MissingPathValue(t *testing.T) {
	r := &ProjectResource{client: newMockClientStatus(t, 404, "")}
	m := ProjectResourceModel{Id: types.Int64Unknown(), Project: types.StringUnknown()}
	resp := &resource.UpdateResponse{}
	r.updateRemote(context.Background(), &m, &ProjectResourceModel{}, resp)
	hasErrorContaining(t, resp.Diagnostics, "so the request path")
}

// TestProjectResource_Update_Happy exercises ProjectResource.updateRemote against an httptest mock: happy path returns the success status with no errors.
func TestProjectResource_Update_Happy(t *testing.T) {
	r := &ProjectResource{client: newMockClient(t, respondTo(t, wantRequest{method: "PATCH", path: "/organizations/example-id/projects/example-id", body: "{\"default_branch\":\"value of default_branch\",\"description\":\"value of description\",\"full_name\":\"value of full_name\",\"html_url\":\"value of html_url\",\"name\":\"value of name\",\"private\":true}"}, 200, "{\"default_branch\":\"value of default_branch\",\"description\":\"value of description\",\"full_name\":\"value of full_name\",\"html_url\":\"value of html_url\",\"id\":1,\"name\":\"value of name\",\"private\":true,\"project\":\"example-id\"}"))}
	m := ProjectResourceModel{DefaultBranch: types.StringValue("value of default_branch"), Description: types.StringValue("value of description"), FullName: types.StringValue("value of full_name"), HtmlUrl: types.StringValue("value of html_url"), Id: types.Int64Unknown(), Name: types.StringValue("value of name"), Private: types.BoolValue(true), Project: types.StringUnknown()}
	resp := &resource.UpdateResponse{}
	r.updateRemote(context.Background(), &m, &ProjectResourceModel{Organization: types.StringValue("example-id"), Project: types.StringValue("example-id")}, resp)
	requireNoErrors(t, resp.Diagnostics)
}

// TestProjectResource_Update_NilClient exercises ProjectResource.updateRemote against an httptest mock: nil client surfaces the Client Not Configured diagnostic.
func TestProjectResource_Update_NilClient(t *testing.T) {
	r := &ProjectResource{}
	m := ProjectResourceModel{Id: types.Int64Unknown(), Project: types.StringUnknown()}
	resp := &resource.UpdateResponse{}
	r.updateRemote(context.Background(), &m, &ProjectResourceModel{Organization: types.StringValue("example-id"), Project: types.StringValue("example-id")}, resp)
	hasErrorContaining(t, resp.Diagnostics, "Client Not Configured")
}

// TestProjectResource_Update_BuildError exercises ProjectResource.updateRemote against an httptest mock: malformed base URL surfaces Could not build request.
func TestProjectResource_Update_BuildError(t *testing.T) {
	r := &ProjectResource{client: newMalformedBaseURLClient(t)}
	m := ProjectResourceModel{Id: types.Int64Unknown(), Project: types.StringUnknown()}
	resp := &resource.UpdateResponse{}
	r.updateRemote(context.Background(), &m, &ProjectResourceModel{Organization: types.StringValue("example-id"), Project: types.StringValue("example-id")}, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not build request")
}

// TestProjectResource_Update_SendError exercises ProjectResource.updateRemote against an httptest mock: transport error surfaces Could not send request.
func TestProjectResource_Update_SendError(t *testing.T) {
	r := &ProjectResource{client: newTransportErrorClient(t)}
	m := ProjectResourceModel{Id: types.Int64Unknown(), Project: types.StringUnknown()}
	resp := &resource.UpdateResponse{}
	r.updateRemote(context.Background(), &m, &ProjectResourceModel{Organization: types.StringValue("example-id"), Project: types.StringValue("example-id")}, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not send request")
}

// TestProjectResource_Update_APIError exercises ProjectResource.updateRemote against an httptest mock: non-success status surfaces the API error summary.
func TestProjectResource_Update_APIError(t *testing.T) {
	r := &ProjectResource{client: newMockClientStatus(t, 500, "{\"message\":\"boom\"}")}
	m := ProjectResourceModel{Id: types.Int64Unknown(), Project: types.StringUnknown()}
	resp := &resource.UpdateResponse{}
	r.updateRemote(context.Background(), &m, &ProjectResourceModel{Organization: types.StringValue("example-id"), Project: types.StringValue("example-id")}, resp)
	hasErrorContaining(t, resp.Diagnostics, "Error updating mycloud_project")
}

// TestProjectResource_Update_APIErrorReadBody exercises ProjectResource.updateRemote against an httptest mock: non-success status whose error body cannot be read surfaces Could not read error response.
func TestProjectResource_Update_APIErrorReadBody(t *testing.T) {
	r := &ProjectResource{client: newMockClientReadErrorBody(t, 500)}
	m := ProjectResourceModel{Id: types.Int64Unknown(), Project: types.StringUnknown()}
	resp := &resource.UpdateResponse{}
	r.updateRemote(context.Background(), &m, &ProjectResourceModel{Organization: types.StringValue("example-id"), Project: types.StringValue("example-id")}, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not read error response")
}

// TestProjectResource_Update_InvalidJSON exercises ProjectResource.updateRemote against an httptest mock: success status with a malformed body surfaces Could not decode response body.
func TestProjectResource_Update_InvalidJSON(t *testing.T) {
	r := &ProjectResource{client: newMockClientStatus(t, 200, "{{")}
	m := ProjectResourceModel{Id: types.Int64Unknown(), Project: types.StringUnknown()}
	resp := &resource.UpdateResponse{}
	updated := r.updateRemote(context.Background(), &m, &ProjectResourceModel{Organization: types.StringValue("example-id"), Project: types.StringValue("example-id")}, resp)
	if !updated {
		t.Fatalf("the API accepted the request, so updated must be true")
	}
	hasErrorContaining(t, resp.Diagnostics, "Could not decode response body")
}

// TestProjectResource_Update_MapError exercises ProjectResource.updateRemote against an httptest mock: success status with a wrong-typed identifier surfaces Could not map response to state.
func TestProjectResource_Update_MapError(t *testing.T) {
	r := &ProjectResource{client: newMockClientStatus(t, 200, "{\"id\":\"not-valid\"}")}
	m := ProjectResourceModel{Id: types.Int64Unknown(), Project: types.StringUnknown()}
	resp := &resource.UpdateResponse{}
	r.updateRemote(context.Background(), &m, &ProjectResourceModel{Organization: types.StringValue("example-id"), Project: types.StringValue("example-id")}, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not map response to state")
}

// TestProjectResource_Delete_MissingPathValue exercises ProjectResource.deleteRemote against an httptest mock: a missing value for the request path is reported instead of sending the request.
func TestProjectResource_Delete_MissingPathValue(t *testing.T) {
	r := &ProjectResource{client: newMockClientStatus(t, 404, "")}
	m := ProjectResourceModel{}
	resp := &resource.DeleteResponse{}
	r.deleteRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "so the request path")
}

// TestProjectResource_Delete_Happy exercises ProjectResource.deleteRemote against an httptest mock: happy path returns the success status with no errors.
func TestProjectResource_Delete_Happy(t *testing.T) {
	r := &ProjectResource{client: newMockClient(t, respondTo(t, wantRequest{method: "DELETE", path: "/organizations/example-id/projects/example-id"}, 200, "{\"id\":1}"))}
	m := ProjectResourceModel{Organization: types.StringValue("example-id"), Project: types.StringValue("example-id")}
	resp := &resource.DeleteResponse{}
	r.deleteRemote(context.Background(), &m, resp)
	requireNoErrors(t, resp.Diagnostics)
}

// TestProjectResource_Delete_NilClient exercises ProjectResource.deleteRemote against an httptest mock: nil client surfaces the Client Not Configured diagnostic.
func TestProjectResource_Delete_NilClient(t *testing.T) {
	r := &ProjectResource{}
	m := ProjectResourceModel{Organization: types.StringValue("example-id"), Project: types.StringValue("example-id")}
	resp := &resource.DeleteResponse{}
	r.deleteRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Client Not Configured")
}

// TestProjectResource_Delete_BuildError exercises ProjectResource.deleteRemote against an httptest mock: malformed base URL surfaces Could not build request.
func TestProjectResource_Delete_BuildError(t *testing.T) {
	r := &ProjectResource{client: newMalformedBaseURLClient(t)}
	m := ProjectResourceModel{Organization: types.StringValue("example-id"), Project: types.StringValue("example-id")}
	resp := &resource.DeleteResponse{}
	r.deleteRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not build request")
}

// TestProjectResource_Delete_SendError exercises ProjectResource.deleteRemote against an httptest mock: transport error surfaces Could not send request.
func TestProjectResource_Delete_SendError(t *testing.T) {
	r := &ProjectResource{client: newTransportErrorClient(t)}
	m := ProjectResourceModel{Organization: types.StringValue("example-id"), Project: types.StringValue("example-id")}
	resp := &resource.DeleteResponse{}
	r.deleteRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not send request")
}

// TestProjectResource_Delete_NotFoundSuccess exercises ProjectResource.deleteRemote against an httptest mock: 404 is treated as already deleted and surfaces no error.
func TestProjectResource_Delete_NotFoundSuccess(t *testing.T) {
	r := &ProjectResource{client: newMockClientStatus(t, 404, "")}
	m := ProjectResourceModel{Organization: types.StringValue("example-id"), Project: types.StringValue("example-id")}
	resp := &resource.DeleteResponse{}
	r.deleteRemote(context.Background(), &m, resp)
	requireNoErrors(t, resp.Diagnostics)
}

// TestProjectResource_Delete_APIError exercises ProjectResource.deleteRemote against an httptest mock: non-success status surfaces the API error summary.
func TestProjectResource_Delete_APIError(t *testing.T) {
	r := &ProjectResource{client: newMockClientStatus(t, 500, "{\"message\":\"boom\"}")}
	m := ProjectResourceModel{Organization: types.StringValue("example-id"), Project: types.StringValue("example-id")}
	resp := &resource.DeleteResponse{}
	r.deleteRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Error deleting mycloud_project")
}

// TestProjectResource_Delete_APIErrorReadBody exercises ProjectResource.deleteRemote against an httptest mock: non-success status whose error body cannot be read surfaces Could not read error response.
func TestProjectResource_Delete_APIErrorReadBody(t *testing.T) {
	r := &ProjectResource{client: newMockClientReadErrorBody(t, 500)}
	m := ProjectResourceModel{Organization: types.StringValue("example-id"), Project: types.StringValue("example-id")}
	resp := &resource.DeleteResponse{}
	r.deleteRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not read error response")
}
