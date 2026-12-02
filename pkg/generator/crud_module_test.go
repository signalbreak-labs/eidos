package generator_test

import (
	"testing"
)

// TestGeneratedModule_Crud runs resources of a generated provider through
// plans, applies, refreshes, imports and state upgrades, the way Terraform
// does. See testdata/behavior/crud_behavior_test.go.
func TestGeneratedModule_Crud(t *testing.T) {
	dir := generateModule(t, readTestdata(t, "behavior/crud.yaml"), readTestdata(t, "behavior/crud_config.yaml"), map[string]string{
		"internal/provider/protocol_test.go":      readTestdata(t, "behavior/protocol_test.go"),
		"internal/provider/crud_behavior_test.go": readTestdata(t, "behavior/crud_behavior_test.go"),
	})
	if addTerraformRunner(t, dir) == 0 {
		t.Error("there are no acceptance tests")
	}
	runGo(t, dir, "mod", "tidy")
	runGo(t, dir, "vet", "./...")
	// This includes the generated tests of the remote helpers, and the
	// acceptance tests, but the latter without Terraform.
	runGo(t, dir, "test", "-skip", "^TestAcc", "./internal/provider")
}
