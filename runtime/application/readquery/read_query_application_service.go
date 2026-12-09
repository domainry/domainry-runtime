package readquery

import (
	"context"
	"errors"
	"strings"

	"github.com/domainry/domainry-foundation/apperror"
	queryobjectsql "github.com/domainry/domainry-query-sdk/query/objectsql"
	recordapplication "github.com/domainry/domainry-runtime/runtime/application/record"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	objectquerycontract "github.com/domainry/domainry-runtime/runtime/domain/objectquery/contract"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	readquerymodel "github.com/domainry/domainry-runtime/runtime/domain/readquery/model"
	readqueryservice "github.com/domainry/domainry-runtime/runtime/domain/readquery/service"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordpolicy "github.com/domainry/domainry-runtime/runtime/domain/record/policy"
)

type ApplicationService struct {
	catalog  *readqueryservice.Catalog
	executor objectquerycontract.Executor
	records  *recordapplication.RecordApplicationService
}

func NewApplicationService(catalog *readqueryservice.Catalog, executor objectquerycontract.Executor, records *recordapplication.RecordApplicationService) *ApplicationService {
	return &ApplicationService{catalog: catalog, executor: executor, records: records}
}

func (s *ApplicationService) Execute(ctx context.Context, key string, request readquerymodel.Request, principal principalmodel.Principal) (readquerymodel.Result, error) {
	if s == nil || s.catalog == nil || s.executor == nil || s.records == nil {
		return readquerymodel.Result{}, &apperror.AppError{Kind: apperror.KindInternal, Code: "backend.read_query.unavailable"}
	}
	definition, found := s.catalog.Definition(key)
	if !found {
		return readquerymodel.Result{}, &apperror.AppError{Kind: apperror.KindNotFound, Code: "backend.read_query.not_found", Params: map[string]string{"query_key": strings.TrimSpace(key)}}
	}
	if err := request.Pagination.Validate(); err != nil || request.Pagination.PageSize() > 200 {
		return readquerymodel.Result{}, &apperror.AppError{Kind: apperror.KindBadRequest, Code: "backend.read_query.pagination_invalid", Err: err}
	}
	for parameter := range request.Parameters {
		if strings.HasPrefix(strings.TrimSpace(parameter), "__") {
			return readquerymodel.Result{}, &apperror.AppError{Kind: apperror.KindBadRequest, Code: "backend.read_query.parameter_reserved", Params: map[string]string{"parameter": parameter}}
		}
	}
	parameters, err := queryobjectsql.NormalizeDeclaredParameters(definition.Plan.Parameters, request.Parameters)
	if err != nil {
		return readquerymodel.Result{}, err
	}
	reserved := map[string]string{
		"__subject_user_id": principal.UserID, "__subject_role_key": principal.RoleKey, "__subject_organization_id": principal.OrgID,
	}
	for key, value := range reserved {
		if _, declared := definition.Plan.Parameters[key]; declared {
			parameters[key] = strings.TrimSpace(value)
		}
	}
	queries := make(map[string]recordmodel.RecordListQuery, len(definition.Plan.Sources))
	authorizedObjects := make(map[string]definitionmodel.ObjectSchema, len(definition.Plan.Sources))
	for _, source := range definition.Plan.Sources {
		object := definition.Objects[source.Alias]
		authorized, authorizeErr := s.records.ObjectForAction(principal, object.Key, "read")
		if authorizeErr != nil {
			return readquerymodel.Result{}, authorizeErr
		}
		for _, field := range source.Fields {
			if authorizeErr = authorizeReadQueryField(principal, authorized, field); authorizeErr != nil {
				return readquerymodel.Result{}, authorizeErr
			}
		}
		query := recordmodel.RecordListQuery{Pagination: recordmodel.OffsetPage(1, 1), SelectFields: append([]string(nil), source.Fields...)}
		queries[source.Alias] = s.records.NormalizeListQuery(authorized, query, principal)
		authorizedObjects[source.Alias] = authorized
	}
	executed, err := s.executor.ExecuteObjectQuery(ctx, objectquerycontract.ExecutionRequest{
		TenantID: principal.TenantID, PaginationOwnsLimit: !definition.Plan.ExplicitLimit,
		Plan: definition.Plan, Objects: authorizedObjects, Queries: queries,
		Parameters: parameters, Timeout: definition.Timeout, Pagination: request.Pagination,
	})
	if err != nil {
		if errors.Is(err, objectquerycontract.ErrInvalidCursor) {
			return readquerymodel.Result{}, &apperror.AppError{Kind: apperror.KindBadRequest, Code: "backend.read_query.cursor_invalid", Err: err}
		}
		return readquerymodel.Result{}, &apperror.AppError{Kind: apperror.KindInternal, Code: "backend.read_query.execution_failed", Err: err}
	}
	rows := make([]map[string]any, len(executed.Rows))
	for index, row := range executed.Rows {
		rows[index] = map[string]any(row)
	}
	return readquerymodel.Result{Rows: rows, PageInfo: executed.PageInfo}, nil
}

func authorizeReadQueryField(principal principalmodel.Principal, object definitionmodel.ObjectSchema, fieldKey string) error {
	fieldKey = strings.TrimSpace(fieldKey)
	canRead := fieldKey == "id" || fieldKey == "record_id" || fieldKey == "created_at" || fieldKey == "updated_at" || fieldKey == "tenant_id"
	if !canRead {
		for _, field := range object.Fields {
			if field.Key == fieldKey && strings.TrimSpace(field.DisabledAt) == "" {
				canRead = recordpolicy.RecordCanReadObjectFieldForPrincipal(principal, object, field)
				break
			}
		}
	}
	return authorizeReadQueryObjectField(
		principal, object.Key, fieldKey, canRead,
		recordpolicy.RecordFieldReadMaskedForPrincipal(principal, object.Key, fieldKey),
		recordpolicy.RecordFieldRequiresPolicyEvaluation(principal, object.Key, fieldKey, "read"),
	)
}

func authorizeReadQueryObjectField(principal principalmodel.Principal, objectKey, fieldKey string, canRead, masked, contextual bool) error {
	if !canRead {
		return &apperror.AppError{Kind: apperror.KindForbidden, Code: "backend.read_query.field_denied", Params: map[string]string{"object_key": objectKey, "field_key": fieldKey}}
	}
	if masked {
		return &apperror.AppError{Kind: apperror.KindForbidden, Code: "backend.read_query.field_masked", Params: map[string]string{"object_key": objectKey, "field_key": fieldKey}}
	}
	if contextual {
		return &apperror.AppError{Kind: apperror.KindForbidden, Code: "backend.read_query.field_contextual", Params: map[string]string{"object_key": objectKey, "field_key": fieldKey}}
	}
	return nil
}
