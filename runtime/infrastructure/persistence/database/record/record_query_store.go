package record

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-orm/query"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	querypagemodel "github.com/domainry/domainry-runtime/runtime/domain/querypage/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordvalidation "github.com/domainry/domainry-runtime/runtime/domain/record/validation"
	querypersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/query"
)

func (r RecordStore) ListRecords(ctx context.Context, tenantID string, object definitionmodel.ObjectSchema, queryValue recordmodel.RecordListQuery) (recordmodel.RecordPageResult, error) {
	tenantID, err := requireRecordTenantID(tenantID)
	if err != nil {
		return recordmodel.RecordPageResult{}, err
	}
	if err := queryValue.NormalizeContentLocales(); err != nil {
		return recordmodel.RecordPageResult{}, &apperror.AppError{Kind: apperror.KindBadRequest, Code: "backend.record.locale_invalid", Err: err}
	}
	if strings.TrimSpace(queryValue.RootObjectKey) == "" {
		queryValue.RootObjectKey = object.Key
	}
	if queryValue.Pagination.Offset == nil && queryValue.Pagination.Cursor == nil {
		queryValue.Pagination = recordmodel.OffsetPage(1, 25)
	}
	if err := queryValue.Pagination.Validate(); err != nil {
		return recordmodel.RecordPageResult{}, &apperror.AppError{Kind: apperror.KindBadRequest, Code: "backend.record.pagination_invalid", Err: err}
	}
	cursorMode := queryValue.Pagination.Mode() == querypagemodel.ModeCursor
	queryValue.StableNullsLast = cursorMode
	queryValue.FilterExpression, err = recordvalidation.RecordNormalizeFilterExpression(object, queryValue.FilterExpression)
	if err != nil {
		return recordmodel.RecordPageResult{}, fmt.Errorf("normalize record filter: %w", err)
	}
	queryValue.SelectFields, err = recordvalidation.RecordNormalizeSelectFields(object, queryValue.SelectFields)
	if err != nil {
		return recordmodel.RecordPageResult{}, fmt.Errorf("normalize record projection: %w", err)
	}
	lockIntent := strings.TrimSpace(queryValue.LockIntent)
	if lockIntent == "" {
		lockIntent = recordmodel.RecordQueryLockNone
	}
	actionTx := actionExecutionTransaction(ctx)
	switch lockIntent {
	case recordmodel.RecordQueryLockNone:
	case recordmodel.RecordQueryLockForUpdate, recordmodel.RecordQueryLockForUpdateSkipLocked:
		if actionTx == nil {
			return recordmodel.RecordPageResult{}, fmt.Errorf("record query lock intent %q requires a transactional claim owner", lockIntent)
		}
	default:
		return recordmodel.RecordPageResult{}, fmt.Errorf("record query lock intent %q is invalid", lockIntent)
	}
	s := r.store
	if queryValue.AuthorizationDiagnostic != nil {
		return recordmodel.RecordPageResult{}, &apperror.AppError{Kind: apperror.KindForbidden, Code: queryValue.AuthorizationDiagnostic.Code, Params: map[string]string{"object_key": queryValue.AuthorizationDiagnostic.ObjectKey, "detail": queryValue.AuthorizationDiagnostic.Detail}}
	}

	// Cursor boundaries pass through the same schema validator and database
	// codecs as ordinary filters, preserving exact decimal and datetime types.
	cursorQuery := queryValue
	cursorValues, cursorTotal, cursorPosition, err := decodeRecordQueryCursor(tenantID, object, cursorQuery)
	if err != nil {
		return recordmodel.RecordPageResult{}, &apperror.AppError{Kind: apperror.KindBadRequest, Code: "backend.record.pagination_cursor_invalid", Err: err}
	}
	baseFilter := cloneRecordCursorFilter(queryValue.FilterExpression)
	countRequested := queryValue.Pagination.Mode() == querypagemodel.ModeOffset || cursorMode && len(cursorValues) == 0 && queryValue.Pagination.WantsTotal()
	executor := r.queryExecutor(ctx)
	var readTx *sql.Tx
	needsScopeSnapshot := queryValue.ScopeExpression != nil && querypersistence.ScopeExpressionHasRelation(*queryValue.ScopeExpression)
	needsTranslationSnapshot := queryValue.Locale != "" && len(recordmodel.RecordLocalizedFieldKeys(object)) != 0
	if actionTx == nil && (needsScopeSnapshot || countRequested || needsTranslationSnapshot) {
		readTx, err = r.database().BeginTx(ctx, recordScopeReadTxOptions(s.RuntimeEngine))
		if err != nil {
			return recordmodel.RecordPageResult{}, fmt.Errorf("begin record page snapshot: %w", err)
		}
		defer readTx.Rollback()
		executor = readTx
		// The translation lookup must see the same snapshot, even on SQLite
		// pools with one connection.
		if needsTranslationSnapshot {
			ctx = WithActionExecutionTransaction(ctx, readTx)
		}
	}
	if needsScopeSnapshot {
		resolved, resolveErr := querypersistence.ResolveScopeMembership(s, tenantID, *queryValue.ScopeExpression, querypersistence.ScopeMembershipINThreshold, func(statement string, args ...any) ([]string, error) {
			rows, queryErr := executor.QueryContext(ctx, statement, args...)
			if queryErr != nil {
				return nil, queryErr
			}
			defer rows.Close()
			values := []string{}
			for rows.Next() {
				var value string
				if scanErr := rows.Scan(&value); scanErr != nil {
					return nil, scanErr
				}
				values = append(values, value)
			}
			return values, rows.Err()
		})
		if resolveErr != nil {
			return recordmodel.RecordPageResult{}, resolveErr
		}
		queryValue.ScopeExpression = &resolved
	}
	countQuery := queryValue
	countQuery.FilterExpression = baseFilter
	queryValue = recordQueryDBValues(s.RuntimeEngine, object, queryValue)
	countQuery = recordQueryDBValues(s.RuntimeEngine, object, countQuery)
	predicate, err := recordLocalizedSearchPredicate(s, tenantID, object, queryValue)
	if err != nil {
		return recordmodel.RecordPageResult{}, err
	}
	if len(cursorValues) > 0 {
		cursorPredicate, cursorErr := recordQueryCursorPredicate(tenantID, object, queryValue, cursorValues)
		if cursorErr != nil {
			return recordmodel.RecordPageResult{}, &apperror.AppError{Kind: apperror.KindBadRequest, Code: "backend.record.pagination_cursor_invalid", Err: cursorErr}
		}
		predicate = query.And(predicate, cursorPredicate)
	}
	countPredicate, err := recordLocalizedSearchPredicate(s, tenantID, object, countQuery)
	if err != nil {
		return recordmodel.RecordPageResult{}, err
	}
	var total int
	totalKnown := false
	if cursorTotal != nil {
		total, totalKnown = *cursorTotal, true
	}
	if countRequested {
		countSQL, countArgs, buildErr := query.NewTenantSelectBuilder(s.SQLRenderer, object.Key, tenantID).Projections(query.Project(query.CountAll())).Where(countPredicate).Build()
		if buildErr != nil {
			return recordmodel.RecordPageResult{}, buildErr
		}
		if err := executor.QueryRowContext(ctx, countSQL, countArgs...).Scan(&total); err != nil {
			return recordmodel.RecordPageResult{}, fmt.Errorf("count records: %w", err)
		}
		totalKnown = true
	}

	pageSize := queryValue.Pagination.PageSize()
	fetchLimit := pageSize
	if cursorMode {
		fetchLimit++
	}
	projections := recordListProjections(object.Key, queryValue.SelectFields)
	cursorColumns := map[string]string(nil)
	if cursorMode {
		projections, cursorColumns = recordCursorProjections(tenantID, object, queryValue)
	}
	selectBuilder := query.NewTenantSelectBuilder(s.SQLRenderer, object.Key, tenantID).
		Projections(projections...).
		Where(predicate).
		OrderBy(recordLocalizedOrders(tenantID, object, queryValue)...).
		Limit(fetchLimit)
	if queryValue.Pagination.Offset != nil && queryValue.Pagination.Offset.Page > 1 {
		selectBuilder.Offset((queryValue.Pagination.Offset.Page - 1) * pageSize)
	}
	if lockIntent != recordmodel.RecordQueryLockNone {
		selectBuilder, err = s.RuntimeEngine.ApplyClaimLock(selectBuilder, lockIntent == recordmodel.RecordQueryLockForUpdateSkipLocked)
		if err != nil {
			return recordmodel.RecordPageResult{}, fmt.Errorf("apply record query lock: %w", err)
		}
	}
	listSQL, listArgs, buildErr := selectBuilder.Build()
	if buildErr != nil {
		return recordmodel.RecordPageResult{}, buildErr
	}
	rows, err := executor.QueryContext(ctx, listSQL, listArgs...)
	if err != nil {
		return recordmodel.RecordPageResult{}, fmt.Errorf("list records: %w", err)
	}
	records, err := recordsFromRowsWithCursorColumns(s.RuntimeEngine, object, rows, cursorColumns)
	if err != nil {
		_ = rows.Close()
		return recordmodel.RecordPageResult{}, err
	}
	_ = rows.Close()
	pageNumber, hasNext := 1, false
	if queryValue.Pagination.Offset != nil {
		pageNumber = queryValue.Pagination.Offset.Page
		hasNext = (pageNumber-1)*pageSize+len(records) < total
	} else {
		pageNumber = cursorPosition/pageSize + 1
		hasNext = len(records) > pageSize
		if hasNext {
			records = records[:pageSize]
		}
	}
	nextCursor := ""
	if cursorMode && hasNext && len(records) > 0 {
		var totalPointer *int
		if totalKnown {
			totalPointer = &total
		}
		nextCursor, err = encodeRecordQueryCursor(tenantID, object, cursorQuery, records[len(records)-1], totalPointer, cursorPosition+len(records))
		if err != nil {
			return recordmodel.RecordPageResult{}, fmt.Errorf("encode record page cursor: %w", err)
		}
	}
	records, err = r.applyRecordLocalization(ctx, tenantID, object, records, queryValue.SelectFields, queryValue.Locale, queryValue.FallbackLocale)
	if err != nil {
		return recordmodel.RecordPageResult{}, err
	}
	if readTx != nil {
		if err := readTx.Commit(); err != nil {
			return recordmodel.RecordPageResult{}, fmt.Errorf("commit record page snapshot: %w", err)
		}
	}
	return recordmodel.RecordPageResult{Items: records, Page: pageNumber, PageSize: pageSize, Total: total, TotalKnown: totalKnown, HasNext: hasNext, NextCursor: nextCursor}, nil
}
