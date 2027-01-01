package projectvalidation

import (
	"strings"
	"testing"

	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	schedulersdk "github.com/domainry/domainry-scheduler-sdk"
)

type scheduledAction struct {
	runtimeext.BusinessHandler
}

func (h scheduledAction) Descriptor() runtimeext.HandlerDescriptor {
	d := h.BusinessHandler.Descriptor()
	d.ObjectCapabilities = []runtimeext.ActionObjectCapability{{ObjectKey: "attendee", Operations: []string{runtimeext.ObjectCapabilityGet}}}
	return d
}

func TestScheduleChecksInvocationTargetNotEffectGrants(t *testing.T) {
	model, err := projectmodel.Decode([]byte(`{
 "schema_version":"1","project":{"key":"calendar","name":"Calendar","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"meeting":{"name":"Meeting","fields":{"title":"text!"}},"attendee":{"name":"Attendee","fields":{"name":"text!"}}},
 "roles":{"admin":{"name":"Admin","permissions":[]},"sync":{"name":"Sync","permissions":[],"audience":"service","assignment_mode":"system_managed"}}
}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, kind, target, want string }{
		{"declared_target", runtimeext.HandlerKindObjectOperation, "meeting", ""},
		{"effect_only", runtimeext.HandlerKindObjectOperation, "attendee", "project_definition.operation_object_undeclared"},
		{"record_action", runtimeext.HandlerKindRecordOperation, "meeting", "project_definition.schedule_action_scope_invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry := runtimeext.NewProjectExtensionRegistry()
			if err := registry.RegisterProjectExtensions(runtimeext.ProjectExtensions{
				BusinessHandlers: []runtimeext.BusinessHandler{scheduledAction{integrationMappingHandler(t, tc.kind)}},
				Definitions: runtimeext.ProjectDefinitions{Schedules: []schedulersdk.Definition{{
					Key: "sync", Revision: "1", Schedule: schedulersdk.Schedule{Type: "interval", IntervalSeconds: 300},
					Target: schedulersdk.TargetRef{Type: "runtime_operation", Owner: "business_action", Operation: "meeting.ingest", ObjectKey: tc.target, RunAsRole: "sync"},
				}}},
			}); err != nil {
				t.Fatal(err)
			}
			registry.Freeze()
			err := ValidateComposition(model, registry, nil)
			if (tc.want == "" && err != nil) || (tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want))) {
				t.Fatalf("expected %q, got %v", tc.want, err)
			}
		})
	}
}

func TestValidateCompositionResolvesScheduledWorkflowTargetPrefix(t *testing.T) {
	model, err := projectmodel.Decode([]byte(`{
  "schema_version":"1",
  "project":{"key":"payments","name":"Payments","time_zone":"UTC","initial_tenant_administrator_role":"administrator"},
  "objects":{},
  "roles":{"administrator":{"name":"Administrator","permissions":[]}},
  "identity_profiles":{}
}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name      string
		operation string
		wantCode  string
	}{
		{name: "scheduler protocol target", operation: "scheduled:payment_reconciliation"},
		{name: "unknown target", operation: "scheduled:missing", wantCode: "project_definition.schedule_workflow_unknown"},
	} {
		t.Run(test.name, func(t *testing.T) {
			registry := runtimeext.NewProjectExtensionRegistry()
			extensions := runtimeext.ProjectExtensions{Definitions: runtimeext.ProjectDefinitions{
				Workflows: []definitionmodel.WorkflowSchema{{Key: "payment_reconciliation", Name: "Payment reconciliation"}},
				Schedules: []schedulersdk.Definition{{
					Key: "payment_reconciliation", Revision: "1", Schedule: schedulersdk.Schedule{Type: "interval", IntervalSeconds: 300},
					Target: schedulersdk.TargetRef{Type: "runtime_operation", Owner: "workflow", Operation: test.operation},
				}},
			}}
			if err := registry.RegisterProjectExtensions(extensions); err != nil {
				t.Fatal(err)
			}
			registry.Freeze()
			err := ValidateComposition(model, registry, nil)
			if test.wantCode == "" && err != nil {
				t.Fatalf("scheduled workflow target rejected: %v", err)
			}
			if test.wantCode != "" && (err == nil || !strings.Contains(err.Error(), test.wantCode)) {
				t.Fatalf("validation error=%v, want %s", err, test.wantCode)
			}
		})
	}
}
