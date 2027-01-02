package action

import (
	"fmt"
	"strings"

	"github.com/domainry/domainry-foundation/apperror"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
)

// enforceActionOptimisticConcurrency turns the published Action contract into
// a Runtime-owned compare-and-set precondition. Generated business code may
// use the client token while deriving its result, but correctness never
// depends on the Handler copying that token into its mutation.
func enforceActionOptimisticConcurrency(action definitionmodel.ActionSchema, invocation actionmodel.ActionInvocation, commits []transactionmodel.RecordMutationCommit) ([]transactionmodel.RecordMutationCommit, error) {
	if !action.OptimisticConcurrency {
		return commits, nil
	}
	if strings.TrimSpace(invocation.RecordID) == "" {
		return nil, optimisticContractError("backend.action.optimistic_record_required", action, "")
	}
	index, err := optimisticTargetCommit(action, invocation.RecordID, commits)
	if err != nil {
		return nil, err
	}
	result := append([]transactionmodel.RecordMutationCommit(nil), commits...)
	commit := result[index]
	field, valid := action.RevisionField(commit.Object)
	if !valid {
		return nil, optimisticContractError("backend.action.optimistic_precondition_mismatch", action, action.ConcurrencyField)
	}
	if field == "" {
		field = "updated_at"
		expected := strings.TrimSpace(fmt.Sprint(invocation.Input["expected_updated_at"]))
		if expected == "" || expected == "<nil>" {
			return nil, optimisticContractError("backend.action.expected_updated_at_required", action, field)
		}
		// The mutation planner normally carries the version it observed while
		// planning. Replace it with the caller's governed token so a Handler
		// cannot accidentally turn a stale command into a fresh write.
		commit.ExpectedUpdatedAt = ""
		commit.Optimistic.ExpectedUpdatedAt = expected
		result[index] = commit
		return result, nil
	}

	expected, ok := transactionmodel.ParseRecordVersion(invocation.Input["expected_version"])
	if !ok {
		return nil, optimisticContractError("backend.action.expected_version_required", action, field)
	}
	// Keep the planner's read timestamp and any handler-owned predicates.
	// Never overwrite a different check or modify the caller's predicate slice.
	if prior := commit.Optimistic.ExpectedVersion; prior != nil && (commit.Optimistic.VersionField != field || *prior != expected) {
		return nil, optimisticContractError("backend.action.optimistic_precondition_mismatch", action, field)
	}
	for _, predicate := range commit.Predicates {
		if strings.TrimSpace(predicate.Field) != field {
			continue
		}
		value, valid := transactionmodel.ParseRecordVersion(predicate.Value)
		if strings.TrimSpace(predicate.Operator) != "eq" || !valid || value != expected {
			return nil, optimisticContractError("backend.action.optimistic_precondition_mismatch", action, field)
		}
	}
	commit.Optimistic.VersionField, commit.Optimistic.ExpectedVersion = field, &expected
	result[index] = commit
	return result, nil
}

func optimisticTargetCommit(action definitionmodel.ActionSchema, recordID string, commits []transactionmodel.RecordMutationCommit) (int, error) {
	target := -1
	for index, commit := range commits {
		commitRecordID := strings.TrimSpace(commit.RecordID)
		if commitRecordID == "" {
			commitRecordID = strings.TrimSpace(commit.Record.RecordID)
		}
		if strings.TrimSpace(commit.Object.Key) != strings.TrimSpace(action.ObjectKey) || commitRecordID != strings.TrimSpace(recordID) || strings.TrimSpace(commit.Operation) == "create" {
			continue
		}
		if target >= 0 {
			return -1, optimisticContractError("backend.action.optimistic_target_mutation_ambiguous", action, strings.TrimSpace(action.ConcurrencyField))
		}
		target = index
	}
	if target < 0 {
		return -1, optimisticContractError("backend.action.optimistic_target_mutation_required", action, strings.TrimSpace(action.ConcurrencyField))
	}
	return target, nil
}

func optimisticContractError(code string, action definitionmodel.ActionSchema, field string) error {
	return apperror.New(apperror.KindBadRequest, code, nil, map[string]string{
		"action": strings.TrimSpace(action.Key), "field": strings.TrimSpace(field),
	})
}
