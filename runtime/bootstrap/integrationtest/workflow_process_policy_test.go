package integrationtest

import (
	identitysdk "github.com/domainry/domainry-identity-sdk"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"

	"path/filepath"
	"testing"

	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"

	. "github.com/domainry/domainry-runtime/runtime/bootstrap/composition"

	persistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"

	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

func TestWorkflowActionContinuePolicyRecordsFailureAndContinues(t *testing.T) {
	workflow := definitionmodel.WorkflowSchema{Key: "action_continue", Name: "Action Continue", Enabled: true, Graph: &definitionmodel.WorkflowGraphSchema{Version: 2,
		Nodes: []definitionmodel.WorkflowGraphNode{
			{ID: "submitted", Type: "trigger", Name: "Submitted"},
			{ID: "notify", Type: "action", Name: "Notify", Contract: &definitionmodel.WorkflowNodeContract{Action: &definitionmodel.WorkflowBusinessActionNodeContract{
				ActionKey: "missing.notification", ObjectKey: "leave_request", OnError: "continue",
			}}},
		},
		Edges: []definitionmodel.WorkflowGraphEdge{{ID: "submitted-notify", Source: "submitted", Target: "notify"}},
	}}
	store, records := workflowPolicyTestRuntime(t, workflow)
	defer store.Close()
	process, err := runWorkflowProcess(t, store, records, workflow.Key, map[string]any{"object_key": "leave_request", "record_id": "leave_1"}, workflowPolicyPrincipal("employee", workflow.Key))
	if err != nil || process.Status != "completed" {
		t.Fatalf("expected continue policy to finish process, process=%#v err=%v", process, err)
	}
	nodes, _ := workflowProcessStore(store).ListNodes(t.Context(), "tenant-primary", process.ProcessID)
	failedActionIndex := -1
	for index := range nodes {
		if nodes[index].NodeID == "notify" {
			failedActionIndex = index
			break
		}
	}
	if len(nodes) != 2 || failedActionIndex < 0 || nodes[failedActionIndex].Status != "failed" || nodes[failedActionIndex].ErrorCode != "backend.action.not_found" {
		t.Fatalf("expected failed action evidence, got %#v", nodes)
	}
}

func TestWorkflowManagerResolverUsesIdentityUserReportingLine(t *testing.T) {
	workflow := definitionmodel.WorkflowSchema{Key: "manager_approval", Name: "Manager Approval", Enabled: true, Graph: &definitionmodel.WorkflowGraphSchema{Version: 2,
		Nodes: []definitionmodel.WorkflowGraphNode{
			{ID: "submitted", Type: "trigger", Name: "Submitted"},
			{ID: "manager", Type: "approval", Name: "Manager Approval", Contract: &definitionmodel.WorkflowNodeContract{Approval: &definitionmodel.WorkflowApprovalNodeContract{
				Mode: "any", ResolverMode: "first_match", EmptyAssigneePolicy: "fail",
				Resolvers: []definitionmodel.WorkflowAssigneeResolver{{Type: "manager_of", UserField: "employee_user"}},
			}}},
		},
		Edges: []definitionmodel.WorkflowGraphEdge{{ID: "submitted-manager", Source: "submitted", Target: "manager"}},
	}}
	store, records, identity := workflowPolicyTestRuntimeWithIdentity(t, workflow)
	defer store.Close()
	mustUpsertIdentityUser(t, identity, identitysdk.User{UserID: "line_manager"})
	mustUpsertIdentityUser(t, identity, identitysdk.User{UserID: "employee", ManagerUserID: "line_manager", ReportingPath: "/line_manager/employee"})

	process, err := runWorkflowProcess(t, store, records, workflow.Key, map[string]any{"employee_user": "employee"}, workflowPolicyPrincipal("employee", workflow.Key))
	if err != nil {
		t.Fatal(err)
	}
	tasks, err := workflowProcessStore(store).ListTasks(t.Context(), "tenant-primary", process.ProcessID, "line_manager", "open", 10)
	if err != nil || len(tasks) != 1 || tasks[0].AssigneeUserID != "line_manager" {
		t.Fatalf("expected reporting-line manager approval task, tasks=%#v err=%v", tasks, err)
	}
}

func TestWorkflowManagerResolverUsesOnlyDeclaredSubjectBeforeFallback(t *testing.T) {
	approval := definitionmodel.WorkflowApprovalNodeContract{
		Mode: "any", ResolverMode: "first_match", EmptyAssigneePolicy: "fail",
		Resolvers: []definitionmodel.WorkflowAssigneeResolver{
			{Type: "manager_of", UserField: "review_subject"},
			{Type: "users", UserIDs: []string{"delegate"}},
		},
	}
	workflow := definitionmodel.WorkflowSchema{Key: "review", Name: "Review", Enabled: true, Graph: &definitionmodel.WorkflowGraphSchema{Version: 2,
		Nodes: []definitionmodel.WorkflowGraphNode{
			{ID: "submitted", Type: "trigger", Name: "Submitted"},
			{ID: "approval", Type: "approval", Name: "Approval", Contract: &definitionmodel.WorkflowNodeContract{Approval: &approval}},
		},
		Edges: []definitionmodel.WorkflowGraphEdge{{ID: "review", Source: "submitted", Target: "approval"}},
	}}
	store, records, identity := workflowPolicyTestRuntimeWithIdentity(t, workflow)
	defer store.Close()
	for _, id := range []string{"author_manager", "other_manager", "delegate", "numeric_manager"} {
		mustUpsertIdentityUser(t, identity, identitysdk.User{UserID: id})
	}
	for id, manager := range map[string]string{"author": "author_manager", "other": "other_manager", "17": "numeric_manager"} {
		mustUpsertIdentityUser(t, identity, identitysdk.User{UserID: id, ManagerUserID: manager})
	}
	for _, test := range []struct {
		name  string
		input map[string]any
		want  string
	}{
		{"missing", map[string]any{"owner": "other"}, "delegate"},
		{"empty", map[string]any{"review_subject": " "}, "delegate"},
		{"wrong type", map[string]any{"review_subject": 17}, "delegate"},
		{"declared", map[string]any{"review_subject": "other", "owner": "author"}, "other_manager"},
	} {
		t.Run(test.name, func(t *testing.T) {
			process, err := runWorkflowProcess(t, store, records, workflow.Key, test.input, workflowPolicyPrincipal("author", workflow.Key))
			if err != nil {
				t.Fatal(err)
			}
			tasks, err := workflowProcessStore(store).ListTasks(t.Context(), "tenant-primary", process.ProcessID, "", "", 10)
			if err != nil || len(tasks) != 1 || len(tasks[0].AssigneeEvidence.Matches) != 1 {
				t.Fatalf("expected one task with one match, tasks=%v err=%v", tasks, err)
			}
			task := tasks[0]
			match := task.AssigneeEvidence.Matches[0]
			if task.AssigneeUserID != test.want {
				t.Fatalf("assigned to %q, want %q, recorded match %+v", task.AssigneeUserID, test.want, match)
			}
			if test.want == "delegate" {
				if task.AssigneeResolverKey != "users" || match.ResolverIndex != 1 || match.SubjectUserID != "" {
					t.Fatalf("wrong fallback evidence: %+v", match)
				}
			} else if match.FieldKey != "review_subject" || match.SubjectUserID != "other" || match.ResolverIndex != 0 {
				t.Fatalf("wrong manager evidence: %+v", match)
			}
		})
	}
}

func workflowPolicyTestRuntime(t *testing.T, workflow definitionmodel.WorkflowSchema) (*persistence.RuntimeStore, *RuntimeServices) {
	t.Helper()
	store, services, _ := workflowPolicyTestRuntimeWithIdentity(t, workflow)
	return store, services
}

func workflowPolicyTestRuntimeWithIdentity(t *testing.T, workflow definitionmodel.WorkflowSchema) (*persistence.RuntimeStore, *RuntimeServices, *integrationTestIdentityProjection) {
	t.Helper()
	if workflow.Trigger == nil {
		workflow.Trigger = map[string]any{"type": "manual"}
		workflow.TriggerContract = &definitionmodel.WorkflowTriggerContract{Type: "manual"}
	}
	if workflow.Action == nil {
		workflow.Action = map[string]any{"type": "workflow_graph"}
	}
	store, err := persistence.OpenContext(t.Context(), config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "workflow-policy.db")})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.EnsureRuntimeSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	identity := newIntegrationTestIdentityProjection()
	identity.upsertUser(identitysdk.User{UserID: "employee_without_manager", Status: identitysdk.UserStatusActive})
	return store, newWorkflowProcessTestService(t, store, workflow, identity), identity
}

func workflowPolicyPrincipal(userID, workflowKey string) principalmodel.Principal {
	return accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, UserID: userID, TenantID: "tenant-primary"}}, accessfixture.Bundle{Key: "employee", Permissions: []string{"workflow." + workflowKey + ".run"}})
}
