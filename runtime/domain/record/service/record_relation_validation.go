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
	"github.com/domainry/domainry-foundation/requestcontext"
	definitioncontract "github.com/domainry/domainry-runtime/runtime/domain/definition/contract"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	principalpolicy "github.com/domainry/domainry-runtime/runtime/domain/principal/policy"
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

// Bind authority to the exact immutable plan snapshot. A nested ordinary
// batch must never inherit a previous Action's authorization by record ID.
type plannedRelations struct {
	records    map[string]map[string]recordmodel.Record
	authorized bool
}

func plannedRelationsFrom(ctx context.Context) plannedRelations {
	if ctx == nil {
		return plannedRelations{}
	}
	plan, _ := ctx.Value(recordPlannedRelationsContextKey{}).(plannedRelations)
	return plan
}

func (p plannedRelations) removes(tenantID, objectKey, recordID string) bool {
	if !p.authorized || tenantID == "" || objectKey == "" || recordID == "" {
		return false
	}
	row, found := p.records[objectKey][recordID]
	return found && row.Deleted && row.TenantID == tenantID && row.RecordID == recordID
}

type plannedIdentityKey struct{}

// PlannedIdentityRelation permits only the profile binding staged alongside
// a new Identity account. A second relation must pass its own directory check.
type PlannedIdentityRelation struct {
	TenantID  string
	ObjectKey string
	FieldKey  string
	UserID    string
}

func (r PlannedIdentityRelation) Bind(ctx context.Context) context.Context {
	if ctx == nil {
		return nil
	}
	if strings.TrimSpace(r.TenantID) == "" || strings.TrimSpace(r.ObjectKey) == "" ||
		strings.TrimSpace(r.FieldKey) == "" || strings.TrimSpace(r.UserID) == "" {
		if _, ok := ctx.Value(plannedIdentityKey{}).(PlannedIdentityRelation); ok {
			return context.WithValue(ctx, plannedIdentityKey{}, PlannedIdentityRelation{})
		}
		return ctx
	}
	return context.WithValue(ctx, plannedIdentityKey{}, r)
}

func (r PlannedIdentityRelation) staged(ctx context.Context) bool {
	if ctx == nil || r.UserID == "" {
		return false
	}
	planned, ok := ctx.Value(plannedIdentityKey{}).(PlannedIdentityRelation)
	return ok && planned == r
}

// RecordWithPlannedRelations exposes records already planned in the current
// canonical mutation batch. It permits ordered intra-batch references without
// weakening normal repository-backed relation validation.
func RecordWithPlannedRelations(ctx context.Context, records map[string]map[string]recordmodel.Record) context.Context {
	return withPlannedRelations(ctx, records, false)
}

func withPlannedRelations(ctx context.Context, records map[string]map[string]recordmodel.Record, authorized bool) context.Context {
	if ctx == nil {
		return nil
	}
	if len(records) == 0 {
		if len(plannedRelationsFrom(ctx).records) == 0 {
			return ctx
		}
		return context.WithValue(ctx, recordPlannedRelationsContextKey{}, plannedRelations{})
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
	return context.WithValue(ctx, recordPlannedRelationsContextKey{}, plannedRelations{records: cloned, authorized: authorized})
}

// RecordWithAuthorizedPlannedRelations exposes records whose canonical
// mutation plans were already authorized earlier in the same Action unit of
// work. A later mutation may reference those exact staged records without a
// second independent read grant: the records do not exist outside the unit of
// work yet, and the successful plans are the authority for this intra-Action
// relation only. A relation guard always requires the caller's independent
// read scope and clear field access, including for staged targets.
// Staged deletes only suppress matching references during delete planning.
// They are never valid targets for a new relation.
func RecordWithAuthorizedPlannedRelations(ctx context.Context, records map[string]map[string]recordmodel.Record) context.Context {
	return withPlannedRelations(ctx, records, true)
}

func recordPlannedRelation(ctx context.Context, objectKey, recordID string) (recordmodel.Record, bool) {
	record, found := plannedRelationsFrom(ctx).records[strings.TrimSpace(objectKey)][strings.TrimSpace(recordID)]
	return record, found
}

// RecordPlannedRelations returns a defensive copy of records already staged in
// the current Action unit of work. Persistence authorization uses this to
// evaluate relation-path create scopes before those related records are
// committed and therefore visible to SQL.
func RecordPlannedRelations(ctx context.Context) map[string]map[string]recordmodel.Record {
	if ctx == nil {
		return nil
	}
	records := plannedRelationsFrom(ctx).records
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
			binding := PlannedIdentityRelation{TenantID: principal.TenantID, ObjectKey: object.Key, FieldKey: field.Key, UserID: recordID}
			if binding.staged(ctx) {
				continue
			}
			if s.identity == nil {
				return nil, recordInternalError("check identity user relation", fmt.Errorf("identity projection is not configured"))
			}
			scope, ok := principalpolicy.UserDirectory(principal)
			if !ok || !scope.CanLookup(recordID) {
				return nil, recordServiceError(apperror.KindForbidden, "backend.record.outside_scope", nil, "field", field.Key, "object", target)
			}
			user, found, err := s.identity.FindUser(requestcontext.WithTenantID(ctx, principal.TenantID), identitysdk.UserLookup{UserID: identitysdk.SubjectID(recordID)})
			if err != nil {
				return nil, recordInternalError("check identity user relation", err)
			}
			if !found || user.UserID != recordID {
				return nil, recordServiceError(apperror.KindBadRequest, "backend.relation.record_missing", nil, "field", field.Key, "object", target)
			}
			if !scope.AllowsID(user) {
				return nil, recordServiceError(apperror.KindForbidden, "backend.record.outside_scope", nil, "field", field.Key, "object", target)
			}
			continue
		}
		if target == definitioncontract.IdentityOrganizationUnitObjectKey {
			if s.identity == nil {
				return nil, recordInternalError("check identity organization unit relation", fmt.Errorf("identity projection is not configured"))
			}
			if _, err := principalmodel.NewTenantQueryScope(principal.TenantID); err != nil || !principal.Known {
				return nil, recordServiceError(apperror.KindForbidden, "backend.tenant_scope_required", err)
			}
			unit, found, err := s.identity.FindOrganizationUnit(requestcontext.WithTenantID(ctx, principal.TenantID), identitysdk.OrganizationUnitLookup{OrgID: recordID})
			if err != nil {
				return nil, recordInternalError("check identity organization unit relation", err)
			}
			if !found || unit.OrganizationUnitID != recordID {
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
		if staged && recordID != "" && record.RecordID == recordID && plannedRelationsFrom(ctx).authorized {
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
