package runtimeext

import (
	"errors"
	"testing"
)

func TestRecordPolicyRegistryFreezesNestedValuesAndRejectsDuplicates(t *testing.T) {
	flag := false
	set := RecordPolicySet{
		ObjectKey:            "order",
		ThresholdPermissions: []ThresholdPermission{{Key: "high", Field: "amount", Operator: CompareGT, Threshold: "5000", Permission: "order.approve", Operations: []string{"update"}}},
		AtLeastOneOf:         []AtLeastOneOf{{Key: "context", Fields: []string{"supplier", "client"}}},
		StateMachine: &StateMachine{Key: "flow", Field: "state", Initial: "open", Transitions: []Transition{{
			From: "open", To: "done", ActionKey: "order.complete", UnchangedFields: []string{"amount"},
		}}},
		CompareFields: []CompareFields{{Key: "budget", Left: "amount", Operator: CompareLTE, Right: "limit"}},
		RequireTrue:   []RequireTrue{{Key: "terms", Field: "accepted"}},
		RequireWhen:   []RequireWhen{{Key: "reason", Field: "accepted", EqualsBool: &flag, RequiredFields: []string{"reason"}}},
		FieldLocks:    []FieldLock{{Key: "done", StateField: "state", States: []string{"done"}, Fields: []string{"amount"}}},
	}
	registry := NewProjectExtensionRegistry()
	register := func(policies ...RecordPolicySet) error {
		return registry.RegisterProjectExtensions(ProjectExtensions{Definitions: ProjectDefinitions{RecordPolicies: policies}})
	}
	if err := register(set, set); !errors.Is(err, ErrProjectDefinitionDuplicate) || len(registry.Descriptors()) != 0 {
		t.Fatalf("registration must be atomic: %v", err)
	}
	if err := register(set); err != nil {
		t.Fatal(err)
	}
	if err := register(set); !errors.Is(err, ErrProjectDefinitionDuplicate) {
		t.Fatalf("duplicate: %v", err)
	}
	before := registry.ProjectDefinitionIdentities()
	if len(before) != 1 || before[0].Kind != ProjectDefinitionRecordPolicy || before[0].Key != "order" || len(before[0].SHA256) != 64 {
		t.Fatalf("definition identity: %+v", before)
	}
	registry.Freeze()
	if err := register(set); !errors.Is(err, ErrProjectExtensionRegistryFrozen) {
		t.Fatalf("frozen: %v", err)
	}
	for _, copy := range []RecordPolicySet{set, registry.ProjectDefinitions().RecordPolicies[0]} {
		copy.StateMachine.Transitions[0].UnchangedFields[0] = "note"
		*copy.RequireWhen[0].EqualsBool = true
		copy.FieldLocks[0].Fields[0] = "note"
		copy.ThresholdPermissions[0].Operations[0] = "delete"
		copy.AtLeastOneOf[0].Fields[0] = "note"
		copy.CompareFields[0].Operator = CompareGT
		copy.RequireTrue[0].Field = "note"
	}
	after := registry.ProjectDefinitions().RecordPolicies[0]
	if after.ThresholdPermissions[0].Operations[0] != "update" || after.AtLeastOneOf[0].Fields[0] != "supplier" || after.CompareFields[0].Operator != CompareLTE || after.RequireTrue[0].Field != "accepted" {
		t.Fatalf("mutable assertion: %+v", after)
	}
	if after.StateMachine.Transitions[0].UnchangedFields[0] != "amount" || *after.RequireWhen[0].EqualsBool || after.FieldLocks[0].Fields[0] != "amount" {
		t.Fatalf("registry leaked mutable references: %+v", after)
	}
	if got := registry.Descriptors(); len(got) != 1 || got[0].Key != "record_policy:order" || *got[0].ProjectDefinition != before[0] {
		t.Fatalf("descriptor: %+v", got)
	}
}
