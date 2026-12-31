package service

import (
	"context"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordpolicy "github.com/domainry/domainry-runtime/runtime/domain/record/policy"
	recordrepository "github.com/domainry/domainry-runtime/runtime/domain/record/repository"
	recordvalidation "github.com/domainry/domainry-runtime/runtime/domain/record/validation"
)

type RecordValidationDependencies struct {
	Dictionaries       recordvalidation.DictionaryReader
	CanAccessAction    recordvalidation.RecordActionAccess
	ProjectPolicies    []definitionmodel.RecordPolicySet
	Repository         recordrepository.RecordRepository
	Object             func(context.Context, string) (definitionmodel.ObjectSchema, bool)
	CanAccess          func(principalmodel.Principal, definitionmodel.ObjectSchema, recordmodel.Record) bool
	CanAccessPersisted func(context.Context, principalmodel.Principal, definitionmodel.ObjectSchema, recordmodel.Record) (bool, error)
	Identity           identitysdk.Projection
}

// RecordValidationDomainService validates record mutations.
type RecordValidationDomainService struct {
	dictionaries    recordvalidation.DictionaryReader
	accessAction    recordvalidation.RecordActionAccess
	projectPolicies recordvalidation.ProjectPolicyCatalog
	uniqueness      *RecordUniquenessValidator
	relations       *RecordRelationValidator
	relatedPolicies *RecordRelatedPolicyValidator
}

func NewRecordValidationDomainService(dependencies RecordValidationDependencies) *RecordValidationDomainService {
	return &RecordValidationDomainService{
		dictionaries:    dependencies.Dictionaries,
		accessAction:    dependencies.CanAccessAction,
		projectPolicies: recordvalidation.NewProjectPolicyCatalog(dependencies.ProjectPolicies),
		uniqueness:      NewRecordUniquenessValidator(dependencies.Repository),
		relations: NewRecordRelationValidator(RecordRelationValidationDependencies{
			CanAccessAction: dependencies.CanAccessAction,
			Repository:      dependencies.Repository, Object: dependencies.Object,
			CanAccessRecord: dependencies.CanAccess, CanAccessPersistedRecord: dependencies.CanAccessPersisted, Identity: dependencies.Identity,
		}),
		relatedPolicies: NewRecordRelatedPolicyValidator(RecordRelatedPolicyDependencies{
			Repository: dependencies.Repository, Object: dependencies.Object,
			CanAccess: dependencies.CanAccess,
		}),
	}
}

func (s *RecordValidationDomainService) PlanRelations(ctx context.Context, object definitionmodel.ObjectSchema, data map[string]any, principal principalmodel.Principal) ([]recordmodel.RelatedTargetVersion, error) {
	return s.relations.Plan(ctx, object, data, principal)
}

func (s *RecordValidationDomainService) ValidateRelations(ctx context.Context, object definitionmodel.ObjectSchema, data map[string]any, principal principalmodel.Principal) error {
	return s.relations.Validate(ctx, object, data, principal)
}

func (s *RecordValidationDomainService) PrepareInput(objectKey string, fields map[string]any, creating bool) error {
	return s.projectPolicies.PrepareInput(objectKey, fields, creating)
}

func (s *RecordValidationDomainService) PrepareImport(objectKey string, fields map[string]any, raw map[string]string) error {
	return s.projectPolicies.PrepareImport(objectKey, fields, raw)
}

// ValidateImportCandidate checks the same local create rules used by the
// writer. Preview must not execute automation or produce side effects.
func (s *RecordValidationDomainService) ValidateImportCandidate(ctx context.Context, object definitionmodel.ObjectSchema, candidate recordmodel.Record, actor principalmodel.Principal) error {
	return s.validateProjectChange(ctx, object, recordmodel.PolicyChange{Candidate: candidate, Operation: "create"}, actor)
}

func (s *RecordValidationDomainService) validateProjectChange(ctx context.Context, object definitionmodel.ObjectSchema, change recordmodel.PolicyChange, principal principalmodel.Principal) error {
	if err := recordvalidation.ValidateDictionaryChanges(ctx, s, object, change.Before, change.Candidate.Data); err != nil {
		return err
	}
	if err := recordpolicy.RecordValidateLifecycleStatus(object, change); err != nil {
		return err
	}
	if err := s.projectPolicies.ValidateThresholds(ctx, object, change, principal, s.accessAction); err != nil {
		return err
	}
	return s.projectPolicies.ValidateChange(object, change, principal)
}

func (s *RecordValidationDomainService) ValidateDomainPolicies(ctx context.Context, object definitionmodel.ObjectSchema, change recordmodel.PolicyChange, principal principalmodel.Principal) error {
	if err := s.validateProjectChange(ctx, object, change, principal); err != nil {
		return err
	}
	before, next, operation := change.Before, change.Candidate.Data, change.Operation
	if operation == "update" {
		if retained := s.projectPolicies.RetainedRelations(object.Key, before, next); len(retained) > 0 {
			// Guarded references were already checked against the complete candidate.
			for field := range retained {
				if len(recordmodel.RelationGuards(object, field)) != 0 {
					delete(retained, field)
				}
			}
			if err := s.relations.Validate(ctx, object, retained, principal); err != nil {
				// A retained reference may be hidden from the caller. Do not expose
				// its identifier or existence through a write to an unrelated field.
				switch apperror.CodeOf(err) {
				case "backend.record.outside_scope", "backend.relation.record_missing":
					return recordServiceError(apperror.KindForbidden, "backend.record.outside_scope", nil)
				default:
					return err
				}
			}
		}
	}
	return s.relatedPolicies.ValidateDomainPolicies(ctx, object, before, next, change.Candidate.RecordID, operation, principal, nil)
}

func (s *RecordValidationDomainService) ValidateDuplicateIdentity(ctx context.Context, tenantID string, object definitionmodel.ObjectSchema, currentID string, data map[string]any) error {
	return s.uniqueness.ValidateDuplicateIdentity(ctx, tenantID, object, currentID, data)
}

func (s *RecordValidationDomainService) ValidateUnique(ctx context.Context, tenantID, objectKey string, object definitionmodel.ObjectSchema, currentID string, data map[string]any) error {
	return s.uniqueness.ValidateUnique(ctx, tenantID, objectKey, object, currentID, data)
}

func (s *RecordValidationDomainService) ValidateStateMachinePolicies(object definitionmodel.ObjectSchema, before, next map[string]any, principal principalmodel.Principal) error {
	return recordvalidation.RecordValidateStateMachinePolicies(object, before, next, principal)
}
