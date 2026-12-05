package runtimehost

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	identitysdk "github.com/domainry/domainry-identity-sdk"
	identitymodulehost "github.com/domainry/domainry-identity-sdk/modulehost"
	"github.com/domainry/domainry-orm/query"
	"github.com/domainry/domainry-runtime/runtime/bootstrap"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/testsupport/auditmodulefixture"
)

type tenantIdentityUsageAuthenticatorStub struct {
	principal identitysdk.Principal
	err       error
}

func (stub tenantIdentityUsageAuthenticatorStub) Authenticate(context.Context, string) (identitysdk.Principal, error) {
	return stub.principal, stub.err
}

func TestRuntimeTenantIdentityUsageAuthorityDurablyAuthorizesThenResolvesCanonicalScopeInsideActionTransaction(t *testing.T) {
	cfg := serverTestConfig()
	cfg.DBPath = filepath.Join(t.TempDir(), "tenant-identity-usage-authority.db")
	store, err := bootstrap.PrepareProjectDatabase(t.Context(), cfg, database.FullRuntimeSchemaCapabilities())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseContext(t.Context()) })
	auditmodulefixture.Bind(t, t.Context(), store)
	seedTenantIdentityUsageAuthorityTenant(t, store, "tenant-installation", "primary", true)
	seedTenantIdentityUsageAuthorityTenant(t, store, "tenant-night", "night-tokyo", false)

	handle := projectIdentityDatabaseHandle(store, cfg.DBPath, nil, projectIdentityUsageOptions{ApplicationKey: "nightpos", CursorSecret: "stable-secret"})
	authority, ok := handle.TenantIdentityUsageAuthority.(*runtimeTenantIdentityUsageAuthority)
	if !ok || len(handle.TenantIdentityUsageCursorKey) != 32 {
		t.Fatalf("handle authority=%T cursor_key_length=%d", handle.TenantIdentityUsageAuthority, len(handle.TenantIdentityUsageCursorKey))
	}
	if err := authority.BindAuthenticator(tenantIdentityUsageAuthenticatorStub{principal: identitysdk.Principal{
		Known: true, TenantID: "tenant-installation", UserID: "usage-admin", RoleKey: tenantIdentityUsageAdministratorRole,
		AuthorizationRevision: "authz-7",
	}}); err != nil {
		t.Fatal(err)
	}
	grant, err := authority.AuthorizeTenantIdentityUsage(t.Context(), identitymodulehost.TenantIdentityUsageAuthorizationRequest{
		AccessToken: "valid-token", PermissionKey: identitysdk.TenantIdentityUsageAggregatePermission,
	})
	if err != nil {
		t.Fatal(err)
	}
	if grant.SubjectID != "usage-admin" || grant.AuditTenantID != "tenant-installation" || grant.AuthorizationAuditID == "" {
		t.Fatalf("grant=%#v", grant)
	}
	var authorizationAudits int
	if err := store.DB().QueryRowContext(t.Context(), `SELECT COUNT(*) FROM _audit_events WHERE tenant_id = ? AND audit_event_id = ? AND event = ?`,
		"tenant-installation", grant.AuthorizationAuditID, "identity.tenant_identity_usage.authorize").Scan(&authorizationAudits); err != nil || authorizationAudits != 1 {
		t.Fatalf("authorization audits=%d err=%v", authorizationAudits, err)
	}
	tx, err := store.RuntimeProfile().BeginWrite(t.Context(), store.DB())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(t.Context())
	txCtx := database.WithActionExecutionTransaction(t.Context(), tx)
	resolved, err := authority.ResolveAuthorizedTenantIdentityUsage(txCtx, grant, identitymodulehost.TenantIdentityUsageCatalogResolve{TenantCode: "night-tokyo"})
	if err != nil {
		t.Fatalf("resolve failed: %#v", err)
	}
	if resolved.TenantID != "tenant-night" || resolved.Status != identitymodulehost.TenantIdentityUsageCatalogActive || !resolved.Known || !resolved.Authorized {
		t.Fatalf("resolved=%#v", resolved)
	}
	page, err := authority.ListAuthorizedTenantIdentityUsage(txCtx, grant, identitymodulehost.TenantIdentityUsageCatalogQuery{Limit: 3})
	if err != nil {
		t.Fatal(err)
	}
	if page.CatalogRevision == "" || len(page.Tenants) != 2 || page.Tenants[0].TenantID != "tenant-installation" || page.Tenants[1].TenantID != "tenant-night" {
		t.Fatalf("page=%#v", page)
	}
	if _, err := authority.ListAuthorizedTenantIdentityUsage(txCtx, grant, identitymodulehost.TenantIdentityUsageCatalogQuery{Limit: 3, ExpectedCatalogRevision: "stale"}); err == nil {
		t.Fatal("stale Tenant catalog revision was accepted")
	}
}

func TestRuntimeTenantIdentityUsageAuthorityDeniesStaffAndHeadquartersAdministratorAndAuditsDecisions(t *testing.T) {
	cfg := serverTestConfig()
	cfg.DBPath = filepath.Join(t.TempDir(), "tenant-identity-usage-denial.db")
	store, err := bootstrap.PrepareProjectDatabase(t.Context(), cfg, database.FullRuntimeSchemaCapabilities())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseContext(t.Context()) })
	auditmodulefixture.Bind(t, t.Context(), store)
	seedTenantIdentityUsageAuthorityTenant(t, store, "tenant-installation", "primary", true)
	authority := newRuntimeTenantIdentityUsageAuthority(store, "nightpos")
	for index, roleKey := range []string{"staff", "headquarters_admin"} {
		if err := authority.BindAuthenticator(tenantIdentityUsageAuthenticatorStub{principal: identitysdk.Principal{
			Known: true, TenantID: "tenant-installation", UserID: roleKey + "-user", RoleKey: roleKey, AuthorizationRevision: fmt.Sprintf("authz-%d", index+2),
		}}); err != nil {
			t.Fatal(err)
		}
		if _, err := authority.AuthorizeTenantIdentityUsage(t.Context(), identitymodulehost.TenantIdentityUsageAuthorizationRequest{
			AccessToken: roleKey + "-token", PermissionKey: identitysdk.TenantIdentityUsageAggregatePermission,
		}); err == nil {
			t.Fatalf("%s Tenant usage was authorized", roleKey)
		}
		var denied int
		if err := store.DB().QueryRowContext(t.Context(), `SELECT COUNT(*) FROM _audit_events WHERE tenant_id = ? AND event = ? AND role_key = ?`,
			"tenant-installation", "identity.tenant_identity_usage.authorize", roleKey).Scan(&denied); err != nil || denied != 1 {
			t.Fatalf("%s denied audits=%d err=%v", roleKey, denied, err)
		}
	}
}

func seedTenantIdentityUsageAuthorityTenant(t *testing.T, store *bootstrap.ProjectDatabase, tenantID, canonicalCode string, initial bool) {
	t.Helper()
	var installationIdentity any
	if initial {
		value, err := store.InstallationIdentity(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		installationIdentity = value
	}
	statement, arguments, err := query.NewInsertBuilder(store.RuntimeRenderer(), "_tenants").
		Columns(
			"tenant_id", "canonical_code", "name", "status", "initial_installation_identity",
			"revision", "created_at", "updated_at",
		).
		Values(tenantID, canonicalCode, canonicalCode, "active", installationIdentity, 1, int64(1788652800000), int64(1788652800000)).Build()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.DB().ExecContext(t.Context(), statement, arguments...); err != nil {
		t.Fatal(err)
	}
}
