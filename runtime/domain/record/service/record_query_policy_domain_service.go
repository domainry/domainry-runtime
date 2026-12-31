package service

import (
	"context"
	"errors"
	"strings"

	"github.com/domainry/domainry-foundation/apperror"
	collectionplatform "github.com/domainry/domainry-foundation/collection"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordpolicy "github.com/domainry/domainry-runtime/runtime/domain/record/policy"
	recordvalidation "github.com/domainry/domainry-runtime/runtime/domain/record/validation"
)

type RecordQueryPolicyDependencies struct {
	Objects               func() []definitionmodel.ObjectSchema
	ReportObjects         func() map[string]struct{}
	CandidateScopeMatches func(context.Context, string, recordmodel.Record, recordmodel.RecordScopeExpression) (bool, error)
}

// RecordQueryPolicyDomainService applies record query policy.
type RecordQueryPolicyDomainService struct {
	dependencies RecordQueryPolicyDependencies
}

func NewRecordQueryPolicyDomainService(dependencies RecordQueryPolicyDependencies) *RecordQueryPolicyDomainService {
	return &RecordQueryPolicyDomainService{dependencies: dependencies}
}

func (s *RecordQueryPolicyDomainService) ObjectForAction(principal principalmodel.Principal, objectKey, action string) (definitionmodel.ObjectSchema, error) {
	objectKey = strings.TrimSpace(objectKey)
	object, ok := queryPolicyObjectMap(s.objects())[objectKey]
	if !ok {
		return definitionmodel.ObjectSchema{}, queryPolicyError(apperror.KindNotFound, "backend.object.not_found")
	}
	if !principal.Known {
		return definitionmodel.ObjectSchema{}, queryPolicyError(apperror.KindForbidden, "backend.role.unknown")
	}
	if object.LedgerPolicy != nil {
		return definitionmodel.ObjectSchema{}, queryPolicyError(apperror.KindForbidden, "backend.ledger.action_required")
	}
	permissionObjectKey := objectKey
	if object.AuthorizationParent != nil && normalizeSDKScopeAction(action) == "read" {
		permissionObjectKey = recordpolicy.RecordReadAuthorizationObjectKey(object)
	}
	if allowed, handled := recordpolicy.RecordSDKAllowsObjectAction(principal, permissionObjectKey, action); handled {
		if !allowed {
			return definitionmodel.ObjectSchema{}, queryPolicyError(apperror.KindForbidden, "backend.permission.denied")
		}
		return object, nil
	}
	if !principal.SystemScope.Valid() || !principal.Allows(permissionObjectKey, action) {
		return definitionmodel.ObjectSchema{}, queryPolicyError(apperror.KindForbidden, "backend.permission.denied")
	}
	return object, nil
}

func (s *RecordQueryPolicyDomainService) EnsureReportSnapshotAccess(object definitionmodel.ObjectSchema, action string, principal principalmodel.Principal) error {
	if !s.isReportSnapshotObject(object) {
		return nil
	}
	if !principal.Known {
		return queryPolicyError(apperror.KindForbidden, "backend.role.unknown")
	}
	if allowed, handled := recordpolicy.RecordSDKAllowsObjectAction(principal, object.Key, action); handled {
		if !allowed {
			return queryPolicyError(apperror.KindForbidden, "backend.report.permission_denied")
		}
		return nil
	}
	if !principal.SystemScope.Valid() || !principal.Allows(object.Key, action) {
		return queryPolicyError(apperror.KindForbidden, "backend.report.permission_denied")
	}
	return nil
}

func (s *RecordQueryPolicyDomainService) NormalizeListQuery(object definitionmodel.ObjectSchema, query recordmodel.RecordListQuery, principal principalmodel.Principal) recordmodel.RecordListQuery {
	return s.NormalizeListQueryForAction(object, query, principal, "read")
}

