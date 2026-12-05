package validation

import (
	"regexp"
	"strings"

	tenantprovisionmodel "github.com/domainry/domainry-runtime/runtime/domain/tenantprovision/model"
)

var canonicalCodePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,62}$`)

// NormalizeCanonicalCode returns the canonical representation shared by
// provisioning requests and Tenant administration targets.
func NormalizeCanonicalCode(value string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(value)), "_", "-")
}

// ValidateCanonicalCode applies the Tenant code syntax without applying
// provisioning-only reservations such as the retired "default" code.
func ValidateCanonicalCode(value string) error {
	if !canonicalCodePattern.MatchString(value) {
		return tenantprovisionmodel.ErrInvalid
	}
	return nil
}

// NormalizeRequest canonicalizes a provisioning request before validation,
// idempotency fingerprinting, and persistence.
func NormalizeRequest(request tenantprovisionmodel.Request) tenantprovisionmodel.Request {
	request.RequestID = strings.TrimSpace(request.RequestID)
	request.TenantCode = NormalizeCanonicalCode(request.TenantCode)
	request.TenantName = strings.TrimSpace(request.TenantName)
	request.AdminLoginID = strings.ToLower(strings.TrimSpace(request.AdminLoginID))
	request.AdminName = strings.TrimSpace(request.AdminName)
	return request
}

// ValidateRequest owns the complete provisioning request invariants. Both the
// application boundary and direct host initialization use this domain rule.
func ValidateRequest(request tenantprovisionmodel.Request) error {
	if request.RequestID == "" || ValidateCanonicalCode(request.TenantCode) != nil || strings.EqualFold(request.TenantCode, "default") ||
		request.TenantName == "" ||
		request.AdminLoginID == "" || request.AdminName == "" {
		return tenantprovisionmodel.ErrInvalid
	}
	return nil
}
