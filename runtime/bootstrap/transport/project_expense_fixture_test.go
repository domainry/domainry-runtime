package transport_test

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/domainry/domainry-foundation/requestcontext"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/runtime/bootstrap/composition"
	"github.com/domainry/domainry-runtime/runtime/bootstrap/testkit"
	schema "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	schedulersdk "github.com/domainry/domainry-scheduler-sdk"
)

const expenseModel = `{
 "schema_version":"1",
 "project":{"key":"expenses","name":"Expenses","time_zone":"UTC","initial_tenant_administrator_role":"clerk"},
 "objects":{
  "expense":{"name":"Expense","fields":{
   "claim":"text!", "amount":"currency!;exclusive_min=0", "ceiling":"currency!", "urgent":"boolean!",
   "reason":"text", "accepted":"boolean", "reference":"text!;unique;max_length=28",
   "status":"select![active|deleted]=active","deleted_at":"datetime","deleted_by":"text"},
   "field_policies":{
    "amount":{"numeric":{"precision":18,"scale":2,"currency_code":"CNY"}},
    "ceiling":{"numeric":{"precision":18,"scale":2,"currency_code":"CNY"}},
    "reference":{"generated_code":{"prefix":"EX"}}},
   "lifecycle_policy":{"mode":"soft_delete_only"},
   "constraints":{"live_claim":{"conditional_unique":{"fields":["claim"],"condition_field":"status","condition_values":["active"]}}}},
  "expense_log":{"name":"Expense log","fields":{"claim":"text!","actor":"text!"}}
 },
 "roles":{"clerk":{"name":"Clerk","permissions":[]}}}`

type expenseRequest struct {
	Claim    string `json:"claim"`
	Amount   string `json:"amount"`
	Ceiling  string `json:"ceiling"`
	Urgent   bool   `json:"urgent"`
	Reason   string `json:"reason,omitempty"`
	Accepted bool   `json:"accepted"`
}

func (r expenseRequest) fields() map[string]any {
	return map[string]any{"claim": r.Claim, "amount": r.Amount, "ceiling": r.Ceiling, "urgent": r.Urgent, "reason": r.Reason, "accepted": r.Accepted}
}

type expenseReceipt struct {
	ID string `json:"id"`
}

type expenseProject struct {
	app     composition.RuntimeApplications
	clerk   principalmodel.Principal
	manager principalmodel.Principal
	staged  atomic.Int64
}

// Write a journal row first. The counter lives outside the transaction so a
// denial before reaching the handler cannot masquerade as a successful rollback.
func (p *expenseProject) submit(ctx context.Context, exec runtimeext.ActionExecution, in expenseRequest) (expenseReceipt, error) {
	create := func(object string, fields map[string]any) (string, error) {
		result, err := exec.ApplyRecordMutation(ctx, runtimeext.RecordMutation{Operation: runtimeext.MutationCreate, ObjectKey: object, Fields: fields})
		if err != nil {
			return "", err
		}
		if !result.Applied || result.Record.ID == "" {
			return "", fmt.Errorf("%s creation was not applied", object)
		}
		return result.Record.ID, nil
	}
	if _, err := create("expense_log", map[string]any{"claim": in.Claim, "actor": exec.Principal().UserID}); err != nil {
		return expenseReceipt{}, err
	}
	p.staged.Add(1)
	id, err := create("expense", in.fields())
	return expenseReceipt{ID: id}, err
}

func expenseWorkflow() schema.WorkflowSchema {
	input := make(map[string]any)
	for key := range (expenseRequest{}).fields() {
		input[key] = "$payload." + key
	}
	return manualActionWorkflow("file_expense", schema.WorkflowBusinessActionNodeContract{
		ObjectKey: "expense", ActionKey: "expense.request", OnError: "fail", Input: input,
	})
}

