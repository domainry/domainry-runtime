package lifecyclemodule_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/domainry/domainry-lifecycle-sdk/modulehost"
	"github.com/domainry/domainry-orm/query"
	"github.com/domainry/domainry-orm/schema"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/lifecyclemodule"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/sqlite"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

func TestLifecycleSQLiteReservesWriterBeforeReadingPolicy(t *testing.T) {
	ctx := t.Context()
	store, err := database.OpenContext(ctx, config.Config{
		DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "host.db"),
		DatabaseMaxOpenConns: 2, DatabaseLockTimeout: 15 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	host := lifecyclemodule.NewHost(store, nil, nil)
	const table = "policy_fixture"
	create, args, err := schema.NewTable(host.Dialect(), table).Columns(
		schema.Column("tenant_id", schema.TextKey(64)).NotNull(),
		schema.Column("revision", schema.BigInt()).NotNull(),
	).PrimaryKey("tenant_id", "revision").Build()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := host.Database().ExecContext(ctx, create, args...); err != nil {
		t.Fatal(err)
	}
	read, params, err := query.NewTenantSelectBuilder(host.Dialect(), table, "a").Columns("revision").Build()
	if err != nil {
		t.Fatal(err)
	}
	insert := func(ctx context.Context, tx modulehost.DBTX, tenant string, revision int64) error {
		write, values, err := query.NewTenantInsertBuilder(host.Dialect(), table, tenant).Columns("revision").Values(revision).Build()
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, write, values...)
		return err
	}

	// Policy publication reads the current revision before writing. An
	// unrelated commit in between invalidates a deferred SQLite snapshot.
	var concurrent error
	err = host.Transactions().WithinTransaction(ctx, func(txctx context.Context, tx modulehost.DBTX) error {
		if modulehost.ExecutorFromContext(txctx, nil) != tx {
			t.Fatal("Lifecycle callback did not receive its transaction")
		}
		var version int64
		if err := tx.QueryRowContext(txctx, read, params...).Scan(&version); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("expected no initial version: %d %v", version, err)
		}
		concurrent = insert(ctx, host.Database(), "b", 1)
		return insert(txctx, tx, "a", 1)
	})
	if err != nil || !sqlite.IsBusy(concurrent) {
		t.Fatalf("policy transaction=%v concurrent writer=%v", err, concurrent)
	}
	if err := insert(ctx, host.Database(), "b", 1); err != nil {
		t.Fatalf("writer unavailable after commit: %v", err)
	}
	rejected := errors.New("audit rejected")
	err = host.Transactions().WithinTransaction(ctx, func(txctx context.Context, tx modulehost.DBTX) error {
		if err := insert(txctx, tx, "a", 2); err != nil {
			return err
		}
		return rejected
	})
	if !errors.Is(err, rejected) {
		t.Fatalf("unexpected rollback error: %v", err)
	}
	if err := insert(ctx, host.Database(), "a", 2); err != nil {
		t.Fatalf("failed transaction kept its write or lock: %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	defer cancel()
	err = host.Transactions().WithinTransaction(cancelled, func(txctx context.Context, tx modulehost.DBTX) error {
		if err := insert(txctx, tx, "a", 3); err != nil {
			return err
		}
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled callback committed: %v", err)
	}
	if err := insert(ctx, host.Database(), "a", 3); err != nil {
		t.Fatalf("cancelled transaction kept its write or lock: %v", err)
	}
}
