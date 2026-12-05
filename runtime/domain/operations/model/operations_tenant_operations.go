package operationsmodel

import "time"

type CrossTenantPurpose string

const (
	CrossTenantReport    CrossTenantPurpose = "report"
	CrossTenantMigration CrossTenantPurpose = "migration"
	CrossTenantSupport   CrossTenantPurpose = "support"
)

type CrossTenantCommand struct {
	ID             string             `json:"id"`
	Purpose        CrossTenantPurpose `json:"purpose"`
	SourceTenantID string             `json:"source_tenant_id"`
	TargetTenantID string             `json:"target_tenant_id"`
	ActorID        string             `json:"actor_id"`
	Reason         string             `json:"reason"`
	Reference      string             `json:"reference"`
	RequestedAt    time.Time          `json:"requested_at"`
	BreakGlass     *BreakGlassGrant   `json:"break_glass,omitempty"`
}

type BreakGlassGrant struct {
	ExpiresAt    time.Time `json:"expires_at"`
	ApproverIDs  []string  `json:"approver_ids"`
	AuditEventID string    `json:"audit_event_id"`
}

type TenantDeletionState string

const (
	TenantDeletionActive         TenantDeletionState = "active"
	TenantDeletionFrozen         TenantDeletionState = "frozen"
	TenantDeletionExported       TenantDeletionState = "exported"
	TenantDeletionRetained       TenantDeletionState = "retained"
	TenantDeletionCleanupPending TenantDeletionState = "cleanup_pending"
	TenantDeletionDeleted        TenantDeletionState = "deleted"
)

type TenantDeletion struct {
	TenantID        string              `json:"tenant_id"`
	State           TenantDeletionState `json:"state"`
	ActorID         string              `json:"actor_id"`
	Reason          string              `json:"reason"`
	Reference       string              `json:"reference"`
	ExportReference string              `json:"export_reference,omitempty"`
	RetentionUntil  time.Time           `json:"retention_until,omitempty"`
	LegalHold       bool                `json:"legal_hold"`
	CleanupEvidence string              `json:"cleanup_evidence,omitempty"`
	UpdatedAt       time.Time           `json:"updated_at"`
}
