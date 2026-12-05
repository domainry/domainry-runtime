package action

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	aggregatecontract "github.com/domainry/domainry-runtime/runtime/domain/tenantaggregate/contract"
)

const tenantIdentityUsageAuditTimeout = 2 * time.Second

type TenantIdentityUsageAudit struct {
	ActionKey   string
	Outcome     string
	ErrorCode   string
	ScopeSHA256 string
	TenantCount int
	Principal   principalmodel.Principal
}

func (e *businessActionExecution) ResolveTenantIdentityUsage(ctx context.Context, request runtimeext.TenantIdentityUsageResolveRequest) (runtimeext.TenantIdentityUsageResolveResult, error) {
	auditValue := TenantIdentityUsageAudit{}
	auditCtx := ctx
	if e != nil {
		auditValue.ActionKey, auditValue.Principal = strings.TrimSpace(e.action.Key), e.invocation.Principal
	}
	fail := func(kind apperror.ErrorKind, code, outcome string, cause error) (runtimeext.TenantIdentityUsageResolveResult, error) {
		auditValue.Outcome, auditValue.ErrorCode = outcome, code
		if auditErr := e.auditTenantIdentityUsage(auditCtx, auditValue); auditErr != nil {
			return runtimeext.TenantIdentityUsageResolveResult{}, apperror.New(apperror.KindInternal, "backend.action.tenant_identity_usage_audit_failed", auditErr, nil)
		}
		return runtimeext.TenantIdentityUsageResolveResult{}, apperror.New(kind, code, cause, nil)
	}
	if e == nil || e.unitOfWork == nil || e.tenantUsageGrant == nil {
		return fail(apperror.KindForbidden, "backend.action.tenant_identity_usage_grant_denied", "denied", nil)
	}
	phase := e.Phase()
	if phase != runtimeext.ExecutionPhasePrewrite && phase != runtimeext.ExecutionPhaseWriting {
		return fail(apperror.KindConflict, "backend.action.tenant_identity_usage_phase_forbidden", "denied", nil)
	}
	if !ActionAllowed(e.invocation.Principal, e.action) {
		return fail(apperror.KindForbidden, "backend.action.tenant_identity_usage_action_denied", "denied", nil)
	}
	if !request.Valid() {
		return fail(apperror.KindBadRequest, "backend.action.tenant_identity_usage_resolve_request_invalid", "denied", nil)
	}
	if e.dependencies.TenantUsageResolver == nil || e.dependencies.BindTenantIdentityUsage == nil || e.dependencies.AuthorizeTenantIdentityUsage == nil {
		return fail(apperror.KindInternal, "backend.action.tenant_identity_usage_unavailable", "error", nil)
	}
	authorization, err := e.authorizeTenantIdentityUsage(ctx)
	if err != nil {
		return fail(apperror.KindOf(err), apperror.CodeOf(err), tenantIdentityUsageErrorOutcome(err), err)
	}
	txCtx, err := e.unitOfWork.beginWriting(ctx)
	if err != nil {
		return fail(apperror.KindInternal, "backend.action.tenant_identity_usage_transaction_required", "error", err)
	}
	auditCtx = txCtx
	usage, err := e.bindTenantIdentityUsage(txCtx)
	if err != nil {
		return fail(apperror.KindOf(err), apperror.CodeOf(err), tenantIdentityUsageErrorOutcome(err), err)
	}
	tenant, err := e.dependencies.TenantUsageResolver.ResolveUsageTenant(
		txCtx, principalmodel.NewSystemScope(principalmodel.SystemScopeInstallation, "resolve exact Tenant identity usage"),
		request.TenantCode, request.ExpectedTenantRevision,
	)
	if err != nil {
		switch {
		case errors.Is(err, aggregatecontract.ErrUsageTenantNotFound):
			return fail(apperror.KindNotFound, "backend.action.tenant_identity_usage_tenant_not_found", "denied", err)
		case errors.Is(err, aggregatecontract.ErrUsageTenantInactive):
			return fail(apperror.KindConflict, "backend.action.tenant_identity_usage_tenant_inactive", "denied", err)
		case errors.Is(err, aggregatecontract.ErrUsageTenantRevisionConflict):
			return fail(apperror.KindConflict, "backend.action.tenant_identity_usage_revision_conflict", "denied", err)
		default:
			return fail(apperror.KindInternal, "backend.action.tenant_identity_usage_catalog_failed", "error", err)
		}
	}
	identityUsage, err := usage.ResolveTenantIdentityUsage(txCtx, identitysdk.TenantIdentityUsageResolveRequest{
		ContractVersion: identitysdk.CurrentTenantIdentityUsageContractVersion,
		ContractHash:    identitysdk.CurrentTenantIdentityUsageContractHash,
		Authorization:   authorization,
		TenantCode:      request.TenantCode,
	})
	if err != nil {
		normalized := normalizeIdentityCapabilityError(err, "identity.tenant_identity_usage.resolve_failed")
		return fail(apperror.KindOf(normalized), apperror.CodeOf(normalized), tenantIdentityUsageErrorOutcome(normalized), normalized)
	}
	physicalID := strings.TrimSpace(identityUsage.TenantID)
	if physicalID == "" || !validTenantIdentityCounts(identityUsage.Accounts) {
		return fail(apperror.KindInternal, "backend.action.tenant_identity_usage_result_invalid", "error", nil)
	}
	auditValue.TenantCount, auditValue.ScopeSHA256 = 1, tenantIdentityUsageScopeHash([]string{physicalID})
	if strings.TrimSpace(tenant.ID) != physicalID || strings.TrimSpace(tenant.CanonicalCode) != request.TenantCode {
		return fail(apperror.KindForbidden, "backend.action.tenant_identity_usage_tenant_scope_mismatch", "denied", nil)
	}
	result := runtimeext.TenantIdentityUsageResolveResult{
		TenantCode: request.TenantCode, TenantDisplayName: strings.TrimSpace(tenant.DisplayName),
		TenantStatus: strings.TrimSpace(tenant.Status), TenantRevision: tenant.Revision,
		Accounts: runtimeext.TenantIdentityAccountCounts{
			ActiveHumanAccounts: identityUsage.Accounts.ActiveHumanAccounts, ActiveHumanAccountsWithActiveRole: identityUsage.Accounts.ActiveHumanAccountsWithActiveRole,
			DisabledHumanAccounts: identityUsage.Accounts.DisabledHumanAccounts, ServiceAccounts: identityUsage.Accounts.ServiceAccounts,
			AutomationAccounts: identityUsage.Accounts.AutomationAccounts,
		},
	}
	if result.TenantDisplayName == "" || result.TenantStatus != "active" || result.TenantRevision != request.ExpectedTenantRevision {
		return fail(apperror.KindInternal, "backend.action.tenant_identity_usage_catalog_failed", "error", nil)
	}
	auditValue.Outcome = "success"
	if err := e.auditTenantIdentityUsage(auditCtx, auditValue); err != nil {
		return runtimeext.TenantIdentityUsageResolveResult{}, apperror.New(apperror.KindInternal, "backend.action.tenant_identity_usage_audit_failed", err, nil)
	}
	return result, nil
}

