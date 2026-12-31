package record_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/domainry/domainry-foundation/mutation"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	publicationmodel "github.com/domainry/domainry-runtime/runtime/domain/publication/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
	workflowmodel "github.com/domainry/domainry-runtime/runtime/domain/workflow/model"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/appschema"
	"github.com/domainry/domainry-runtime/testsupport/aggregatefixture"
	"github.com/domainry/domainry-runtime/testsupport/auditmodulefixture"
)

func newBudgetStore(t *testing.T) (*database.RuntimeStore, aggregatefixture.Budget) {
	t.Helper()
	store := openStoreForGeneratedListTest(t)
	t.Cleanup(func() { _ = store.Close() })
	if err := store.EnsureRuntimeSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	auditmodulefixture.Bind(t, t.Context(), store)
	b := aggregatefixture.Compile(t)
	scope := principalmodel.NewSystemScope(principalmodel.SystemScopeInstallation, "test record batch quotas")
	if err := appschema.NewApplicationSchemaStore(store).MaterializeProjectObjects(t.Context(), scope, b.Model); err != nil {
		t.Fatal(err)
	}
	return store, b
}

func assertBudgetConflict(t *testing.T, err error, code string) {
	t.Helper()
	var conflict *mutation.PolicyConflictError
	if !errors.As(err, &conflict) || conflict.Code != code || conflict.Resource != "line" || conflict.Field != "line.related_aggregate.quota" || conflict.Identifier != "" {
		t.Fatalf("expected %s without private IDs, got %v", code, err)
	}
}

const quotaExceeded = "backend.policy.related_aggregate_invariant"

func TestProjectAggregateBatchFinalStateAndSideEffects(t *testing.T) {
	for _, order := range []string{"add-first", "release-first"} {
		t.Run(order, func(t *testing.T) {
			store, b := newBudgetStore(t)
			records := recordStore(store)
			const tenant = "tenant-primary"
			ctx := t.Context()
			if err := records.CommitRecordMutationBatch(ctx, tenant, []transactionmodel.RecordMutationCommit{
				b.Limit("p", 100), b.Line("a", "p", 60), b.Line("b", "p", 30),
			}); err != nil {
				t.Fatal(err)
			}
			change := func(q int64) error {
				add := b.Line("c", "p", q)
				add.Audit = dialectAudit("aggregate", "rollback")
				add.Outbox = []publicationmodel.Message{dialectOutbox("aggregate", "rollback")}
				add.WorkflowIntents = []workflowmodel.WorkflowExecution{dialectWorkflowIntent("aggregate", "rollback")}
				batch := []transactionmodel.RecordMutationCommit{add, {Operation: "delete", Object: b.Child, RecordID: "b"}}
				if order == "release-first" {
					slices.Reverse(batch)
				}
				return records.CommitRecordMutationBatch(ctx, tenant, batch)
			}
			check := func(added bool, count int) {
				t.Helper()
				for id, want := range map[string]bool{"a": true, "b": !added, "c": added} {
					if _, exists, err := records.GetRecord(ctx, tenant, b.Child, id); err != nil || exists != want {
						t.Fatalf("line %s exists=%v error=%v", id, exists, err)
					}
				}
				assertDialectAuditCount(t, store, "aggregate", count)
				assertDialectOutboxCount(t, store, "aggregate", count)
				assertDialectWorkflowIntentCount(t, store, "aggregate", count)
			}
			assertBudgetConflict(t, change(41), quotaExceeded)
			check(false, 0)
			if err := change(40); err != nil {
				t.Fatal(err)
			}
			check(true, 1)
		})
	}
}

func TestProjectAggregateBatchChecksOldParentAndFinalValue(t *testing.T) {
	store, b := newBudgetStore(t)
	apply := func(commits ...transactionmodel.RecordMutationCommit) error {
		return recordStore(store).CommitRecordMutationBatch(t.Context(), "tenant-primary", commits)
	}
	update := func(c transactionmodel.RecordMutationCommit) transactionmodel.RecordMutationCommit {
		c.Operation = "update"
		return c
	}
	if err := apply(b.Limit("p", 100), b.Limit("q", 100), b.Line("a", "p", 120), b.Line("credit", "p", -20)); err != nil {
		t.Fatal(err)
	}
	move := update(b.Line("credit", "q", -20))
	assertBudgetConflict(t, apply(move), quotaExceeded)
	assertBudgetConflict(t, apply(transactionmodel.RecordMutationCommit{Operation: "delete", Object: b.Child, RecordID: "credit"}), quotaExceeded)
	removeParent := transactionmodel.RecordMutationCommit{Operation: "delete", Object: b.Parent, RecordID: "p"}
	assertBudgetConflict(t, apply(removeParent), "backend.policy.related_record_missing")
	if err := apply(move, update(b.Limit("p", 80)), update(b.Line("a", "p", 130)), update(b.Line("a", "p", 80))); err != nil {
		t.Fatal(err)
	}
	if err := apply(removeParent, transactionmodel.RecordMutationCommit{Operation: "delete", Object: b.Child, RecordID: "a"}); err != nil {
		t.Fatal(err)
	}
}

func TestProjectAggregateBatchTenantIsolationAndExactIntegers(t *testing.T) {
	store, b := newBudgetStore(t)
	records := recordStore(store)
	ctx := t.Context()
	const exact = 9007199254740993
	for _, tenant := range []string{"tenant-primary", "tenant-secondary"} {
		// Physical record IDs are globally unique. Business keys are tenant-local.
		p := b.Limit(tenant, exact)
		p.Record.Data["code"] = "B-001"
		if err := records.CommitRecordMutationBatch(ctx, tenant, []transactionmodel.RecordMutationCommit{
			p, b.Line(tenant+"-base", tenant, exact-1), b.Line(tenant+"-last", tenant, 1),
		}); err != nil {
			t.Fatal(err)
		}
		assertBudgetConflict(t, records.CommitRecordMutation(ctx, tenant, b.Line(tenant+"-over", tenant, 1)), quotaExceeded)
	}
	if err := records.CommitRecordMutation(ctx, "tenant-primary", b.Limit("private", 5)); err != nil {
		t.Fatal(err)
	}
	assertBudgetConflict(t, records.CommitRecordMutation(ctx, "tenant-secondary", b.Line("foreign", "private", 1)), "backend.policy.related_record_missing")
}

func TestProjectAggregateRejectsDirectStorageWrites(t *testing.T) {
	store, b := newBudgetStore(t)
	r := recordStore(store)
	ctx := t.Context()
	const tenant = "tenant-primary"
	p := b.Limit("p", 100)
	line := b.Line("a", "p", 100)
	if err := r.InsertRecord(ctx, tenant, p.Object, p.Record); err == nil {
		t.Fatal("direct insert bypassed parent rule")
	}
	if err := r.CommitRecordMutationBatch(ctx, tenant, []transactionmodel.RecordMutationCommit{p, line}); err != nil {
		t.Fatal(err)
	}
	if err := r.UpdateRecord(ctx, tenant, b.Parent, b.Limit("p", 0).Record); err == nil {
		t.Fatal("direct update bypassed parent rule")
	}
	if _, err := r.UpdateRecordWhere(ctx, tenant, b.Child, b.Line("a", "p", 101).Record, nil); err == nil {
		t.Fatal("direct conditional update bypassed child rule")
	}
	if err := r.DeleteRecord(ctx, tenant, b.Parent, "p"); err == nil {
		t.Fatal("direct delete bypassed parent rule")
	}
}
