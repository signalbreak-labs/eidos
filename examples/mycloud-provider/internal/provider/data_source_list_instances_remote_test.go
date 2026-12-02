package provider

import (
	"context"
	"testing"
)
import (
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// TestListInstancesDataSource_Read_Happy exercises ListInstancesDataSource.readListRemote against an httptest mock: happy path returns the success status with a JSON array body and no errors.
func TestListInstancesDataSource_Read_Happy(t *testing.T) {
	r := &ListInstancesDataSource{client: newMockClient(t, respondTo(t, wantRequest{method: "GET", path: "/workspaces/example-id/instances"}, 200, "[{}]"))}
	m := ListInstancesDataSourceModel{}
	var schemaResp datasource.SchemaResponse
	r.Schema(context.Background(), datasource.SchemaRequest{}, &schemaResp)
	setNulls(t, schemaResp.Schema.Type(), &m)
	m.Workspace = types.StringValue("example-id")
	resp := &datasource.ReadResponse{}
	r.readListRemote(context.Background(), &m, resp)
	requireNoErrors(t, resp.Diagnostics)
	if len(m.Items.Elements()) != 1 {
		t.Errorf("read %s, want 1 element", m.Items)
	}
}

// TestListInstancesDataSource_Read_NilClient exercises ListInstancesDataSource.readListRemote against an httptest mock: nil client surfaces the Client Not Configured diagnostic.
func TestListInstancesDataSource_Read_NilClient(t *testing.T) {
	r := &ListInstancesDataSource{}
	m := ListInstancesDataSourceModel{}
	resp := &datasource.ReadResponse{}
	r.readListRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Client Not Configured")
}

// TestListInstancesDataSource_Read_APIError exercises ListInstancesDataSource.readListRemote against an httptest mock: non-success status surfaces Could not read list response carrying the API error status and body.
func TestListInstancesDataSource_Read_APIError(t *testing.T) {
	r := &ListInstancesDataSource{client: newMockClientStatus(t, 500, "{\"message\":\"boom\"}")}
	m := ListInstancesDataSourceModel{}
	resp := &datasource.ReadResponse{}
	r.readListRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not read list response")
	hasErrorContaining(t, resp.Diagnostics, "{\"message\":\"boom\"}")
}

// TestListInstancesDataSource_Read_BuildError exercises ListInstancesDataSource.readListRemote against an httptest mock: malformed base URL surfaces Could not read list response.
func TestListInstancesDataSource_Read_BuildError(t *testing.T) {
	r := &ListInstancesDataSource{client: newMalformedBaseURLClient(t)}
	m := ListInstancesDataSourceModel{}
	resp := &datasource.ReadResponse{}
	r.readListRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not read list response")
}

// TestListInstancesDataSource_Read_SendError exercises ListInstancesDataSource.readListRemote against an httptest mock: transport error surfaces Could not read list response.
func TestListInstancesDataSource_Read_SendError(t *testing.T) {
	r := &ListInstancesDataSource{client: newTransportErrorClient(t)}
	m := ListInstancesDataSourceModel{}
	resp := &datasource.ReadResponse{}
	r.readListRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not read list response")
}

// TestListInstancesDataSource_Read_InvalidJSON exercises ListInstancesDataSource.readListRemote against an httptest mock: success status with a malformed body surfaces Could not decode list page.
func TestListInstancesDataSource_Read_InvalidJSON(t *testing.T) {
	r := &ListInstancesDataSource{client: newMockClientStatus(t, 200, "{{")}
	m := ListInstancesDataSourceModel{}
	resp := &datasource.ReadResponse{}
	r.readListRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not decode list page")
}