// NormalizeListQueryForAction compiles the exact permission's data predicate
// into the repository query. An unrestricted (all) policy deliberately emits
// no extra data-scope predicate; the persistence layer still owns tenant
// isolation.
func (s *RecordQueryPolicyDomainService) NormalizeListQueryForAction(object definitionmodel.ObjectSchema, query recordmodel.RecordListQuery, principal principalmodel.Principal, action string) recordmodel.RecordListQuery {
	query = recordvalidation.RecordNormalizeListQuery(object, query)
	query.CursorSubject = strings.Join([]string{principal.TenantID, principal.UserID, principal.RoleKey, principal.EffectiveAuthorizationRevision()}, "\x00")
	action = normalizeSDKScopeAction(action)
	if expression, err, handled := RecordCompileSDKDataScopeExpression(object, s.objects(), principal, action); handled {
		if err != nil {
			query.AuthorizationMode = recordmodel.RecordQueryAuthorizationPredicate
			query.RootObjectKey = object.Key
			query.ScopeExpression = expression
			query.AuthorizationDiagnostic = &recordmodel.RecordAuthorizationDiagnostic{Code: "backend.policy.expression_invalid", ObjectKey: object.Key, Mode: query.AuthorizationMode, Detail: err.Error()}
			return query
		}
		if expression == nil {
			query.AuthorizationMode = recordmodel.RecordQueryAuthorizationUnrestricted
			query.RootObjectKey = ""
			query.ScopeExpression = nil
			return query
		}
		query.AuthorizationMode = recordmodel.RecordQueryAuthorizationPredicate
		query.RootObjectKey = object.Key
		query.ScopeExpression = expression
		return query
	}
	permissionObjectKey := object.Key
	if action == "read" {
		permissionObjectKey = recordpolicy.RecordReadAuthorizationObjectKey(object)
	}
	if principal.SystemScope.Valid() && principal.Allows(permissionObjectKey, action) {
		query.AuthorizationMode = recordmodel.RecordQueryAuthorizationUnrestricted
		query.ScopeExpression = nil
		return query
	}
	query.AuthorizationMode = recordmodel.RecordQueryAuthorizationDeny
	query.RootObjectKey = object.Key
	query.ScopeExpression = nil
	return query
}

func (s *RecordQueryPolicyDomainService) CanAccessRecord(principal principalmodel.Principal, object definitionmodel.ObjectSchema, record recordmodel.Record) bool {
	return recordpolicy.RecordCanAccess(principal, object, record)
}

func (s *RecordQueryPolicyDomainService) CanWriteRecordScope(principal principalmodel.Principal, object definitionmodel.ObjectSchema, data map[string]any) bool {
	return s.CanWriteRecordActionScope(principal, object, data, "update")
}

func (s *RecordQueryPolicyDomainService) CanWriteRecordActionScope(principal principalmodel.Principal, object definitionmodel.ObjectSchema, data map[string]any, action string) bool {
	if principal.AccessBundle != nil {
		return recordpolicy.RecordCanWriteActionScope(principal, object, data, normalizeSDKScopeAction(action))
	}
	return principal.SystemScope.Valid() && principal.Allows(object.Key, normalizeSDKScopeAction(action))
}

// CanWriteCandidateScope evaluates compiled relation predicates against the
// candidate plus persisted related records. Create authorization cannot query
// the root record because it has not been inserted yet.
func (s *RecordQueryPolicyDomainService) CanWriteCandidateScope(ctx context.Context, principal principalmodel.Principal, object definitionmodel.ObjectSchema, candidate recordmodel.Record) (bool, error) {
	return s.CanAccessPersistedRecordScope(ctx, principal, object, candidate, true)
}

// CanAccessRecordAction preserves the exact SDK action through record-scope
// evaluation. Explicit Runtime system principals are authorized only by their
// process-owned capabilities.
func (s *RecordQueryPolicyDomainService) CanAccessRecordAction(ctx context.Context, principal principalmodel.Principal, object definitionmodel.ObjectSchema, record recordmodel.Record, action string) (bool, error) {
	if principal.AccessBundle != nil {
		return s.canAccessSDKRecordScope(ctx, principal, object, record, normalizeSDKScopeAction(action))
	}
	action = normalizeSDKScopeAction(action)
	permissionObjectKey := object.Key
	if action == "read" {
		permissionObjectKey = recordpolicy.RecordReadAuthorizationObjectKey(object)
	}
	return principal.SystemScope.Valid() && principal.Allows(permissionObjectKey, action), nil
}

