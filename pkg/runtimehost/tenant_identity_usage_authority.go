package runtimehost

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	auditcontract "github.com/domainry/domainry-audit-sdk/contract"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	identitymodulehost "github.com/domainry/domainry-identity-sdk/modulehost"
	"github.com/domainry/domainry-orm/query"
	tenantprovisionvalidation "github.com/domainry/domainry-runtime/runtime/domain/tenantprovision/validation"
	runtimeauditmodule "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/auditmodule"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/tenantprovision"
)

const (
	tenantIdentityUsageAdministratorRole = "tenant_admin"
	tenantIdentityUsageAuditTimeout      = 2 * time.Second
)

type projectIdentityUsageOptions struct {
	ApplicationKey string
	CursorSecret   string
}

type runtimeTenantIdentityUsageAuthority struct {
	mu             sync.RWMutex
	runtime        *database.RuntimeStore
	applicationKey string
	authenticator  identitysdk.PrincipalAuthenticator
}

func newRuntimeTenantIdentityUsageAuthority(store *database.RuntimeStore, applicationKey string) *runtimeTenantIdentityUsageAuthority {
	return &runtimeTenantIdentityUsageAuthority{runtime: store, applicationKey: strings.TrimSpace(applicationKey)}
}

func (authority *runtimeTenantIdentityUsageAuthority) BindAuthenticator(authenticator identitysdk.PrincipalAuthenticator) error {
	if authority == nil || authenticator == nil {
		return fmt.Errorf("Tenant identity usage authenticator is required")
	}
	authority.mu.Lock()
	defer authority.mu.Unlock()
	authority.authenticator = authenticator
	return nil
}

func (authority *runtimeTenantIdentityUsageAuthority) AuthorizeTenantIdentityUsage(ctx context.Context, request identitymodulehost.TenantIdentityUsageAuthorizationRequest) (identitymodulehost.TenantIdentityUsageGrant, error) {
	if authority == nil || authority.runtime == nil || authority.applicationKey == "" {
		return identitymodulehost.TenantIdentityUsageGrant{}, tenantIdentityUsageAuthorityError(identitysdk.ErrorClassInternal, "identity.tenant_usage_authority_unavailable", nil)
	}
	installation, found, err := tenantprovision.LoadInstallation(ctx, authority.runtime)
	if err != nil || !found {
		return identitymodulehost.TenantIdentityUsageGrant{}, tenantIdentityUsageAuthorityError(identitysdk.ErrorClassInternal, "identity.tenant_usage_installation_unavailable", err)
	}
	permissionKey := strings.TrimSpace(request.PermissionKey)
	authority.mu.RLock()
	authenticator := authority.authenticator
	authority.mu.RUnlock()
	var principal identitysdk.Principal
	denialCode := ""
	if permissionKey != identitysdk.TenantIdentityUsageAggregatePermission || strings.TrimSpace(request.AccessToken) == "" || authenticator == nil {
		denialCode = "identity.tenant_usage_authority_denied"
	} else {
		principal, err = authenticator.Authenticate(ctx, strings.TrimSpace(request.AccessToken))
		if err != nil {
			denialCode = "identity.tenant_usage_authentication_failed"
		} else if !principal.Known || strings.TrimSpace(principal.TenantID) != strings.TrimSpace(installation.TenantID) ||
			strings.TrimSpace(principal.RoleKey) != tenantIdentityUsageAdministratorRole || strings.TrimSpace(principal.UserID) == "" || strings.TrimSpace(principal.AuthorizationRevision) == "" {
			denialCode = "identity.tenant_usage_authority_denied"
		}
	}
	outcome := "allowed"
	if denialCode != "" {
		outcome = "denied"
	}
	auditID, auditErr := authority.appendAuthorizationAudit(installation, principal, permissionKey, outcome, denialCode)
	if auditErr != nil {
		return identitymodulehost.TenantIdentityUsageGrant{}, tenantIdentityUsageAuthorityError(identitysdk.ErrorClassInternal, "identity.tenant_usage_authority_audit_failed", auditErr)
	}
	if denialCode != "" {
		return identitymodulehost.TenantIdentityUsageGrant{}, tenantIdentityUsageAuthorityError(identitysdk.ErrorClassForbidden, denialCode, err)
	}
	installationID, err := authority.runtime.InstallationIdentity(ctx)
	if err != nil {
		return identitymodulehost.TenantIdentityUsageGrant{}, tenantIdentityUsageAuthorityError(identitysdk.ErrorClassInternal, "identity.tenant_usage_installation_unavailable", err)
	}
	return identitymodulehost.TenantIdentityUsageGrant{
		InstallationID: installationID, ApplicationKey: authority.applicationKey, SubjectID: strings.TrimSpace(principal.UserID),
		AuditTenantID: strings.TrimSpace(installation.TenantID), PermissionKey: permissionKey,
		AuthorizationRevision: strings.TrimSpace(principal.AuthorizationRevision), AuthorizationAuditID: auditID,
	}, nil
}

