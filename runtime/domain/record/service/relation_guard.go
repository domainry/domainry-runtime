package service

import (
	"context"

	"github.com/domainry/domainry-foundation/apperror"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordpolicy "github.com/domainry/domainry-runtime/runtime/domain/record/policy"
)

func relationUnavailable() error {
	return recordServiceError(apperror.KindBadRequest, recordmodel.RelatedUnavailableCode, nil)
}

// A staged write or an Action's own read effect is not permission to probe
// another record. Use the caller's read scope and authorize every operand
// before evaluating any guard, including on unchanged references.
func (s *RecordRelationValidator) checkGuards(ctx context.Context, guards []*definitionmodel.RelationGuard, child, parent definitionmodel.ObjectSchema, row recordmodel.Record, data map[string]any, actor principalmodel.Principal) error {
	if s.accessAction == nil || !actor.HasPermission(recordpolicy.RecordReadAuthorizationObjectKey(parent)+".read") || row.UpdatedAt == "" {
		return relationUnavailable()
	}
	allowed, err := s.accessAction(ctx, actor, parent, row, "read")
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return relationUnavailable()
	}
	if !allowed {
		return relationUnavailable()
	}
	for _, g := range guards {
		for _, key := range []string{g.RelationField, g.StatusField, g.Value.Key} {
			if key != "" && !readableQueryField(actor, child, key) {
				return relationUnavailable()
			}
		}
		if g.Parent != parent.Key || !readableQueryField(actor, parent, g.Target.Key) {
			return relationUnavailable()
		}
	}
	for _, g := range guards {
		if !g.Includes(data) {
			continue
		}
		if !recordmodel.RelatedValueAllowed(*g, data[g.Value.Key], row.Data[g.Target.Key]) {
			return recordServiceError(apperror.KindConflict, recordmodel.RelatedConflictCode, nil)
		}
	}
	return nil
}
