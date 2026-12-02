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

func testAccInstanceResourceConfig(serverURL string, name string) string {
	return fmt.Sprintf("provider \"mycloud\" {\n  endpoint = \"%s\"\n  bearer_token = \"example\"\n}\nresource \"mycloud_instance\" \"example\" {\n  api_version = \"%s\"\n  kind = \"example\"\n  labels = {\n    \"key\" = \"example\"\n  }\n  name = \"example\"\n  spec = {\n    containers = [{\n      image = \"example\"\n      image_pull_policy = \"example\"\n      name = \"example\"\n    }]\n  }\n  status = {\n    phase = \"example\"\n  }\n  workspace = \"example\"\n}\n", serverURL, name)
}

// newInstanceResourceMockServer starts an API with the operations of InstanceResource.
func newInstanceResourceMockServer() *mockServer {
	server := newMockServer()
	server.create = mockOperation{method: "POST", path: "/workspaces/{workspace}/instances", status: 201, security: [][]string{{"bearerAuth"}}}
	server.read = mockOperation{method: "GET", path: "/workspaces/{workspace}/instances/{name}", status: 200, security: [][]string{{"bearerAuth"}}}
	server.update = mockOperation{method: "PUT", path: "/workspaces/{workspace}/instances/{name}", status: 200, security: [][]string{{"bearerAuth"}}}
	server.remove = mockOperation{method: "DELETE", path: "/workspaces/{workspace}/instances/{name}", status: 200, security: [][]string{{"bearerAuth"}}}
	server.identifier = []string{"name"}
	server.newIdentifier = "example-id"
	server.properties = map[string][]string{"name": []string{"name"}, "workspace": []string{"workspace"}}
	server.credentials = map[string]credentialCheck{"bearerAuth": bearerCheck("example")}
	return server
}

// testAccInstanceResourceCase creates, updates, imports and destroys the resource.
func testAccInstanceResourceCase(server *mockServer) resource.TestCase {
	return resource.TestCase{ProtoV6ProviderFactories: map[string]func() (tfprotov6.ProviderServer, error){"mycloud": providerserver.NewProtocol6WithError(New("test")())}, CheckDestroy: server.checkDestroy, Steps: []resource.TestStep{resource.TestStep{Config: testAccInstanceResourceConfig(server.URL, "example"), Check: resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttrSet("mycloud_instance.example", "name"), resource.TestCheckResourceAttr("mycloud_instance.example", "api_version", "example"))}, resource.TestStep{Config: testAccInstanceResourceConfig(server.URL, "updated"), Check: resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttrSet("mycloud_instance.example", "name"), resource.TestCheckResourceAttr("mycloud_instance.example", "api_version", "updated"))}, resource.TestStep{ResourceName: "mycloud_instance.example", ImportState: true, ImportStateIdFunc: importID("mycloud_instance.example", ":", "workspace", "name"), ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "name"}}}
}

// TestAccInstanceResourceLifecycle verifies create, update, delete, and import flows against a mock API.
// It runs Terraform, so it is skipped unless TF_ACC is set (see make testacc).
func TestAccInstanceResourceLifecycle(t *testing.T) {
	server := newInstanceResourceMockServer()
	defer server.Close()
	resource.Test(t, testAccInstanceResourceCase(server))
}
