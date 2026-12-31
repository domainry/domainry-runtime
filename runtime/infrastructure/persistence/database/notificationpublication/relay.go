package notificationpublication

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	workerplatform "github.com/domainry/domainry-foundation/worker"
	notificationsdk "github.com/domainry/domainry-notification-sdk"
	sdkcontract "github.com/domainry/domainry-notification-sdk/contract"
	"github.com/domainry/domainry-orm/query"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/timevalue"
)

const (
	publicationLeaseTTL   = 5 * time.Minute
	publicationMaxAttempt = 12
)

type publication struct {
	MessageID, TenantID, IntentJSON, Status, LeaseOwner, LeaseExpiresAt string
	AttemptCount                                                        int
	FencingToken                                                        int64
}

type Relay struct {
	store     PublicationOutboxStore
	publisher notificationsdk.Publisher
	workerID  string
	clock     workerplatform.Clock
}

func NewRelay(store PublicationOutboxStore, publisher notificationsdk.Publisher, workerID string, clock workerplatform.Clock) (*Relay, error) {
	if store.runtime == nil || publisher == nil || strings.TrimSpace(workerID) == "" || clock == nil {
		return nil, fmt.Errorf("Notification SaaS publication relay dependencies are required")
	}
	return &Relay{store: store, publisher: publisher, workerID: strings.TrimSpace(workerID), clock: clock}, nil
}

