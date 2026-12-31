package runtimehost

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckModelClosedFieldPolicies(t *testing.T) {
	opts := minimalHostOptions()
	opts.ModelFile = filepath.Join(t.TempDir(), "model.json")
	check := func(field, policies string) ProjectCheckResult {
		t.Helper()
		raw := fmt.Sprintf(`{"schema_version":"1","project":{"key":"purchases","name":"Orders","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
   "objects":{"purchase":{"name":"Purchase","fields":{"amount":%q,"buyer":"relation->purchase"},"field_policies":{%s}}},
   "roles":{"admin":{"name":"Admin","permissions":[]}}}`, field, policies)
		if err := os.WriteFile(opts.ModelFile, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		return CheckModel(opts)
	}
	const exact = `"amount":{"numeric":{"precision":22,"scale":3,"rounding":"half_even","currency_code":"CNY"},"indexed":true}`
	first := check("currency!=1234567890123456789.1234", exact)
	if first.State != projectCheckStateValid || first.ModelContentHash == "" {
		t.Fatalf("%+v", first.Diagnostics)
	}
	if other := check("currency!=1234567890123456789.1234", strings.Replace(exact, "half_even", "down", 1)); other.State != projectCheckStateValid || other.ModelContentHash == first.ModelContentHash {
		t.Fatalf("rounding not reflected in model: %+v", other)
	}
	if other := check("currency!=1234567890123456789.1234", strings.Replace(exact, `,"indexed":true`, "", 1)); other.State != projectCheckStateValid || other.ModelContentHash == first.ModelContentHash {
		t.Fatal("index not reflected in model")
	}
	for _, tc := range []struct{ name, field, policy string }{
		{"missing", "currency", `"absent":{"indexed":true}`}, {"empty", "text", `"amount":{}`},
		{"redundant", "text;unique", `"amount":{"indexed":true}`}, {"relation", "text", `"buyer":{"indexed":true}`},
		{"file", "file", `"amount":{"indexed":true}`}, {"json", "json", `"amount":{"indexed":true}`},
		{"disabled", "text", `"amount":{"indexed":false}`}, {"type", "number", exact}, {"percent_code", "percent", exact},
		{"default_overflow", "currency=9999999999999999999.9999", exact},
		{"precision", "currency", strings.Replace(exact, "22", "39", 1)},
		{"scale", "currency", strings.Replace(exact, "3", "23", 1)},
		{"scale_overflow", "currency", strings.Replace(exact, "3", "4294967296", 1)},
		{"no_scale", "currency", strings.Replace(exact, `"scale":3,`, "", 1)},
		{"rounding", "currency", strings.Replace(exact, "half_even", "automatic", 1)},
		{"conflicting_bounds", "currency=1.009;min=1.010", exact},
		{"currency_code", "currency", strings.Replace(exact, "CNY", "A1", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := check(tc.field, tc.policy)
			if r.State != projectCheckStateInvalid || len(r.Diagnostics) == 0 || !strings.HasPrefix(r.Diagnostics[0].Path, "/objects/purchase/field_policies/") {
				t.Fatalf("%+v", r.Diagnostics)
			}
		})
	}
	for _, invalid := range []string{strings.Replace(exact, "rounding", "rounding_mode", 1), `"amount":{"config":{"indexed":true}}`, exact + "," + exact} {
		if r := check("currency", invalid); r.State != projectCheckStateInvalid {
			t.Fatalf("accepted %s", invalid)
		}
	}
}
