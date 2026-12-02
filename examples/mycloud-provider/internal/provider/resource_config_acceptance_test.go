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

func testAccConfigResourceConfig(serverURL string, name string) string {
	return fmt.Sprintf("provider \"mycloud\" {\n  endpoint = \"%s\"\n  bearer_token = \"example\"\n}\nresource \"mycloud_config\" \"example\" {\n  api_version = \"%s\"\n  data = {\n    \"key\" = \"example\"\n  }\n  kind = \"example\"\n  name = \"example\"\n  workspace = \"example\"\n}\n", serverURL, name)
}

// newConfigResourceMockServer starts an API with the operations of ConfigResource.
func newConfigResourceMockServer() *mockServer {
	server := newMockServer()
	server.create = mockOperation{method: "POST", path: "/workspaces/{workspace}/configs", status: 201, security: [][]string{{"bearerAuth"}}}
	server.read = mockOperation{method: "GET", path: "/workspaces/{workspace}/configs/{name}", status: 200, security: [][]string{{"bearerAuth"}}}
	server.update = mockOperation{method: "PUT", path: "/workspaces/{workspace}/configs/{name}", status: 200, security: [][]string{{"bearerAuth"}}}
	server.remove = mockOperation{method: "DELETE", path: "/workspaces/{workspace}/configs/{name}", status: 200, security: [][]string{{"bearerAuth"}}}
	server.identifier = []string{"name"}
	server.newIdentifier = "example-id"
	server.properties = map[string][]string{"name": []string{"name"}, "workspace": []string{"workspace"}}
	server.credentials = map[string]credentialCheck{"bearerAuth": bearerCheck("example")}
	return server
}

// testAccConfigResourceCase creates, updates, imports and destroys the resource.
func testAccConfigResourceCase(server *mockServer) resource.TestCase {
	return resource.TestCase{ProtoV6ProviderFactories: map[string]func() (tfprotov6.ProviderServer, error){"mycloud": providerserver.NewProtocol6WithError(New("test")())}, CheckDestroy: server.checkDestroy, Steps: []resource.TestStep{resource.TestStep{Config: testAccConfigResourceConfig(server.URL, "example"), Check: resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttrSet("mycloud_config.example", "name"), resource.TestCheckResourceAttr("mycloud_config.example", "api_version", "example"))}, resource.TestStep{Config: testAccConfigResourceConfig(server.URL, "updated"), Check: resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttrSet("mycloud_config.example", "name"), resource.TestCheckResourceAttr("mycloud_config.example", "api_version", "updated"))}, resource.TestStep{ResourceName: "mycloud_config.example", ImportState: true, ImportStateIdFunc: importID("mycloud_config.example", ":", "workspace", "name"), ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "name"}}}
}

// TestAccConfigResourceLifecycle verifies create, update, delete, and import flows against a mock API.
// It runs Terraform, so it is skipped unless TF_ACC is set (see make testacc).
func TestAccConfigResourceLifecycle(t *testing.T) {
	server := newConfigResourceMockServer()
	defer server.Close()
	resource.Test(t, testAccConfigResourceCase(server))
}