func (r *Relay) ProcessDue(ctx context.Context, limit int) (int, error) {
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	now := r.clock.Now().UTC().Format(time.RFC3339Nano)
	s := r.store.runtime
	due := query.And(query.Equal("publication_type", "notification.saas"), publicationDuePredicate(now))
	queryValue, args, buildErr := query.NewSelectBuilder(s.SQLRenderer, "_publication_outbox").Columns("tenant_id", "message_id").Where(due).OrderBy(query.Ascending("created_at"), query.Ascending("id")).Limit(limit).Build()
	if buildErr != nil {
		return 0, fmt.Errorf("build due Notification SaaS publication list: %w", buildErr)
	}
	rows, err := s.DB().QueryContext(ctx, queryValue, args...)
	if err != nil {
		return 0, fmt.Errorf("list due Notification SaaS publications: %w", err)
	}
	defer rows.Close()
	locators := []workerplatform.DurableTaskLocator{}
	for rows.Next() {
		var locator workerplatform.DurableTaskLocator
		locator.QueueKind = "notification_publication"
		if err := rows.Scan(&locator.TenantID, &locator.TaskID); err != nil {
			return 0, err
		}
		locators = append(locators, locator)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	processed := 0
	for _, locator := range locators {
		didWork, processErr := r.Process(ctx, locator)
		if processErr != nil {
			return processed, processErr
		}
		if didWork {
			processed++
		}
	}
	return processed, nil
}

func (r *Relay) Process(ctx context.Context, locator workerplatform.DurableTaskLocator) (bool, error) {
	claimed, ok, err := r.claim(ctx, locator)
	if err != nil || !ok {
		return false, err
	}
	var intent sdkcontract.NotificationIntent
	if err := timevalue.UnmarshalJSON([]byte(claimed.IntentJSON), &intent); err != nil {
		return true, r.fail(ctx, claimed, "notification.publication_payload_invalid", err, false)
	}
	event, _, publishErr := r.publisher.PublishIntent(ctx, intent)
	if publishErr == nil {
		// A successful HTTP status alone does not prove which event was stored.
		// Retry the same source identity when the acknowledgement is incomplete.
		sameSource := event.TenantID == intent.TenantID && event.SourceEventID == intent.SourceEventID && event.EventType == intent.EventType
		if !sameSource || strings.TrimSpace(event.EventID) == "" {
			return true, r.fail(ctx, claimed, "notification.publication_ack_invalid", errors.New("Notification acknowledgement is missing or does not match the published intent"), true)
		}
		return true, r.complete(ctx, claimed, event.EventID)
	}
	code, retryable := publicationError(publishErr)
	return true, r.fail(ctx, claimed, code, publishErr, retryable)
}

func (r *Relay) claim(ctx context.Context, locator workerplatform.DurableTaskLocator) (publication, bool, error) {
	s := r.store.runtime
	now := r.clock.Now().UTC()
	nowText, expires := now.Format(time.RFC3339Nano), now.Add(publicationLeaseTTL).Format(time.RFC3339Nano)
	queryValue, args, buildErr := query.NewTenantUpdateBuilder(s.SQLRenderer, "_publication_outbox", locator.TenantID).Set("status", "sending").Set("last_attempt_at", timevalue.Millis(nowText)).Set("lease_owner", r.workerID).Set("lease_expires_at", timevalue.Millis(expires)).SetExpression("fencing_token", query.Add(query.Column("fencing_token"), query.Value(1))).Set("updated_at", timevalue.Millis(nowText)).Where(query.And(query.Equal("publication_type", "notification.saas"), query.Equal("message_id", locator.TaskID), publicationDuePredicate(nowText))).Build()
	if buildErr != nil {
		return publication{}, false, fmt.Errorf("build Notification SaaS publication claim: %w", buildErr)
	}
	result, err := s.DB().ExecContext(ctx, queryValue, args...)
	if err != nil {
		return publication{}, false, fmt.Errorf("claim Notification SaaS publication: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil || rows == 0 {
		return publication{}, false, err
	}
	var value publication
	lookup, lookupArgs, buildErr := query.NewTenantSelectBuilder(s.SQLRenderer, "_publication_outbox", locator.TenantID).Columns("message_id", "tenant_id", "intent_json", "status", "attempt_count", "lease_owner", "lease_expires_at", "fencing_token").Where(query.And(query.Equal("publication_type", "notification.saas"), query.Equal("message_id", locator.TaskID))).Build()
	if buildErr != nil {
		return publication{}, false, buildErr
	}
	var leaseExpiresAt int64
	err = s.DB().QueryRowContext(ctx, lookup, lookupArgs...).Scan(&value.MessageID, &value.TenantID, &value.IntentJSON, &value.Status, &value.AttemptCount, &value.LeaseOwner, &leaseExpiresAt, &value.FencingToken)
	value.LeaseExpiresAt = timevalue.String(leaseExpiresAt)
	return value, err == nil, err
}

func (r *Relay) complete(ctx context.Context, value publication, remoteEventID string) error {
	return r.transition(ctx, value, "delivered", "", "", strings.TrimSpace(remoteEventID), "", false)
}

func (r *Relay) fail(ctx context.Context, value publication, code string, cause error, retryable bool) error {
	attempt := value.AttemptCount + 1
	status, next, terminal := "queued", r.clock.Now().UTC().Add(publicationRetryDelay(attempt)).Format(time.RFC3339Nano), false
	if !retryable || attempt >= publicationMaxAttempt {
		status, next, terminal = "dead_letter", "", true
	}
	return r.transition(ctx, value, status, next, code, "", cause.Error(), terminal)
}

func (r *Relay) transition(ctx context.Context, value publication, status, next, code, remoteEventID, message string, terminal bool) error {
	s := r.store.runtime
	now := r.clock.Now().UTC().Format(time.RFC3339Nano)
	terminalAt := ""
	if terminal {
		terminalAt = now
	}
	queryValue, args, buildErr := query.NewTenantUpdateBuilder(s.SQLRenderer, "_publication_outbox", value.TenantID).Set("status", status).SetExpression("attempt_count", query.Add(query.Column("attempt_count"), query.Value(1))).Set("next_attempt_at", timevalue.Millis(next)).Set("lease_owner", "").Set("lease_expires_at", int64(0)).Set("remote_event_id", remoteEventID).Set("last_error_code", code).Set("last_error", message).Set("terminal_at", timevalue.Millis(terminalAt)).Set("updated_at", timevalue.Millis(now)).Where(query.And(query.Equal("publication_type", "notification.saas"), query.Equal("message_id", value.MessageID), query.Equal("status", "sending"), query.Equal("lease_owner", value.LeaseOwner), query.Equal("fencing_token", value.FencingToken))).Build()
	if buildErr != nil {
		return buildErr
	}
	result, err := s.DB().ExecContext(ctx, queryValue, args...)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows != 1 {
		return fmt.Errorf("Notification SaaS publication lease was lost")
	}
	return nil
}

func publicationDuePredicate(now string) query.Predicate {
	nowMillis := timevalue.Millis(now)
	return query.Or(
		query.And(query.Equal("status", "queued"), query.Or(query.Equal("next_attempt_at", int64(0)), query.LessThanOrEqual("next_attempt_at", nowMillis))),
		query.And(query.Equal("status", "sending"), query.LessThanOrEqual("lease_expires_at", nowMillis)),
	)
}

func publicationError(err error) (string, bool) {
	var sdkErr *notificationsdk.Error
	if errors.As(err, &sdkErr) {
		code := strings.TrimSpace(sdkErr.Code)
		if code == "" {
			code = "notification.remote_failed"
		}
		return code, sdkErr.Retryable
	}
	return "notification.remote_outcome_unknown", true
}

func publicationRetryDelay(attempt int) time.Duration {
	seconds := math.Pow(2, float64(attempt-1))
	if seconds > 300 {
		seconds = 300
	}
	return time.Duration(seconds) * time.Second
}
