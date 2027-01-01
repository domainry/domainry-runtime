package runtime_test

import (
	"path/filepath"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/idempotency"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	integrationsdk "github.com/domainry/domainry-integration-sdk"
	"github.com/domainry/domainry-runtime/examples/servicedesk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	recordtimerapplication "github.com/domainry/domainry-runtime/runtime/application/recordtimer"
	workflowapplication "github.com/domainry/domainry-runtime/runtime/application/workflow"
	hostruntime "github.com/domainry/domainry-runtime/runtime/bootstrap/runtime"
	"github.com/domainry/domainry-runtime/runtime/bootstrap/testkit"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	projectvalidation "github.com/domainry/domainry-runtime/runtime/domain/project/validation"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordtimerprojection "github.com/domainry/domainry-runtime/runtime/domain/recordtimer/projection"
	workflowmodel "github.com/domainry/domainry-runtime/runtime/domain/workflow/model"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	recordstore "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/record"
	workflowstore "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/workflow"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

// The Integration module has authenticated the provider and selected one
// mapping. Exercise the actual Runtime trigger boundary below that point.
type callbackHost struct {
	workflows *workflowapplication.WorkflowApplicationService
	timers    *recordtimerapplication.RecordTimerApplicationService
	sink      integrationsdk.TriggerSink
	store     *database.RuntimeStore
	order     definitionmodel.ObjectSchema
}

func openCallbackHost(t *testing.T, path string, flow definitionmodel.WorkflowSchema) callbackHost {
	t.Helper()
	return openCallbackHostWithIdentity(t, path, flow, hostruntime.CallbackPrincipalsForTest())
}

func openCallbackHostWithIdentity(t *testing.T, path string, flow definitionmodel.WorkflowSchema, resolver identitysdk.PrincipalResolver) callbackHost {
	t.Helper()
	model, err := projectmodel.Decode([]byte(servicedesk.Model()))
	if err != nil {
		t.Fatal(err)
	}
	ext, err := servicedesk.Extensions(nil)
	if err != nil {
		t.Fatal(err)
	}
	ext.Definitions.Workflows = []definitionmodel.WorkflowSchema{flow}
	registry := runtimeext.NewProjectExtensionRegistry()
	if err := registry.RegisterProjectExtensions(ext); err != nil {
		t.Fatal(err)
	}
	registry.Freeze()
	if err := projectvalidation.ValidateComposition(model, registry, nil); err != nil {
		t.Fatal(err)
	}
	compiled, err := projectmodel.Compile(model)
	if err != nil {
		t.Fatal(err)
	}
	store, err := database.OpenContext(t.Context(), config.Config{DatabaseDriver: "sqlite", DBPath: path})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err = store.EnsureRuntimeSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	services := testkit.NewRuntimeServices(t.Context(), testkit.RuntimeServicesConfig{
		Store: store, ProjectKey: compiled.ProjectKey, Name: compiled.ProjectName, SchemaVersion: "1",
		Objects:            append(compiled.Objects, recordtimerprojection.RecordTimerSystemObjects()...),
		IdentityPrincipals: resolver,
		ProjectExtensions:  registry,
		WorkflowDecisions:  workflowstore.NewWorkflowDecisionStore(store),
	})
	scope := principalmodel.NewSystemScope(principalmodel.SystemScopeInstallation, "initialize event workflows")
	if err := services.Applications().Workflows.InitializePublishedWorkflowDefinitions(t.Context(), ext.Definitions.Workflows, scope); err != nil {
		t.Fatal(err)
	}
	return callbackHost{
		workflows: services.Applications().Workflows, timers: services.Applications().RecordTimers,
		sink: hostruntime.IntegrationTriggerForTest(services, resolver), store: store, order: compiled.Objects[0],
	}
}

func callbackFlow() definitionmodel.WorkflowSchema {
	return definitionmodel.WorkflowSchema{
		Key: "field_service", Name: "Service event", Enabled: true,
		TriggerContract: &definitionmodel.WorkflowTriggerContract{Type: "integration_event"},
		Graph:           &definitionmodel.WorkflowGraphSchema{Version: 2, Nodes: []definitionmodel.WorkflowGraphNode{{ID: "start", Type: "trigger"}}},
	}
}

func workOrderEvent() integrationsdk.TriggerRequest {
	return integrationsdk.TriggerRequest{
		EventID: "event-1", TenantID: "tenant-primary", MappingKey: "equipment_failure", IdempotencyKey: "event-1:equipment_failure",
		Principal: integrationsdk.TriggerPrincipal{OwnerUserID: "source-owner"},
		Source:    integrationsdk.TriggerSource{Provider: "support", EventType: "failure", ExternalID: "ticket-1"},
		Target:    integrationsdk.TriggerTarget{Type: "action", ObjectKey: "work_order", ActionKey: "work_order.open", Input: map[string]any{"customer": "shop", "equipment": "scanner"}},
	}
}

func TestIntegrationCallbackReplay(t *testing.T) {
	for _, kind := range []string{"action", "workflow"} {
		t.Run(kind, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "events.db")
			flow := callbackFlow()
			request := workOrderEvent()
			if kind == "workflow" {
				request.Target = integrationsdk.TriggerTarget{Type: "workflow", WorkflowKey: flow.Key, Input: request.Target.Input}
			}
			host := openCallbackHost(t, path, flow)
			receipt, err := host.sink.Trigger(t.Context(), request)
			if err != nil || receipt.ExecutionID == "" {
				t.Fatalf("first: %v %s %v %+v", err, apperror.CodeOf(err), apperror.ParamsOf(err), receipt)
			}
			if err := host.store.Close(); err != nil {
				t.Fatal(err)
			}
			host = openCallbackHost(t, path, flow)
			again, err := host.sink.Trigger(t.Context(), request)
			if err != nil || again.ExecutionID != receipt.ExecutionID {
				t.Errorf("replay: %v first=%+v again=%+v", err, receipt, again)
			}
			request.Target.Input["customer"] = "changed"
			if rejected, err := host.sink.Trigger(t.Context(), request); apperror.CodeOf(err) != idempotency.ErrorCodeKeyReused || rejected.ErrorCode != idempotency.ErrorCodeKeyReused {
				t.Errorf("expected key reuse conflict, got %v %+v", err, rejected)
			}
			rows, err := recordstore.NewRecordStore(host.store).ListRecords(t.Context(), request.TenantID, host.order, recordmodel.RecordListQuery{AuthorizationMode: recordmodel.RecordQueryAuthorizationUnrestricted})
			if err != nil {
				t.Fatal(err)
			}
			flows, err := workflowstore.NewWorkflowProcessStore(host.store).ListProcesses(t.Context(), request.TenantID, workflowmodel.WorkflowProcessFilter{WorkflowKey: flow.Key})
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("orders=%d processes=%d", len(rows.Items), len(flows))
			if kind == "action" {
				if len(rows.Items) != 1 || rows.Items[0].Data["customer"] != "shop" || len(flows) != 0 {
					t.Fatal("unexpected order state")
				}
			} else if len(rows.Items) != 0 || len(flows) != 1 || flows[0].Status != "completed" {
				t.Fatal("unexpected workflow state")
			}
		})
	}
}

