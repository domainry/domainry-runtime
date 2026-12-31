package recordtimer

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/mutation"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordtimercontract "github.com/domainry/domainry-runtime/runtime/domain/recordtimer/contract"
	recordtimermodel "github.com/domainry/domainry-runtime/runtime/domain/recordtimer/model"
	recordtimerpolicy "github.com/domainry/domainry-runtime/runtime/domain/recordtimer/policy"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
)

func (s *RecordTimerApplicationService) FinishRecordTimer(ctx context.Context, tenantID string, lease RecordTimerLease, now time.Time, scope principalmodel.SystemScope) error {
	if _, err := principalmodel.NewSystemCommandScope(scope); err != nil {
		return recordTimerError(apperror.KindForbidden, "backend.system_scope_required", err)
	}
	if now.IsZero() {
		now = s.worker.Clock.Now()
	}
	commits, err := s.finishCommits(ctx, lease, now)
	if err != nil {
		return err
	}
	if err := s.repository.CommitRecordMutationBatch(ctx, tenantID, commits); err != nil {
		return recordTimerLeaseCommitError(lease.Record.RecordID, err)
	}
	return nil
}

func (s *RecordTimerApplicationService) FailRecordTimer(ctx context.Context, tenantID string, lease RecordTimerLease, executionErr error, now time.Time, scope principalmodel.SystemScope) error {
	if executionErr == nil {
		return recordTimerError(apperror.KindBadRequest, "backend.record_timer.failure_required", nil)
	}
	if _, err := principalmodel.NewSystemCommandScope(scope); err != nil {
		return recordTimerError(apperror.KindForbidden, "backend.system_scope_required", err)
	}
	if now.IsZero() {
		now = s.worker.Clock.Now()
	}
	object, err := s.objectForPrincipal(ctx, recordTimerWorkerPrincipal(), "record_timer")
	if err != nil {
		return err
	}
	eventObject, err := s.recordTimerEventObject(ctx)
	if err != nil {
		return err
	}
	record := cloneRecordTimer(lease.Record)
	attempt, maximum := recordTimerInt(record.Data["attempt"], 0), recordTimerInt(record.Data["max_attempts"], 10)
	record.Data["last_error"], record.Data["lease_owner"], record.Data["lease_expires_at"] = apperror.CodeOf(executionErr), "", ""
	if attempt >= maximum {
		record.Data["status"], record.Data["failed_at"] = "failed", now.UTC().Format(time.RFC3339Nano)
	} else {
		record.Data["status"], record.Data["due_at"] = "scheduled", now.Add(recordtimerpolicy.RetryDelay(record)).UTC().Format(time.RFC3339Nano)
	}
	record.UpdatedAt = now.UTC().Format(time.RFC3339Nano)
	eventType := "retry_scheduled"
	if record.Data["status"] == "failed" {
		eventType = "failed"
	}
	eventCommit, err := buildRecordTimerEventCommit(eventObject, record, eventType, lease.Owner, apperror.CodeOf(executionErr), executionErr.Error(), strings.TrimSpace(fmt.Sprint(record.Data["due_at"])), now)
	if err != nil {
		return err
	}
	commits := []transactionmodel.RecordMutationCommit{
		{Operation: "update", Object: object, Record: record, Conditions: map[string]any{"status": "leased", "lease_owner": lease.Owner, "fencing_token": lease.Token}},
		eventCommit,
	}
	if err := s.repository.CommitRecordMutationBatch(ctx, tenantID, commits); err != nil {
		return recordTimerLeaseCommitError(record.RecordID, err)
	}
	return nil
}

func recordTimerLeaseCommitError(timerID string, err error) error {
	if mutation.IsMutationConflict(err, mutation.MutationConflictOptimistic) {
		return mutation.MutationConflict("record_timer", timerID, mutation.MutationConflictLeaseLost, err)
	}
	return err
}

