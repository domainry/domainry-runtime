package action

import (
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
	"strings"
	"testing"
)

func TestLinkRequiresCommittedRecordAndGrant(t *testing.T) {
	e := &businessActionExecution{}
	e.identity.ExecutionID = "execution"
	e.identity.ObjectKey = "course"
	e.principal.UserID = "teacher"
	g := runtimeext.ActionConnectorCapability{ConnectorKey: "crm", ConnectionKey: "one", OperationKey: "list", Mode: runtimeext.ConnectorModeCall, Effect: runtimeext.ConnectorEffectRead, ContractSHA256: strings.Repeat("b", 64)}
	e.connectorGrants = []runtimeext.ActionConnectorCapability{g}
	link := runtimeext.ResourceLink{Record: "one", External: "42", Kind: "listing"}
	other := g
	other.ConnectionKey = "two"
	if e.StageResourceLink(other, link) == nil {
		t.Fatal("cross connection")
	}
	if err := e.StageResourceLink(g, link); err != nil {
		t.Fatal(err)
	}
	commits := make([]transactionmodel.RecordMutationCommit, 1)
	commits[0].Object.Key = "course"
	commits[0].RecordID = "other"
	if e.appendResourceLinks(commits) == nil {
		t.Fatal("unrelated mutation")
	}
	commits[0].RecordID = "one"
	if err := e.appendResourceLinks(commits); err != nil || len(commits[0].Outbox) != 1 || commits[0].Outbox[0].Payload["actor"] != "teacher" {
		t.Fatal(err)
	}
}
