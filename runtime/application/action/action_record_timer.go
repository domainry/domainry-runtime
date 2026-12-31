package action

import (
	"context"
	"sync"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordtimermodel "github.com/domainry/domainry-runtime/runtime/domain/recordtimer/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
)

// ProjectRecordTimers plans only. The Action owns the transaction and receipt.
type ProjectRecordTimers interface {
	ProjectDispatchDeadline(context.Context, recordtimermodel.ProjectTimer, recordtimermodel.Dispatch) (time.Time, error)
	PlanProjectChange(context.Context, recordtimermodel.Change) ([]transactionmodel.RecordMutationCommit, recordtimermodel.Reference, error)
	PlanProjectCompletion(context.Context, recordtimermodel.ProjectTimer, recordtimermodel.Dispatch) ([]transactionmodel.RecordMutationCommit, error)
}

type timerExecution struct {
	mu      sync.Mutex
	grant   *runtimeext.RecordTimerCapability
	commits []transactionmodel.RecordMutationCommit
	err     error
}

func timerDenied() error {
	return apperror.New(apperror.KindForbidden, "backend.record_timer.denied", nil, nil)
}

func requiresScopedReceipt(d runtimeext.HandlerDescriptor) bool {
	return d.RecordTimer != nil || usesLedger(d)
}

// An ordinary business job also carries ActionSourceRecordTimer. Only the
// dedicated dispatcher can supply the lease that authorizes a timer target.
func validTimerDispatch(entry ActionCatalogEntry, in actionmodel.ActionInvocation, source actionmodel.ActionSource) bool {
	g := entry.HandlerBinding.Descriptor.RecordTimer
	if g == nil {
		return in.TimerDispatch == nil
	}
	if entry.Owner != ActionOwnerBusinessHandler || in.RecordID == "" || in.RunAs.Known || in.IdempotencyKey == "" {
		return false
	}
	if g.Operation != runtimeext.RecordTimerFire {
		return in.TimerDispatch == nil && in.Principal.Known && in.Principal.AccessBundle != nil && in.Principal.Workload == nil && in.Principal.UserID != "" && in.Principal.HasPermission(entry.Definition.Key)
	}
	lease := in.TimerDispatch
	return source == actionmodel.ActionSourceRecordTimer && lease != nil && lease.TimerID == in.IdempotencyKey &&
		lease.Owner != "" && lease.Token > 0 && g.TargetAction == entry.Definition.Key && len(in.Input) == 0 &&
		in.Principal.SystemScope.Valid() && in.Principal.AccessBundle == nil && in.Principal.HasExactPermission(g.TargetAction)
}

func (d BusinessHandlerExecutionDependencies) projectTimer(in actionmodel.ActionInvocation, grant *runtimeext.RecordTimerCapability) (recordtimermodel.ProjectTimer, error) {
	if d.RecordTimers == nil || d.ProjectKey == nil {
		return recordtimermodel.ProjectTimer{}, missingExecutorPort("record_timer")
	}
	tenant, err := principalmodel.NewTenantID(in.Principal.TenantID)
	if err != nil {
		return recordtimermodel.ProjectTimer{}, timerDenied()
	}
	t := recordtimermodel.ProjectTimer{ProjectKey: d.ProjectKey(), Tenant: tenant, ObjectKey: in.ObjectKey, RecordID: in.RecordID, Grant: *grant}
	if !t.Valid() {
		return recordtimermodel.ProjectTimer{}, timerDenied()
	}
	return t, nil
}

func (s *ActionApplicationService) authorizeTimerInvocation(ctx context.Context, entry ActionCatalogEntry, in actionmodel.ActionInvocation, source actionmodel.ActionSource) (time.Time, error) {
	if !validTimerDispatch(entry, in, source) {
		return time.Time{}, timerDenied()
	}
	if in.TimerDispatch == nil {
		return time.Time{}, nil
	}
	if s.dependencies.BusinessHandlers == nil {
		return time.Time{}, timerDenied()
	}
	d := s.dependencies.BusinessHandlers.dependencies
	t, err := d.projectTimer(in, entry.HandlerBinding.Descriptor.RecordTimer)
	if err != nil {
		return time.Time{}, err
	}
	return d.RecordTimers.ProjectDispatchDeadline(ctx, t, *in.TimerDispatch)
}

