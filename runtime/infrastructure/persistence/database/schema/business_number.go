package schema

import (
	"context"
	"fmt"

	ormschema "github.com/domainry/domainry-orm/schema"
)

const BusinessNumberSequencesTable = "_business_number_sequences"

func EnsureBusinessNumberSchema(ctx context.Context, store Store) error {
	statement, args, err := ormschema.NewTableWithRequiredColumns(store.RuntimeRenderer(), BusinessNumberSequencesTable, physicalIDColumn()).IfNotExists().Columns(
		ormschema.Column("tenant_id", ormschema.TextKey(191)).NotNull(),
		ormschema.Column("application_key", ormschema.TextKey(191)).NotNull(),
		ormschema.Column("object_key", ormschema.TextKey(191)).NotNull(),
		ormschema.Column("prefix", ormschema.TextKey(64)).NotNull(),
		ormschema.Column("period_key", ormschema.TextKey(32)).NotNull(),
		ormschema.Column("last_value", ormschema.BigInt()).NotNull(),
	).PrimaryKey("id").Unique("tenant_id", "application_key", "object_key", "prefix", "period_key").Build()
	if err != nil {
		return fmt.Errorf("build business number schema: %w", err)
	}
	if _, err := store.SchemaDB().ExecContext(ctx, statement, args...); err != nil {
		return fmt.Errorf("create business number sequences: %w", err)
	}
	return nil
}
