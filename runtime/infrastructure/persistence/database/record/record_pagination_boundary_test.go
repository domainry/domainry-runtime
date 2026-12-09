package record

import (
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestRecordPersistenceOwnsBothExplicitPaginationModes(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve record pagination source")
	}
	raw, err := os.ReadFile(strings.TrimSuffix(source, "record_pagination_boundary_test.go") + "record_query_store.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, required := range []string{"ModeOffset", "ModeCursor", ".Offset("} {
		if !strings.Contains(text, required) {
			t.Fatalf("record persistence lost %s pagination ownership", required)
		}
	}
	if strings.Contains(text, "AfterID") {
		t.Fatal("record persistence still exposes the id-only cursor contract")
	}
}

func TestActionRecordQueryUsesOpaqueCursorContract(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve record pagination source")
	}
	runtimeRoot := strings.TrimSuffix(source, "runtime/infrastructure/persistence/database/record/record_pagination_boundary_test.go")
	for _, relative := range []string{"pkg/runtimeext/transaction.go", "runtime/application/action/action_executor.go"} {
		raw, err := os.ReadFile(runtimeRoot + relative)
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		if !strings.Contains(text, "Cursor") || strings.Contains(text, "AfterID") {
			t.Errorf("Action query does not use the opaque cursor contract: %s", relative)
		}
	}
}
