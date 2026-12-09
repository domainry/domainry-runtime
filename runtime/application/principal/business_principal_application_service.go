package principal

import (
	"context"
	"fmt"
	"sort"
	"strings"

	profilebindingmodel "github.com/domainry/domainry-runtime/runtime/domain/profilebinding/model"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/idempotency"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordrepository "github.com/domainry/domainry-runtime/runtime/domain/record/repository"
)

type BusinessPrincipalDependencies struct {
	Records    recordrepository.RecordRepository
	Objects    func() []definitionmodel.ObjectSchema
	Extensions func() []profilebindingmodel.Binding
}

// BusinessPrincipalApplicationService resolves business identity facts from
// the current published object graph on every request. It intentionally owns
// no authorization cache: a committed profile mutation changes the next
// principal and its BusinessAuthorizationRevision immediately.
type BusinessPrincipalApplicationService struct {
	dependencies BusinessPrincipalDependencies
}

func NewBusinessPrincipalApplicationService(dependencies BusinessPrincipalDependencies) *BusinessPrincipalApplicationService {
	return &BusinessPrincipalApplicationService{dependencies: dependencies}
}

func (s *BusinessPrincipalApplicationService) ResolveBusinessPrincipal(ctx context.Context, principal principalmodel.Principal, bindingKey, recordID string) (principalmodel.Principal, error) {
	if err := ctx.Err(); err != nil {
		return principalmodel.Principal{}, err
	}
	if !principal.Known || s == nil || s.dependencies.Records == nil || s.dependencies.Extensions == nil || s.dependencies.Objects == nil {
		return principal, nil
	}
	objects := map[string]definitionmodel.ObjectSchema{}
	for _, object := range s.dependencies.Objects() {
		objects[object.Key] = object
	}
	extensions := append([]profilebindingmodel.Binding(nil), s.dependencies.Extensions()...)
	sort.Slice(extensions, func(i, j int) bool { return extensions[i].BusinessIdentity.Key < extensions[j].BusinessIdentity.Key })
	profiles := []profilebindingmodel.Reference{}
	revisions := []map[string]any{}
	for _, extension := range extensions {
		object, ok := objects[extension.ObjectKey]
		if !ok {
			return principalmodel.Principal{}, businessPrincipalError(apperror.KindInternal, "backend.identity.business_profile_contract_invalid", fmt.Errorf("unknown profile object %q", extension.ObjectKey))
		}
		page, err := s.dependencies.Records.ListRecords(ctx, principal.TenantID, object, recordmodel.RecordListQuery{Pagination: recordmodel.OffsetPage(1, 2), AuthorizationMode: recordmodel.RecordQueryAuthorizationUnrestricted, Filters: map[string]any{extension.IdentityRelationField: principal.UserID}, Sort: []recordmodel.RecordSortRule{{Field: recordmodel.IDField, Direction: "asc"}}})
		if err != nil {
			return principalmodel.Principal{}, businessPrincipalError(apperror.KindInternal, "backend.identity.business_profile_resolution_failed", err)
		}
		if page.Total > 1 || len(page.Items) > 1 {
			return principalmodel.Principal{}, businessPrincipalError(apperror.KindConflict, "backend.identity.business_profile_cardinality", fmt.Errorf("binding %q resolved multiple records", extension.BusinessIdentity.Key))
		}
		if len(page.Items) == 0 {
			continue
		}
		record := page.Items[0]
		active, err := businessProfileActive(extension.BusinessIdentity, record.Data)
		if err != nil {
			return principalmodel.Principal{}, err
		}
		if !active {
			continue
		}
		claims := map[string]profilebindingmodel.ClaimValue{}
		for _, claim := range extension.BusinessIdentity.Claims {
			field, found := profileField(object, claim.FieldKey)
			if !found {
				return principalmodel.Principal{}, businessPrincipalError(apperror.KindInternal, "backend.identity.business_profile_contract_invalid", fmt.Errorf("unknown claim field %q", claim.FieldKey))
			}
			claims[claim.ClaimKey] = profilebindingmodel.ClaimValue{Type: businessClaimType(field.Type), Value: record.Data[claim.FieldKey]}
		}
		profile := profilebindingmodel.Reference{BindingKey: extension.BusinessIdentity.Key, ObjectKey: extension.ObjectKey, RecordID: record.RecordID, Claims: claims}
		profiles = append(profiles, profile)
		revisions = append(revisions, map[string]any{"binding_key": profile.BindingKey, "object_key": profile.ObjectKey, "record_id": profile.RecordID, "updated_at": record.UpdatedAt, "claims": claims})
	}
	principal.BusinessProfiles = profiles
	principal.BusinessClaims = nil
	principal.ActiveBusinessProfile = nil
	selected, found, err := selectBusinessProfile(profiles, bindingKey, recordID)
	if err != nil {
		return principalmodel.Principal{}, err
	}
	if found {
		selectedCopy := selected
		principal.ActiveBusinessProfile = &selectedCopy
		principal.BusinessClaims = selectedCopy.Claims
	}
	revision, err := idempotency.Fingerprint(idempotency.FingerprintInput{
		UseCase: "identity.business_principal", ResourceType: principal.TenantID, TargetID: principal.UserID,
		Payload: map[string]any{"base_authorization_revision": principal.AuthorizationRevision, "business_profiles": revisions, "active_business_profile": principal.ActiveBusinessProfile},
	})
	if err != nil {
		return principalmodel.Principal{}, businessPrincipalError(apperror.KindInternal, "backend.identity.business_profile_resolution_failed", err)
	}
	principal.BusinessAuthorizationRevision = revision
	return principal, nil
}

