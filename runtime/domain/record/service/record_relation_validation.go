package service

import (
	identitysdk "github.com/domainry/domainry-identity-sdk"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordrepository "github.com/domainry/domainry-runtime/runtime/domain/record/repository"
	recordvalidation "github.com/domainry/domainry-runtime/runtime/domain/record/validation"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"

	"context"
	"fmt"
	"strings"

	"github.com/domainry/domainry-foundation/apperror"
	definitioncontract "github.com/domainry/domainry-runtime/runtime/domain/definition/contract"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
)

type RecordRelationValidationDependencies struct {
	CanAccessAction          recordvalidation.RecordActionAccess
	Repository               recordrepository.RecordRepository
	Object                   func(context.Context, string) (definitionmodel.ObjectSchema, bool)
	CanAccessRecord          func(principalmodel.Principal, definitionmodel.ObjectSchema, recordmodel.Record) bool
	CanAccessPersistedRecord func(context.Context, principalmodel.Principal, definitionmodel.ObjectSchema, recordmodel.Record) (bool, error)
	Identity                 identitysdk.Projection
}

type RecordRelationValidator struct {
	accessAction             recordvalidation.RecordActionAccess
	repository               recordrepository.RecordRepository
	object                   func(context.Context, string) (definitionmodel.ObjectSchema, bool)
	canAccessRecord          func(principalmodel.Principal, definitionmodel.ObjectSchema, recordmodel.Record) bool
	canAccessPersistedRecord func(context.Context, principalmodel.Principal, definitionmodel.ObjectSchema, recordmodel.Record) (bool, error)
	identity                 identitysdk.Projection
}

type recordPlannedRelationsContextKey struct{}
type recordAuthorizedPlannedRelationsContextKey struct{}
type recordPlannedIdentityUsersContextKey struct{}

// RecordWithPlannedIdentityUsers marks exact Identity users that a trusted
// embedded Identity delivery will create in the same outer transaction. It is
// used only for relation validation of the matching staged Runtime create.
func RecordWithPlannedIdentityUsers(ctx context.Context, userIDs ...string) context.Context {
	if ctx == nil {
		return nil
	}
	planned := map[string]bool{}
	for _, userID := range userIDs {
		if userID = strings.TrimSpace(userID); userID != "" {
			planned[userID] = true
		}
	}
	if len(planned) == 0 {
		return ctx
	}
	return context.WithValue(ctx, recordPlannedIdentityUsersContextKey{}, planned)
}

func recordPlannedIdentityUser(ctx context.Context, userID string) bool {
	if ctx == nil {
		return false
	}
	planned, _ := ctx.Value(recordPlannedIdentityUsersContextKey{}).(map[string]bool)
	return planned[strings.TrimSpace(userID)]
}

// RecordWithPlannedRelations exposes records already planned in the current
// canonical mutation batch. It permits ordered intra-batch references without
// weakening normal repository-backed relation validation.
func RecordWithPlannedRelations(ctx context.Context, records map[string]map[string]recordmodel.Record) context.Context {
	if ctx == nil || len(records) == 0 {
		return ctx
	}
	cloned := make(map[string]map[string]recordmodel.Record, len(records))
	for objectKey, values := range records {
		cloned[objectKey] = make(map[string]recordmodel.Record, len(values))
		for recordID, record := range values {
			copyRecord := record
			copyRecord.Data = recordvalidation.RecordCloneData(record.Data)
			cloned[objectKey][recordID] = copyRecord
		}
	}
	return context.WithValue(ctx, recordPlannedRelationsContextKey{}, cloned)
}

