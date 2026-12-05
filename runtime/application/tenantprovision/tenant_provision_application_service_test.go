package tenantprovision

import (
	"context"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	tenantprovisionmodel "github.com/domainry/domainry-runtime/runtime/domain/tenantprovision/model"
)

func tenantProvisionTenantAdministrator(t *testing.T) principalmodel.Principal {
	t.Helper()
	previous := principalmodel.InstallationTenantID
	principalmodel.InstallationTenantID = "tenant-primary"
	t.Cleanup(func() { principalmodel.InstallationTenantID = previous })
	bundle := &identitysdk.AccessBundle{
		ContractVersion: identitysdk.CurrentPolicyBundleVersion,
		FunctionGrants:  []identitysdk.FunctionGrant{{Resource: "runtime.tenantprovision", Action: "provision_tenant", Effect: identitysdk.EffectAllow}},
		DataPolicies:    []identitysdk.DataPolicy{{Key: "tenant-provision", Resource: "runtime.tenantprovision", Action: "provision_tenant", Effect: identitysdk.EffectAllow}},
	}
	return principalmodel.NewPrincipalFromIdentity(identitysdk.Principal{Known: true, TenantID: "tenant-primary", UserID: "platform-admin", RoleKey: TenantAdministratorRoleKey, AccessBundle: bundle}, "")
}

func validTenantProvisionApplicationRequest() tenantprovisionmodel.Request {
	return tenantprovisionmodel.Request{
		RequestID: "request-1", TenantCode: "tenant-a", TenantName: "Tenant A",
		AdminLoginID: "admin@example.test", AdminName: "Admin",
	}
}

type tenantProvisionRepositoryProbe struct {
	provisionCalls int
	provisionErr   error
}

func (repository *tenantProvisionRepositoryProbe) Provision(context.Context, tenantprovisionmodel.Request) (tenantprovisionmodel.Result, error) {
	repository.provisionCalls++
	return tenantprovisionmodel.Result{TenantID: "tenant-new"}, repository.provisionErr
}

func TestTenantProvisionApplicationServiceMapsAcceptanceFailureToStableCode(t *testing.T) {
	repository := &tenantProvisionRepositoryProbe{provisionErr: tenantprovisionmodel.ErrAcceptanceFailure}
	service := NewTenantProvisionApplicationService(repository)
	principal := tenantProvisionTenantAdministrator(t)
	request := validTenantProvisionApplicationRequest()
	request.RequestID = "secret-request"
	result, err := service.Provision(t.Context(), principal, request)
	if result.TenantID != "" || result.InitialPassword != "" || apperror.CodeOf(err) != "tenant.provision_failed" || apperror.KindOf(err) != apperror.KindInternal {
		t.Fatalf("result=%#v code=%q kind=%q error=%v", result, apperror.CodeOf(err), apperror.KindOf(err), err)
	}
}

func TestTenantProvisionApplicationServiceAuthorizesBeforeRepositoryAccess(t *testing.T) {
	repository := &tenantProvisionRepositoryProbe{}
	service := NewTenantProvisionApplicationService(repository)
	request := validTenantProvisionApplicationRequest()

	if _, err := service.Provision(t.Context(), principalmodel.Principal{}, request); apperror.CodeOf(err) != "auth.permission_denied" {
		t.Fatalf("provision denial=%v", err)
	}
	if repository.provisionCalls != 0 {
		t.Fatalf("denied request reached repository: provision=%d", repository.provisionCalls)
	}

	provisioner := tenantProvisionTenantAdministrator(t)
	if _, err := service.Provision(t.Context(), provisioner, request); err != nil || repository.provisionCalls != 1 {
		t.Fatalf("authorized provision calls=%d err=%v", repository.provisionCalls, err)
	}
}
