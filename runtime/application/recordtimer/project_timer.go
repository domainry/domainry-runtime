package recordtimer

import (
	"context"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/entityid"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordtimermodel "github.com/domainry/domainry-runtime/runtime/domain/recordtimer/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
)

const projectTimerPrefix = "project_timer:"

func isProjectTimer(row recordmodel.Record) bool {
	return strings.HasPrefix(recordTimerString(row, "purpose"), projectTimerPrefix)
}

// Revisions use separate rows. A retry cannot revive its predecessor or
// collide with another purpose on the same record. sequence is the immutable
// revision for this family of timers. The worker owns fencing_token.
func projectSchedule(t recordtimermodel.ProjectTimer, revision int, due time.Time) (RecordTimerSchedule, error) {
	if !t.Valid() || revision < 1 || revision > math.MaxInt32 {
		return RecordTimerSchedule{}, timerConflict()
	}
	// Exactly one live key per purpose. The tenant-scoped composite unique
	// index on record_timer also enforces this if two requests race.
	key, err := entityid.Derive("timer", "runtime.project.record-timer", t.ProjectKey, t.Tenant.String(), t.ObjectKey, t.RecordID, t.Grant.Purpose)
	if err != nil {
		return RecordTimerSchedule{}, err
	}
	return RecordTimerSchedule{
		TimerKey: key, ObjectKey: t.ObjectKey, RecordID: t.RecordID, Purpose: projectTimerPrefix + t.Grant.Purpose,
		TargetType: "action", TargetKey: t.Grant.TargetAction, ScheduleMode: "absolute", DueAt: due.UTC(), Timezone: "UTC",
		Sequence: int64(revision), PayloadJSON: "{}", MaxAttempts: 5, RetryDelaySeconds: 5, RetryMaxDelaySeconds: 300,
	}, nil
}

func timerConflict() error {
	return recordTimerError(apperror.KindConflict, "backend.record_timer.revision_conflict", nil)
}

// Execution identity keeps a new first revision distinct after old
// timers are retired and later removed by Lifecycle.
func projectRevisionID(spec RecordTimerSchedule, operationID string) (string, error) {
	if operationID == "" {
		return "", timerConflict()
	}
	return entityid.Derive("timer", "runtime.project.record-timer.revision", spec.TimerKey, operationID, strconv.FormatInt(spec.Sequence, 10))
}

func retireTimer(commit *transactionmodel.RecordMutationCommit) {
	commit.Record.Data["timer_key"] = "retired:" + commit.Record.RecordID
}

func (s *RecordTimerApplicationService) projectRow(ctx context.Context, t recordtimermodel.ProjectTimer, timerID string) (recordmodel.Record, error) {
	var zero recordmodel.Record
	if !t.Valid() || timerID == "" || len(timerID) > 128 {
		return zero, timerConflict()
	}
	object, err := s.objectForPrincipal(ctx, recordTimerWorkerPrincipal(), recordtimermodel.ObjectKey)
	if err != nil {
		return zero, err
	}
	row, found, err := s.repository.GetRecord(ctx, t.Tenant.String(), object, timerID)
	if err != nil {
		return zero, err
	}
	if !found {
		return zero, timerConflict()
	}
	spec, err := projectSchedule(t, recordTimerInt(row.Data["sequence"], 0), time.Time{})
	if err != nil {
		return zero, err
	}
	id, err := projectRevisionID(spec, recordTimerString(row, "operation_id"))
	if err != nil {
		return zero, err
	}
	if timerID != id || !matchesTimer(row, spec, id) {
		return zero, timerConflict()
	}
	return row, nil
}

func matchesTimer(row recordmodel.Record, spec RecordTimerSchedule, id string) bool {
	return !row.Deleted && row.RecordID == id && recordTimerString(row, "timer_key") == spec.TimerKey &&
		recordTimerString(row, "object_key") == spec.ObjectKey && recordTimerString(row, "record_id") == spec.RecordID &&
		recordTimerString(row, "purpose") == spec.Purpose && recordTimerString(row, "target_type") == "action" &&
		recordTimerString(row, "target_key") == spec.TargetKey && recordTimerInt(row.Data["sequence"], 0) == int(spec.Sequence) &&
		recordTimerString(row, "workload_key") == "" && recordTimerString(row, "payload_json") == "{}"
}

