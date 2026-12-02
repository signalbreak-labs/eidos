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

func testAccNetworkResourceConfig(serverURL string, name string) string {
	return fmt.Sprintf("provider \"mycloud\" {\n  endpoint = \"%s\"\n  bearer_token = \"example\"\n}\nresource \"mycloud_network\" \"example\" {\n  api_version = \"%s\"\n  kind = \"example\"\n  name = \"example\"\n  spec = {\n    ip_address = \"example\"\n    ports = [{\n      name = \"example\"\n      port = 0\n      protocol = \"example\"\n    }]\n    selector = {\n      \"key\" = \"example\"\n    }\n  }\n  status = {\n    load_balancer = null\n  }\n  workspace = \"example\"\n}\n", serverURL, name)
}

// newNetworkResourceMockServer starts an API with the operations of NetworkResource.
func newNetworkResourceMockServer() *mockServer {
	server := newMockServer()
	server.create = mockOperation{method: "POST", path: "/workspaces/{workspace}/networks", status: 201, security: [][]string{{"bearerAuth"}}}
	server.read = mockOperation{method: "GET", path: "/workspaces/{workspace}/networks/{name}", status: 200, security: [][]string{{"bearerAuth"}}}
	server.update = mockOperation{method: "PUT", path: "/workspaces/{workspace}/networks/{name}", status: 200, security: [][]string{{"bearerAuth"}}}
	server.remove = mockOperation{method: "DELETE", path: "/workspaces/{workspace}/networks/{name}", status: 200, security: [][]string{{"bearerAuth"}}}
	server.identifier = []string{"name"}
	server.newIdentifier = "example-id"
	server.properties = map[string][]string{"name": []string{"name"}, "workspace": []string{"workspace"}}
	server.credentials = map[string]credentialCheck{"bearerAuth": bearerCheck("example")}
	return server
}

// testAccNetworkResourceCase creates, updates, imports and destroys the resource.
func testAccNetworkResourceCase(server *mockServer) resource.TestCase {
	return resource.TestCase{ProtoV6ProviderFactories: map[string]func() (tfprotov6.ProviderServer, error){"mycloud": providerserver.NewProtocol6WithError(New("test")())}, CheckDestroy: server.checkDestroy, Steps: []resource.TestStep{resource.TestStep{Config: testAccNetworkResourceConfig(server.URL, "example"), Check: resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttrSet("mycloud_network.example", "name"), resource.TestCheckResourceAttr("mycloud_network.example", "api_version", "example"))}, resource.TestStep{Config: testAccNetworkResourceConfig(server.URL, "updated"), Check: resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttrSet("mycloud_network.example", "name"), resource.TestCheckResourceAttr("mycloud_network.example", "api_version", "updated"))}, resource.TestStep{ResourceName: "mycloud_network.example", ImportState: true, ImportStateIdFunc: importID("mycloud_network.example", ":", "workspace", "name"), ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "name"}}}
}

// TestAccNetworkResourceLifecycle verifies create, update, delete, and import flows against a mock API.
// It runs Terraform, so it is skipped unless TF_ACC is set (see make testacc).
func TestAccNetworkResourceLifecycle(t *testing.T) {
	server := newNetworkResourceMockServer()
	defer server.Close()
	resource.Test(t, testAccNetworkResourceCase(server))
}
