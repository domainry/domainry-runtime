package projectvalidation

import (
	"strings"
	"testing"

	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	automationmodel "github.com/domainry/domainry-runtime/runtime/domain/automation/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
)

func TestValidateCompositionRejectsAutomationFiltersBeforeStartup(t *testing.T) {
	model, err := projectmodel.Decode([]byte(`{
        "schema_version":"1",
        "project":{"key":"shop","name":"Shop","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
        "objects":{"purchase":{"name":"Purchase","fields":{"status":"select![draft|approved]=draft"}}},
        "roles":{"admin":{"name":"Admin","permissions":[]}}
    }`))
	if err != nil {
		t.Fatal(err)
	}
	for _, trigger := range []automationmodel.AutomationTriggerSchema{
		{Phase: "before", Operation: "transition", FromState: "unknown"},
		{Phase: "after", Operation: "transition", ToState: "returned"},
		{Phase: "before", Operation: "update", ChangedFields: []string{"missing"}},
	} {
		registry := runtimeext.NewProjectExtensionRegistry()
		rule := automationmodel.AutomationRuleSchema{
			Key: "stamp", Name: "Stamp", Enabled: true, ObjectKey: "purchase", Trigger: trigger,
			Instructions: []automationmodel.AutomationInstructionSchema{{Key: "event", Type: "emit_event"}},
		}
		if err := registry.RegisterProjectExtensions(runtimeext.ProjectExtensions{Definitions: runtimeext.ProjectDefinitions{AutomationRules: []automationmodel.AutomationRuleSchema{rule}}}); err != nil {
			t.Fatal(err)
		}
		registry.Freeze()
		err := ValidateComposition(model, registry, nil)
		if err == nil || !strings.Contains(err.Error(), "project_definition.automation_filter_invalid") || !strings.Contains(err.Error(), "/definitions/automation/stamp/trigger") {
			t.Fatalf("expected a filter diagnostic for %+v, got %v", trigger, err)
		}
	}
}
