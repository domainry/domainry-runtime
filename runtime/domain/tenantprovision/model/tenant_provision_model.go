package tenantprovisionmodel

import "errors"

var (
	ErrInvalid                = errors.New("tenant provisioning request invalid")
	ErrIdempotencyConflict    = errors.New("tenant provisioning idempotency conflict")
	ErrCodeConflict           = errors.New("tenant canonical code conflict")
	ErrTenantNotFound         = errors.New("tenant not found")
	ErrIdentityUnavailable    = errors.New("embedded Identity tenant bootstrap is unavailable")
	ErrInitializationRequired = errors.New("initial Tenant must be initialized before tenant provisioning")
	ErrAlreadyInitialized     = errors.New("initial Tenant is already initialized")
	// ErrAcceptanceFailure is intentionally stable and contains no generated
	// Tenant, credential, organization, or application-record identity.
	ErrAcceptanceFailure = errors.New("tenant provisioning acceptance failure")
)

type Request struct {
	RequestID                      string         `json:"request_id"`
	TenantCode                     string         `json:"tenant_code"`
	TenantName                     string         `json:"tenant_name"`
	AdminLoginID                   string         `json:"admin_login_id"`
	AdminName                      string         `json:"admin_name"`
	InitialAdminPassword           string         `json:"-"`
	InitialAdminMustChangePassword bool           `json:"-"`
	ApplicationBootstrap           map[string]any `json:"application_bootstrap,omitempty"`
}

type CredentialDeliveryStatus string

const (
	CredentialDelivered                CredentialDeliveryStatus = "delivered"
	CredentialUnavailableResetRequired CredentialDeliveryStatus = "unavailable_reset_required"
)

// Result deliberately omits Runtime's physical Tenant ID and all Identity
// organization/user IDs from JSON. Those values are available only to the
// trusted host during initial binding.
type Result struct {
	CanonicalCode      string                   `json:"canonical_code"`
	AdminLoginID       string                   `json:"admin_login_id"`
	InitialPassword    string                   `json:"initial_password,omitempty"`
	MustChangePassword bool                     `json:"must_change_password"`
	CredentialDelivery CredentialDeliveryStatus `json:"credential_delivery_status"`
	Replayed           bool                     `json:"replayed"`

	TenantID           string `json:"-"`
	CompanyID          string `json:"-"`
	InitialAdminUserID string `json:"-"`
}
