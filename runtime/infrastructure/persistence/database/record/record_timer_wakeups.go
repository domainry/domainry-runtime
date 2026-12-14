package record

import (
	"context"
	"time"

	workerplatform "github.com/domainry/domainry-foundation/worker"
	recordtimermodel "github.com/domainry/domainry-runtime/runtime/domain/recordtimer/model"
	transactioncontract "github.com/domainry/domainry-runtime/runtime/domain/transaction/contract"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
)

func recordTimerWakeup(tenantID string, commit transactionmodel.RecordMutationCommit, now time.Time) (workerplatform.DurableTaskLocator, bool) {
	if commit.Object.Key != recordtimermodel.ObjectKey || commit.Record.Deleted || commit.Record.Data["status"] != "scheduled" ||
		(commit.Operation != "create" && commit.Operation != "update") {
		return workerplatform.DurableTaskLocator{}, false
	}
	stamp, _ := commit.Record.Data["due_at"].(string)
	due, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil || due.After(now) {
		return workerplatform.DurableTaskLocator{}, false
	}
	return workerplatform.DurableTaskLocator{QueueKind: recordtimermodel.ObjectKey, TenantID: tenantID, TaskID: commit.Record.RecordID}, true
}

func (r RecordStore) registerRecordTimerWakeup(ctx context.Context, tenantID string, commit transactionmodel.RecordMutationCommit) error {
	if !transactioncontract.ActiveTransaction(ctx) {
		return nil
	}
	locator, ready := recordTimerWakeup(tenantID, commit, time.Now())
	if !ready {
		return nil
	}
	return transactioncontract.RegisterAfterCommit(ctx, transactioncontract.AfterCommitHook{
		Name: "wake record timer " + locator.TaskID, Purpose: transactioncontract.AfterCommitDurableWorkWakeup, DurableRecovery: true,
		Run: func(context.Context) error { r.store.WorkerWakeups().Publish(locator); return nil },
	})
}

func (r RecordStore) PublishCommittedRecordTimerWakeups(tenantID string, commits []transactionmodel.RecordMutationCommit) {
	now := time.Now()
	for _, commit := range commits {
		if locator, ready := recordTimerWakeup(tenantID, commit, now); ready {
			r.store.WorkerWakeups().Publish(locator)
			return // One signal is enough to wake the polling worker for this batch.
		}
	}
}
