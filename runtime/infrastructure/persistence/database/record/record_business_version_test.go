package record

import (
	"testing"

	"github.com/domainry/domainry-foundation/mutation"
	ormschema "github.com/domainry/domainry-orm/schema"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
)

func TestApprovalRequiresCurrentBusinessVersionAtCommit(t *testing.T) {
	db := openRuntimeStore(t)
	if err := db.EnsureEvidenceSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	createTestRecordTable(t, db, "purchase", ormschema.Column("status", ormschema.Text()), ormschema.Column("version", ormschema.BigInt()))
	store := NewRecordStore(db)
	obj := definitionmodel.ObjectSchema{Key: "purchase", Fields: []definitionmodel.FieldSchema{{Key: "status", Type: "text"}, {Key: "version", Type: "integer"}}}
	ctx := t.Context()
	initial := recordmodel.Record{RecordID: "p1", CreatedAt: "2026-09-06T22:00:00Z", UpdatedAt: "2026-09-06T22:00:00Z", Data: map[string]any{"status": "pending", "version": int64(7)}}
	if err := store.InsertRecord(ctx, "tenant-a", obj, initial); err != nil {
		t.Fatal(err)
	}
	token := int64(7)
	for _, guard := range []transactionmodel.OptimisticPrecondition{
		{VersionField: "version"}, {ExpectedVersion: &token}, {VersionField: "status", ExpectedVersion: &token},
	} {
		err := store.CommitRecordMutation(ctx, "tenant-a", transactionmodel.RecordMutationCommit{
			Operation: "delete", Object: obj, RecordID: initial.RecordID, Optimistic: guard,
		})
		if err == nil || mutation.IsMutationConflict(err, mutation.MutationConflictOptimistic) {
			t.Fatalf("invalid condition reached storage: %+v err=%v", guard, err)
		}
	}
	approve := func(expected int64) error {
		return store.CommitRecordMutation(ctx, "tenant-a", transactionmodel.RecordMutationCommit{
			Operation: "update", Object: obj, Optimistic: transactionmodel.OptimisticPrecondition{VersionField: "version", ExpectedVersion: &expected},
			Record: recordmodel.Record{RecordID: initial.RecordID, CreatedAt: initial.CreatedAt, UpdatedAt: "2026-09-06T22:00:01Z", Data: map[string]any{"status": "approved", "version": int64(8)}},
		})
	}
	if err := approve(6); !mutation.IsMutationConflict(err, mutation.MutationConflictOptimistic) {
		t.Fatalf("stale revision: %v", err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() { <-start; results <- approve(7) }()
	}
	close(start)
	successes := 0
	for range 2 {
		err := <-results
		if err == nil {
			successes++
		} else if !mutation.IsMutationConflict(err, mutation.MutationConflictOptimistic) {
			t.Errorf("unexpected rejection: %v", err)
		}
	}
	got, found, err := store.GetRecord(ctx, "tenant-a", obj, initial.RecordID)
	if err != nil || !found || successes != 1 || got.Data["status"] != "approved" || got.Data["version"] != int64(8) {
		t.Fatalf("successes=%d got=%+v err=%v", successes, got, err)
	}
}
