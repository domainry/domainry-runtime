package deployment

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	deploymentapplication "github.com/domainry/domainry-runtime/runtime/application/deployment"
	deploymentmodel "github.com/domainry/domainry-runtime/runtime/domain/deployment/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	reportmodel "github.com/domainry/domainry-runtime/runtime/domain/report/model"

	"github.com/domainry/domainry-foundation/idempotency"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	reportpersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/report"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/timevalue"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

type contextRuntimeStatusContract interface {
	Ping(context.Context) error
	MigrationStatus(context.Context) (deploymentmodel.MigrationStatus, error)
}

func TestRuntimeStorageReadinessRequiresWritablePostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("RUNTIME_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("RUNTIME_POSTGRES_TEST_DSN is not configured")
	}
	ctx := t.Context()
	store, err := database.OpenContext(ctx, config.Config{
		DatabaseDriver:       "postgres",
		DatabaseDSN:          dsn,
		DatabaseMaxOpenConns: 1,
		DatabaseMaxIdleConns: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	db := store.DB()
	service := deploymentapplication.NewDeploymentRuntimeStatusApplicationService(
		nil, nil, NewRuntimeStatusStore(store), nil, nil, nil, nil,
	)
	if err := service.StorageReadiness(ctx); err != nil {
		t.Fatalf("writable session was not ready: %v", err)
	}
	var originalPID int
	if err := db.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&originalPID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "SET default_transaction_read_only = on"); err != nil {
		t.Fatal(err)
	}
	if err := db.PingContext(ctx); err != nil {
		t.Fatalf("a read-only session should still answer ping: %v", err)
	}
	if err := service.StorageReadiness(ctx); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("expected read-only session to fail readiness, got %v", err)
	}
	if _, err := db.ExecContext(ctx, "RESET default_transaction_read_only"); err != nil {
		t.Fatal(err)
	}
	if err := service.StorageReadiness(ctx); err != nil {
		t.Fatalf("writability restored but storage is not ready: %v", err)
	}
	var recoveredPID int
	if err := db.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&recoveredPID); err != nil {
		t.Fatal(err)
	}
	if recoveredPID != originalPID {
		t.Fatalf("readiness must recover with the same pooled session: original=%d recovered=%d", originalPID, recoveredPID)
	}
}

type recordOperationFixture struct {
	id, tenant, status, key, fingerprint string
	leaseOwner, leaseExpires, expiresAt  string
	errorCode, createdAt, updatedAt      string
	fencingToken                         int64
}

func insertRecordOperationFixture(t *testing.T, store *database.RuntimeStore, value recordOperationFixture) {
	t.Helper()
	if value.key == "" {
		value.key = "key-" + value.id
	}
	if value.fingerprint == "" {
		value.fingerprint = "fingerprint-" + value.id
	}
	if value.fencingToken == 0 {
		value.fencingToken = 1
	}
	statement := store.InsertStatement("_operations", []string{
		"operation_id", "tenant_id", "owner", "kind", "action_key", "resource_type", "resource_id", "idempotency_key", "request_fingerprint", "requested_by", "reason", "reference",
		"status", "status_url", "result_json", "metadata_json", "error_code", "failure_class", "next_action", "related_ids_json", "evidence_json",
		"lease_owner", "lease_expires_at", "fencing_token", "expires_at", "created_at", "started_at", "finished_at", "updated_at",
	})
	if _, err := store.DB().ExecContext(t.Context(), statement,
		value.id, value.tenant, "record", "record.mutation", "create", "customer", "", value.id, value.fingerprint, "admin", "", value.key,
		value.status, "/operations/"+value.id, "{}", `{"response_status":409}`, value.errorCode, "", "", "[]", "[]",
		value.leaseOwner, timevalue.Millis(value.leaseExpires), value.fencingToken, timevalue.Millis(value.expiresAt), timevalue.Millis(value.createdAt), timevalue.Millis(value.createdAt), int64(0), timevalue.Millis(value.updatedAt),
	); err != nil {
		t.Fatal(err)
	}
}

