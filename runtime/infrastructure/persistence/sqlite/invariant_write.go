package sqlite

import (
	"context"

	ormdialect "github.com/domainry/domainry-orm/dialect"
	"github.com/domainry/domainry-orm/query"
	persistencedriver "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/driver"
)

var _ persistencedriver.InvariantWriteProfile = Engine{}

// SQLite starts deferred transactions. An UPDATE with a false predicate
// obtains the database writer reservation without touching a record, firing
// a row trigger or changing the connection mode for unrelated reads.
func (Engine) ReserveInvariantWrite(ctx context.Context, tx persistencedriver.SchemaDatabase, renderer ormdialect.Renderer, tenantID, table string) error {
	statement, args, err := query.NewTenantUpdateBuilder(renderer, table, tenantID).
		Set("updated_at", int64(0)).Where(query.AlwaysFalse()).Build()
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, statement, args...)
	return err
}
