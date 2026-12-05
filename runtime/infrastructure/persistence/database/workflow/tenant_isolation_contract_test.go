package workflow

import (
	"testing"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	workflowmodel "github.com/domainry/domainry-runtime/runtime/domain/workflow/model"
)

func TestWorkflowStoreTenantIsolationContract(t *testing.T) {
	const executionV1 = "2026-09-24T00:00:00Z"
	const executionV2 = "2026-09-24T00:00:01Z"
	store := openStoreForGeneratedListTest(t)
	defer store.Close()
	if err := store.EnsureRuntimeSchema(t.Context()); err != nil {
		t.Fatal(err)
	}

	processes := NewWorkflowProcessStore(store)
	workers := NewWorkflowWorkerStore(store)
	tenantA, tenantB := "tenant-a", "tenant-b"
	processTemplate := workflowmodel.WorkflowProcessInstance{
		WorkflowKey: "approval", WorkflowName: "Approval", DefinitionVersion: 1,
		DefinitionSnapshot: definitionmodel.WorkflowSchema{Key: "approval"}, InitiatorID: "requester", Status: "waiting",
		CurrentNodeIDs: []string{"approve"}, Variables: map[string]any{}, Result: map[string]any{}, CreatedAt: workflowTestTimeV1, UpdatedAt: workflowTestTimeV1,
	}
	processIDs := map[string]string{tenantA: "process-a", tenantB: "process-b"}
	executionIDs := map[string]string{tenantA: "execution-a", tenantB: "execution-b"}
	for _, tenantID := range []string{tenantA, tenantB} {
		process := processTemplate
		process.ProcessID = processIDs[tenantID]
		if err := processes.InsertProcess(t.Context(), tenantID, process); err != nil {
			t.Fatalf("insert process in %s: %v", tenantID, err)
		}
		execution := workflowmodel.WorkflowExecution{ExecutionID: executionIDs[tenantID], WorkflowKey: "approval", Name: "Approval", Trigger: "manual", Status: "pending", Action: map[string]any{}, Payload: map[string]any{}, Result: map[string]any{}, ActorID: "requester", CreatedAt: executionV1, UpdatedAt: executionV1}
		if err := workers.InsertExecution(t.Context(), tenantID, execution); err != nil {
			t.Fatalf("insert execution in %s: %v", tenantID, err)
		}
	}

	processA, found, err := processes.GetProcess(t.Context(), tenantA, processIDs[tenantA])
	if err != nil || !found {
		t.Fatalf("get tenant A process: found=%v err=%v", found, err)
	}
	processA.Status, processA.UpdatedAt = "completed", workflowTestTimeV2
	if err := processes.UpdateProcess(t.Context(), tenantA, processA); err != nil {
		t.Fatal(err)
	}
	processB, found, err := processes.GetProcess(t.Context(), tenantB, processIDs[tenantB])
	if err != nil || !found || processB.Status != "waiting" {
		t.Fatalf("tenant A process update leaked to B: process=%+v found=%v err=%v", processB, found, err)
	}

	executionA, found, err := workers.GetExecution(t.Context(), tenantA, executionIDs[tenantA])
	if err != nil || !found {
		t.Fatalf("get tenant A execution: found=%v err=%v", found, err)
	}
	executionA.Status, executionA.UpdatedAt = "running", executionV2
	updated, err := workers.UpdateExecutionWhere(t.Context(), tenantA, executionA, map[string]any{"status": "pending", "updated_at": executionV1})
	if err != nil || !updated {
		t.Fatalf("claim tenant A execution: updated=%v err=%v", updated, err)
	}
	executionB, found, err := workers.GetExecution(t.Context(), tenantB, executionIDs[tenantB])
	if err != nil || !found || executionB.Status != "pending" {
		t.Fatalf("tenant A claim leaked to B: execution=%+v found=%v err=%v", executionB, found, err)
	}

	if _, _, err := processes.GetProcess(t.Context(), "", processIDs[tenantA]); err == nil {
		t.Fatal("process access without tenant must be rejected")
	}
	if _, err := workers.ListExecutions(t.Context(), "", 10); err == nil {
		t.Fatal("execution access without tenant must be rejected")
	}
}
