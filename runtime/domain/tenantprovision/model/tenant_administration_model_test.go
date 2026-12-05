package tenantprovisionmodel

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTenantAdministrationJSONOmitsPhysicalIdentity(t *testing.T) {
	payload, err := json.Marshal(struct {
		Actor  AdministrationActor `json:"actor"`
		Result LifecycleResult     `json:"result"`
	}{
		Actor: AdministrationActor{TenantID: "physical-tenant", UserID: "physical-user", RoleKey: "tenant_admin", RequestID: "request-1", AuthorizationRevision: "auth-1"},
		Result: LifecycleResult{Tenant: CatalogEntry{
			CanonicalCode: "tenant-a", DisplayName: "Tenant A", Status: TenantStatusActive, Revision: 2,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	contract := strings.ToLower(string(payload))
	for _, forbidden := range []string{"physical-tenant", "physical-user", "tenant_id", "authorization_revision"} {
		if strings.Contains(contract, forbidden) {
			t.Fatalf("Tenant administration JSON leaked %q: %s", forbidden, payload)
		}
	}
}
