package tenantaggregate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"github.com/domainry/domainry-orm/query"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordvalidation "github.com/domainry/domainry-runtime/runtime/domain/record/validation"
	aggregatecontract "github.com/domainry/domainry-runtime/runtime/domain/tenantaggregate/contract"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	querypersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/query"
	recordpersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/record"
	"github.com/shopspring/decimal"
)

type Store struct {
	runtime *database.RuntimeStore
}

func NewStore(store *database.RuntimeStore) *Store { return &Store{runtime: store} }

var _ aggregatecontract.Catalog = (*Store)(nil)
var _ aggregatecontract.ActiveResolver = (*Store)(nil)
var _ aggregatecontract.UsageResolver = (*Store)(nil)
var _ aggregatecontract.Repository = (*Store)(nil)

func (store *Store) ListActive(ctx context.Context, scope principalmodel.SystemScope, limit int) ([]aggregatecontract.Tenant, error) {
	if store == nil || store.runtime == nil || store.runtime.DB() == nil {
		return nil, fmt.Errorf("Tenant aggregate catalog is unavailable")
	}
	if !scope.Valid() || scope.Kind != principalmodel.SystemScopeInstallation {
		return nil, fmt.Errorf("installation scope is required")
	}
	if limit <= 0 || limit > runtimeext.CrossTenantAggregateMaximumTenants {
		return nil, fmt.Errorf("Tenant aggregate catalog limit is invalid")
	}
	statement, arguments, err := query.NewSelectBuilder(store.runtime.RuntimeRenderer(), "_tenants").
		Columns("tenant_id", "canonical_code").Where(query.Equal("status", "active")).
		OrderBy(query.Ascending("canonical_code"), query.Ascending("id")).Limit(limit + 1).Build()
	if err != nil {
		return nil, fmt.Errorf("build Tenant aggregate catalog query: %w", err)
	}
	rows, err := store.runtime.DB().QueryContext(ctx, statement, arguments...)
	if err != nil {
		return nil, fmt.Errorf("query Tenant aggregate catalog: %w", err)
	}
	defer rows.Close()
	result := make([]aggregatecontract.Tenant, 0, limit+1)
	for rows.Next() {
		var tenant aggregatecontract.Tenant
		if err := rows.Scan(&tenant.ID, &tenant.CanonicalCode); err != nil {
			return nil, err
		}
		tenant.ID, tenant.CanonicalCode = strings.TrimSpace(tenant.ID), strings.TrimSpace(tenant.CanonicalCode)
		if _, err := principalmodel.NewTenantID(tenant.ID); err != nil || tenant.CanonicalCode == "" {
			return nil, fmt.Errorf("invalid installation Tenant catalog row")
		}
		result = append(result, tenant)
	}
	return result, rows.Err()
}

func (store *Store) ResolveActive(ctx context.Context, scope principalmodel.SystemScope, tenantIDs []string) (map[string]aggregatecontract.Tenant, error) {
	if store == nil || store.runtime == nil || store.runtime.DB() == nil {
		return nil, fmt.Errorf("Tenant catalog is unavailable")
	}
	if !scope.Valid() || scope.Kind != principalmodel.SystemScopeInstallation {
		return nil, fmt.Errorf("installation scope is required")
	}
	if len(tenantIDs) == 0 || len(tenantIDs) > runtimeext.TenantIdentityUsageMaximumPageSize {
		return nil, fmt.Errorf("Tenant catalog resolve limit is invalid")
	}
	executor := database.ActionExecutionTransaction(ctx)
	if executor == nil {
		return nil, fmt.Errorf("Action transaction is required for Tenant catalog resolve")
	}
	values := make([]any, 0, len(tenantIDs))
	seen := make(map[string]bool, len(tenantIDs))
	for _, raw := range tenantIDs {
		id, err := principalmodel.NewTenantID(strings.TrimSpace(raw))
		if err != nil || seen[id.String()] {
			return nil, fmt.Errorf("Tenant catalog resolve scope is invalid")
		}
		seen[id.String()] = true
		values = append(values, id.String())
	}
	statement, arguments, err := query.NewSelectBuilder(store.runtime.RuntimeRenderer(), "_tenants").Alias("tenant").
		Projections(
			query.Project(query.QualifiedColumn("tenant", "tenant_id")),
			query.Project(query.QualifiedColumn("tenant", "canonical_code")),
			query.Project(query.QualifiedColumn("tenant", "name")),
		).
		Where(query.And(
			query.InExpression(query.QualifiedColumn("tenant", "tenant_id"), values...),
			query.EqualValue(query.QualifiedColumn("tenant", "status"), "active"),
		)).Build()
	if err != nil {
		return nil, fmt.Errorf("build Tenant catalog resolve query: %w", err)
	}
	rows, err := executor.QueryContext(ctx, statement, arguments...)
	if err != nil {
		return nil, fmt.Errorf("query Tenant catalog resolve: %w", err)
	}
	defer rows.Close()
	result := make(map[string]aggregatecontract.Tenant, len(tenantIDs))
	for rows.Next() {
		var tenant aggregatecontract.Tenant
		if err := rows.Scan(&tenant.ID, &tenant.CanonicalCode, &tenant.DisplayName); err != nil {
			return nil, err
		}
		tenant.ID, tenant.CanonicalCode = strings.TrimSpace(tenant.ID), strings.TrimSpace(tenant.CanonicalCode)
		tenant.DisplayName = strings.TrimSpace(tenant.DisplayName)
		if !seen[tenant.ID] || tenant.CanonicalCode == "" || tenant.DisplayName == "" {
			return nil, fmt.Errorf("invalid installation Tenant catalog row")
		}
		result[tenant.ID] = tenant
	}
	return result, rows.Err()
}

