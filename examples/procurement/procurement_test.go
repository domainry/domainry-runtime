package procurement_test

import (
	"testing"

	connector "github.com/domainry/domainry-connector-sdk"
	"github.com/domainry/domainry-runtime/examples/procurement"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimehost"
)

func TestPublicProjectCheck(t *testing.T) {
	res := runtimehost.CheckProject(runtimehost.Options{
		Identity:  runtimehost.BuildIdentity{RuntimeVersion: "test", RuntimeextContractVersion: runtimeext.ContractVersion, ConnectorContractVersion: connector.ContractVersion},
		ModelFile: "model.json", ProjectExtensions: procurement.Extensions,
	})
	if res.State != "valid" || res.ModelContentHash == "" {
		t.Fatalf("invalid purchase project: %+v", res)
	}
}
