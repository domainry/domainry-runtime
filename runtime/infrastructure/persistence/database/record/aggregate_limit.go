package record

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"

	"github.com/domainry/domainry-foundation/mutation"
	"github.com/domainry/domainry-orm/query"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

// Read the transactional image after all writes, before the owner can publish a
// receipt. The database has already resolved predicates, moves and repeated IDs.
// Authorization filters must not remove hidden contributions from the sum.
func (r RecordStore) checkAggregateTarget(ctx context.Context, tx TransactionExecutor, tenantID string, target aggregateTarget) error {
	a := target.rule
	statement, args, err := query.NewTenantSelectBuilder(r.store.SQLRenderer, a.Parent, tenantID).
		Columns(a.Limit.Key).Where(query.And(query.Equal(recordBusinessIDColumn(a.Parent), target.parentID), query.Equal("deleted", false))).Limit(1).Build()
	if err != nil {
		return err
	}
	var raw any
	err = tx.QueryRowContext(ctx, statement, args...).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		// Removing a parent and its last live child in either order is safe.
		// A live reference, even in an excluded status, must not be orphaned.
		statement, args, err := query.NewTenantSelectBuilder(r.store.SQLRenderer, a.Child, tenantID).
			Columns(a.RelationField).Where(target.liveChildren()).Limit(1).Build()
		if err != nil {
			return err
		}
		var link string
		err = tx.QueryRowContext(ctx, statement, args...).Scan(&link)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("check live aggregate references: %w", err)
		}
		return mutation.PolicyConflict("backend.policy.related_record_missing", a.Child, "", a.Key)
	}
	if err != nil {
		return fmt.Errorf("read aggregate limit %s: %w", a.Key, err)
	}
	limit, err := r.storedRelationNumber(a.Limit, raw)
	if err != nil {
		return fmt.Errorf("decode aggregate limit %s: %w", a.Key, err)
	}
	var total recordmodel.AggregateTotal
	if err := r.accumulateChildren(ctx, tx, tenantID, target, &total); err != nil {
		return fmt.Errorf("read aggregate %s: %w", a.Key, err)
	}
	ok, err := total.Within(limit)
	if err != nil {
		return err
	}
	if !ok {
		// Do not leak an old parent ID, an inaccessible row, a limit or a total.
		return mutation.PolicyConflict("backend.policy.related_aggregate_invariant", a.Child, "", a.Key)
	}
	return nil
}

func (target aggregateTarget) liveChildren() query.Predicate {
	return query.And(query.Equal(target.rule.RelationField, target.parentID), query.Equal("deleted", false))
}

func (r RecordStore) accumulateChildren(ctx context.Context, tx TransactionExecutor, tenantID string, target aggregateTarget, total *recordmodel.AggregateTotal) error {
	a := target.rule
	filter := target.liveChildren()
	if a.StatusField != "" {
		values := make([]any, len(a.IncludedStatuses))
		for i, status := range a.IncludedStatuses {
			values[i] = status
		}
		filter = query.And(filter, query.In(a.StatusField, values...))
	}
	builder := query.NewTenantSelectBuilder(r.store.SQLRenderer, a.Child, tenantID).Where(filter)
	switch a.Aggregate {
	case "count":
		statement, args, err := builder.Projections(query.Project(query.CountAll())).Build()
		if err != nil {
			return err
		}
		var count int64
		if err := tx.QueryRowContext(ctx, statement, args...).Scan(&count); err != nil {
			return err
		}
		return total.Add(strconv.FormatInt(count, 10))
	case "sum":
		// SQLite stores exact amounts as ordered strings with a per-field
		// offset. SQL SUM would coerce those strings to approximate numbers.
		statement, args, err := builder.Columns(a.Value.Key).Build()
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, statement, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var raw any
			if err := rows.Scan(&raw); err != nil {
				return err
			}
			n, err := r.storedRelationNumber(a.Value, raw)
			if err != nil {
				return err
			}
			if err := total.Add(n); err != nil {
				return err
			}
		}
		return rows.Err()
	default:
		return fmt.Errorf("unknown aggregate operation %q", a.Aggregate)
	}
}

func (r RecordStore) storedRelationNumber(field definitionmodel.RelationOperand, raw any) (string, error) {
	switch n := raw.(type) {
	case int64:
		if field.Type == "integer" {
			return strconv.FormatInt(n, 10), nil
		}
	case []byte:
		raw = string(n)
	case string:
	default:
		return "", fmt.Errorf("non-exact aggregate storage for %s", field.Key)
	}
	text, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("invalid aggregate storage for %s", field.Key)
	}
	switch field.Type {
	case "integer":
		n, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return "", fmt.Errorf("invalid stored integer for %s", field.Key)
		}
		return strconv.FormatInt(n, 10), nil
	case "currency":
		if r.store.RuntimeEngine.OrderedDecimalTextStorage() {
			if field.Precision < 1 || field.Precision > 38 || field.Scale < 0 || field.Scale > int32(field.Precision) {
				return "", fmt.Errorf("invalid aggregate precision for %s", field.Key)
			}
			return recordmodel.RecordDecodeSQLiteDecimal(text, recordmodel.RecordDecimalConfig{Precision: field.Precision, Scale: field.Scale})
		}
		return text, nil
	default:
		return "", fmt.Errorf("invalid aggregate operand type %q", field.Type)
	}
}
