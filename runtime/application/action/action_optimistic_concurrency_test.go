package action

import (
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/mutation"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
)

func optimisticActionFixture(field string) (definitionmodel.ActionSchema, actionmodel.ActionInvocation, []transactionmodel.RecordMutationCommit) {
	action := definitionmodel.ActionSchema{Key: "case.assign", ObjectKey: "case", OptimisticConcurrency: true, ConcurrencyField: field}
	invocation := actionmodel.ActionInvocation{RecordID: "case-1", Input: map[string]any{"expected_updated_at": "client-v1", "expected_version": 7}}
	commits := []transactionmodel.RecordMutationCommit{{
		Operation: "update", Object: definitionmodel.ObjectSchema{Key: "case", Fields: []definitionmodel.FieldSchema{{Key: "version", Type: "integer"}, {Key: "revision", Type: "integer"}}},
		Record:     recordmodel.Record{RecordID: "case-1"},
		Optimistic: transactionmodel.OptimisticPrecondition{ExpectedUpdatedAt: "planner-current"},
	}}
	return action, invocation, commits
}

func TestActionOptimisticConcurrencyInjectsGovernedUpdatedAt(t *testing.T) {
	action, invocation, commits := optimisticActionFixture("updated_at")
	governed, err := enforceActionOptimisticConcurrency(action, invocation, commits)
	if err != nil {
		t.Fatal(err)
	}
	if got := governed[0].Optimistic.ExpectedUpdatedAt; got != "client-v1" {
		t.Fatalf("expected Runtime-owned caller token, got %q", got)
	}
	if commits[0].Optimistic.ExpectedUpdatedAt != "planner-current" {
		t.Fatal("input commits were mutated")
	}
}

func TestActionOptimisticConcurrencyInjectsBusinessVersionPredicate(t *testing.T) {
	action, invocation, commits := optimisticActionFixture("version")
	governed, err := enforceActionOptimisticConcurrency(action, invocation, commits)
	if err != nil {
		t.Fatal(err)
	}
	if governed[0].Optimistic.ExpectedVersion == nil || *governed[0].Optimistic.ExpectedVersion != 7 {
		t.Fatalf("optimistic metadata=%+v", governed[0].Optimistic)
	}
	if governed[0].Optimistic.VersionField != "version" || len(governed[0].Predicates) != 0 {
		t.Fatalf("expected one named optimistic condition, got %+v", governed[0])
	}
}

func TestActionRevisionPreservesHandlerGuards(t *testing.T) {
	action, invocation, commits := optimisticActionFixture("revision")
	commits[0].Predicates = []transactionmodel.MutationPredicate{
		{Field: "revision", Operator: "eq", Value: 7, ErrorCode: "project.conflict"},
	}
	governed, err := enforceActionOptimisticConcurrency(action, invocation, commits)
	if err != nil {
		t.Fatal(err)
	}
	guard := governed[0].Optimistic
	if guard.VersionField != "revision" || guard.ExpectedVersion == nil || *guard.ExpectedVersion != 7 || guard.ExpectedUpdatedAt != "planner-current" {
		t.Fatalf("lost storage or caller token: %+v", guard)
	}
	if commits[0].Predicates[0].ErrorCode != "project.conflict" || commits[0].Optimistic.ExpectedVersion != nil {
		t.Fatal("planner input mutated")
	}
	reject := func() {
		t.Helper()
		if _, err := enforceActionOptimisticConcurrency(action, invocation, commits); apperror.CodeOf(err) != "backend.action.optimistic_precondition_mismatch" {
			t.Fatalf("conflicting guard accepted: %v", err)
		}
	}
	commits[0].Predicates[0].Value = 6
	reject()
	commits[0].Predicates = nil
	commits[0].Optimistic = guard
	commits[0].Optimistic.VersionField = "version"
	reject()
	commits[0].Optimistic = transactionmodel.OptimisticPrecondition{}
	action.ConcurrencyField = "unknown"
	reject()
}

func TestActionRevisionRequiresExactInteger(t *testing.T) {
	action, invocation, commits := optimisticActionFixture("revision")
	for _, value := range []any{nil, true, 7.25, float64(1 << 53), "9223372036854775808"} {
		invocation.Input["expected_version"] = value
		if _, err := enforceActionOptimisticConcurrency(action, invocation, commits); apperror.CodeOf(err) != "backend.action.expected_version_required" {
			t.Fatalf("invalid token %v: %v", value, err)
		}
	}
}

func TestActionOptimisticConcurrencyFailsClosed(t *testing.T) {
	action, invocation, commits := optimisticActionFixture("updated_at")
	delete(invocation.Input, "expected_updated_at")
	if _, err := enforceActionOptimisticConcurrency(action, invocation, commits); apperror.CodeOf(err) != "backend.action.expected_updated_at_required" {
		t.Fatalf("missing-token error=%v", err)
	}
	invocation.Input["expected_updated_at"] = "client-v1"
	commits[0].Record.RecordID = "different"
	if _, err := enforceActionOptimisticConcurrency(action, invocation, commits); apperror.CodeOf(err) != "backend.action.optimistic_target_mutation_required" {
		t.Fatalf("missing-target error=%v", err)
	}
	commits = append(commits, commits[0])
	commits[0].Record.RecordID, commits[1].Record.RecordID = "case-1", "case-1"
	if _, err := enforceActionOptimisticConcurrency(action, invocation, commits); apperror.CodeOf(err) != "backend.action.optimistic_target_mutation_ambiguous" {
		t.Fatalf("ambiguous-target error=%v", err)
	}
}

func TestActionOptimisticConflictUsesRecordContractCode(t *testing.T) {
	err := mutation.MutationConflict("case", "case-1", mutation.MutationConflictOptimistic, nil)
	if code := apperror.CodeOf(normalizeActionInvocationError(err)); code != "backend.record.version_conflict" {
		t.Fatalf("code=%q", code)
	}
}
