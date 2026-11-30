package publicationhandoff

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	monitoringcontract "github.com/domainry/domainry-monitoring-sdk/contract"
	"github.com/domainry/domainry-orm/query"
	"github.com/domainry/domainry-runtime/runtime/monitoringmodel"
)

type runtimePublicationTraceRecord struct {
	ConnectorKey  string
	Status        string
	ResponseRef   sql.NullString
	AttemptCount  int
	NextAttemptAt int64
	LastAttemptAt int64
	FencingToken  int64
	CreatedAt     int64
	UpdatedAt     int64
}

func (s PublicationStore) RuntimeTraceDetail(ctx context.Context, request monitoringcontract.TraceDetailRequest, principal monitoringcontract.TraceDetailPrincipal) (monitoringcontract.TraceDetail, error) {
	if s.store == nil || s.db == nil {
		return monitoringcontract.TraceDetail{}, runtimeTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, nil)
	}
	if err := request.Validate(); err != nil || request.Owner != "runtime" || request.SpanKind != monitoringmodel.RuntimePublicationSpanKind || request.OperationKey != monitoringmodel.RuntimePublicationExecuteOperation || request.Attempt == nil || request.Step != nil {
		return monitoringcontract.TraceDetail{}, runtimeTraceDetailError(monitoringcontract.TraceDetailErrorInvalid, err)
	}
	if monitoringmodel.ValidateRuntimePublicationExecutionID(request.OwnerExecutionID) != nil {
		return monitoringcontract.TraceDetail{}, runtimeTraceDetailError(monitoringcontract.TraceDetailErrorInvalid, nil)
	}
	if err := principal.Validate(); err != nil {
		return monitoringcontract.TraceDetail{}, runtimeTraceDetailError(monitoringcontract.TraceDetailErrorDenied, err)
	}
	if request.ContentReference != monitoringmodel.RuntimePublicationContentReference(request.OwnerExecutionID) {
		return monitoringcontract.TraceDetail{}, runtimeTraceDetailError(monitoringcontract.TraceDetailErrorNotFound, nil)
	}
	record, err := s.runtimePublicationTraceRecord(ctx, principal.WorkspaceID, request.OwnerExecutionID)
	if err == sql.ErrNoRows {
		return monitoringcontract.TraceDetail{}, runtimeTraceDetailError(monitoringcontract.TraceDetailErrorNotFound, nil)
	}
	if err != nil {
		return monitoringcontract.TraceDetail{}, runtimeTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, err)
	}
	if record.FencingToken < 1 || int64(*request.Attempt) > record.FencingToken || record.CreatedAt <= 0 || record.UpdatedAt <= 0 {
		return monitoringcontract.TraceDetail{}, runtimeTraceDetailError(monitoringcontract.TraceDetailErrorNotFound, nil)
	}
	handoffKind := "integration"
	if record.ConnectorKey == "__automation__" {
		handoffKind = "runtime_automation"
	}
	identity, err := runtimeTraceDetailSection("handoff", "Handoff", map[string]any{
		"kind": handoffKind, "requested_attempt": *request.Attempt,
	})
	if err != nil {
		return monitoringcontract.TraceDetail{}, runtimeTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, err)
	}
	state, err := runtimeTraceDetailSection("durable_state", "Durable state", map[string]any{
		"status": record.Status, "failed_attempt_count": record.AttemptCount,
		"retry_scheduled": record.NextAttemptAt > 0, "downstream_receipt_present": strings.TrimSpace(record.ResponseRef.String) != "",
	})
	if err != nil {
		return monitoringcontract.TraceDetail{}, runtimeTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, err)
	}
	timing := map[string]any{
		"created_at": time.UnixMilli(record.CreatedAt).UTC(), "updated_at": time.UnixMilli(record.UpdatedAt).UTC(),
	}
	if record.LastAttemptAt > 0 {
		timing["last_attempt_at"] = time.UnixMilli(record.LastAttemptAt).UTC()
	}
	if record.NextAttemptAt > 0 {
		timing["next_attempt_at"] = time.UnixMilli(record.NextAttemptAt).UTC()
	}
	timingSection, err := runtimeTraceDetailSection("timing", "Timing", timing)
	if err != nil {
		return monitoringcontract.TraceDetail{}, runtimeTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, err)
	}
	return monitoringcontract.TraceDetail{
		ContractVersion: monitoringcontract.TraceDetailContractVersion,
		Owner:           request.Owner, OwnerExecutionID: request.OwnerExecutionID, ContentReference: request.ContentReference,
		SpanKind: request.SpanKind, Title: "Runtime publication handoff",
		Sections: []monitoringcontract.TraceDetailSection{identity, state, timingSection},
		Redacted: true, RetrievedAt: time.Now().UTC(),
	}, nil
}

func (s PublicationStore) runtimePublicationTraceRecord(ctx context.Context, workspaceID, executionID string) (runtimePublicationTraceRecord, error) {
	statement, arguments, err := query.NewWorkspaceSelectBuilder(s.store.SQLRenderer, "_publication_outbox", workspaceID).
		Columns("connector_key", "status", "response_ref", "attempt_count", "next_attempt_at", "last_attempt_at", "fencing_token", "created_at", "updated_at").
		Where(query.And(query.Equal("publication_type", "integration.connector"), query.Equal("trace_execution_id", executionID))).
		Limit(1).
		Build()
	if err != nil {
		return runtimePublicationTraceRecord{}, err
	}
	var record runtimePublicationTraceRecord
	err = s.db.QueryRowContext(ctx, statement, arguments...).Scan(
		&record.ConnectorKey, &record.Status, &record.ResponseRef, &record.AttemptCount, &record.NextAttemptAt,
		&record.LastAttemptAt, &record.FencingToken, &record.CreatedAt, &record.UpdatedAt,
	)
	return record, err
}

func runtimeTraceDetailSection(key, label string, value any) (monitoringcontract.TraceDetailSection, error) {
	payload, err := json.Marshal(value)
	if err != nil {
		return monitoringcontract.TraceDetailSection{}, err
	}
	originalBytes, truncated := int64(len(payload)), false
	if len(payload) > monitoringcontract.TraceDetailMaxSectionBytes {
		digest := sha256.Sum256(payload)
		payload, err = json.Marshal(map[string]any{"truncated": true, "original_bytes": originalBytes, "content_sha256": hex.EncodeToString(digest[:])})
		if err != nil {
			return monitoringcontract.TraceDetailSection{}, err
		}
		truncated = true
	}
	digest := sha256.Sum256(payload)
	return monitoringcontract.TraceDetailSection{
		Key: key, Label: label, MediaType: monitoringcontract.TraceDetailMediaTypeJSON, Content: payload,
		PayloadSHA256: hex.EncodeToString(digest[:]), OriginalBytes: originalBytes, Truncated: truncated,
		RedactionLabels: []string{"workspace_identity", "subject_identity", "message_identity", "destination_identity", "request_payload", "downstream_receipt", "error_detail", "idempotency_identity", "audit_actor", "lease"},
	}, nil
}

func runtimeTraceDetailError(code monitoringcontract.TraceDetailErrorCode, err error) error {
	return monitoringcontract.NewTraceDetailError(code, err)
}
