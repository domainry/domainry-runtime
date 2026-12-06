package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	identitysdk "github.com/domainry/domainry-identity-sdk"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
)

type projectHTTPAuditEntry struct {
	event     string
	principal principalmodel.Principal
	metadata  map[string]any
}

type projectHTTPAuditProbe struct {
	entries []projectHTTPAuditEntry
}

func (p *projectHTTPAuditProbe) AppendWithMetadata(_ context.Context, _ string, event, _, _ string, principal principalmodel.Principal, _ string, _, _, metadata map[string]any) {
	p.entries = append(p.entries, projectHTTPAuditEntry{event: event, principal: principal, metadata: metadata})
}

func TestProjectHTTPAuthorizationDenialWritesSecurityAudit(t *testing.T) {
	audit := &projectHTTPAuditProbe{}
	router := completeRouterForListenerGroupTests(HTTPRouterConfig{})
	router.projectHTTP = http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		writeError(response, request, http.StatusForbidden, "auth.data_scope_denied")
	})
	router.securityAudit = audit
	router.allowDevAuthHeaders = true
	router.identityAuthorization = routerIdentityAuthorizationStub{principal: principalmodel.Principal{Principal: identitysdk.Principal{
		Known: true, TenantID: "tenant-a", UserID: "developer-a", RoleKey: "engineer",
	}}}

	request := httptest.NewRequest(http.MethodGet, "/api/code/v1/workspaces/workspace-b/connection", nil)
	request.Header.Set("X-User-ID", "developer-a")
	request.Header.Set("X-Role", "engineer")
	response := httptest.NewRecorder()
	router.Routes().ServeHTTP(response, request)

	if response.Code != http.StatusForbidden {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if len(audit.entries) != 1 {
		t.Fatalf("audit entries=%d", len(audit.entries))
	}
	entry := audit.entries[0]
	if entry.event != "project_http_access_denied" || entry.principal.TenantID != principalmodel.InstallationTenantID || entry.principal.UserID != "developer-a" {
		t.Fatalf("audit entry=%+v", entry)
	}
	if entry.metadata["decision"] != "denied" || entry.metadata["source"] != "project_http" || entry.metadata["status"] != http.StatusForbidden || entry.metadata["error_code"] != "auth.data_scope_denied" || entry.metadata["path"] != "/api/code/v1/workspaces/workspace-b/connection" || entry.metadata["method"] != http.MethodGet {
		t.Fatalf("audit metadata=%#v", entry.metadata)
	}
}

func TestProjectHTTPSuccessDoesNotWriteDenialAudit(t *testing.T) {
	audit := &projectHTTPAuditProbe{}
	router := &HTTPRouter{securityAudit: audit}
	handler := router.withProjectHTTPSecurityAudit(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		response.WriteHeader(http.StatusNoContent)
	}))

	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/code/v1/session-index", nil))
	if len(audit.entries) != 0 {
		t.Fatalf("audit entries=%d", len(audit.entries))
	}
}