func (store *Store) ResolveUsageTenant(ctx context.Context, scope principalmodel.SystemScope, canonicalCode string, expectedRevision int64) (aggregatecontract.Tenant, error) {
	if store == nil || store.runtime == nil || store.runtime.DB() == nil {
		return aggregatecontract.Tenant{}, fmt.Errorf("Tenant usage catalog is unavailable")
	}
	if !scope.Valid() || scope.Kind != principalmodel.SystemScopeInstallation {
		return aggregatecontract.Tenant{}, fmt.Errorf("installation scope is required")
	}
	canonicalCode = strings.TrimSpace(canonicalCode)
	if canonicalCode == "" || expectedRevision < 1 {
		return aggregatecontract.Tenant{}, fmt.Errorf("Tenant usage scope is invalid")
	}
	executor := database.ActionExecutionTransaction(ctx)
	if executor == nil {
		return aggregatecontract.Tenant{}, fmt.Errorf("Action transaction is required for Tenant usage resolve")
	}
	builder := query.NewSelectBuilder(store.runtime.RuntimeRenderer(), "_tenants").Alias("tenant").
		Projections(tenantUsageProjections()...).
		Where(query.EqualExpressions(query.QualifiedColumn("tenant", "canonical_code"), query.Value(canonicalCode))).Limit(1)
	var err error
	builder, err = store.runtime.RuntimeProfile().ApplyClaimLock(builder, false)
	if err != nil {
		return aggregatecontract.Tenant{}, fmt.Errorf("lock Tenant usage scope: %w", err)
	}
	statement, arguments, err := builder.Build()
	if err != nil {
		return aggregatecontract.Tenant{}, fmt.Errorf("build Tenant usage resolve query: %w", err)
	}
	tenant, err := scanTenantUsage(executor.QueryRowContext(ctx, statement, arguments...))
	if errors.Is(err, sql.ErrNoRows) {
		return aggregatecontract.Tenant{}, aggregatecontract.ErrUsageTenantNotFound
	}
	if err != nil {
		return aggregatecontract.Tenant{}, fmt.Errorf("query Tenant usage scope: %w", err)
	}
	if tenant.Revision != expectedRevision {
		return aggregatecontract.Tenant{}, aggregatecontract.ErrUsageTenantRevisionConflict
	}
	if tenant.Status != "active" {
		return aggregatecontract.Tenant{}, aggregatecontract.ErrUsageTenantInactive
	}
	if err := validateTenantUsage(tenant, canonicalCode); err != nil {
		return aggregatecontract.Tenant{}, err
	}
	return tenant, nil
}

type tenantUsageScanner interface{ Scan(...any) error }

func scanTenantUsage(scanner tenantUsageScanner) (aggregatecontract.Tenant, error) {
	var tenant aggregatecontract.Tenant
	err := scanner.Scan(
		&tenant.ID, &tenant.CanonicalCode, &tenant.DisplayName, &tenant.Status, &tenant.Revision,
	)
	return tenant, err
}

func tenantUsageProjections() []query.Projection {
	result := make([]query.Projection, 0, 5)
	for _, column := range []string{"tenant_id", "canonical_code", "name", "status", "revision"} {
		result = append(result, query.Project(query.QualifiedColumn("tenant", column)))
	}
	return result
}

