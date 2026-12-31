package recordmutation

import (
	"testing"

	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
)

func TestInvokingActionKeyRejectsUntrustedOrMismatchedSources(t *testing.T) {
	approved := MutationInvocation{Source: transactionmodel.MutationSourceAction, ActionKey: "order.approve", ActionResource: "order", ActionOperation: "approve"}
	if got := InvokingActionKey(WithMutationInvocation(t.Context(), approved)); got != "order.approve" {
		t.Fatalf("authorized action %q", got)
	}
	for _, source := range []transactionmodel.MutationSource{transactionmodel.MutationSourceHTTP, transactionmodel.MutationSourceProjectHTTP, transactionmodel.MutationSourceImport, transactionmodel.MutationSourceAutomation, transactionmodel.MutationSourceScheduler, transactionmodel.MutationSourceWorkflow, transactionmodel.MutationSourceIntegration, transactionmodel.MutationSourceInternal} {
		invocation := approved
		invocation.Source = source
		if key := InvokingActionKey(WithMutationInvocation(t.Context(), invocation)); key != "" {
			t.Fatalf("%s selected %s", source, key)
		}
	}
	approved.ActionOperation = "update"
	if InvokingActionKey(WithMutationInvocation(t.Context(), approved)) != "" || InvokingActionKey(t.Context()) != "" {
		t.Fatal("unauthorized operation selected approval")
	}
}
