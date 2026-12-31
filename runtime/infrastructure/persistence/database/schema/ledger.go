package schema

import (
	"context"
	"fmt"

	ormschema "github.com/domainry/domainry-orm/schema"
)

const LedgerHeadsTable = "_record_ledger_heads"

func EnsureLedgerSchema(ctx context.Context, store Store) error {
	statement, args, err := ormschema.NewTableWithRequiredColumns(store.RuntimeRenderer(), LedgerHeadsTable, physicalIDColumn()).IfNotExists().Columns(
		ormschema.Column("tenant_id", ormschema.TextKey(191)).NotNull(),
		ormschema.Column("application_key", ormschema.TextKey(191)).NotNull(),
		ormschema.Column("object_key", ormschema.TextKey(191)).NotNull(),
		ormschema.Column("last_sequence", ormschema.BigInt()).NotNull(),
		ormschema.Column("entry_id", ormschema.TextKey(191)).NotNull(),
		ormschema.Column("entry_hash", ormschema.TextKey(64)).NotNull(),
		ormschema.Column("posted_millis", ormschema.BigInt()).NotNull(),
	).PrimaryKey("id").Unique("tenant_id", "application_key", "object_key").Build()
	if err != nil {
		return fmt.Errorf("build ledger head schema: %w", err)
	}
	if _, err := store.SchemaDB().ExecContext(ctx, statement, args...); err != nil {
		return fmt.Errorf("create ledger heads: %w", err)
	}
	return nil
}
