package runtimehost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckModelGeneratedCode(t *testing.T) {
	const source = `{"schema_version":"1","project":{"key":"orders","name":"Orders","time_zone":"Asia/Shanghai","initial_tenant_administrator_role":"admin"},
 "objects":{"purchase":{"name":"Purchase","fields":{"reference":"text!;unique;max_length=28","note":"text"},
 "field_policies":{"reference":{"generated_code":{"prefix":"PO"}}}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`
	o := minimalHostOptions()
	o.ModelFile = filepath.Join(t.TempDir(), "model.json")
	check := func(s string) ProjectCheckResult {
		t.Helper()
		if err := os.WriteFile(o.ModelFile, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
		return CheckModel(o)
	}
	a := check(source)
	if a.State != projectCheckStateValid || a.ModelContentHash == "" {
		t.Fatalf("generated code: %+v", a.Diagnostics)
	}
	for _, s := range []string{strings.Replace(source, "PO", "SO", 1), strings.Replace(source, "Asia/Shanghai", "UTC", 1)} {
		if x := check(s); x.State != projectCheckStateValid || x.ModelContentHash == a.ModelContentHash {
			t.Fatalf("identity or validation: %+v", x)
		}
	}
	for _, key := range []string{"id", "tenant_id", "purchase_id", "owner_user_id", "created_at"} {
		if got := check(strings.ReplaceAll(source, "reference", key)); got.State != projectCheckStateInvalid {
			t.Fatalf("system field %s accepted", key)
		}
	}
	for _, tc := range []struct{ name, old, next string }{
		{"required", "text!", "text"}, {"unique", ";unique", ""}, {"default", "text!", "text!=FIXED"},
		{"type", "text!;unique;max_length=28", "integer!;unique"},
		{"short", "max_length=28", "max_length=27"}, {"long", "max_length=28", "min_length=29"},
		{"pattern", "max_length=28", "pattern=^AAA$"},
		{"prefix", "PO", "P-1"}, {"empty", "PO", ""}, {"size", "PO", "ABCDEFGHIJKLM"},
		{"sequence", `"PO"`, `"PO","sequence":"7"`}, {"clock", `"PO"`, `"PO","time_zone":"UTC"`},
		{"combined", `"generated_code":`, `"indexed":true,"generated_code":`},
		{"legacy", "generated_code", "auto_code"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := strings.Replace(source, tc.old, tc.next, 1)
			if s == source {
				t.Fatal("invalid fixture")
			}
			if got := check(s); got.State != projectCheckStateInvalid || len(got.Diagnostics) == 0 {
				t.Fatalf("invalid model accepted: %+v", got)
			}
		})
	}
}