func callbackRequest() integrationsdk.TriggerRequest {
	r := workOrderEvent()
	r.Target = integrationsdk.TriggerTarget{Type: "workflow", WorkflowKey: callbackFlow().Key, Input: r.Target.Input}
	return r
}

func TestIntegrationCallbackIdentityAndScope(t *testing.T) {
	h := openCallbackHost(t, filepath.Join(t.TempDir(), "events.db"), callbackFlow())
	request := callbackRequest()
	first, err := h.sink.Trigger(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	request.Principal.OwnerUserID = "replacement"
	if got, err := h.sink.Trigger(t.Context(), request); apperror.CodeOf(err) != idempotency.ErrorCodeReceiptUnavailable || got.ExecutionID != "" {
		t.Fatalf("another identity replayed receipt: %v %+v", err, got)
	}
	request = callbackRequest()
	request.TenantID = "tenant-other"
	second, err := h.sink.Trigger(t.Context(), request)
	if err != nil || second.ExecutionID == "" || second.ExecutionID == first.ExecutionID {
		t.Fatalf("tenant isolation: %v %+v", err, second)
	}
	request = callbackRequest()
	request.EventID = "event-2"
	request.IdempotencyKey = "event-2:equipment_failure"
	third, err := h.sink.Trigger(t.Context(), request)
	if err != nil || third.ExecutionID == first.ExecutionID || third.ExecutionID == "" {
		t.Fatalf("new event: %v %+v", err, third)
	}
}

func TestIntegrationCallbackPreservesBusinessKey(t *testing.T) {
	flow := callbackFlow()
	flow.IdempotencyKeys = []string{"equipment"}
	h := openCallbackHost(t, filepath.Join(t.TempDir(), "business.db"), flow)
	request := callbackRequest()
	if _, err := h.sink.Trigger(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	request.EventID = "event-2"
	request.IdempotencyKey = "event-2:equipment_failure"
	if _, err := h.sink.Trigger(t.Context(), request); apperror.CodeOf(err) != idempotency.ErrorCodeKeyReused {
		t.Fatalf("business key bypassed: %v", err)
	}
}

func TestIntegrationCallbackConcurrentDelivery(t *testing.T) {
	h := openCallbackHost(t, filepath.Join(t.TempDir(), "concurrent.db"), callbackFlow())
	request := callbackRequest()
	const count = 8
	type result struct {
		receipt integrationsdk.RuntimeExecutionReceipt
		err     error
	}
	results := make(chan result, count)
	start := make(chan struct{})
	for range count {
		go func() {
			<-start
			r, err := h.sink.Trigger(t.Context(), request)
			results <- result{r, err}
		}()
	}
	close(start)
	var id string
	for range count {
		r := <-results
		if r.err != nil {
			if apperror.CodeOf(r.err) != idempotency.ErrorCodeInProgress {
				t.Errorf("unexpected failure: %s %v", apperror.CodeOf(r.err), r.err)
			}
			continue
		}
		if r.receipt.ExecutionID == "" || id != "" && r.receipt.ExecutionID != id {
			t.Errorf("unexpected receipt: %+v", r.receipt)
		}
		id = r.receipt.ExecutionID
	}
	if id == "" {
		t.Fatal("no successful execution")
	}
	flows, err := workflowstore.NewWorkflowProcessStore(h.store).ListProcesses(t.Context(), request.TenantID, workflowmodel.WorkflowProcessFilter{WorkflowKey: request.Target.WorkflowKey})
	if err != nil || len(flows) != 1 || flows[0].Status != "completed" {
		t.Fatalf("process count=%d %v", len(flows), err)
	}
}
