package provider

import (
	"context"
	"testing"
)
import (
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// TestListConfigsDataSource_Read_Happy exercises ListConfigsDataSource.readListRemote against an httptest mock: happy path returns the success status with a JSON array body and no errors.
func TestListConfigsDataSource_Read_Happy(t *testing.T) {
	r := &ListConfigsDataSource{client: newMockClient(t, respondTo(t, wantRequest{method: "GET", path: "/workspaces/example-id/configs"}, 200, "[{}]"))}
	m := ListConfigsDataSourceModel{}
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

// TestListConfigsDataSource_Read_NilClient exercises ListConfigsDataSource.readListRemote against an httptest mock: nil client surfaces the Client Not Configured diagnostic.
func TestListConfigsDataSource_Read_NilClient(t *testing.T) {
	r := &ListConfigsDataSource{}
	m := ListConfigsDataSourceModel{}
	resp := &datasource.ReadResponse{}
	r.readListRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Client Not Configured")
}

// TestListConfigsDataSource_Read_APIError exercises ListConfigsDataSource.readListRemote against an httptest mock: non-success status surfaces Could not read list response carrying the API error status and body.
func TestListConfigsDataSource_Read_APIError(t *testing.T) {
	r := &ListConfigsDataSource{client: newMockClientStatus(t, 500, "{\"message\":\"boom\"}")}
	m := ListConfigsDataSourceModel{}
	resp := &datasource.ReadResponse{}
	r.readListRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not read list response")
	hasErrorContaining(t, resp.Diagnostics, "{\"message\":\"boom\"}")
}

// TestListConfigsDataSource_Read_BuildError exercises ListConfigsDataSource.readListRemote against an httptest mock: malformed base URL surfaces Could not read list response.
func TestListConfigsDataSource_Read_BuildError(t *testing.T) {
	r := &ListConfigsDataSource{client: newMalformedBaseURLClient(t)}
	m := ListConfigsDataSourceModel{}
	resp := &datasource.ReadResponse{}
	r.readListRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not read list response")
}

// TestListConfigsDataSource_Read_SendError exercises ListConfigsDataSource.readListRemote against an httptest mock: transport error surfaces Could not read list response.
func TestListConfigsDataSource_Read_SendError(t *testing.T) {
	r := &ListConfigsDataSource{client: newTransportErrorClient(t)}
	m := ListConfigsDataSourceModel{}
	resp := &datasource.ReadResponse{}
	r.readListRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not read list response")
}

// TestListConfigsDataSource_Read_InvalidJSON exercises ListConfigsDataSource.readListRemote against an httptest mock: success status with a malformed body surfaces Could not decode list page.
func TestListConfigsDataSource_Read_InvalidJSON(t *testing.T) {
	r := &ListConfigsDataSource{client: newMockClientStatus(t, 200, "{{")}
	m := ListConfigsDataSourceModel{}
	resp := &datasource.ReadResponse{}
	r.readListRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not decode list page")
}
