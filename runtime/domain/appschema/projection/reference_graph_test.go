package projection

import (
	"encoding/json"
	"strings"
	"testing"

	appschemamodel "github.com/domainry/domainry-runtime/runtime/domain/appschema/model"
	automationmodel "github.com/domainry/domainry-runtime/runtime/domain/automation/model"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

func TestReferenceGraphKeepsResourceTypesDistinctAndStopsAtHiddenObjects(t *testing.T) {
	relation := func(name, target string) definitionmodel.FieldSchema {
		return definitionmodel.FieldSchema{Key: name, Type: "relation", Validation: definitionmodel.FieldValidation{Target: target}}
	}
	snapshot := appschemamodel.ApplicationSchemaSnapshot{
		ProjectKey: "sales", SchemaVersion: "model", SchemaHash: "visible",
		Objects: []definitionmodel.ObjectSchema{
			{Key: "customer", Fields: []definitionmodel.FieldSchema{relation("latest", "order")}},
			{Key: "order", Fields: []definitionmodel.FieldSchema{relation("buyer", "customer"), relation("private", "restricted")}},
			{Key: "invoice", Fields: []definitionmodel.FieldSchema{relation("source", "order")}},
		},
		Actions:   []definitionmodel.ActionSchema{{Key: "customer", ObjectKey: "invoice"}, {Key: "filtered", ObjectKey: "restricted"}},
		Workflows: []definitionmodel.WorkflowSchema{{Key: "review", TriggerContract: &definitionmodel.WorkflowTriggerContract{ObjectKey: "order"}}},
	}
	graph := BuildReferenceGraph(snapshot)
	encoded, err := json.Marshal(graph)
	if err != nil || strings.Contains(string(encoded), "restricted") || len(graph.Edges) != 5 {
		t.Fatalf("graph=%s err=%v", encoded, err)
	}
	if graph.Hash == "" || graph.Hash != BuildReferenceGraph(snapshot).Hash {
		t.Fatal("unstable graph identity")
	}
	impact := graph.Impact(ResourceID{"object", "customer"})
	if !impact.DeletionBlocked || len(impact.DirectConsumers) != 1 || len(impact.DirectDependencies) != 1 || len(impact.IndirectConsumers) != 3 {
		t.Fatalf("impact=%+v", impact)
	}
	other := graph.Impact(ResourceID{"action", "customer"})
	if other.DeletionBlocked || len(other.DirectDependencies) != 1 || other.DirectDependencies[0].ToKey != "invoice" {
		t.Fatalf("type collision: %+v", other)
	}
	missing := graph.Impact(ResourceID{"object", "restricted"})
	if missing.DeletionBlocked || len(missing.DirectConsumers)+len(missing.IndirectConsumers)+len(missing.DirectDependencies) != 0 {
		t.Fatalf("hidden impact=%+v", missing)
	}
}

func TestReferenceGraphFollowsTypedInstructionAndDictionaryReferences(t *testing.T) {
	snapshot := appschemamodel.ApplicationSchemaSnapshot{
		Dictionaries: []appschemamodel.DictionarySchema{{Key: "stage"}},
		Objects: []definitionmodel.ObjectSchema{{Key: "customer", Fields: []definitionmodel.FieldSchema{
			{Key: "stage", Config: map[string]any{"dictionary_key": "stage"}},
		}}},
		Actions:   []definitionmodel.ActionSchema{{Key: "approve", ObjectKey: "customer"}},
		Workflows: []definitionmodel.WorkflowSchema{{Key: "review", ActionContract: &definitionmodel.WorkflowActionContract{ActionKey: "approve"}}},
		AutomationRules: []automationmodel.AutomationRuleSchema{{Key: "on_change", Instructions: []automationmodel.AutomationInstructionSchema{
			{Type: "start_workflow", Key: "request", Config: map[string]any{"workflow_key": "review"}},
		}}},
	}
	graph := BuildReferenceGraph(snapshot)
	impact := graph.Impact(ResourceID{"dictionary", "stage"})
	if len(impact.DirectConsumers) != 1 || len(impact.IndirectConsumers) != 3 || impact.IndirectConsumers[2].FromKey != "on_change" {
		t.Fatalf("missing reference chain: %+v", impact)
	}
}
