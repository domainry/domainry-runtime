package objectquery

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/domainry/domainry-orm/query"
	"github.com/domainry/domainry-orm/recordschema"
	"github.com/shopspring/decimal"

	querymodel "github.com/domainry/domainry-query-sdk/model"
	objectquerycontract "github.com/domainry/domainry-runtime/runtime/domain/objectquery/contract"
	querypagemodel "github.com/domainry/domainry-runtime/runtime/domain/querypage/model"
	querypageservice "github.com/domainry/domainry-runtime/runtime/domain/querypage/service"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	querypersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/query"
	recordpersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/record"
	persistencedriver "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/driver"
)

var _ objectquerycontract.Executor = (*SQLStore)(nil)

func (s *SQLStore) ExecuteObjectQuery(ctx context.Context, request objectquerycontract.ExecutionRequest) (objectquerycontract.ExecutionResult, error) {
	if s == nil || s.store == nil || s.store.DB() == nil {
		return objectquerycontract.ExecutionResult{}, fmt.Errorf("object query store is unavailable")
	}
	if err := request.Pagination.Validate(); err != nil {
		return objectquerycontract.ExecutionResult{}, fmt.Errorf("invalid object query pagination: %w", err)
	}
	if request.PaginationOwnsLimit {
		if request.Plan.ExplicitLimit {
			return objectquerycontract.ExecutionResult{}, fmt.Errorf("object query pagination cannot override an explicit result limit")
		}
		request.Plan.Limit = 0
	}
	if request.CrossTenantAggregate {
		request.Plan = crossTenantJoinSafePlan(request.Plan)
	}
	timeout := request.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	queryContext, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	tx, err := s.beginTx(queryContext, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return objectquerycontract.ExecutionResult{}, fmt.Errorf("begin object query snapshot: %w", err)
	}
	defer tx.Rollback()
	cteParts, sourceArgs, err := s.objectQuerySources(queryContext, tx, request)
	if err != nil {
		return objectquerycontract.ExecutionResult{}, err
	}
	pageSize := request.Pagination.PageSize()
	cursorKeyset := request.Pagination.Cursor != nil && len(request.Plan.OrderBy) > 0
	position := 0
	after := []any(nil)
	var total *int
	if request.Pagination.Cursor != nil {
		if len(request.Plan.OrderBy) == 0 && request.Pagination.CursorValue() != "" {
			return objectquerycontract.ExecutionResult{}, objectquerycontract.ErrInvalidCursor
		}
		state, decodeErr := querypageservice.DecodeCursorState(request.Pagination.CursorValue(), objectQueryCursorBinding(request), len(request.Plan.OrderBy))
		if decodeErr != nil {
			return objectquerycontract.ExecutionResult{}, fmt.Errorf("%w: %v", objectquerycontract.ErrInvalidCursor, decodeErr)
		}
		after, total, position = state.Values, state.Total, state.Position
		if request.Pagination.CursorValue() != "" && position == 0 {
			return objectquerycontract.ExecutionResult{}, objectquerycontract.ErrInvalidCursor
		}
	} else {
		position = (request.Pagination.Number() - 1) * pageSize
	}
	result := objectquerycontract.ExecutionResult{Rows: []objectquerycontract.Row{}}
	countRequested := request.Pagination.Offset != nil || request.Pagination.Cursor != nil && position == 0 && request.Pagination.WantsTotal()
	if countRequested {
		countArgs := append([]any(nil), sourceArgs...)
		countEmitter := objectQueryEmitter{dialect: s.store, profile: s.store.RuntimeEngine, parameters: request.Parameters, args: &countArgs}
		completeStatement, countErr := countEmitter.statement(request.Plan, cteParts)
		if countErr != nil {
			return objectquerycontract.ExecutionResult{}, countErr
		}
		countStatement := "SELECT COUNT(*) FROM (" + completeStatement + ") AS " + s.store.Identifier("domainry_query_count")
		var count int
		if countErr = tx.QueryRowContext(queryContext, countStatement, countArgs...).Scan(&count); countErr != nil {
			return objectquerycontract.ExecutionResult{}, fmt.Errorf("count object query: %w", countErr)
		}
		total = &count
	}
	if request.Plan.Limit > 0 && position >= request.Plan.Limit {
		result.PageInfo = objectQueryPageInfo(request.Pagination, total, false, "")
		if err := tx.Commit(); err != nil {
			return objectquerycontract.ExecutionResult{}, err
		}
		return result, nil
	}
	args := append([]any(nil), sourceArgs...)
	emitter := objectQueryEmitter{dialect: s.store, profile: s.store.RuntimeEngine, parameters: request.Parameters, args: &args}
	var statement string
	if cursorKeyset {
		statement, err = emitter.statementKeysetPage(request.Plan, cteParts, after, position, pageSize)
	} else if request.Pagination.Cursor != nil {
		statement, err = emitter.statement(request.Plan, cteParts)
	} else {
		var complete string
		complete, err = emitter.statement(request.Plan, cteParts)
		if err == nil {
			limit := pageSize + 1
			if request.Plan.Limit > 0 {
				remaining := request.Plan.Limit - position
				if limit > remaining {
					limit = remaining
				}
			}
			statement = "SELECT * FROM (" + complete + ") AS " + s.store.Identifier("domainry_query_offset_page") + " LIMIT " + strconv.Itoa(limit) + " OFFSET " + strconv.Itoa(position)
		}
	}
	if err != nil {
		return objectquerycontract.ExecutionResult{}, err
	}
	rows, err := tx.QueryContext(queryContext, statement, args...)
	if err != nil {
		return objectquerycontract.ExecutionResult{}, fmt.Errorf("query object query: %w", err)
	}
	defer rows.Close()
	cursorValues := make([][]any, 0, pageSize+1)
	for rows.Next() {
		hiddenColumns := 0
		if cursorKeyset {
			hiddenColumns = len(request.Plan.OrderBy) * 2
		}
		raw := make([]any, len(request.Plan.ResultSchema)+hiddenColumns)
		destinations := make([]any, len(raw))
		for index := range raw {
			destinations[index] = &raw[index]
		}
		if err := rows.Scan(destinations...); err != nil {
			return objectquerycontract.ExecutionResult{}, fmt.Errorf("scan object query: %w", err)
		}
		row := objectquerycontract.Row{}
		for index, column := range request.Plan.ResultSchema {
			if raw[index] == nil {
				row[column.Key] = nil
				continue
			}
			normalized, normalizeErr := objectQueryResultValue(s.store.RuntimeEngine, column, raw[index])
			if normalizeErr != nil {
				return objectquerycontract.ExecutionResult{}, normalizeErr
			}
			row[column.Key] = normalized
		}
		result.Rows = append(result.Rows, row)
		if cursorKeyset {
			values := make([]any, len(request.Plan.OrderBy))
			for index := range request.Plan.OrderBy {
				values[index] = raw[len(request.Plan.ResultSchema)+index*2+1]
			}
			cursorValues = append(cursorValues, values)
		}
	}
	if err := rows.Err(); err != nil {
		return objectquerycontract.ExecutionResult{}, err
	}
	hasMore := len(result.Rows) > pageSize
	if hasMore {
		result.Rows = result.Rows[:pageSize]
		if cursorKeyset {
			cursorValues = cursorValues[:pageSize]
		}
	}
	nextCursor := ""
	if cursorKeyset && hasMore && len(cursorValues) > 0 {
		nextCursor, err = querypageservice.EncodeCursorState(objectQueryCursorBinding(request), querypageservice.CursorState{
			Values: cursorValues[len(cursorValues)-1], Total: total, Position: position + len(result.Rows),
		})
		if err != nil {
			return objectquerycontract.ExecutionResult{}, err
		}
	}
	result.PageInfo = objectQueryPageInfo(request.Pagination, total, hasMore, nextCursor)
	if err := tx.Commit(); err != nil {
		return objectquerycontract.ExecutionResult{}, err
	}
	return result, nil
}