func TestDeploymentStoreTenantIsolationContract(t *testing.T) {
	store := openStoreForGeneratedListTest(t)
	defer store.Close()
	if err := store.EnsureRuntimeSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 7, 19, 18, 0, 0, 0, time.UTC)
	insertReceipt := func(id, tenantID string) {
		t.Helper()
		insertRecordOperationFixture(t, store, recordOperationFixture{id: id, tenant: tenantID, status: string(idempotency.StatusFailedTerminal), errorCode: "failed", expiresAt: now.Add(time.Hour).Format(time.RFC3339Nano), createdAt: now.Format(time.RFC3339Nano), updatedAt: now.Format(time.RFC3339Nano)})
	}
	insertReceipt("receipt-a", "tenant-a")
	insertReceipt("receipt-b", "tenant-b")
	repository := NewRuntimeStatusStore(store)

	statusA, err := repository.IdempotencyOperationalStatus(t.Context(), "tenant-a", now)
	if err != nil || statusA.BacklogTotal != 1 {
		t.Fatalf("tenant A status=%#v err=%v", statusA, err)
	}
	receiptsA, err := repository.ListIdempotencyReceipts(t.Context(), "tenant-a", "", 10)
	if err != nil || len(receiptsA) != 1 || receiptsA[0].OperationID != "receipt-a" || receiptsA[0].TenantID != "tenant-a" {
		t.Fatalf("tenant A receipts=%#v err=%v", receiptsA, err)
	}
	if changed, err := repository.ResetIdempotencyReceipt(t.Context(), "tenant-b", "record", "receipt-a"); err != nil || changed {
		t.Fatalf("cross-tenant reset changed=%v err=%v", changed, err)
	}
	if changed, err := repository.ResetIdempotencyReceipt(t.Context(), "tenant-a", "record", "receipt-a"); err != nil || !changed {
		t.Fatalf("tenant A reset changed=%v err=%v", changed, err)
	}

	if _, err := repository.IdempotencyOperationalStatus(t.Context(), "", now); !errors.Is(err, principalmodel.ErrTenantIDRequired) {
		t.Fatalf("missing tenant status error=%v", err)
	}
	if _, err := repository.ListIdempotencyReceipts(t.Context(), "", "", 10); !errors.Is(err, principalmodel.ErrTenantIDRequired) {
		t.Fatalf("missing tenant list error=%v", err)
	}
	if _, err := repository.RetryIdempotencyReceipt(t.Context(), "", "record", "receipt-a"); !errors.Is(err, principalmodel.ErrTenantIDRequired) {
		t.Fatalf("missing tenant retry error=%v", err)
	}
	if _, err := repository.ResetIdempotencyReceipt(t.Context(), "", "record", "receipt-a"); !errors.Is(err, principalmodel.ErrTenantIDRequired) {
		t.Fatalf("missing tenant reset error=%v", err)
	}
	if _, err := repository.IdempotencyOperationalStatusForSystem(t.Context(), principalmodel.SystemScope{}, now); !errors.Is(err, principalmodel.ErrSystemScopeRequired) {
		t.Fatalf("missing system scope status error=%v", err)
	}
	global, err := repository.IdempotencyOperationalStatusForSystem(t.Context(), principalmodel.NewSystemScope(principalmodel.SystemScopeRuntimeGlobal, "test deployment global status"), now)
	if err != nil || global.BacklogTotal != 2 {
		t.Fatalf("global status=%#v err=%v", global, err)
	}
}