func (authority *runtimeTenantIdentityUsageAuthority) ListAuthorizedTenantIdentityUsage(ctx context.Context, grant identitymodulehost.TenantIdentityUsageGrant, request identitymodulehost.TenantIdentityUsageCatalogQuery) (identitymodulehost.TenantIdentityUsageCatalogPage, error) {
	if err := authority.validateGrant(ctx, grant); err != nil {
		return identitymodulehost.TenantIdentityUsageCatalogPage{}, err
	}
	if request.Limit < 1 || request.Limit > identitysdk.TenantIdentityUsageMaxPageSize+1 {
		return identitymodulehost.TenantIdentityUsageCatalogPage{}, tenantIdentityUsageAuthorityError(identitysdk.ErrorClassBadRequest, "identity.tenant_usage_catalog_request_invalid", nil)
	}
	executor := database.ActionExecutionTransaction(ctx)
	if executor == nil {
		return identitymodulehost.TenantIdentityUsageCatalogPage{}, tenantIdentityUsageAuthorityError(identitysdk.ErrorClassInternal, "identity.tenant_usage_transaction_required", nil)
	}
	revision, err := authority.catalogRevision(ctx, executor, grant.InstallationID)
	if err != nil {
		return identitymodulehost.TenantIdentityUsageCatalogPage{}, err
	}
	if expected := strings.TrimSpace(request.ExpectedCatalogRevision); expected != "" && expected != revision {
		return identitymodulehost.TenantIdentityUsageCatalogPage{}, tenantIdentityUsageAuthorityError(identitysdk.ErrorClassConflict, "identity.tenant_usage_catalog_revision_conflict", nil)
	}
	after := strings.TrimSpace(request.AfterTenantID)
	predicate := query.EqualExpressions(query.QualifiedColumn("tenant", "status"), query.Value("active"))
	if after != "" {
		anchorStatement, anchorArguments, anchorErr := query.NewSelectBuilder(authority.runtime.RuntimeRenderer(), "_tenants").Columns("id").Where(query.Equal("tenant_id", after)).Limit(1).Build()
		if anchorErr != nil {
			return identitymodulehost.TenantIdentityUsageCatalogPage{}, tenantIdentityUsageAuthorityError(identitysdk.ErrorClassInternal, "identity.tenant_usage_catalog_unavailable", anchorErr)
		}
		var afterID int64
		if anchorErr = executor.QueryRowContext(ctx, anchorStatement, anchorArguments...).Scan(&afterID); anchorErr != nil {
			return identitymodulehost.TenantIdentityUsageCatalogPage{}, tenantIdentityUsageAuthorityError(identitysdk.ErrorClassBadRequest, "identity.tenant_usage_catalog_request_invalid", anchorErr)
		}
		predicate = query.And(predicate, query.GreaterThanExpressions(query.QualifiedColumn("tenant", "id"), query.Value(afterID)))
	}
	statement, arguments, err := query.NewSelectBuilder(authority.runtime.RuntimeRenderer(), "_tenants").Alias("tenant").
		Columns("tenant_id", "status").Where(predicate).OrderBy(query.Ascending("id")).Limit(request.Limit).Build()
	if err != nil {
		return identitymodulehost.TenantIdentityUsageCatalogPage{}, tenantIdentityUsageAuthorityError(identitysdk.ErrorClassInternal, "identity.tenant_usage_catalog_unavailable", err)
	}
	rows, err := executor.QueryContext(ctx, statement, arguments...)
	if err != nil {
		return identitymodulehost.TenantIdentityUsageCatalogPage{}, tenantIdentityUsageAuthorityError(identitysdk.ErrorClassInternal, "identity.tenant_usage_catalog_unavailable", err)
	}
	defer rows.Close()
	page := identitymodulehost.TenantIdentityUsageCatalogPage{CatalogRevision: revision}
	for rows.Next() {
		var tenantID, status string
		if err := rows.Scan(&tenantID, &status); err != nil {
			return identitymodulehost.TenantIdentityUsageCatalogPage{}, err
		}
		page.Tenants = append(page.Tenants, identitymodulehost.TenantIdentityUsageCatalogEntry{
			TenantID: strings.TrimSpace(tenantID), Status: identitymodulehost.TenantIdentityUsageCatalogStatus(strings.TrimSpace(status)), Known: true, Authorized: true,
		})
	}
	if err := rows.Err(); err != nil {
		return identitymodulehost.TenantIdentityUsageCatalogPage{}, err
	}
	return page, nil
}