// PlanProjectChange returns commits to the caller's existing Action. No
// independent schedule or cancellation is allowed to survive its rollback.
func (s *RecordTimerApplicationService) PlanProjectChange(ctx context.Context, c recordtimermodel.Change) ([]transactionmodel.RecordMutationCommit, recordtimermodel.Reference, error) {
	var zero recordtimermodel.Reference
	now := s.worker.Clock.Now()
	t, ref := c.Timer, c.Expected
	cancel := t.Grant.Operation == definitionmodel.RecordTimerCancel
	validSchedule := t.Grant.Operation == definitionmodel.RecordTimerSchedule && c.DueAt.After(now)
	if !(validSchedule || cancel && c.DueAt.IsZero()) {
		return nil, zero, recordTimerError(apperror.KindBadRequest, "backend.record_timer.schedule_invalid", nil)
	}
	var current recordmodel.Record
	if ref != zero || cancel {
		row, err := s.projectRow(ctx, t, ref.TimerID)
		if err != nil {
			return nil, zero, err
		}
		if recordTimerString(row, "status") != "scheduled" || recordTimerInt(row.Data["sequence"], 0) != ref.Revision {
			return nil, zero, timerConflict()
		}
		current = row
	}
	if cancel {
		terminal, err := s.BuildRecordTimerTerminalMutation(ctx, current, "cancelled", now)
		if err != nil {
			return nil, zero, err
		}
		retireTimer(&terminal)
		return []transactionmodel.RecordMutationCommit{terminal}, ref, nil
	}
	// Storage has millisecond precision. Never round a deadline down.
	due := c.DueAt.UTC().Truncate(time.Millisecond)
	if due.Before(c.DueAt) {
		due = due.Add(time.Millisecond)
	}
	if due.Year() > 9999 {
		return nil, zero, recordTimerError(apperror.KindBadRequest, "backend.record_timer.schedule_invalid", nil)
	}
	next, err := projectSchedule(t, ref.Revision+1, due)
	if err != nil {
		return nil, zero, err
	}
	var commits []transactionmodel.RecordMutationCommit
	if ref == zero {
		create, err := s.BuildRecordTimerMutation(ctx, t.Tenant.String(), next, now)
		if err != nil {
			return nil, zero, err
		}
		page, err := s.repository.ListRecords(ctx, t.Tenant.String(), create.Object, recordmodel.RecordListQuery{
			AuthorizationMode: recordmodel.RecordQueryAuthorizationUnrestricted,
			Pagination:        recordmodel.OffsetPage(1, 1), Filters: map[string]any{"timer_key": next.TimerKey, "purpose": next.Purpose},
			Sort: []recordmodel.RecordSortRule{{Field: recordmodel.IDField, Direction: "asc"}},
		})
		if err != nil {
			return nil, zero, err
		}
		if len(page.Items) > 0 {
			return nil, zero, timerConflict()
		}
		commits = []transactionmodel.RecordMutationCommit{create}
	} else {
		commits, err = s.BuildRecordTimerSupersedeMutations(ctx, t.Tenant.String(), current, next, now)
		if err != nil {
			return nil, zero, err
		}
		retireTimer(&commits[0])
	}
	id, err := projectRevisionID(next, c.OperationID)
	if err != nil {
		return nil, zero, err
	}
	create := &commits[len(commits)-1]
	create.Record.RecordID = id
	create.Record.Data["operation_id"] = c.OperationID
	return commits, recordtimermodel.Reference{TimerID: id, Revision: ref.Revision + 1}, nil
}

// Reject stale workers before they can claim the Action receipt. If
// the lease expires during execution the next owner must still be able
// to retry, so lost leases must never produce a terminal Action failure.
func (s *RecordTimerApplicationService) ProjectDispatchDeadline(ctx context.Context, t recordtimermodel.ProjectTimer, dispatch recordtimermodel.Dispatch) (time.Time, error) {
	_, expires, err := s.projectLease(ctx, t, dispatch)
	return expires, err
}

func (s *RecordTimerApplicationService) projectLease(ctx context.Context, t recordtimermodel.ProjectTimer, dispatch recordtimermodel.Dispatch) (RecordTimerLease, time.Time, error) {
	if t.Grant.Operation != definitionmodel.RecordTimerFire || dispatch.TimerID == "" || dispatch.Owner == "" || dispatch.Token < 1 {
		return RecordTimerLease{}, time.Time{}, timerConflict()
	}
	row, err := s.projectRow(ctx, t, dispatch.TimerID)
	if err != nil {
		return RecordTimerLease{}, time.Time{}, err
	}
	expires, err := time.Parse(time.RFC3339Nano, recordTimerString(row, "lease_expires_at"))
	if err != nil || !expires.After(s.worker.Clock.Now()) || recordTimerString(row, "status") != "leased" ||
		recordTimerString(row, "lease_owner") != dispatch.Owner || recordTimerInt(row.Data["fencing_token"], 0) != dispatch.Token {
		return RecordTimerLease{}, time.Time{}, recordTimerError(apperror.KindUnavailable, "backend.record_timer.lease_lost", nil)
	}
	return RecordTimerLease{Record: row, Owner: dispatch.Owner, Token: dispatch.Token}, expires, nil
}

// The final update compares owner, token and status again, covering a
// competing reclaim between planning and commit. Losing that race rolls
// back both the business change and the success receipt.
func (s *RecordTimerApplicationService) PlanProjectCompletion(ctx context.Context, t recordtimermodel.ProjectTimer, dispatch recordtimermodel.Dispatch) ([]transactionmodel.RecordMutationCommit, error) {
	lease, _, err := s.projectLease(ctx, t, dispatch)
	if err != nil {
		return nil, err
	}
	commits, err := s.finishCommits(ctx, lease, s.worker.Clock.Now())
	if err != nil {
		return nil, err
	}
	retireTimer(&commits[0])
	return commits, nil
}
