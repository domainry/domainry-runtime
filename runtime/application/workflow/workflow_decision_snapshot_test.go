package workflow

import (
	"context"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	workflowcontract "github.com/domainry/domainry-runtime/runtime/domain/workflow/contract"
	workflowmodel "github.com/domainry/domainry-runtime/runtime/domain/workflow/model"
)

type decisionSnapshotStore struct {
	*workflowProcessStoreEdgeStub
	afterTask    workflowmodel.WorkflowTask
	afterProcess workflowmodel.WorkflowProcessInstance
}

type decisionRouteSnapshot struct {
	workflowcontract.WorkflowRouteStore
	steps []workflowmodel.WorkflowRouteStep
}

func (r decisionRouteSnapshot) ListRouteSteps(context.Context, string, string) ([]workflowmodel.WorkflowRouteStep, error) {
	return r.steps, nil
}

func TestWorkflowDecisionChecksAlreadyConfiguredStepKey(t *testing.T) {
	process, task := workflowTerminalFixture("all", nil)
	task.NodeInstanceID = "current"
	routes := decisionRouteSnapshot{steps: []workflowmodel.WorkflowRouteStep{
		{StepNo: 1, StepKey: "one", NodeInstanceID: "current", Status: "active"},
		{StepNo: 2, StepKey: "two", Status: "pending", ConfiguredAt: "2027-01-01T10:00:00Z", Mode: "any",
			RequiredApprovals: 1, AssigneeSnapshot: []workflowmodel.WorkflowRouteAssignee{{UserID: "second"}}},
	}}
	runtime := NewWorkflowProcessRuntime(WorkflowDependencies{Routes: routes})
	for _, key := range []string{"two", "", "another"} {
		req := workflowmodel.WorkflowTaskDecisionRequest{Decision: "approved", NextStep: &workflowmodel.WorkflowNextStepConfiguration{
			StepKey: key, AssigneeUserIDs: []string{"second"}, RequiredApprovals: 1,
		}}
		_, err := planRouteDecision(t.Context(), runtime, process, definitionmodel.WorkflowGraphNode{ID: task.NodeID}, definitionmodel.WorkflowApprovalRouteContract{}, task, req, "approved", workflowAdminPrincipal(), "")
		if key == "another" && apperror.CodeOf(err) != "backend.workflow.next_step_not_configurable" || key != "another" && err != nil {
			t.Errorf("next step %q: %v", key, err)
		}
	}
}

func TestWorkflowDecisionReplayBindsWholeNextStep(t *testing.T) {
	process, task := workflowTerminalFixture("all", nil)
	req := workflowmodel.WorkflowTaskDecisionRequest{Decision: "approved", IdempotencyKey: "vote", NextStep: &workflowmodel.WorkflowNextStepConfiguration{
		StepKey: "review", AssigneeUserIDs: []string{"a", "b"}, RequiredApprovals: 2,
	}}
	workflowRecordCommand(&process, "task.decision:"+task.TaskID, workflowTaskDecisionCommandKey(task.TaskID, req))
	store := &workflowExecutionProcessStub{processes: map[string]workflowmodel.WorkflowProcessInstance{process.ProcessID: process}}
	for _, test := range []struct {
		name string
		step *workflowmodel.WorkflowNextStepConfiguration
		want bool
	}{
		{"same set", &workflowmodel.WorkflowNextStepConfiguration{StepKey: "review", AssigneeUserIDs: []string{"b", "a"}, RequiredApprovals: 2}, true},
		{"step", &workflowmodel.WorkflowNextStepConfiguration{StepKey: "other", AssigneeUserIDs: []string{"a", "b"}, RequiredApprovals: 2}, false},
		{"users", &workflowmodel.WorkflowNextStepConfiguration{StepKey: "review", AssigneeUserIDs: []string{"a", "c"}, RequiredApprovals: 2}, false},
		{"threshold", &workflowmodel.WorkflowNextStepConfiguration{StepKey: "review", AssigneeUserIDs: []string{"a", "b"}, RequiredApprovals: 1}, false},
		{"removed", nil, false},
	} {
		req.NextStep = test.step
		if _, ok := workflowDecisionReplay(t.Context(), process.TenantID, store, task, req); ok != test.want {
			t.Errorf("%s: replay=%t want=%t", test.name, ok, test.want)
		}
	}
}

func TestWorkflowApprovalCannotUseParticipantPageForDecisions(t *testing.T) {
	process, task := workflowTerminalFixture("all", nil)
	if _, err := workflowApprovalDecisionTasks(t.Context(), &workflowExecutionProcessStub{}, process, task); err == nil {
		t.Fatal("accepted a process store without a complete node task reader")
	}
}

// A sibling commits between the open-task lookup and the node query.
func (s *decisionSnapshotStore) ListNodes(context.Context, string, string) ([]workflowmodel.WorkflowNodeInstance, error) {
	s.getTaskValue = s.afterTask
	s.processes[s.afterProcess.ProcessID] = s.afterProcess
	return []workflowmodel.WorkflowNodeInstance{{NodeID: "approval", Status: "approved"}}, nil
}

func TestDecisionRechecksClosedTaskBeforeReportingMissingNode(t *testing.T) {
	for _, tc := range []struct {
		name, status, owner, key, want string
	}{
		{"other approver won", "cancelled", "admin", "", "backend.workflow.task_already_decided"},
		{"same command", "approved", "admin", "vote", ""},
		{"different command", "approved", "admin", "other", "backend.workflow.task_already_decided"},
		{"assignment changed", "approved", "new", "vote", "backend.workflow.task_assignee_required"},
		{"node genuinely missing", "open", "admin", "", "backend.workflow.approval_node_instance_not_found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			process, task := workflowTerminalFixture("any", nil)
			req := workflowmodel.WorkflowTaskDecisionRequest{Decision: "approved", IdempotencyKey: "vote"}
			closed := process
			closed.Result = make(map[string]any)
			closed.Status = "completed"
			if tc.key != "" {
				previous := req
				previous.IdempotencyKey = tc.key
				key := workflowTaskDecisionCommandKey(task.TaskID, previous)
				workflowRecordCommand(&closed, "task.decision:"+task.TaskID, key)
			}
			after := task
			after.Status, after.AssigneeUserID = tc.status, tc.owner
			store := &decisionSnapshotStore{
				workflowProcessStoreEdgeStub: &workflowProcessStoreEdgeStub{
					workflowExecutionProcessStub: workflowExecutionProcessStub{
						processes: map[string]workflowmodel.WorkflowProcessInstance{process.ProcessID: process},
					},
					getTaskValue: task, getTaskFound: true, tasks: []workflowmodel.WorkflowTask{task},
				},
				afterTask: after, afterProcess: closed,
			}
			decisions := &workflowStateDecisionEdgeStub{}
			runtime := NewWorkflowProcessRuntime(WorkflowDependencies{
				Processes: store, Decisions: decisions, Schema: workflowSchemaProviderEdgeStub{},
			})
			got, handled, err := decideTerminalWorkflowTaskWithContext(t.Context(), runtime, task.TaskID, req, workflowAdminPrincipal())
			var code string
			if err != nil {
				code = apperror.CodeOf(err)
			}
			if !handled || code != tc.want || len(decisions.commits) != 0 {
				t.Fatalf("decision handled=%t err=%v commits=%d", handled, err, len(decisions.commits))
			}
			if tc.want == "" && got.Status != "completed" {
				t.Fatalf("replay status=%q", got.Status)
			}
		})
	}
}
