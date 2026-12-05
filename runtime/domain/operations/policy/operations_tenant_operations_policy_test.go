package policy

import (
	"testing"
	"time"

	operationsmodel "github.com/domainry/domainry-runtime/runtime/domain/operations/model"
)

func TestCrossTenantOperationsRequireKnownPurposeAndAudit(t *testing.T) {
	now := time.Date(2026, 7, 19, 10, 0, 0, 0, time.UTC)
	for _, purpose := range []operationsmodel.CrossTenantPurpose{operationsmodel.CrossTenantReport, operationsmodel.CrossTenantMigration, operationsmodel.CrossTenantSupport} {
		command := operationsmodel.CrossTenantCommand{ID: "op-1", Purpose: purpose, SourceTenantID: "tenant-a", TargetTenantID: "tenant-b", ActorID: "operator", Reason: "incident recovery", Reference: "INC-42", RequestedAt: now}
		if err := OperationsValidateCrossTenantCommand(command, now); err != nil {
			t.Fatalf("purpose %s rejected: %v", purpose, err)
		}
	}
}

func TestCrossTenantOperationsRejectWildcardAndUncontrolledBreakGlass(t *testing.T) {
	now := time.Date(2026, 7, 19, 10, 0, 0, 0, time.UTC)
	command := operationsmodel.CrossTenantCommand{ID: "op-1", Purpose: operationsmodel.CrossTenantSupport, SourceTenantID: "tenant-a", TargetTenantID: "tenant-b", ActorID: "operator", Reason: "incident", Reference: "INC-42", RequestedAt: now}
	command.TargetTenantID = "*"
	if err := OperationsValidateCrossTenantCommand(command, now); err == nil {
		t.Fatal("tenant wildcard accepted")
	}
	command.TargetTenantID = "tenant-b"
	command.BreakGlass = &operationsmodel.BreakGlassGrant{ExpiresAt: now.Add(30 * time.Minute), ApproverIDs: []string{"approver-a"}, AuditEventID: "audit-1"}
	if err := OperationsValidateCrossTenantCommand(command, now); err == nil {
		t.Fatal("single-approval break-glass accepted")
	}
	command.BreakGlass.ApproverIDs = []string{"approver-a", "approver-b"}
	if err := OperationsValidateCrossTenantCommand(command, now); err != nil {
		t.Fatalf("controlled break-glass rejected: %v", err)
	}
}

func TestTenantDeletionRequiresFreezeExportRetentionAndCleanup(t *testing.T) {
	now := time.Date(2026, 7, 19, 10, 0, 0, 0, time.UTC)
	base := operationsmodel.TenantDeletion{TenantID: "tenant-a", ActorID: "operator", Reason: "tenant closure", Reference: "REQ-42", UpdatedAt: now}
	current := base
	current.State = operationsmodel.TenantDeletionActive
	next := base
	next.State = operationsmodel.TenantDeletionFrozen
	if err := OperationsTransitionTenantDeletion(current, next, now); err != nil {
		t.Fatal(err)
	}
	current, next = next, base
	next.State, next.ExportReference = operationsmodel.TenantDeletionExported, "export://tenant-a/42"
	if err := OperationsTransitionTenantDeletion(current, next, now); err != nil {
		t.Fatal(err)
	}
	current, next = next, base
	next.State, next.RetentionUntil = operationsmodel.TenantDeletionRetained, now.Add(24*time.Hour)
	if err := OperationsTransitionTenantDeletion(current, next, now); err != nil {
		t.Fatal(err)
	}
	current = next
	next = base
	next.State = operationsmodel.TenantDeletionCleanupPending
	if err := OperationsTransitionTenantDeletion(current, next, now); err == nil {
		t.Fatal("cleanup before retention accepted")
	}
	current.RetentionUntil = now.Add(-time.Second)
	if err := OperationsTransitionTenantDeletion(current, next, now); err != nil {
		t.Fatal(err)
	}
	current, next = next, base
	next.State, next.CleanupEvidence = operationsmodel.TenantDeletionDeleted, "purge-report-42"
	if err := OperationsTransitionTenantDeletion(current, next, now); err != nil {
		t.Fatal(err)
	}
}
