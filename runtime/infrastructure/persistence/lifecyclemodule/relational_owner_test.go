package lifecyclemodule_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	lifecyclemodel "github.com/domainry/domainry-lifecycle-sdk/model"
	"github.com/domainry/domainry-lifecycle-sdk/modulehost"
	"github.com/domainry/domainry-orm/query"
	"github.com/domainry/domainry-orm/schema"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/lifecyclemodule"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

type cleanupArchives struct {
	archivedThrough int
	onChild         func(context.Context) error
}

func (a cleanupArchives) Archived(_ context.Context, _, _, id, _ string) (bool, error) {
	n, err := strconv.Atoi(id)
	return n <= a.archivedThrough, err
}

func (a cleanupArchives) ArchivePayload(ctx context.Context, _ string, _ lifecyclemodel.CleanupJob, _ lifecyclemodel.PolicyVersion, table, _ string, _ []byte) (bool, error) {
	if table == "details" && a.onChild != nil {
		if err := a.onChild(ctx); err != nil {
			return false, err
		}
	}
	return true, nil
}

func TestCleanupPagingAndChildRollback(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	store, err := database.OpenContext(ctx, config.Config{
		DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "cleanup.db"), DatabaseMaxOpenConns: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	dialect := store.RuntimeRenderer()
	now := time.Now().UTC().Truncate(time.Millisecond)
	anchor := now.Add(-3 * time.Hour)
	exec := func(stmt string, args []any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.DB().ExecContext(ctx, stmt, args...); err != nil {
			t.Fatal(err)
		}
	}
	const tenant = "test"
	for _, table := range []string{"entries", "details"} {
		exec(schema.NewTable(dialect, table).Columns(
			schema.Column("tenant_id", schema.TextKey(64)).NotNull(),
			schema.Column("id", schema.BigInt()).NotNull(),
			schema.Column("parent_id", schema.TextKey(64)).NotNull(),
			schema.Column("anchor", schema.BigInt()).NotNull(),
		).PrimaryKey("tenant_id", "id").Build())
	}
	// All timestamps tie. The first page contains only archived rows.
	for i := 1; i <= 130; i++ {
		exec(query.NewTenantInsertBuilder(dialect, "entries", tenant).Columns("id", "parent_id", "anchor").Values(i, "", anchor.UnixMilli()).Build())
	}
	exec(query.NewTenantInsertBuilder(dialect, "details", tenant).Columns("id", "parent_id", "anchor").Values(1, "1", anchor.UnixMilli()).Build())
	spec := lifecyclemodule.RelationalCleanupSpec{
		PolicyKey: "cleanup", Table: "entries", TenantColumn: "tenant_id", IDColumn: "id", TimeColumn: "anchor",
		ChildCollections: []lifecyclemodule.RelationalChildCollection{{Table: "details", IDColumn: "id", TenantColumn: "tenant_id", ParentColumn: "parent_id"}},
	}
	policy := lifecyclemodel.PolicyVersion{Policy: lifecyclemodel.RetentionPolicy{Key: spec.PolicyKey, Owner: "record", DefaultRetention: time.Hour}}
	owner := lifecyclemodule.NewRelationalOwnerExecutor(store, cleanupArchives{archivedThrough: 128}, "record", spec)
	preview, err := owner.Preview(ctx, tenant, policy, now)
	if err != nil || preview.Rows != 2 || !preview.OldestEligible.Equal(anchor) {
		t.Fatalf("preview across tied timestamps: %+v err=%v", preview, err)
	}

	// Move the parent's timestamp while its child is archived. Both timestamps
	// are eligible, so a cutoff check alone cannot detect this change.
	changed := false
	archives := cleanupArchives{onChild: func(ctx context.Context) error {
		tx := modulehost.ExecutorFromContext(ctx, nil)
		if tx == nil {
			return fmt.Errorf("child archive outside cleanup transaction")
		}
		stmt, args, err := query.NewTenantUpdateBuilder(dialect, "entries", tenant).Set("anchor", anchor.Add(time.Hour).UnixMilli()).Where(query.Equal("id", 1)).Build()
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, stmt, args...)
		changed = err == nil
		return err
	}}
	job := lifecyclemodel.CleanupJob{TenantID: tenant, PolicyKey: spec.PolicyKey, Operation: lifecyclemodel.OperationPurge, CreatedAt: now, UpdatedAt: now}
	owner = lifecyclemodule.NewRelationalOwnerExecutor(store, archives, "record", spec)
	if batch, err := owner.ProcessBatch(ctx, job, policy, nil, 1); err == nil || !changed || batch.Purged != 0 {
		t.Fatalf("expected rollback on parent change: %+v changed=%v err=%v", batch, changed, err)
	}
	added := false
	archives.onChild = func(ctx context.Context) error {
		stmt, args, err := query.NewTenantInsertBuilder(dialect, "details", tenant).Columns("id", "parent_id", "anchor").Values(2, "1", anchor.UnixMilli()).Build()
		if err != nil {
			return err
		}
		_, err = modulehost.ExecutorFromContext(ctx, store.DB()).ExecContext(ctx, stmt, args...)
		added = err == nil
		return err
	}
	owner = lifecyclemodule.NewRelationalOwnerExecutor(store, archives, "record", spec)
	if batch, err := owner.ProcessBatch(ctx, job, policy, nil, 1); err == nil || !added || batch.Purged != 0 {
		t.Fatalf("expected rollback on new child: %+v added=%v err=%v", batch, added, err)
	}
	// The retry must see the original parent and only its original child.
	owner = lifecyclemodule.NewRelationalOwnerExecutor(store, cleanupArchives{}, "record", spec)
	invalid := job
	invalid.Operation = lifecyclemodel.OperationErase
	if _, err := owner.ProcessBatch(ctx, invalid, policy, nil, 1); err == nil {
		t.Fatal("subject erasure must not run as a cleanup purge")
	}
	batch, err := owner.ProcessBatch(ctx, job, policy, nil, 1)
	if err != nil || batch.Purged != 2 || batch.Archived != 2 || batch.Done || batch.Checkpoint == "" {
		t.Fatalf("retry after rollback: %+v err=%v", batch, err)
	}
	job.Checkpoint = batch.Checkpoint
	job.DryRun = true
	batch, err = owner.ProcessBatch(ctx, job, policy, nil, 129)
	if err != nil || batch.Scanned != 129 || !batch.Done || batch.Purged != 0 {
		t.Fatalf("resume after parent: %+v err=%v", batch, err)
	}
}