func validateTenantUsage(tenant aggregatecontract.Tenant, canonicalCode string) error {
	tenant.ID, tenant.CanonicalCode = strings.TrimSpace(tenant.ID), strings.TrimSpace(tenant.CanonicalCode)
	tenant.DisplayName = strings.TrimSpace(tenant.DisplayName)
	if _, err := principalmodel.NewTenantID(tenant.ID); err != nil || tenant.CanonicalCode != canonicalCode || tenant.DisplayName == "" ||
		tenant.Status != "active" || tenant.Revision < 1 {
		return fmt.Errorf("invalid installation Tenant usage catalog row")
	}
	return nil
}

func (store *Store) Aggregate(ctx context.Context, request aggregatecontract.Query) (aggregatecontract.Result, error) {
	if store == nil || store.runtime == nil || store.runtime.DB() == nil {
		return aggregatecontract.Result{}, fmt.Errorf("Tenant aggregate store is unavailable")
	}
	if len(request.Tenants) == 0 || request.MaxSourceRows <= 0 || request.MaxResultRows <= 0 {
		return aggregatecontract.Result{}, fmt.Errorf("Tenant aggregate query is invalid")
	}
	tenantIDs := make([]string, 0, len(request.Tenants))
	codes := make(map[string]string, len(request.Tenants))
	for _, tenant := range request.Tenants {
		id, err := principalmodel.NewTenantID(tenant.ID)
		if err != nil || strings.TrimSpace(tenant.CanonicalCode) == "" {
			return aggregatecontract.Result{}, fmt.Errorf("Tenant aggregate scope is invalid")
		}
		tenantIDs = append(tenantIDs, id.String())
		codes[id.String()] = strings.TrimSpace(tenant.CanonicalCode)
	}
	if request.RecordQuery.AuthorizationDiagnostic != nil {
		return aggregatecontract.Result{}, fmt.Errorf("Tenant aggregate authorization is invalid")
	}
	normalizedFilter, err := recordvalidation.RecordNormalizeFilterExpression(request.Object, request.RecordQuery.FilterExpression)
	if err != nil {
		return aggregatecontract.Result{}, fmt.Errorf("normalize Tenant aggregate filter: %w", err)
	}
	request.RecordQuery.FilterExpression = normalizedFilter
	queryValue := recordpersistence.RecordQueryDatabaseValues(store.runtime.RuntimeProfile(), request.Object, request.RecordQuery)
	if queryValue.ScopeExpression != nil {
		preserved := querypersistence.PreserveScopeRelations(*queryValue.ScopeExpression)
		queryValue.ScopeExpression = &preserved
	}
	predicate, err := querypersistence.BuildTenantSetPredicate(store.runtime, tenantIDs, queryValue)
	if err != nil {
		return aggregatecontract.Result{}, err
	}
	tx, err := store.runtime.DB().BeginTx(ctx, &sql.TxOptions{Isolation: store.runtime.RuntimeProfile().RecordReadIsolation(), ReadOnly: true})
	if err != nil {
		return aggregatecontract.Result{}, fmt.Errorf("begin Tenant aggregate snapshot: %w", err)
	}
	defer tx.Rollback()
	countStatement, countArguments, err := query.NewSelectBuilder(store.runtime.RuntimeRenderer(), request.Object.Key).
		Projections(query.Project(query.CountAll())).Where(predicate).Build()
	if err != nil {
		return aggregatecontract.Result{}, err
	}
	var sourceRows int64
	if err := tx.QueryRowContext(ctx, countStatement, countArguments...).Scan(&sourceRows); err != nil {
		return aggregatecontract.Result{}, fmt.Errorf("count Tenant aggregate source: %w", err)
	}
	if sourceRows > int64(request.MaxSourceRows) {
		return aggregatecontract.Result{}, &aggregatecontract.LimitExceededError{Kind: aggregatecontract.LimitSourceRows, Observed: sourceRows, SourceRowCount: sourceRows}
	}
	projections, groups, orders, outputs, transforms, err := store.aggregateShape(request.Object, request.Dimensions, request.Measures)
	if err != nil {
		return aggregatecontract.Result{}, err
	}
	builder := query.NewSelectBuilder(store.runtime.RuntimeRenderer(), request.Object.Key).
		Projections(projections...).Where(predicate).Limit(request.MaxResultRows + 1)
	if len(groups) > 0 {
		builder.GroupBy(groups...).OrderBy(orders...)
	}
	statement, arguments, err := builder.Build()
	if err != nil {
		return aggregatecontract.Result{}, err
	}
	statement, err = store.applyDimensionTransforms(statement, transforms)
	if err != nil {
		return aggregatecontract.Result{}, err
	}
	rows, err := tx.QueryContext(ctx, statement, arguments...)
	if err != nil {
		return aggregatecontract.Result{}, fmt.Errorf("query Tenant aggregate: %w", err)
	}
	defer rows.Close()
	result := aggregatecontract.Result{Rows: make([]map[string]string, 0, request.MaxResultRows), SourceRowCount: sourceRows}
	for rows.Next() {
		raw := make([]any, len(outputs))
		destinations := make([]any, len(raw))
		for index := range raw {
			destinations[index] = &raw[index]
		}
		if err := rows.Scan(destinations...); err != nil {
			return aggregatecontract.Result{}, err
		}
		if len(result.Rows) == request.MaxResultRows {
			return aggregatecontract.Result{}, &aggregatecontract.LimitExceededError{Kind: aggregatecontract.LimitResultRows, Observed: int64(len(result.Rows) + 1), SourceRowCount: sourceRows}
		}
		row := map[string]string{}
		for index, output := range outputs {
			if raw[index] == nil {
				continue
			}
			value, normalizeErr := store.normalizeResult(output, raw[index], codes)
			if normalizeErr != nil {
				return aggregatecontract.Result{}, normalizeErr
			}
			row[output.key] = value
		}
		result.Rows = append(result.Rows, row)
	}
	if err := rows.Err(); err != nil {
		return aggregatecontract.Result{}, err
	}
	if err := tx.Commit(); err != nil {
		return aggregatecontract.Result{}, err
	}
	return result, nil
}

