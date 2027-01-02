package integrationtest

import (
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	workflowmodel "github.com/domainry/domainry-runtime/runtime/domain/workflow/model"
)

func TestAnyApprovalConcurrentDecisionsAndReplayCompleteOnce(t *testing.T) {
	const tenant = "tenant-primary"
	store, services := approvalModeTestRuntime(t, "any")
	t.Cleanup(func() { _ = store.Close() })
	process, err := runWorkflowProcess(t, store, services, "approval_modes", nil, quorumPrincipal("initiator", "workflow.approval_modes.run"))
	if err != nil {
		t.Fatal(err)
	}
	repo := workflowProcessStore(store)
	tasks, err := repo.ListTasks(t.Context(), tenant, process.ProcessID, "", "", 10)
	if err != nil || len(tasks) != 2 || tasks[0].AssigneeUserID == tasks[1].AssigneeUserID {
		t.Fatalf("expected distinct approvers: tasks=%+v err=%v", tasks, err)
	}
	// Having the decision permission alone must not grant access to someone else's task.
	initiator := quorumPrincipal("initiator", integrationWorkflowTaskDecisionPermissions()...)
	_, err = services.Applications().Workflows.DecideTask(t.Context(), tasks[0].TaskID,
		workflowmodel.WorkflowTaskDecisionRequest{Decision: "approved", IdempotencyKey: tasks[0].TaskID}, initiator)
	if apperror.CodeOf(err) != "backend.workflow.task_assignee_required" {
		t.Fatalf("initiator should be rejected before either assignee decides: %v", err)
	}
	decide := func(task workflowmodel.WorkflowTask) (workflowmodel.WorkflowProcessInstance, error) {
		actor := quorumPrincipal(task.AssigneeUserID, integrationWorkflowTaskDecisionPermissions()...)
		return services.Applications().Workflows.DecideTask(t.Context(), task.TaskID,
			workflowmodel.WorkflowTaskDecisionRequest{Decision: "approved", IdempotencyKey: task.TaskID}, actor)
	}
	type result struct {
		task    workflowmodel.WorkflowTask
		process workflowmodel.WorkflowProcessInstance
		err     error
	}
	start := make(chan struct{})
	outcomes := make(chan result, len(tasks))
	for _, task := range tasks {
		go func() {
			<-start
			after, err := decide(task)
			outcomes <- result{task, after, err}
		}()
	}
	close(start)
	a, b := <-outcomes, <-outcomes
	if a.err != nil {
		a, b = b, a
	}
	if a.err != nil || a.process.Status != "completed" || apperror.CodeOf(b.err) != "backend.workflow.task_already_decided" {
		t.Fatalf("expected one completed process and one conflict, got (%q, %v), (%q, %v)", a.process.Status, a.err, b.process.Status, b.err)
	}
	replayed, err := decide(a.task)
	if err != nil || replayed.Status != "completed" || replayed.ProcessID != process.ProcessID {
		t.Fatalf("unexpected replay: %+v, err=%v", replayed, err)
	}
	actor := quorumPrincipal(a.task.AssigneeUserID, integrationWorkflowTaskDecisionPermissions()...)
	_, err = services.Applications().Workflows.DecideTask(t.Context(), a.task.TaskID, workflowmodel.WorkflowTaskDecisionRequest{
		Decision: "approved", IdempotencyKey: a.task.TaskID,
		NextStep: &workflowmodel.WorkflowNextStepConfiguration{StepKey: "extra", AssigneeUserIDs: []string{"another-user"}},
	}, actor)
	if apperror.CodeOf(err) != "backend.workflow.task_already_decided" {
		t.Fatalf("changing the next step must conflict with the original decision, got %v", err)
	}
	for id, want := range map[string]string{a.task.TaskID: "approved", b.task.TaskID: "cancelled"} {
		stored, found, err := repo.GetTask(t.Context(), tenant, id)
		if err != nil || !found || stored.Status != want {
			t.Fatalf("task %s: want %s, got %s, err=%v", id, want, stored.Status, err)
		}
	}
	events, err := repo.ListEvents(t.Context(), tenant, process.ProcessID, 100)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, event := range events {
		if event.Event == "approval_approved" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected one approval event after race and replay, got %d", count)
	}
}