func (authority *runtimeTenantIdentityUsageAuthority) ResolveAuthorizedTenantIdentityUsage(ctx context.Context, grant identitymodulehost.TenantIdentityUsageGrant, request identitymodulehost.TenantIdentityUsageCatalogResolve) (identitymodulehost.TenantIdentityUsageCatalogEntry, error) {
	if err := authority.validateGrant(ctx, grant); err != nil {
		return identitymodulehost.TenantIdentityUsageCatalogEntry{}, err
	}
	tenantCode := tenantprovisionvalidation.NormalizeCanonicalCode(request.TenantCode)
	if tenantCode == "" || tenantCode != request.TenantCode || tenantprovisionvalidation.ValidateCanonicalCode(tenantCode) != nil {
		return identitymodulehost.TenantIdentityUsageCatalogEntry{}, tenantIdentityUsageAuthorityError(identitysdk.ErrorClassBadRequest, "identity.tenant_usage_catalog_request_invalid", nil)
	}
	executor := database.ActionExecutionTransaction(ctx)
	if executor == nil {
		return identitymodulehost.TenantIdentityUsageCatalogEntry{}, tenantIdentityUsageAuthorityError(identitysdk.ErrorClassInternal, "identity.tenant_usage_transaction_required", nil)
	}
	statement, arguments, err := query.NewSelectBuilder(authority.runtime.RuntimeRenderer(), "_tenants").Columns("tenant_id", "status").
		Where(query.And(query.Equal("canonical_code", tenantCode), query.Equal("status", "active"))).Limit(1).Build()
	if err != nil {
		return identitymodulehost.TenantIdentityUsageCatalogEntry{}, tenantIdentityUsageAuthorityError(identitysdk.ErrorClassInternal, "identity.tenant_usage_catalog_unavailable", err)
	}
	var resolvedID, status string
	if err := executor.QueryRowContext(ctx, statement, arguments...).Scan(&resolvedID, &status); errors.Is(err, sql.ErrNoRows) {
		return identitymodulehost.TenantIdentityUsageCatalogEntry{}, tenantIdentityUsageAuthorityError(identitysdk.ErrorClassForbidden, "identity.tenant_usage_catalog_scope_denied", nil)
	} else if err != nil {
		return identitymodulehost.TenantIdentityUsageCatalogEntry{}, tenantIdentityUsageAuthorityError(identitysdk.ErrorClassInternal, "identity.tenant_usage_catalog_unavailable", err)
	}
	return identitymodulehost.TenantIdentityUsageCatalogEntry{
		TenantID: strings.TrimSpace(resolvedID), Status: identitymodulehost.TenantIdentityUsageCatalogStatus(strings.TrimSpace(status)), Known: true, Authorized: true,
	}, nil
}

