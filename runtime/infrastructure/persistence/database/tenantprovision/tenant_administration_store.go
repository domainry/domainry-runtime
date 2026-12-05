package tenantprovision

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	auditmodel "github.com/domainry/domainry-audit-sdk/contract"
	"github.com/domainry/domainry-foundation/entityid"
	sharedoperation "github.com/domainry/domainry-foundation/operation"
	"github.com/domainry/domainry-orm/query"
	tenantprovisionapplication "github.com/domainry/domainry-runtime/runtime/application/tenantprovision"
	tenantprovisionmodel "github.com/domainry/domainry-runtime/runtime/domain/tenantprovision/model"
	tenantprovisionrepository "github.com/domainry/domainry-runtime/runtime/domain/tenantprovision/repository"
	tenantprovisionvalidation "github.com/domainry/domainry-runtime/runtime/domain/tenantprovision/validation"
	runtimeauditmodule "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/auditmodule"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/timevalue"
)

const (
	tenantAdministrationPurpose = "tenant_administration"
	tenantAdministrationOwner   = "tenant"
	tenantAdministrationKind    = "tenant.administration"
)

type TenantAdministrationStore struct{ runtime *database.RuntimeStore }

func NewTenantAdministrationStore(store *database.RuntimeStore) *TenantAdministrationStore {
	return &TenantAdministrationStore{runtime: store}
}

