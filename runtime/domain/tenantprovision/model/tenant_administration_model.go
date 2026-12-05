package tenantprovisionmodel

import "errors"

const (
	TenantStatusActive    = "active"
	TenantStatusSuspended = "suspended"
)

var (
	ErrAdministrationForbidden   = errors.New("tenant administration forbidden")
	ErrAdministrationUnavailable = errors.New("tenant administration unavailable")
	ErrInvalidCursor             = errors.New("tenant catalog cursor invalid")
	ErrRevisionConflict          = errors.New("tenant revision conflict")
	ErrInitialTenantSuspension   = errors.New("initial Tenant cannot be suspended")
)

type CatalogQuery struct {
	PageSize int
	Cursor   string
}

type CatalogEntry struct {
	CanonicalCode string `json:"canonical_code"`
	DisplayName   string `json:"display_name"`
	Status        string `json:"status"`
	Revision      int    `json:"revision"`
}

type CatalogPage struct {
	Items      []CatalogEntry `json:"items"`
	NextCursor string         `json:"next_cursor,omitempty"`
}

type AdministrationActor struct {
	TenantID              string `json:"-"`
	UserID                string `json:"-"`
	RoleKey               string `json:"-"`
	RequestID             string `json:"-"`
	CausationID           string `json:"-"`
	AuthorizationRevision string `json:"-"`
}

type LifecycleRequest struct {
	ExpectedRevision int `json:"expected_revision"`
}

type LifecycleResult struct {
	Tenant          CatalogEntry `json:"tenant"`
	RevokedSessions int          `json:"revoked_sessions"`
	Replayed        bool         `json:"replayed"`
}
