package publicationhandoff

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	publicationmodel "github.com/domainry/domainry-runtime/runtime/domain/publication/model"
	publicationrepository "github.com/domainry/domainry-runtime/runtime/domain/publication/repository"
	"strings"
	"time"

	"github.com/domainry/domainry-foundation/entityid"
	"github.com/domainry/domainry-foundation/idempotency"
	"github.com/domainry/domainry-foundation/mutation"
	"github.com/domainry/domainry-foundation/requestcontext"
	"github.com/domainry/domainry-foundation/telemetry"
	"github.com/domainry/domainry-orm/query"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/timevalue"
	"github.com/domainry/domainry-runtime/runtime/monitoringmodel"
)

type PublicationStore struct {
	store *database.RuntimeStore
	db    *sql.DB
}

func NewPublicationStore(store *database.RuntimeStore) PublicationStore {
	return PublicationStore{store: store, db: store.DB()}
}

func (s PublicationStore) GetOutbox(ctx context.Context, tenantID, id string) (publicationmodel.Message, bool, error) {
	tenantID, err := publicationTenantID(tenantID)
	if err != nil {
		return publicationmodel.Message{}, false, err
	}
	queryValue, args, err := query.NewTenantSelectBuilder(s.store.SQLRenderer, "_publication_outbox", tenantID).Columns(publicationColumns...).Where(publicationPredicate(query.Equal("message_id", strings.TrimSpace(id)))).Build()
	if err != nil {
		return publicationmodel.Message{}, false, err
	}
	message, err := scanPublication(s.db.QueryRowContext(ctx, queryValue, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return publicationmodel.Message{}, false, nil
	}
	return message, err == nil, err
}
func (s PublicationStore) ListOutbox(ctx context.Context, tenantID, connectorKey, status string, limit int) ([]publicationmodel.Message, error) {
	tenantID, err := publicationTenantID(tenantID)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	predicates := []query.Predicate{query.Equal("publication_type", "integration.connector")}
	if connectorKey = strings.TrimSpace(connectorKey); connectorKey != "" {
		predicates = append(predicates, query.Equal("connector_key", connectorKey))
	}
	if status = strings.TrimSpace(status); status != "" {
		predicates = append(predicates, query.Equal("status", status))
	}
	queryValue, args, err := query.NewTenantSelectBuilder(s.store.SQLRenderer, "_publication_outbox", tenantID).Columns(publicationColumns...).Where(query.And(predicates...)).OrderBy(query.Descending("created_at"), query.Descending("id")).Limit(limit).Build()
	if err != nil {
		return nil, fmt.Errorf("build Runtime publication query: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, queryValue, args...)
	if err != nil {
		return nil, fmt.Errorf("list Runtime publications: %w", err)
	}
	defer rows.Close()
	values := []publicationmodel.Message{}
	for rows.Next() {
		value, scanErr := scanPublication(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		values = append(values, value)
	}
	return values, rows.Err()
}
func (s PublicationStore) InsertOutbox(ctx context.Context, tenantID string, value publicationmodel.Message) (publicationmodel.Message, error) {
	tenantID, err := publicationTenantID(tenantID)
	if err != nil {
		return publicationmodel.Message{}, err
	}
	if embedded := strings.TrimSpace(value.TenantID); embedded != "" && embedded != tenantID {
		return publicationmodel.Message{}, fmt.Errorf("Runtime publication tenant mismatch")
	}
	value.TenantID = tenantID
	value.ConnectorKey, value.ConnectionKey, value.Operation = strings.TrimSpace(value.ConnectorKey), strings.TrimSpace(value.ConnectionKey), strings.TrimSpace(value.Operation)
	value.RequestRef, value.DedupKey = strings.TrimSpace(value.RequestRef), strings.TrimSpace(value.DedupKey)
	if value.DedupKey == "" {
		value.DedupKey = value.RequestRef
	}
	if value.DedupKey == "" {
		return publicationmodel.Message{}, fmt.Errorf("Runtime publication deduplication identity is required")
	}
	fingerprint, err := idempotency.Fingerprint(idempotency.FingerprintInput{
		UseCase: "runtime.publication.enqueue", ResourceType: "outbox", TargetID: value.ConnectorKey + ":" + value.ConnectionKey + ":" + value.Operation,
		Payload: map[string]any{"payload": telemetry.ApplicationPayload(value.Payload), "event_id": value.EventID, "request_ref": value.RequestRef},
	})
	if err != nil {
		return publicationmodel.Message{}, fmt.Errorf("fingerprint Runtime publication: %w", err)
	}
	if value.RequestFingerprint == "" {
		value.RequestFingerprint = fingerprint
	}
	if strings.TrimSpace(value.MessageID) == "" {
		value.MessageID, err = entityid.New("pubmsg")
		if err != nil {
			return publicationmodel.Message{}, fmt.Errorf("generate Runtime publication identity: %w", err)
		}
	}
	value.TraceExecutionID, err = monitoringmodel.RuntimePublicationExecutionID(value.TenantID, value.MessageID)
	if err != nil {
		return publicationmodel.Message{}, fmt.Errorf("derive Runtime publication trace identity: %w", err)
	}
	if strings.TrimSpace(value.Status) == "" {
		value.Status = "queued"
	}
	now := time.Now().UTC().Format(time.RFC3339)
	value.CreatedAt, value.UpdatedAt = now, now
	value.Payload = telemetry.EnsureAsyncPayload(ctx, value.Payload)
	if value.Payload == nil {
		value.Payload = map[string]any{}
	}
	payload, err := database.MarshalTimeJSON(value.Payload)
	if err != nil {
		return publicationmodel.Message{}, fmt.Errorf("encode Runtime publication payload: %w", err)
	}
	columns := []string{"message_id", "trace_execution_id", "publication_type", "intent_json", "operation_id", "connector_key", "connection_key", "operation", "status", "payload_json", "event_id", "request_ref", "dedup_key", "request_fingerprint", "response_ref", "error", "last_error", "attempt_count", "next_attempt_at", "last_attempt_at", "lease_owner", "lease_expires_at", "fencing_token", "created_by", "created_at", "updated_at"}
	values := []any{value.MessageID, value.TraceExecutionID, "integration.connector", "{}", value.OperationID, value.ConnectorKey, value.ConnectionKey, value.Operation, value.Status, string(payload), value.EventID, value.RequestRef, value.DedupKey, value.RequestFingerprint, value.ResponseRef, value.Error, "", value.AttemptCount, timevalue.Millis(value.NextAttemptAt), timevalue.Millis(value.LastAttemptAt), value.LeaseOwner, timevalue.Millis(value.LeaseExpiresAt), value.FencingToken, value.CreatedBy, timevalue.Millis(value.CreatedAt), timevalue.Millis(value.UpdatedAt)}
	builder, err := s.store.SubjectEvidenceInsertBuilder(tenantID, "_publication_outbox", columns, values)
	if err != nil {
		return publicationmodel.Message{}, err
	}
	queryValue, args, err := builder.Build()
	if err != nil {
		return publicationmodel.Message{}, fmt.Errorf("build Runtime publication insert: %w", err)
	}
	// Durable discovery must commit with the message. A process can disappear
	// before the in-memory wakeup, including on the tenant's first publication.
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return publicationmodel.Message{}, fmt.Errorf("begin Runtime publication: %w", err)
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, queryValue, args...)
	if err != nil {
		// Release the failed transaction before reading the winning insert.
		// The SQLite pool may have a single connection.
		if rollbackErr := tx.Rollback(); rollbackErr != nil {
			return publicationmodel.Message{}, errors.Join(err, rollbackErr)
		}
		existing, found, readErr := s.findByDedup(ctx, value)
		if readErr == nil && found {
			if existing.RequestFingerprint != value.RequestFingerprint {
				return publicationmodel.Message{}, mutation.MutationConflict("runtime_publication", value.DedupKey, mutation.MutationConflictIdempotency, nil)
			}
			if existing.Status == "queued" || existing.Status == "sending" {
				if registerErr := registerPublicationWorkerScope(ctx, s.store, s.db, existing.TenantID, existing.UpdatedAt); registerErr != nil {
					return publicationmodel.Message{}, registerErr
				}
			}
			return existing, nil
		}
		return publicationmodel.Message{}, fmt.Errorf("insert Runtime publication: %w", err)
	}
	if count, err := result.RowsAffected(); err != nil {
		return publicationmodel.Message{}, err
	} else if count != 1 {
		return publicationmodel.Message{}, errors.New("runtime.subject_erased")
	}
	if err := registerPublicationWorkerScope(ctx, s.store, tx, tenantID, now); err != nil {
		return publicationmodel.Message{}, err
	}
	if err := tx.Commit(); err != nil {
		return publicationmodel.Message{}, fmt.Errorf("commit Runtime publication: %w", err)
	}
	return value, nil
}
func (s PublicationStore) UpdateOutboxStatus(ctx context.Context, tenantID, id, status, responseRef, errorText string) (publicationmodel.Message, error) {
	tenantID, err := publicationTenantID(tenantID)
	if err != nil {
		return publicationmodel.Message{}, err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return publicationmodel.Message{}, fmt.Errorf("Runtime publication id is required")
	}
	now := time.Now().UTC().Format(time.RFC3339)
	builder := query.NewTenantUpdateBuilder(s.store.SQLRenderer, "_publication_outbox", tenantID)
	if operationID := requestcontext.OwnerExecutionID(ctx); operationID != "" {
		builder.Set("operation_id", operationID)
	}
	queryValue, args, err := builder.
		Set("status", strings.TrimSpace(status)).Set("response_ref", strings.TrimSpace(responseRef)).Set("error", strings.TrimSpace(errorText)).Set("next_attempt_at", int64(0)).Set("updated_at", timevalue.Millis(now)).
		Where(publicationPredicate(query.And(query.Equal("message_id", id), s.store.SubjectEvidenceWriteAllowed(tenantID, "_publication_outbox", id)))).Build()
	if err != nil {
		return publicationmodel.Message{}, fmt.Errorf("build Runtime publication status update: %w", err)
	}
	result, err := s.db.ExecContext(ctx, queryValue, args...)
	if err != nil {
		return publicationmodel.Message{}, fmt.Errorf("update Runtime publication status: %w", err)
	}
	if count, countErr := result.RowsAffected(); countErr != nil || count == 0 {
		if countErr != nil {
			return publicationmodel.Message{}, countErr
		}
		return publicationmodel.Message{}, fmt.Errorf("Runtime publication not found")
	}
	value, found, err := s.GetOutbox(ctx, tenantID, id)
	if err != nil {
		return publicationmodel.Message{}, err
	}
	if !found {
		return publicationmodel.Message{}, fmt.Errorf("Runtime publication not found")
	}
	return value, nil
}
func (s PublicationStore) ScheduleOutboxRetry(ctx context.Context, tenantID, id string, delay int, errorText string) (publicationmodel.Message, error) {
	tenantID, err := publicationTenantID(tenantID)
	if err != nil {
		return publicationmodel.Message{}, err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return publicationmodel.Message{}, fmt.Errorf("Runtime publication id is required")
	}
	if delay < 0 {
		delay = 60
	}
	now := time.Now().UTC()
	nowText, next := now.Format(time.RFC3339), now.Add(time.Duration(delay)*time.Second).Format(time.RFC3339)
	builder := query.NewTenantUpdateBuilder(s.store.SQLRenderer, "_publication_outbox", tenantID).
		Set("status", "queued").SetExpression("attempt_count", query.Add(query.Column("attempt_count"), query.Value(1))).Set("next_attempt_at", timevalue.Millis(next)).Set("last_attempt_at", timevalue.Millis(nowText)).Set("updated_at", timevalue.Millis(nowText))
	if operationID := requestcontext.OwnerExecutionID(ctx); operationID != "" {
		builder.Set("operation_id", operationID)
	}
	if errorText = strings.TrimSpace(errorText); errorText != "" {
		builder.Set("error", errorText)
	}
	queryValue, args, err := builder.Where(publicationPredicate(query.And(query.Equal("message_id", id), s.store.SubjectEvidenceWriteAllowed(tenantID, "_publication_outbox", id)))).Build()
	if err != nil {
		return publicationmodel.Message{}, fmt.Errorf("build Runtime publication retry: %w", err)
	}
	result, err := s.db.ExecContext(ctx, queryValue, args...)
	if err != nil {
		return publicationmodel.Message{}, fmt.Errorf("schedule Runtime publication retry: %w", err)
	}
	if count, countErr := result.RowsAffected(); countErr != nil || count == 0 {
		if countErr != nil {
			return publicationmodel.Message{}, countErr
		}
		return publicationmodel.Message{}, fmt.Errorf("Runtime publication not found")
	}
	value, found, err := s.GetOutbox(ctx, tenantID, id)
	if err != nil || !found {
		if err != nil {
			return publicationmodel.Message{}, err
		}
		return publicationmodel.Message{}, fmt.Errorf("Runtime publication not found")
	}
	return value, nil
}

var _ publicationrepository.Repository = PublicationStore{}
var _ publicationrepository.Reader = PublicationStore{}

var publicationColumns = []string{
	"id", "message_id", "trace_execution_id", "tenant_id", "operation_id", "connector_key", "connection_key", "operation", "status", "payload_json", "event_id", "request_ref", "dedup_key", "request_fingerprint", "response_ref", "error", "attempt_count", "next_attempt_at", "last_attempt_at", "lease_owner", "lease_expires_at", "fencing_token", "created_by", "created_at", "updated_at",
}

type publicationScanner interface{ Scan(...any) error }

func scanPublication(row publicationScanner) (publicationmodel.Message, error) {
	var message publicationmodel.Message
	var payloadJSON string
	var connectionKey, eventID, requestRef, responseRef, errorText sql.NullString
	var nextAttemptAt, lastAttemptAt, leaseExpiresAt, createdAt, updatedAt int64
	if err := row.Scan(&message.ID, &message.MessageID, &message.TraceExecutionID, &message.TenantID, &message.OperationID, &message.ConnectorKey, &connectionKey, &message.Operation, &message.Status, &payloadJSON, &eventID, &requestRef, &message.DedupKey, &message.RequestFingerprint, &responseRef, &errorText, &message.AttemptCount, &nextAttemptAt, &lastAttemptAt, &message.LeaseOwner, &leaseExpiresAt, &message.FencingToken, &message.CreatedBy, &createdAt, &updatedAt); err != nil {
		return publicationmodel.Message{}, err
	}
	message.NextAttemptAt, message.LastAttemptAt, message.LeaseExpiresAt = timevalue.String(nextAttemptAt), timevalue.String(lastAttemptAt), timevalue.String(leaseExpiresAt)
	message.CreatedAt, message.UpdatedAt = timevalue.String(createdAt), timevalue.String(updatedAt)
	message.ConnectionKey, message.EventID, message.RequestRef = connectionKey.String, eventID.String, requestRef.String
	message.ResponseRef, message.Error = responseRef.String, errorText.String
	_ = database.UnmarshalTimeJSON([]byte(payloadJSON), &message.Payload)
	if message.Payload == nil {
		message.Payload = map[string]any{}
	}
	return message, nil
}

func publicationTenantID(value string) (string, error) {
	tenantID, err := principalmodel.NewTenantID(value)
	if err != nil {
		return "", fmt.Errorf("Runtime publication tenant: %w", err)
	}
	return tenantID.String(), nil
}

func publicationPredicate(predicate query.Predicate) query.Predicate {
	return query.And(query.Equal("publication_type", "integration.connector"), predicate)
}

func TenantID(value string) string { return strings.TrimSpace(value) }

func NewOutboxID() (string, error) {
	return entityid.New("pubmsg")
}

func (s PublicationStore) findByDedup(ctx context.Context, value publicationmodel.Message) (publicationmodel.Message, bool, error) {
	queryValue, args, err := query.NewTenantSelectBuilder(s.store.SQLRenderer, "_publication_outbox", value.TenantID).Columns(publicationColumns...).Where(publicationPredicate(query.And(query.Equal("connector_key", value.ConnectorKey), query.Equal("connection_key", value.ConnectionKey), query.Equal("operation", value.Operation), query.Equal("dedup_key", value.DedupKey)))).Build()
	if err != nil {
		return publicationmodel.Message{}, false, err
	}
	existing, err := scanPublication(s.db.QueryRowContext(ctx, queryValue, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return publicationmodel.Message{}, false, nil
	}
	return existing, err == nil, err
}

type publicationScopeExecutor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func registerPublicationWorkerScope(ctx context.Context, store *database.RuntimeStore, executor publicationScopeExecutor, tenantID, updatedAt string) error {
	tenantID = strings.TrimSpace(tenantID)
	if store == nil || executor == nil || tenantID == "" {
		return fmt.Errorf("Runtime publication worker scope is required")
	}
	return store.RegisterWorkerQueueScope(ctx, executor, database.WorkerScopeOwnerRuntimePublicationOutbox, tenantID, updatedAt)
}

func RegisterWorkerScope(ctx context.Context, store *database.RuntimeStore, executor publicationScopeExecutor, tenantID, updatedAt string) error {
	return registerPublicationWorkerScope(ctx, store, executor, tenantID, updatedAt)
}
