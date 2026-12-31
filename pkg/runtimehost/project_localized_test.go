package runtimehost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckModelLocalized(t *testing.T) {
	const source = `{"schema_version":"1","project":{"key":"store","name":"Store","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"product":{"name":"Product","fields":{"title":"text!","sku":"text!;unique","status":"select![active|inactive]=active"},"field_policies":{"title":{"localized":true}}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`
	for _, tc := range []struct {
		name, from, to string
		valid          bool
	}{
		{"text", "", "", true},
		{"description", "text!", "long_text", true},
		{"false", "true", "false", false},
		{"unique", "text!", "text!;unique", false},
		{"composite", `"field_policies":`, `"unique_constraints":{"sku_title":{"fields":["sku","title"]}},"field_policies":`, false},
		{"conditional", `"field_policies":`, `"constraints":{"live_title":{"conditional_unique":{"fields":["title"],"condition_field":"status","condition_values":["active"]}}},"field_policies":`, false},
		{"numeric", "text!", "integer!", false},
		{"relation", "text!", "relation->product", false},
		{"invalid_type", "true", `"true"`, false},
		{"mix", "true", `true,"indexed":true`, false},
		{"missing", `"title":{"localized"`, `"missing":{"localized"`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := minimalHostOptions()
			opts.ModelFile = filepath.Join(t.TempDir(), "model.json")
			if err := os.WriteFile(opts.ModelFile, []byte(strings.Replace(source, tc.from, tc.to, 1)), 0600); err != nil {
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
