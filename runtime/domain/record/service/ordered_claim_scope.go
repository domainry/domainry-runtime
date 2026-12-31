package service

import (
	"strings"

	"github.com/domainry/domainry-foundation/apperror"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

// ClaimScope is built from the actual caller, before the planner derives
// update authority for the two assignment fields. Both predicates constrain
// selection in the database, including relation-based scopes.
type ClaimScope struct {
	Object definitionmodel.ObjectSchema
	grant  definitionmodel.OrderedClaim
	base   recordmodel.RecordListQuery
}

func (s *RecordQueryPolicyDomainService) ClaimScope(actor principalmodel.Principal, action definitionmodel.ActionSchema, grant definitionmodel.OrderedClaim) (ClaimScope, error) {
	denied := func() (ClaimScope, error) {
		return ClaimScope{}, recordServiceError(apperror.KindForbidden, "backend.claim.denied", nil)
	}
	resource, verb := definitionmodel.ActionPermissionSubject(action)
	if !grant.Valid() || resource != action.ObjectKey || verb == "" || actor.UserID == "" || actor.TenantID == "" || actor.AccessBundle == nil || !actor.HasPermission(action.Key) {
		return denied()
	}
	object, err := s.ObjectForAction(actor, resource, "read")
	if err != nil || object.AuthorizationParent != nil {
		return denied()
	}
	if _, err = s.ObjectForAction(actor, resource, verb); err != nil {
		return denied()
	}
	for _, key := range grant.Fields() {
		if !readableQueryField(actor, object, key) {
			return denied()
		}
	}
	query := recordmodel.RecordListQuery{Pagination: recordmodel.CursorPage("", 1, false), RootObjectKey: object.Key, Filters: map[string]any{}, AuthorizationMode: recordmodel.RecordQueryAuthorizationUnrestricted}
	for _, op := range []string{"read", verb} {
		expr, err := s.MutationScopeExpression(actor, object, op)
		if err != nil {
			return denied()
		}
		if expr == nil {
			continue
		}
		query.AuthorizationMode = recordmodel.RecordQueryAuthorizationPredicate
		if query.ScopeExpression != nil {
			expr = &recordmodel.RecordScopeExpression{Operator: "and", Children: []recordmodel.RecordScopeExpression{*query.ScopeExpression, *expr}}
		}
		query.ScopeExpression = expr
	}
	if grant.QueueField != "" {
		query.Filters[grant.QueueField] = grant.QueueValue
	}
	return ClaimScope{Object: object, base: query, grant: grant}, nil
}

func (s ClaimScope) First() (recordmodel.RecordListQuery, error) {
	c := s.grant
	q, err := orderedClaimQuery(s.base, c.StatusField, c.EligibleStatuses, c.PriorityField, c.SequenceField)
	q.LockIntent = recordmodel.RecordQueryLockForUpdate
	return q, err
}

// A completed assignment is no longer eligible. Replaying its receipt
// requires live access to that exact row without selecting a new candidate.
func (s ClaimScope) Receipt(id string) (recordmodel.RecordListQuery, error) {
	if strings.TrimSpace(id) == "" {
		return recordmodel.RecordListQuery{}, recordServiceError(apperror.KindForbidden, "backend.claim.denied", nil)
	}
	q := s.base
	q.Filters = map[string]any{"record_id__in": []any{id}}
	if s.grant.QueueField != "" {
		q.Filters[s.grant.QueueField] = s.grant.QueueValue
	}
	q.Sort = []recordmodel.RecordSortRule{{Field: recordmodel.IDField, Direction: "asc"}}
	return q, nil
}
