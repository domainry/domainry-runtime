package validation

import (
	"errors"
	"strings"
	"testing"

	tenantprovisionmodel "github.com/domainry/domainry-runtime/runtime/domain/tenantprovision/model"
)

func validRequest() tenantprovisionmodel.Request {
	return tenantprovisionmodel.Request{
		RequestID: "request-1", TenantCode: "tenant-one", TenantName: "Tenant One",
		AdminLoginID: "admin@example.com", AdminName: "Administrator",
	}
}

func TestTenantProvisionValidationOwnsCanonicalCodeSyntax(t *testing.T) {
	for _, value := range []string{"ab", "tenant-one", "a" + strings.Repeat("0", 62)} {
		if err := ValidateCanonicalCode(value); err != nil {
			t.Fatalf("valid canonical code %q: %v", value, err)
		}
	}
	for _, value := range []string{"a", "Tenant", "tenant_one", "a" + strings.Repeat("0", 63)} {
		if err := ValidateCanonicalCode(value); !errors.Is(err, tenantprovisionmodel.ErrInvalid) {
			t.Fatalf("invalid canonical code %q: %v", value, err)
		}
	}
	if got := NormalizeCanonicalCode(" Tenant_ONE "); got != "tenant-one" {
		t.Fatalf("normalized canonical code = %q", got)
	}
}

func TestTenantProvisionValidationOwnsTenantRules(t *testing.T) {
	request := NormalizeRequest(validRequest())
	if err := ValidateRequest(request); err != nil {
		t.Fatalf("valid request: %v", err)
	}
	request.TenantCode = "default"
	if err := ValidateRequest(request); !errors.Is(err, tenantprovisionmodel.ErrInvalid) {
		t.Fatalf("reserved Tenant code: %v", err)
	}

}
