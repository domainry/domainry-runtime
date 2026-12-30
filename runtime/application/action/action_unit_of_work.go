package action

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	auditmodel "github.com/domainry/domainry-audit-sdk/contract"
	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/mutation"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actioncontract "github.com/domainry/domainry-runtime/runtime/domain/action/contract"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	actionruntime "github.com/domainry/domainry-runtime/runtime/domain/action/runtime"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
)

const actionDeferredCommitMaxAttempts = 3

// ActionUnitOfWorkManager creates the Runtime-owned commit boundary shared by
// System Operations and Business Handlers. Executors may only describe
// canonical mutations; they cannot commit or roll back storage themselves.
type ActionUnitOfWorkManager struct {
	executions *actionruntime.ActionExecutionRuntime
}

type actionUnitOfWork struct {
	manager                         *ActionUnitOfWorkManager
	claim                           actionmodel.ActionExecutionClaimResult
	phases                          *actionExecutionPhaseMachine
	mu                              sync.Mutex
	transaction                     actioncontract.ActionExecutionTransaction
	activeSynchronousConnectorCalls int
	synchronousConnectorCallsIssued int
	externalReceipts                []string
}

type actionSynchronousConnectorCallLease struct {
	unitOfWork *actionUnitOfWork
	requestID  string
	once       sync.Once
}

// ConnectorRequestID is an internal host handshake. It gives every external
// call inside one Action execution a stable, distinct Integration identity
// without widening the project-facing SynchronousConnectorCallLease contract.
func (l *actionSynchronousConnectorCallLease) ConnectorRequestID() string {
	if l == nil {
		return ""
	}
	return l.requestID
}

func (l *actionSynchronousConnectorCallLease) Release() {
	if l == nil {
		return
	}
	l.once.Do(func() {
		if l.unitOfWork == nil {
			return
		}
		l.unitOfWork.mu.Lock()
		defer l.unitOfWork.mu.Unlock()
		if l.unitOfWork.activeSynchronousConnectorCalls > 0 {
			l.unitOfWork.activeSynchronousConnectorCalls--
		}
	})
}

func NewActionUnitOfWorkManager(executions *actionruntime.ActionExecutionRuntime) *ActionUnitOfWorkManager {
	return &ActionUnitOfWorkManager{executions: executions}
}

func (m *ActionUnitOfWorkManager) ValidationErrors() []error {
	if m == nil || !m.executions.Available() {
		return []error{fmt.Errorf("action unit of work execution store is required")}
	}
	if !m.executions.TransactionAvailable() {
		return []error{fmt.Errorf("action unit of work transaction store is required")}
	}
	return nil
}

func (m *ActionUnitOfWorkManager) begin(ctx context.Context, invocation actionmodel.ActionInvocation, action definitionmodel.ActionSchema) (actionmodel.ActionInvocationResult, *actionUnitOfWork, bool, error) {
	if m == nil {
		m = NewActionUnitOfWorkManager(nil)
	}
	fingerprint := actionInvocationFingerprint(invocation, action.Key)
	var cached actionmodel.ActionInvocationResult
	var claim actionmodel.ActionExecutionClaimResult
	var replay bool
	var err error
	if invocation.RecordID == "" {
		var object actionmodel.ActionObjectResult
		object, claim, replay, err = m.executions.BeginObject(ctx, action.ObjectKey, action.Key, invocation.IdempotencyKey, fingerprint, invocation.Principal, invocation.PreventExecutionReclaim)
		if replay {
			cached = invocationResultFromObject(invocation, action, object)
		}
	} else {
		var record actionmodel.ActionResult
		record, claim, replay, err = m.executions.BeginRecord(ctx, action.ObjectKey, invocation.RecordID, action.Key, invocation.IdempotencyKey, fingerprint, invocation.Principal, invocation.PreventExecutionReclaim)
		if replay {
			cached = invocationResultFromRecord(invocation, action, record)
		}
	}
	return cached, &actionUnitOfWork{manager: m, claim: claim, phases: newActionExecutionPhaseMachine()}, replay, err
}

