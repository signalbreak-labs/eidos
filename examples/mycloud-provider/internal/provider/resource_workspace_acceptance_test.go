package provider

import (
	"fmt"
	"testing"
)
import (
	providerserver "github.com/hashicorp/terraform-plugin-framework/providerserver"
	tfprotov6 "github.com/hashicorp/terraform-plugin-go/tfprotov6"
	resource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func testAccWorkspaceResourceConfig(serverURL string, name string) string {
	return fmt.Sprintf("provider \"mycloud\" {\n  endpoint = \"%s\"\n  bearer_token = \"example\"\n}\nresource \"mycloud_workspace\" \"example\" {\n  api_version = \"%s\"\n  kind = \"example\"\n  labels = {\n    \"key\" = \"example\"\n  }\n  name = \"example\"\n  status = {\n    phase = \"example\"\n  }\n}\n", serverURL, name)
}

// newWorkspaceResourceMockServer starts an API with the operations of WorkspaceResource.
func newWorkspaceResourceMockServer() *mockServer {
	server := newMockServer()
	server.create = mockOperation{method: "POST", path: "/workspaces", status: 201, security: [][]string{{"bearerAuth"}}}
	server.read = mockOperation{method: "GET", path: "/workspaces/{name}", status: 200, security: [][]string{{"bearerAuth"}}}
	server.update = mockOperation{method: "PUT", path: "/workspaces/{name}", status: 200, security: [][]string{{"bearerAuth"}}}
	server.remove = mockOperation{method: "DELETE", path: "/workspaces/{name}", status: 200, security: [][]string{{"bearerAuth"}}}
	server.identifier = []string{"name"}
	server.newIdentifier = "example-id"
	server.properties = map[string][]string{"name": []string{"name"}}
	server.credentials = map[string]credentialCheck{"bearerAuth": bearerCheck("example")}
	return server
}

// testAccWorkspaceResourceCase creates, updates, imports and destroys the resource.
func testAccWorkspaceResourceCase(server *mockServer) resource.TestCase {
	return resource.TestCase{ProtoV6ProviderFactories: map[string]func() (tfprotov6.ProviderServer, error){"mycloud": providerserver.NewProtocol6WithError(New("test")())}, CheckDestroy: server.checkDestroy, Steps: []resource.TestStep{resource.TestStep{Config: testAccWorkspaceResourceConfig(server.URL, "example"), Check: resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttrSet("mycloud_workspace.example", "name"), resource.TestCheckResourceAttr("mycloud_workspace.example", "api_version", "example"))}, resource.TestStep{Config: testAccWorkspaceResourceConfig(server.URL, "updated"), Check: resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttrSet("mycloud_workspace.example", "name"), resource.TestCheckResourceAttr("mycloud_workspace.example", "api_version", "updated"))}, resource.TestStep{ResourceName: "mycloud_workspace.example", ImportState: true, ImportStateIdFunc: importID("mycloud_workspace.example", "", "name"), ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "name"}}}
}

// TestAccWorkspaceResourceLifecycle verifies create, update, delete, and import flows against a mock API.
// It runs Terraform, so it is skipped unless TF_ACC is set (see make testacc).
func TestAccWorkspaceResourceLifecycle(t *testing.T) {
	server := newWorkspaceResourceMockServer()
	defer server.Close()
	resource.Test(t, testAccWorkspaceResourceCase(server))
}