func cloneTenantIdentityUsageCapability(value *runtimeext.TenantIdentityUsageCapability) *runtimeext.TenantIdentityUsageCapability {
	if value == nil {
		return nil
	}
	clone := *value
	return &clone
}

func (e *businessActionExecution) ListTenantIdentityUsage(ctx context.Context, request runtimeext.TenantIdentityUsageRequest) (runtimeext.TenantIdentityUsagePage, error) {
	auditValue := TenantIdentityUsageAudit{}
	auditCtx := ctx
	if e != nil {
		auditValue.ActionKey, auditValue.Principal = strings.TrimSpace(e.action.Key), e.invocation.Principal
	}
	fail := func(kind apperror.ErrorKind, code, outcome string, cause error) (runtimeext.TenantIdentityUsagePage, error) {
		auditValue.Outcome, auditValue.ErrorCode = outcome, code
		if auditErr := e.auditTenantIdentityUsage(auditCtx, auditValue); auditErr != nil {
			return runtimeext.TenantIdentityUsagePage{}, apperror.New(apperror.KindInternal, "backend.action.tenant_identity_usage_audit_failed", auditErr, nil)
		}
		return runtimeext.TenantIdentityUsagePage{}, apperror.New(kind, code, cause, nil)
	}
	if e == nil || e.unitOfWork == nil || e.tenantUsageGrant == nil {
		return fail(apperror.KindForbidden, "backend.action.tenant_identity_usage_grant_denied", "denied", nil)
	}
	phase := e.Phase()
	if phase != runtimeext.ExecutionPhasePrewrite && phase != runtimeext.ExecutionPhaseWriting {
		return fail(apperror.KindConflict, "backend.action.tenant_identity_usage_phase_forbidden", "denied", nil)
	}
	if !ActionAllowed(e.invocation.Principal, e.action) {
		return fail(apperror.KindForbidden, "backend.action.tenant_identity_usage_action_denied", "denied", nil)
	}
	if !request.Valid() {
		return fail(apperror.KindBadRequest, "backend.action.tenant_identity_usage_request_invalid", "denied", nil)
	}
	pageSize := request.PageSize
	if pageSize == 0 {
		pageSize = e.tenantUsageGrant.MaxPageSize
		if pageSize > identitysdk.TenantIdentityUsageDefaultPageSize {
			pageSize = identitysdk.TenantIdentityUsageDefaultPageSize
		}
	}
	if pageSize > e.tenantUsageGrant.MaxPageSize || pageSize > identitysdk.TenantIdentityUsageMaxPageSize {
		return fail(apperror.KindBadRequest, "backend.action.tenant_identity_usage_page_size_invalid", "denied", nil)
	}
	if e.dependencies.TenantActiveResolver == nil || e.dependencies.BindTenantIdentityUsage == nil || e.dependencies.AuthorizeTenantIdentityUsage == nil {
		return fail(apperror.KindInternal, "backend.action.tenant_identity_usage_unavailable", "error", nil)
	}
	cursorBinding := TenantIdentityUsageCursorBinding{
		ActionKey: strings.TrimSpace(e.action.Key), TenantID: strings.TrimSpace(e.invocation.Principal.TenantID),
		SubjectID: strings.TrimSpace(e.invocation.Principal.UserID), AuthorizationRevision: strings.TrimSpace(e.invocation.Principal.EffectiveAuthorizationRevision()),
	}
	if !cursorBinding.valid() {
		return fail(apperror.KindForbidden, "backend.action.tenant_identity_usage_authorization_revision_required", "denied", nil)
	}
	identityCursor := ""
	if strings.TrimSpace(request.Cursor) != "" {
		if e.dependencies.TenantIdentityUsageCursor == nil {
			return fail(apperror.KindInternal, "backend.action.tenant_identity_usage_cursor_unavailable", "error", nil)
		}
		var err error
		identityCursor, err = e.dependencies.TenantIdentityUsageCursor.Open(request.Cursor, cursorBinding)
		if err != nil {
			return fail(apperror.KindBadRequest, "backend.action.tenant_identity_usage_cursor_invalid", "denied", err)
		}
	}
	authorization, err := e.authorizeTenantIdentityUsage(ctx)
	if err != nil {
		return fail(apperror.KindOf(err), apperror.CodeOf(err), tenantIdentityUsageErrorOutcome(err), err)
	}
	txCtx, err := e.unitOfWork.beginWriting(ctx)
	if err != nil {
		return fail(apperror.KindInternal, "backend.action.tenant_identity_usage_transaction_required", "error", err)
	}
	auditCtx = txCtx
	usage, err := e.bindTenantIdentityUsage(txCtx)
	if err != nil {
		return fail(apperror.KindOf(err), apperror.CodeOf(err), tenantIdentityUsageErrorOutcome(err), err)
	}
	page, err := usage.ListTenantIdentityUsage(txCtx, identitysdk.TenantIdentityUsageRequest{
		ContractVersion: identitysdk.CurrentTenantIdentityUsageContractVersion,
		ContractHash:    identitysdk.CurrentTenantIdentityUsageContractHash,
		Authorization:   authorization,
		PageSize:        pageSize,
		Cursor:          identityCursor,
	})
	if err != nil {
		normalized := normalizeIdentityCapabilityError(err, "identity.tenant_identity_usage.aggregate_failed")
		return fail(apperror.KindOf(normalized), apperror.CodeOf(normalized), tenantIdentityUsageErrorOutcome(normalized), normalized)
	}
	if len(page.Items) > pageSize {
		return fail(apperror.KindInternal, "backend.action.tenant_identity_usage_result_limit_exceeded", "error", nil)
	}
	physicalIDs := make([]string, len(page.Items))
	seen := make(map[string]bool, len(page.Items))
	previousID := ""
	for index, item := range page.Items {
		id := strings.TrimSpace(item.TenantID)
		if id == "" || seen[id] || previousID != "" && id <= previousID || !validTenantIdentityCounts(item.Accounts) {
			return fail(apperror.KindInternal, "backend.action.tenant_identity_usage_result_invalid", "error", nil)
		}
		seen[id], physicalIDs[index], previousID = true, id, id
	}
	auditValue.TenantCount, auditValue.ScopeSHA256 = len(physicalIDs), tenantIdentityUsageScopeHash(physicalIDs)
	nextCursor := ""
	if strings.TrimSpace(page.NextCursor) != "" {
		if e.dependencies.TenantIdentityUsageCursor == nil {
			return fail(apperror.KindInternal, "backend.action.tenant_identity_usage_cursor_unavailable", "error", nil)
		}
		nextCursor, err = e.dependencies.TenantIdentityUsageCursor.Seal(page.NextCursor, cursorBinding)
		if err != nil {
			return fail(apperror.KindInternal, "backend.action.tenant_identity_usage_cursor_failed", "error", err)
		}
	}
	if len(physicalIDs) == 0 {
		auditValue.Outcome = "success"
		if err := e.auditTenantIdentityUsage(auditCtx, auditValue); err != nil {
			return runtimeext.TenantIdentityUsagePage{}, apperror.New(apperror.KindInternal, "backend.action.tenant_identity_usage_audit_failed", err, nil)
		}
		return runtimeext.TenantIdentityUsagePage{NextCursor: nextCursor}, nil
	}
	tenants, err := e.dependencies.TenantActiveResolver.ResolveActive(txCtx, principalmodel.NewSystemScope(principalmodel.SystemScopeInstallation, "map Identity usage to canonical Tenant references"), physicalIDs)
	if err != nil {
		return fail(apperror.KindInternal, "backend.action.tenant_identity_usage_catalog_failed", "error", err)
	}
	if len(tenants) != len(physicalIDs) {
		return fail(apperror.KindForbidden, "backend.action.tenant_identity_usage_tenant_scope_mismatch", "denied", nil)
	}
	result := runtimeext.TenantIdentityUsagePage{Items: make([]runtimeext.TenantIdentityUsageItem, len(page.Items)), NextCursor: nextCursor}
	canonicalCodes := make(map[string]bool, len(page.Items))
	for index, item := range page.Items {
		tenant, ok := tenants[physicalIDs[index]]
		code, displayName := strings.TrimSpace(tenant.CanonicalCode), strings.TrimSpace(tenant.DisplayName)
		if !ok || strings.TrimSpace(tenant.ID) != physicalIDs[index] || code == "" || canonicalCodes[code] {
			return fail(apperror.KindForbidden, "backend.action.tenant_identity_usage_tenant_scope_mismatch", "denied", nil)
		}
		if displayName == "" {
			return fail(apperror.KindInternal, "backend.action.tenant_identity_usage_catalog_failed", "error", nil)
		}
		canonicalCodes[code] = true
		result.Items[index] = runtimeext.TenantIdentityUsageItem{
			TenantCode:        code,
			TenantDisplayName: displayName,
			Accounts: runtimeext.TenantIdentityAccountCounts{
				ActiveHumanAccounts: item.Accounts.ActiveHumanAccounts, ActiveHumanAccountsWithActiveRole: item.Accounts.ActiveHumanAccountsWithActiveRole,
				DisabledHumanAccounts: item.Accounts.DisabledHumanAccounts,
				ServiceAccounts:       item.Accounts.ServiceAccounts, AutomationAccounts: item.Accounts.AutomationAccounts,
			},
		}
	}
	auditValue.Outcome = "success"
	if err := e.auditTenantIdentityUsage(auditCtx, auditValue); err != nil {
		return runtimeext.TenantIdentityUsagePage{}, apperror.New(apperror.KindInternal, "backend.action.tenant_identity_usage_audit_failed", err, nil)
	}
	return result, nil
}