func businessProfileActive(binding profilebindingmodel.BusinessIdentityBinding, data map[string]any) (bool, error) {
	if binding.BlacklistField != "" {
		blacklisted, ok := data[binding.BlacklistField].(bool)
		if !ok {
			return false, businessPrincipalError(apperror.KindInternal, "backend.identity.business_profile_fact_invalid", fmt.Errorf("blacklist field %q is not boolean", binding.BlacklistField))
		}
		if blacklisted {
			return false, nil
		}
	}
	if binding.StatusField == "" {
		return true, nil
	}
	status := strings.TrimSpace(fmt.Sprint(data[binding.StatusField]))
	for _, allowed := range binding.ActiveStatusValues {
		if status == strings.TrimSpace(allowed) {
			return true, nil
		}
	}
	return false, nil
}

func selectBusinessProfile(profiles []profilebindingmodel.Reference, bindingKey, recordID string) (profilebindingmodel.Reference, bool, error) {
	bindingKey, recordID = strings.TrimSpace(bindingKey), strings.TrimSpace(recordID)
	if bindingKey == "" && recordID == "" {
		// An unselected principal that holds exactly one active profile has
		// nothing to disambiguate, and requiring a header to say so made the
		// sole-profile case indistinguishable from having none: every
		// attribution degraded to a raw user id and profile-gated Actions
		// refused outright, because a delivered frontend sends no
		// X-Business-Profile-* header. More than one profile stays unselected -
		// that is a real ambiguity only the caller can settle.
		if len(profiles) == 1 {
			return profiles[0], true, nil
		}
		return profilebindingmodel.Reference{}, false, nil
	}
	candidates := []profilebindingmodel.Reference{}
	for _, profile := range profiles {
		if bindingKey != "" && profile.BindingKey != bindingKey || recordID != "" && profile.RecordID != recordID {
			continue
		}
		candidates = append(candidates, profile)
	}
	if len(candidates) != 1 {
		return profilebindingmodel.Reference{}, false, businessPrincipalError(apperror.KindForbidden, "backend.identity.business_profile_selection_invalid", fmt.Errorf("selection resolved %d active profiles", len(candidates)))
	}
	return candidates[0], true, nil
}

func profileField(object definitionmodel.ObjectSchema, fieldKey string) (definitionmodel.FieldSchema, bool) {
	for _, field := range object.Fields {
		if field.Key == fieldKey {
			return field, true
		}
	}
	return definitionmodel.FieldSchema{}, false
}

func businessClaimType(fieldType string) string {
	switch fieldType {
	case "currency", "decimal", "number":
		return "decimal"
	case "integer":
		return "integer"
	case "boolean":
		return "boolean"
	case "date", "datetime", "relation":
		return fieldType
	default:
		return "text"
	}
}

func businessPrincipalError(kind apperror.ErrorKind, code string, err error) error {
	return &apperror.AppError{Kind: kind, Code: code, Err: err}
}
