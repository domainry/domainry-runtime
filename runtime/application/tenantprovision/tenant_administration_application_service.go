package tenantprovision

import (
	"context"
	"errors"
	"strings"

	"github.com/domainry/domainry-foundation/apperror"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	tenantprovisionmodel "github.com/domainry/domainry-runtime/runtime/domain/tenantprovision/model"
	tenantprovisionrepository "github.com/domainry/domainry-runtime/runtime/domain/tenantprovision/repository"
	tenantprovisionvalidation "github.com/domainry/domainry-runtime/runtime/domain/tenantprovision/validation"
)

const (
	TenantAdministratorRoleKey   = "tenant_admin"
	ListTenantsActionKey         = "runtime.tenantprovision.list_tenants"
	SuspendTenantActionKey       = "runtime.tenantprovision.suspend_tenant"
	ReactivateTenantActionKey    = "runtime.tenantprovision.reactivate_tenant"
	tenantCatalogDefaultPageSize = 50
	tenantCatalogMaxPageSize     = 100
)

type TenantAdministrationApplicationService struct {
	repository tenantprovisionrepository.TenantAdministrationRepository
	cursors    TenantAdministrationCursorCodec
}

func NewTenantAdministrationApplicationService(repository tenantprovisionrepository.TenantAdministrationRepository, cursors TenantAdministrationCursorCodec) *TenantAdministrationApplicationService {
	return &TenantAdministrationApplicationService{repository: repository, cursors: cursors}
}

func (service *TenantAdministrationApplicationService) List(ctx context.Context, principal principalmodel.Principal, query tenantprovisionmodel.CatalogQuery) (tenantprovisionmodel.CatalogPage, error) {
	if err := authorizeTenantAdministration(principal, ListTenantsActionKey); err != nil {
		return tenantprovisionmodel.CatalogPage{}, err
	}
	if service == nil || service.repository == nil || service.cursors == nil {
		return tenantprovisionmodel.CatalogPage{}, tenantAdministrationError(tenantprovisionmodel.ErrAdministrationUnavailable)
	}
	pageSize := query.PageSize
	if pageSize == 0 {
		pageSize = tenantCatalogDefaultPageSize
	}
	if pageSize < 1 || pageSize > tenantCatalogMaxPageSize {
		return tenantprovisionmodel.CatalogPage{}, tenantAdministrationError(tenantprovisionmodel.ErrInvalid)
	}
	binding := tenantAdministrationCursorBinding(principal, ListTenantsActionKey)
	after := ""
	if strings.TrimSpace(query.Cursor) != "" {
		var err error
		after, err = service.cursors.Open(query.Cursor, binding)
		if err != nil {
			return tenantprovisionmodel.CatalogPage{}, tenantAdministrationError(tenantprovisionmodel.ErrInvalidCursor)
		}
	}
	items, more, err := service.repository.ListTenantCatalog(ctx, after, pageSize)
	if err != nil {
		return tenantprovisionmodel.CatalogPage{}, tenantAdministrationError(err)
	}
	page := tenantprovisionmodel.CatalogPage{Items: items}
	if more {
		if len(items) == 0 {
			return tenantprovisionmodel.CatalogPage{}, tenantAdministrationError(tenantprovisionmodel.ErrAdministrationUnavailable)
		}
		page.NextCursor, err = service.cursors.Seal(items[len(items)-1].CanonicalCode, binding)
		if err != nil {
			return tenantprovisionmodel.CatalogPage{}, tenantAdministrationError(tenantprovisionmodel.ErrAdministrationUnavailable)
		}
	}
	return page, nil
}

func (service *TenantAdministrationApplicationService) Suspend(ctx context.Context, principal principalmodel.Principal, canonicalCode string, expectedRevision int, idempotencyKey string) (tenantprovisionmodel.LifecycleResult, error) {
	return service.setStatus(ctx, principal, canonicalCode, expectedRevision, idempotencyKey, SuspendTenantActionKey, tenantprovisionmodel.TenantStatusSuspended)
}

func (service *TenantAdministrationApplicationService) Reactivate(ctx context.Context, principal principalmodel.Principal, canonicalCode string, expectedRevision int, idempotencyKey string) (tenantprovisionmodel.LifecycleResult, error) {
	return service.setStatus(ctx, principal, canonicalCode, expectedRevision, idempotencyKey, ReactivateTenantActionKey, tenantprovisionmodel.TenantStatusActive)
}

