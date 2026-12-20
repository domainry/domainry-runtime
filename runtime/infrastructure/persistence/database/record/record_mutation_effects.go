package record

import (
	"github.com/domainry/domainry-orm/query"
	publicationmodel "github.com/domainry/domainry-runtime/runtime/domain/publication/model"

	"github.com/domainry/domainry-foundation/mutation"
	"github.com/domainry/domainry-foundation/telemetry"
	workerplatform "github.com/domainry/domainry-foundation/worker"
	transactioncontract "github.com/domainry/domainry-runtime/runtime/domain/transaction/contract"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"

	workflowmodel "github.com/domainry/domainry-runtime/runtime/domain/workflow/model"

	"context"
	"fmt"

	auditmodel "github.com/domainry/domainry-audit-sdk/contract"

	"strings"
	"time"

	runtimeauditmodule "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/auditmodule"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/timevalue"
	"github.com/domainry/domainry-runtime/runtime/monitoringmodel"

	notificationpersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/notification"
	publicationhandoff "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/publicationhandoff"
)

func (r RecordStore) insertWorkflowIntentTx(ctx context.Context, tx TransactionExecutor, intent workflowmodel.WorkflowExecution) error {
	if strings.TrimSpace(intent.ExecutionID) == "" {
		return fmt.Errorf("mutation workflow intent requires deterministic id")
	}
	columns, values, err := workflowExecutionInsertValues(intent)
	if err != nil {
		return err
	}
	columns = append([]string{}, columns[1:]...)
	values = append([]any{}, values[1:]...)
	queryValue, args, buildErr := query.NewTenantInsertBuilder(r.store.SQLRenderer, "_workflow_executions", intent.TenantID).Columns(columns...).Values(values...).Build()
	if buildErr != nil {
		return buildErr
	}
	if _, err := tx.ExecContext(ctx, queryValue, args...); err != nil {
		return fmt.Errorf("insert mutation workflow intent: %w", database.MutationConstraintError(err, "workflow_execution", intent.ExecutionID, mutation.MutationConflictIdempotency))
	}
	if err := r.store.RegisterWorkerQueueScope(ctx, tx, database.WorkerScopeOwnerWorkflowContinuation, intent.TenantID, intent.UpdatedAt); err != nil {
		return fmt.Errorf("register mutation workflow continuation scope: %w", err)
	}
	return nil
}

func workflowExecutionInsertValues(execution workflowmodel.WorkflowExecution) ([]string, []any, error) {
	action, err := database.MarshalTimeJSON(execution.Action)
	if err != nil {
		return nil, nil, fmt.Errorf("encode Workflow graph descriptor: %w", err)
	}
	payload, err := database.MarshalTimeJSON(execution.Payload)
	if err != nil {
		return nil, nil, fmt.Errorf("encode workflow payload: %w", err)
	}
	result, err := database.MarshalTimeJSON(execution.Result)
	if err != nil {
		return nil, nil, fmt.Errorf("encode workflow result: %w", err)
	}
	columns := []string{"tenant_id", "execution_id", "workflow_key", "name", "trigger", "status", "action_type", "action_json", "payload_json", "result_json", "process_id", "node_id", "object_key", "record_id", "actor_id", "run_as", "idempotency_key", "attempt", "max_attempts", "next_run_at", "last_error", "message", "created_at", "updated_at"}
	values := []any{execution.TenantID, execution.ExecutionID, execution.WorkflowKey, execution.Name, execution.Trigger, execution.Status, execution.ActionType, string(action), string(payload), string(result), execution.ProcessID, execution.NodeID, execution.ObjectKey, execution.RecordID, execution.ActorID, execution.RunAs, execution.IdempotencyKey, execution.Attempt, execution.MaxAttempts, timevalue.Millis(execution.NextRunAt), execution.LastError, execution.Message, timevalue.Millis(execution.CreatedAt), timevalue.Millis(execution.UpdatedAt)}
	return columns, values, nil
}

func (r RecordStore) insertAuditEventTx(ctx context.Context, tx TransactionExecutor, event auditmodel.AuditEvent) error {
	if strings.TrimSpace(event.AuditEventID) == "" {
		return fmt.Errorf("mutation audit requires deterministic id")
	}
	err := r.store.AppendPreparedAuditWithin(ctx, runtimeauditmodule.NewTransaction(tx), event)
	if err != nil {
		return fmt.Errorf("insert mutation audit: %w", database.MutationConstraintError(err, "audit_event", event.AuditEventID, mutation.MutationConflictIdempotency))
	}
	return nil
}