type objectQueryPaginationBinding struct {
	TenantID             string                                 `json:"tenant_id"`
	CrossTenantAggregate bool                                   `json:"cross_tenant_aggregate"`
	Plan                 querymodel.Plan                        `json:"plan"`
	Queries              map[string]recordmodel.RecordListQuery `json:"queries"`
	Parameters           map[string]any                         `json:"parameters"`
	PageSize             int                                    `json:"page_size"`
}

func objectQueryCursorBinding(request objectquerycontract.ExecutionRequest) objectQueryPaginationBinding {
	return objectQueryPaginationBinding{
		TenantID: request.TenantID, CrossTenantAggregate: request.CrossTenantAggregate, Plan: request.Plan,
		Queries: request.Queries, Parameters: request.Parameters, PageSize: request.Pagination.PageSize(),
	}
}

func objectQueryPageInfo(request querypagemodel.Request, total *int, hasNext bool, nextCursor string) querypagemodel.PageInfo {
	if request.Offset != nil {
		value := 0
		if total != nil {
			value = *total
		}
		return querypagemodel.PageInfo{Offset: &querypagemodel.OffsetPageInfo{Page: request.Offset.Page, PageSize: request.Offset.PageSize, Total: value, HasNext: hasNext}}
	}
	return querypagemodel.PageInfo{Cursor: &querypagemodel.CursorPageInfo{PageSize: request.Cursor.PageSize, HasNext: hasNext, NextCursor: nextCursor, Total: total}}
}