func (e *businessActionExecution) timerAllowsRecord(object, id string) bool {
	return e.invocation.TimerDispatch == nil || object == e.action.ObjectKey && id == e.invocation.RecordID
}

func (e *businessActionExecution) StageRecordTimer(ctx context.Context, dueAt time.Time, expected runtimeext.RecordTimerReference) (runtimeext.RecordTimerReference, error) {
	return e.changeTimer(ctx, runtimeext.RecordTimerSchedule, dueAt, expected)
}
func (e *businessActionExecution) CancelRecordTimer(ctx context.Context, expected runtimeext.RecordTimerReference) error {
	_, err := e.changeTimer(ctx, runtimeext.RecordTimerCancel, time.Time{}, expected)
	return err
}
func (e *businessActionExecution) changeTimer(ctx context.Context, operation string, dueAt time.Time, expected runtimeext.RecordTimerReference) (ref runtimeext.RecordTimerReference, err error) {
	timer := &e.timer
	timer.mu.Lock()
	defer timer.mu.Unlock()
	defer func() {
		if err != nil {
			timer.err = err
		}
	}()
	if timer.err != nil || timer.grant == nil || timer.grant.Operation != operation || len(timer.commits) > 0 || e.dependencies.GetRecordForUpdate == nil || e.dependencies.ActionScopeAllows == nil {
		return ref, timerDenied()
	}
	t, err := e.dependencies.projectTimer(e.invocation, timer.grant)
	if err != nil {
		return ref, err
	}
	ctx, err = e.unitOfWork.beginWriting(ctx)
	if err != nil {
		return ref, err
	}
	actor := e.invocation.Principal
	// Never use an effect-derived write privilege to select the source.
	row, err := e.dependencies.GetRecordForUpdate(ctx, t.ObjectKey, t.RecordID, actor)
	if err != nil {
		return ref, err
	}
	ok, err := e.dependencies.ActionScopeAllows(ctx, actor, e.action, t.RecordID)
	if err != nil {
		return ref, err
	}
	if !ok || row.Deleted || row.RecordID != t.RecordID {
		return ref, timerDenied()
	}
	e.observeRecord(t.ObjectKey, row)
	timer.commits, ref, err = e.dependencies.RecordTimers.PlanProjectChange(ctx, recordtimermodel.Change{OperationID: e.identity.ExecutionID, Timer: t, Expected: expected, DueAt: dueAt})
	return ref, err
}

func (e *businessActionExecution) timerCommits(ctx context.Context, commits []transactionmodel.RecordMutationCommit) ([]transactionmodel.RecordMutationCommit, error) {
	timer := &e.timer
	timer.mu.Lock()
	defer timer.mu.Unlock()
	if timer.err != nil {
		return nil, timer.err
	}
	if timer.grant == nil {
		return commits, nil
	}
	if timer.grant.Operation != runtimeext.RecordTimerFire {
		if len(timer.commits) == 0 {
			return nil, apperror.New(apperror.KindConflict, "backend.record_timer.required", nil, nil)
		}
		return append(commits, timer.commits...), nil
	}
	// Even a trusted worker may only update this one record. Refuse a
	// Handler that changed the invocation target or silently skipped it.
	if e.invocation.TimerDispatch == nil || len(commits) != 1 || commits[0].Operation != "update" || commits[0].Object.Key != e.action.ObjectKey || commits[0].Record.RecordID != e.invocation.RecordID {
		return nil, timerDenied()
	}
	t, err := e.dependencies.projectTimer(e.invocation, timer.grant)
	if err != nil {
		return nil, err
	}
	ctx, err = e.unitOfWork.beginWriting(ctx)
	if err != nil {
		return nil, err
	}
	finish, err := e.dependencies.RecordTimers.PlanProjectCompletion(ctx, t, *e.invocation.TimerDispatch)
	if err != nil {
		return nil, err
	}
	if len(finish) != 2 {
		return nil, timerDenied()
	}
	return append(commits, finish...), nil
}
