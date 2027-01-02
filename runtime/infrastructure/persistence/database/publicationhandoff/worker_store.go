package publicationhandoff

import (
	"context"
	"database/sql"
	"fmt"
	publicationmodel "github.com/domainry/domainry-runtime/runtime/domain/publication/model"
	publicationrepository "github.com/domainry/domainry-runtime/runtime/domain/publication/repository"
	"strings"
	"time"

	"github.com/domainry/domainry-foundation/mutation"
	"github.com/domainry/domainry-foundation/requestcontext"
	workerplatform "github.com/domainry/domainry-foundation/worker"
	"github.com/domainry/domainry-orm/query"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/timevalue"
)

type WorkerStore struct {
	store        *database.RuntimeStore
	db           *sql.DB
	sqliteWriter chan struct{}
}

func NewWorkerStore(store *database.RuntimeStore) WorkerStore {
	s := WorkerStore{store: store, db: store.DB()}
	if store.Driver() == "sqlite" {
		s.sqliteWriter = make(chan struct{}, 1)
	}
	return s
}

// SQLite has one writer. Queue only the dispatcher's lease statements before
// borrowing a connection, so competing slots do not sleep inside the driver.
// Other processes still compete through the tenant and fencing predicates.
func (s WorkerStore) execLeaseWrite(ctx context.Context, statement string, args ...any) (sql.Result, error) {
	if s.sqliteWriter != nil {
		select {
		case s.sqliteWriter <- struct{}{}:
			defer func() { <-s.sqliteWriter }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return s.db.ExecContext(ctx, statement, args...)
}

func (s WorkerStore) ListDueOutbox(ctx context.Context, scope principalmodel.SystemScope, limit int, now string) ([]publicationmodel.Message, error) {
	if _, err := principalmodel.NewSystemQueryScope(scope); err != nil || scope.Kind != principalmodel.SystemScopeRuntimeGlobal {
		if err == nil {
			err = principalmodel.ErrSystemScopeRequired
		}
		return nil, err
	}
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	if now = strings.TrimSpace(now); now == "" {
		now = time.Now().UTC().Format(time.RFC3339)
	}
	tenants, err := s.store.WorkerQueueScopeWindow(ctx, s.db, database.WorkerScopeOwnerRuntimePublicationOutbox, min(256, max(32, limit*2)), limit)
	if err != nil {
		return nil, err
	}
	values := []publicationmodel.Message{}
	active := 0
	for _, tenantID := range tenants {
		tenantCtx := publicationWorkerContext(ctx, tenantID, "runtime-publication-worker")
		queryValue, args, err := query.NewTenantSelectBuilder(s.store.SQLRenderer, "_publication_outbox", tenantID).Columns(publicationColumns...).Where(publicationDuePredicate(now)).OrderBy(query.Ascending("created_at"), query.Ascending("id")).Limit(limit).Build()
		if err != nil {
			return nil, fmt.Errorf("build due Runtime publications for tenant %s: %w", tenantID, err)
		}
		rows, err := s.db.QueryContext(tenantCtx, queryValue, args...)
		if err != nil {
			return nil, fmt.Errorf("list due Runtime publications for tenant %s: %w", tenantID, err)
		}
		before := len(values)
		for rows.Next() {
			value, scanErr := scanPublication(rows)
			if scanErr != nil {
				_ = rows.Close()
				return nil, scanErr
			}
			values = append(values, value)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
		if len(values) > before {
			active++
			// Every slot now has a distinct tenant in the first round.
			if active == limit {
				break
			}
		}
	}
	return workerplatform.FairOrder(values, limit, func(value publicationmodel.Message) string { return value.TenantID }), nil
}
func (s WorkerStore) ClaimOutbox(ctx context.Context, tenantID, messageID, owner, now string) (publicationmodel.Message, bool, error) {
	tenantID, err := publicationTenantID(tenantID)
	if err != nil {
		return publicationmodel.Message{}, false, err
	}
	messageID, owner, now = strings.TrimSpace(messageID), strings.TrimSpace(owner), strings.TrimSpace(now)
	if messageID == "" || owner == "" {
		return publicationmodel.Message{}, false, fmt.Errorf("Runtime publication claim identity is required")
	}
	if now == "" {
		now = time.Now().UTC().Format(time.RFC3339)
	}
	ctx = publicationWorkerContext(ctx, tenantID, owner)
	queryValue, args, err := query.NewTenantUpdateBuilder(s.store.SQLRenderer, "_publication_outbox", tenantID).
		Set("status", "sending").Set("next_attempt_at", int64(0)).Set("last_attempt_at", timevalue.Millis(now)).Set("lease_owner", owner).Set("lease_expires_at", timevalue.Millis(publicationLeaseExpiry(now))).
		SetExpression("fencing_token", query.Add(query.Column("fencing_token"), query.Value(1))).Set("updated_at", timevalue.Millis(now)).
		Where(query.And(query.Equal("message_id", messageID), publicationDuePredicate(now))).Build()
	if err != nil {
		return publicationmodel.Message{}, false, err
	}
	result, err := s.execLeaseWrite(ctx, queryValue, args...)
	if err != nil {
		return publicationmodel.Message{}, false, fmt.Errorf("claim Runtime publication: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return publicationmodel.Message{}, false, err
	}
	reader := PublicationStore{store: s.store, db: s.db}
	if count == 0 {
		value, _, readErr := reader.GetOutbox(ctx, tenantID, messageID)
		return value, false, readErr
	}
	value, found, err := reader.GetOutbox(ctx, tenantID, messageID)
	if err != nil || !found {
		if err != nil {
			return publicationmodel.Message{}, false, err
		}
		return publicationmodel.Message{}, false, fmt.Errorf("Runtime publication not found")
	}
	return value, true, nil
}
func (s WorkerStore) HeartbeatOutbox(ctx context.Context, tenantID, messageID, leaseOwner string, fencingToken int64, now string) (publicationmodel.Message, error) {
	tenantID, err := publicationTenantID(tenantID)
	if err != nil {
		return publicationmodel.Message{}, err
	}
	if now = strings.TrimSpace(now); now == "" {
		now = time.Now().UTC().Format(time.RFC3339)
	}
	ctx = publicationWorkerContext(ctx, tenantID, leaseOwner)
	queryValue, args, err := query.NewTenantUpdateBuilder(s.store.SQLRenderer, "_publication_outbox", tenantID).
		Set("lease_expires_at", timevalue.Millis(publicationLeaseExpiry(now))).Set("updated_at", timevalue.Millis(now)).
		Where(publicationPredicate(publicationLeasePredicate(messageID, leaseOwner, fencingToken))).Build()
	if err != nil {
		return publicationmodel.Message{}, err
	}
	result, err := s.execLeaseWrite(ctx, queryValue, args...)
	if err != nil {
		return publicationmodel.Message{}, err
	}
	if count, rowsErr := result.RowsAffected(); rowsErr != nil || count != 1 {
		return publicationmodel.Message{}, mutation.MutationConflict("runtime_publication", messageID, mutation.MutationConflictLeaseLost, rowsErr)
	}
	value, _, err := (PublicationStore{store: s.store, db: s.db}).GetOutbox(ctx, tenantID, messageID)
	return value, err
}
func (s WorkerStore) UpdateOutboxStatus(ctx context.Context, tenantID, messageID, leaseOwner string, fencingToken int64, status, responseRef, errorText, now string) (publicationmodel.Message, error) {
	tenantID, err := publicationTenantID(tenantID)
	if err != nil {
		return publicationmodel.Message{}, err
	}
	messageID, now = strings.TrimSpace(messageID), strings.TrimSpace(now)
	if messageID == "" || now == "" {
		return publicationmodel.Message{}, fmt.Errorf("Runtime publication update identity is required")
	}
	ctx = publicationWorkerContext(ctx, tenantID, leaseOwner)
	queryValue, args, err := query.NewTenantUpdateBuilder(s.store.SQLRenderer, "_publication_outbox", tenantID).
		Set("status", strings.TrimSpace(status)).Set("response_ref", strings.TrimSpace(responseRef)).Set("error", strings.TrimSpace(errorText)).Set("next_attempt_at", int64(0)).Set("lease_owner", "").Set("lease_expires_at", int64(0)).Set("updated_at", timevalue.Millis(now)).
		Where(publicationPredicate(publicationLeasePredicate(messageID, leaseOwner, fencingToken))).Build()
	if err != nil {
		return publicationmodel.Message{}, err
	}
	result, err := s.execLeaseWrite(ctx, queryValue, args...)
	if err != nil {
		return publicationmodel.Message{}, err
	}
	if count, rowsErr := result.RowsAffected(); rowsErr != nil || count == 0 {
		return publicationmodel.Message{}, mutation.MutationConflict("runtime_publication", messageID, mutation.MutationConflictLeaseLost, rowsErr)
	}
	value, found, err := (PublicationStore{store: s.store, db: s.db}).GetOutbox(ctx, tenantID, messageID)
	if err != nil || !found {
		if err != nil {
			return publicationmodel.Message{}, err
		}
		return publicationmodel.Message{}, fmt.Errorf("Runtime publication not found")
	}
	return value, nil
}
func (s WorkerStore) ScheduleOutboxRetry(ctx context.Context, tenantID, messageID, leaseOwner string, fencingToken int64, delaySeconds int, errorText, now string) (publicationmodel.Message, error) {
	tenantID, err := publicationTenantID(tenantID)
	if err != nil {
		return publicationmodel.Message{}, err
	}
	messageID = strings.TrimSpace(messageID)
	if messageID == "" {
		return publicationmodel.Message{}, fmt.Errorf("Runtime publication id is required")
	}
	if delaySeconds < 0 {
		delaySeconds = 60
	}
	parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(now))
	if err != nil {
		return publicationmodel.Message{}, fmt.Errorf("Runtime publication retry time is invalid: %w", err)
	}
	now = parsed.UTC().Format(time.RFC3339)
	ctx = publicationWorkerContext(ctx, tenantID, leaseOwner)
	next := parsed.Add(time.Duration(delaySeconds) * time.Second).Format(time.RFC3339)
	queryValue, args, err := query.NewTenantUpdateBuilder(s.store.SQLRenderer, "_publication_outbox", tenantID).
		Set("status", "queued").Set("error", strings.TrimSpace(errorText)).SetExpression("attempt_count", query.Add(query.Column("attempt_count"), query.Value(1))).Set("next_attempt_at", timevalue.Millis(next)).Set("last_attempt_at", timevalue.Millis(now)).Set("lease_owner", "").Set("lease_expires_at", int64(0)).Set("updated_at", timevalue.Millis(now)).
		Where(publicationPredicate(publicationLeasePredicate(messageID, leaseOwner, fencingToken))).Build()
	if err != nil {
		return publicationmodel.Message{}, err
	}
	result, err := s.execLeaseWrite(ctx, queryValue, args...)
	if err != nil {
		return publicationmodel.Message{}, err
	}
	if count, rowsErr := result.RowsAffected(); rowsErr != nil || count == 0 {
		return publicationmodel.Message{}, mutation.MutationConflict("runtime_publication", messageID, mutation.MutationConflictLeaseLost, rowsErr)
	}
	value, found, err := (PublicationStore{store: s.store, db: s.db}).GetOutbox(ctx, tenantID, messageID)
	if err != nil || !found {
		if err != nil {
			return publicationmodel.Message{}, err
		}
		return publicationmodel.Message{}, fmt.Errorf("Runtime publication not found")
	}
	return value, nil
}

var _ publicationrepository.WorkerRepository = WorkerStore{}

func publicationWorkerContext(ctx context.Context, tenantID, actorID string) context.Context {
	ctx = requestcontext.WithTenantID(ctx, strings.TrimSpace(tenantID))
	if actorID = strings.TrimSpace(actorID); actorID != "" {
		ctx = requestcontext.WithActorID(ctx, actorID)
	}
	return ctx
}

func publicationDuePredicate(now string) query.Predicate {
	nowMillis := timevalue.Millis(now)
	return publicationPredicate(query.Or(
		query.And(query.Equal("status", "queued"), query.Or(query.Equal("next_attempt_at", int64(0)), query.LessThanOrEqual("next_attempt_at", nowMillis))),
		query.And(query.Equal("status", "sending"), query.LessThanOrEqual("lease_expires_at", nowMillis)),
	))
}

func publicationLeasePredicate(messageID, owner string, token int64) query.Predicate {
	return query.And(query.Equal("message_id", strings.TrimSpace(messageID)), query.Equal("status", "sending"), query.Equal("lease_owner", strings.TrimSpace(owner)), query.Equal("fencing_token", token))
}

func publicationLeaseExpiry(now string) string {
	parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(now))
	if err != nil {
		parsed = time.Now().UTC()
	}
	return parsed.Add(5 * time.Minute).Format(time.RFC3339)
}