type aggregateOutput struct {
	key     string
	field   definitionmodel.FieldSchema
	tenant  bool
	decimal bool
}

type aggregateDimensionTransform struct {
	sentinel string
	fragment string
}

func (store *Store) aggregateShape(object definitionmodel.ObjectSchema, dimensions []runtimeext.CrossTenantAggregateDimension, measures []runtimeext.CrossTenantAggregateMeasure) ([]query.Projection, []query.Expression, []query.Order, []aggregateOutput, []aggregateDimensionTransform, error) {
	fields := make(map[string]definitionmodel.FieldSchema, len(object.Fields))
	for _, field := range object.Fields {
		fields[field.Key] = field
	}
	projections := make([]query.Projection, 0, len(dimensions)+len(measures))
	groups := make([]query.Expression, 0, len(dimensions))
	orders := make([]query.Order, 0, len(dimensions))
	outputs := make([]aggregateOutput, 0, len(dimensions)+len(measures))
	transforms := make([]aggregateDimensionTransform, 0, len(dimensions))
	for _, dimension := range dimensions {
		if dimension.Field == runtimeext.CrossTenantDimensionTenant {
			if dimension.Transform != nil {
				return nil, nil, nil, nil, nil, fmt.Errorf("Tenant aggregate dimension cannot be transformed")
			}
			expression := query.Column("tenant_id")
			projections = append(projections, query.ProjectAs(expression, dimension.Key))
			groups = append(groups, expression)
			orders = append(orders, query.AscendingExpression(expression))
			outputs = append(outputs, aggregateOutput{key: dimension.Key, tenant: true})
			continue
		}
		field, ok := fields[dimension.Field]
		if !ok {
			return nil, nil, nil, nil, nil, fmt.Errorf("aggregate dimension field is missing")
		}
		expression, _, err := store.fieldExpression(field)
		if err != nil {
			return nil, nil, nil, nil, nil, err
		}
		if dimension.Transform != nil {
			if !dimension.Transform.Valid() || field.Type != "date" && field.Type != "datetime" {
				return nil, nil, nil, nil, nil, fmt.Errorf("aggregate date bucket requires a date or datetime field")
			}
			dateBucket := dimension.Transform.DateBucket
			fragment, transformErr := store.runtime.RuntimeProfile().ReportDateBucket(store.runtime.RuntimeRenderer().Identifier(field.Key), dateBucket.Grain, dateBucket.TimeZone, field.Type == "date")
			if transformErr != nil {
				return nil, nil, nil, nil, nil, fmt.Errorf("build aggregate date bucket: %w", transformErr)
			}
			sentinel := fmt.Sprintf("__runtime_date_bucket_%d", len(transforms))
			expression = query.Column(sentinel)
			transforms = append(transforms, aggregateDimensionTransform{sentinel: sentinel, fragment: fragment})
		}
		projections = append(projections, query.ProjectAs(expression, dimension.Key))
		groups = append(groups, expression)
		orders = append(orders, query.AscendingExpression(expression))
		outputs = append(outputs, aggregateOutput{key: dimension.Key, field: field, decimal: field.Type == "currency" || field.Type == "percent"})
	}
	for _, measure := range measures {
		expression := query.CountAll()
		output := aggregateOutput{key: measure.Key}
		if measure.Operation != runtimeext.AggregateCount {
			field, ok := fields[measure.Field]
			if !ok {
				return nil, nil, nil, nil, nil, fmt.Errorf("aggregate measure field is missing")
			}
			fieldExpression, exactMinor, fieldErr := store.fieldExpression(field)
			if fieldErr != nil {
				return nil, nil, nil, nil, nil, fieldErr
			}
			switch measure.Operation {
			case runtimeext.AggregateSum:
				if exactMinor {
					expression = query.Func("runtime_decimal_sum_minor", fieldExpression)
				} else {
					expression = query.Sum(fieldExpression)
				}
			case runtimeext.AggregateAvg:
				if exactMinor {
					expression = query.Func("runtime_decimal_avg_minor", fieldExpression)
				} else {
					expression = query.Avg(fieldExpression)
				}
			case runtimeext.AggregateMin:
				expression = query.Min(fieldExpression)
			case runtimeext.AggregateMax:
				expression = query.Max(fieldExpression)
			default:
				return nil, nil, nil, nil, nil, fmt.Errorf("aggregate operation is invalid")
			}
			output.field, output.decimal = field, field.Type == "currency" || field.Type == "percent"
		}
		projections = append(projections, query.ProjectAs(expression, measure.Key))
		outputs = append(outputs, output)
	}
	return projections, groups, orders, outputs, transforms, nil
}