func (e *businessActionExecution) bindTenantIdentityUsage(ctx context.Context) (identitysdk.TenantIdentityUsageAggregate, error) {
	if err := e.validateTenantIdentityUsageRequestIdentity(); err != nil {
		return nil, err
	}
	if e.dependencies.BindTenantIdentityUsage == nil {
		return nil, apperror.New(apperror.KindInternal, "identity.tenant_usage_transaction_required", nil, nil)
	}
	capability, err := e.dependencies.BindTenantIdentityUsage(ctx)
	if err != nil {
		return nil, normalizeIdentityCapabilityError(err, "identity.tenant_usage_transaction_required")
	}
	if capability == nil {
		return nil, apperror.New(apperror.KindInternal, "identity.tenant_usage_transaction_required", nil, nil)
	}
	return capability, nil
}

func (e *businessActionExecution) authorizeTenantIdentityUsage(ctx context.Context) (identitysdk.TenantIdentityUsageAuthorization, error) {
	if err := e.validateTenantIdentityUsageRequestIdentity(); err != nil {
		return identitysdk.TenantIdentityUsageAuthorization{}, err
	}
	if e.dependencies.AuthorizeTenantIdentityUsage == nil {
		return identitysdk.TenantIdentityUsageAuthorization{}, apperror.New(apperror.KindInternal, "identity.tenant_usage_authority_required", nil, nil)
	}
	authorization, err := e.dependencies.AuthorizeTenantIdentityUsage(ctx, strings.TrimSpace(e.requestIdentity.AccessToken))
	if err != nil {
		return identitysdk.TenantIdentityUsageAuthorization{}, normalizeIdentityCapabilityError(err, "identity.tenant_usage_authority_required")
	}
	return authorization, nil
}

