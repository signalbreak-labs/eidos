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

func testAccProjectResourceConfig(serverURL string, name string) string {
	return fmt.Sprintf("provider \"mycloud\" {\n  endpoint = \"%s\"\n  bearer_token = \"example\"\n}\nresource \"mycloud_project\" \"example\" {\n  default_branch = \"%s\"\n  description = \"example\"\n  full_name = \"example\"\n  html_url = \"example\"\n  id = 0\n  name = \"example\"\n  organization = \"example\"\n  private = true\n  project = \"example\"\n}\n", serverURL, name)
}

// newProjectResourceMockServer starts an API with the operations of ProjectResource.
func newProjectResourceMockServer() *mockServer {
	server := newMockServer()
	server.create = mockOperation{method: "POST", path: "/organizations/{organization}/projects", status: 201, security: [][]string{{"bearerAuth"}}}
	server.read = mockOperation{method: "GET", path: "/organizations/{organization}/projects/{project}", status: 200, security: [][]string{{"bearerAuth"}}}
	server.update = mockOperation{method: "PATCH", path: "/organizations/{organization}/projects/{project}", status: 200, security: [][]string{{"bearerAuth"}}}
	server.remove = mockOperation{method: "DELETE", path: "/organizations/{organization}/projects/{project}", status: 204, security: [][]string{{"bearerAuth"}}}
	server.identifier = []string{"id"}
	server.newIdentifier = 1
	server.properties = map[string][]string{"id": []string{"id"}, "organization": []string{"organization"}, "project": []string{"project"}}
	server.kinds = map[string]string{"id": "number"}
	server.credentials = map[string]credentialCheck{"bearerAuth": bearerCheck("example")}
	return server
}

// testAccProjectResourceCase creates, updates, imports and destroys the resource.
func testAccProjectResourceCase(server *mockServer) resource.TestCase {
	return resource.TestCase{ProtoV6ProviderFactories: map[string]func() (tfprotov6.ProviderServer, error){"mycloud": providerserver.NewProtocol6WithError(New("test")())}, CheckDestroy: server.checkDestroy, Steps: []resource.TestStep{resource.TestStep{Config: testAccProjectResourceConfig(server.URL, "example"), Check: resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttrSet("mycloud_project.example", "id"), resource.TestCheckResourceAttr("mycloud_project.example", "default_branch", "example"))}, resource.TestStep{Config: testAccProjectResourceConfig(server.URL, "updated"), Check: resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttrSet("mycloud_project.example", "id"), resource.TestCheckResourceAttr("mycloud_project.example", "default_branch", "updated"))}, resource.TestStep{ResourceName: "mycloud_project.example", ImportState: true, ImportStateIdFunc: importID("mycloud_project.example", ":", "organization", "project"), ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "project"}}}
}

// TestAccProjectResourceLifecycle verifies create, update, delete, and import flows against a mock API.
// It runs Terraform, so it is skipped unless TF_ACC is set (see make testacc).
func TestAccProjectResourceLifecycle(t *testing.T) {
	server := newProjectResourceMockServer()
	defer server.Close()
	resource.Test(t, testAccProjectResourceCase(server))
}
