package integrationtest

import (
	identitysdk "github.com/domainry/domainry-identity-sdk"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"

	"errors"

	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"

	"path/filepath"
	"sort"
	"strconv"
	"testing"

	workflowmodel "github.com/domainry/domainry-runtime/runtime/domain/workflow/model"

	. "github.com/domainry/domainry-runtime/runtime/bootstrap/composition"

	persistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"

	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

func TestWorkflowApprovalModesAggregateTasks(t *testing.T) {
	tests := []struct {
		name             string
		mode             string
		firstDecision    string
		wantAfterFirst   string
		wantSecondStatus string
		wantFinal        string
	}{
		{name: "any approves and cancels remaining", mode: "any", firstDecision: "approved", wantAfterFirst: "completed", wantSecondStatus: "cancelled", wantFinal: "completed"},
		{name: "all waits for every approval", mode: "all", firstDecision: "approved", wantAfterFirst: "waiting", wantSecondStatus: "open", wantFinal: "completed"},
		{name: "sequential opens next task", mode: "sequential", firstDecision: "approved", wantAfterFirst: "waiting", wantSecondStatus: "open", wantFinal: "completed"},
		{name: "rejection ends approval", mode: "all", firstDecision: "rejected", wantAfterFirst: "rejected", wantSecondStatus: "cancelled", wantFinal: "rejected"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store, records := approvalModeTestRuntime(t, test.mode)
			defer store.Close()
			initiator := accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, UserID: "initiator", TenantID: "tenant-primary"}}, accessfixture.Bundle{Key: "employee", Permissions: []string{"workflow.approval_modes.run"}})
			process, err := runWorkflowProcess(t, store, records, "approval_modes", map[string]any{"record_id": "request_1"}, initiator)
			if err != nil {
				t.Fatalf("start: %v", err)
			}
			tasks, err := workflowProcessStore(store).ListTasks(t.Context(), "tenant-primary", process.ProcessID, "", "", 10)
			if err != nil || len(tasks) != 2 {
				t.Fatalf("tasks=%#v err=%v", tasks, err)
			}
			sort.Slice(tasks, func(i, j int) bool { return tasks[i].Sequence < tasks[j].Sequence })
			if test.mode == "sequential" && (tasks[0].Status != "open" || tasks[1].Status != "pending") {
				t.Fatalf("expected sequential open/pending tasks, got %#v", tasks)
			}
			first := accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, UserID: tasks[0].AssigneeUserID, TenantID: "tenant-primary"}}, accessfixture.Bundle{Key: "approver", Permissions: integrationWorkflowTaskDecisionPermissions()})
			application := records.Applications().Workflows
			afterFirst, err := application.DecideTask(t.Context(), tasks[0].TaskID, workflowmodel.WorkflowTaskDecisionRequest{Decision: test.firstDecision}, first)
			if err != nil {
				t.Fatalf("first decision: %v (cause: %v)", err, errors.Unwrap(err))
			}
			if afterFirst.Status != test.wantAfterFirst {
				t.Fatalf("expected %s after first decision, got %#v", test.wantAfterFirst, afterFirst)
			}
			second, _, err := workflowProcessStore(store).GetTask(t.Context(), "tenant-primary", tasks[1].TaskID)
			if err != nil || second.Status != test.wantSecondStatus {
				t.Fatalf("expected second task %s, got %#v err=%v", test.wantSecondStatus, second, err)
			}
			if test.wantAfterFirst != "waiting" {
				return
			}
			secondPrincipal := accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, UserID: second.AssigneeUserID, TenantID: "tenant-primary"}}, accessfixture.Bundle{Key: "approver", Permissions: integrationWorkflowTaskDecisionPermissions()})
			final, err := application.DecideTask(t.Context(), second.TaskID, workflowmodel.WorkflowTaskDecisionRequest{Decision: "approved"}, secondPrincipal)
			if err != nil || final.Status != test.wantFinal {
				t.Fatalf("expected final %s, got %#v err=%v cause=%v", test.wantFinal, final, err, errors.Unwrap(err))
			}
		})
	}
}

