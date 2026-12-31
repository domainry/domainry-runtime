package composition

import (
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"testing"
)

func TestActionProjectRevisionIncludesFrozenRules(t *testing.T) {
	revision := func(model, field string, reverse bool) string {
		t.Helper()
		registry := runtimeext.NewProjectExtensionRegistry()
		sets := []runtimeext.RecordPolicySet{
			{ObjectKey: "purchase", RequireWhen: []runtimeext.RequireWhen{{Key: "details", Field: "status", OneOf: []string{"open"}, RequiredFields: []string{field}}}},
			{ObjectKey: "item", RequireWhen: []runtimeext.RequireWhen{{Key: "details", Field: "status", OneOf: []string{"active"}, RequiredFields: []string{"sku"}}}},
		}
		if reverse {
			sets[0], sets[1] = sets[1], sets[0]
		}
		if err := registry.RegisterProjectExtensions(runtimeext.ProjectExtensions{Definitions: runtimeext.ProjectDefinitions{RecordPolicies: sets}}); err != nil {
			t.Fatal(err)
		}
		registry.Freeze()
		return ActionProjectRevision(model, registry)
	}
	first := revision("m1", "amount", false)
	if first != revision("m1", "amount", true) {
		t.Fatal("registration order changed revision")
	}
	if first == revision("m1", "supplier", false) || first == revision("m2", "amount", false) || first == ActionProjectRevision("m1", nil) {
		t.Fatal("model, definition or absence of rules did not change revision")
	}
}
