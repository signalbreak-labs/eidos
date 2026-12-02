package provider

import (
	"context"
	"testing"
)
import (
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// TestInstanceResource_Create_Happy exercises InstanceResource.createRemote against an httptest mock: happy path returns the success status and an identifier in the body.
func TestInstanceResource_Create_Happy(t *testing.T) {
	r := &InstanceResource{client: newMockClient(t, respondTo(t, wantRequest{method: "POST", path: "/workspaces/example-id/instances", body: "{\"apiVersion\":\"value of api_version\",\"kind\":\"value of kind\"}"}, 201, "{\"apiVersion\":\"value of api_version\",\"kind\":\"value of kind\",\"name\":\"example-id\"}"))}
	m := InstanceResourceModel{ApiVersion: types.StringValue("value of api_version"), Kind: types.StringValue("value of kind"), Workspace: types.StringValue("example-id")}
	resp := &resource.CreateResponse{}
	r.createRemote(context.Background(), &m, resp)
	requireNoErrors(t, resp.Diagnostics)
}

// TestInstanceResource_Create_NilClient exercises InstanceResource.createRemote against an httptest mock: nil client surfaces the Client Not Configured diagnostic.
func TestInstanceResource_Create_NilClient(t *testing.T) {
	r := &InstanceResource{}
	m := InstanceResourceModel{Workspace: types.StringValue("example-id")}
	resp := &resource.CreateResponse{}
	r.createRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Client Not Configured")
}

// TestInstanceResource_Create_BuildError exercises InstanceResource.createRemote against an httptest mock: malformed base URL surfaces Could not build request.
func TestInstanceResource_Create_BuildError(t *testing.T) {
	r := &InstanceResource{client: newMalformedBaseURLClient(t)}
	m := InstanceResourceModel{Workspace: types.StringValue("example-id")}
	resp := &resource.CreateResponse{}
	r.createRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not build request")
}

// TestInstanceResource_Create_SendError exercises InstanceResource.createRemote against an httptest mock: transport error surfaces Could not send request.
func TestInstanceResource_Create_SendError(t *testing.T) {
	r := &InstanceResource{client: newTransportErrorClient(t)}
	m := InstanceResourceModel{Workspace: types.StringValue("example-id")}
	resp := &resource.CreateResponse{}
	r.createRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not send request")
}

// TestInstanceResource_Create_APIError exercises InstanceResource.createRemote against an httptest mock: non-success status surfaces the API error summary.
func TestInstanceResource_Create_APIError(t *testing.T) {
	r := &InstanceResource{client: newMockClientStatus(t, 500, "{\"message\":\"boom\"}")}
	m := InstanceResourceModel{Workspace: types.StringValue("example-id")}
	resp := &resource.CreateResponse{}
	r.createRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Error creating mycloud_instance")
}

// TestInstanceResource_Create_APIErrorReadBody exercises InstanceResource.createRemote against an httptest mock: non-success status whose error body cannot be read surfaces Could not read error response.
func TestInstanceResource_Create_APIErrorReadBody(t *testing.T) {
	r := &InstanceResource{client: newMockClientReadErrorBody(t, 500)}
	m := InstanceResourceModel{Workspace: types.StringValue("example-id")}
	resp := &resource.CreateResponse{}
	r.createRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not read error response")
}

// TestInstanceResource_Create_InvalidJSON exercises InstanceResource.createRemote against an httptest mock: success status with a malformed body surfaces Could not decode response body.
func TestInstanceResource_Create_InvalidJSON(t *testing.T) {
	r := &InstanceResource{client: newMockClientStatus(t, 200, "{{")}
	m := InstanceResourceModel{Workspace: types.StringValue("example-id")}
	resp := &resource.CreateResponse{}
	created := r.createRemote(context.Background(), &m, resp)
	if !created {
		t.Fatalf("the API accepted the request, so created must be true")
	}
	hasErrorContaining(t, resp.Diagnostics, "Could not decode response body")
}

// TestInstanceResource_Create_MissingPathValue exercises InstanceResource.createRemote against an httptest mock: a missing value for the request path is reported instead of sending the request.
func TestInstanceResource_Create_MissingPathValue(t *testing.T) {
	r := &InstanceResource{client: newMockClientStatus(t, 404, "")}
	m := InstanceResourceModel{}
	resp := &resource.CreateResponse{}
	r.createRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "so the request path")
}