func (store *TenantAdministrationStore) ListTenantCatalog(ctx context.Context, after string, limit int) ([]tenantprovisionmodel.CatalogEntry, bool, error) {
	if store == nil || store.runtime == nil || store.runtime.DB() == nil || limit < 1 || limit > 100 {
		return nil, false, tenantprovisionmodel.ErrAdministrationUnavailable
	}
	predicate := query.NotEqualExpressions(query.QualifiedColumn("tenant", "canonical_code"), query.Value(""))
	if after = strings.TrimSpace(after); after != "" {
		predicate = query.GreaterThanExpressions(query.QualifiedColumn("tenant", "canonical_code"), query.Value(after))
	}
	statement, arguments, err := query.NewSelectBuilder(store.runtime.RuntimeRenderer(), "_tenants").Alias("tenant").
		Projections(tenantCatalogProjections()...).
		Where(predicate).OrderBy(query.AscendingExpression(query.QualifiedColumn("tenant", "canonical_code"))).Limit(limit + 1).Build()
	if err != nil {
		return nil, false, fmt.Errorf("build Tenant administration catalog: %w", err)
	}
	rows, err := store.runtime.DB().QueryContext(ctx, statement, arguments...)
	if err != nil {
		return nil, false, fmt.Errorf("query Tenant administration catalog: %w", err)
	}
	defer rows.Close()
	items := make([]tenantprovisionmodel.CatalogEntry, 0, limit+1)
	for rows.Next() {
		entry, scanErr := scanTenantCatalogEntry(rows)
		if scanErr != nil {
			return nil, false, scanErr
		}
		if validateTenantCatalogEntry(entry) != nil {
			return nil, false, tenantprovisionmodel.ErrAdministrationUnavailable
		}
		items = append(items, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	more := len(items) > limit
	if more {
		items = items[:limit]
	}
	return items, more, nil
}

func (store *TenantAdministrationStore) SetTenantStatus(ctx context.Context, actor tenantprovisionmodel.AdministrationActor, canonicalCode string, expectedRevision int, status, idempotencyKey string) (tenantprovisionmodel.LifecycleResult, error) {
	if store == nil || store.runtime == nil || store.runtime.DB() == nil || (status != tenantprovisionmodel.TenantStatusActive && status != tenantprovisionmodel.TenantStatusSuspended) {
		return tenantprovisionmodel.LifecycleResult{}, tenantprovisionmodel.ErrAdministrationUnavailable
	}
	actionKey := tenantprovisionapplication.SuspendTenantActionKey
	if status == tenantprovisionmodel.TenantStatusActive {
		actionKey = tenantprovisionapplication.ReactivateTenantActionKey
	}
	fingerprint := tenantAdministrationFingerprint(actionKey, canonicalCode, expectedRevision, status)
	operationID, err := tenantAdministrationOperationID(actor, actionKey, idempotencyKey)
	if err != nil {
		return tenantprovisionmodel.LifecycleResult{}, err
	}
	if replay, found, err := store.lifecycleReceipt(ctx, store.runtime.DB(), operationID, fingerprint); found || err != nil {
		return replay, err
	}
	tx, err := store.beginAdministrationTransaction(ctx)
	if err != nil {
		return tenantprovisionmodel.LifecycleResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if replay, found, err := store.lifecycleReceipt(ctx, tx, operationID, fingerprint); found || err != nil {
		return replay, err
	}
	tenantID, initial, before, err := store.tenantForUpdate(ctx, tx, canonicalCode)
	if err != nil {
		return tenantprovisionmodel.LifecycleResult{}, err
	}
	if status == tenantprovisionmodel.TenantStatusSuspended && initial {
		return tenantprovisionmodel.LifecycleResult{}, tenantprovisionmodel.ErrInitialTenantSuspension
	}
	if before.Revision != expectedRevision || before.Status == status {
		return tenantprovisionmodel.LifecycleResult{}, tenantprovisionmodel.ErrRevisionConflict
	}
	if before.Status != tenantprovisionmodel.TenantStatusActive && before.Status != tenantprovisionmodel.TenantStatusSuspended {
		return tenantprovisionmodel.LifecycleResult{}, tenantprovisionmodel.ErrRevisionConflict
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	update, arguments, err := query.NewUpdateBuilder(store.runtime.RuntimeRenderer(), "_tenants").
		Set("status", status).SetExpression("revision", query.Add(query.Column("revision"), query.Value(1))).Set("updated_at", timevalue.Millis(now)).
		Where(query.And(query.Equal("tenant_id", tenantID), query.Equal("revision", expectedRevision), query.Equal("status", before.Status))).Build()
	if err != nil {
		return tenantprovisionmodel.LifecycleResult{}, err
	}
	result, err := tx.ExecContext(ctx, update, arguments...)
	if err != nil {
		return tenantprovisionmodel.LifecycleResult{}, err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return tenantprovisionmodel.LifecycleResult{}, tenantprovisionmodel.ErrRevisionConflict
	}
	revoked := 0
	if status == tenantprovisionmodel.TenantStatusSuspended {
		revoked, err = store.revokeTenantSessions(ctx, tx, tenantID, now)
		if err != nil {
			return tenantprovisionmodel.LifecycleResult{}, err
		}
	}
	after, err := store.tenantEntryByID(ctx, tx, tenantID)
	if err != nil {
		return tenantprovisionmodel.LifecycleResult{}, err
	}
	response := tenantprovisionmodel.LifecycleResult{Tenant: after, RevokedSessions: revoked}
	if err := store.appendAdministrationAudit(ctx, tx, operationID, tenantID, actor, actionKey, canonicalCode,
		map[string]any{"status": before.Status, "revision": before.Revision},
		map[string]any{"status": after.Status, "revision": after.Revision},
		map[string]any{"revoked_sessions": revoked}); err != nil {
		return tenantprovisionmodel.LifecycleResult{}, err
	}
	if err := store.insertReceipt(ctx, tx, actor, operationID, fingerprint, actionKey, tenantID, response, now); err != nil {
		return tenantprovisionmodel.LifecycleResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return tenantprovisionmodel.LifecycleResult{}, err
	}
	return response, nil
}

func (store *TenantAdministrationStore) TenantActive(ctx context.Context, tenantID string) (bool, error) {
	if store == nil || store.runtime == nil || store.runtime.DB() == nil || strings.TrimSpace(tenantID) == "" {
		return false, tenantprovisionmodel.ErrAdministrationUnavailable
	}
	statement, arguments, err := query.NewSelectBuilder(store.runtime.RuntimeRenderer(), "_tenants").Columns("status").Where(query.Equal("tenant_id", strings.TrimSpace(tenantID))).Limit(1).Build()
	if err != nil {
		return false, err
	}
	var status string
	if err := store.runtime.DB().QueryRowContext(ctx, statement, arguments...).Scan(&status); errors.Is(err, sql.ErrNoRows) {
		countStatement, countArguments, buildErr := query.NewSelectBuilder(store.runtime.RuntimeRenderer(), "_tenants").Projections(query.Project(query.CountAll())).Build()
		if buildErr != nil {
			return false, buildErr
		}
		var count int
		if countErr := store.runtime.DB().QueryRowContext(ctx, countStatement, countArguments...).Scan(&count); countErr != nil {
			return false, countErr
		}
		// An uninitialized development/test installation has no Tenant
		// authority to consult yet. Once the catalog exists, unknown physical
		// Tenant identities fail closed.
		return count == 0, nil
	} else if err != nil {
		return false, err
	}
	return strings.TrimSpace(status) == tenantprovisionmodel.TenantStatusActive, nil
}

func (store *TenantAdministrationStore) beginAdministrationTransaction(ctx context.Context) (interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	Commit(context.Context) error
	Rollback(context.Context) error
}, error) {
	if store == nil || store.runtime == nil || store.runtime.DB() == nil {
		return nil, tenantprovisionmodel.ErrAdministrationUnavailable
	}
	return store.runtime.RuntimeProfile().BeginWrite(ctx, store.runtime.DB())
}

type tenantAdministrationTx interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func (store *TenantAdministrationStore) tenantForUpdate(ctx context.Context, tx tenantAdministrationTx, canonicalCode string) (string, bool, tenantprovisionmodel.CatalogEntry, error) {
	builder := query.NewSelectBuilder(store.runtime.RuntimeRenderer(), "_tenants").Columns("tenant_id", "initial_installation_identity").Where(query.Equal("canonical_code", canonicalCode)).Limit(1)
	builder, err := store.runtime.RuntimeProfile().ApplyClaimLock(builder, false)
	if err != nil {
		return "", false, tenantprovisionmodel.CatalogEntry{}, err
	}
	statement, arguments, err := builder.Build()
	if err != nil {
		return "", false, tenantprovisionmodel.CatalogEntry{}, err
	}
	var tenantID string
	var initial sql.NullString
	if err := tx.QueryRowContext(ctx, statement, arguments...).Scan(&tenantID, &initial); errors.Is(err, sql.ErrNoRows) {
		return "", false, tenantprovisionmodel.CatalogEntry{}, tenantprovisionmodel.ErrTenantNotFound
	} else if err != nil {
		return "", false, tenantprovisionmodel.CatalogEntry{}, err
	}
	entry, err := store.tenantEntryByID(ctx, tx, tenantID)
	return tenantID, initial.Valid && strings.TrimSpace(initial.String) != "", entry, err
}

func (store *TenantAdministrationStore) tenantEntryByID(ctx context.Context, tx tenantAdministrationTx, tenantID string) (tenantprovisionmodel.CatalogEntry, error) {
	statement, arguments, err := query.NewSelectBuilder(store.runtime.RuntimeRenderer(), "_tenants").Alias("tenant").
		Projections(tenantCatalogProjections()...).
		Where(query.EqualExpressions(query.QualifiedColumn("tenant", "tenant_id"), query.Value(tenantID))).Limit(1).Build()
	if err != nil {
		return tenantprovisionmodel.CatalogEntry{}, err
	}
	entry, err := scanTenantCatalogEntry(tx.QueryRowContext(ctx, statement, arguments...))
	if errors.Is(err, sql.ErrNoRows) {
		return tenantprovisionmodel.CatalogEntry{}, tenantprovisionmodel.ErrTenantNotFound
	}
	if err != nil {
		return tenantprovisionmodel.CatalogEntry{}, err
	}
	if validateTenantCatalogEntry(entry) != nil {
		return tenantprovisionmodel.CatalogEntry{}, tenantprovisionmodel.ErrAdministrationUnavailable
	}
	return entry, nil
}

type tenantCatalogScanner interface{ Scan(...any) error }

func scanTenantCatalogEntry(scanner tenantCatalogScanner) (tenantprovisionmodel.CatalogEntry, error) {
	var entry tenantprovisionmodel.CatalogEntry
	err := scanner.Scan(
		&entry.CanonicalCode, &entry.DisplayName, &entry.Status, &entry.Revision,
	)
	return entry, err
}

func tenantCatalogProjections() []query.Projection {
	columns := []string{"canonical_code", "name", "status", "revision"}
	result := make([]query.Projection, 0, len(columns))
	for _, column := range columns {
		result = append(result, query.Project(query.QualifiedColumn("tenant", column)))
	}
	return result
}

func validateTenantCatalogEntry(entry tenantprovisionmodel.CatalogEntry) error {
	if tenantprovisionvalidation.ValidateCanonicalCode(entry.CanonicalCode) != nil || strings.TrimSpace(entry.DisplayName) == "" || entry.Revision < 1 ||
		(entry.Status != tenantprovisionmodel.TenantStatusActive && entry.Status != tenantprovisionmodel.TenantStatusSuspended) {
		return tenantprovisionmodel.ErrAdministrationUnavailable
	}
	return nil
}

func (store *TenantAdministrationStore) revokeTenantSessions(ctx context.Context, tx tenantAdministrationTx, tenantID, now string) (int, error) {
	statement, arguments, err := query.NewSelectBuilder(store.runtime.RuntimeRenderer(), "_identity_auth_refresh_tokens").Columns("session_id", "expires_at").
		Where(query.And(query.Equal("tenant_id", tenantID), query.Equal("revoked_at", int64(0)))).Build()
	if err != nil {
		return 0, err
	}
	rows, err := tx.QueryContext(ctx, statement, arguments...)
	if err != nil {
		return 0, err
	}
	active := map[string]bool{}
	revokedAt, err := time.Parse(time.RFC3339Nano, now)
	if err != nil {
		rows.Close()
		return 0, err
	}
	for rows.Next() {
		var sessionID string
		var expiresAt int64
		if err := rows.Scan(&sessionID, &expiresAt); err != nil {
			rows.Close()
			return 0, err
		}
		expires := time.UnixMilli(expiresAt).UTC()
		if expires.After(revokedAt) {
			active[strings.TrimSpace(sessionID)] = true
		}
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	update, arguments, err := query.NewUpdateBuilder(store.runtime.RuntimeRenderer(), "_identity_auth_refresh_tokens").
		Set("revoked_at", timevalue.Millis(now)).Set("last_used_at", timevalue.Millis(now)).Set("updated_at", timevalue.Millis(now)).
		Where(query.And(query.Equal("tenant_id", tenantID), query.Equal("revoked_at", int64(0)))).Build()
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, update, arguments...); err != nil {
		return 0, err
	}
	return len(active), nil
}

func (store *TenantAdministrationStore) appendAdministrationAudit(ctx context.Context, tx tenantAdministrationTx, id, tenantID string, actor tenantprovisionmodel.AdministrationActor, actionKey, canonicalCode string, before, after, metadata map[string]any) error {
	metadata["action_key"] = actionKey
	metadata["request_id"] = actor.RequestID
	metadata["authorization_revision"] = actor.AuthorizationRevision
	auditEventID, err := tenantAdministrationAuditEventID(id)
	if err != nil {
		return err
	}
	event := auditmodel.AuditEvent{
		AuditEventID: auditEventID, TenantID: tenantID, Event: actionKey, ObjectKey: "tenant", RecordID: canonicalCode,
		OperationID: id, CausationID: strings.TrimSpace(actor.CausationID),
		Family:  auditmodel.EventFamilyRuntimeTenant,
		ActorID: actor.UserID, RoleKey: actor.RoleKey, Summary: "Governed Tenant administration",
		Before: before, After: after, Metadata: metadata, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}
	return store.runtime.AppendPreparedAuditWithin(ctx, runtimeauditmodule.NewTransaction(tx), event)
}

func (store *TenantAdministrationStore) lifecycleReceipt(ctx context.Context, executor tenantAdministrationTx, id, fingerprint string) (tenantprovisionmodel.LifecycleResult, bool, error) {
	var raw string
	found, err := store.receiptJSON(ctx, executor, id, fingerprint, &raw)
	if !found || err != nil {
		return tenantprovisionmodel.LifecycleResult{}, found, err
	}
	var result tenantprovisionmodel.LifecycleResult
	if database.UnmarshalTimeJSON([]byte(raw), &result) != nil {
		return tenantprovisionmodel.LifecycleResult{}, true, tenantprovisionmodel.ErrAdministrationUnavailable
	}
	result.Replayed = true
	return result, true, nil
}

func (store *TenantAdministrationStore) receiptJSON(ctx context.Context, executor tenantAdministrationTx, id, fingerprint string, result *string) (bool, error) {
	if store == nil || store.runtime == nil || executor == nil {
		return false, tenantprovisionmodel.ErrAdministrationUnavailable
	}
	record, found, err := sharedoperation.NewSQLStore(store.runtime.DB(), store.runtime.RuntimeRenderer()).GetRecord(
		sharedoperation.WithExecutor(ctx, executor),
		sharedoperation.RecordFilter{SystemPurpose: tenantAdministrationPurpose, OperationID: id, Owner: tenantAdministrationOwner, Kind: tenantAdministrationKind},
	)
	if err != nil || !found {
		return false, err
	}
	if record.RequestFingerprint != fingerprint {
		return true, tenantprovisionmodel.ErrIdempotencyConflict
	}
	*result = string(record.ResultJSON)
	return true, nil
}

func (store *TenantAdministrationStore) insertReceipt(ctx context.Context, tx tenantAdministrationTx, actor tenantprovisionmodel.AdministrationActor, id, fingerprint, actionKey, tenantID string, result any, now string) error {
	payload, err := database.MarshalTimeJSON(result)
	if err != nil {
		return err
	}
	metadata, err := database.MarshalTimeJSON(map[string]string{"role_key": actor.RoleKey, "authorization_revision": actor.AuthorizationRevision})
	if err != nil {
		return err
	}
	related, _ := database.MarshalTimeJSON([]string{tenantID})
	auditEventID, err := tenantAdministrationAuditEventID(id)
	if err != nil {
		return err
	}
	evidence, _ := database.MarshalTimeJSON([]string{auditEventID})
	inserted, err := sharedoperation.NewSQLStore(store.runtime.DB(), store.runtime.RuntimeRenderer()).InsertRecord(
		sharedoperation.WithExecutor(ctx, tx),
		sharedoperation.Record{
			OperationID: id, SystemPurpose: tenantAdministrationPurpose, Owner: tenantAdministrationOwner, Kind: tenantAdministrationKind,
			ActionKey: actionKey, ResourceType: "tenant", ResourceID: tenantID, IdempotencyKey: id,
			RequestFingerprint: fingerprint, RequestedBy: actor.UserID, Reason: "Governed Tenant administration", Reference: actor.RequestID,
			Status: "succeeded", StatusURL: "/operations/" + id, ResultJSON: payload, MetadataJSON: metadata,
			RelatedIDsJSON: related, EvidenceJSON: evidence,
			CreatedAt: now, StartedAt: now, FinishedAt: now, UpdatedAt: now,
		},
	)
	if err != nil {
		return err
	}
	if !inserted {
		return fmt.Errorf("tenant administration receipt was not inserted")
	}
	return nil
}

func tenantAdministrationOperationID(actor tenantprovisionmodel.AdministrationActor, actionKey, idempotencyKey string) (string, error) {
	digest := sha256.Sum256([]byte(strings.Join([]string{"tenant-administration-v1", actor.TenantID, actor.UserID, actionKey, strings.TrimSpace(idempotencyKey)}, "\x00")))
	return entityid.Derive("op", "runtime.tenant-administration", hex.EncodeToString(digest[:]))
}

func tenantAdministrationAuditEventID(operationID string) (string, error) {
	return entityid.Derive("audevt", "runtime.tenant-administration", operationID)
}

func tenantAdministrationFingerprint(values ...any) string {
	payload, _ := database.MarshalTimeJSON(values)
	digest := sha256.Sum256(payload)
	return hex.EncodeToString(digest[:])
}

var _ tenantprovisionrepository.TenantAdministrationRepository = (*TenantAdministrationStore)(nil)
