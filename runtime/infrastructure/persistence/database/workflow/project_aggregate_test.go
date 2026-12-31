package workflow

import (
	"errors"
	"testing"

	"github.com/domainry/domainry-foundation/mutation"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/appschema"
	"github.com/domainry/domainry-runtime/testsupport/aggregatefixture"
)

func TestProjectAggregateWorkflowConflictRollsBackDecisionAndRecords(t *testing.T) {
	f := newWorkflowDecisionEdgeFixture(t)
	b := aggregatefixture.Compile(t)
	scope := principalmodel.NewSystemScope(principalmodel.SystemScopeInstallation, "test workflow quotas")
	if err := appschema.NewApplicationSchemaStore(f.store).MaterializeProjectObjects(t.Context(), scope, b.Model); err != nil {
		t.Fatal(err)
	}
	store := newAgentWorkflowDecisionStore(f.store)
	decision := workflowDecisionEdgeCommit(f.task)
	decision.RecordMutations = []transactionmodel.RecordMutationCommit{b.Limit("p", 100), b.Line("a", "p", 120), b.Line("b", "p", -19)}
	committed, err := store.CommitWorkflowDecision(t.Context(), decision)
	var conflict *mutation.PolicyConflictError
	if committed || !errors.As(err, &conflict) || conflict.Code != "backend.policy.related_aggregate_invariant" {
		t.Fatalf("over limit: committed=%v error=%v", committed, err)
	}
	// The task must still be open and every business ID must be available.
	decision.RecordMutations[2] = b.Line("b", "p", -20)
	if committed, err = store.CommitWorkflowDecision(t.Context(), decision); err != nil || !committed {
		t.Fatalf("corrected decision: committed=%v error=%v", committed, err)
	}
	if committed, err = store.CommitWorkflowDecision(t.Context(), decision); committed || err != nil {
		t.Fatalf("duplicate decision: committed=%v error=%v", committed, err)
	}
}