// RecordWithAuthorizedPlannedRelations exposes records whose canonical
// mutation plans were already authorized earlier in the same Action unit of
// work. A later mutation may reference those exact staged records without a
// second independent read grant: the records do not exist outside the unit of
// work yet, and the successful plans are the authority for this intra-Action
// relation only. A relation guard always requires the caller's independent
// read scope and clear field access, including for staged targets.
func RecordWithAuthorizedPlannedRelations(ctx context.Context, records map[string]map[string]recordmodel.Record) context.Context {
	ctx = RecordWithPlannedRelations(ctx, records)
	if ctx == nil || len(records) == 0 {
		return ctx
	}
	authorized := make(map[string]map[string]bool, len(records))
	for objectKey, values := range records {
		objectKey = strings.TrimSpace(objectKey)
		if objectKey == "" {
			continue
		}
		for recordID, record := range values {
			recordID = strings.TrimSpace(recordID)
			if recordID == "" || record.Deleted || strings.TrimSpace(record.RecordID) != recordID {
				continue
			}
			if authorized[objectKey] == nil {
				authorized[objectKey] = map[string]bool{}
			}
			authorized[objectKey][recordID] = true
		}
	}
	if len(authorized) == 0 {
		return ctx
	}
	return context.WithValue(ctx, recordAuthorizedPlannedRelationsContextKey{}, authorized)
}

func recordPlannedRelation(ctx context.Context, objectKey, recordID string) (recordmodel.Record, bool) {
	if ctx == nil {
		return recordmodel.Record{}, false
	}
	records, _ := ctx.Value(recordPlannedRelationsContextKey{}).(map[string]map[string]recordmodel.Record)
	record, found := records[strings.TrimSpace(objectKey)][strings.TrimSpace(recordID)]
	return record, found
}

func recordAuthorizedPlannedRelation(ctx context.Context, objectKey, recordID string) bool {
	if ctx == nil {
		return false
	}
	authorized, _ := ctx.Value(recordAuthorizedPlannedRelationsContextKey{}).(map[string]map[string]bool)
	return authorized[strings.TrimSpace(objectKey)][strings.TrimSpace(recordID)]
}

// RecordPlannedRelations returns a defensive copy of records already staged in
// the current Action unit of work. Persistence authorization uses this to
// evaluate relation-path create scopes before those related records are
// committed and therefore visible to SQL.
func RecordPlannedRelations(ctx context.Context) map[string]map[string]recordmodel.Record {
	if ctx == nil {
		return nil
	}
	records, _ := ctx.Value(recordPlannedRelationsContextKey{}).(map[string]map[string]recordmodel.Record)
	if len(records) == 0 {
		return nil
	}
	result := make(map[string]map[string]recordmodel.Record, len(records))
	for objectKey, byID := range records {
		result[objectKey] = make(map[string]recordmodel.Record, len(byID))
		for recordID, record := range byID {
			// Planned parents need the same ownership facts as persisted rows
			// when a child's relation-path data scope is evaluated.
			result[objectKey][recordID] = recordmodel.Record{
				TenantID:    record.TenantID,
				Deleted:     record.Deleted,
				RecordID:    record.RecordID,
				OwnerUserID: record.OwnerUserID,
				OwnerOrgID:  record.OwnerOrgID,
				Data:        recordvalidation.RecordCloneData(record.Data),
				CreatedAt:   record.CreatedAt,
				UpdatedAt:   record.UpdatedAt,
			}
		}
	}
	return result
}

func NewRecordRelationValidator(dependencies RecordRelationValidationDependencies) *RecordRelationValidator {
	return &RecordRelationValidator{
		accessAction:             dependencies.CanAccessAction,
		repository:               dependencies.Repository,
		object:                   dependencies.Object,
		canAccessRecord:          dependencies.CanAccessRecord,
		canAccessPersistedRecord: dependencies.CanAccessPersistedRecord,
		identity:                 dependencies.Identity,
	}
}

func (s *RecordRelationValidator) Validate(ctx context.Context, object definitionmodel.ObjectSchema, data map[string]any, principal principalmodel.Principal) error {
	_, err := s.Plan(ctx, object, data, principal)
	return err
}