func TestWorkflowApprovalDecisionsBeyondTaskListPage(t *testing.T) {
	// The first two tasks are older than the newest 500 returned by ListTasks.
	const total = 502
	for _, mode := range []string{"any", "all", "sequential"} {
		t.Run(mode, func(t *testing.T) {
			store, records := approvalModeTestRuntime(t, mode, func(workflow *definitionmodel.WorkflowSchema) {
				users := make([]string, total)
				for i := range users {
					users[i] = "u" + strconv.Itoa(1000+i)
				}
				workflow.Graph.Nodes[1].Contract.Approval.Resolvers[0].UserIDs = users
			})
			defer store.Close()
			process, err := runWorkflowProcess(t, store, records, "approval_modes", nil, quorumPrincipal("initiator", "workflow.approval_modes.run"))
			if err != nil || process.Status != "waiting" {
				t.Fatalf("start status=%s err=%v", process.Status, err)
			}
			repo := workflowProcessStore(store)
			first, err := repo.ListTasks(t.Context(), process.TenantID, process.ProcessID, "u1000", "", 1)
			if err != nil || len(first) != 1 || first[0].Sequence != 1 {
				t.Fatalf("first task count=%d err=%v", len(first), err)
			}
			decision, want := "approved", "completed"
			switch mode {
			case "all":
				decision, want = "rejected", "rejected"
			case "sequential":
				want = "waiting"
			}
			voter := quorumPrincipal(first[0].AssigneeUserID, integrationWorkflowTaskDecisionPermissions()...)
			after, err := records.Applications().Workflows.DecideTask(t.Context(), first[0].TaskID, workflowmodel.WorkflowTaskDecisionRequest{Decision: decision}, voter)
			if err != nil || after.Status != want {
				t.Errorf("decision status=%q want=%q err=%v", after.Status, want, err)
			}
			tasks, err := repo.ListApprovalTasks(t.Context(), process.TenantID, process.ProcessID, first[0].NodeInstanceID)
			if err != nil || len(tasks) != total {
				t.Fatalf("node tasks=%d err=%v", len(tasks), err)
			}
			for i, task := range tasks {
				wantStatus := "cancelled"
				switch {
				case i == 0:
					wantStatus = decision
				case mode == "sequential" && i == 1:
					wantStatus = "open"
				case mode == "sequential":
					wantStatus = "pending"
				}
				if task.Status != wantStatus {
					t.Fatalf("task %d status=%s want=%s", task.Sequence, task.Status, wantStatus)
				}
			}
		})
	}
}

func approvalModeTestRuntime(t *testing.T, mode string, configure ...func(*definitionmodel.WorkflowSchema)) (*persistence.RuntimeStore, *RuntimeServices) {
	t.Helper()
	store, err := persistence.OpenContext(t.Context(), config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "approval-mode.db")})
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err := store.EnsureRuntimeSchema(t.Context()); err != nil {
		t.Fatalf("ensure schema: %v", err)
	}
	workflow := definitionmodel.WorkflowSchema{Key: "approval_modes", Name: "Approval Modes", Enabled: true, Trigger: map[string]any{"type": "manual"}, TriggerContract: &definitionmodel.WorkflowTriggerContract{Type: "manual"}, Condition: map[string]any{}, ConditionContract: &definitionmodel.WorkflowConditionContract{Type: "always"}, Action: map[string]any{"type": "workflow_graph"}, Graph: &definitionmodel.WorkflowGraphSchema{Version: 2,
		Nodes: []definitionmodel.WorkflowGraphNode{{ID: "trigger", Type: "trigger", Name: "Trigger"}, {ID: "approval", Type: "approval", Name: "Approval", Contract: &definitionmodel.WorkflowNodeContract{Approval: &definitionmodel.WorkflowApprovalNodeContract{Mode: mode, ResolverMode: "union", EmptyAssigneePolicy: "fail", Resolvers: []definitionmodel.WorkflowAssigneeResolver{{Type: "users", UserIDs: []string{"approver_a", "approver_b"}}}}}}},
		Edges: []definitionmodel.WorkflowGraphEdge{{ID: "trigger-approval", Source: "trigger", Target: "approval"}},
	}}
	for _, apply := range configure {
		apply(&workflow)
	}
	identity := newIntegrationTestIdentityProjection()
	for _, node := range workflow.Graph.Nodes {
		if node.Contract == nil || node.Contract.Approval == nil {
			continue
		}
		for _, resolver := range node.Contract.Approval.Resolvers {
			for _, userID := range resolver.UserIDs {
				identity.upsertUser(identitysdk.User{UserID: userID, Status: identitysdk.UserStatusActive})
			}
		}
	}
	records := newWorkflowProcessTestService(t, store, workflow, identity)
	return store, records
}
