package http

import (
	"net/http"
	"net/http/httptest"
	"testing"

	identitysdk "github.com/domainry/domainry-identity-sdk"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
)

func TestAuthenticatedTenantMustMatchExplicitRequestTarget(t *testing.T) {
	principal := principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: "tenant-a"}}
	for _, test := range []struct {
		name    string
		request *http.Request
		matches bool
	}{
		{name: "implicit target", request: httptest.NewRequest(http.MethodGet, "/records", nil), matches: true},
		{name: "matching header", request: tenantRequest("tenant-a", ""), matches: true},
		{name: "different header", request: tenantRequest("tenant-b", ""), matches: false},
		{name: "matching query", request: tenantRequest("", "tenant-a"), matches: true},
		{name: "different query", request: tenantRequest("", "tenant-b"), matches: false},
		{name: "missing authenticated tenant", request: tenantRequest("tenant-a", ""), matches: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			candidate := principal
			if test.name == "missing authenticated tenant" {
				candidate.TenantID = ""
			}
			if got := authenticatedTenantMatchesRequest(candidate, test.request); got != test.matches {
				t.Fatalf("tenant match=%v want=%v", got, test.matches)
			}
		})
	}
}

func tenantRequest(headerTenantID, queryTenantID string) *http.Request {
	request := httptest.NewRequest(http.MethodGet, "/records?tenant_id="+queryTenantID, nil)
	request.Header.Set("X-Tenant-ID", headerTenantID)
	return request
}
