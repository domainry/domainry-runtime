package tenantprovision

import (
	"context"
	"errors"

	"github.com/domainry/domainry-foundation/apperror"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	tenantprovisionmodel "github.com/domainry/domainry-runtime/runtime/domain/tenantprovision/model"
	tenantprovisionrepository "github.com/domainry/domainry-runtime/runtime/domain/tenantprovision/repository"
	tenantprovisionvalidation "github.com/domainry/domainry-runtime/runtime/domain/tenantprovision/validation"
)

const (
	ProvisionActionKey = "runtime.tenantprovision.provision_tenant"
)

type TenantProvisionApplicationService struct {
	repository tenantprovisionrepository.TenantProvisionRepository
}

func NewTenantProvisionApplicationService(repository tenantprovisionrepository.TenantProvisionRepository) *TenantProvisionApplicationService {
	return &TenantProvisionApplicationService{repository: repository}
}

func (service *TenantProvisionApplicationService) Provision(ctx context.Context, principal principalmodel.Principal, request tenantprovisionmodel.Request) (tenantprovisionmodel.Result, error) {
	if SignedProvisionClient(ctx, request.RequestID) == "" {
		if err := authorizeTenantAdministration(principal, ProvisionActionKey); err != nil {
			return tenantprovisionmodel.Result{}, err
		}
	}
	if service == nil || service.repository == nil {
		return tenantprovisionmodel.Result{}, tenantProvisionError(tenantprovisionmodel.ErrIdentityUnavailable)
	}
	request = tenantprovisionvalidation.NormalizeRequest(request)
	if err := tenantprovisionvalidation.ValidateRequest(request); err != nil {
		return tenantprovisionmodel.Result{}, tenantProvisionError(err)
	}
	result, err := service.repository.Provision(ctx, request)
	if errors.Is(err, tenantprovisionmodel.ErrAcceptanceFailure) {
		return tenantprovisionmodel.Result{}, tenantProvisionError(err)
	}
	return result, tenantProvisionError(err)
}

func tenantProvisionError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, tenantprovisionmodel.ErrInvalid):
		return &apperror.AppError{Kind: apperror.KindBadRequest, Code: "tenant.provision_request_invalid", Err: err}
	case errors.Is(err, tenantprovisionmodel.ErrIdempotencyConflict):
		return &apperror.AppError{Kind: apperror.KindConflict, Code: "tenant.provision_idempotency_conflict", Err: err}
	case errors.Is(err, tenantprovisionmodel.ErrCodeConflict):
		return &apperror.AppError{Kind: apperror.KindConflict, Code: "tenant.canonical_code_conflict", Err: err}
	case errors.Is(err, tenantprovisionmodel.ErrTenantNotFound):
		return &apperror.AppError{Kind: apperror.KindNotFound, Code: "tenant.not_found", Err: err}
	case errors.Is(err, tenantprovisionmodel.ErrIdentityUnavailable):
		return &apperror.AppError{Kind: apperror.KindUnavailable, Code: "tenant.identity_atomic_provisioning_unavailable", Err: err}
	case errors.Is(err, tenantprovisionmodel.ErrAcceptanceFailure):
		return &apperror.AppError{Kind: apperror.KindInternal, Code: "tenant.provision_failed", Err: err}
	default:
		return err
	}
}
