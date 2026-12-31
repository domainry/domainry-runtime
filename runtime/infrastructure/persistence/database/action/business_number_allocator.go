package action

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	runtimeschema "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/schema"
)

// BusinessNumberAllocator owns the Runtime sequence-head table. It accepts
// only the transaction-bound executor placed in context by Action UoW.
type BusinessNumberAllocator struct {
	store *database.RuntimeStore
}

func NewBusinessNumberAllocator(store *database.RuntimeStore) *BusinessNumberAllocator {
	return &BusinessNumberAllocator{store: store}
}

func (a *BusinessNumberAllocator) Allocate(ctx context.Context, request runtimeext.BusinessNumberAllocation) (runtimeext.BusinessNumberResult, error) {
	if a == nil || a.store == nil {
		return runtimeext.BusinessNumberResult{}, fmt.Errorf("business number store is required")
	}
	request.TenantID = strings.TrimSpace(request.TenantID)
	request.ApplicationKey = strings.TrimSpace(request.ApplicationKey)
	request.ObjectKey = strings.TrimSpace(request.ObjectKey)
	request.Prefix = strings.TrimSpace(request.Prefix)
	request.Period = strings.TrimSpace(request.Period)
	if request.TenantID == "" || request.ApplicationKey == "" || request.ObjectKey == "" || request.Prefix == "" || request.Period == "" || request.Width < 1 || request.Width > 18 {
		return runtimeext.BusinessNumberResult{}, fmt.Errorf("business number allocation scope is invalid")
	}
	executor := database.ActionExecutionTransaction(ctx)
	if executor == nil {
		return runtimeext.BusinessNumberResult{}, fmt.Errorf("business number allocation requires an Action transaction")
	}
	if err := a.ensureHead(ctx, executor, request); err != nil {
		return runtimeext.BusinessNumberResult{}, err
	}
	where := a.where(1)
	lock := ""
	if a.store.Driver() == "postgres" || a.store.Driver() == "mysql" {
		lock = " FOR UPDATE"
	}
	query := "SELECT " + a.store.Identifier("last_value") + " FROM " + a.store.TableIdentifier(runtimeschema.BusinessNumberSequencesTable) + " WHERE " + strings.Join(where, " AND ") + lock
	var last int64
	if err := executor.QueryRowContext(ctx, query, request.TenantID, request.ApplicationKey, request.ObjectKey, request.Prefix, request.Period).Scan(&last); err != nil {
		return runtimeext.BusinessNumberResult{}, fmt.Errorf("read business number head: %w", err)
	}
	if last == math.MaxInt64 {
		return runtimeext.BusinessNumberResult{}, fmt.Errorf("business number sequence exhausted")
	}
	next := last + 1
	update := "UPDATE " + a.store.TableIdentifier(runtimeschema.BusinessNumberSequencesTable) + " SET " + a.store.Identifier("last_value") + " = " + a.store.Placeholder(1) + " WHERE " + strings.Join(a.where(2), " AND ")
	args := append([]any{next}, []any{request.TenantID, request.ApplicationKey, request.ObjectKey, request.Prefix, request.Period}...)
	if _, err := executor.ExecContext(ctx, update, args...); err != nil {
		return runtimeext.BusinessNumberResult{}, fmt.Errorf("advance business number head: %w", err)
	}
	return runtimeext.BusinessNumberResult{Value: fmt.Sprintf("%s-%s-%0*d", request.Prefix, request.Period, request.Width, next), Sequence: next, Period: request.Period}, nil
}

func (a *BusinessNumberAllocator) ensureHead(ctx context.Context, executor database.ActionExecutionExecutor, request runtimeext.BusinessNumberAllocation) error {
	table := a.store.TableIdentifier(runtimeschema.BusinessNumberSequencesTable)
	columns := []string{"tenant_id", "application_key", "object_key", "prefix", "period_key", "last_value"}
	values := []any{request.TenantID, request.ApplicationKey, request.ObjectKey, request.Prefix, request.Period, int64(0)}
	placeholders := make([]string, len(values))
	for index := range values {
		placeholders[index] = a.store.Placeholder(index + 1)
	}
	statement := "INSERT INTO " + table + " (" + strings.Join(a.quoted(columns), ", ") + ") VALUES (" + strings.Join(placeholders, ", ") + ")"
	if a.store.Driver() == "mysql" {
		statement = "INSERT IGNORE INTO " + table + " (" + strings.Join(a.quoted(columns), ", ") + ") VALUES (" + strings.Join(placeholders, ", ") + ")"
	} else {
		statement += " ON CONFLICT (" + strings.Join(a.quoted(columns[:5]), ", ") + ") DO NOTHING"
	}
	if _, err := executor.ExecContext(ctx, statement, values...); err != nil {
		return fmt.Errorf("ensure business number head: %w", err)
	}
	return nil
}

func (a *BusinessNumberAllocator) quoted(columns []string) []string {
	result := make([]string, len(columns))
	for index, column := range columns {
		result[index] = a.store.Identifier(column)
	}
	return result
}

func (a *BusinessNumberAllocator) where(start int) []string {
	columns := []string{"tenant_id", "application_key", "object_key", "prefix", "period_key"}
	result := make([]string, len(columns))
	for index, column := range columns {
		result[index] = a.store.Identifier(column) + " = " + a.store.Placeholder(start+index)
	}
	return result
}
