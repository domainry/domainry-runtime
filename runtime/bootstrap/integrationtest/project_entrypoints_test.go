package integrationtest

import (
	"os"
	"path/filepath"
	"testing"

	connector "github.com/domainry/domainry-connector-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimehost"
	"github.com/domainry/domainry-runtime/testsupport/quoteproject"
)

// Check exactly the JSON and public handler registrations exercised by the
// SQLite Action tests. A fixture built only from internal schemas would miss
// a broken authoring or project-composition boundary.
func TestProjectBusinessEntrypoints(t *testing.T) {
	for _, tc := range []struct {
		name, model string
		extensions  runtimeext.ProjectExtensions
	}{
		{"state_machine", purchasePolicyProject, purchaseExtensions(false)},
		{"localized", productLocales, runtimeext.ProjectExtensions{BusinessHandlers: []runtimeext.BusinessHandler{productTextHandler{"translate"}, productTextHandler{"display"}, productTextHandler{"catalog"}, productTextHandler{"addproduct"}}}},
		{"dictionary", leadChannels, runtimeext.ProjectExtensions{BusinessHandlers: []runtimeext.BusinessHandler{channelAction{}}}},
		{"relation_guards", supplierProject, runtimeext.ProjectExtensions{BusinessHandlers: []runtimeext.BusinessHandler{placePurchase{}}}},
		{"retention", contractModel, contractExtensions()},
		{"ledger", ledgerProjectModel, walletExtensions()},
		{"resource_reference", businessResourceProject, runtimeext.ProjectExtensions{BusinessHandlers: []runtimeext.BusinessHandler{businessResourceAction{}}}},
		{"ordered_claim", supportQueue, ticketExtensions()},
		{"record_timer", quoteproject.Model, quoteproject.Extensions()},
		{"conditional_update", budgetProject, runtimeext.ProjectExtensions{BusinessHandlers: []runtimeext.BusinessHandler{spendBudget{runtimeext.ObjectCapabilityConditionalUpdate}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "model.json")
			if err := os.WriteFile(path, []byte(tc.model), 0600); err != nil {
				t.Fatal(err)
			}
			opts := runtimehost.Options{
				ModelFile:         path,
				Identity:          runtimehost.BuildIdentity{RuntimeVersion: "test", RuntimeextContractVersion: runtimeext.ContractVersion, ConnectorContractVersion: connector.ContractVersion},
				ProjectExtensions: func(runtimehost.ConnectorGateway) (runtimeext.ProjectExtensions, error) { return tc.extensions, nil },
			}
			model, project := runtimehost.CheckModel(opts), runtimehost.CheckProject(opts)
			if model.State != "valid" || project.State != "valid" || model.ModelContentHash == "" || project.ModelContentHash != model.ModelContentHash {
				t.Fatalf("model=%+v project=%+v", model, project)
			}
		})
	}
}