func crossTenantJoinSafePlan(plan querymodel.Plan) querymodel.Plan {
	plan.Sources = append([]querymodel.Source(nil), plan.Sources...)
	if len(plan.Sources) < 2 {
		return plan
	}
	root := querymodel.Expression{Kind: "field", Alias: plan.Sources[0].Alias, FieldKey: "tenant_id", Type: "text"}
	for index := 1; index < len(plan.Sources); index++ {
		source := plan.Sources[index]
		if source.JoinType == "exists" {
			if plan.Where != nil {
				value := objectQueryCrossTenantExists(*plan.Where, root, source.Alias)
				plan.Where = &value
			}
			continue
		}
		sameTenant := querymodel.Expression{Kind: "comparison", Operator: "=", Type: "boolean", Arguments: []querymodel.Expression{root, {Kind: "field", Alias: source.Alias, FieldKey: "tenant_id", Type: "text"}}}
		if source.On == nil {
			source.On = &sameTenant
		} else {
			combined := querymodel.Expression{Kind: "logical", Operator: "and", Type: "boolean", Arguments: []querymodel.Expression{*source.On, sameTenant}}
			source.On = &combined
		}
		plan.Sources[index] = source
	}
	return plan
}

func objectQueryCrossTenantExists(expression, root querymodel.Expression, existsAlias string) querymodel.Expression {
	if expression.Kind == "exists" && expression.Alias == existsAlias && len(expression.Arguments) == 1 {
		tenant := querymodel.Expression{Kind: "comparison", Operator: "=", Type: "boolean", Arguments: []querymodel.Expression{
			root, {Kind: "field", Alias: existsAlias, FieldKey: "tenant_id", Type: "text"},
		}}
		expression.Arguments[0] = querymodel.Expression{Kind: "logical", Operator: "and", Type: "boolean", Arguments: []querymodel.Expression{expression.Arguments[0], tenant}}
		return expression
	}
	for index := range expression.Arguments {
		expression.Arguments[index] = objectQueryCrossTenantExists(expression.Arguments[index], root, existsAlias)
	}
	for index := range expression.Whens {
		expression.Whens[index].Condition = objectQueryCrossTenantExists(expression.Whens[index].Condition, root, existsAlias)
		expression.Whens[index].Value = objectQueryCrossTenantExists(expression.Whens[index].Value, root, existsAlias)
	}
	if expression.Else != nil {
		value := objectQueryCrossTenantExists(*expression.Else, root, existsAlias)
		expression.Else = &value
	}
	return expression
}

