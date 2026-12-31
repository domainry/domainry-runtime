package record

import (
	"context"

	"github.com/domainry/domainry-foundation/apperror"
	recordmutation "github.com/domainry/domainry-runtime/runtime/application/recordmutation"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordservice "github.com/domainry/domainry-runtime/runtime/domain/record/service"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
)

// The unrestricted scan can only identify candidates. Re-load each child
// under the actor's update scope. A parent Action grants no implicit access.
func (s *RecordUpdateApplicationService) planRelationClear(ctx context.Context, clear recordservice.RecordRelationClear, principal principalmodel.Principal) (transactionmodel.MutationPlan, recordmodel.Record, error) {
	var noPlan transactionmodel.MutationPlan
	var noRow recordmodel.Record
	if err := recordAuthorizeCommand(principal); err != nil {
		return noPlan, noRow, err
	}
	key, id := clear.ObjectKey, clear.RecordID
	if inv, ok := recordmutation.MutationInvocationFromContext(ctx); ok && inv.Source == transactionmodel.MutationSourceAction && !inv.RelationUpdateGrants[key] {
		return noPlan, noRow, recordUpdateError(apperror.KindForbidden, "backend.action.effect_authority_denied", nil, "object", key)
	}
	object, err := s.dependencies.ObjectForAction(principal, key, "update")
	if err != nil {
		return noPlan, noRow, err
	}
	if _, changed := recordservice.RecordPlannedRelations(ctx)[key][id]; changed {
		return noPlan, noRow, recordUpdateError(apperror.KindConflict, "backend.relation.reference_changed", nil)
	}
	input := transactionmodel.ConditionalUpdateInput{Patch: make(map[string]any, len(clear.Fields))}
	for _, field := range clear.Fields {
		input.Patch[field] = nil
		input.Predicates = append(input.Predicates, transactionmodel.MutationPredicate{Field: field, Operator: "eq", Value: clear.TargetID, ErrorCode: "backend.relation.reference_changed"})
	}
	plan, row, err := s.planAuthorizedConditionalUpdate(ctx, object, id, input, principal, principal)
	if err != nil {
		return noPlan, noRow, err
	}
	for _, field := range clear.Fields {
		if row.Data[field] != nil {
			return noPlan, noRow, recordUpdateError(apperror.KindConflict, "backend.relation.reference_changed", nil)
		}
	}
	return plan, row, nil
}