func (s *RecordTimerApplicationService) FinishRecordTimers(ctx context.Context, tenantID string, leases []RecordTimerLease, now time.Time, scope principalmodel.SystemScope) error {
	if _, err := principalmodel.NewSystemCommandScope(scope); err != nil {
		return recordTimerError(apperror.KindForbidden, "backend.system_scope_required", err)
	}
	if len(leases) == 0 {
		return nil
	}
	if now.IsZero() {
		now = s.worker.Clock.Now()
	}
	object, err := s.objectForPrincipal(ctx, recordTimerWorkerPrincipal(), "record_timer")
	if err != nil {
		return err
	}
	eventObject, err := s.recordTimerEventObject(ctx)
	if err != nil {
		return err
	}
	commits := make([]transactionmodel.RecordMutationCommit, 0, len(leases)*2)
	for _, lease := range leases {
		record := cloneRecordTimer(lease.Record)
		record.Data["status"], record.Data["fired_at"] = "fired", now.UTC().Format(time.RFC3339Nano)
		record.Data["lease_owner"], record.Data["lease_expires_at"], record.UpdatedAt = "", "", now.UTC().Format(time.RFC3339Nano)
		eventCommit, buildErr := buildRecordTimerEventCommit(eventObject, record, "succeeded", lease.Owner, "", "", "", now)
		if buildErr != nil {
			return buildErr
		}
		commits = append(commits, transactionmodel.RecordMutationCommit{Operation: "update", Object: object, Record: record, Conditions: map[string]any{"status": "leased", "lease_owner": lease.Owner, "fencing_token": lease.Token}})
		commits = append(commits, eventCommit)
	}
	return s.repository.CommitRecordMutationBatch(ctx, tenantID, commits)
}

func (s *RecordTimerApplicationService) ProcessDueRecordTimers(ctx context.Context, tenantID string, now time.Time, limit int, scope principalmodel.SystemScope) (int, error) {
	processed, _, err := s.processDueRecordTimers(ctx, tenantID, now, limit, scope)
	return processed, err
}

