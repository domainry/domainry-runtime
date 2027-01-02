package workflow

import (
	"context"
	"errors"

	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
	workflowcontract "github.com/domainry/domainry-runtime/runtime/domain/workflow/contract"
	workflowmodel "github.com/domainry/domainry-runtime/runtime/domain/workflow/model"
	workflowpolicy "github.com/domainry/domainry-runtime/runtime/domain/workflow/policy"
)

// Counting votes, opening the next task and cancelling siblings all require
// the complete node instance. Participant list pages cannot supply it.
func workflowApprovalDecisionTasks(ctx context.Context, store workflowcontract.WorkflowProcessStore, process workflowmodel.WorkflowProcessInstance, task workflowmodel.WorkflowTask) ([]workflowmodel.WorkflowTask, error) {
	reader, ok := store.(workflowcontract.WorkflowApprovalTaskReader)
	if !ok {
		return nil, errors.New("workflow approval requires a complete node task reader")
	}
	tasks, err := reader.ListApprovalTasks(ctx, process.TenantID, process.ProcessID, task.NodeInstanceID)
	if err != nil {
		return nil, err
	}
	node, _ := workflowpolicy.WorkflowGraphNode(process.DefinitionSnapshot.Graph, task.NodeID)
	if _, routed := workflowpolicy.WorkflowApprovalRoute(node); !routed {
		if err := workflowpolicy.WorkflowValidateApprovalAssigneeCount(node, len(tasks)); err != nil {
			return nil, err
		}
	}
	return tasks, nil
}

func workflowApprovalDecisionCommit(process workflowmodel.WorkflowProcessInstance, task workflowmodel.WorkflowTask) transactionmodel.WorkflowDecisionCommit {
	// All votes, including partial ones, compete with withdrawal and route
	// configuration on the same process revision.
	return transactionmodel.WorkflowDecisionCommit{
		TenantID: process.TenantID, DecidedTask: task, ExpectedTaskStatus: "open",
		ExpectedAssigneeID: task.CompletedBy, ExpectedProcessUpdatedAt: process.UpdatedAt,
	}
}