func manualActionWorkflow(key string, action schema.WorkflowBusinessActionNodeContract) schema.WorkflowSchema {
	return schema.WorkflowSchema{
		Key: key, Name: key, Enabled: true,
		Trigger: map[string]any{"type": "manual"}, TriggerContract: &schema.WorkflowTriggerContract{Type: "manual"},
		Condition: map[string]any{}, ConditionContract: &schema.WorkflowConditionContract{Type: "always"},
		Action: map[string]any{"type": "workflow_graph"}, Retry: &schema.WorkflowRetryPolicy{MaxAttempts: 1, DelaySeconds: 1},
		Graph: &schema.WorkflowGraphSchema{Version: 2,
			Nodes: []schema.WorkflowGraphNode{
				{ID: "start", Type: "trigger", Name: "Start"},
				{ID: "file", Type: "action", Name: "Submit", Contract: &schema.WorkflowNodeContract{Action: &action}},
			},
			Edges: []schema.WorkflowGraphEdge{{ID: "to-file", Source: "start", Target: "file"}},
		},
	}
}

func newExpenseProject(t *testing.T) *expenseProject {
	t.Helper()
	p := &expenseProject{}
	handler, err := runtimeext.NewTypedBusinessHandler(runtimeext.HandlerDescriptor{
		ActionKey: "expense.request", ObjectKey: "expense", Kind: runtimeext.HandlerKindObjectOperation, HandlerRevision: "1",
		InputType: runtimeext.TypeIdentity[expenseRequest](), OutputType: runtimeext.TypeIdentity[expenseReceipt](),
		PayloadFields: runtimeext.TypedPayloadFields[expenseRequest](),
		ObjectCapabilities: []runtimeext.ActionObjectCapability{
			{ObjectKey: "expense", Operations: []string{runtimeext.ObjectCapabilityCreate}},
			{ObjectKey: "expense_log", Operations: []string{runtimeext.ObjectCapabilityCreate}},
		},
	}, func(exec runtimeext.ActionExecution) (runtimeext.ActionExecution, error) { return exec, nil }, p.submit)
	if err != nil {
		t.Fatal(err)
	}
	yes := true
	ext := runtimeext.ProjectExtensions{
		BusinessHandlers: []runtimeext.BusinessHandler{handler},
		Definitions: runtimeext.ProjectDefinitions{
			Workflows: []schema.WorkflowSchema{expenseWorkflow()},
			RecordPolicies: []runtimeext.RecordPolicySet{{
				ObjectKey:            "expense",
				RequireWhen:          []runtimeext.RequireWhen{{Key: "urgent_reason", Field: "urgent", EqualsBool: &yes, RequiredFields: []string{"reason"}}},
				RequireTrue:          []runtimeext.RequireTrue{{Key: "confirm", Field: "accepted"}},
				CompareFields:        []runtimeext.CompareFields{{Key: "budget", Left: "amount", Operator: runtimeext.CompareLTE, Right: "ceiling"}},
				ThresholdPermissions: []runtimeext.ThresholdPermission{{Key: "large", Field: "amount", Operator: runtimeext.CompareGT, Threshold: "5000.00", Permission: "expense.update"}},
			}},
		},
	}
	fields := []identitysdk.FieldPolicy{
		{Resource: "expense", Field: "*", Read: true, Write: true},
		{Resource: "expense_log", Field: "*", Read: true},
	}
	roles := []testkit.IdentityFixtureRole{
		{Key: "manager", FieldPolicies: fields, Permissions: []string{"expense.read", "expense.create", "expense.update", "expense.delete"}},
		{Key: "clerk", FieldPolicies: fields, Permissions: []string{"expense.request", "expense.read", "expense_log.read", "expense.create", "expense.import", "expense.delete", "workflow.file_expense.run"}},
		{Key: "expense_job", Audience: "service", AssignmentMode: "system_managed", FieldPolicies: fields, Permissions: []string{"expense.request", "expense.read", "expense_log.read"}},
	}
	definitions := []schedulersdk.Definition{
		{Key: "batch", Target: schedulersdk.TargetRef{Owner: "business_action", Operation: "expense.request", ObjectKey: "expense", RunAsRole: "expense_job"}},
	}
	app, identity := adapterApplications(t, expenseModel, ext, roles, definitions)
	ctx := requestcontext.WithTenantID(t.Context(), "tenant-primary")
	actor := func(role string) principalmodel.Principal {
		r, err := identity.Principals().Resolve(ctx, identitysdk.PrincipalResolutionRequest{SubjectID: identitysdk.SubjectID(role + "-user"), RoleKey: role})
		if err != nil {
			t.Fatal(err)
		}
		return principalmodel.NewPrincipalFromIdentity(r.Principal, "test-"+role)
	}
	p.app, p.clerk, p.manager = app, actor("clerk"), actor("manager")
	return p
}