func (s *RecordTimerApplicationService) processDueRecordTimers(ctx context.Context, tenantID string, now time.Time, limit int, scope principalmodel.SystemScope) (int, int, error) {
	if s == nil || s.runtime == nil {
		return 0, 0, recordTimerError(apperror.KindInternal, "backend.record_timer.runtime_unavailable", nil)
	}
	leases, err := s.ClaimDueRecordTimers(ctx, tenantID, now, limit, scope)
	if err != nil {
		return 0, 0, err
	}
	processed, settled := 0, 0
	var firstErr error
	principal := recordTimerWorkerPrincipal()
	principal.TenantID = tenantID
	for _, lease := range leases {
		payload := map[string]any{}
		if raw := strings.TrimSpace(fmt.Sprint(lease.Record.Data["payload_json"])); raw != "" {
			if err := json.Unmarshal([]byte(raw), &payload); err != nil {
				executionErr := recordTimerError(apperror.KindBadRequest, "backend.record_timer.payload_invalid", err)
				if failErr := s.FailRecordTimer(ctx, tenantID, lease, executionErr, now, scope); failErr != nil {
					return processed, settled, failErr
				}
				settled++
				if firstErr == nil {
					firstErr = executionErr
				}
				continue
			}
		}
		execution := RecordTimerExecution{
			TimerID: lease.Record.RecordID, TenantID: tenantID, ObjectKey: recordTimerString(lease.Record, "object_key"), RecordID: recordTimerString(lease.Record, "record_id"),
			TargetType: recordTimerString(lease.Record, "target_type"), TargetKey: recordTimerString(lease.Record, "target_key"),
			WorkloadKey: recordTimerString(lease.Record, "workload_key"), WorkloadDefinitionVersionID: recordTimerString(lease.Record, "workload_definition_version_id"),
			WorkloadDefinitionVersion: recordTimerInt(lease.Record.Data["workload_definition_version"], 0), WorkloadRoleKey: recordTimerString(lease.Record, "workload_role_key"),
			WorkloadInitiatorSubjectID: recordTimerString(lease.Record, "workload_initiator_subject_id"), Payload: payload, IdempotencyKey: lease.Record.RecordID,
		}
		if isProjectTimer(lease.Record) {
			execution.ProjectDispatch = &recordtimermodel.Dispatch{TimerID: lease.Record.RecordID, Owner: lease.Owner, Token: lease.Token}
		}
		if err := s.runtime.ExecuteRecordTimer(ctx, execution, principal); err != nil {
			if failErr := s.FailRecordTimer(ctx, tenantID, lease, err, now, scope); failErr != nil {
				return processed, settled, failErr
			}
			settled++
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		// Project targets commit their lease, event, business update and
		// Action receipt atomically. Other workers settle after dispatch.
		if execution.ProjectDispatch == nil {
			if err := s.FinishRecordTimer(ctx, tenantID, lease, now, scope); err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
		}
		processed++
		settled++
	}
	return processed, settled, firstErr
}

type RecordTimerBatchResult struct {
	Processed int
	Settled   int // Successful execution, scheduled retry, or terminal failure committed to storage.
}

func (s *RecordTimerApplicationService) ProcessDueForAllTenants(ctx context.Context, now time.Time, limit int, scope principalmodel.SystemScope) (RecordTimerBatchResult, error) {
	var result RecordTimerBatchResult
	if _, err := principalmodel.NewSystemCommandScope(scope); err != nil {
		return result, recordTimerError(apperror.KindForbidden, "backend.system_scope_required", err)
	}
	if now.IsZero() {
		now = s.worker.Clock.Now()
	}
	repository, ok := s.repository.(recordtimercontract.RecordTimerTenantRepository)
	if !ok {
		return result, recordTimerError(apperror.KindInternal, "backend.record_timer.tenant_repository_unavailable", nil)
	}
	object, err := s.objectForPrincipal(ctx, recordTimerWorkerPrincipal(), "record_timer")
	if err != nil {
		return result, err
	}
	tenants, err := repository.ListDueRecordTimerTenants(ctx, object, now)
	if err != nil {
		return result, recordTimerInternalError("list record timer tenants", err)
	}
	limit = recordTimerLimit(limit)
	if len(tenants) == 0 {
		return result, nil
	}
	s.recordTimerCursorMu.Lock()
	start := s.recordTimerCursor % len(tenants)
	s.recordTimerCursor = (s.recordTimerCursor + 1) % len(tenants)
	s.recordTimerCursorMu.Unlock()
	ordered := append(append([]string(nil), tenants[start:]...), tenants[:start]...)
	base, extra := limit/len(ordered), limit%len(ordered)
	var firstErr error
	for index, tenantID := range ordered {
		quota := base
		if index < extra {
			quota++
		}
		if quota == 0 {
			continue
		}
		processed, settled, processErr := s.processDueRecordTimers(ctx, tenantID, now, quota, scope)
		if processErr != nil && firstErr == nil {
			firstErr = processErr
		}
		result.Processed += processed
		result.Settled += settled
	}
	return result, firstErr
}

func (s *RecordTimerApplicationService) finishCommits(ctx context.Context, lease RecordTimerLease, now time.Time) ([]transactionmodel.RecordMutationCommit, error) {
	object, err := s.objectForPrincipal(ctx, recordTimerWorkerPrincipal(), "record_timer")
	if err != nil {
		return nil, err
	}
	eventObject, err := s.recordTimerEventObject(ctx)
	if err != nil {
		return nil, err
	}
	record := cloneRecordTimer(lease.Record)
	record.Data["status"], record.Data["fired_at"] = "fired", now.UTC().Format(time.RFC3339Nano)
	record.Data["lease_owner"], record.Data["lease_expires_at"] = "", ""
	record.UpdatedAt = now.UTC().Format(time.RFC3339Nano)
	eventCommit, err := buildRecordTimerEventCommit(eventObject, record, "succeeded", lease.Owner, "", "", "", now)
	if err != nil {
		return nil, err
	}
	commits := []transactionmodel.RecordMutationCommit{
		{Operation: "update", Object: object, Record: record, Conditions: map[string]any{"status": "leased", "lease_owner": lease.Owner, "fencing_token": lease.Token}},
		eventCommit,
	}

	return commits, nil
}