// TestInstanceResource_Read_Happy exercises InstanceResource.readRemote against an httptest mock: happy path returns the success status and reports removed=false with no errors.
func TestInstanceResource_Read_Happy(t *testing.T) {
	r := &InstanceResource{client: newMockClient(t, respondTo(t, wantRequest{method: "GET", path: "/workspaces/example-id/instances/example-id"}, 200, "{\"apiVersion\":\"value of api_version\",\"kind\":\"value of kind\",\"name\":\"example-id\"}"))}
	m := InstanceResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.ReadResponse{}
	removed := r.readRemote(context.Background(), &m, resp)
	if removed {
		t.Fatalf("expected removed=false on happy path")
	}
	requireNoErrors(t, resp.Diagnostics)
	requireValue(t, "api_version", m.ApiVersion, types.StringValue("value of api_version"))
	requireValue(t, "kind", m.Kind, types.StringValue("value of kind"))
}

// TestInstanceResource_Read_NilClient exercises InstanceResource.readRemote against an httptest mock: nil client surfaces the Client Not Configured diagnostic.
func TestInstanceResource_Read_NilClient(t *testing.T) {
	r := &InstanceResource{}
	m := InstanceResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.ReadResponse{}
	r.readRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Client Not Configured")
}

// TestInstanceResource_Read_BuildError exercises InstanceResource.readRemote against an httptest mock: malformed base URL surfaces Could not build request.
func TestInstanceResource_Read_BuildError(t *testing.T) {
	r := &InstanceResource{client: newMalformedBaseURLClient(t)}
	m := InstanceResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.ReadResponse{}
	r.readRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not build request")
}

// TestInstanceResource_Read_SendError exercises InstanceResource.readRemote against an httptest mock: transport error surfaces Could not send request.
func TestInstanceResource_Read_SendError(t *testing.T) {
	r := &InstanceResource{client: newTransportErrorClient(t)}
	m := InstanceResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.ReadResponse{}
	r.readRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not send request")
}

// TestInstanceResource_Read_NotFound exercises InstanceResource.readRemote against an httptest mock: 404 reports removed=true with no error so the framework drops the resource from state.
func TestInstanceResource_Read_NotFound(t *testing.T) {
	r := &InstanceResource{client: newMockClientStatus(t, 404, "")}
	m := InstanceResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.ReadResponse{}
	removed := r.readRemote(context.Background(), &m, resp)
	if !removed {
		t.Fatalf("expected removed=true on 404")
	}
	requireNoErrors(t, resp.Diagnostics)
}

// TestInstanceResource_Read_APIError exercises InstanceResource.readRemote against an httptest mock: non-success status surfaces the API error summary.
func TestInstanceResource_Read_APIError(t *testing.T) {
	r := &InstanceResource{client: newMockClientStatus(t, 500, "{\"message\":\"boom\"}")}
	m := InstanceResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.ReadResponse{}
	r.readRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Error reading mycloud_instance")
}

// TestInstanceResource_Read_APIErrorReadBody exercises InstanceResource.readRemote against an httptest mock: non-success status whose error body cannot be read surfaces Could not read error response.
func TestInstanceResource_Read_APIErrorReadBody(t *testing.T) {
	r := &InstanceResource{client: newMockClientReadErrorBody(t, 500)}
	m := InstanceResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.ReadResponse{}
	r.readRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not read error response")
}

// TestInstanceResource_Read_InvalidJSON exercises InstanceResource.readRemote against an httptest mock: success status with a malformed body surfaces Could not decode response body.
func TestInstanceResource_Read_InvalidJSON(t *testing.T) {
	r := &InstanceResource{client: newMockClientStatus(t, 200, "{{")}
	m := InstanceResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.ReadResponse{}
	r.readRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not decode response body")
}

// TestInstanceResource_Read_MapError exercises InstanceResource.readRemote against an httptest mock: success status with a wrong-typed identifier surfaces Could not map response to state.
func TestInstanceResource_Read_MapError(t *testing.T) {
	r := &InstanceResource{client: newMockClientStatus(t, 200, "{\"name\":12345}")}
	m := InstanceResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.ReadResponse{}
	r.readRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not map response to state")
}