func (u *actionUnitOfWork) executionID() string {
	if u == nil {
		return ""
	}
	return strings.TrimSpace(u.claim.Execution.OperationID)
}

func (u *actionUnitOfWork) commit(ctx context.Context, result any, commits []transactionmodel.RecordMutationCommit, audits []auditmodel.AuditEvent) error {
	if u == nil || u.manager == nil {
		return nil
	}
	openedForCommit := u.transaction == nil
	if u.transaction == nil {
		if _, err := u.beginWriting(ctx); err != nil {
			return err
		}
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.activeSynchronousConnectorCalls > 0 {
		return apperror.New(apperror.KindConflict, runtimeext.ActionWriteDuringConnectorCallErrorCode, nil, nil)
	}
	for attempt := 1; ; attempt++ {
		err := u.manager.executions.CommitTransaction(ctx, u.transaction, u.claim, result, commits, audits)
		if err == nil {
			return u.phases.commit()
		}
		if !openedForCommit ||
			attempt == actionDeferredCommitMaxAttempts ||
			!mutation.IsTransactionTransient(err, "") ||
			mutation.IsTransactionCommitUnknown(err) {
			if !mutation.IsTransactionCommitUnknown(err) {
				_ = u.phases.rollBack()
			}
			return err
		}
		// A create-only Business Handler defers opening the physical transaction
		// until this commit. Its canonical mutations and receipt update are fully
		// transactional, so a known PostgreSQL serialization/deadlock rollback can
		// be retried without rerunning the Handler or repeating external effects.
		_ = u.transaction.RollBack(context.WithoutCancel(ctx))
		delay := time.Duration(1<<(attempt-1)) * 5 * time.Millisecond
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			_ = u.phases.rollBack()
			return errors.Join(err, ctx.Err())
		case <-timer.C:
		}
		transaction, beginErr := u.manager.executions.BeginTransaction(ctx)
		if beginErr != nil {
			_ = u.phases.rollBack()
			return errors.Join(err, beginErr)
		}
		u.transaction = transaction
	}
}

