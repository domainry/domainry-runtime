package runtimeext

import (
	"context"
	"strings"
)

const TenantIdentityUsageMaximumPageSize = 100

// TenantIdentityUsageCapability is a source-declared, read-only Handler
// grant. Runtime and Identity own the permission, installation scope, active
// Tenant join, and physical Tenant selection; project code controls only
// bounded paging.
type TenantIdentityUsageCapability struct {
	MaxPageSize int
}

func (capability TenantIdentityUsageCapability) Valid() bool {
	return capability.MaxPageSize > 0 && capability.MaxPageSize <= TenantIdentityUsageMaximumPageSize
}

type TenantIdentityUsageRequest struct {
	PageSize int
	Cursor   string
}

type TenantIdentityUsageResolveRequest struct {
	TenantCode             string
	ExpectedTenantRevision int64
}

func (request TenantIdentityUsageResolveRequest) Valid() bool {
	code := strings.TrimSpace(request.TenantCode)
	return code != "" && code == request.TenantCode && len(code) <= 191 && request.ExpectedTenantRevision > 0
}

func (request TenantIdentityUsageRequest) Valid() bool {
	return request.PageSize >= 0 && request.PageSize <= TenantIdentityUsageMaximumPageSize && len(strings.TrimSpace(request.Cursor)) <= 4096
}

// TenantIdentityAccountCounts is deliberately policy-neutral.
type TenantIdentityAccountCounts struct {
	ActiveHumanAccounts               int64
	ActiveHumanAccountsWithActiveRole int64
	DisabledHumanAccounts             int64
	ServiceAccounts                   int64
	AutomationAccounts                int64
}

// TenantIdentityUsageItem joins Identity's account counts to Runtime's
// active installation Tenant catalog inside the Action transaction. It
// exposes only the stable canonical code and display name; the physical
// Tenant ID returned by Identity never crosses this boundary.
type TenantIdentityUsageItem struct {
	TenantCode        string
	TenantDisplayName string
	Accounts          TenantIdentityAccountCounts
}

type TenantIdentityUsagePage struct {
	Items      []TenantIdentityUsageItem
	NextCursor string
}

// TenantIdentityUsageResolveResult is a policy-neutral current fact. The
// physical Tenant ID used for the Identity aggregate is deliberately
// absent; the stable canonical reference and top-level revision are the only
// Tenant identity visible to project code.
type TenantIdentityUsageResolveResult struct {
	TenantCode        string
	TenantDisplayName string
	TenantStatus      string
	TenantRevision    int64
	Accounts          TenantIdentityAccountCounts
}

type TenantIdentityUsageExecution interface {
	ListTenantIdentityUsage(context.Context, TenantIdentityUsageRequest) (TenantIdentityUsagePage, error)
	ResolveTenantIdentityUsage(context.Context, TenantIdentityUsageResolveRequest) (TenantIdentityUsageResolveResult, error)
}

func ExecuteTenantIdentityUsage(ctx context.Context, execution ActionExecution, request TenantIdentityUsageRequest) (TenantIdentityUsagePage, error) {
	capability, ok := execution.(TenantIdentityUsageExecution)
	if !ok {
		return TenantIdentityUsagePage{}, &BusinessError{Class: BusinessErrorInternal, Code: "backend.action.tenant_identity_usage_unavailable", Message: "Runtime Tenant identity usage is unavailable"}
	}
	return capability.ListTenantIdentityUsage(ctx, request)
}

func ExecuteTenantIdentityUsageResolve(ctx context.Context, execution ActionExecution, request TenantIdentityUsageResolveRequest) (TenantIdentityUsageResolveResult, error) {
	capability, ok := execution.(TenantIdentityUsageExecution)
	if !ok {
		return TenantIdentityUsageResolveResult{}, &BusinessError{Class: BusinessErrorInternal, Code: "backend.action.tenant_identity_usage_unavailable", Message: "Runtime Tenant identity usage is unavailable"}
	}
	return capability.ResolveTenantIdentityUsage(ctx, request)
}
