package provider

import (
	"maps"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// acceptanceTest has the functions of a generated acceptance test.
type acceptanceTest struct {
	start    func() *mockServer
	testCase func(*mockServer) resource.TestCase
}

func (a acceptanceTest) run(server tfprotov6.ProviderServer) error {
	api := a.start()
	defer api.Close()
	return runCase(a.testCase(api), server)
}

// TestBehavior_AcceptanceTests runs the acceptance tests of all resources.
func TestBehavior_AcceptanceTests(t *testing.T) {
	for _, name := range slices.Sorted(maps.Keys(acceptanceTests)) {
		t.Run(name, func(t *testing.T) {
			if err := acceptanceTests[name].run(newServer(t)); err != nil {
				t.Error(err)
			}
		})
	}
}