// TestInstanceResource_Read_MissingPathValue exercises InstanceResource.readRemote against an httptest mock: a missing value for the request path is reported instead of sending the request.
func TestInstanceResource_Read_MissingPathValue(t *testing.T) {
	r := &InstanceResource{client: newMockClientStatus(t, 404, "")}
	m := InstanceResourceModel{}
	resp := &resource.ReadResponse{}
	r.readRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "so the request path")
}

// TestInstanceResource_Update_MissingPathValue exercises InstanceResource.updateRemote against an httptest mock: a missing value for the request path is reported instead of sending the request.
func TestInstanceResource_Update_MissingPathValue(t *testing.T) {
	r := &InstanceResource{client: newMockClientStatus(t, 404, "")}
	m := InstanceResourceModel{}
	resp := &resource.UpdateResponse{}
	r.updateRemote(context.Background(), &m, &InstanceResourceModel{}, resp)
	hasErrorContaining(t, resp.Diagnostics, "so the request path")
}

// TestInstanceResource_Update_Happy exercises InstanceResource.updateRemote against an httptest mock: happy path returns the success status with no errors.
func TestInstanceResource_Update_Happy(t *testing.T) {
	r := &InstanceResource{client: newMockClient(t, respondTo(t, wantRequest{method: "PUT", path: "/workspaces/example-id/instances/example-id", body: "{\"apiVersion\":\"value of api_version\",\"kind\":\"value of kind\"}"}, 200, "{\"apiVersion\":\"value of api_version\",\"kind\":\"value of kind\",\"name\":\"example-id\"}"))}
	m := InstanceResourceModel{ApiVersion: types.StringValue("value of api_version"), Kind: types.StringValue("value of kind")}
	resp := &resource.UpdateResponse{}
	r.updateRemote(context.Background(), &m, &InstanceResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}, resp)
	requireNoErrors(t, resp.Diagnostics)
}

// TestInstanceResource_Update_NilClient exercises InstanceResource.updateRemote against an httptest mock: nil client surfaces the Client Not Configured diagnostic.
func TestInstanceResource_Update_NilClient(t *testing.T) {
	r := &InstanceResource{}
	m := InstanceResourceModel{}
	resp := &resource.UpdateResponse{}
	r.updateRemote(context.Background(), &m, &InstanceResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}, resp)
	hasErrorContaining(t, resp.Diagnostics, "Client Not Configured")
}

// TestInstanceResource_Update_BuildError exercises InstanceResource.updateRemote against an httptest mock: malformed base URL surfaces Could not build request.
func TestInstanceResource_Update_BuildError(t *testing.T) {
	r := &InstanceResource{client: newMalformedBaseURLClient(t)}
	m := InstanceResourceModel{}
	resp := &resource.UpdateResponse{}
	r.updateRemote(context.Background(), &m, &InstanceResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not build request")
}

// TestInstanceResource_Update_SendError exercises InstanceResource.updateRemote against an httptest mock: transport error surfaces Could not send request.
func TestInstanceResource_Update_SendError(t *testing.T) {
	r := &InstanceResource{client: newTransportErrorClient(t)}
	m := InstanceResourceModel{}
	resp := &resource.UpdateResponse{}
	r.updateRemote(context.Background(), &m, &InstanceResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not send request")
}

// TestInstanceResource_Update_APIError exercises InstanceResource.updateRemote against an httptest mock: non-success status surfaces the API error summary.
func TestInstanceResource_Update_APIError(t *testing.T) {
	r := &InstanceResource{client: newMockClientStatus(t, 500, "{\"message\":\"boom\"}")}
	m := InstanceResourceModel{}
	resp := &resource.UpdateResponse{}
	r.updateRemote(context.Background(), &m, &InstanceResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}, resp)
	hasErrorContaining(t, resp.Diagnostics, "Error updating mycloud_instance")
}

// TestInstanceResource_Update_APIErrorReadBody exercises InstanceResource.updateRemote against an httptest mock: non-success status whose error body cannot be read surfaces Could not read error response.
func TestInstanceResource_Update_APIErrorReadBody(t *testing.T) {
	r := &InstanceResource{client: newMockClientReadErrorBody(t, 500)}
	m := InstanceResourceModel{}
	resp := &resource.UpdateResponse{}
	r.updateRemote(context.Background(), &m, &InstanceResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not read error response")
}

// TestInstanceResource_Update_InvalidJSON exercises InstanceResource.updateRemote against an httptest mock: success status with a malformed body surfaces Could not decode response body.
func TestInstanceResource_Update_InvalidJSON(t *testing.T) {
	r := &InstanceResource{client: newMockClientStatus(t, 200, "{{")}
	m := InstanceResourceModel{}
	resp := &resource.UpdateResponse{}
	updated := r.updateRemote(context.Background(), &m, &InstanceResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}, resp)
	if !updated {
		t.Fatalf("the API accepted the request, so updated must be true")
	}
	hasErrorContaining(t, resp.Diagnostics, "Could not decode response body")
}

// TestInstanceResource_Delete_MissingPathValue exercises InstanceResource.deleteRemote against an httptest mock: a missing value for the request path is reported instead of sending the request.
func TestInstanceResource_Delete_MissingPathValue(t *testing.T) {
	r := &InstanceResource{client: newMockClientStatus(t, 404, "")}
	m := InstanceResourceModel{}
	resp := &resource.DeleteResponse{}
	r.deleteRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "so the request path")
}

