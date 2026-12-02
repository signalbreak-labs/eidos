package provider

import (
	"context"
	"testing"
)
import (
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// TestSecretResource_Create_Happy exercises SecretResource.createRemote against an httptest mock: happy path returns the success status and an identifier in the body.
func TestSecretResource_Create_Happy(t *testing.T) {
	r := &SecretResource{client: newMockClient(t, respondTo(t, wantRequest{method: "POST", path: "/workspaces/example-id/secrets", body: "{\"apiVersion\":\"value of api_version\",\"kind\":\"value of kind\",\"type\":\"value of type\"}"}, 201, "{\"apiVersion\":\"value of api_version\",\"kind\":\"value of kind\",\"name\":\"example-id\",\"type\":\"value of type\"}"))}
	m := SecretResourceModel{ApiVersion: types.StringValue("value of api_version"), Kind: types.StringValue("value of kind"), Type: types.StringValue("value of type"), Workspace: types.StringValue("example-id")}
	resp := &resource.CreateResponse{}
	r.createRemote(context.Background(), &m, resp)
	requireNoErrors(t, resp.Diagnostics)
}

// TestSecretResource_Create_NilClient exercises SecretResource.createRemote against an httptest mock: nil client surfaces the Client Not Configured diagnostic.
func TestSecretResource_Create_NilClient(t *testing.T) {
	r := &SecretResource{}
	m := SecretResourceModel{Workspace: types.StringValue("example-id")}
	resp := &resource.CreateResponse{}
	r.createRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Client Not Configured")
}

// TestSecretResource_Create_BuildError exercises SecretResource.createRemote against an httptest mock: malformed base URL surfaces Could not build request.
func TestSecretResource_Create_BuildError(t *testing.T) {
	r := &SecretResource{client: newMalformedBaseURLClient(t)}
	m := SecretResourceModel{Workspace: types.StringValue("example-id")}
	resp := &resource.CreateResponse{}
	r.createRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not build request")
}

// TestSecretResource_Create_SendError exercises SecretResource.createRemote against an httptest mock: transport error surfaces Could not send request.
func TestSecretResource_Create_SendError(t *testing.T) {
	r := &SecretResource{client: newTransportErrorClient(t)}
	m := SecretResourceModel{Workspace: types.StringValue("example-id")}
	resp := &resource.CreateResponse{}
	r.createRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not send request")
}

// TestSecretResource_Create_APIError exercises SecretResource.createRemote against an httptest mock: non-success status surfaces the API error summary.
func TestSecretResource_Create_APIError(t *testing.T) {
	r := &SecretResource{client: newMockClientStatus(t, 500, "{\"message\":\"boom\"}")}
	m := SecretResourceModel{Workspace: types.StringValue("example-id")}
	resp := &resource.CreateResponse{}
	r.createRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Error creating mycloud_secret")
}

// TestSecretResource_Create_APIErrorReadBody exercises SecretResource.createRemote against an httptest mock: non-success status whose error body cannot be read surfaces Could not read error response.
func TestSecretResource_Create_APIErrorReadBody(t *testing.T) {
	r := &SecretResource{client: newMockClientReadErrorBody(t, 500)}
	m := SecretResourceModel{Workspace: types.StringValue("example-id")}
	resp := &resource.CreateResponse{}
	r.createRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not read error response")
}

// TestSecretResource_Create_InvalidJSON exercises SecretResource.createRemote against an httptest mock: success status with a malformed body surfaces Could not decode response body.
func TestSecretResource_Create_InvalidJSON(t *testing.T) {
	r := &SecretResource{client: newMockClientStatus(t, 200, "{{")}
	m := SecretResourceModel{Workspace: types.StringValue("example-id")}
	resp := &resource.CreateResponse{}
	created := r.createRemote(context.Background(), &m, resp)
	if !created {
		t.Fatalf("the API accepted the request, so created must be true")
	}
	hasErrorContaining(t, resp.Diagnostics, "Could not decode response body")
}

// TestSecretResource_Create_MissingPathValue exercises SecretResource.createRemote against an httptest mock: a missing value for the request path is reported instead of sending the request.
func TestSecretResource_Create_MissingPathValue(t *testing.T) {
	r := &SecretResource{client: newMockClientStatus(t, 404, "")}
	m := SecretResourceModel{}
	resp := &resource.CreateResponse{}
	r.createRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "so the request path")
}

