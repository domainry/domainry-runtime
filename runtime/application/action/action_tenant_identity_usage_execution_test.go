package action

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	aggregatecontract "github.com/domainry/domainry-runtime/runtime/domain/tenantaggregate/contract"
)

type tenantIdentityUsageStub struct {
	request        identitysdk.TenantIdentityUsageRequest
	resolveRequest identitysdk.TenantIdentityUsageResolveRequest
	resolveCalls   int
	page           identitysdk.TenantIdentityUsagePage
	err            error
}

func (stub *tenantIdentityUsageStub) ListTenantIdentityUsage(_ context.Context, request identitysdk.TenantIdentityUsageRequest) (identitysdk.TenantIdentityUsagePage, error) {
	stub.request = request
	return stub.page, stub.err
}

func (stub *tenantIdentityUsageStub) ResolveTenantIdentityUsage(_ context.Context, request identitysdk.TenantIdentityUsageResolveRequest) (identitysdk.TenantIdentityUsage, error) {
	stub.resolveCalls++
	stub.resolveRequest = request
	if stub.err != nil {
		return identitysdk.TenantIdentityUsage{}, stub.err
	}
	if len(stub.page.Items) == 0 {
		return identitysdk.TenantIdentityUsage{}, nil
	}
	return stub.page.Items[0], nil
}

type tenantActiveResolverStub struct {
	tenants map[string]aggregatecontract.Tenant
	ids     []string
	err     error
}

func (stub *tenantActiveResolverStub) ResolveActive(ctx context.Context, _ principalmodel.SystemScope, ids []string) (map[string]aggregatecontract.Tenant, error) {
	if ctx.Value(actionUnitOfWorkTransactionContextKey{}) != true {
		return nil, errors.New("Tenant scope projection did not use Action transaction")
	}
	stub.ids = append([]string(nil), ids...)
	result := make(map[string]aggregatecontract.Tenant, len(stub.tenants))
	for key, tenant := range stub.tenants {
		result[key] = tenant
	}
	return result, stub.err
}

func (stub *tenantActiveResolverStub) ResolveUsageTenant(ctx context.Context, _ principalmodel.SystemScope, code string, expectedRevision int64) (aggregatecontract.Tenant, error) {
	if ctx.Value(actionUnitOfWorkTransactionContextKey{}) != true {
		return aggregatecontract.Tenant{}, errors.New("exact usage did not use Action transaction")
	}
	if stub.err != nil {
		return aggregatecontract.Tenant{}, stub.err
	}
	for _, tenant := range stub.tenants {
		if tenant.CanonicalCode == code {
			if tenant.Revision != expectedRevision {
				return aggregatecontract.Tenant{}, aggregatecontract.ErrUsageTenantRevisionConflict
			}
			return tenant, nil
		}
	}
	return aggregatecontract.Tenant{}, aggregatecontract.ErrUsageTenantNotFound
}

func tenantIdentityUsageTestExecution(t *testing.T, usage identitysdk.TenantIdentityUsageAggregate, resolver aggregatecontract.ActiveResolver, audits *[]TenantIdentityUsageAudit) *businessActionExecution {
	t.Helper()
	principal := tenantAggregatePrincipal("identity.usage.export")
	principal.UserID = "usage-operator"
	principal.AuthorizationRevision = "authz-1"
	unitOfWork := newActionTestUnitOfWork()
	unitOfWork.claim = actionmodel.ActionExecutionClaimResult{Execution: actionmodel.ActionBusinessExecution{OperationID: "usage-execution-1", LeaseOwner: "test", FencingToken: 1}}
	cursorCodec, err := NewTenantIdentityUsageCursorCodec([]byte("test-tenant-usage-cursor-key"), "installation-a", func() time.Time {
		return time.Date(2026, 9, 6, 0, 0, 0, 0, time.UTC)
	})
	if err != nil {
		t.Fatal(err)
	}
	return &businessActionExecution{
		dependencies: BusinessHandlerExecutionDependencies{
			TenantActiveResolver:      resolver,
			TenantUsageResolver:       resolver.(aggregatecontract.UsageResolver),
			TenantIdentityUsageCursor: cursorCodec,
			AuthorizeTenantIdentityUsage: func(ctx context.Context, accessToken string) (identitysdk.TenantIdentityUsageAuthorization, error) {
				if ctx.Value(actionUnitOfWorkTransactionContextKey{}) == true || accessToken != "trusted-installation-token" {
					t.Fatal("Identity usage authorization was not completed before the Action transaction")
				}
				return identitysdk.TenantIdentityUsageAuthorization{
					InstallationID: "installation-a", ApplicationKey: "nightpos", SubjectID: "usage-operator",
					AuditTenantID: "tenant-hq", PermissionKey: identitysdk.TenantIdentityUsageAggregatePermission,
					AuthorizationRevision: "authz-1", AuthorizationAuditID: "authority-audit-1",
				}, nil
			},
			BindTenantIdentityUsage: func(ctx context.Context) (identitysdk.TenantIdentityUsageAggregate, error) {
				if ctx.Value(actionUnitOfWorkTransactionContextKey{}) != true {
					t.Fatal("Identity usage was not bound to the Action transaction")
				}
				return usage, nil
			},
			AuditTenantIdentityUsage: func(_ context.Context, value TenantIdentityUsageAudit) error {
				*audits = append(*audits, value)
				return nil
			},
		},
		invocation: actionmodel.ActionInvocation{Principal: principal},
		action: definitionmodel.ActionSchema{Key: "identity.usage.export", ObjectKey: "usage_report", EffectSet: &definitionmodel.ActionEffectSet{
			Write: []definitionmodel.ActionObjectEffect{{ObjectKey: "usage_report"}},
		}},
		unitOfWork:       unitOfWork,
		tenantUsageGrant: &runtimeext.TenantIdentityUsageCapability{MaxPageSize: 25},
		requestIdentity: identitysdk.RequestIdentity{
			Principal: identitysdk.Principal{Known: true, TenantID: "tenant-a", UserID: "usage-operator", AuthorizationRevision: "authz-1"}, AccessToken: "trusted-installation-token",
		},
	}
}