// TestInstanceResource_Delete_Happy exercises InstanceResource.deleteRemote against an httptest mock: happy path returns the success status with no errors.
func TestInstanceResource_Delete_Happy(t *testing.T) {
	r := &InstanceResource{client: newMockClient(t, respondTo(t, wantRequest{method: "DELETE", path: "/workspaces/example-id/instances/example-id"}, 200, "{\"name\":\"example-id\"}"))}
	m := InstanceResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.DeleteResponse{}
	r.deleteRemote(context.Background(), &m, resp)
	requireNoErrors(t, resp.Diagnostics)
}

// TestInstanceResource_Delete_NilClient exercises InstanceResource.deleteRemote against an httptest mock: nil client surfaces the Client Not Configured diagnostic.
func TestInstanceResource_Delete_NilClient(t *testing.T) {
	r := &InstanceResource{}
	m := InstanceResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.DeleteResponse{}
	r.deleteRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Client Not Configured")
}

// TestInstanceResource_Delete_BuildError exercises InstanceResource.deleteRemote against an httptest mock: malformed base URL surfaces Could not build request.
func TestInstanceResource_Delete_BuildError(t *testing.T) {
	r := &InstanceResource{client: newMalformedBaseURLClient(t)}
	m := InstanceResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.DeleteResponse{}
	r.deleteRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not build request")
}

// TestInstanceResource_Delete_SendError exercises InstanceResource.deleteRemote against an httptest mock: transport error surfaces Could not send request.
func TestInstanceResource_Delete_SendError(t *testing.T) {
	r := &InstanceResource{client: newTransportErrorClient(t)}
	m := InstanceResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.DeleteResponse{}
	r.deleteRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not send request")
}

// TestInstanceResource_Delete_NotFoundSuccess exercises InstanceResource.deleteRemote against an httptest mock: 404 is treated as already deleted and surfaces no error.
func TestInstanceResource_Delete_NotFoundSuccess(t *testing.T) {
	r := &InstanceResource{client: newMockClientStatus(t, 404, "")}
	m := InstanceResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.DeleteResponse{}
	r.deleteRemote(context.Background(), &m, resp)
	requireNoErrors(t, resp.Diagnostics)
}

// TestInstanceResource_Delete_APIError exercises InstanceResource.deleteRemote against an httptest mock: non-success status surfaces the API error summary.
func TestInstanceResource_Delete_APIError(t *testing.T) {
	r := &InstanceResource{client: newMockClientStatus(t, 500, "{\"message\":\"boom\"}")}
	m := InstanceResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.DeleteResponse{}
	r.deleteRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Error deleting mycloud_instance")
}

// TestInstanceResource_Delete_APIErrorReadBody exercises InstanceResource.deleteRemote against an httptest mock: non-success status whose error body cannot be read surfaces Could not read error response.
func TestInstanceResource_Delete_APIErrorReadBody(t *testing.T) {
	r := &InstanceResource{client: newMockClientReadErrorBody(t, 500)}
	m := InstanceResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.DeleteResponse{}
	r.deleteRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not read error response")
}