// TestSecretResource_Read_Happy exercises SecretResource.readRemote against an httptest mock: happy path returns the success status and reports removed=false with no errors.
func TestSecretResource_Read_Happy(t *testing.T) {
	r := &SecretResource{client: newMockClient(t, respondTo(t, wantRequest{method: "GET", path: "/workspaces/example-id/secrets/example-id"}, 200, "{\"apiVersion\":\"value of api_version\",\"kind\":\"value of kind\",\"name\":\"example-id\",\"type\":\"value of type\"}"))}
	m := SecretResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.ReadResponse{}
	removed := r.readRemote(context.Background(), &m, resp)
	if removed {
		t.Fatalf("expected removed=false on happy path")
	}
	requireNoErrors(t, resp.Diagnostics)
	requireValue(t, "api_version", m.ApiVersion, types.StringValue("value of api_version"))
	requireValue(t, "kind", m.Kind, types.StringValue("value of kind"))
	requireValue(t, "type", m.Type, types.StringValue("value of type"))
}

// TestSecretResource_Read_NilClient exercises SecretResource.readRemote against an httptest mock: nil client surfaces the Client Not Configured diagnostic.
func TestSecretResource_Read_NilClient(t *testing.T) {
	r := &SecretResource{}
	m := SecretResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.ReadResponse{}
	r.readRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Client Not Configured")
}

// TestSecretResource_Read_BuildError exercises SecretResource.readRemote against an httptest mock: malformed base URL surfaces Could not build request.
func TestSecretResource_Read_BuildError(t *testing.T) {
	r := &SecretResource{client: newMalformedBaseURLClient(t)}
	m := SecretResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.ReadResponse{}
	r.readRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not build request")
}

// TestSecretResource_Read_SendError exercises SecretResource.readRemote against an httptest mock: transport error surfaces Could not send request.
func TestSecretResource_Read_SendError(t *testing.T) {
	r := &SecretResource{client: newTransportErrorClient(t)}
	m := SecretResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.ReadResponse{}
	r.readRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not send request")
}

// TestSecretResource_Read_NotFound exercises SecretResource.readRemote against an httptest mock: 404 reports removed=true with no error so the framework drops the resource from state.
func TestSecretResource_Read_NotFound(t *testing.T) {
	r := &SecretResource{client: newMockClientStatus(t, 404, "")}
	m := SecretResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.ReadResponse{}
	removed := r.readRemote(context.Background(), &m, resp)
	if !removed {
		t.Fatalf("expected removed=true on 404")
	}
	requireNoErrors(t, resp.Diagnostics)
}

// TestSecretResource_Read_APIError exercises SecretResource.readRemote against an httptest mock: non-success status surfaces the API error summary.
func TestSecretResource_Read_APIError(t *testing.T) {
	r := &SecretResource{client: newMockClientStatus(t, 500, "{\"message\":\"boom\"}")}
	m := SecretResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.ReadResponse{}
	r.readRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Error reading mycloud_secret")
}

// TestSecretResource_Read_APIErrorReadBody exercises SecretResource.readRemote against an httptest mock: non-success status whose error body cannot be read surfaces Could not read error response.
func TestSecretResource_Read_APIErrorReadBody(t *testing.T) {
	r := &SecretResource{client: newMockClientReadErrorBody(t, 500)}
	m := SecretResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.ReadResponse{}
	r.readRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not read error response")
}

// TestSecretResource_Read_InvalidJSON exercises SecretResource.readRemote against an httptest mock: success status with a malformed body surfaces Could not decode response body.
func TestSecretResource_Read_InvalidJSON(t *testing.T) {
	r := &SecretResource{client: newMockClientStatus(t, 200, "{{")}
	m := SecretResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.ReadResponse{}
	r.readRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not decode response body")
}

// TestSecretResource_Read_MapError exercises SecretResource.readRemote against an httptest mock: success status with a wrong-typed identifier surfaces Could not map response to state.
func TestSecretResource_Read_MapError(t *testing.T) {
	r := &SecretResource{client: newMockClientStatus(t, 200, "{\"name\":12345}")}
	m := SecretResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.ReadResponse{}
	r.readRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not map response to state")
}

