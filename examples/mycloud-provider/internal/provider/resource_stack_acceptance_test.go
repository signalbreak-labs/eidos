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

func testAccStackResourceConfig(serverURL string, name string) string {
	return fmt.Sprintf("provider \"mycloud\" {\n  endpoint = \"%s\"\n  bearer_token = \"example\"\n}\nresource \"mycloud_stack\" \"example\" {\n  api_version = \"%s\"\n  kind = \"example\"\n  name = \"example\"\n  spec = {\n    replicas = 0\n    selector = {\n      \"key\" = \"example\"\n    }\n  }\n  status = {\n    ready_replicas = 0\n  }\n  workspace = \"example\"\n}\n", serverURL, name)
}

// newStackResourceMockServer starts an API with the operations of StackResource.
func newStackResourceMockServer() *mockServer {
	server := newMockServer()
	server.create = mockOperation{method: "POST", path: "/workspaces/{workspace}/stacks", status: 201, security: [][]string{{"bearerAuth"}}}
	server.read = mockOperation{method: "GET", path: "/workspaces/{workspace}/stacks/{name}", status: 200, security: [][]string{{"bearerAuth"}}}
	server.update = mockOperation{method: "PUT", path: "/workspaces/{workspace}/stacks/{name}", status: 200, security: [][]string{{"bearerAuth"}}}
	server.remove = mockOperation{method: "DELETE", path: "/workspaces/{workspace}/stacks/{name}", status: 200, security: [][]string{{"bearerAuth"}}}
	server.identifier = []string{"name"}
	server.newIdentifier = "example-id"
	server.properties = map[string][]string{"name": []string{"name"}, "workspace": []string{"workspace"}}
	server.credentials = map[string]credentialCheck{"bearerAuth": bearerCheck("example")}
	return server
}

// testAccStackResourceCase creates, updates, imports and destroys the resource.
func testAccStackResourceCase(server *mockServer) resource.TestCase {
	return resource.TestCase{ProtoV6ProviderFactories: map[string]func() (tfprotov6.ProviderServer, error){"mycloud": providerserver.NewProtocol6WithError(New("test")())}, CheckDestroy: server.checkDestroy, Steps: []resource.TestStep{resource.TestStep{Config: testAccStackResourceConfig(server.URL, "example"), Check: resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttrSet("mycloud_stack.example", "name"), resource.TestCheckResourceAttr("mycloud_stack.example", "api_version", "example"))}, resource.TestStep{Config: testAccStackResourceConfig(server.URL, "updated"), Check: resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttrSet("mycloud_stack.example", "name"), resource.TestCheckResourceAttr("mycloud_stack.example", "api_version", "updated"))}, resource.TestStep{ResourceName: "mycloud_stack.example", ImportState: true, ImportStateIdFunc: importID("mycloud_stack.example", ":", "workspace", "name"), ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "name"}}}
}

// TestAccStackResourceLifecycle verifies create, update, delete, and import flows against a mock API.
// It runs Terraform, so it is skipped unless TF_ACC is set (see make testacc).
func TestAccStackResourceLifecycle(t *testing.T) {
	server := newStackResourceMockServer()
	defer server.Close()
	resource.Test(t, testAccStackResourceCase(server))
}