func (r RecordStore) insertPublicationHandoffTx(ctx context.Context, tx TransactionExecutor, message publicationmodel.Message) error {
	s := r.store
	message.Payload = telemetry.EnsureAsyncPayload(ctx, message.Payload)
	now := time.Now().UTC().Format(time.RFC3339)
	message.TenantID = publicationhandoff.TenantID(message.TenantID)
	message.DedupKey = strings.TrimSpace(message.DedupKey)
	if message.DedupKey == "" {
		return fmt.Errorf("mutation outbox requires stable dedup key")
	}
	if strings.TrimSpace(message.MessageID) == "" {
		generatedID, err := publicationhandoff.NewOutboxID()
		if err != nil {
			return fmt.Errorf("generate mutation outbox identity: %w", err)
		}
		message.MessageID = generatedID
	}
	if strings.TrimSpace(message.Status) == "" {
		message.Status = "queued"
	}
	traceExecutionID, err := monitoringmodel.RuntimePublicationExecutionID(message.TenantID, message.MessageID)
	if err != nil {
		return fmt.Errorf("derive mutation outbox trace identity: %w", err)
	}
	message.CreatedAt = now
	message.UpdatedAt = now
	payload, err := database.MarshalTimeJSON(database.NonNilMap(message.Payload))
	if err != nil {
		return fmt.Errorf("encode mutation outbox payload: %w", err)
	}
	queryValue, args, buildErr := query.NewTenantInsertBuilder(s.SQLRenderer, "_publication_outbox", message.TenantID).Columns("message_id", "trace_execution_id", "publication_type", "intent_json", "operation_id", "connector_key", "connection_key", "operation", "status", "payload_json", "event_id", "request_ref", "dedup_key", "request_fingerprint", "response_ref", "error", "last_error", "attempt_count", "next_attempt_at", "last_attempt_at", "lease_owner", "lease_expires_at", "fencing_token", "created_by", "created_at", "updated_at").Values(message.MessageID, traceExecutionID, "integration.connector", "{}", message.OperationID, message.ConnectorKey, message.ConnectionKey, message.Operation, message.Status, string(payload), message.EventID, message.RequestRef, message.DedupKey, message.RequestFingerprint, message.ResponseRef, message.Error, "", message.AttemptCount, timevalue.Millis(message.NextAttemptAt), timevalue.Millis(message.LastAttemptAt), message.LeaseOwner, timevalue.Millis(message.LeaseExpiresAt), message.FencingToken, message.CreatedBy, timevalue.Millis(message.CreatedAt), timevalue.Millis(message.UpdatedAt)).Build()
	if buildErr != nil {
		return buildErr
	}
	if _, err := tx.ExecContext(ctx, queryValue, args...); err != nil {
		return fmt.Errorf("insert mutation outbox: %w", database.MutationConstraintError(err, "runtime_publication_outbox", message.MessageID, mutation.MutationConflictIdempotency))
	}
	if err := publicationhandoff.RegisterWorkerScope(ctx, r.store, tx, message.TenantID, now); err != nil {
		return err
	}
	if transactioncontract.ActiveTransaction(ctx) {
		locator := workerplatform.DurableTaskLocator{QueueKind: "runtime_publication_outbox", TenantID: message.TenantID, TaskID: message.MessageID}
		if err := transactioncontract.RegisterAfterCommit(ctx, transactioncontract.AfterCommitHook{
			Name: "wake integration outbox " + message.MessageID, Purpose: transactioncontract.AfterCommitDurableWorkWakeup, DurableRecovery: true,
			Run: func(context.Context) error { r.store.WorkerWakeups().Publish(locator); return nil },
		}); err != nil {
			return err
		}
	}
	return nil
}

func (r RecordStore) PublishCommittedOutboxWakeups(_ context.Context, tenantID string, commits []transactionmodel.RecordMutationCommit) {
	for _, commit := range commits {
		for _, message := range commit.Outbox {
			r.publishPublicationHandoffWakeup(tenantID, message)
		}
	}
}

// PublishCommittedWorkflowWakeups forwards every workflow intent that became
// visible at a transaction commit to the in-process continuation worker. The
// database recovery scan remains the durable fallback when a process misses
// the bounded wakeup channel.
func (r RecordStore) PublishCommittedWorkflowWakeups(tenantID string, commits []transactionmodel.RecordMutationCommit) {
	for _, commit := range commits {
		for _, intent := range commit.WorkflowIntents {
			if !workflowContinuationWakeup(intent) {
				continue
			}
			r.store.WorkerWakeups().Publish(workerplatform.DurableTaskLocator{
				QueueKind: "workflow_continuation", TenantID: tenantID, TaskID: intent.ExecutionID,
			})
		}
		for _, start := range commit.WorkflowStarts {
			if !workflowContinuationWakeup(start.Intent) {
				continue
			}
			r.store.WorkerWakeups().Publish(workerplatform.DurableTaskLocator{
				QueueKind: "workflow_continuation", TenantID: tenantID, TaskID: start.Intent.ExecutionID,
			})
		}
	}
}

// Initial record-triggered workflow intents are executed synchronously by the
// record/action application services after their transaction commits. Only a
// workflow execution carrying explicit continuation state belongs to this
// worker wakeup channel. Publishing initial intents here would race that
// synchronous path and make the same Action claim its idempotency lease twice.
func workflowContinuationWakeup(intent workflowmodel.WorkflowExecution) bool {
	if strings.TrimSpace(intent.ExecutionID) == "" || intent.Result == nil {
		return false
	}
	if value, ok := intent.Result["transactional_continuation"].(bool); ok && value {
		return true
	}
	if value, ok := intent.Result["resume_explicit"].(bool); ok && value {
		return true
	}
	return strings.TrimSpace(intent.Trigger) == "agent_task_terminal"
}

func (r RecordStore) PublishCommittedNotificationWakeups(ctx context.Context, tenantID string, commits []transactionmodel.RecordMutationCommit) {
	notifications := notificationpersistence.NewInboxEventWriter(r.store)
	for _, commit := range commits {
		for _, event := range commit.NotificationEvents {
			event.TenantID = tenantID
			notifications.PublishCommittedEventWakeup(event)
		}
	}
}

func (r RecordStore) publishPublicationHandoffWakeup(tenantID string, message publicationmodel.Message) {
	resolvedTenant := strings.TrimSpace(message.TenantID)
	if len(resolvedTenant) == 0 {
		resolvedTenant = tenantID
	}
	message.TenantID = publicationhandoff.TenantID(resolvedTenant)
	if strings.TrimSpace(message.MessageID) == "" {
		return
	}
	r.store.WorkerWakeups().Publish(workerplatform.DurableTaskLocator{QueueKind: "runtime_publication_outbox", TenantID: message.TenantID, TaskID: message.MessageID})
}
