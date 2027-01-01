package trade

import (
	"os"
	"path/filepath"
	"testing"

	connector "github.com/domainry/domainry-connector-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimehost"
)

func TestTradeProject(t *testing.T) {
	source, err := Model()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "model.json")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	res := runtimehost.CheckProject(runtimehost.Options{
		Identity:  runtimehost.BuildIdentity{RuntimeVersion: "test", RuntimeextContractVersion: runtimeext.ContractVersion, ConnectorContractVersion: connector.ContractVersion},
		ModelFile: path, ProjectExtensions: Extensions,
	})
	if res.State != "valid" || res.ModelContentHash == "" {
		t.Fatalf("invalid trade project: %+v", res)
	}
	ext, err := Extensions(nil)
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]bool{}
	for _, h := range ext.BusinessHandlers {
		keys[h.Descriptor().ActionKey] = true
	}
	if keys["stock.open"] || len(ext.Definitions.RecordPolicies) == 0 {
		t.Fatal("trade must preserve purchase policies and forbid opening balances")
	}
	for _, key := range []string{"purchase.approve", "stock.register", "stock.receive", "stock.reserve", "stock.confirm", "stock.return", "stock.reconcile"} {
		if !keys[key] {
			t.Fatalf("missing %s", key)
		}
	}
}
