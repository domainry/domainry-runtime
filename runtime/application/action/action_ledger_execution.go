package action

import (
	"context"
	"strings"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordservice "github.com/domainry/domainry-runtime/runtime/domain/record/service"
)

// Only the transaction that owns the Action receipt can open a journal.
// Ledger writes must not run on an independently acquired connection.
type ledgerTransaction interface {
	OpenLedger(recordmodel.LedgerStream) (*recordservice.Ledger, error)
}

func (e *businessActionExecution) openLedger(ctx context.Context, key, operation string) (*recordservice.Ledger, error) {
	if e.ledgerErr != nil {
		return nil, e.ledgerErr
	}
	denied := func() error { return apperror.New(apperror.KindForbidden, "backend.ledger.grant_denied", nil, nil) }
	actor := e.invocation.Principal
	if key == "" || strings.TrimSpace(key) != key || !e.hasObjectOperation(key, operation) || !actor.HasPermission(e.action.Key) || actor.UserID == "" {
		return nil, denied()
	}
	if e.dependencies.ObjectForKey == nil || e.dependencies.ProjectKey == nil {
		return nil, missingExecutorPort("ledger_schema")
	}
	obj, found := e.dependencies.ObjectForKey(key)
	if !found || obj.LedgerPolicy == nil || obj.LedgerPolicy.AccountObject != e.action.ObjectKey || obj.Key != key {
		return nil, denied()
	}
	full := operation == runtimeext.ObjectCapabilityLedgerReplay
	if full && (e.action.Kind != runtimeext.HandlerKindObjectOperation || e.invocation.RecordID != "") ||
		!full && (e.action.Kind != runtimeext.HandlerKindRecordOperation || e.invocation.RecordID == "") {
		return nil, denied()
	}
	txCtx, err := e.unitOfWork.beginWriting(ctx)
	if err != nil {
		return nil, err
	}
	tx, ok := e.unitOfWork.transaction.(ledgerTransaction)
	if !ok {
		return nil, missingExecutorPort("ledger_transaction")
	}
	if !full {
		// Check the real caller against the locked account. A handler's effect
		// grants must not select an arbitrary account or bypass its data scope.
		if e.dependencies.GetRecordForUpdate == nil {
			return nil, missingExecutorPort("ledger_account")
		}
		account, err := e.dependencies.GetRecordForUpdate(txCtx, e.action.ObjectKey, e.invocation.RecordID, actor)
		if err != nil {
			return nil, err
		}
		if account.RecordID != e.invocation.RecordID || account.Deleted {
			return nil, denied()
		}
		e.observeRecord(e.action.ObjectKey, account)
	}
	if e.dependencies.ActionScopeAllows == nil {
		return nil, denied()
	}
	allowed, err := e.dependencies.ActionScopeAllows(txCtx, actor, e.action, e.invocation.RecordID)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, denied()
	}
	e.ledgerAccessed = true
	return tx.OpenLedger(recordmodel.LedgerStream{TenantID: actor.TenantID, ApplicationKey: e.dependencies.ProjectKey(), Object: obj})
}

// A write can fail between inserting the entry and advancing the head.
// Remember every error so even a handler that swallows it cannot commit.
func (e *businessActionExecution) postLedger(ctx context.Context, key, operation string, p recordmodel.LedgerPosting) (runtimeext.LedgerReceipt, error) {
	ledger, err := e.openLedger(ctx, key, operation)
	if err != nil {
		e.ledgerErr = err
		return runtimeext.LedgerReceipt{}, err
	}
	p.AccountID, p.ActorID = e.invocation.RecordID, e.invocation.Principal.UserID
	result, err := ledger.Post(ctx, p)
	if err != nil {
		e.ledgerErr = err
		return runtimeext.LedgerReceipt{}, err
	}
	if result.Replayed {
		if !e.ledgerStaged[result.EntryID] {
			e.ledgerReplayed = true
		}
	} else {
		if e.ledgerStaged == nil {
			e.ledgerStaged = map[string]bool{}
		}
		e.ledgerStaged[result.EntryID] = true
	}
	return runtimeext.LedgerReceipt{EntryID: result.EntryID, Replayed: result.Replayed}, nil
}