// MutationScopeExpression compiles the exact Action's Identity predicate for
// both the authoritative target lookup and the final SQL mutation. Relation
// paths stay as correlated EXISTS predicates so authorization is re-evaluated
// by the same statement that changes the row.
func (s *RecordQueryPolicyDomainService) MutationScopeExpression(principal principalmodel.Principal, object definitionmodel.ObjectSchema, action string) (*recordmodel.RecordScopeExpression, error) {
	expression, err, handled := RecordCompileSDKMutationScopeExpression(object, s.objects(), principal, normalizeSDKScopeAction(action))
	if handled {
		if err != nil {
			return nil, recordAuthorizationEvaluationError(err)
		}
		return expression, nil
	}
	if principal.SystemScope.Valid() && principal.Allows(object.Key, normalizeSDKScopeAction(action)) {
		return nil, nil
	}
	return nil, &apperror.AppError{Kind: apperror.KindForbidden, Code: "backend.permission.denied"}
}

// CanAccessPersistedRecordScope evaluates direct and relation-path data scope
// against the current Action transaction. The in-memory policy is insufficient
// for a relation path because the root record contains only the related ID.
func (s *RecordQueryPolicyDomainService) CanAccessPersistedRecordScope(ctx context.Context, principal principalmodel.Principal, object definitionmodel.ObjectSchema, record recordmodel.Record, write bool) (bool, error) {
	if principal.AccessBundle != nil {
		action := "read"
		if write {
			action = "update"
		}
		return s.canAccessSDKRecordScope(ctx, principal, object, record, action)
	}
	action := "read"
	if write {
		action = "update"
	}
	permissionObjectKey := object.Key
	if !write {
		permissionObjectKey = recordpolicy.RecordReadAuthorizationObjectKey(object)
	}
	return principal.SystemScope.Valid() && principal.Allows(permissionObjectKey, action), nil
}

func (s *RecordQueryPolicyDomainService) canAccessSDKRecordScope(ctx context.Context, principal principalmodel.Principal, object definitionmodel.ObjectSchema, record recordmodel.Record, action string) (bool, error) {
	expression, err, handled := RecordCompileSDKDataScopeExpression(object, s.objects(), principal, action)
	if !handled {
		return false, nil
	}
	if err != nil {
		return false, recordAuthorizationEvaluationError(err)
	}
	if expression == nil {
		return true, nil
	}
	if !sdkScopeExpressionHasRelation(*expression) {
		return directSDKScopeExpressionMatches(*expression, record), nil
	}
	if s.dependencies.CandidateScopeMatches == nil {
		return false, &apperror.AppError{Kind: apperror.KindInternal, Code: "backend.policy.candidate_scope_evaluator_unavailable"}
	}
	return s.dependencies.CandidateScopeMatches(ctx, principal.TenantID, record, *expression)
}

func recordAuthorizationEvaluationError(err error) error {
	var identityErr *identitysdk.Error
	if errors.As(err, &identityErr) && identityErr.Code == "identity.access_bundle_expired" {
		return &apperror.AppError{Kind: apperror.KindForbidden, Code: "auth.session_expired", Err: err}
	}
	return &apperror.AppError{Kind: apperror.KindForbidden, Code: "backend.policy.expression_invalid", Err: err}
}

func (s *RecordQueryPolicyDomainService) isReportSnapshotObject(object definitionmodel.ObjectSchema) bool {
	if s.dependencies.ReportObjects == nil {
		return false
	}
	_, ok := s.dependencies.ReportObjects()[strings.TrimSpace(object.Key)]
	return ok
}

func queryPolicyObjectMap(objects []definitionmodel.ObjectSchema) map[string]definitionmodel.ObjectSchema {
	return collectionplatform.IndexBy(objects, func(object definitionmodel.ObjectSchema) string { return object.Key })
}

func queryPolicyError(kind apperror.ErrorKind, code string) error {
	return &apperror.AppError{Kind: kind, Code: code}
}

func (s *RecordQueryPolicyDomainService) objects() []definitionmodel.ObjectSchema {
	if s.dependencies.Objects == nil {
		return nil
	}
	return s.dependencies.Objects()
}
