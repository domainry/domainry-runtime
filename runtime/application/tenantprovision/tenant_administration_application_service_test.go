package tenantprovision

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	tenantprovisionmodel "github.com/domainry/domainry-runtime/runtime/domain/tenantprovision/model"
)

type tenantAdministrationRepositoryProbe struct {
	listAfter  string
	listLimit  int
	statusCall int
}

func (probe *tenantAdministrationRepositoryProbe) ListTenantCatalog(_ context.Context, after string, limit int) ([]tenantprovisionmodel.CatalogEntry, bool, error) {
	probe.listAfter, probe.listLimit = after, limit
	return []tenantprovisionmodel.CatalogEntry{{CanonicalCode: "alpha"}}, true, nil
}

func (probe *tenantAdministrationRepositoryProbe) SetTenantStatus(_ context.Context, _ tenantprovisionmodel.AdministrationActor, canonicalCode string, expected int, status, key string) (tenantprovisionmodel.LifecycleResult, error) {
	probe.statusCall++
	return tenantprovisionmodel.LifecycleResult{Tenant: tenantprovisionmodel.CatalogEntry{CanonicalCode: canonicalCode, Status: status, Revision: expected + 1}}, nil
}

func tenantAdministrationPrincipal(t *testing.T, role, tenantID string, permissions ...string) principalmodel.Principal {
	t.Helper()
	previous := principalmodel.InstallationTenantID
	principalmodel.InstallationTenantID = "tenant-initial"
	t.Cleanup(func() { principalmodel.InstallationTenantID = previous })
	bundle := &identitysdk.AccessBundle{ContractVersion: identitysdk.CurrentPolicyBundleVersion}
	for _, permission := range permissions {
		separator := strings.LastIndexByte(permission, '.')
		resource, action := permission[:separator], permission[separator+1:]
		bundle.FunctionGrants = append(bundle.FunctionGrants, identitysdk.FunctionGrant{Resource: identitysdk.ResourceType(resource), Action: identitysdk.Action(action), Effect: identitysdk.EffectAllow})
		bundle.DataPolicies = append(bundle.DataPolicies, identitysdk.DataPolicy{Key: permission, Resource: identitysdk.ResourceType(resource), Action: identitysdk.Action(action), Effect: identitysdk.EffectAllow})
	}
	return principalmodel.NewPrincipalFromIdentity(identitysdk.Principal{
		Known: true, TenantID: tenantID, UserID: "tenant-admin", RoleKey: role, AuthorizationRevision: "auth-1", AccessBundle: bundle,
	}, "request-1")
}

func TestTenantAdministrationApplicationServiceRequiresInstallationTenantAdministratorAndSealsCursor(t *testing.T) {
	now := time.Unix(1000, 0)
	codec, err := NewTenantAdministrationCursorCodec([]byte("tenant-administration-test-key"), "installation-a", func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	probe := &tenantAdministrationRepositoryProbe{}
	service := NewTenantAdministrationApplicationService(probe, codec)
	for _, principal := range []principalmodel.Principal{
		tenantAdministrationPrincipal(t, "staff", "tenant-initial", ListTenantsActionKey),
		tenantAdministrationPrincipal(t, "headquarters_admin", "tenant-initial", ListTenantsActionKey),
		tenantAdministrationPrincipal(t, TenantAdministratorRoleKey, "tenant-other", ListTenantsActionKey),
		tenantAdministrationPrincipal(t, TenantAdministratorRoleKey, "tenant-initial"),
	} {
		if _, err := service.List(t.Context(), principal, tenantprovisionmodel.CatalogQuery{}); apperror.CodeOf(err) != "auth.permission_denied" {
			t.Fatalf("unauthorized principal=%+v err=%v", principal.Principal, err)
		}
	}
	principal := tenantAdministrationPrincipal(t, TenantAdministratorRoleKey, "tenant-initial", ListTenantsActionKey)
	first, err := service.List(t.Context(), principal, tenantprovisionmodel.CatalogQuery{PageSize: 1})
	if err != nil || first.NextCursor == "" || probe.listLimit != 1 {
		t.Fatalf("first=%+v probe=%+v err=%v", first, probe, err)
	}
	if _, err := service.List(t.Context(), principal, tenantprovisionmodel.CatalogQuery{PageSize: 1, Cursor: first.NextCursor + "tampered"}); apperror.CodeOf(err) != "tenant.administration_request_invalid" {
		t.Fatalf("tampered cursor=%v", err)
	}
	second, err := service.List(t.Context(), principal, tenantprovisionmodel.CatalogQuery{PageSize: 1, Cursor: first.NextCursor})
	if err != nil || probe.listAfter != "alpha" || second.NextCursor == "" {
		t.Fatalf("second=%+v after=%q err=%v", second, probe.listAfter, err)
	}
	rotated := principal
	rotated.AuthorizationRevision = "auth-2"
	if _, err := service.List(t.Context(), rotated, tenantprovisionmodel.CatalogQuery{PageSize: 1, Cursor: first.NextCursor}); apperror.CodeOf(err) != "tenant.administration_request_invalid" {
		t.Fatalf("authorization-rotation cursor=%v", err)
	}
	now = now.Add(tenantAdministrationCursorTTL)
	if _, err := service.List(t.Context(), principal, tenantprovisionmodel.CatalogQuery{PageSize: 1, Cursor: first.NextCursor}); apperror.CodeOf(err) != "tenant.administration_request_invalid" {
		t.Fatalf("expired cursor=%v", err)
	}
}

func TestTenantAdministrationApplicationServiceValidatesLifecycleCAS(t *testing.T) {
	probe := &tenantAdministrationRepositoryProbe{}
	service := NewTenantAdministrationApplicationService(probe, nil)
	principal := tenantAdministrationPrincipal(t, TenantAdministratorRoleKey, "tenant-initial", SuspendTenantActionKey)
	if _, err := service.Suspend(t.Context(), principal, "alpha", 1, ""); apperror.CodeOf(err) != "tenant.administration_request_invalid" || probe.statusCall != 0 {
		t.Fatalf("missing idempotency key call=%d err=%v", probe.statusCall, err)
	}
	if _, err := service.Suspend(t.Context(), principal, "alpha", 1, "suspend-1"); err != nil || probe.statusCall != 1 {
		t.Fatalf("valid lifecycle call=%d err=%v", probe.statusCall, err)
	}
}