func (e *businessActionExecution) StageLedgerEntry(ctx context.Context, r runtimeext.LedgerEntryRequest) (runtimeext.LedgerReceipt, error) {
	return e.postLedger(ctx, r.LedgerKey, runtimeext.ObjectCapabilityLedgerPost, recordmodel.LedgerPosting{
		SourceReference: r.SourceReference, BusinessKey: r.BusinessKey, RuleVersion: r.RuleVersion, BusinessAt: r.BusinessAt,
		EntryKind: r.EntryKind, Direction: r.Direction, BalanceBucket: r.BalanceBucket, Currency: r.Currency, Amount: r.Amount,
	})
}

func (e *businessActionExecution) StageLedgerReversal(ctx context.Context, r runtimeext.LedgerReversalRequest) (runtimeext.LedgerReceipt, error) {
	return e.postLedger(ctx, r.LedgerKey, runtimeext.ObjectCapabilityLedgerReverse, recordmodel.LedgerPosting{
		SourceReference: r.SourceReference, BusinessKey: r.BusinessKey, RuleVersion: r.RuleVersion, BusinessAt: r.BusinessAt, ReversalOf: r.OriginalEntryID,
	})
}

func (e *businessActionExecution) readLedger(ctx context.Context, r runtimeext.LedgerReadRequest, operation string) (runtimeext.LedgerReplayResult, error) {
	var out runtimeext.LedgerReplayResult
	ledger, err := e.openLedger(ctx, r.LedgerKey, operation)
	if err != nil {
		return out, err
	}
	if len(e.ledgerStaged) > 0 {
		return out, apperror.New(apperror.KindConflict, "backend.ledger.read_after_stage", nil, nil)
	}
	full := operation == runtimeext.ObjectCapabilityLedgerReplay
	request := recordservice.LedgerRead{AsOf: r.AsOf, AccountID: e.invocation.RecordID, Scheduled: full && e.invocation.Source == actionmodel.ActionSourceScheduler}
	result, err := ledger.Replay(ctx, request)
	if err != nil {
		return out, err
	}
	if full {
		out.Entries, out.LastHash = result.Entries, result.LastHash
	}
	for _, b := range result.Balances {
		if !full && b.Key.AccountID != e.invocation.RecordID {
			continue
		}
		out.Balances = append(out.Balances, runtimeext.LedgerBalance{AccountID: b.Key.AccountID, Currency: b.Key.Currency, Bucket: b.Key.Bucket, Amount: b.Amount})
	}
	return out, nil
}

func (e *businessActionExecution) ReadLedgerBalance(ctx context.Context, r runtimeext.LedgerReadRequest) ([]runtimeext.LedgerBalance, error) {
	out, err := e.readLedger(ctx, r, runtimeext.ObjectCapabilityLedgerBalance)
	return out.Balances, err
}

func (e *businessActionExecution) ReplayLedger(ctx context.Context, r runtimeext.LedgerReadRequest) (runtimeext.LedgerReplayResult, error) {
	return e.readLedger(ctx, r, runtimeext.ObjectCapabilityLedgerReplay)
}

func usesLedger(d runtimeext.HandlerDescriptor) bool {
	for _, c := range d.ObjectCapabilities {
		for _, op := range c.Operations {
			switch strings.TrimSpace(op) {
			case runtimeext.ObjectCapabilityLedgerPost, runtimeext.ObjectCapabilityLedgerReverse, runtimeext.ObjectCapabilityLedgerBalance, runtimeext.ObjectCapabilityLedgerReplay:
				return true
			}
		}
	}
	return false
}

// Recheck operation scope and record visibility before disclosing sensitive
// Action results such as account balances or a timer reference.
func (s *ActionApplicationService) authorizeScopedReceipt(ctx context.Context, in actionmodel.ActionInvocation, action definitionmodel.ActionSchema) error {
	executor := s.dependencies.BusinessHandlers
	if executor == nil || executor.dependencies.ActionScopeAllows == nil || !in.Principal.HasPermission(action.Key) {
		return receiptReadDenied()
	}
	allowed, err := executor.dependencies.ActionScopeAllows(ctx, in.Principal, action, in.RecordID)
	if err != nil || !allowed {
		return receiptReadDenied()
	}
	if in.RecordID != "" {
		return s.receiptRecordReadable(ctx, in.ObjectKey, in.RecordID, in.Principal)
	}
	return nil
}
