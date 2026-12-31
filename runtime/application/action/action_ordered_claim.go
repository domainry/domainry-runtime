package action

import (
	"context"
	"strings"
	"sync"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	recordmutation "github.com/domainry/domainry-runtime/runtime/application/recordmutation"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
)

type OrderedClaimRecords interface {
	FirstClaimCandidate(context.Context, principalmodel.Principal, definitionmodel.ActionSchema, definitionmodel.OrderedClaim) (recordmodel.Record, bool, error)
	ClaimReceiptAllowed(context.Context, principalmodel.Principal, definitionmodel.ActionSchema, definitionmodel.OrderedClaim, string) (bool, error)
}

type claimExecution struct {
	mu     sync.Mutex
	grant  *definitionmodel.OrderedClaim
	called bool
	err    error
}

// Any failed or repeated call invalidates the Action, even when the
// Handler swallows its error. A retry is a replay of the entire receipt.
func (e *businessActionExecution) ClaimNext(ctx context.Context) (result runtimeext.ClaimResult, err error) {
	claim := &e.claim
	claim.mu.Lock()
	defer claim.mu.Unlock()
	defer func() {
		if err != nil {
			claim.err = err
		}
	}()
	if claim.called || claim.grant == nil || e.invocation.RecordID != "" || e.invocation.RunAs.Known ||
		!actionEffectAllows(e.action.EffectSet, e.action.ObjectKey, true) || strings.TrimSpace(e.invocation.IdempotencyKey) == "" {
		return result, apperror.New(apperror.KindForbidden, "backend.claim.denied", nil, nil)
	}
	claim.called = true
	if e.dependencies.OrderedClaims == nil || e.dependencies.PlanConditionalUpdateLockedRecord == nil {
		return result, missingExecutorPort("ordered_claim")
	}
	ctx, err = e.unitOfWork.beginWriting(ctx)
	if err != nil {
		return result, err
	}
	c := *claim.grant
	actor := e.invocation.Principal
	before, found, err := e.dependencies.OrderedClaims.FirstClaimCandidate(ctx, actor, e.action, c)
	if err != nil || !found {
		return result, err
	}

	key := e.action.ObjectKey
	resource, verb := definitionmodel.ActionPermissionSubject(e.action)
	authority := map[string][]string{key: {c.StatusField, c.ClaimedByField}}
	if _, versioned := before.Data["version"]; versioned {
		authority[key] = append(authority[key], "version")
	}
	ctx = recordmutation.WithMutationInvocation(ctx, recordmutation.MutationInvocation{
		Source: transactionmodel.MutationSourceAction, ActionKey: e.action.Key, IdempotencyKey: e.invocation.IdempotencyKey,
		ActionResource: resource, ActionOperation: verb, EffectAuthority: authority,
		AssuranceEvidence: e.invocation.AssuranceEvidence, WorkflowTriggers: []string{"action_executed:" + e.action.Key},
	})
	input := transactionmodel.ConditionalUpdateInput{
		Patch:      map[string]any{c.StatusField: c.ClaimedStatus, c.ClaimedByField: actor.UserID},
		Predicates: []transactionmodel.MutationPredicate{{Field: c.StatusField, Operator: "eq", Value: before.Data[c.StatusField], ErrorCode: "backend.claim.conflict"}},
	}
	if c.QueueField != "" {
		input.Predicates = append(input.Predicates, transactionmodel.MutationPredicate{Field: c.QueueField, Operator: "eq", Value: c.QueueValue, ErrorCode: "backend.claim.conflict"})
	}
	plan, _, err := e.dependencies.PlanConditionalUpdateLockedRecord(ctx, key, before, input, actor)
	if err != nil {
		return result, err
	}
	commit := plan.CanonicalCommit()
	row := commit.Record
	if commit.Operation != "update" || commit.Object.Key != key || row.RecordID != before.RecordID || row.Data[c.StatusField] != c.ClaimedStatus || row.Data[c.ClaimedByField] != actor.UserID ||
		commit.Optimistic.ExpectedUpdatedAt == "" || commit.Optimistic.ExpectedUpdatedAt != before.UpdatedAt || len(commit.Predicates) != len(input.Predicates) {
		return result, apperror.New(apperror.KindConflict, "backend.claim.conflict", nil, nil)
	}
	e.observeRecord(key, before)
	e.plans = append(e.plans, plan)
	if e.mutatedRecords == nil {
		e.mutatedRecords = map[string]recordmodel.Record{}
	}
	e.mutatedRecords[key+"\x00"+row.RecordID] = row
	e.trackRecordMutation(runtimeext.MutationUpdate, key, row.RecordID)
	return runtimeext.ClaimResult{Claimed: true, RecordID: row.RecordID}, nil
}

func (s *ActionApplicationService) authorizeClaimReceipt(ctx context.Context, in actionmodel.ActionInvocation, action definitionmodel.ActionSchema, grant *definitionmodel.OrderedClaim, result actionmodel.ActionInvocationResult) error {
	if grant == nil {
		return nil
	}
	executor := s.dependencies.BusinessHandlers
	if executor == nil || executor.dependencies.OrderedClaims == nil || result.Object == nil || result.Object.ActionKey != action.Key || result.Object.ObjectKey != action.ObjectKey || in.RunAs.Known {
		return receiptReadDenied()
	}
	id := ""
	for _, ref := range result.Object.UpdatedRecords {
		if ref.ObjectKey != action.ObjectKey {
			continue
		}
		if id != "" || strings.TrimSpace(ref.RecordID) == "" {
			return receiptReadDenied()
		}
		id = ref.RecordID
	}
	ok, err := executor.dependencies.OrderedClaims.ClaimReceiptAllowed(ctx, in.Principal, action, *grant, id)
	if err != nil || !ok {
		return receiptReadDenied()
	}
	return nil
}