// TestSecretResource_Read_MissingPathValue exercises SecretResource.readRemote against an httptest mock: a missing value for the request path is reported instead of sending the request.
func TestSecretResource_Read_MissingPathValue(t *testing.T) {
	r := &SecretResource{client: newMockClientStatus(t, 404, "")}
	m := SecretResourceModel{}
	resp := &resource.ReadResponse{}
	r.readRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "so the request path")
}

// TestSecretResource_Update_MissingPathValue exercises SecretResource.updateRemote against an httptest mock: a missing value for the request path is reported instead of sending the request.
func TestSecretResource_Update_MissingPathValue(t *testing.T) {
	r := &SecretResource{client: newMockClientStatus(t, 404, "")}
	m := SecretResourceModel{}
	resp := &resource.UpdateResponse{}
	r.updateRemote(context.Background(), &m, &SecretResourceModel{}, resp)
	hasErrorContaining(t, resp.Diagnostics, "so the request path")
}

// TestSecretResource_Update_Happy exercises SecretResource.updateRemote against an httptest mock: happy path returns the success status with no errors.
func TestSecretResource_Update_Happy(t *testing.T) {
	r := &SecretResource{client: newMockClient(t, respondTo(t, wantRequest{method: "PUT", path: "/workspaces/example-id/secrets/example-id", body: "{\"apiVersion\":\"value of api_version\",\"kind\":\"value of kind\",\"type\":\"value of type\"}"}, 200, "{\"apiVersion\":\"value of api_version\",\"kind\":\"value of kind\",\"name\":\"example-id\",\"type\":\"value of type\"}"))}
	m := SecretResourceModel{ApiVersion: types.StringValue("value of api_version"), Kind: types.StringValue("value of kind"), Type: types.StringValue("value of type")}
	resp := &resource.UpdateResponse{}
	r.updateRemote(context.Background(), &m, &SecretResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}, resp)
	requireNoErrors(t, resp.Diagnostics)
}

// TestSecretResource_Update_NilClient exercises SecretResource.updateRemote against an httptest mock: nil client surfaces the Client Not Configured diagnostic.
func TestSecretResource_Update_NilClient(t *testing.T) {
	r := &SecretResource{}
	m := SecretResourceModel{}
	resp := &resource.UpdateResponse{}
	r.updateRemote(context.Background(), &m, &SecretResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}, resp)
	hasErrorContaining(t, resp.Diagnostics, "Client Not Configured")
}

// TestSecretResource_Update_BuildError exercises SecretResource.updateRemote against an httptest mock: malformed base URL surfaces Could not build request.
func TestSecretResource_Update_BuildError(t *testing.T) {
	r := &SecretResource{client: newMalformedBaseURLClient(t)}
	m := SecretResourceModel{}
	resp := &resource.UpdateResponse{}
	r.updateRemote(context.Background(), &m, &SecretResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not build request")
}

// TestSecretResource_Update_SendError exercises SecretResource.updateRemote against an httptest mock: transport error surfaces Could not send request.
func TestSecretResource_Update_SendError(t *testing.T) {
	r := &SecretResource{client: newTransportErrorClient(t)}
	m := SecretResourceModel{}
	resp := &resource.UpdateResponse{}
	r.updateRemote(context.Background(), &m, &SecretResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not send request")
}

// TestSecretResource_Update_APIError exercises SecretResource.updateRemote against an httptest mock: non-success status surfaces the API error summary.
func TestSecretResource_Update_APIError(t *testing.T) {
	r := &SecretResource{client: newMockClientStatus(t, 500, "{\"message\":\"boom\"}")}
	m := SecretResourceModel{}
	resp := &resource.UpdateResponse{}
	r.updateRemote(context.Background(), &m, &SecretResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}, resp)
	hasErrorContaining(t, resp.Diagnostics, "Error updating mycloud_secret")
}

// TestSecretResource_Update_APIErrorReadBody exercises SecretResource.updateRemote against an httptest mock: non-success status whose error body cannot be read surfaces Could not read error response.
func TestSecretResource_Update_APIErrorReadBody(t *testing.T) {
	r := &SecretResource{client: newMockClientReadErrorBody(t, 500)}
	m := SecretResourceModel{}
	resp := &resource.UpdateResponse{}
	r.updateRemote(context.Background(), &m, &SecretResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not read error response")
}

// TestSecretResource_Update_InvalidJSON exercises SecretResource.updateRemote against an httptest mock: success status with a malformed body surfaces Could not decode response body.
func TestSecretResource_Update_InvalidJSON(t *testing.T) {
	r := &SecretResource{client: newMockClientStatus(t, 200, "{{")}
	m := SecretResourceModel{}
	resp := &resource.UpdateResponse{}
	updated := r.updateRemote(context.Background(), &m, &SecretResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}, resp)
	if !updated {
		t.Fatalf("the API accepted the request, so updated must be true")
	}
	hasErrorContaining(t, resp.Diagnostics, "Could not decode response body")
}

// TestSecretResource_Delete_MissingPathValue exercises SecretResource.deleteRemote against an httptest mock: a missing value for the request path is reported instead of sending the request.
func TestSecretResource_Delete_MissingPathValue(t *testing.T) {
	r := &SecretResource{client: newMockClientStatus(t, 404, "")}
	m := SecretResourceModel{}
	resp := &resource.DeleteResponse{}
	r.deleteRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "so the request path")
}