func TestTenantIdentityUsageExactResolveReturnsCanonicalCASAndCounts(t *testing.T) {
	usage := &tenantIdentityUsageStub{page: identitysdk.TenantIdentityUsagePage{Items: []identitysdk.TenantIdentityUsage{{
		TenantID: "tenant-physical-a",
		Accounts: identitysdk.TenantIdentityAccountCounts{
			ActiveHumanAccounts: 8, ActiveHumanAccountsWithActiveRole: 6, DisabledHumanAccounts: 2, ServiceAccounts: 1,
		},
	}}}}
	resolver := &tenantActiveResolverStub{tenants: map[string]aggregatecontract.Tenant{
		"tenant-physical-a": {
			ID: "tenant-physical-a", CanonicalCode: "night-tokyo", DisplayName: "Night Tokyo", Status: "active", Revision: 7,
		},
	}}
	audits := []TenantIdentityUsageAudit{}
	execution := tenantIdentityUsageTestExecution(t, usage, resolver, &audits)
	result, err := execution.ResolveTenantIdentityUsage(t.Context(), runtimeext.TenantIdentityUsageResolveRequest{
		TenantCode: "night-tokyo", ExpectedTenantRevision: 7,
	})
	if err != nil {
		t.Fatal(err)
	}
	if usage.resolveRequest.TenantCode != "night-tokyo" || usage.resolveRequest.Authorization.AuthorizationAuditID != "authority-audit-1" || usage.resolveRequest.AccessToken != "" ||
		result.TenantCode != "night-tokyo" || result.TenantDisplayName != "Night Tokyo" || result.TenantStatus != "active" || result.TenantRevision != 7 ||
		result.Accounts.ActiveHumanAccountsWithActiveRole != 6 || len(audits) != 1 || audits[0].Outcome != "success" || audits[0].TenantCount != 1 {
		t.Fatalf("identity_request=%#v result=%#v audits=%#v", usage.resolveRequest, result, audits)
	}
	if strings.Contains(fmt.Sprintf("%#v", result), "tenant-physical-a") {
		t.Fatalf("physical Tenant ID leaked: %#v", result)
	}
	execution.unitOfWork.rollBack(t.Context())
}

func TestTenantIdentityUsageExactResolveRejectsStaleRevisionBeforeCounting(t *testing.T) {
	usage := &tenantIdentityUsageStub{page: identitysdk.TenantIdentityUsagePage{Items: []identitysdk.TenantIdentityUsage{{
		TenantID: "tenant-physical-a", Accounts: identitysdk.TenantIdentityAccountCounts{ActiveHumanAccounts: 8},
	}}}}
	resolver := &tenantActiveResolverStub{tenants: map[string]aggregatecontract.Tenant{
		"tenant-physical-a": {ID: "tenant-physical-a", CanonicalCode: "night-tokyo", Status: "active", Revision: 8},
	}}
	audits := []TenantIdentityUsageAudit{}
	execution := tenantIdentityUsageTestExecution(t, usage, resolver, &audits)
	result, err := execution.ResolveTenantIdentityUsage(t.Context(), runtimeext.TenantIdentityUsageResolveRequest{
		TenantCode: "night-tokyo", ExpectedTenantRevision: 7,
	})
	if apperror.CodeOf(err) != "backend.action.tenant_identity_usage_revision_conflict" || result.TenantCode != "" || usage.resolveCalls != 0 ||
		len(audits) != 1 || audits[0].Outcome != "denied" {
		t.Fatalf("result=%#v error=%v resolve_calls=%d audits=%#v", result, err, usage.resolveCalls, audits)
	}
	execution.unitOfWork.rollBack(t.Context())
}

