package database

import (
	"github.com/domainry/domainry-foundation/mutation"
	"github.com/domainry/domainry-orm/query"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"

	"context"
	"database/sql"
	"fmt"

	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/failure"

	querypersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/query"

	"strings"

	"github.com/domainry/domainry-foundation/secrets"
	ormdialect "github.com/domainry/domainry-orm/dialect"
	ormschema "github.com/domainry/domainry-orm/schema"
	runtimeschema "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/schema"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/driver"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

func (s *RuntimeStore) TenantListWhereClause(workspaceID string, queryValue recordmodel.RecordListQuery) (string, []any, error) {
	return querypersistence.BuildTenantWhere(s, workspaceID, queryValue)
}

func (s *RuntimeStore) TenantListPredicate(workspaceID string, queryValue recordmodel.RecordListQuery) (query.Predicate, error) {
	return querypersistence.BuildTenantPredicate(s, workspaceID, queryValue)
}

func (s *RuntimeStore) ListOrderClause(queryValue recordmodel.RecordListQuery) string {
	return querypersistence.BuildOrder(s, queryValue)
}

func MutationConstraintError(err error, resource, identifier string, kind mutation.MutationConflictKind) error {
	return failure.ConstraintError(err, resource, identifier, kind)
}

func MutationTransactionError(err error, resource, identifier string) error {
	return failure.TransactionError(err, resource, identifier)
}

func NullableText(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}

func BoolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func (s *RuntimeStore) InsertStatement(table string, columns []string) string {
	return "INSERT INTO " + s.TableIdentifier(table) + " (" + strings.Join(QuotedColumns(s, columns), ", ") + ") VALUES (" + strings.Join(placeholders(s, len(columns)), ", ") + ")"
}

func (s *RuntimeStore) InsertSystemRowContext(ctx context.Context, table string, columns []string, values []any) error {
	return s.insertSystemRowContext(ctx, table, columns, values)
}

func QuotedColumns(store *RuntimeStore, columns []string) []string {
	return quotedColumns(store, columns)
}

func (s *RuntimeStore) SecretMaterialKey() [32]byte            { return s.secretMaterialKey }
func (s *RuntimeStore) SecretKeyProvider() secrets.KeyProvider { return s.secretKeyProvider }

func (s *RuntimeStore) CreateIndexIfMissing(ctx context.Context, table, index string, unique bool, columns ...string) error {
	return runtimeschema.CreateIndexIfMissing(ctx, s, table, index, unique, columns...)
}

func (s *RuntimeStore) EnsureRuntimeColumn(ctx context.Context, tableName, columnName string, definition ormschema.ColumnDefinition) error {
	tableName, columnName = strings.TrimSpace(tableName), strings.TrimSpace(columnName)
	if tableName == "" || columnName == "" {
		return fmt.Errorf("runtime table and column names are required")
	}
	table, found, err := s.RuntimeProfile().InspectModuleSchemaTable(ctx, s.SchemaDB(), s.RuntimeRenderer(), s.DatabaseSchema(), tableName)
	if err != nil {
		return fmt.Errorf("inspect %s: %w", tableName, err)
	}
	if !found {
		return fmt.Errorf("inspect %s: table not found", tableName)
	}
	for _, column := range table.Columns {
		if column.Name == columnName {
			return nil
		}
	}
	statement, arguments, err := ormschema.NewAddColumn(s.RuntimeRenderer(), tableName, definition).Build()
	if err != nil {
		return fmt.Errorf("build %s.%s: %w", tableName, columnName, err)
	}
	if _, err := s.SchemaDB().ExecContext(ctx, statement, arguments...); err != nil {
		return fmt.Errorf("add %s.%s: %w", tableName, columnName, err)
	}
	return nil
}

func (s *RuntimeStore) ApplicationSchemaIDColumnType() string { return s.metadataIDColumnType() }
func (s *RuntimeStore) RuntimeTableExists(ctx context.Context, table string) (bool, error) {
	base := s.sqlBase()
	queryValue := base.RuntimeEngine.TableExistsQuery(base.SQLRenderer, base.DatabaseSchema, strings.TrimSpace(table))
	if strings.TrimSpace(queryValue.Statement) == "" {
		return false, fmt.Errorf("database engine does not support table inspection")
	}
	var count int
	if err := s.schemaDatabase().QueryRowContext(ctx, queryValue.Statement, queryValue.Arguments...).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}
func (s *RuntimeStore) LocalizedTextKeyColumnType() string {
	return s.sqlBase().RuntimeEngine.TextKeyColumnType(128)
}
func (s *RuntimeStore) RuntimeColumnDefinition(definition string) string {
	return s.runtimeColumnDefinition(definition)
}
func (s *RuntimeStore) RuntimeProfile() driver.EngineProfile { return s.sqlBase().RuntimeEngine }
func (s *RuntimeStore) RuntimeRenderer() ormdialect.Renderer { return s.sqlBase().SQLRenderer }

func ValidateExternalMigrationBackup(driverName, evidencePath string) error {
	_, err := validateExternalMigrationBackup(driverName, evidencePath)
	return err
}

func MigrationPathsForEngine(cfg config.Config, engine driver.Engine) ([]string, error) {
	return (&RuntimeStore{engine: engine}).migrationPaths(cfg)
}

func (s *RuntimeStore) CreateSQLiteMigrationBackup(ctx context.Context, cfg config.Config) (string, error) {
	return s.createSQLiteMigrationBackup(ctx, cfg)
}

func NonNilMap(value map[string]any) map[string]any {
	if value == nil {
		return map[string]any{}
	}
	return value
}

func recordMutationTxOptions() *sql.TxOptions {
	return &sql.TxOptions{Isolation: sql.LevelSerializable}
}
