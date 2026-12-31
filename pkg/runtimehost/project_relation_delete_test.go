package runtimehost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckModelRelationDelete(t *testing.T) {
	const src = `{"schema_version":"1",
 "project":{"key":"support","name":"Support","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"customer":{"name":"Customer","fields":{"name":"text!"}},
 "case_note":{"name":"Note","fields":{"contact":"relation->customer"},"field_policies":{"contact":{"on_delete":"set_null"}}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`
	for _, tc := range []struct {
		name, from, to string
		valid          bool
	}{
		{"optional static", "", "", true},
		{"restrict", "set_null", "restrict", true},
		{"required", "relation->", "relation!->", false},
		{"not a relation", "relation->customer", "text", false},
		{"unknown", "set_null", "detach", false},
		{"cascade", "set_null", "cascade", false},
		{"empty", "set_null", "", false},
		{"module target", "relation->customer", "relation->identity_user", false},
		{"append only", `"name":"Note"`, `"name":"Note","lifecycle_policy":{"mode":"append_only"}`, false},
		{"not updatable", `"name":"Note"`, `"name":"Note","capabilities":{"read":true}`, false},
		{"mixed", `"on_delete"`, `"indexed":true,"on_delete"`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := minimalHostOptions()
			opts.ModelFile = filepath.Join(t.TempDir(), "model.json")
			if err := os.WriteFile(opts.ModelFile, []byte(strings.Replace(src, tc.from, tc.to, 1)), 0600); err != nil {
				t.Fatal(err)
			}
			for _, check := range []func(Options) ProjectCheckResult{CheckModel, CheckProject} {
				got := check(opts)
				if tc.valid && got.State != projectCheckStateValid || !tc.valid && (got.State != projectCheckStateInvalid || len(got.Diagnostics) == 0) {
					t.Fatalf("valid=%v got %+v", tc.valid, got)
				}
			}
		})
	}
}