func (authority *runtimeTenantIdentityUsageAuthority) validateGrant(ctx context.Context, grant identitymodulehost.TenantIdentityUsageGrant) error {
	if authority == nil || authority.runtime == nil {
		return tenantIdentityUsageAuthorityError(identitysdk.ErrorClassInternal, "identity.tenant_usage_authority_unavailable", nil)
	}
	installation, found, err := tenantprovision.LoadInstallation(ctx, authority.runtime)
	if err != nil || !found {
		return tenantIdentityUsageAuthorityError(identitysdk.ErrorClassInternal, "identity.tenant_usage_installation_unavailable", err)
	}
	installationID, err := authority.runtime.InstallationIdentity(ctx)
	if err != nil {
		return tenantIdentityUsageAuthorityError(identitysdk.ErrorClassInternal, "identity.tenant_usage_installation_unavailable", err)
	}
	if strings.TrimSpace(grant.InstallationID) != installationID || strings.TrimSpace(grant.ApplicationKey) != authority.applicationKey ||
		strings.TrimSpace(grant.AuditTenantID) != strings.TrimSpace(installation.TenantID) || strings.TrimSpace(grant.PermissionKey) != identitysdk.TenantIdentityUsageAggregatePermission ||
		strings.TrimSpace(grant.SubjectID) == "" || strings.TrimSpace(grant.AuthorizationRevision) == "" || strings.TrimSpace(grant.AuthorizationAuditID) == "" {
		return tenantIdentityUsageAuthorityError(identitysdk.ErrorClassForbidden, "identity.tenant_usage_grant_invalid", nil)
	}
	statement, arguments, err := query.NewTenantSelectBuilder(authority.runtime.RuntimeRenderer(), "_audit_events", installation.TenantID).
		Columns("event", "actor_id", "role_key", "metadata_json").Where(query.Equal("audit_event_id", strings.TrimSpace(grant.AuthorizationAuditID))).Limit(1).Build()
	if err != nil {
		return tenantIdentityUsageAuthorityError(identitysdk.ErrorClassInternal, "identity.tenant_usage_authority_audit_unavailable", err)
	}
	var event, actorID, roleKey, metadataJSON string
	if err := authority.runtime.DB().QueryRowContext(ctx, statement, arguments...).Scan(&event, &actorID, &roleKey, &metadataJSON); err != nil {
		return tenantIdentityUsageAuthorityError(identitysdk.ErrorClassForbidden, "identity.tenant_usage_authority_audit_invalid", err)
	}
	var metadata map[string]any
	if json.Unmarshal([]byte(metadataJSON), &metadata) != nil || event != "identity.tenant_identity_usage.authorize" || strings.TrimSpace(actorID) != strings.TrimSpace(grant.SubjectID) ||
		strings.TrimSpace(roleKey) != tenantIdentityUsageAdministratorRole || metadata["outcome"] != "allowed" || metadata["application_key"] != authority.applicationKey ||
		metadata["principal_snapshot"] != tenantIdentityUsageAuthorizationRevisionDigest(grant.AuthorizationRevision) {
		return tenantIdentityUsageAuthorityError(identitysdk.ErrorClassForbidden, "identity.tenant_usage_authority_audit_invalid", nil)
	}
	return nil
}

