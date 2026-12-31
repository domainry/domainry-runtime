package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLedgerSigningMaterialIsOperatorOnly(t *testing.T) {
	const key = "RUNTIME_LEDGER_SIGNING_KEY"
	const material = "operator-only-32-byte-material-for-test"
	t.Setenv(key, material)
	defs := Definitions()
	d, ok := definitionByName(defs, key)
	if !ok || !d.Secret || d.Default != "[REDACTED]" {
		t.Fatal("ledger signing material missing from secret inventory")
	}
	cfg, snapshot, err := LoadContract(Source{Name: "operator", Values: map[string]string{key: material}})
	if err != nil || cfg.LedgerSigningKey != material || !snapshot.Entries[key].Redacted {
		t.Fatalf("operator config: %v", err)
	}
	for _, value := range []any{cfg, snapshot, defs} {
		data, err := json.Marshal(value)
		if err != nil || strings.Contains(string(data), material) {
			t.Fatalf("signing material leaked or encoding failed: %v", err)
		}
	}
	path := filepath.Join(t.TempDir(), "project.json")
	if err := os.WriteFile(path, []byte(`{"RUNTIME_LEDGER_SIGNING_KEY":"forbidden-project-value"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadWithProjectFile(path); err == nil || !strings.Contains(err.Error(), "secret configuration "+key) {
		t.Fatalf("project supplied signing material: %v", err)
	}
}
