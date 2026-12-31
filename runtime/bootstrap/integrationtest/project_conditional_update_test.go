package integrationtest

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
)

const budgetProject = `{
 "schema_version":"1",
 "project":{"key":"purchases","name":"Purchases","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{
  "budget":{"name":"Budget","fields":{"available":"currency!"}},
  "expense":{"name":"Expense","fields":{"budget_id":"text!","amount":"currency!"}}
 },
 "roles":{"admin":{"name":"Admin","permissions":[]}}
}`

type spendBudget struct{ grant string }

func (h spendBudget) Descriptor() runtimeext.HandlerDescriptor {
	return runtimeext.HandlerDescriptor{
		ActionKey: "budget.spend", ObjectKey: "budget", Kind: runtimeext.HandlerKindRecordOperation,
		InputType: "example.com/purchases.Request", OutputType: "example.com/purchases.Response", HandlerRevision: "1",
		ObjectCapabilities: []runtimeext.ActionObjectCapability{
			{ObjectKey: "budget", Operations: []string{h.grant}},
			{ObjectKey: "expense", Operations: []string{runtimeext.ObjectCapabilityCreate}},
		},
	}
}

func (spendBudget) Invoke(ctx context.Context, execution runtimeext.ActionExecution, _ json.RawMessage) (json.RawMessage, error) {
	const price = "17.20"
	id := execution.Identity().RecordID
	// Intentionally plan the expense first. If the predicate fails it must
	// disappear along with the attempted debit and any success receipt.
	expense, err := execution.ApplyRecordMutation(ctx, runtimeext.RecordMutation{
		Operation: runtimeext.MutationCreate, ObjectKey: "expense",
		Fields: map[string]any{"budget_id": id, "amount": price},
	})
	if err != nil {
		return nil, err
	}
	_, err = execution.ApplyRecordMutation(ctx, runtimeext.RecordMutation{
		Operation: runtimeext.MutationConditionalUpdate, ObjectKey: "budget", RecordID: id,
		Predicates: []runtimeext.Predicate{{Field: "available", Operator: "gte", Value: price, ErrorCode: "budget.insufficient"}},
		Arithmetic: []runtimeext.Arithmetic{{Field: "available", Operation: "decrement", Operand: price}},
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]string{"expense_id": expense.Record.ID})
}

func invokeBudgetSpend(ctx context.Context, f projectWriteFixture, id, key string) (actionmodel.ActionInvocationResult, error) {
	return f.app.Actions.Invoke(ctx, actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{
		ObjectKey: "budget", RecordID: id, ActionKey: "budget.spend", Principal: f.user, IdempotencyKey: key, Input: map[string]any{},
	})
}

func TestProjectConditionalUpdateConcurrentSpend(t *testing.T) {
	f := newProjectWriteFixture(t, budgetProject, spendBudget{runtimeext.ObjectCapabilityConditionalUpdate})
	id := f.create("budget", map[string]any{"available": "17.21"})
	type attempt struct {
		key, invocation string
		err             error
	}
	start := make(chan struct{})
	results := make(chan attempt, 2)
	for _, key := range []string{"purchase-a", "purchase-b"} {
		go func() {
			<-start
			out, err := invokeBudgetSpend(t.Context(), f, id, key)
			results <- attempt{key, out.InvocationID, err}
		}()
	}
	close(start)
	var winner, loser attempt
	for range 2 {
		r := <-results
		switch {
		case r.err == nil:
			winner = r
		case apperror.CodeOf(r.err) == "budget.insufficient":
			loser = r
		default:
			t.Errorf("unexpected spend result %s %v", apperror.CodeOf(r.err), r.err)
		}
	}
	if winner.invocation == "" || loser.key == "" {
		t.Fatalf("expected one successful debit and one insufficient budget, got %+v %+v", winner, loser)
	}
	out, err := invokeBudgetSpend(t.Context(), f, id, winner.key)
	if err != nil || out.InvocationID != winner.invocation {
		t.Fatalf("successful debit lost its receipt %q %v", out.InvocationID, err)
	}
	if _, err := invokeBudgetSpend(t.Context(), f, id, loser.key); apperror.CodeOf(err) != "budget.insufficient" {
		t.Fatalf("rejected debit received success: %v", err)
	}
	f.expect("budget", id, "available", "0.01")
	if rows := f.rows("expense"); len(rows) != 1 || rows[0].Data["budget_id"] != id || rows[0].Data["amount"] != "17.20" {
		t.Fatalf("unexpected expenses %+v", rows)
	}
}

func TestProjectConditionalUpdateNeedsOperationGrant(t *testing.T) {
	f := newProjectWriteFixture(t, budgetProject, spendBudget{runtimeext.ObjectCapabilityCreate})
	id := f.create("budget", map[string]any{"available": "17.20"})
	if _, err := invokeBudgetSpend(t.Context(), f, id, "missing-grant"); err == nil || apperror.KindOf(err) != apperror.KindForbidden {
		t.Fatalf("expected missing conditional update permission, got %v", err)
	}
	f.expect("budget", id, "available", "17.20")
	if len(f.rows("expense")) != 0 {
		t.Fatal("denied mutation committed an expense")
	}
}