func (service *TenantAdministrationApplicationService) setStatus(ctx context.Context, principal principalmodel.Principal, canonicalCode string, expectedRevision int, idempotencyKey, actionKey, status string) (tenantprovisionmodel.LifecycleResult, error) {
	if err := authorizeTenantAdministration(principal, actionKey); err != nil {
		return tenantprovisionmodel.LifecycleResult{}, err
	}
	if service == nil || service.repository == nil {
		return tenantprovisionmodel.LifecycleResult{}, tenantAdministrationError(tenantprovisionmodel.ErrAdministrationUnavailable)
	}
	canonicalCode, idempotencyKey = tenantprovisionvalidation.NormalizeCanonicalCode(canonicalCode), strings.TrimSpace(idempotencyKey)
	if tenantprovisionvalidation.ValidateCanonicalCode(canonicalCode) != nil || expectedRevision < 1 || idempotencyKey == "" {
		return tenantprovisionmodel.LifecycleResult{}, tenantAdministrationError(tenantprovisionmodel.ErrInvalid)
	}
	result, err := service.repository.SetTenantStatus(ctx, tenantAdministrationActor(principal), canonicalCode, expectedRevision, status, idempotencyKey)
	return result, tenantAdministrationError(err)
}

func authorizeTenantAdministration(principal principalmodel.Principal, actionKey string) error {
	if !principal.Known || strings.TrimSpace(principal.RoleKey) != TenantAdministratorRoleKey ||
		strings.TrimSpace(principal.TenantID) == "" || strings.TrimSpace(principal.TenantID) != strings.TrimSpace(principalmodel.InstallationTenantID) ||
		!principal.HasExactPermission(actionKey) {
		return &apperror.AppError{Kind: apperror.KindForbidden, Code: "auth.permission_denied", Err: tenantprovisionmodel.ErrAdministrationForbidden}
	}
	return nil
}

func tenantAdministrationActor(principal principalmodel.Principal) tenantprovisionmodel.AdministrationActor {
	return tenantprovisionmodel.AdministrationActor{
		TenantID: principal.TenantID, UserID: principal.UserID, RoleKey: principal.RoleKey,
		RequestID: principal.RequestID, CausationID: principal.CausationID, AuthorizationRevision: principal.AuthorizationRevision,
	}
}

func tenantAdministrationCursorBinding(principal principalmodel.Principal, actionKey string) TenantAdministrationCursorBinding {
	return TenantAdministrationCursorBinding{ActionKey: actionKey, SubjectID: principal.UserID, AuthorizationRevision: principal.AuthorizationRevision}
}

func tenantAdministrationError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, tenantprovisionmodel.ErrInvalid), errors.Is(err, tenantprovisionmodel.ErrInvalidCursor):
		return &apperror.AppError{Kind: apperror.KindBadRequest, Code: "tenant.administration_request_invalid", Err: err}
	case errors.Is(err, tenantprovisionmodel.ErrTenantNotFound):
		return &apperror.AppError{Kind: apperror.KindNotFound, Code: "tenant.not_found", Err: err}
	case errors.Is(err, tenantprovisionmodel.ErrIdempotencyConflict), errors.Is(err, tenantprovisionmodel.ErrRevisionConflict), errors.Is(err, tenantprovisionmodel.ErrInitialTenantSuspension):
		return &apperror.AppError{Kind: apperror.KindConflict, Code: tenantAdministrationConflictCode(err), Err: err}
	case errors.Is(err, tenantprovisionmodel.ErrAdministrationUnavailable):
		return &apperror.AppError{Kind: apperror.KindUnavailable, Code: "tenant.administration_unavailable", Err: err}
	default:
		return err
	}
}

func tenantAdministrationConflictCode(err error) string {
	switch {
	case errors.Is(err, tenantprovisionmodel.ErrIdempotencyConflict):
		return "tenant.administration_idempotency_conflict"
	case errors.Is(err, tenantprovisionmodel.ErrInitialTenantSuspension):
		return "tenant.initial_tenant_suspension_forbidden"
	default:
		return "tenant.revision_conflict"
	}
}
