package runtime

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"runtime/debug"
	"slices"
	"strings"
	"testing"

	"github.com/domainry/domainry-foundation/moduleinfo"
	"github.com/domainry/domainry-orm/query"
)

type modulePin struct {
	Key                   string `json:"key"`
	Implementation        string `json:"implementation"`
	ImplementationVersion string `json:"implementation_version"`
	ImplementationSum     string `json:"implementation_sum"`
	SDK                   string `json:"sdk"`
	SDKVersion            string `json:"sdk_version"`
	SDKSum                string `json:"sdk_sum"`
	Contract              string `json:"capability_contract_sha256"`
}

type moduleSet struct {
	Version string      `json:"contract_version"`
	Digest  string      `json:"set_sha256"`
	Modules []modulePin `json:"modules"`
}

func contractDigest(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

// Bind the observed HTTP routes, capabilities and storage mode to the
// implementation and SDK linked into this binary, including MVS upgrades.
func observedModuleSet(t *testing.T, inventory moduleinfo.Inventory) moduleSet {
	t.Helper()
	info, ok := debug.ReadBuildInfo()
	if !ok {
		t.Fatal("missing Go build information")
	}
	deps := make(map[string]*debug.Module, len(info.Deps))
	for _, dep := range info.Deps {
		deps[dep.Path] = dep
	}
	require := func(path string) *debug.Module {
		dep := deps[path]
		if dep == nil || dep.Replace != nil || dep.Version == "" || dep.Sum == "" {
			t.Fatalf("missing or unpinned package %q: %+v", path, dep)
		}
		return dep
	}
	expected := []string{"agent", "audit", "data_exchange", "identity", "integration", "lifecycle", "metadata", "monitoring", "notification", "report", "scheduler"}
	if inventory.ContractVersion != moduleinfo.ContractVersion || len(inventory.Modules) != len(expected) {
		t.Fatalf("unexpected inventory version %q or size %d", inventory.ContractVersion, len(inventory.Modules))
	}
	set := moduleSet{Version: "domainry-runtime-module-set-v1"}
	for i, m := range inventory.Modules {
		if m.Key != expected[i] || m.Mode != moduleinfo.DeploymentModeModule || len(m.Capabilities) == 0 || len(m.HTTPAdapters) == 0 {
			t.Fatalf("missing or incomplete embedded module %q (got %q)", expected[i], m.Key)
		}
		storage := moduleinfo.Persistence{Mode: moduleinfo.PersistenceBorrowedHost, SchemaOwner: m.Key}
		if m.Key == "monitoring" {
			storage = moduleinfo.Persistence{Mode: moduleinfo.PersistenceNone}
		}
		if m.Persistence != storage {
			t.Fatalf("%s: unexpected storage %+v", m.Key, m.Persistence)
		}
		slices.Sort(m.Capabilities)
		impl := require("github.com/domainry/domainry-" + strings.ReplaceAll(m.Key, "_", "-"))
		sdk := require(impl.Path + "-sdk")
		set.Modules = append(set.Modules, modulePin{
			Key: m.Key, Implementation: impl.Path, ImplementationVersion: impl.Version, ImplementationSum: impl.Sum,
			SDK: sdk.Path, SDKVersion: sdk.Version, SDKSum: sdk.Sum, Contract: contractDigest(t, m),
		})
	}
	set.Digest = contractDigest(t, set.Modules)
	return set
}

type migrationReceipt struct {
	ID, AppliedAt  int64
	Path, Checksum string
}

func compositionReceipts(t *testing.T, host *Runtime, inventory moduleinfo.Inventory) []migrationReceipt {
	t.Helper()
	stmt, args, err := query.NewSelectBuilder(host.store.RuntimeRenderer(), "_schema_migrations").
		Columns("id", "applied_at", "path", "checksum", "dirty").OrderBy(query.Ascending("id")).Build()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := host.store.DB().QueryContext(t.Context(), stmt, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var receipts []migrationReceipt
	for rows.Next() {
		var r migrationReceipt
		var dirty bool
		if err := rows.Scan(&r.ID, &r.AppliedAt, &r.Path, &r.Checksum, &dirty); err != nil {
			t.Fatal(err)
		}
		if dirty || r.Checksum == "" || r.Path == "" {
			t.Fatalf("incomplete migration %q", r.Path)
		}
		receipts = append(receipts, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, m := range inventory.Modules {
		found := slices.ContainsFunc(receipts, func(r migrationReceipt) bool { return strings.HasPrefix(r.Path, "module_"+m.Key+"_") })
		if found != (m.Persistence.Mode == moduleinfo.PersistenceBorrowedHost) {
			t.Fatalf("unexpected migration ownership for %s", m.Key)
		}
	}
	return receipts
}

func TestFullModuleComposition(t *testing.T) {
	cfg := bootstrapTestConfig(t)
	var set moduleSet
	var receipts []migrationReceipt
	for _, name := range []string{"first_open", "reopen"} {
		if !t.Run(name, func(t *testing.T) {
			host := openCompositionHost(t, cfg)
			if host.Routes() == nil {
				t.Fatal("missing Runtime routes")
			}
			inventory, err := host.ModuleInventory()
			if err != nil {
				t.Fatal(err)
			}
			current := observedModuleSet(t, inventory)
			rows := compositionReceipts(t, host, inventory)
			if name == "first_open" {
				set, receipts = current, rows
			} else if set.Digest != current.Digest || !slices.Equal(receipts, rows) {
				t.Fatalf("reopen changed contracts (%s -> %s) or receipts (%d -> %d)", set.Digest, current.Digest, len(receipts), len(rows))
			}
			t.Logf("sqlite modules=%d set=%s ledger_rows=%d ledger_sha256=%s", len(current.Modules), current.Digest, len(rows), contractDigest(t, rows))
		}) {
			return
		}
	}
	data, err := json.MarshalIndent(set, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	if path := os.Getenv("RUNTIME_OBSERVED_MODULE_SET"); path != "" {
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile("../../../config/runtime-module-set.lock.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, want) {
		t.Fatalf("module set differs from lock, review RUNTIME_OBSERVED_MODULE_SET (observed %s)", set.Digest)
	}
}
