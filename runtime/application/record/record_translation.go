package record

import (
	"context"

	"github.com/domainry/domainry-foundation/apperror"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordservice "github.com/domainry/domainry-runtime/runtime/domain/record/service"
	recordvalidation "github.com/domainry/domainry-runtime/runtime/domain/record/validation"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
)

func validatedTranslations(object definitionmodel.ObjectSchema, input recordmodel.RecordTranslations) ([]recordmodel.RecordLocalizedValueMutation, error) {
	values, err := recordvalidation.RecordNormalizeTranslations(object, input)
	if err != nil {
		return nil, apperror.New(apperror.KindBadRequest, "backend.record.localized_values_invalid", err, nil)
	}
	return values, nil
}

// A translation changes the presentation of the same business field. A
// translator must be able to write it on the actual record. Original values
// govern authorization on update, even when the request also changes status.
func checkTranslationAccess(ctx context.Context, policy *recordservice.RecordContextualFieldPolicyDomainService, principal principalmodel.Principal, object definitionmodel.ObjectSchema, change recordmodel.PolicyChange) error {
	if len(change.TranslationFields) == 0 {
		return nil
	}
	if policy == nil {
		return apperror.New(apperror.KindInternal, "backend.record.translation_policy_unavailable", nil, nil)
	}
	target := change.Candidate
	if change.Before != nil {
		target.Data = change.Before
	}
	for key := range change.TranslationFields {
		decision, err := policy.Decide(ctx, principal, object, target, key, "update")
		if err != nil {
			return err
		}
		if decision.Effect != "allow" {
			return apperror.New(apperror.KindForbidden, "backend.validation.field_not_writable", nil, map[string]string{"field": key})
		}
	}
	return nil
}

func (s *RecordApplicationService) PlanLocalizedCreate(ctx context.Context, objectKey string, data map[string]any, translations recordmodel.RecordTranslations, principal principalmodel.Principal) (transactionmodel.MutationPlan, recordmodel.Record, error) {
	if err := s.validateProfileBindingMutation(ctx, objectKey, "", data, true); err != nil {
		return transactionmodel.MutationPlan{}, recordmodel.Record{}, err
	}
	return s.create.planCreateMutation(ctx, objectKey, data, "", translations, principal)
}

func (s *RecordApplicationService) PlanLocalizedUpdate(ctx context.Context, objectKey, recordID string, data map[string]any, translations recordmodel.RecordTranslations, principal principalmodel.Principal) (transactionmodel.MutationPlan, recordmodel.Record, error) {
	if err := s.validateProfileBindingMutation(ctx, objectKey, recordID, data, false); err != nil {
		return transactionmodel.MutationPlan{}, recordmodel.Record{}, err
	}
	return s.update.planUpdateMutation(ctx, objectKey, recordID, data, translations, principal)
}
