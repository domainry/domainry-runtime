// Package lifecyclemodule binds the reusable Lifecycle module to Runtime's
// already-open database, ORM renderer, migration coordinator and transaction
// boundary. It contains no Lifecycle business or persistence implementation.
package lifecyclemodule

import (
	"context"
	"fmt"

	auditsdk "github.com/domainry/domainry-audit-sdk"
	auditcontract "github.com/domainry/domainry-audit-sdk/contract"
	lifecyclecontract "github.com/domainry/domainry-lifecycle-sdk/contract"
	"github.com/domainry/domainry-lifecycle-sdk/modulehost"
	ormdialect "github.com/domainry/domainry-orm/dialect"
	ormdriver "github.com/domainry/domainry-orm/driver"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
)

type Host struct {
	store   *database.RuntimeStore
	audit   auditsdk.Binding
	content interface {
		lifecyclecontract.ArtifactContentStore
		lifecyclecontract.ArtifactContentWriter
	}
}

func NewHost(store *database.RuntimeStore, audit auditsdk.Binding, content interface {
	lifecyclecontract.ArtifactContentStore
	lifecyclecontract.ArtifactContentWriter
}) Host {
	return Host{store: store, audit: audit, content: content}
}

func (h Host) Database() modulehost.Database { return h.store.DB() }
func (h Host) Dialect() modulehost.Dialect   { return h.store.RuntimeRenderer() }
func (h Host) Migrations() modulehost.MigrationRegistrar {
	return migrationRegistrar{store: h.store}
}
func (h Host) Transactions() modulehost.Transactor { return transactor{store: h.store} }

func (h Host) AuditAppender() auditcontract.Appender {
	if h.audit == nil {
		return nil
	}
	return h.audit.Appender()
}

func (h Host) AuditTransactionalAppender() auditcontract.TransactionalAppender {
	if h.audit == nil {
		return nil
	}
	return h.audit.TransactionalAppender()
}

func (h Host) ArtifactContentStore() lifecyclecontract.ArtifactContentStore {
	return h.content
}

func (h Host) ArtifactContentWriter() lifecyclecontract.ArtifactContentWriter {
	return h.content
}

type migrationRegistrar struct{ store *database.RuntimeStore }

func (r migrationRegistrar) ApplyOwnedMigrations(ctx context.Context, owner string, values []modulehost.SchemaMigration) error {
	return r.store.ApplyORMOwnedMigrations(ctx, owner, values)
}

type transactor struct{ store *database.RuntimeStore }

func (t transactor) begin(ctx context.Context) (ormdriver.Transaction, error) {
	// Lifecycle reads the current policy before publishing its successor.
	// Reserve SQLite's writer before the read to avoid upgrading an obsolete
	// WAL snapshot. Keep the host's normal isolation on server databases.
	if profile := t.store.RuntimeProfile(); profile.Name() == ormdialect.SQLite {
		return profile.BeginWrite(ctx, t.store.DB())
	}
	tx, err := t.store.DB().BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	return ormdriver.StandardTransaction{Tx: tx}, nil
}

func (t transactor) WithinTransaction(ctx context.Context, operation func(context.Context, modulehost.DBTX) error) error {
	if t.store == nil || t.store.DB() == nil || operation == nil {
		return fmt.Errorf("lifecycle transaction requires database and operation")
	}
	tx, err := t.begin(ctx)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(context.WithoutCancel(ctx))
		}
	}()
	if err := operation(modulehost.WithExecutor(ctx, tx), tx); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	committed = true
	return nil
}

var _ modulehost.Host = Host{}
var _ modulehost.AuditStoreHost = Host{}
var _ modulehost.ArtifactStoreHost = Host{}