func (store *Store) applyDimensionTransforms(statement string, transforms []aggregateDimensionTransform) (string, error) {
	for _, transform := range transforms {
		identifier := store.runtime.RuntimeRenderer().Identifier(transform.sentinel)
		if strings.Count(statement, identifier) == 0 || strings.TrimSpace(transform.fragment) == "" {
			return "", fmt.Errorf("aggregate date bucket placeholder is missing")
		}
		// domainry-orm has no dialect-profile expression hook. This bounded
		// substitution is therefore the local raw-SQL exception: both the
		// placeholder and fragment are Runtime-created, the column is rendered
		// as an identifier, and grain/timezone were validated static metadata.
		// No Handler invocation value or project SQL enters the statement.
		statement = strings.ReplaceAll(statement, identifier, "("+transform.fragment+")")
	}
	return statement, nil
}

func (store *Store) fieldExpression(field definitionmodel.FieldSchema) (query.Expression, bool, error) {
	expression := query.Expression(query.Column(field.Key))
	if store.runtime.RuntimeProfile().OrderedDecimalTextStorage() && (field.Type == "currency" || field.Type == "percent") {
		config, err := recordmodel.RecordNormalizeDecimalConfig(field.Config)
		if err != nil {
			return nil, false, err
		}
		expression = query.Func("runtime_decimal_minor", expression, query.Value(config.Precision))
		return expression, true, nil
	}
	return expression, false, nil
}

func (store *Store) normalizeResult(output aggregateOutput, raw any, tenantCodes map[string]string) (string, error) {
	if bytes, ok := raw.([]byte); ok {
		raw = string(bytes)
	}
	text := strings.TrimSpace(fmt.Sprint(raw))
	if output.tenant {
		code, ok := tenantCodes[text]
		if !ok {
			return "", fmt.Errorf("aggregate returned a Tenant outside its scope")
		}
		return code, nil
	}
	if output.decimal {
		config, err := recordmodel.RecordNormalizeDecimalConfig(output.field.Config)
		if err != nil {
			return "", err
		}
		if store.runtime.RuntimeProfile().OrderedDecimalTextStorage() {
			minor, ok := new(big.Int).SetString(text, 10)
			if !ok {
				return "", fmt.Errorf("invalid exact aggregate result")
			}
			return decimal.NewFromBigInt(minor, -config.Scale).StringFixed(config.Scale), nil
		}
		return recordmodel.RecordNormalizeDecimal(text, config)
	}
	return text, nil
}
