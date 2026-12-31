package record_test

import (
	"errors"
	"testing"

	"github.com/domainry/domainry-foundation/mutation"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
)

// Exercise the same two project tables without the quota. The relation
// invariant is independent of any aggregate rule on the business object.
func TestProjectRelationBatchValidatesFinalLinks(t *testing.T) {
	store, b := newBudgetStore(t)
	b.Parent.Validations, b.Child.Validations = nil, nil
	ctx := t.Context()
	records := recordStore(store)
	const tenant = "tenant-primary"
	apply := func(commits ...transactionmodel.RecordMutationCommit) error {
		return records.CommitRecordMutationBatch(ctx, tenant, commits)
	}
	expectConflict := func(err error, code string) {
		t.Helper()
		var conflict *mutation.PolicyConflictError
		if !errors.As(err, &conflict) || conflict.Code != code {
			t.Fatalf("want %s got %v", code, err)
		}
		if code == "backend.relation.record_missing" && conflict.Identifier != "" {
			t.Fatal("private ID disclosed")
		}
	}
	if err := apply(b.Limit("old", 100), b.Limit("new", 100), b.Line("a", "old", 1)); err != nil {
		t.Fatal(err)
	}
	remove := transactionmodel.RecordMutationCommit{Operation: "delete", Object: b.Parent, RecordID: "old"}
	if err := records.ApplyRecordMutationTx(ctx, store.DB(), tenant, remove); err == nil {
		t.Fatal("relation checks allowed a non-transactional executor")
	}
	expectConflict(apply(remove), "backend.relation.delete_restricted")
	if err := records.DeleteRecord(ctx, tenant, b.Parent, "old"); err == nil {
		t.Fatal("direct delete bypassed relation checks")
	}
	move := b.Line("a", "new", 1)
	move.Operation = "update"
	// The first change writes a now obsolete link. The final batch leaves
	// the child linked to "new" and removes "old".
	earlier := b.Line("a", "old", 2)
	earlier.Operation = "update"
	if err := apply(earlier, move, remove); err != nil {
		t.Fatal(err)
	}
	expectConflict(apply(b.Line("late", "old", 1)), "backend.relation.record_missing")
	expectConflict(records.CommitRecordMutation(ctx, "tenant-secondary", b.Line("foreign", "new", 1)), "backend.relation.record_missing")
	stale := earlier
	stale.Record.Data = map[string]any{"budget": nil}
	stale.Predicates = []transactionmodel.MutationPredicate{{Field: "budget", Operator: "eq", Value: "old", ErrorCode: "backend.relation.reference_changed"}}
	stale.Optimistic.ExpectedUpdatedAt = move.Record.UpdatedAt
	expectConflict(apply(stale), "backend.relation.reference_changed")
	got, found, err := records.GetRecord(ctx, tenant, b.Child, "a")
	if err != nil || !found || got.Data["budget"] != "new" {
		t.Fatalf("reassigned link overwritten %v %v", got, err)
	}
	if _, found, err := records.GetRecord(ctx, tenant, b.Child, "late"); found || err != nil {
		t.Fatal("late insert did not roll back", err)
	}
}