func TestIdempotencyOperationalStatusAggregatesTenantBacklogConflictsAndCleanup(t *testing.T) {
	store := openStoreForGeneratedListTest(t)
	defer store.Close()
	if err := store.EnsureRuntimeSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 7, 19, 16, 0, 0, 0, time.UTC)
	insertReceipt := func(id, tenant, receiptStatus, leaseExpiresAt string) {
		t.Helper()
		insertRecordOperationFixture(t, store, recordOperationFixture{id: id, tenant: tenant, status: receiptStatus, leaseOwner: "worker", leaseExpires: leaseExpiresAt, expiresAt: now.Add(time.Hour).Format(time.RFC3339Nano), createdAt: now.Format(time.RFC3339Nano), updatedAt: now.Format(time.RFC3339Nano)})
	}
	insertReceipt("processing-expired", "tenant-a", string(idempotency.StatusProcessing), now.Add(-time.Minute).Format(time.RFC3339Nano))
	insertReceipt("retryable", "tenant-a", string(idempotency.StatusFailedRetryable), "")
	insertReceipt("other-tenant", "tenant-b", string(idempotency.StatusSucceeded), "")
	store.ObserveIdempotency(t.Context(), "tenant-a", "record.create", idempotency.OutcomeConflict)
	store.ObserveIdempotency(t.Context(), "tenant-b", "record.create", idempotency.OutcomeConflict)
	for index := 0; index < 5; index++ {
		store.ObserveIdempotency(t.Context(), "tenant-a", "record.create", idempotency.OutcomeLeaseLost)
	}
	store.ObserveIdempotency(t.Context(), "tenant-a", "record.create", idempotency.OutcomeDuplicateSideEffect)
	for index := 0; index < 20; index++ {
		store.ObserveIdempotency(t.Context(), "tenant-a", "record.create", idempotency.OutcomeAcquired)
	}
	for index := 0; index < 100; index++ {
		store.ObserveIdempotency(t.Context(), "tenant-a", "record.create", idempotency.OutcomeReplayed)
	}
	leaseInsert := store.InsertStatement("_worker_scopes", []string{"owner", "scope_key", "lease_owner", "lease_expires_at", "fencing_token", "last_started_at", "last_completed_at", "checkpoint", "last_error", "updated_at"})
	if _, err := store.DB().ExecContext(t.Context(), leaseInsert, "idempotency_cleanup", "receipts", "runtime-a", now.Add(time.Minute).UnixMilli(), 9, now.UnixMilli(), int64(0), 3, "", now.UnixMilli()); err != nil {
		t.Fatal(err)
	}

	status, err := NewRuntimeStatusStore(store).IdempotencyOperationalStatus(t.Context(), "tenant-a", now)
	if err != nil {
		t.Fatal(err)
	}
	if status.BacklogTotal != 2 || status.Backlog[string(idempotency.StatusProcessing)] != 1 || status.Backlog[string(idempotency.StatusFailedRetryable)] != 1 {
		t.Fatalf("tenant backlog=%#v total=%d", status.Backlog, status.BacklogTotal)
	}
	if status.Conflicts != 1 || status.ExpiredLeases != 1 {
		t.Fatalf("conflicts=%d expired_leases=%d", status.Conflicts, status.ExpiredLeases)
	}
	firing := map[string]bool{}
	for _, alert := range status.Alerts {
		firing[alert.Key] = alert.Status == "firing"
	}
	for _, key := range []string{"duplicate_side_effect", "lease_lost_spike", "processing_timeout", "replay_rate_high"} {
		if !firing[key] {
			t.Fatalf("expected firing alert %q in %#v", key, status.Alerts)
		}
	}
	if status.Cleanup.State != "running" || status.Cleanup.LeaseOwner != "runtime-a" || status.Cleanup.FencingToken != 9 {
		t.Fatalf("cleanup=%#v", status.Cleanup)
	}
}

func TestIdempotencyCleanupLeasePreventsConcurrentDeletionAndFencesReclaim(t *testing.T) {
	store := openStoreForGeneratedListTest(t)
	defer store.Close()
	if err := store.EnsureRuntimeSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 7, 19, 14, 0, 0, 0, time.UTC)
	insertReceipt := func(id, status string, expiresAt time.Time) {
		t.Helper()
		insertRecordOperationFixture(t, store, recordOperationFixture{id: id, tenant: "tenant-a", status: status, expiresAt: expiresAt.Format(time.RFC3339Nano), createdAt: now.Add(-time.Hour).Format(time.RFC3339Nano), updatedAt: now.Add(-time.Hour).Format(time.RFC3339Nano)})
	}
	insertReceipt("expired-success", "succeeded", now.Add(-time.Minute))
	insertReceipt("expired-processing", "processing", now.Add(-time.Minute))
	insertReceipt("future-success", "succeeded", now.Add(time.Hour))
	leaseInsert := store.InsertStatement("_worker_scopes", []string{"owner", "scope_key", "lease_owner", "lease_expires_at", "fencing_token", "last_started_at", "last_completed_at", "checkpoint", "last_error", "updated_at"})
	if _, err := store.DB().ExecContext(t.Context(), leaseInsert, "idempotency_cleanup", "receipts", "runtime-a", now.Add(time.Minute).UnixMilli(), 7, now.UnixMilli(), int64(0), 0, "", now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	repository := NewRuntimeStatusStore(store)
	blocked, err := repository.RunIdempotencyCleanup(t.Context(), deploymentmodel.IdempotencyCleanupRequest{LeaseOwner: "runtime-b", LeaseTTL: time.Minute, BatchSize: 10, Now: now})
	if err != nil || blocked.Acquired || blocked.Deleted != 0 {
		t.Fatalf("live lease cleanup=%#v err=%v", blocked, err)
	}
	if _, err := store.DB().ExecContext(t.Context(), `UPDATE _worker_scopes SET lease_expires_at = ? WHERE owner = ? AND scope_key = ?`, now.Add(-time.Second).UnixMilli(), "idempotency_cleanup", "receipts"); err != nil {
		t.Fatal(err)
	}
	cleaned, err := repository.RunIdempotencyCleanup(t.Context(), deploymentmodel.IdempotencyCleanupRequest{LeaseOwner: "runtime-b", LeaseTTL: time.Minute, BatchSize: 10, Now: now})
	if err != nil || !cleaned.Acquired || cleaned.Deleted != 1 || cleaned.FencingToken != 8 {
		t.Fatalf("reclaimed cleanup=%#v err=%v", cleaned, err)
	}
	var remaining int
	if err := store.DB().QueryRowContext(t.Context(), `SELECT COUNT(*) FROM _operations WHERE owner = 'record'`).Scan(&remaining); err != nil || remaining != 2 {
		t.Fatalf("remaining=%d err=%v", remaining, err)
	}
}