func (s *SQLStore) objectQuerySources(ctx context.Context, tx *sql.Tx, request objectquerycontract.ExecutionRequest) ([]string, []any, error) {
	cteParts, args := make([]string, 0, len(request.Plan.Sources)), []any{}
	for index, source := range request.Plan.Sources {
		builder, err := s.objectQuerySourceSelect(ctx, tx, request, source)
		if err != nil {
			return nil, nil, err
		}
		statement, sourceArgs, err := builder.BuildWithOffset(len(args))
		if err != nil {
			return nil, nil, fmt.Errorf("build object query source %s: %w", source.Alias, err)
		}
		args = append(args, sourceArgs...)
		cteParts = append(cteParts, s.store.Identifier(objectQueryCTE(index))+" AS ("+statement+")")
	}
	return cteParts, args, nil
}

// Both query execution and analysis versioning use this exact tenant/RLS
// builder. The version reader adds only ordering and streams rows locally.
func (s *SQLStore) objectQuerySourceSelect(ctx context.Context, tx *sql.Tx, request objectquerycontract.ExecutionRequest, source querymodel.Source) (*query.SelectBuilder, error) {
	object, queryValue := request.Objects[source.Alias], request.Queries[source.Alias]
	if request.CrossTenantAggregate {
		queryValue = recordmodel.RecordListQuery{AuthorizationMode: recordmodel.RecordQueryAuthorizationUnrestricted, SelectFields: append([]string(nil), source.Fields...)}
		queryValue.SelectFields = append(queryValue.SelectFields, "tenant_id")
	}
	if queryValue.ScopeExpression != nil && querypersistence.ScopeExpressionHasRelation(*queryValue.ScopeExpression) {
		resolved, err := querypersistence.ResolveScopeMembership(s.store, request.TenantID, *queryValue.ScopeExpression, querypersistence.ScopeMembershipINThreshold, func(statement string, lookupArgs ...any) ([]string, error) {
			rows, queryErr := tx.QueryContext(ctx, statement, lookupArgs...)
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
		if err != nil {
			return nil, err
		}
		queryValue.ScopeExpression = &resolved
	}
	queryValue = recordpersistence.RecordQueryDatabaseValues(s.store.RuntimeEngine, object, queryValue)
	projections := objectQueryStoreSourceProjections(object.Key, queryValue.SelectFields)
	builder := query.NewSelectBuilder(s.store.SQLRenderer, object.Key).Projections(projections...)
	if !request.CrossTenantAggregate {
		predicate, err := querypersistence.BuildTenantPredicate(s.store, request.TenantID, queryValue)
		if err != nil {
			return nil, fmt.Errorf("build object query source %s scope: %w", source.Alias, err)
		}
		builder.Where(predicate)
	}
	return builder, nil
}

// SourceSelect exposes the exact source projection used by ObjectQuery to
// infrastructure readers that fingerprint the permission-scoped source. It
// deliberately accepts an existing transaction so execution and evidence can
// share identical tenant/RLS semantics without duplicating SQL construction.
func (s *SQLStore) SourceSelect(ctx context.Context, tx *sql.Tx, request objectquerycontract.ExecutionRequest, source querymodel.Source) (*query.SelectBuilder, error) {
	return s.objectQuerySourceSelect(ctx, tx, request, source)
}

func SourceColumns(selected []string) []string {
	return objectQueryStoreSourceColumns(selected)
}

func objectQueryCTE(index int) string { return fmt.Sprintf("object_query_source_%d", index) }

func objectQueryStoreSourceColumns(selected []string) []string {
	columns := []string{"id", "created_at", "updated_at"}
	seen := map[string]bool{"id": true, "created_at": true, "updated_at": true}
	for _, field := range selected {
		field = strings.TrimSpace(field)
		if field != "" && !seen[field] {
			seen[field] = true
			columns = append(columns, field)
		}
	}
	return columns
}

func objectQueryStoreSourceProjections(objectKey string, selected []string) []query.Projection {
	columns := objectQueryStoreSourceColumns(selected)
	projections := make([]query.Projection, 0, len(columns))
	for _, column := range columns {
		if column == "record_id" {
			projections = append(projections, query.ProjectAs(query.Column(recordschema.EntityIDColumn(objectKey)), "record_id"))
			continue
		}
		projections = append(projections, query.Project(query.Column(column)))
	}
	return projections
}

func objectQueryResultValue(profile persistencedriver.EngineProfile, column querymodel.ResultColumn, raw any) (any, error) {
	if bytes, ok := raw.([]byte); ok {
		raw = string(bytes)
	}
	if column.Type == "currency" {
		if profile.OrderedDecimalTextStorage() {
			minor, ok := new(big.Int).SetString(strings.TrimSpace(fmt.Sprint(raw)), 10)
			if !ok {
				return nil, fmt.Errorf("invalid exact currency result for %s", column.Key)
			}
			return decimal.NewFromBigInt(minor, int32(-column.Scale)).StringFixed(int32(column.Scale)), nil
		}
		value, err := decimal.NewFromString(strings.TrimSpace(fmt.Sprint(raw)))
		if err != nil {
			return nil, err
		}
		return value.StringFixed(int32(column.Scale)), nil
	}
	if column.Type == "decimal" {
		if profile.OrderedDecimalTextStorage() && column.Precision > 0 {
			minor, ok := new(big.Int).SetString(strings.TrimSpace(fmt.Sprint(raw)), 10)
			if !ok {
				return nil, fmt.Errorf("invalid exact decimal result for %s", column.Key)
			}
			return decimal.NewFromBigInt(minor, int32(-column.Scale)).StringFixed(int32(column.Scale)), nil
		}
		switch raw.(type) {
		case float32, float64:
			return nil, fmt.Errorf("backend.object_query.decimal_float_unsafe")
		}
		value, err := decimal.NewFromString(strings.TrimSpace(fmt.Sprint(raw)))
		if err != nil {
			return nil, err
		}
		return value.String(), nil
	}
	if column.Type == "number" {
		switch value := raw.(type) {
		case float64:
			if math.IsNaN(value) || math.IsInf(value, 0) {
				return nil, fmt.Errorf("backend.object_query.number_non_finite")
			}
			return value, nil
		case float32:
			if math.IsNaN(float64(value)) || math.IsInf(float64(value), 0) {
				return nil, fmt.Errorf("backend.object_query.number_non_finite")
			}
			return float64(value), nil
		case int64:
			return float64(value), nil
		case int:
			return float64(value), nil
		}
	}
	if column.Type == "integer" {
		switch value := raw.(type) {
		case int64:
			return value, nil
		case int:
			return int64(value), nil
		case float64:
			return int64(value), nil
		case string:
			parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			if err != nil {
				return nil, err
			}
			return parsed, nil
		}
	}
	if column.Type == "boolean" {
		switch value := raw.(type) {
		case bool:
			return value, nil
		case int64:
			return value != 0, nil
		case int:
			return value != 0, nil
		case string:
			if value == "0" {
				return false, nil
			}
			if value == "1" {
				return true, nil
			}
			parsed, err := strconv.ParseBool(strings.TrimSpace(value))
			if err != nil {
				return nil, err
			}
			return parsed, nil
		}
	}
	return fmt.Sprint(raw), nil
}
