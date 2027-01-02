package policy

import (
	"fmt"
	"sort"
	"strings"
	"time"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	workflowmodel "github.com/domainry/domainry-runtime/runtime/domain/workflow/model"
)

func WorkflowApprovalDueAt(contract definitionmodel.WorkflowApprovalNodeContract, node definitionmodel.WorkflowGraphNode, createdAt time.Time) string {
	if contract.DueSeconds > 0 {
		return createdAt.Add(time.Duration(contract.DueSeconds) * time.Second).Format(time.RFC3339Nano)
	}
	dueAt := strings.TrimSpace(fmt.Sprint(node.Config["due_at"]))
	if dueAt == "<nil>" {
		return ""
	}
	return dueAt
}

func WorkflowCandidateSource(resolvers []definitionmodel.WorkflowAssigneeResolver) string {
	sources := make([]string, 0, len(resolvers))
	for _, resolver := range resolvers {
		sources = append(sources, strings.TrimSpace(resolver.Type))
	}
	return strings.Join(WorkflowUniqueAssignees(sources), ",")
}

func WorkflowOrderedApprovalResolvers(resolvers []definitionmodel.WorkflowAssigneeResolver) []definitionmodel.WorkflowAssigneeResolver {
	// An omitted priority refers to the original position, never the
	// position a resolver happens to occupy during a comparison.
	positions := make([]int, len(resolvers))
	for i := range positions {
		positions[i] = i
	}
	priority := func(i int) int {
		if resolvers[i].Priority == 0 {
			return i + 1
		}
		return resolvers[i].Priority
	}
	sort.SliceStable(positions, func(i, j int) bool {
		return priority(positions[i]) < priority(positions[j])
	})
	ordered := make([]definitionmodel.WorkflowAssigneeResolver, len(resolvers))
	for i, position := range positions {
		ordered[i] = resolvers[position]
	}
	return ordered
}

// Only a declared string ID can identify a user. Fallbacks belong to the
// node's ordered resolvers and empty-assignee policy.
func WorkflowApprovalSubjectUserID(variables map[string]any, field string) string {
	field = strings.TrimSpace(field)
	if field == "" {
		return ""
	}
	userID, _ := variables[field].(string)
	return strings.TrimSpace(userID)
}

func WorkflowUniqueAssignees(userIDs []string) []string {
	seen := map[string]bool{}
	unique := make([]string, 0, len(userIDs))
	for _, userID := range userIDs {
		userID = strings.TrimSpace(userID)
		if userID == "" || seen[userID] {
			continue
		}
		seen[userID] = true
		unique = append(unique, userID)
	}
	return unique
}

func WorkflowTerminalApprovalOutcome(process workflowmodel.WorkflowProcessInstance, tasks []workflowmodel.WorkflowTask, decided workflowmodel.WorkflowTask) (string, bool) {
	if decided.Decision == "rejected" || decided.Decision == "returned" {
		return decided.Decision, true
	}
	nodeTasks := []workflowmodel.WorkflowTask{}
	for _, task := range tasks {
		if task.NodeID != decided.NodeID || task.NodeInstanceID != decided.NodeInstanceID {
			continue
		}
		if task.TaskID == decided.TaskID {
			task = decided
		}
		nodeTasks = append(nodeTasks, task)
	}
	if len(nodeTasks) == 0 {
		return "", false
	}
	approved := 0
	for _, task := range nodeTasks {
		if task.Status == "approved" {
			approved++
		}
	}
	node, _ := WorkflowGraphNode(process.DefinitionSnapshot.Graph, decided.NodeID)
	contract := WorkflowApprovalNodeContract(node)
	mode := strings.TrimSpace(contract.Mode)
	if mode == "" {
		mode = "any"
	}
	if mode == "any" {
		return "approved", approved > 0
	}
	if mode == "quorum" {
		return "approved", contract.RequiredApprovals > 0 && approved >= contract.RequiredApprovals
	}
	return "approved", approved == len(nodeTasks)
}

// WorkflowValidateApprovalAssigneeCount checks the resolved, deduplicated
// electorate before any tasks are created. A quorum cannot be silently skipped.
func WorkflowValidateApprovalAssigneeCount(node definitionmodel.WorkflowGraphNode, count int) error {
	contract := WorkflowApprovalNodeContract(node)
	if strings.TrimSpace(contract.Mode) == "quorum" && (contract.RequiredApprovals < 1 || contract.RequiredApprovals > count) {
		return badRequest("backend.workflow.approval_required_approvals_invalid", "node", node.ID)
	}
	return nil
}
