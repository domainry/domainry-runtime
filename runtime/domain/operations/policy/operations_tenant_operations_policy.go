package policy

import (
	"fmt"
	"strings"
	"time"

	operationsmodel "github.com/domainry/domainry-runtime/runtime/domain/operations/model"
)

const MaximumBreakGlassDuration = time.Hour

func OperationsValidateCrossTenantCommand(command operationsmodel.CrossTenantCommand, now time.Time) error {
	command.ID = strings.TrimSpace(command.ID)
	command.SourceTenantID = strings.TrimSpace(command.SourceTenantID)
	command.TargetTenantID = strings.TrimSpace(command.TargetTenantID)
	command.ActorID = strings.TrimSpace(command.ActorID)
	command.Reason = strings.TrimSpace(command.Reason)
	command.Reference = strings.TrimSpace(command.Reference)
	switch command.Purpose {
	case operationsmodel.CrossTenantReport, operationsmodel.CrossTenantMigration, operationsmodel.CrossTenantSupport:
	default:
		return fmt.Errorf("operations.cross_tenant_purpose_required")
	}
	if command.ID == "" || command.SourceTenantID == "" || command.TargetTenantID == "" || command.SourceTenantID == command.TargetTenantID {
		return fmt.Errorf("operations.cross_tenant_scope_required")
	}
	if command.SourceTenantID == "*" || command.TargetTenantID == "*" {
		return fmt.Errorf("operations.tenant_wildcard_forbidden")
	}
	if command.ActorID == "" || command.Reason == "" || command.Reference == "" || command.RequestedAt.IsZero() {
		return fmt.Errorf("operations.cross_tenant_audit_context_required")
	}
	if command.BreakGlass != nil {
		if err := OperationsValidateBreakGlass(*command.BreakGlass, command.ActorID, now); err != nil {
			return err
		}
	}
	return nil
}

func OperationsValidateBreakGlass(grant operationsmodel.BreakGlassGrant, actorID string, now time.Time) error {
	if strings.TrimSpace(grant.AuditEventID) == "" || grant.ExpiresAt.IsZero() || !grant.ExpiresAt.After(now) || grant.ExpiresAt.After(now.Add(MaximumBreakGlassDuration)) {
		return fmt.Errorf("operations.break_glass_time_or_audit_required")
	}
	approvers := map[string]struct{}{}
	for _, approverID := range grant.ApproverIDs {
		approverID = strings.TrimSpace(approverID)
		if approverID != "" && approverID != strings.TrimSpace(actorID) {
			approvers[approverID] = struct{}{}
		}
	}
	if len(approvers) < 2 {
		return fmt.Errorf("operations.break_glass_dual_approval_required")
	}
	return nil
}

func OperationsTransitionTenantDeletion(current operationsmodel.TenantDeletion, next operationsmodel.TenantDeletion, now time.Time) error {
	current.TenantID, next.TenantID = strings.TrimSpace(current.TenantID), strings.TrimSpace(next.TenantID)
	if current.TenantID == "" || next.TenantID != current.TenantID || strings.TrimSpace(next.ActorID) == "" || strings.TrimSpace(next.Reason) == "" || strings.TrimSpace(next.Reference) == "" || next.UpdatedAt.IsZero() {
		return fmt.Errorf("operations.tenant_deletion_audit_context_required")
	}
	switch {
	case current.State == operationsmodel.TenantDeletionActive && next.State == operationsmodel.TenantDeletionFrozen:
		return nil
	case current.State == operationsmodel.TenantDeletionFrozen && next.State == operationsmodel.TenantDeletionExported:
		if strings.TrimSpace(next.ExportReference) == "" {
			return fmt.Errorf("operations.tenant_export_evidence_required")
		}
		return nil
	case current.State == operationsmodel.TenantDeletionExported && next.State == operationsmodel.TenantDeletionRetained:
		if next.RetentionUntil.IsZero() || !next.RetentionUntil.After(now) {
			return fmt.Errorf("operations.tenant_retention_window_required")
		}
		return nil
	case current.State == operationsmodel.TenantDeletionRetained && next.State == operationsmodel.TenantDeletionCleanupPending:
		if current.LegalHold || current.RetentionUntil.IsZero() || now.Before(current.RetentionUntil) {
			return fmt.Errorf("operations.tenant_cleanup_blocked_by_retention")
		}
		return nil
	case current.State == operationsmodel.TenantDeletionCleanupPending && next.State == operationsmodel.TenantDeletionDeleted:
		if strings.TrimSpace(next.CleanupEvidence) == "" {
			return fmt.Errorf("operations.tenant_cleanup_evidence_required")
		}
		return nil
	default:
		return fmt.Errorf("operations.tenant_deletion_transition_invalid")
	}
}
