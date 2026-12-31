package runtimehost

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCheckModelMultiSelectOptionsAndLimit(t *testing.T) {
	opts := minimalHostOptions()
	opts.ModelFile = filepath.Join(t.TempDir(), "model.json")
	check := func(decl string) ProjectCheckResult {
		t.Helper()
		body := `{"schema_version":"1","project":{"key":"support","name":"Support","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"ticket":{"name":"Ticket","fields":{"tags":"` + decl + `"}}},"roles":{"admin":{"name":"Admin","permissions":[]}}}`
		if err := os.WriteFile(opts.ModelFile, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		return CheckModel(opts)
	}
	const base = "multi_select[a|b|c]"
	a, b := check(base+";max_items=1"), check(base+";max_items=2")
	if a.State != projectCheckStateValid || b.State != projectCheckStateValid || a.ModelContentHash == b.ModelContentHash {
		t.Fatalf("max_items: %+v %+v", a, b)
	}
	for _, decl := range []string{base, base + ";max_items=1000", "multi_select![a]"} {
		if r := check(decl); r.State != projectCheckStateValid {
			t.Errorf("%s: %+v", decl, r.Diagnostics)
		}
	}
	for _, decl := range []string{"multi_select[a|a]", "multi_select[]", "multi_select[a|x y]", base + "=a", base + ";unique", base + ";max_items=0", base + ";max_items=1001", base + ";max_items=1.5", base + ";max_items=1;max_items=2", base + ";min_items=1", "text;max_items=1", "json;max_items=1", "json;max_json_bytes=50"} {
		if r := check(decl); r.State != projectCheckStateInvalid {
			t.Errorf("accepted %s", decl)
		}
	}
}
