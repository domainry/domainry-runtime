package tenantprovision

import (
	"context"
	tenantprovision "github.com/domainry/domainry-runtime/runtime/application/tenantprovision"
	"net/http"
	"strconv"
	"strings"

	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	tenantprovisionmodel "github.com/domainry/domainry-runtime/runtime/domain/tenantprovision/model"
)

type UseCases interface {
	Provision(context.Context, principalmodel.Principal, tenantprovisionmodel.Request) (tenantprovisionmodel.Result, error)
}

type AdministrationUseCases interface {
	List(context.Context, principalmodel.Principal, tenantprovisionmodel.CatalogQuery) (tenantprovisionmodel.CatalogPage, error)
	Suspend(context.Context, principalmodel.Principal, string, int, string) (tenantprovisionmodel.LifecycleResult, error)
	Reactivate(context.Context, principalmodel.Principal, string, int, string) (tenantprovisionmodel.LifecycleResult, error)
}

type TenantProvisionDependencies struct {
	UseCases          UseCases
	Administration    AdministrationUseCases
	Principal         func(*http.Request) principalmodel.Principal
	DecodeJSON        func(http.ResponseWriter, *http.Request, any) bool
	WriteJSON         func(http.ResponseWriter, int, any)
	WriteServiceError func(http.ResponseWriter, *http.Request, error)
	SecurityAudit     func(*http.Request, string, string, map[string]any)
}

func (handler *TenantProvisionHandler) list(response http.ResponseWriter, request *http.Request) {
	pageSize := 0
	if raw := strings.TrimSpace(request.URL.Query().Get("page_size")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil {
			value = -1
		}
		pageSize = value
	}
	result, err := handler.dependencies.Administration.List(request.Context(), handler.dependencies.Principal(request), tenantprovisionmodel.CatalogQuery{
		PageSize: pageSize, Cursor: request.URL.Query().Get("cursor"),
	})
	if err != nil {
		handler.dependencies.WriteServiceError(response, request, err)
		return
	}
	response.Header().Set("Cache-Control", "no-store")
	handler.dependencies.WriteJSON(response, http.StatusOK, result)
}

func (handler *TenantProvisionHandler) suspend(response http.ResponseWriter, request *http.Request) {
	handler.setStatus(response, request, true)
}

func (handler *TenantProvisionHandler) reactivate(response http.ResponseWriter, request *http.Request) {
	handler.setStatus(response, request, false)
}

func (handler *TenantProvisionHandler) setStatus(response http.ResponseWriter, request *http.Request, suspend bool) {
	var input tenantprovisionmodel.LifecycleRequest
	if !handler.dependencies.DecodeJSON(response, request, &input) {
		return
	}
	var result tenantprovisionmodel.LifecycleResult
	var err error
	if suspend {
		result, err = handler.dependencies.Administration.Suspend(request.Context(), handler.dependencies.Principal(request), request.PathValue("tenantCode"), input.ExpectedRevision, request.Header.Get("Idempotency-Key"))
	} else {
		result, err = handler.dependencies.Administration.Reactivate(request.Context(), handler.dependencies.Principal(request), request.PathValue("tenantCode"), input.ExpectedRevision, request.Header.Get("Idempotency-Key"))
	}
	if err != nil {
		handler.dependencies.WriteServiceError(response, request, err)
		return
	}
	response.Header().Set("Cache-Control", "no-store")
	response.Header().Set("Idempotency-Replayed", strconv.FormatBool(result.Replayed))
	handler.dependencies.WriteJSON(response, http.StatusOK, result)
}

type TenantProvisionHandler struct {
	dependencies TenantProvisionDependencies
}

func NewTenantProvisionHandler(dependencies TenantProvisionDependencies) *TenantProvisionHandler {
	return &TenantProvisionHandler{dependencies: dependencies}
}

func (handler *TenantProvisionHandler) provision(response http.ResponseWriter, request *http.Request) {
	var input tenantprovisionmodel.Request
	if !handler.dependencies.DecodeJSON(response, request, &input) {
		return
	}
	result, err := handler.dependencies.UseCases.Provision(request.Context(), handler.dependencies.Principal(request), input)
	if err != nil {
		handler.dependencies.WriteServiceError(response, request, err)
		return
	}
	if handler.dependencies.SecurityAudit != nil {
		handler.dependencies.SecurityAudit(request, "tenant.provisioned", result.TenantID, map[string]any{
			"request_id": input.RequestID, "tenant_id": result.TenantID, "canonical_code": result.CanonicalCode,
			"admin_login_id": result.AdminLoginID, "replayed": result.Replayed,
			"signing_client_id": tenantprovision.SignedProvisionClient(request.Context(), input.RequestID),
		})
	}
	response.Header().Set("Cache-Control", "no-store")
	status := http.StatusCreated
	if result.Replayed {
		status = http.StatusOK
	}
	handler.dependencies.WriteJSON(response, status, result)
}
