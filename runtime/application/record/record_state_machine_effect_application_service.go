package record

import (
	"context"
	"strings"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordvalidation "github.com/domainry/domainry-runtime/runtime/domain/record/validation"
)

// RecordStateMachineEffectDependencies contains only the pure self-patch
// reducer. Cross-object writes, Workflow dispatch and Audit are Business Action
// responsibilities and are intentionally absent from this contract.
type RecordStateMachineEffectDependencies struct {
	ApplySelfPatch func(map[string]any, recordmodel.Record, principalmodel.Principal) bool
}

// RecordStateMachineEffectApplicationService lowers declarative transition
// self-effects into the candidate Record before the canonical MutationPlan is
// produced. It performs no I/O and owns no commit boundary.
type RecordStateMachineEffectApplicationService struct {
	dependencies RecordStateMachineEffectDependencies
}

func NewRecordStateMachineEffectApplicationService(dependencies RecordStateMachineEffectDependencies) *RecordStateMachineEffectApplicationService {
	return &RecordStateMachineEffectApplicationService{dependencies: dependencies}
}

func (s *RecordStateMachineEffectApplicationService) ApplySelfEffects(ctx context.Context, object definitionmodel.ObjectSchema, change recordmodel.PolicyChange, principal principalmodel.Principal) (bool, error) {
	before, next := change.Before, change.Candidate.Data
	if before == nil || s.dependencies.ApplySelfPatch == nil {
		return false, nil
	}
	// Resolve all transitions against the same candidate before applying any patch.
	var transitions []map[string]any
	for _, validation := range object.Validations {
		if strings.TrimSpace(validation.Type) != "state_machine" || !recordvalidation.RecordValidationBlocks(validation) {
			continue
		}
		fieldKey := recordvalidation.RecordStateField(validation)
		if fieldKey == "" {
			continue
		}
		from := stateMachineEffectString(before[fieldKey])
		to := stateMachineEffectString(next[fieldKey])
		if from == "" || to == "" || from == to {
			continue
		}
		transition, allowed := recordvalidation.RecordStateMachineTransition(validation, from, to)
		if !allowed {
			continue
		}
		if err := recordvalidation.RecordValidateSelfPatchReferences(object, transition); err != nil {
			return false, err
		}
		transitions = append(transitions, transition)
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	changed := false
	for _, transition := range transitions {
		if s.dependencies.ApplySelfPatch(transition, change.Candidate, principal) {
			changed = true
		}
	}
	return changed, nil
}

func stateMachineEffectString(value any) string {
	if value == nil {
		return ""
	}
	text, _ := value.(string)
	return strings.TrimSpace(text)
}
