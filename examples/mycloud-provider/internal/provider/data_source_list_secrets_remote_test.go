package provider

import (
	"context"
	"testing"
)
import (
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// TestListSecretsDataSource_Read_Happy exercises ListSecretsDataSource.readListRemote against an httptest mock: happy path returns the success status with a JSON array body and no errors.
func TestListSecretsDataSource_Read_Happy(t *testing.T) {
	r := &ListSecretsDataSource{client: newMockClient(t, respondTo(t, wantRequest{method: "GET", path: "/workspaces/example-id/secrets"}, 200, "[{}]"))}
	m := ListSecretsDataSourceModel{}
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

// TestListSecretsDataSource_Read_NilClient exercises ListSecretsDataSource.readListRemote against an httptest mock: nil client surfaces the Client Not Configured diagnostic.
func TestListSecretsDataSource_Read_NilClient(t *testing.T) {
	r := &ListSecretsDataSource{}
	m := ListSecretsDataSourceModel{}
	resp := &datasource.ReadResponse{}
	r.readListRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Client Not Configured")
}

// TestListSecretsDataSource_Read_APIError exercises ListSecretsDataSource.readListRemote against an httptest mock: non-success status surfaces Could not read list response carrying the API error status and body.
func TestListSecretsDataSource_Read_APIError(t *testing.T) {
	r := &ListSecretsDataSource{client: newMockClientStatus(t, 500, "{\"message\":\"boom\"}")}
	m := ListSecretsDataSourceModel{}
	resp := &datasource.ReadResponse{}
	r.readListRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not read list response")
	hasErrorContaining(t, resp.Diagnostics, "{\"message\":\"boom\"}")
}

// TestListSecretsDataSource_Read_BuildError exercises ListSecretsDataSource.readListRemote against an httptest mock: malformed base URL surfaces Could not read list response.
func TestListSecretsDataSource_Read_BuildError(t *testing.T) {
	r := &ListSecretsDataSource{client: newMalformedBaseURLClient(t)}
	m := ListSecretsDataSourceModel{}
	resp := &datasource.ReadResponse{}
	r.readListRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not read list response")
}

// TestListSecretsDataSource_Read_SendError exercises ListSecretsDataSource.readListRemote against an httptest mock: transport error surfaces Could not read list response.
func TestListSecretsDataSource_Read_SendError(t *testing.T) {
	r := &ListSecretsDataSource{client: newTransportErrorClient(t)}
	m := ListSecretsDataSourceModel{}
	resp := &datasource.ReadResponse{}
	r.readListRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not read list response")
}

// TestListSecretsDataSource_Read_InvalidJSON exercises ListSecretsDataSource.readListRemote against an httptest mock: success status with a malformed body surfaces Could not decode list page.
func TestListSecretsDataSource_Read_InvalidJSON(t *testing.T) {
	r := &ListSecretsDataSource{client: newMockClientStatus(t, 200, "{{")}
	m := ListSecretsDataSourceModel{}
	resp := &datasource.ReadResponse{}
	r.readListRemote(context.Background(), &m, resp)
	hasErrorContaining(t, resp.Diagnostics, "Could not decode list page")
}