func (s *RecordRelationValidator) Plan(ctx context.Context, object definitionmodel.ObjectSchema, data map[string]any, principal principalmodel.Principal) ([]recordmodel.RelatedTargetVersion, error) {
	var versions []recordmodel.RelatedTargetVersion
	for _, field := range object.Fields {
		if field.Type != "relation" || recordvalidation.RecordIsEmptyValue(data[field.Key]) {
			continue
		}
		target := recordvalidation.RecordRelationTarget(field)
		if target == "" {
			continue
		}
		recordID := strings.TrimSpace(fmt.Sprint(data[field.Key]))
		if target == definitioncontract.IdentityUserObjectKey {
			if recordPlannedIdentityUser(ctx, recordID) {
				continue
			}
			if s.identity == nil {
				return nil, recordInternalError("check identity user relation", fmt.Errorf("identity projection is not configured"))
			}
			_, found, err := s.identity.FindUser(ctx, identitysdk.UserLookup{UserID: identitysdk.SubjectID(recordID)})
			if err != nil {
				return nil, recordInternalError("check identity user relation", err)
			}
			if !found {
				return nil, recordServiceError(apperror.KindBadRequest, "backend.relation.record_missing", nil, "field", field.Key, "object", target)
			}
			continue
		}
		if target == definitioncontract.IdentityOrganizationUnitObjectKey {
			if s.identity == nil {
				return nil, recordInternalError("check identity organization unit relation", fmt.Errorf("identity projection is not configured"))
			}
			_, found, err := s.identity.FindOrganizationUnit(ctx, identitysdk.OrganizationUnitLookup{OrgID: recordID})
			if err != nil {
				return nil, recordInternalError("check identity organization unit relation", err)
			}
			if !found {
				return nil, recordServiceError(apperror.KindBadRequest, "backend.relation.record_missing", nil, "field", field.Key, "object", target)
			}
			continue
		}
		targetObject, ok := s.object(ctx, target)
		if !ok {
			return nil, recordServiceError(apperror.KindBadRequest, "backend.relation.target_unavailable", nil, "field", field.Key, "object", target)
		}
		record, staged := recordPlannedRelation(ctx, target, recordID)
		found := staged
		if !staged {
			var err error
			record, found, err = s.repository.GetRecord(ctx, principal.TenantID, targetObject, recordID)
			if err != nil {
				return nil, recordInternalError("check relation field", err)
			}
		}
		if guards := recordmodel.RelationGuards(object, field.Key); len(guards) != 0 {
			if !found || record.Deleted || record.TenantID != principal.TenantID || record.RecordID != recordID {
				return nil, relationUnavailable()
			}
			if err := s.checkGuards(ctx, guards, object, targetObject, record, data, principal); err != nil {
				return nil, err
			}
			versions = append(versions, recordmodel.RelatedTargetVersion{TenantID: principal.TenantID, Field: field.Key, Object: target, ID: recordID, UpdatedAt: record.UpdatedAt, Staged: staged})
			continue
		}
		if !found || record.Deleted || record.TenantID != principal.TenantID {
			return nil, recordServiceError(apperror.KindBadRequest, "backend.relation.record_missing", nil, "field", field.Key, "object", target)
		}
		if staged && recordAuthorizedPlannedRelation(ctx, target, recordID) {
			continue
		}
		// The target's read grant is independent of the source's write grant.
		allowed, err := s.canAccess(ctx, principal, targetObject, record)
		if err != nil {
			return nil, err
		}
		if !allowed {
			return nil, recordServiceError(apperror.KindForbidden, "backend.record.outside_scope", nil, "field", field.Key, "object", target, "record_id", recordID)
		}
	}
	return versions, nil
}

func (s *RecordRelationValidator) canAccess(ctx context.Context, principal principalmodel.Principal, object definitionmodel.ObjectSchema, record recordmodel.Record) (bool, error) {
	if s.canAccessPersistedRecord != nil {
		return s.canAccessPersistedRecord(ctx, principal, object, record)
	}
	if s.canAccessRecord == nil {
		return true, nil
	}
	return s.canAccessRecord(principal, object, record), nil
}
