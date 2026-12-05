package tenantprovision

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	auditmodel "github.com/domainry/domainry-audit-sdk/contract"
	tenantprovisionapplication "github.com/domainry/domainry-runtime/runtime/application/tenantprovision"
	tenantprovisionmodel "github.com/domainry/domainry-runtime/runtime/domain/tenantprovision/model"
	runtimeauditmodule "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/auditmodule"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
	"github.com/domainry/domainry-runtime/testsupport/auditmodulefixture"
)

func TestTenantAdministrationStoreCatalogLifecycleCASAndRollback(t *testing.T) {
	runtimeStore, err := database.OpenContext(t.Context(), config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "tenant-administration.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtimeStore.CloseContext(context.Background()) })
	if err := runtimeStore.EnsureRuntimeSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	auditmodulefixture.Bind(t, t.Context(), runtimeStore)
	if _, err := runtimeStore.DB().ExecContext(t.Context(), `CREATE TABLE _identity_auth_refresh_tokens (
		tenant_id TEXT NOT NULL, user_id TEXT NOT NULL, session_id TEXT NOT NULL, expires_at INTEGER NOT NULL,
		revoked_at INTEGER, last_used_at INTEGER, updated_at INTEGER NOT NULL
	)`); err != nil {
		t.Fatal(err)
	}
	nowInstant := time.Now().UTC()
	now, nowText := nowInstant.UnixMilli(), nowInstant.Format(time.RFC3339Nano)
	insertTenantAdministrationFixture(t, runtimeStore.DB(), "tenant-initial", "omega", "Initial", "installation-a", now)
	insertTenantAdministrationFixture(t, runtimeStore.DB(), "tenant-target", "alpha", "Target", "", now)
	expires := nowInstant.Add(time.Hour).UnixMilli()
	if _, err := runtimeStore.DB().ExecContext(t.Context(), `INSERT INTO _identity_auth_refresh_tokens(tenant_id,user_id,session_id,expires_at,revoked_at,last_used_at,updated_at) VALUES(?,?,?,?,?,?,?)`, "tenant-target", "staff-a", "session-a", expires, int64(0), int64(0), now); err != nil {
		t.Fatal(err)
	}
	store := NewTenantAdministrationStore(runtimeStore)
	items, more, err := store.ListTenantCatalog(t.Context(), "", 1)
	if err != nil || !more || len(items) != 1 || items[0].CanonicalCode != "alpha" {
		t.Fatalf("catalog items=%+v more=%t err=%v", items, more, err)
	}
	next, more, err := store.ListTenantCatalog(t.Context(), "alpha", 1)
	if err != nil || more || len(next) != 1 || next[0].CanonicalCode != "omega" {
		t.Fatalf("catalog next=%+v more=%t err=%v", next, more, err)
	}

	actor := tenantprovisionmodel.AdministrationActor{TenantID: "tenant-initial", UserID: "admin-a", RoleKey: tenantprovisionapplication.TenantAdministratorRoleKey, RequestID: "request-a", CausationID: "cause-a", AuthorizationRevision: "auth-1"}
	suspended, err := store.SetTenantStatus(t.Context(), actor, "alpha", 1, tenantprovisionmodel.TenantStatusSuspended, "suspend-1")
	if err != nil || suspended.Replayed || suspended.Tenant.Status != tenantprovisionmodel.TenantStatusSuspended || suspended.Tenant.Revision != 2 || suspended.RevokedSessions != 1 {
		t.Fatalf("suspend=%+v err=%v", suspended, err)
	}
	assertTenantAdministrationState(t, runtimeStore.DB(), "tenant-target", "suspended", 2, "session-a", true)
	assertTenantAdministrationEvidence(t, runtimeStore.DB(), 1, 1)
	var operationID, causationID string
	if err := runtimeStore.DB().QueryRowContext(t.Context(), `SELECT operation_id,causation_id FROM _audit_events WHERE event=?`, tenantprovisionapplication.SuspendTenantActionKey).Scan(&operationID, &causationID); err != nil || operationID != mustTenantAdministrationOperationID(t, actor, tenantprovisionapplication.SuspendTenantActionKey, "suspend-1") || causationID != "cause-a" {
		t.Fatalf("tenant administration audit operation=%q causation=%q err=%v", operationID, causationID, err)
	}
	replay, err := store.SetTenantStatus(t.Context(), actor, "alpha", 1, tenantprovisionmodel.TenantStatusSuspended, "suspend-1")
	if err != nil || !replay.Replayed || replay.Tenant.Revision != 2 || replay.RevokedSessions != 1 {
		t.Fatalf("suspend replay=%+v err=%v", replay, err)
	}
	assertTenantAdministrationEvidence(t, runtimeStore.DB(), 1, 1)
	if _, err := store.SetTenantStatus(t.Context(), actor, "alpha", 2, tenantprovisionmodel.TenantStatusSuspended, "suspend-1"); !errors.Is(err, tenantprovisionmodel.ErrIdempotencyConflict) {
		t.Fatalf("fingerprint conflict=%v", err)
	}

	reactivated, err := store.SetTenantStatus(t.Context(), actor, "alpha", 2, tenantprovisionmodel.TenantStatusActive, "reactivate-1")
	if err != nil || reactivated.Tenant.Status != tenantprovisionmodel.TenantStatusActive || reactivated.Tenant.Revision != 3 || reactivated.RevokedSessions != 0 {
		t.Fatalf("reactivate=%+v err=%v", reactivated, err)
	}
	assertTenantAdministrationState(t, runtimeStore.DB(), "tenant-target", "active", 3, "session-a", true)

	if _, err := runtimeStore.DB().ExecContext(t.Context(), `INSERT INTO _identity_auth_refresh_tokens(tenant_id,user_id,session_id,expires_at,revoked_at,last_used_at,updated_at) VALUES(?,?,?,?,?,?,?)`, "tenant-target", "staff-b", "session-b", expires, int64(0), int64(0), now); err != nil {
		t.Fatal(err)
	}
	failingKey := "suspend-audit-failure"
	auditID := mustTenantAdministrationOperationID(t, actor, tenantprovisionapplication.SuspendTenantActionKey, failingKey)
	insertTenantAdministrationAuditCollision(t, runtimeStore, auditID, nowText)
	if _, err := store.SetTenantStatus(t.Context(), actor, "alpha", 3, tenantprovisionmodel.TenantStatusSuspended, failingKey); err == nil {
		t.Fatal("audit failure committed Tenant lifecycle mutation")
	}
	assertTenantAdministrationState(t, runtimeStore.DB(), "tenant-target", "active", 3, "session-b", false)
	if _, err := store.SetTenantStatus(t.Context(), actor, "omega", 1, tenantprovisionmodel.TenantStatusSuspended, "initial-suspend"); !errors.Is(err, tenantprovisionmodel.ErrInitialTenantSuspension) {
		t.Fatalf("initial Tenant suspend=%v", err)
	}
}

func insertTenantAdministrationAuditCollision(t *testing.T, store *database.RuntimeStore, operationID, now string) {
	t.Helper()
	auditID, err := tenantAdministrationAuditEventID(operationID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AppendPreparedAuditWithin(t.Context(), runtimeauditmodule.NewTransaction(store.DB()), auditmodel.AuditEvent{
		AuditEventID: auditID, TenantID: "tenant-target", Family: auditmodel.EventFamilyRuntimeTenant, Event: "existing", ActorID: "test", RoleKey: "test", Summary: "collision", Metadata: map[string]any{"action_key": "collision"}, CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
}

func mustTenantAdministrationOperationID(t *testing.T, actor tenantprovisionmodel.AdministrationActor, actionKey, idempotencyKey string) string {
	t.Helper()
	operationID, err := tenantAdministrationOperationID(actor, actionKey, idempotencyKey)
	if err != nil {
		t.Fatal(err)
	}
	return operationID
}

func insertTenantAdministrationFixture(t *testing.T, db *sql.DB, id, code, name, installationIdentity string, now int64) {
	t.Helper()
	var installation any
	if installationIdentity != "" {
		installation = installationIdentity
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO _tenants(
		tenant_id,canonical_code,name,status,initial_installation_identity,revision,created_at,updated_at
	) VALUES(?,?,?,?,?,?,?,?)`, id, code, name, "active", installation, 1, now, now); err != nil {
		t.Fatal(err)
	}
}

func assertTenantAdministrationState(t *testing.T, db *sql.DB, tenantID, status string, revision int, sessionID string, revoked bool) {
	t.Helper()
	var gotStatus string
	var gotRevision int
	if err := db.QueryRowContext(t.Context(), `SELECT status,revision FROM _tenants WHERE tenant_id=?`, tenantID).Scan(&gotStatus, &gotRevision); err != nil || gotStatus != status || gotRevision != revision {
		t.Fatalf("tenant status=%q revision=%d err=%v", gotStatus, gotRevision, err)
	}
	var revokedAt sql.NullInt64
	if err := db.QueryRowContext(t.Context(), `SELECT revoked_at FROM _identity_auth_refresh_tokens WHERE session_id=?`, sessionID).Scan(&revokedAt); err != nil || (revokedAt.Valid && revokedAt.Int64 != 0) != revoked {
		t.Fatalf("session=%q revoked=%v value=%+v err=%v", sessionID, revoked, revokedAt, err)
	}
}

func assertTenantAdministrationEvidence(t *testing.T, db *sql.DB, audits, receipts int) {
	t.Helper()
	var gotAudits, gotReceipts int
	if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM _audit_events WHERE event=?`, tenantprovisionapplication.SuspendTenantActionKey).Scan(&gotAudits); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM _operations WHERE system_purpose = 'tenant_administration' AND owner = 'tenant' AND kind = 'tenant.administration'`).Scan(&gotReceipts); err != nil {
		t.Fatal(err)
	}
	var legacyTables int
	if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = '_tenant_administration_receipts_v1'`).Scan(&legacyTables); err != nil || legacyTables != 0 {
		t.Fatalf("legacy Tenant administration receipt tables=%d err=%v", legacyTables, err)
	}
	if gotAudits != audits || gotReceipts != receipts {
		t.Fatalf("audits=%d receipts=%d want=%d/%d", gotAudits, gotReceipts, audits, receipts)
	}
}