func (e *businessActionExecution) validateTenantIdentityUsageRequestIdentity() error {
	if e == nil || strings.TrimSpace(e.requestIdentity.AccessToken) == "" || !e.requestIdentity.Principal.Known ||
		strings.TrimSpace(e.requestIdentity.Principal.TenantID) != strings.TrimSpace(e.invocation.Principal.TenantID) ||
		strings.TrimSpace(e.requestIdentity.Principal.UserID) != strings.TrimSpace(e.invocation.Principal.UserID) ||
		strings.TrimSpace(e.requestIdentity.Principal.AuthorizationRevision) == "" || strings.TrimSpace(e.requestIdentity.Principal.AuthorizationRevision) != strings.TrimSpace(e.invocation.Principal.AuthorizationRevision) {
		return apperror.New(apperror.KindForbidden, "identity.tenant_usage_request_identity_required", nil, nil)
	}
	return nil
}

func (e *businessActionExecution) auditTenantIdentityUsage(ctx context.Context, value TenantIdentityUsageAudit) error {
	if e == nil || e.dependencies.AuditTenantIdentityUsage == nil {
		return errors.New("Tenant identity usage audit is unavailable")
	}
	auditContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), tenantIdentityUsageAuditTimeout)
	defer cancel()
	return e.dependencies.AuditTenantIdentityUsage(auditContext, value)
}

func validTenantIdentityCounts(value identitysdk.TenantIdentityAccountCounts) bool {
	return value.ActiveHumanAccounts >= 0 && value.ActiveHumanAccountsWithActiveRole >= 0 && value.ActiveHumanAccountsWithActiveRole <= value.ActiveHumanAccounts &&
		value.DisabledHumanAccounts >= 0 && value.ServiceAccounts >= 0 && value.AutomationAccounts >= 0
}

func tenantIdentityUsageScopeHash(ids []string) string {
	values := append([]string(nil), ids...)
	sort.Strings(values)
	sum := sha256.Sum256([]byte(strings.Join(values, "\x00")))
	return hex.EncodeToString(sum[:])
}

func tenantIdentityUsageErrorOutcome(err error) string {
	switch apperror.KindOf(err) {
	case apperror.KindBadRequest, apperror.KindForbidden, apperror.KindNotFound, apperror.KindConflict:
		return "denied"
	default:
		return "error"
	}
}