// TestSecretResource_Delete_Happy exercises SecretResource.deleteRemote against an httptest mock: happy path returns the success status with no errors.
func TestSecretResource_Delete_Happy(t *testing.T) {
	r := &SecretResource{client: newMockClient(t, respondTo(t, wantRequest{method: "DELETE", path: "/workspaces/example-id/secrets/example-id"}, 200, "{\"name\":\"example-id\"}"))}
	m := SecretResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.DeleteResponse{}
	r.deleteRemote(context.Background(), &m, resp)
	requireNoErrors(t, resp.Diagnostics)
}

// TestSecretResource_Delete_NilClient exercises SecretResource.deleteRemote against an httptest mock: nil client surfaces the Client Not Configured diagnostic.
func TestSecretResource_Delete_NilClient(t *testing.T) {
	r := &SecretResource{}
	m := SecretResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.DeleteResponse{}
	r.deleteRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Client Not Configured")
}

// TestSecretResource_Delete_BuildError exercises SecretResource.deleteRemote against an httptest mock: malformed base URL surfaces Could not build request.
func TestSecretResource_Delete_BuildError(t *testing.T) {
	r := &SecretResource{client: newMalformedBaseURLClient(t)}
	m := SecretResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.DeleteResponse{}
	r.deleteRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not build request")
}

// TestSecretResource_Delete_SendError exercises SecretResource.deleteRemote against an httptest mock: transport error surfaces Could not send request.
func TestSecretResource_Delete_SendError(t *testing.T) {
	r := &SecretResource{client: newTransportErrorClient(t)}
	m := SecretResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.DeleteResponse{}
	r.deleteRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not send request")
}

// TestSecretResource_Delete_NotFoundSuccess exercises SecretResource.deleteRemote against an httptest mock: 404 is treated as already deleted and surfaces no error.
func TestSecretResource_Delete_NotFoundSuccess(t *testing.T) {
	r := &SecretResource{client: newMockClientStatus(t, 404, "")}
	m := SecretResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.DeleteResponse{}
	r.deleteRemote(context.Background(), &m, resp)
	requireNoErrors(t, resp.Diagnostics)
}

// TestSecretResource_Delete_APIError exercises SecretResource.deleteRemote against an httptest mock: non-success status surfaces the API error summary.
func TestSecretResource_Delete_APIError(t *testing.T) {
	r := &SecretResource{client: newMockClientStatus(t, 500, "{\"message\":\"boom\"}")}
	m := SecretResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.DeleteResponse{}
	r.deleteRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Error deleting mycloud_secret")
}

// TestSecretResource_Delete_APIErrorReadBody exercises SecretResource.deleteRemote against an httptest mock: non-success status whose error body cannot be read surfaces Could not read error response.
func TestSecretResource_Delete_APIErrorReadBody(t *testing.T) {
	r := &SecretResource{client: newMockClientReadErrorBody(t, 500)}
	m := SecretResourceModel{Name: types.StringValue("example-id"), Workspace: types.StringValue("example-id")}
	resp := &resource.DeleteResponse{}
	r.deleteRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not read error response")
}