func TestTenantIdentityUsageMapsIDsToCanonicalCodesInSameActionUoW(t *testing.T) {
	usage := &tenantIdentityUsageStub{page: identitysdk.TenantIdentityUsagePage{
		Items: []identitysdk.TenantIdentityUsage{
			{TenantID: "tenant-physical-a", Accounts: identitysdk.TenantIdentityAccountCounts{ActiveHumanAccounts: 7, ActiveHumanAccountsWithActiveRole: 5, DisabledHumanAccounts: 2, ServiceAccounts: 1}},
			{TenantID: "tenant-physical-b", Accounts: identitysdk.TenantIdentityAccountCounts{ActiveHumanAccounts: 3, ActiveHumanAccountsWithActiveRole: 2, AutomationAccounts: 4}},
		},
		NextCursor: "identity-opaque-next",
	}}
	resolver := &tenantActiveResolverStub{tenants: map[string]aggregatecontract.Tenant{
		"tenant-physical-a": {ID: "tenant-physical-a", CanonicalCode: "tokyo", DisplayName: "Tokyo Night"},
		"tenant-physical-b": {ID: "tenant-physical-b", CanonicalCode: "osaka", DisplayName: "Osaka Night"},
	}}
	audits := []TenantIdentityUsageAudit{}
	execution := tenantIdentityUsageTestExecution(t, usage, resolver, &audits)
	page, err := execution.ListTenantIdentityUsage(t.Context(), runtimeext.TenantIdentityUsageRequest{PageSize: 20})
	if err != nil {
		t.Fatal(err)
	}
	if usage.request.AccessToken != "" || usage.request.Authorization.AuthorizationAuditID != "authority-audit-1" || usage.request.ContractVersion != identitysdk.CurrentTenantIdentityUsageContractVersion || usage.request.ContractHash != identitysdk.CurrentTenantIdentityUsageContractHash || usage.request.PageSize != 20 || usage.request.Cursor != "" {
		t.Fatalf("request=%#v", usage.request)
	}
	if len(page.Items) != 2 || page.Items[0].TenantCode != "tokyo" || page.Items[0].TenantDisplayName != "Tokyo Night" ||
		page.Items[0].Accounts.ActiveHumanAccounts != 7 || page.Items[0].Accounts.ActiveHumanAccountsWithActiveRole != 5 ||
		page.Items[1].TenantCode != "osaka" || page.Items[1].TenantDisplayName != "Osaka Night" ||
		page.NextCursor == "" || page.NextCursor == "identity-opaque-next" || strings.Contains(page.NextCursor, "tenant-physical") {
		t.Fatalf("page=%#v", page)
	}
	if len(resolver.ids) != 2 || len(audits) != 1 || audits[0].Outcome != "success" || audits[0].TenantCount != 2 || audits[0].ScopeSHA256 == "" {
		t.Fatalf("ids=%#v audits=%#v", resolver.ids, audits)
	}
	if _, err := execution.ListTenantIdentityUsage(t.Context(), runtimeext.TenantIdentityUsageRequest{PageSize: 20, Cursor: page.NextCursor}); err != nil || usage.request.Cursor != "identity-opaque-next" {
		t.Fatalf("sealed cursor did not reopen only inside Runtime: request=%#v err=%v", usage.request, err)
	}
	execution.unitOfWork.rollBack(t.Context())
}

func TestTenantIdentityUsageFailsWholePageForUnknownTenantOrAuditFailure(t *testing.T) {
	usage := &tenantIdentityUsageStub{page: identitysdk.TenantIdentityUsagePage{Items: []identitysdk.TenantIdentityUsage{{TenantID: "tenant-physical-a"}, {TenantID: "tenant-unknown"}}}}
	resolver := &tenantActiveResolverStub{tenants: map[string]aggregatecontract.Tenant{"tenant-physical-a": {ID: "tenant-physical-a", CanonicalCode: "tokyo", DisplayName: "Tokyo Night"}}}
	audits := []TenantIdentityUsageAudit{}
	execution := tenantIdentityUsageTestExecution(t, usage, resolver, &audits)
	page, err := execution.ListTenantIdentityUsage(t.Context(), runtimeext.TenantIdentityUsageRequest{})
	if apperror.CodeOf(err) != "backend.action.tenant_identity_usage_tenant_scope_mismatch" || len(page.Items) != 0 || len(audits) != 1 || audits[0].Outcome != "denied" {
		t.Fatalf("page=%#v audits=%#v err=%v", page, audits, err)
	}
	execution.unitOfWork.rollBack(t.Context())

	audits = nil
	execution = tenantIdentityUsageTestExecution(t, &tenantIdentityUsageStub{page: identitysdk.TenantIdentityUsagePage{Items: []identitysdk.TenantIdentityUsage{{TenantID: "tenant-physical-a"}}}}, &tenantActiveResolverStub{tenants: map[string]aggregatecontract.Tenant{"tenant-physical-a": {ID: "tenant-physical-a", CanonicalCode: "tokyo", DisplayName: "Tokyo Night"}}}, &audits)
	execution.dependencies.AuditTenantIdentityUsage = func(context.Context, TenantIdentityUsageAudit) error { return errors.New("audit unavailable") }
	page, err = execution.ListTenantIdentityUsage(t.Context(), runtimeext.TenantIdentityUsageRequest{})
	if apperror.CodeOf(err) != "backend.action.tenant_identity_usage_audit_failed" || len(page.Items) != 0 {
		t.Fatalf("page=%#v err=%v", page, err)
	}
	execution.unitOfWork.rollBack(t.Context())
}
