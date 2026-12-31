package runtimehost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckModelConditionalUnique(t *testing.T) {
	const source = `{"schema_version":"1","project":{"key":"orders","name":"Orders","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"purchase":{"name":"Purchase","fields":{"status":"select![pending|active|closed]","code":"text","area":"text"},
 "constraints":{"live":{"conditional_unique":{"fields":["area","code"],"condition_field":"status","condition_values":["pending","active"]}}}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`
	opts := minimalHostOptions()
	opts.ModelFile = filepath.Join(t.TempDir(), "model.json")
	check := func(input string) ProjectCheckResult {
		t.Helper()
		if err := os.WriteFile(opts.ModelFile, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		return CheckModel(opts)
	}
	original := check(source)
	reordered := check(strings.Replace(source, `["pending","active"]`, `["active","pending"]`, 1))
	narrowed := check(strings.Replace(source, `["pending","active"]`, `["active"]`, 1))
	if original.State != projectCheckStateValid || reordered.State != projectCheckStateValid || narrowed.State != projectCheckStateValid ||
		original.ModelContentHash != reordered.ModelContentHash || original.ModelContentHash == narrowed.ModelContentHash {
		t.Fatalf("constraint identity: %v %v %v", original, reordered, narrowed)
	}
	for _, tc := range []struct{ name, old, next string }{
		{"unknown", `["area","code"]`, `["typo"]`},
		{"empty", `["area","code"]`, `[]`},
		{"repeated", `["area","code"]`, `["area","area"]`},
		{"discriminator", `["area","code"]`, `["area","status"]`},
		{"file", `"code":"text"`, `"code":"file"`},
		{"unconditional", `"code":"text"`, `"code":"text;unique"`},
		{"nullable", "select!", "select"},
		{"text", `"condition_field":"status"`, `"condition_field":"area"`},
		{"typo", `["pending","active"]`, `["enabled"]`},
		{"no_values", `["pending","active"]`, `[]`},
		{"duplicate_value", `["pending","active"]`, `["active","active"]`},
		{"duplicate_rule", `"live":`, `"second":{"conditional_unique":{"fields":["code","area"],"condition_field":"status","condition_values":["active","pending"]}},"live":`},
		{"duplicate_key", `"constraints":`, `"unique_constraints":{"live":{"fields":["code","area"]}},"constraints":`},
		{"other_unique", `"constraints":`, `"unique_constraints":{"all":{"fields":["code","area"]}},"constraints":`},
		{"empty_kind", `"live":`, `"empty":{},"live":`},
		{"bad_key", `"live":`, `"LIVE":`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := check(strings.Replace(source, tc.old, tc.next, 1))
			if result.State != projectCheckStateInvalid || len(result.Diagnostics) == 0 || !strings.HasPrefix(result.Diagnostics[0].Path, "/objects/purchase/constraints/") {
				t.Fatalf("%+v", result.Diagnostics)
			}
		})
	}
	if result := check(strings.Replace(source, `"live":`, `"sql":{"where":"raw"},"live":`, 1)); result.State != projectCheckStateInvalid {
		t.Fatal("open constraints accepted")
	}
}

func TestCheckModelTemporalExclusion(t *testing.T) {
	const source = `{"schema_version":"1","project":{"key":"rooms","name":"Rooms","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"booking":{"name":"Booking","fields":{"status":"select![active|cancelled|expired]","area":"text!","room":"integer!","start_at":"datetime!","end_at":"datetime!"},
 "constraints":{"slot":{"temporal_exclusion":{"scope_fields":["area","room"],"start_field":"start_at","end_field":"end_at","status_field":"status","excluded_statuses":["expired","cancelled"]}}}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`
	opts := minimalHostOptions()
	opts.ModelFile = filepath.Join(t.TempDir(), "model.json")
	check := func(input string) ProjectCheckResult {
		t.Helper()
		if err := os.WriteFile(opts.ModelFile, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		return CheckModel(opts)
	}
	original := check(source)
	reordered := check(strings.Replace(source, `["expired","cancelled"]`, `["cancelled","expired"]`, 1))
	all := check(strings.Replace(source, `,"status_field":"status","excluded_statuses":["expired","cancelled"]`, "", 1))
	if original.State != projectCheckStateValid || reordered.State != projectCheckStateValid || all.State != projectCheckStateValid || original.ModelContentHash != reordered.ModelContentHash || original.ModelContentHash == all.ModelContentHash {
		t.Fatalf("constraint identity: %v %v %v", original, reordered, all)
	}
	for _, tc := range []struct{ name, old, next string }{
		{"empty_scope", `["area","room"]`, `[]`},
		{"unknown_scope", `["area","room"]`, `["typo"]`},
		{"duplicate_scope", `["area","room"]`, `["room","room"]`},
		{"optional_scope", "integer!", "integer"},
		{"file", "integer!", "file!"},
		{"status_in_scope", `["area","room"]`, `["area","status"]`},
		{"start_in_scope", `["area","room"]`, `["start_at"]`},
		{"same_boundary", `"end_field":"end_at"`, `"end_field":"start_at"`},
		{"unknown_boundary", `"end_field":"end_at"`, `"end_field":"typo"`},
		{"date", "datetime!", "date!"},
		{"optional_start", "datetime!", "datetime"},
		{"optional_status", "select!", "select"},
		{"missing_status", `"status_field":"status",`, ""},
		{"no_exclusions", `["expired","cancelled"]`, `[]`},
		{"exclude_all", `["expired","cancelled"]`, `["active","cancelled","expired"]`},
		{"unknown_status", `["expired","cancelled"]`, `["unknown"]`},
		{"duplicate_status", `["expired","cancelled"]`, `["expired","expired"]`},
		{"two_kinds", `"slot":{`, `"slot":{"conditional_unique":{"fields":["room"],"condition_field":"status","condition_values":["active"]},`},
		{"duplicate", `"slot":`, `"other":{"temporal_exclusion":{"scope_fields":["room","area"],"start_field":"start_at","end_field":"end_at","status_field":"status","excluded_statuses":["cancelled","expired"]}},"slot":`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := check(strings.Replace(source, tc.old, tc.next, 1))
			if result.State != projectCheckStateInvalid || len(result.Diagnostics) == 0 || !strings.HasPrefix(result.Diagnostics[0].Path, "/objects/booking/constraints/") {
				t.Fatalf("%+v", result.Diagnostics)
			}
		})
	}
}
