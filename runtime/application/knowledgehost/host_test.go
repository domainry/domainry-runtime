package knowledgehost

import (
	"context"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/requestcontext"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	knowledgesdk "github.com/domainry/domainry-knowledge-sdk"
)

type principalResolverFunc func(context.Context, identitysdk.PrincipalResolutionRequest) (identitysdk.PrincipalResolution, error)

func (resolve principalResolverFunc) Resolve(ctx context.Context, request identitysdk.PrincipalResolutionRequest) (identitysdk.PrincipalResolution, error) {
	return resolve(ctx, request)
}

func TestResolveAcceptsIdentityValidatedExternalTenant(t *testing.T) {
	var resolvedRequest identitysdk.PrincipalResolutionRequest
	host := &Host{
		runtimeID: "runtime-a",
		application: identitysdk.ApplicationScope{
			TenantID:       "installation-tenant",
			ApplicationKey: "knowledge",
		},
		principals: principalResolverFunc(func(ctx context.Context, request identitysdk.PrincipalResolutionRequest) (identitysdk.PrincipalResolution, error) {
			resolvedRequest = request
			tenantID := requestcontext.TenantID(ctx)
			principal := identitysdk.Principal{Known: true, TenantID: tenantID, UserID: string(request.SubjectID), RoleKey: request.SessionRoleKey}
			return identitysdk.PrincipalResolution{Principal: principal}, nil
		}),
	}

	principal, err := host.resolve(t.Context(), knowledgesdk.Authority{
		Known: true, RuntimeID: "runtime-a", TenantID: "external-team-tenant", UserID: "user-a", RoleKey: "knowledge_member",
	})
	if err != nil {
		t.Fatalf("resolve external Tenant principal: %v", err)
	}
	if principal.TenantID != "external-team-tenant" || principal.UserID != "user-a" {
		t.Fatalf("unexpected principal: %#v", principal)
	}
	if resolvedRequest.RoleKey != "" || resolvedRequest.SessionRoleKey != "knowledge_member" {
		t.Fatalf("bearer session role must preserve the effective role union: %#v", resolvedRequest)
	}
}

func TestResolveRejectsPrincipalFromDifferentTenant(t *testing.T) {
	host := &Host{
		runtimeID: "runtime-a",
		application: identitysdk.ApplicationScope{
			TenantID:       "installation-tenant",
			ApplicationKey: "knowledge",
		},
		principals: principalResolverFunc(func(context.Context, identitysdk.PrincipalResolutionRequest) (identitysdk.PrincipalResolution, error) {
			return identitysdk.PrincipalResolution{Principal: identitysdk.Principal{Known: true, TenantID: "other-tenant", UserID: "user-a"}}, nil
		}),
	}

	if _, err := host.resolve(t.Context(), knowledgesdk.Authority{
		Known: true, RuntimeID: "runtime-a", TenantID: "external-team-tenant", UserID: "user-a",
	}); err == nil {
		t.Fatal("expected cross-Tenant principal to be denied")
	}
}

func TestAuthorizeKnowledgeLibraryUsesMembershipForResourcesAndIdentityForGlobalCreation(t *testing.T) {
	bundle := identitysdk.AccessBundle{
		ContractVersion:       identitysdk.CurrentPolicyBundleVersion,
		AuthorizationRevision: "knowledge-test",
		ExpiresAt:             time.Now().Add(time.Hour),
		Subject:               identitysdk.Subject{TenantID: "tenant-a", SubjectID: "user-a"},
	}
	host := &Host{
		runtimeID: "runtime-a",
		application: identitysdk.ApplicationScope{
			TenantID:       "tenant-a",
			ApplicationKey: "knowledge",
		},
		principals: principalResolverFunc(func(context.Context, identitysdk.PrincipalResolutionRequest) (identitysdk.PrincipalResolution, error) {
			return identitysdk.PrincipalResolution{
				Principal:    identitysdk.Principal{Known: true, TenantID: "tenant-a", UserID: "user-a"},
				AccessBundle: bundle,
			}, nil
		}),
	}
	authority := knowledgesdk.Authority{Known: true, RuntimeID: "runtime-a", TenantID: "tenant-a", UserID: "user-a"}

	if err := host.AuthorizeKnowledgeLibrary(t.Context(), knowledgesdk.ActionPagesUpdate, knowledgesdk.KnowledgeLibrary{
		ID: "library-a", Kind: "shared", Role: "editor",
	}, authority); err != nil {
		t.Fatalf("resource action should use Knowledge membership instead of a global Identity grant: %v", err)
	}
	if err := host.AuthorizeKnowledgeLibrary(t.Context(), knowledgesdk.ActionLibrariesCreate, knowledgesdk.KnowledgeLibrary{
		Kind: "personal", OwnerUserID: "user-a",
	}, authority); err != nil {
		t.Fatalf("personal library creation should not require a global Identity grant: %v", err)
	}
	if err := host.AuthorizeKnowledgeLibrary(t.Context(), knowledgesdk.ActionLibrariesCreate, knowledgesdk.KnowledgeLibrary{
		Kind: "shared", OwnerUserID: "user-a",
	}, authority); err == nil {
		t.Fatal("shared library creation must require a global Identity grant")
	}
}
