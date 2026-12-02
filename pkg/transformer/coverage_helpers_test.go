package transformer

import (
	"testing"

	"github.com/signalbreak-labs/eidos/pkg/config"
	"github.com/signalbreak-labs/eidos/pkg/ir"
)

// TestResourceOverrideMatches verifies ResourceOverrideMatches matches a
// resource by name or operation identity.
func TestResourceOverrideMatches(t *testing.T) {
	r := ir.ResourceIR{
		Name:            "pet",
		FullName:        "mycloud_pet",
		SourceOperation: "createPet",
	}

	if !ResourceOverrideMatches(r, config.ResourceOverride{Schema: "pet"}) {
		t.Error("expected override schema pet to match resource pet")
	}
	if !ResourceOverrideMatches(r, config.ResourceOverride{Schema: "mycloud_pet"}) {
		t.Error("expected override schema mycloud_pet to match")
	}
	if !ResourceOverrideMatches(r, config.ResourceOverride{Operation: "createPet"}) {
		t.Error("expected override operation createPet to match SourceOperation")
	}
	if ResourceOverrideMatches(r, config.ResourceOverride{Schema: "dog"}) {
		t.Error("expected override schema dog not to match resource pet")
	}
}

// TestOverrideMatchesEntity verifies OverrideMatchesEntity matches an entity
// by its source operation or name.
func TestOverrideMatchesEntity(t *testing.T) {
	m := ir.OperationMappingIR{Method: "POST", PathTemplate: "/pets"}

	if !OverrideMatchesEntity("createPet", m, "createPet", "pet") {
		t.Error("expected override operation createPet to match source operation")
	}
	if !OverrideMatchesEntity("createPet", m, "pet", "pet") {
		t.Error("expected override name pet to match entity name")
	}
	if OverrideMatchesEntity("createPet", m, "deletePet", "dog") {
		t.Error("expected unrelated override not to match")
	}
}
