package inventory

import (
	"testing"

	connector "github.com/domainry/domainry-connector-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimehost"
)

func TestInventoryProject(t *testing.T) {
	res := runtimehost.CheckProject(runtimehost.Options{
		Identity:  runtimehost.BuildIdentity{RuntimeVersion: "test", RuntimeextContractVersion: runtimeext.ContractVersion, ConnectorContractVersion: connector.ContractVersion},
		ModelFile: "model.json", ProjectExtensions: Extensions,
	})
	if res.State != "valid" || res.ModelContentHash == "" {
		t.Fatalf("invalid inventory project: %+v", res)
	}
}