func TestIdempotencyCleanupRevalidatesEligibilityAfterSelection(t *testing.T) {
	store := openStoreForGeneratedListTest(t)
	defer store.Close()
	if err := store.EnsureRuntimeSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 9, 7, 15, 0, 0, 0, time.UTC)
	insertReceipt := func(id, status string) {
		t.Helper()
		insertRecordOperationFixture(t, store, recordOperationFixture{id: id, tenant: "tenant-a", status: status, expiresAt: now.Add(-time.Minute).Format(time.RFC3339Nano), createdAt: now.Add(-time.Hour).Format(time.RFC3339Nano), updatedAt: now.Add(-time.Hour).Format(time.RFC3339Nano)})
	}
	insertReceipt("selected-then-reclaimed", string(idempotency.StatusFailedRetryable))
	insertReceipt("expired-terminal", string(idempotency.StatusFailedTerminal))

	repository := NewRuntimeStatusStore(store)
	repository.beforeDeleteExpiredReceipts = func() {
		statement := `UPDATE _operations SET status = ?, expires_at = ?, lease_owner = ?, lease_expires_at = ?, fencing_token = fencing_token + 1 WHERE tenant_id = ? AND owner = 'record' AND operation_id = ?`
		if _, err := store.DB().ExecContext(t.Context(), statement, string(idempotency.StatusProcessing), int64(0), "runtime-submit", now.Add(time.Minute).UnixMilli(), "tenant-a", "selected-then-reclaimed"); err != nil {
			t.Fatal(err)
		}
	}
	cleaned, err := repository.RunIdempotencyCleanup(t.Context(), deploymentmodel.IdempotencyCleanupRequest{LeaseOwner: "cleanup-a", LeaseTTL: time.Minute, BatchSize: 10, Now: now})
	if err != nil || cleaned.Deleted != 1 {
		t.Fatalf("cleanup=%+v err=%v", cleaned, err)
	}
	var status string
	var expiresAt int64
	if err = store.DB().QueryRowContext(t.Context(), `SELECT status, expires_at FROM _operations WHERE tenant_id = ? AND owner = 'record' AND operation_id = ?`, "tenant-a", "selected-then-reclaimed").Scan(&status, &expiresAt); err != nil || status != string(idempotency.StatusProcessing) || expiresAt != 0 {
		t.Fatalf("reclaimed receipt status=%q expires_at=%d err=%v", status, expiresAt, err)
	}
	var terminalCount int
	if err = store.DB().QueryRowContext(t.Context(), `SELECT COUNT(*) FROM _operations WHERE tenant_id = ? AND owner = 'record' AND operation_id = ?`, "tenant-a", "expired-terminal").Scan(&terminalCount); err != nil || terminalCount != 0 {
		t.Fatalf("expired terminal count=%d err=%v", terminalCount, err)
	}
}

