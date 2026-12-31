package workflow

import (
	"context"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	workflowmodel "github.com/domainry/domainry-runtime/runtime/domain/workflow/model"
)

type decisionSnapshotStore struct {
	*workflowProcessStoreEdgeStub
	afterTask    workflowmodel.WorkflowTask
	afterProcess workflowmodel.WorkflowProcessInstance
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
				key := workflowCommandKey("task.decision", task.TaskID, tc.key, workflowTaskDecisionCommandPayload(req.Decision, req))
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