func (u *actionUnitOfWork) beginWriting(ctx context.Context) (context.Context, error) {
	if u == nil || u.manager == nil {
		return ctx, apperror.New(apperror.KindInternal, "backend.action.transaction_unavailable", nil, nil)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.activeSynchronousConnectorCalls > 0 {
		return ctx, apperror.New(apperror.KindConflict, runtimeext.ActionWriteDuringConnectorCallErrorCode, nil, nil)
	}
	if u.transaction != nil {
		return u.transaction.Context(ctx), u.phases.beginWriting()
	}
	transaction, err := u.manager.executions.BeginTransaction(ctx)
	if err != nil {
		_ = u.phases.rollBack()
		return ctx, err
	}
	u.transaction = transaction
	if err := u.phases.beginWriting(); err != nil {
		_ = transaction.RollBack(ctx)
		return ctx, err
	}
	return transaction.Context(ctx), nil
}

// Resolving a record owner's organization locks metadata in the Action's
// transaction before the Handler starts. It is not a business mutation: keep
// local Workflow evidence reads available until the Handler begins writing.
// Synchronous Connector calls remain forbidden while this transaction is held.
func (u *actionUnitOfWork) beginRecordOwnerResolution(ctx context.Context) (context.Context, error) {
	if u == nil || u.manager == nil {
		return ctx, apperror.New(apperror.KindInternal, "backend.action.transaction_unavailable", nil, nil)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.phases.current() != runtimeext.ExecutionPhasePrewrite {
		return ctx, apperror.New(apperror.KindConflict, "backend.action.execution_phase_invalid", nil, nil)
	}
	if u.activeSynchronousConnectorCalls > 0 {
		return ctx, apperror.New(apperror.KindConflict, runtimeext.ActionWriteDuringConnectorCallErrorCode, nil, nil)
	}
	if u.transaction != nil {
		return u.transaction.Context(ctx), nil
	}
	transaction, err := u.manager.executions.BeginTransaction(ctx)
	if err != nil {
		_ = u.phases.rollBack()
		return ctx, err
	}
	u.transaction = transaction
	return transaction.Context(ctx), nil
}

// beginDeferredWriting closes the synchronous Connector-call window without
// taking a database connection. Create planners may resolve relations through
// independently composed modules backed by the same SQLite pool; opening the
// Action transaction first would retain the pool's sole connection while that
// resolver waits for another one. The physical transaction is still opened by
// a later locking operation or by commit, so all staged mutations remain part
// of the same atomic commit.
func (u *actionUnitOfWork) beginDeferredWriting(ctx context.Context) (context.Context, error) {
	if u == nil || u.manager == nil {
		return ctx, apperror.New(apperror.KindInternal, "backend.action.transaction_unavailable", nil, nil)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.activeSynchronousConnectorCalls > 0 {
		return ctx, apperror.New(apperror.KindConflict, runtimeext.ActionWriteDuringConnectorCallErrorCode, nil, nil)
	}
	if err := u.phases.beginWriting(); err != nil {
		return ctx, err
	}
	if u.transaction != nil {
		return u.transaction.Context(ctx), nil
	}
	return ctx, nil
}

func (u *actionUnitOfWork) acquireSynchronousConnectorCall() (runtimeext.SynchronousConnectorCallLease, error) {
	if u == nil {
		return nil, apperror.New(apperror.KindInternal, runtimeext.ConnectorActionExecutionRequiredErrorCode, nil, nil)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	phase := u.phases.current()
	if u.transaction != nil || !u.phases.allowsSynchronousConnectorCall() {
		return nil, apperror.New(apperror.KindConflict, runtimeext.ConnectorCallAfterWriteErrorCode, nil, map[string]string{"phase": string(phase)})
	}
	u.activeSynchronousConnectorCalls++
	u.synchronousConnectorCallsIssued++
	return &actionSynchronousConnectorCallLease{
		unitOfWork: u,
		requestID:  fmt.Sprintf("%s:connector:%d", u.executionID(), u.synchronousConnectorCallsIssued),
	}, nil
}

func (u *actionUnitOfWork) executionContext(ctx context.Context) context.Context {
	if u == nil {
		return ctx
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.transaction != nil {
		return u.transaction.Context(ctx)
	}
	return ctx
}

func (u *actionUnitOfWork) rollBack(ctx context.Context) {
	if u != nil {
		u.mu.Lock()
		defer u.mu.Unlock()
		if u.transaction != nil {
			_ = u.transaction.RollBack(ctx)
			u.transaction = nil
		}
		_ = u.phases.rollBack()
	}
}

func (u *actionUnitOfWork) fail(ctx context.Context, result actionmodel.ActionInvocationResult, err error, audits []auditmodel.AuditEvent) error {
	if u == nil || u.manager == nil || mutation.IsTransactionCommitUnknown(err) {
		return nil
	}
	return u.manager.executions.Fail(ctx, u.claim, result, err, audits)
}

func (m *ActionUnitOfWorkManager) executionRuntime() *actionruntime.ActionExecutionRuntime {
	if m == nil {
		return nil
	}
	return m.executions
}

// The host records only owner-generated identifiers, never payloads or secrets.
func (l *actionSynchronousConnectorCallLease) RecordExternalSuccess(ref string) {
	u := l.unitOfWork
	u.mu.Lock()
	defer u.mu.Unlock()
	if ref == "" {
		ref = l.requestID
	}
	u.externalReceipts = append(u.externalReceipts, ref)
}
func (u *actionUnitOfWork) reconciliationRefs() string {
	if u == nil {
		return ""
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return strings.Join(u.externalReceipts, ",")
}