func TestReportExportPrepareReceiptsAreVisibleAndUseUnifiedCleanup(t *testing.T) {
	store := openStoreForGeneratedListTest(t)
	defer store.Close()
	if err := store.EnsureRuntimeSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 9, 7, 13, 0, 0, 0, time.UTC)
	receipts := reportpersistence.NewReportExportPrepareReceiptStore(store)
	claim, err := receipts.TryBeginReportExportPrepare(t.Context(), reportmodel.ReportExportPrepareClaimRequest{
		Receipt: reportmodel.ReportExportPrepareReceipt{
			TenantID: "tenant-a", RequesterUserID: "requester-a", UseCase: reportmodel.ReportExportPrepareUseCase,
			ReportKey: "revenue", ObjectKey: "customer", AuditID: "audit-a", CallerKey: "private-caller-key",
		},
		RequestFingerprint: "private-request-fingerprint", LeaseOwner: "runtime-a", LeaseTTL: time.Minute, Now: now.Add(-time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := receipts.SaveReportExportPreparePayload(t.Context(), reportmodel.ReportExportPreparePayload{
		TenantID: "tenant-a", OperationID: claim.Receipt.OperationID, PayloadJSON: `{"receipt":"report"}`, BusinessJobKey: "business-a",
		LeaseOwner: claim.Receipt.LeaseOwner, FencingToken: claim.Receipt.FencingToken, Now: now.Add(-time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = receipts.CompleteReportExportPrepare(t.Context(), reportmodel.ReportExportPrepareCompletion{
		TenantID: "tenant-a", OperationID: receipt.OperationID, JobID: "job-a", LeaseOwner: receipt.LeaseOwner,
		FencingToken: receipt.FencingToken, Now: now.Add(-time.Hour), ExpiresAt: now.Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	for index, terminal := range []bool{false, true} {
		claim, claimErr := receipts.TryBeginReportExportPrepare(t.Context(), reportmodel.ReportExportPrepareClaimRequest{
			Receipt: reportmodel.ReportExportPrepareReceipt{
				TenantID: "tenant-a", RequesterUserID: "requester-a", UseCase: reportmodel.ReportExportPrepareUseCase,
				ReportKey: "revenue", ObjectKey: "customer", AuditID: fmt.Sprintf("audit-failure-%d", index), CallerKey: fmt.Sprintf("caller-failure-%d", index),
			},
			RequestFingerprint: fmt.Sprintf("fingerprint-failure-%d", index), LeaseOwner: "runtime-a", LeaseTTL: time.Minute, Now: now.Add(-time.Hour),
		})
		if claimErr != nil {
			t.Fatal(claimErr)
		}
		failureReceipt, saveErr := receipts.SaveReportExportPreparePayload(t.Context(), reportmodel.ReportExportPreparePayload{
			TenantID: "tenant-a", OperationID: claim.Receipt.OperationID, PayloadJSON: fmt.Sprintf(`{"receipt":%q}`, claim.Receipt.OperationID), BusinessJobKey: fmt.Sprintf("business-failure-%d", index),
			LeaseOwner: claim.Receipt.LeaseOwner, FencingToken: claim.Receipt.FencingToken, Now: now.Add(-time.Hour),
		})
		if saveErr != nil {
			t.Fatal(saveErr)
		}
		failure := reportmodel.ReportExportPrepareFailure{
			TenantID: "tenant-a", OperationID: failureReceipt.OperationID, LeaseOwner: failureReceipt.LeaseOwner,
			FencingToken: failureReceipt.FencingToken, ErrorCode: "backend.report.export_failure", Now: now.Add(-time.Hour), ExpiresAt: now.Add(-time.Minute),
		}
		if terminal {
			claimErr = receipts.FailReportExportPrepareTerminal(t.Context(), failure)
		} else {
			claimErr = receipts.FailReportExportPrepareRetryable(t.Context(), failure)
		}
		if claimErr != nil {
			t.Fatal(claimErr)
		}
	}

	statusStore := NewRuntimeStatusStore(store)
	listed, err := statusStore.ListIdempotencyReceipts(t.Context(), "tenant-a", "succeeded", 50)
	if err != nil {
		t.Fatal(err)
	}
	var reportReceipt *idempotency.ReceiptSummary
	for index := range listed {
		if listed[index].Owner == "report" {
			reportReceipt = &listed[index]
			break
		}
	}
	if reportReceipt == nil || reportReceipt.OperationID != receipt.OperationID || reportReceipt.Scope != reportmodel.ReportExportPrepareUseCase ||
		strings.Contains(reportReceipt.IdempotencyKeyHash+reportReceipt.RequestFingerprintHash, "private-") {
		t.Fatalf("listed report receipt=%#v all=%#v", reportReceipt, listed)
	}
	cleaned, err := statusStore.RunIdempotencyCleanup(t.Context(), deploymentmodel.IdempotencyCleanupRequest{LeaseOwner: "cleanup-a", LeaseTTL: time.Minute, BatchSize: 50, Now: now})
	if err != nil || cleaned.Deleted != 3 {
		t.Fatalf("cleanup=%#v err=%v", cleaned, err)
	}
	if _, found, err := receipts.GetReportExportPrepareReceipt(t.Context(), "tenant-a", receipt.OperationID); err != nil || found {
		t.Fatalf("expired report receipt found=%v err=%v", found, err)
	}
	var remaining int
	if err = store.DB().QueryRowContext(t.Context(), `SELECT COUNT(*) FROM _operations WHERE tenant_id = ? AND owner = 'report'`, "tenant-a").Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("remaining report receipts=%d err=%v", remaining, err)
	}
}

func TestRuntimeStatusStoreListsSanitizedReceiptsAndGuardsTransitions(t *testing.T) {
	store := openStoreForGeneratedListTest(t)
	defer store.Close()
	if err := store.EnsureRuntimeSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	now := "2026-07-19T12:00:00Z"
	insertRecordOperationFixture(t, store, recordOperationFixture{id: "receipt-1", tenant: "tenant-a", status: "failed_terminal", key: "raw-private-key", fingerprint: "raw-fingerprint", leaseOwner: "owner-a", leaseExpires: now, fencingToken: 4, expiresAt: now, errorCode: "failed", createdAt: now, updatedAt: now})
	repository := NewRuntimeStatusStore(store)
	receipts, err := repository.ListIdempotencyReceipts(t.Context(), "tenant-a", "", 10)
	if err != nil || len(receipts) != 1 {
		t.Fatalf("receipts=%#v err=%v", receipts, err)
	}
	encoded := receipts[0].IdempotencyKeyHash + receipts[0].RequestFingerprintHash
	if receipts[0].Scope != "record.create" || receipts[0].Status != "failed_terminal" || strings.Contains(encoded, "raw-private-key") || strings.Contains(encoded, "raw-fingerprint") {
		t.Fatalf("unsafe receipt=%#v", receipts[0])
	}
	if changed, err := repository.RetryIdempotencyReceipt(t.Context(), "tenant-a", "record", "receipt-1"); err != nil || changed {
		t.Fatalf("terminal receipt retry changed=%v err=%v", changed, err)
	}
	if changed, err := repository.ResetIdempotencyReceipt(t.Context(), "tenant-b", "record", "receipt-1"); err != nil || changed {
		t.Fatalf("cross-tenant reset changed=%v err=%v", changed, err)
	}
	if changed, err := repository.ResetIdempotencyReceipt(t.Context(), "tenant-a", "record", "receipt-1"); err != nil || !changed {
		t.Fatalf("reset changed=%v err=%v", changed, err)
	}
	if changed, err := repository.RetryIdempotencyReceipt(t.Context(), "tenant-a", "record", "receipt-1"); err != nil || !changed {
		t.Fatalf("retry changed=%v err=%v", changed, err)
	}
	receipts, err = repository.ListIdempotencyReceipts(t.Context(), "tenant-a", "failed_retryable", 10)
	if err != nil || len(receipts) != 1 || receipts[0].FencingToken != 6 {
		t.Fatalf("transitioned receipts=%#v err=%v", receipts, err)
	}
}

func openStoreForGeneratedListTest(t *testing.T) *database.RuntimeStore {
	t.Helper()
	store, err := database.OpenContext(t.Context(), config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "deployment.db")})
	if err != nil {
		t.Fatal(err)
	}
	return store
}

var _ contextRuntimeStatusContract = RuntimeStatusStore{}

func TestRuntimeStatusStoreContractAndCancellation(t *testing.T) {
	store := openStoreForGeneratedListTest(t)
	defer store.Close()
	if err := store.EnsureRuntimeSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	repository := NewRuntimeStatusStore(store)
	if err := repository.Ping(t.Context()); err != nil {
		t.Fatalf("ping: %v", err)
	}
	status, err := repository.MigrationStatus(t.Context())
	if err != nil {
		t.Fatalf("migration status: %v", err)
	}
	if status.Rollback.Mode != "restore_sqlite_backup" || !status.Rollback.RequiresVerifiedBackup {
		t.Fatalf("migration rollback policy=%+v", status.Rollback)
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := repository.Ping(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled ping error=%v", err)
	}
	if _, err := repository.MigrationStatus(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled migration status error=%v", err)
	}
}