func (authority *runtimeTenantIdentityUsageAuthority) catalogRevision(ctx context.Context, executor database.ActionExecutionExecutor, installationID string) (string, error) {
	statement, arguments, err := query.NewSelectBuilder(authority.runtime.RuntimeRenderer(), "_tenants").Alias("tenant").
		Projections(
			query.Project(query.QualifiedColumn("tenant", "tenant_id")), query.Project(query.QualifiedColumn("tenant", "revision")),
		).
		Where(query.EqualExpressions(query.QualifiedColumn("tenant", "status"), query.Value("active"))).OrderBy(query.AscendingExpression(query.QualifiedColumn("tenant", "id"))).Build()
	if err != nil {
		return "", tenantIdentityUsageAuthorityError(identitysdk.ErrorClassInternal, "identity.tenant_usage_catalog_unavailable", err)
	}
	rows, err := executor.QueryContext(ctx, statement, arguments...)
	if err != nil {
		return "", tenantIdentityUsageAuthorityError(identitysdk.ErrorClassInternal, "identity.tenant_usage_catalog_unavailable", err)
	}
	defer rows.Close()
	hash := sha256.New()
	_, _ = hash.Write([]byte("domainry.runtime.tenant-identity-usage.catalog.v1\x00" + strings.TrimSpace(installationID)))
	for rows.Next() {
		var tenantID string
		var tenantRevision int64
		if err := rows.Scan(&tenantID, &tenantRevision); err != nil {
			return "", err
		}
		_, _ = hash.Write([]byte("\x00" + strings.TrimSpace(tenantID) + "\x00" + fmt.Sprint(tenantRevision)))
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func (authority *runtimeTenantIdentityUsageAuthority) appendAuthorizationAudit(installation tenantprovision.Installation, principal identitysdk.Principal, permissionKey, outcome, errorCode string) (string, error) {
	auditCtx, cancel := context.WithTimeout(context.Background(), tenantIdentityUsageAuditTimeout)
	defer cancel()
	event, err := auditcontract.BuildEvent(auditcontract.AppendRequest{
		Family: auditcontract.EventFamilyIdentityGovernance, Event: "identity.tenant_identity_usage.authorize", ObjectKey: "identity.tenant_identity_usage", RecordID: "installation",
		Actor: auditcontract.Actor{
			TenantID: strings.TrimSpace(installation.TenantID), SubjectID: strings.TrimSpace(principal.UserID), RoleKey: strings.TrimSpace(principal.RoleKey),
			Kind: "user", AuthorizationRevision: strings.TrimSpace(principal.AuthorizationRevision),
		},
		Summary: "Authorized Tenant identity usage aggregate",
		Metadata: map[string]any{
			"application_key": authority.applicationKey, "permission_key": permissionKey, "outcome": outcome, "error_code": errorCode,
			"principal_snapshot": tenantIdentityUsageAuthorizationRevisionDigest(principal.AuthorizationRevision),
		},
	}, time.Now())
	if err != nil {
		return "", err
	}
	if err := runtimeauditmodule.NewAuditStoreFromRuntimeStore(authority.runtime).InsertAuditEvent(auditCtx, installation.TenantID, event); err != nil {
		return "", err
	}
	return event.AuditEventID, nil
}

func tenantIdentityUsageAuthorizationRevisionDigest(revision string) string {
	digest := sha256.Sum256([]byte("domainry.runtime.tenant-identity-usage.authorization.v1\x00" + strings.TrimSpace(revision)))
	return hex.EncodeToString(digest[:])
}

func tenantIdentityUsageCursorKey(secret string) []byte {
	digest := sha256.Sum256([]byte("domainry.runtime.tenant-identity-usage.cursor.v1\x00" + strings.TrimSpace(secret)))
	return append([]byte(nil), digest[:]...)
}

func tenantIdentityUsageAuthorityError(class identitysdk.ErrorClass, code string, cause error) error {
	return &identitysdk.Error{Class: class, Code: code, Cause: cause}
}

var _ identitymodulehost.TenantIdentityUsageInstallationAuthority = (*runtimeTenantIdentityUsageAuthority)(nil)
