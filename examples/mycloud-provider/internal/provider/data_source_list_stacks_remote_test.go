package provider

import (
	"context"
	"testing"
)
import (
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// TestListStacksDataSource_Read_Happy exercises ListStacksDataSource.readListRemote against an httptest mock: happy path returns the success status with a JSON array body and no errors.
func TestListStacksDataSource_Read_Happy(t *testing.T) {
	r := &ListStacksDataSource{client: newMockClient(t, respondTo(t, wantRequest{method: "GET", path: "/workspaces/example-id/stacks"}, 200, "[{}]"))}
	m := ListStacksDataSourceModel{}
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

// TestListStacksDataSource_Read_NilClient exercises ListStacksDataSource.readListRemote against an httptest mock: nil client surfaces the Client Not Configured diagnostic.
func TestListStacksDataSource_Read_NilClient(t *testing.T) {
	r := &ListStacksDataSource{}
	m := ListStacksDataSourceModel{}
	resp := &datasource.ReadResponse{}
	r.readListRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Client Not Configured")
}

// TestListStacksDataSource_Read_APIError exercises ListStacksDataSource.readListRemote against an httptest mock: non-success status surfaces Could not read list response carrying the API error status and body.
func TestListStacksDataSource_Read_APIError(t *testing.T) {
	r := &ListStacksDataSource{client: newMockClientStatus(t, 500, "{\"message\":\"boom\"}")}
	m := ListStacksDataSourceModel{}
	resp := &datasource.ReadResponse{}
	r.readListRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not read list response")
	hasErrorContaining(t, resp.Diagnostics, "{\"message\":\"boom\"}")
}

// TestListStacksDataSource_Read_BuildError exercises ListStacksDataSource.readListRemote against an httptest mock: malformed base URL surfaces Could not read list response.
func TestListStacksDataSource_Read_BuildError(t *testing.T) {
	r := &ListStacksDataSource{client: newMalformedBaseURLClient(t)}
	m := ListStacksDataSourceModel{}
	resp := &datasource.ReadResponse{}
	r.readListRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not read list response")
}

// TestListStacksDataSource_Read_SendError exercises ListStacksDataSource.readListRemote against an httptest mock: transport error surfaces Could not read list response.
func TestListStacksDataSource_Read_SendError(t *testing.T) {
	r := &ListStacksDataSource{client: newTransportErrorClient(t)}
	m := ListStacksDataSourceModel{}
	resp := &datasource.ReadResponse{}
	r.readListRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not read list response")
}

// TestListStacksDataSource_Read_InvalidJSON exercises ListStacksDataSource.readListRemote against an httptest mock: success status with a malformed body surfaces Could not decode list page.
func TestListStacksDataSource_Read_InvalidJSON(t *testing.T) {
	r := &ListStacksDataSource{client: newMockClientStatus(t, 200, "{{")}
	m := ListStacksDataSourceModel{}
	resp := &datasource.ReadResponse{}
	r.readListRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not decode list page")
}
