package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	identitysdk "github.com/domainry/domainry-identity-sdk"
)

type tenantAdmissionProbe struct {
	active   bool
	err      error
	tenantID string
}

func (probe *tenantAdmissionProbe) TenantActive(_ context.Context, tenantID string) (bool, error) {
	probe.tenantID = tenantID
	return probe.active, probe.err
}

func TestAuthenticationMiddlewareRejectsSuspendedTenantFromAuthenticatedPrincipal(t *testing.T) {
	probe := &tenantAdmissionProbe{}
	router := routerWithIdentitySDK(identitysdk.Principal{Known: true, UserID: "staff-a", TenantID: "tenant-suspended"})
	router.tenantAdmission = probe
	mux := http.NewServeMux()
	mux.HandleFunc("GET /records", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	request := httptest.NewRequest(http.MethodGet, "/records", nil)
	request.Header.Set("Authorization", "Bearer token")
	response := httptest.NewRecorder()
	router.withAuth(mux, mux).ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized || probe.tenantID != "tenant-suspended" {
		t.Fatalf("status=%d tenant=%q body=%s", response.Code, probe.tenantID, response.Body.String())
	}
	probe.active = true
	response = httptest.NewRecorder()
	router.withAuth(mux, mux).ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("active Tenant status=%d body=%s", response.Code, response.Body.String())
	}
}
